package assay

// Coverage from the store: which snapshot's coverage layer assay reads, and
// each function's coverage percent computed the way crapper computes it
// from its reports (coverage.Bundle.PercentFor), with the bundle built from
// the stored layer instead of report files.

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/matheusAle/coderefinery/internal/coverage"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/measure"
	"github.com/matheusAle/coderefinery/internal/model"
	"github.com/matheusAle/coderefinery/internal/store"
)

// covState is what assay can say about one file's coverage.
type covState int

const (
	covNone   covState = iota // no coverage layer for the file's module: CRAP N/A
	covStale                  // the file changed since its coverage was measured: CRAP N/A
	covJudged                 // coverage applies (a file the report does not name scores 0%, as in crapper)
)

// covModule is one module's coverage run.
type covModule struct {
	dir, lang string
	ok        bool                          // the run stored coverage (status not error)
	note      string                        // the run's note: why it is an error run
	files     map[string]store.FileCoverage // by path
	run       int64
}

// covSource is the coverage assay reads: the working tree's snapshot when
// it has a coverage layer, else the newest snapshot that has one.
type covSource struct {
	s       *store.Store
	tree    *measure.Tree
	snap    *store.Snapshot // nil: no snapshot has coverage
	results bool            // some snapshot holds a results layer (measure ran)
	modules []covModule
	methods map[int64][]store.Method // by run, loaded on demand
}

// loadCoverage picks the coverage snapshot and reads its coverage runs.
func loadCoverage(ctx context.Context, s *store.Store, tree *measure.Tree) (*covSource, error) {
	c := &covSource{s: s, tree: tree, methods: map[int64][]store.Method{}}
	candidates, err := readable(ctx, s, tree)
	if err != nil {
		return nil, err
	}
	for _, snap := range candidates {
		runs, err := s.Runs(ctx, snap.ID)
		if err != nil {
			return nil, err
		}
		var mods []covModule
		for _, r := range runs {
			c.results = c.results || r.Key.Layer == store.Results
			if r.Key.Layer == store.Coverage {
				mods = append(mods, covModule{dir: r.Module.Dir, lang: r.Module.Lang, ok: r.Status != store.RunError, note: r.Note, run: r.ID})
			}
		}
		if len(mods) == 0 {
			continue
		}
		for i := range mods {
			if !mods[i].ok {
				continue
			}
			rows, err := s.Coverage(ctx, mods[i].run)
			if err != nil {
				return nil, err
			}
			mods[i].files = map[string]store.FileCoverage{}
			for _, row := range rows {
				mods[i].files[row.Path] = row
			}
		}
		snap := snap
		c.snap, c.modules = &snap, mods
		return c, nil
	}
	return c, nil
}

// readable is the snapshots a layer is read from, in preference order: the
// working tree's (complete or not: measure may have stopped after some
// modules), then every complete one, newest first.
func readable(ctx context.Context, s *store.Store, tree *measure.Tree) ([]store.Snapshot, error) {
	var out []store.Snapshot
	cur, ok, err := s.FindSnapshot(ctx, tree.Commit, tree.Hash)
	if err != nil {
		return nil, err
	}
	if ok {
		out = append(out, cur)
	}
	all, err := s.Snapshots(ctx)
	if err != nil {
		return nil, err
	}
	for _, snap := range all {
		if snap.Complete && snap.ID != cur.ID {
			out = append(out, snap)
		}
	}
	return out, nil
}

// module is the deepest coverage module of lang holding rel (a
// --test-command module, lang "command", holds every language).
func (c *covSource) module(rel, lang string) *covModule {
	var best *covModule
	for i := range c.modules {
		m := &c.modules[i]
		if m.lang != lang && m.lang != measure.CommandLang || !(m.dir == "." || strings.HasPrefix(rel, m.dir+"/")) {
			continue
		}
		if best == nil || len(m.dir) > len(best.dir) || best.dir == "." {
			best = m
		}
	}
	return best
}

// file is the coverage of one source file (rel repo-relative, lang its
// crapper language): the state, and the stored row when the report names it.
// A file of a module whose coverage run is an error is covNone with that
// module (its note says why).
func (c *covSource) file(ctx context.Context, rel, lang string) (covState, *store.FileCoverage, *covModule, error) {
	m := c.module(rel, lang)
	if m == nil || !m.ok {
		return covNone, nil, m, nil
	}
	row, ok := m.files[rel]
	if !ok {
		return covJudged, nil, m, nil
	}
	blob, err := c.tree.BlobOf(rel)
	if err != nil {
		return covNone, nil, nil, err
	}
	fv, found, err := c.s.FindFileVersion(ctx, rel, blob)
	if err != nil {
		return covNone, nil, nil, err
	}
	if !found || fv.ID != row.FileVersion {
		return covStale, nil, m, nil
	}
	return covJudged, &row, m, nil
}

// percents is crapper's coverage percent of each function of one file
// (crap.MakeEntry rounds it): coverage.Bundle.PercentFor over a bundle that
// holds this file's stored coverage the way crapper's report would:
//
//   - Go: a coverprofile; each stored block weighed by its statements
//     (coverage.GoBlockStatements of the measured source).
//   - Java: JaCoCo method instruction counters, nearest line per name.
//   - TypeScript/JavaScript: LCOV lines, and Istanbul arms as BRDA per line
//     (the branch percent wins where the function has arms).
//   - Python, Rust and the rest: LCOV lines only (crapper runs coverage.py
//     without --branch and reads llvm-cov's line records), plus BRDA when
//     the layer came from an LCOV report (a --test-command's lcov.info).
//
// A file the report does not name (row nil) scores 0 for every function.
func (c *covSource) percents(ctx context.Context, rel, lang string, src []byte, row *store.FileCoverage, m *covModule,
	fns []model.Function) ([]float64, error) {
	out := make([]float64, len(fns))
	if row == nil {
		return out, nil
	}
	b, err := c.bundle(ctx, rel, lang, src, row, m, fns)
	if err != nil {
		return nil, err
	}
	b.BindSources([]string{rel})
	for i, fn := range fns {
		if pct, ok := b.PercentFor(fn); ok {
			out[i] = pct
		}
	}
	return out, nil
}

func (c *covSource) bundle(ctx context.Context, rel, lang string, src []byte, row *store.FileCoverage, m *covModule,
	fns []model.Function) (*coverage.Bundle, error) {
	b := coverage.NewBundle()
	switch lang {
	case "go":
		units, err := c.s.Units(ctx, row.FileVersion)
		if err != nil {
			return nil, err
		}
		stmts, err := coverage.GoBlockStatements(src)
		if err != nil {
			return b, nil // crapper's report would name the file; an unparsable one has no functions either
		}
		b.GoProfile = &coverage.GoProfile{Keys: []string{rel}, Segments: map[string][]coverage.Segment{}}
		for _, u := range units {
			if u.Kind != "block" || !row.Units.Has(u.Ord) {
				continue
			}
			hits := 0
			if row.Taken.Has(u.Ord) {
				hits = 1
			}
			b.GoProfile.Segments[rel] = append(b.GoProfile.Segments[rel],
				coverage.Segment{Start: u.Line, End: u.EndLine, Statements: stmts[u.UID], Hits: hits})
		}
		return b, nil
	case "java":
		methods, err := c.runMethods(ctx, m.run)
		if err != nil {
			return nil, err
		}
		pool := map[string][]coverage.JacocoMethod{}
		for _, mm := range methods {
			if mm.FileVersion == row.FileVersion {
				pool[mm.Name] = append(pool[mm.Name], coverage.JacocoMethod{Missed: mm.Missed, Covered: mm.Covered, Line: mm.Line})
			}
		}
		b.Jacoco = coverage.Jacoco{}
		for _, fn := range fns {
			for _, class := range []string{fn.JacocoClass, fn.Namespace} {
				if class != "" && len(pool[fn.Name]) > 0 {
					b.Jacoco[class+"#"+fn.Name] = pool[fn.Name]
				}
			}
		}
		return b, nil
	}
	rec := &coverage.FileCoverage{Lines: map[int]coverage.Hits{}, Branches: map[int]coverage.Hits{}}
	for _, line := range row.Exec.Ints() {
		h := coverage.Hits{Total: 1}
		if row.Hit.Has(line) {
			h.Covered = 1
		}
		rec.Lines[line] = h
	}
	if len(row.Units) > 0 {
		units, err := c.s.Units(ctx, row.FileVersion)
		if err != nil {
			return nil, err
		}
		for _, u := range units {
			// LCOV branch counts (a --test-command's lcov.info) for any
			// language; Istanbul arms for TS/JS.
			lcovBranch := u.Kind == footprint.GranBranchCount || u.Kind == "branch" && lang == "typescript"
			if !lcovBranch || !row.Units.Has(u.Ord) {
				continue
			}
			h := rec.Branches[u.Line]
			h.Total++
			if row.Taken.Has(u.Ord) {
				h.Covered++
			}
			rec.Branches[u.Line] = h
		}
	}
	b.Lcov.Set(rel, rec)
	return b, nil
}

func (c *covSource) runMethods(ctx context.Context, run int64) ([]store.Method, error) {
	if ms, ok := c.methods[run]; ok {
		return ms, nil
	}
	ms, err := c.s.Methods(ctx, run)
	if err == nil {
		c.methods[run] = ms
	}
	return ms, err
}

// readSource is a selected file's text and bytes (relative paths are the
// root's).
func readSource(root, rel string) ([]byte, error) {
	return os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
}
