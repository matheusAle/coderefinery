package stats

// The union of a snapshot's suites (design-monorepo §9.2, §11.3): the
// coverage and mutation sites of every usable run, a line covered when any
// suite that is not e2e ran it, a site (store.SiteKey) killed when any suite
// killed it. stats' project, repository, file and function numbers, the
// merged gate (`store merge --gate`) and a record line's totals read it.

import (
	"context"
	"slices"
	"sort"

	"github.com/coderefinery-dev/coderefinery/internal/change"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// Union is one snapshot's union over its suites.
type Union struct {
	Cov      map[string]*Lines // by path: suites that are not e2e
	E2E      map[string]*Lines // by path: e2e suites, kept apart (design-monorepo §13.1 decision 6)
	Sites    []*Site           // one per mutation site
	Suites   []string          // "project suite" of the coverage, results and mutants runs that are not e2e
	Projects []string          // project dirs of every run
	Layers   []string          // layers some usable run holds
}

// Lines is one file's lines over the suites. Exec is the file version's
// one set of executable lines (store.ExecOf): the tools' when any suite's
// tool reported the version, e2e suites included, else our parser's.
type Lines struct {
	Exec, Hit    store.Bits
	Units, Taken store.Bits            // unit ordinals of the rows whose granularity names arms (Arms)
	Arms         bool                  // some row's granularity names branch arms (footprint.GranBranch, GranBranchCount)
	FileVersion  int64                 // the version the unit ordinals belong to
	By           map[string]store.Bits // "project suite" -> its hit lines

	fromTool bool       // a tool row is in Exec
	parsed   store.Bits // the parser rows' lines
	version  int64      // the version of the rows
}

// add ORs a row into the lines, a tool's executable lines apart from the
// parser's.
func (l *Lines) add(c store.FileCoverage, label string) {
	if c.Parsed {
		l.parsed = store.Or(l.parsed, c.Exec)
	} else {
		l.Exec, l.fromTool = store.Or(l.Exec, c.Exec), true
	}
	l.version = c.FileVersion
	l.Hit = store.Or(l.Hit, c.Hit)
	l.By[label] = store.Or(l.By[label], c.Hit)
}

// settle picks the executable lines once every row is in: the file's
// tool rows', else the tools' of its version in the other map (tool),
// else the parser's.
func (l *Lines) settle(tool store.ToolExec) {
	if l.fromTool {
		return
	}
	if b, ok := tool[l.version]; ok {
		l.Exec = b
		return
	}
	l.Exec = l.parsed
}

// Site is one mutation site over the suites' mutants runs.
type Site struct {
	Path, Mutation string
	Ref            string // its function (findings.Ref)
	Line           int    // in the snapshot's tree when a run of it mutated the file
	Own            bool   // Line is the tree's
	Killed, Ran    bool   // Ran: some run ran a test on it (not uncovered)
	ByTest         bool   // a test killed it (not only a sentinel)
	Sentinel       string // the sentinel of its kill when no test killed it
	Killers        []string
}

// Label is a run's suite as "project suite".
func Label(r store.Run) string { return r.Module.Dir + " " + r.Suite.Name }

// armed is whether a coverage row's units are branch arms (a file without
// a branch has none).
func armed(c store.FileCoverage) bool {
	return c.Granularity == footprint.GranBranch || c.Granularity == footprint.GranBranchCount
}

// ReadUnion reads the union of a snapshot's usable runs (an error run is
// left out, as refine leaves it out). A run carried from an earlier tree
// counts where it still describes the snapshot's (store.Current): its
// coverage of a file the snapshot's own runs covered at another version
// is left out, as assay and refine leave it out, its mutants are the sites
// of the forms that did not change, and its rows of a file the tree
// deleted are left out (ch, the change since the carried tree; a renamed
// file's rows are the renamed path's; nil: the tree is the carried one).
func ReadUnion(ctx context.Context, s *store.Store, runs []store.Run, ch *change.Changes) (Union, error) {
	u := Union{Cov: map[string]*Lines{}, E2E: map[string]*Lines{}}
	cur, err := CurrentTree(ctx, s, runs, ch)
	if err != nil {
		return u, err
	}
	at := map[string]*Site{}
	tool := store.ToolExec{}
	for _, r := range runs {
		if !slices.Contains(u.Projects, r.Module.Dir) {
			u.Projects = append(u.Projects, r.Module.Dir)
		}
		if r.Status == store.RunError {
			continue
		}
		if !slices.Contains(u.Layers, string(r.Key.Layer)) {
			u.Layers = append(u.Layers, string(r.Key.Layer))
		}
		e2e := r.Suite.Kind == store.KindE2E
		if !e2e && r.Key.Layer != store.Renders && !slices.Contains(u.Suites, Label(r)) {
			u.Suites = append(u.Suites, Label(r))
		}
		switch r.Key.Layer {
		case store.Coverage:
			into := u.Cov
			if e2e {
				into = u.E2E
			}
			rows, err := s.Coverage(ctx, r.ID)
			if err != nil {
				return u, err
			}
			for _, c := range rows {
				path, ok := cur.Covered(r.Carried, c.Path, c.FileVersion)
				if !ok {
					continue
				}
				l := into[path]
				if l == nil {
					l = &Lines{By: map[string]store.Bits{}}
					into[path] = l
				}
				tool.Add(c)
				l.add(c, Label(r))
				if !armed(c) {
					continue
				}
				l.Arms = true
				if len(c.Units) > 0 && (l.FileVersion == 0 || l.FileVersion == c.FileVersion) {
					l.FileVersion = c.FileVersion
					l.Units, l.Taken = store.Or(l.Units, c.Units), store.Or(l.Taken, c.Taken)
				}
			}
		case store.Mutants:
			if err := addSites(ctx, s, r, cur, at, &u.Sites); err != nil {
				return u, err
			}
		}
	}
	for _, m := range []map[string]*Lines{u.Cov, u.E2E} {
		for _, l := range m {
			l.settle(tool)
		}
	}
	sort.Strings(u.Suites)
	sort.Strings(u.Projects)
	sort.Strings(u.Layers)
	return u, nil
}

// CurrentTree is the snapshot's tree as its runs measured it, following
// the change set (ch may be nil) for the paths of carried runs.
func CurrentTree(ctx context.Context, s *store.Store, runs []store.Run, ch *change.Changes) (*store.Current, error) {
	cur, err := s.CurrentVersions(ctx, runs)
	if err != nil {
		return nil, err
	}
	if ch != nil {
		cur.Follow(ch.Deleted, ch.Renames)
	}
	return cur, nil
}

// addSites adds a mutants run's sites of the tree to sites, once each
// (at: by store.SiteKey): a site is killed when any run killed it.
func addSites(ctx context.Context, s *store.Store, r store.Run, cur *store.Current, at map[string]*Site, sites *[]*Site) error {
	ms, err := s.Mutants(ctx, r.ID)
	if err != nil {
		return err
	}
	funcs, err := s.MutantFuncs(ctx, r.ID)
	if err != nil {
		return err
	}
	for _, m := range ms {
		f, ok := funcs[m.Func]
		if !ok {
			continue
		}
		if f, ok = cur.Site(r.Carried, f); !ok {
			continue
		}
		k := store.SiteKey(f, m)
		site := at[k]
		if site == nil {
			site = &Site{Path: f.Path, Ref: findings.Ref(f.Path, f.Namespace, f.Form), Mutation: m.Original + " → " + m.Replacement}
			at[k] = site
			*sites = append(*sites, site)
		}
		if !site.Own {
			site.Line, site.Own = m.Line, cur.Own(f)
		}
		site.Ran = site.Ran || m.Outcome != store.Uncovered
		if m.Outcome != store.Killed {
			continue
		}
		site.Killed = true
		if m.Sentinel == "" {
			site.ByTest, site.Sentinel = true, ""
		} else if !site.ByTest && site.Sentinel == "" {
			site.Sentinel = m.Sentinel
		}
		if !slices.Contains(site.Killers, Label(r)) {
			site.Killers = append(site.Killers, Label(r))
		}
	}
	return nil
}

// SitesOf is the mutation sites of a snapshot's usable mutants runs, once
// each (store.SiteKey), as ReadUnion reads them; mutated is whether any
// such run exists.
func SitesOf(ctx context.Context, s *store.Store, runs []store.Run, ch *change.Changes) (sites []*Site, mutated bool, err error) {
	cur, err := CurrentTree(ctx, s, runs, ch)
	if err != nil {
		return nil, false, err
	}
	at := map[string]*Site{}
	for _, r := range runs {
		if r.Key.Layer != store.Mutants || r.Status == store.RunError {
			continue
		}
		mutated = true
		if err := addSites(ctx, s, r, cur, at, &sites); err != nil {
			return nil, false, err
		}
	}
	return sites, mutated, nil
}
