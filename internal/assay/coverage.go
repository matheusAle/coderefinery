package assay

// Coverage from the store: which snapshot's coverage layer assay reads, and
// each function's coverage percent computed the way crapper computes it
// from its reports (coverage.Bundle.PercentFor), with the bundle built from
// the stored layer instead of report files.

import (
	"context"
	"os"
	"path/filepath"

	"github.com/coderefinery-dev/coderefinery/internal/coverage"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/model"
	"github.com/coderefinery-dev/coderefinery/internal/stats"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// covState is what assay can say about one file's coverage.
type covState int

const (
	covNone   covState = iota // no suite judges the file: CRAP N/A
	covStale                  // the file changed since its coverage was measured: CRAP N/A
	covJudged                 // coverage applies (a file no suite names scores 0%, as in crapper)
)

// covSource is the coverage assay reads: the working tree's snapshot when
// it has a coverage layer, else the newest snapshot that has one, read as
// the union over its suites (union.go).
type covSource struct {
	s        *store.Store
	tree     *measure.Tree
	snap     *store.Snapshot // nil: no snapshot has coverage
	results  bool            // some snapshot holds a results layer (measure ran)
	runs     []CoverageRun
	projects []string                 // the project dirs the snapshot's suites name
	methods  map[int64][]store.Method // by run, loaded on demand
	tool     store.ToolExec           // the tools' executable lines of every run's rows, e2e included
}

// loadCoverage picks the coverage snapshot and reads its coverage runs.
func loadCoverage(ctx context.Context, s *store.Store, tree *measure.Tree) (*covSource, error) {
	c := &covSource{s: s, tree: tree, methods: map[int64][]store.Method{}}
	candidates, err := readable(ctx, s, tree)
	if err != nil {
		return nil, err
	}
	for _, snap := range candidates {
		runs, projects, results, err := SnapshotCoverage(ctx, s, snap.ID)
		if err != nil {
			return nil, err
		}
		c.results = c.results || results
		if len(runs) == 0 {
			continue
		}
		snap := snap
		c.snap, c.runs, c.projects = &snap, runs, projects
		c.tool = store.ToolExec{}
		for _, r := range runs {
			for _, row := range r.Files {
				c.tool.Add(row)
			}
		}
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

// fileCov is one file's union: the OR'ed row and the suites behind it.
type fileCov struct {
	row  store.FileCoverage
	runs []*CoverageRun
	note string // how the union is approximate (BranchCountMaxNote), "" when exact
}

// own is the coverage run of the file's own project (ProjectOf) that can
// measure lang, not e2e: one that stored coverage when there is one, else
// an error run (its note says why), else nil.
func (c *covSource) own(rel, lang string) *CoverageRun {
	project := stats.ProjectOf(rel, c.projects)
	var failed *CoverageRun
	for i := range c.runs {
		r := &c.runs[i]
		if r.Project != project || r.E2E() || !r.holds(lang) {
			continue
		}
		if r.OK {
			return r
		}
		if failed == nil {
			failed = r
		}
	}
	return failed
}

// file is the coverage of one source file (rel repo-relative, lang its
// crapper language): the state, and the union of the rows of every non-e2e
// suite that names the working tree's version of it. A file no such suite
// names is judged at 0% when its own project has a coverage suite, else it
// is covNone with that project's error run (or nil: no suite covers it).
func (c *covSource) file(ctx context.Context, rel, lang string) (covState, *fileCov, *CoverageRun, error) {
	var named []*CoverageRun
	for i := range c.runs {
		r := &c.runs[i]
		if _, ok := r.Files[rel]; ok && !r.E2E() {
			named = append(named, r)
		}
	}
	if len(named) > 0 {
		blob, err := c.tree.BlobOf(rel)
		if err != nil {
			return covNone, nil, nil, err
		}
		fv, found, err := c.s.FindFileVersion(ctx, rel, blob)
		if err != nil {
			return covNone, nil, nil, err
		}
		u := &fileCov{}
		var rows []store.FileCoverage
		for _, r := range named {
			if row := r.Files[rel]; found && row.FileVersion == fv.ID {
				rows, u.runs = append(rows, row), append(u.runs, r)
			}
		}
		if len(rows) == 0 {
			return covStale, nil, named[0], nil
		}
		u.row = UnionOf(rows)
		u.row.Exec = c.tool.Exec(u.row) // only parser rows: an e2e suite's tool may have reported the version
		if branchCounted(rows) {
			u.note = BranchCountMaxNote
		}
		return covJudged, u, u.runs[0], nil
	}
	own := c.own(rel, lang)
	if own == nil || !own.OK {
		return covNone, nil, own, nil
	}
	return covJudged, nil, own, nil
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
// A file no suite names (u nil) scores 0 for every function. approx is,
// per function, whether its percent is approximate: Java method counters
// do not union, so a method more than one suite covers takes the counters
// of the suite with the most covered instructions (design-monorepo §8.2).
func (c *covSource) percents(ctx context.Context, rel, lang string, src []byte, u *fileCov,
	fns []model.Function) (pcts []float64, approx []bool, err error) {
	pcts, approx = make([]float64, len(fns)), make([]bool, len(fns))
	if u == nil {
		return pcts, approx, nil
	}
	b, approxNames, err := c.bundle(ctx, rel, lang, src, u, fns)
	if err != nil {
		return nil, nil, err
	}
	b.BindSources([]string{rel})
	for i, fn := range fns {
		if pct, ok := b.PercentFor(fn); ok {
			pcts[i] = pct
		}
		approx[i] = approxNames[fn.Name]
	}
	return pcts, approx, nil
}

func (c *covSource) bundle(ctx context.Context, rel, lang string, src []byte, u *fileCov,
	fns []model.Function) (*coverage.Bundle, map[string]bool, error) {
	b := coverage.NewBundle()
	row := &u.row
	switch lang {
	case "go":
		units, err := c.s.Units(ctx, row.FileVersion)
		if err != nil {
			return nil, nil, err
		}
		stmts, err := coverage.GoBlockStatements(src)
		if err != nil {
			return b, nil, nil // crapper's report would name the file; an unparsable one has no functions either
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
		return b, nil, nil
	case "java":
		methods, approx, err := c.unionMethods(ctx, u)
		if err != nil {
			return nil, nil, err
		}
		pool := map[string][]coverage.JacocoMethod{}
		for _, mm := range methods {
			pool[mm.Name] = append(pool[mm.Name], coverage.JacocoMethod{Missed: mm.Missed, Covered: mm.Covered, Line: mm.Line})
		}
		b.Jacoco = coverage.Jacoco{}
		for _, fn := range fns {
			for _, class := range []string{fn.JacocoClass, fn.Namespace} {
				if class != "" && len(pool[fn.Name]) > 0 {
					b.Jacoco[class+"#"+fn.Name] = pool[fn.Name]
				}
			}
		}
		return b, approx, nil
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
			return nil, nil, err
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
	return b, nil, nil
}

// unionMethods is the method counters of a file over the suites behind
// its union: per method (name and line), the counters of the suite with
// the most covered instructions; approx names the methods more than one
// suite has counters for.
func (c *covSource) unionMethods(ctx context.Context, u *fileCov) ([]store.Method, map[string]bool, error) {
	type key struct {
		name string
		line int
	}
	best, seen := map[key]store.Method{}, map[key]int{}
	var order []key
	for _, r := range u.runs {
		ms, err := c.runMethods(ctx, r.Run)
		if err != nil {
			return nil, nil, err
		}
		for _, m := range ms {
			if m.FileVersion != u.row.FileVersion {
				continue
			}
			k := key{m.Name, m.Line}
			if seen[k] == 0 {
				order = append(order, k)
			}
			if seen[k]++; seen[k] == 1 || m.Covered > best[k].Covered {
				best[k] = m
			}
		}
	}
	out, approx := make([]store.Method, 0, len(order)), map[string]bool{}
	for _, k := range order {
		out = append(out, best[k])
		if seen[k] > 1 {
			approx[k.name] = true
		}
	}
	return out, approx, nil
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
