package store

// The union of a snapshot's suites (design-monorepo §9.2). A snapshot
// holds the runs measured on its own tree and runs carried from earlier
// ones as they were (another suite's, which the call did not run): a
// carried run's coverage rows and mutants name the file versions it
// measured. A byte span or a line is a place in one file version, so the
// union names a site by what stays put when other code moves (SiteKey),
// and reads a carried run's rows of a file the snapshot's own runs
// measured at another version only where they still describe that file
// (Current).

import (
	"context"
	"strconv"
	"strings"
)

// SiteKey is a mutation site across the mutants runs of one snapshot: its
// file, its form and the form's digest, the mutation and its place among
// the form's equal mutations (Nth). A run carried from an earlier tree
// names the same site as a run of this tree when the form did not change,
// as mutate carries an outcome (internal/mutate); a changed form's sites
// are other sites. Rows stored without Nth (before schema 4) are placed by
// their byte span.
func SiteKey(f Func, m Mutant) string {
	place := strconv.Itoa(m.Nth)
	if m.Nth == 0 {
		place = strconv.Itoa(m.StartByte) + "-" + strconv.Itoa(m.EndByte)
	}
	return strings.Join([]string{f.Path, f.Namespace, f.Form, f.Digest, m.Op, m.Original, m.Replacement, m.Label, place}, "\x00")
}

// Current is the file versions a snapshot's own runs (not carried)
// measured: what its tree holds.
type Current struct {
	covered map[string]map[int64]bool  // path -> versions its coverage rows name
	mutated map[string]map[int64]bool  // path -> versions its mutants' functions name
	forms   map[string]map[string]bool // path -> "ns form digest" of every function of those versions
	deleted map[string]bool            // carried paths the tree no longer holds
	renames map[string]string          // carried path -> the tree's path
}

// Follow tells c how the tree moved from the one a carried run measured
// (the change set against the baseline): the base paths it deleted and the
// base paths it renamed (to their head paths).
func (c *Current) Follow(deleted map[string]bool, renames map[string]string) {
	c.deleted, c.renames = deleted, renames
}

// Head is path, a file of a carried run, in the snapshot's tree: ok is
// false when the tree no longer holds it (deleted), else it is the path
// the tree gives the file (a renamed file's new path).
func (c *Current) Head(path string) (string, bool) {
	if to, ok := c.renames[path]; ok {
		return to, true
	}
	return path, !c.deleted[path]
}

// Site is a mutant's function as the snapshot's tree holds it: ok is false
// when it is no site of the tree (its file is gone, or Mutant says so).
// carried says the function belongs to a carried run, whose file may have
// moved since (Head).
func (c *Current) Site(carried bool, f Func) (Func, bool) {
	if carried {
		path, ok := c.Head(f.Path)
		if !ok {
			return f, false
		}
		f.Path = path
	}
	return f, c.Mutant(f)
}

// Covered is the tree's path of a coverage row of a run (path at version
// fv) and whether the row describes the tree (Coverage, after Head).
func (c *Current) Covered(carried bool, path string, fv int64) (string, bool) {
	if carried {
		var ok bool
		if path, ok = c.Head(path); !ok {
			return path, false
		}
	}
	return path, c.Coverage(path, fv)
}

// CurrentVersions reads Current from a snapshot's runs (as Runs lists
// them; error runs are left out).
func (s *Store) CurrentVersions(ctx context.Context, runs []Run) (*Current, error) {
	c := &Current{covered: map[string]map[int64]bool{}, mutated: map[string]map[int64]bool{}, forms: map[string]map[string]bool{}}
	for _, r := range runs {
		if r.Carried || r.Status == RunError {
			continue
		}
		var into map[string]map[int64]bool
		var q string
		switch r.Key.Layer {
		case Coverage:
			into, q = c.covered, `SELECT DISTINCT f.path, c.fv_id FROM cov c JOIN file_version v ON v.id = c.fv_id
				JOIN file f ON f.id = v.file_id WHERE c.run_id = ?`
		case Mutants:
			into, q = c.mutated, `SELECT DISTINCT f.path, u.fv_id FROM mutant m JOIN func u ON u.id = m.func_id
				JOIN file_version v ON v.id = u.fv_id JOIN file f ON f.id = v.file_id WHERE m.run_id = ?`
		default:
			continue
		}
		if err := c.add(ctx, s, into, q, r.ID); err != nil {
			return nil, err
		}
	}
	for path, fvs := range c.mutated {
		c.forms[path] = map[string]bool{}
		for fv := range fvs {
			fs, err := s.Funcs(ctx, fv)
			if err != nil {
				return nil, err
			}
			for _, f := range fs {
				c.forms[path][formOf(f)] = true
			}
		}
	}
	return c, nil
}

func (c *Current) add(ctx context.Context, s *Store, into map[string]map[int64]bool, q string, run int64) error {
	rows, err := s.r.QueryContext(ctx, q, run)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var path string
		var fv int64
		if err := rows.Scan(&path, &fv); err != nil {
			return err
		}
		if into[path] == nil {
			into[path] = map[int64]bool{}
		}
		into[path][fv] = true
	}
	return rows.Err()
}

func formOf(f Func) string { return f.Namespace + "\x00" + f.Form + "\x00" + f.Digest }

// Coverage reports whether a coverage row of path at version fv describes
// the snapshot's tree: no own run covered path, or one covered it at fv.
func (c *Current) Coverage(path string, fv int64) bool {
	fvs := c.covered[path]
	return fvs == nil || fvs[fv]
}

// Mutant reports whether a mutant of f (a MutantFuncs row) is a site of
// the snapshot's tree: no own run mutated f's file, or one mutated it at
// f's version, or f's form is there unchanged (same digest), so its
// outcome carries as mutate would carry it.
func (c *Current) Mutant(f Func) bool {
	fvs := c.mutated[f.Path]
	return fvs == nil || fvs[f.FileVersion] || c.forms[f.Path][formOf(f)]
}

// Own reports whether f's version is one the snapshot's own runs mutated
// (its lines and bytes are the tree's).
func (c *Current) Own(f Func) bool { return c.mutated[f.Path][f.FileVersion] }

// MutatedFile reports whether a snapshot's own run mutated path.
func (c *Current) MutatedFile(path string) bool { return c.mutated[path] != nil }
