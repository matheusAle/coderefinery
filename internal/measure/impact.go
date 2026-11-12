package measure

// Impact mode (docs/design-cli.md §2.2, §4.4 step 3): a module whose
// inputs match a stored run is carried as always; a changed module runs
// only the tests internal/impact selects, and every other test's results,
// coverage, footprints and targets are carried from the base snapshot onto
// the head, so the head snapshot is complete. A call measures in impact
// mode with --base REF --affected (affected.go, design-monorepo §10), per
// (project, suite); diff's module path (diffpath.go) per module until R3.

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/matheusAle/coderefinery/internal/change"
	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/impact"
	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/store"
	"github.com/matheusAle/coderefinery/internal/testresult"
)

// Impact actions.
const (
	ActionImpact      = "impact"  // ran the selected tests, carried the rest from the base
	ActionCarried     = "carried" // nothing to run: every test carried from the base
	ActionWouldImpact = "would run selected"
	ActionWouldCarry  = "would carry"
)

// ImpactReport is a module's selection (report and --plan).
type ImpactReport struct {
	Base     string        `json:"base"`               // the base commit
	From     string        `json:"from"`               // store or bundle
	Whole    string        `json:"whole,omitempty"`    // why the whole module runs
	Selected []impact.Pick `json:"selected"`           // base tests that run, with why
	Files    []string      `json:"files"`              // new or changed test files that run whole
	Dropped  []string      `json:"dropped,omitempty"`  // base tests whose file is gone
	Changed  []string      `json:"changed"`            // the module's changed files
	Total    int           `json:"total"`              // the base's tests
	Ran      int           `json:"ran"`                // tests the run reported (0 with --plan)
	Carried  int           `json:"carried"`            // tests carried from the base
	Fallback string        `json:"fallback,omitempty"` // why the selected run was replaced by a whole run
}

// impactMode is one measure's base and change set.
type impactMode struct {
	base    *impact.Base
	changes *change.Changes
	modules []Module // every module of the run: a path belongs to the deepest
}

// openImpact is impact mode against the base diff located: its change
// set read from git.
func openImpact(opts Options, stderr io.Writer) (*impactMode, error) {
	base := opts.BaseFrom
	changes, err := change.ReadChanges(opts.Root, base.Commit)
	if err != nil {
		return nil, err
	}
	if !opts.Quiet {
		fmt.Fprintf(stderr, "impact: base %s from the %s, %d changed %s\n", base.Short(), base.From,
			len(changes.Files)+len(changes.Deleted), plural(len(changes.Files)+len(changes.Deleted), "file", "files"))
	}
	return &impactMode{base: base, changes: changes}, nil
}

// owns reports whether a repo-relative path belongs to module m: its
// deepest module dir is m's, and a source file is of m's language.
func (im *impactMode) owns(root string, m Module, p string) bool {
	abs := discover.Resolve(root + "/" + p)
	deepest := ""
	for _, o := range im.modules {
		if discover.IsRelativeTo(abs, o.Dir) && len(o.Dir) > len(deepest) {
			deepest = o.Dir
		}
	}
	if deepest != m.Dir {
		return false
	}
	lang := discover.LanguageOf(p)
	return lang == "" || lang == m.Lang
}

// runsOf is the base's runs of the job: a call's (project, suite), or a
// module of diff's module path (ok false: the base never measured it).
func (im *impactMode) runsOf(j *job) (impact.ModuleRuns, bool) {
	m := j.env.Module
	if j.call != nil {
		return im.base.Suite(m.Rel, m.Lang, j.call.call.Suite)
	}
	return im.base.Module(m.Rel, m.Lang)
}

// selection is the job's impact selection (nil: the base never measured
// the module or suite, which then runs whole). A call's suite owns the
// changes of its scope (callScope), or runs whole for a reason it gives.
func (im *impactMode) selection(ctx context.Context, opts Options, j *job) (*impact.Selection, impact.Input, bool, error) {
	m := j.env.Module
	runs, ok := im.runsOf(j)
	in := impact.Input{Root: opts.Root, Base: im.base, Runs: runs, Changes: im.changes, Module: m.Rel, Lang: m.Lang,
		Owns:   func(p string) bool { return im.owns(opts.Root, m, p) },
		Ignore: opts.Config.Impact.Ignore, FullRunOn: opts.Config.Impact.FullRunOn, Suite: j.call != nil}
	if !ok {
		return nil, in, false, nil
	}
	if j.call != nil {
		owns, why, err := im.callScope(ctx, opts, j, runs)
		if err != nil {
			return nil, in, false, err
		}
		if why != "" {
			return &impact.Selection{Whole: why, Picks: []impact.Pick{}, Files: []string{}, Changed: []string{}}, in, true, nil
		}
		in.Owns = owns
	}
	sel, err := impact.Select(ctx, in)
	if err != nil {
		return nil, in, false, err
	}
	if sel.Whole == "" && sel.Runs() && j.plan.Select == nil {
		sel.Whole = "the " + j.plan.Tool + " plan cannot run a selection of tests"
	}
	return sel, in, true, nil
}

func (im *impactMode) report(sel *impact.Selection) *ImpactReport {
	return &ImpactReport{Base: im.base.Commit, From: im.base.From, Whole: sel.Whole, Selected: sel.Picks, Files: sel.Files,
		Dropped: sel.Dropped, Changed: sel.Changed, Total: sel.Total}
}

// runImpact runs the selection (none when every test carries), carries the
// rest and stores the merged runs. Whatever cannot be carried exactly makes
// the whole module run instead.
func runImpact(ctx context.Context, s *store.Store, tree *Tree, opts Options, j *job, mr *ModuleReport, stderr io.Writer,
	sel *impact.Selection, in impact.Input) error {
	var o outcome
	fresh := &impact.Fresh{Tests: map[string]bool{}, Files: map[string]*impact.FileCov{}}
	var doc *footprint.Doc
	if sel.Runs() { // measureModule applied the selection to the plan
		var fpErr string
		var err error
		if o, doc, fpErr, err = runSelected(tree, opts, j, mr, stderr); err != nil {
			return err
		}
		// a layer the selected run lacks cannot be merged with the base's: the
		// module is measured whole instead of storing the selection alone
		// (2026-11-09 re-benchmark, bug 6: ripgrep's head kept 323 of 437
		// tests and no footprints, exit 0)
		switch {
		case o.results == nil:
			return whole(ctx, s, tree, opts, j, mr, stderr, "the selected run wrote no results: "+joinNotes(o.resultErr, exitNote(o.exit)))
		case o.coverage == nil:
			return whole(ctx, s, tree, opts, j, mr, stderr, "the selected run stored no coverage: "+o.covErr)
		case doc == nil:
			return whole(ctx, s, tree, opts, j, mr, stderr, "the selected run stored no footprints: "+fpErr)
		}
		dropFiltered(o.results, doc, sel)
		for _, c := range o.results.Cases {
			fresh.Tests[c.ID] = true
		}
		for id := range doc.Tests {
			fresh.Tests[id] = true
		}
		fresh.Files, fresh.Methods = freshCoverage(o.coverage) // before FillUnloaded: the carry names what the run loaded
		fresh.Universe = doc.Files
	} else {
		o = outcome{results: &testresult.Run{Tool: j.plan.Tool}, coverage: &Coverage{Tool: j.plan.Tool, Files: map[string]*CoverageFile{}},
			flaky: map[string]bool{}}
		doc = &footprint.Doc{Format: footprint.Format, Language: j.env.Module.Lang, Module: j.env.Module.Rel,
			Files: map[string]*footprint.File{}, Tests: map[string]*footprint.Test{}}
	}
	merged, err := impact.Carry(ctx, in, sel, fresh)
	if err != nil {
		return err
	}
	if len(merged.Unresolved) > 0 {
		why := merged.Unresolved[0]
		if n := len(merged.Unresolved); n > 1 {
			why += fmt.Sprintf(" (and %d more)", n-1)
		}
		return whole(ctx, s, tree, opts, j, mr, stderr, why)
	}
	mr.Impact.Ran, mr.Impact.Carried = impactCounts(o.results, fresh.Tests, merged.Tests)
	merge(&o, doc, merged)
	j.plan.Footprints = func() (*footprint.Doc, error) { return doc, nil }
	if j.call != nil {
		mr.Note = joinNotes(mr.Note, fmt.Sprintf("affected: ran %d of %d %s (%d carried from the baseline %s)", mr.Impact.Ran,
			mr.Impact.Ran+mr.Impact.Carried, plural(mr.Impact.Ran+mr.Impact.Carried, "test", "tests"), mr.Impact.Carried,
			impact.Short(mr.Impact.Base)))
		callOutcome(tree, opts, j, mr, o)
	} else {
		mr.Note = joinNotes(mr.Note, fmt.Sprintf("impact: ran %d %s, carried %d from the base %s", mr.Impact.Ran,
			plural(mr.Impact.Ran, "test", "tests"), mr.Impact.Carried, impact.Short(mr.Impact.Base)))
	}
	return store1(ctx, s, tree, j, layerWrites(j.env, j.plan, o, newFiles(tree), j.opts), o.seconds)
}

// impactCounts is the tests the selected run reported and those carried
// from the base, parent rows (Go tests holding subtests) left out as the
// base's Total leaves them out (final benchmark 2026-11-09, bug 3: fzf
// "ran 1, carried 293" of 286).
func impactCounts(run *testresult.Run, fresh map[string]bool, carried []store.Test) (int, int) {
	parents := map[string]bool{}
	for _, c := range run.Cases {
		parents[c.ID] = parents[c.ID] || c.Parent
	}
	ran, kept := 0, 0
	for id := range fresh {
		if !parents[id] {
			ran++
		}
	}
	for _, t := range carried {
		if !t.Parent {
			kept++
		}
	}
	return ran, kept
}

// whole measures the module in full instead of the selection (why: what
// could not be carried or merged exactly).
func whole(ctx context.Context, s *store.Store, tree *Tree, opts Options, j *job, mr *ModuleReport, stderr io.Writer, why string) error {
	mr.Impact.Fallback = why
	mr.Note = joinNotes(mr.Note, wholeNote(j, why))
	mr.Action = ActionRan
	j.plan = invocationPlan(j.inv, j.env.Level)
	return run(ctx, s, tree, opts, j, mr, stderr)
}

// guardLayers is impact mode's invariant: the head snapshot holds every
// layer the base held for a module measured against it (at the levels this
// measure asked for). A layer the head lacks, or holds as an error run, is
// listed in the module's Lost and fails measure (exit 2): a layer is never
// dropped silently.
func (im *impactMode) guardLayers(opts Options, rep *Report, jobs []*job) {
	for i, j := range jobs {
		mr := &rep.Modules[i]
		base, ok := im.runsOf(j)
		if mr.Impact == nil || !ok {
			continue
		}
		have := map[store.Layer]bool{}
		for _, l := range mr.Layers {
			have[l.Layer] = have[l.Layer] || l.Status != store.RunError
		}
		asked := map[store.Layer]bool{store.Results: true, store.Coverage: !opts.NoCoverage, store.Footprints: opts.PerTest,
			store.Mutants: opts.Mutants != ""}
		var lost []string
		for _, l := range []store.Layer{store.Results, store.Coverage, store.Footprints, store.Mutants} {
			if asked[l] && base.Has(l) && !have[l] {
				mr.Lost = append(mr.Lost, l)
				lost = append(lost, string(l))
			}
		}
		if len(lost) > 0 {
			mr.Note = joinNotes(mr.Note, fmt.Sprintf("impact: the head snapshot lacks the base's %s (see the layer notes)", strings.Join(lost, ", ")))
		}
	}
}

// mutants fills a mutants request's impact fields: changed functions by
// the change set, the base's mutants run, and the changed tests: those the
// base did not have, or living in a new or changed test file (a Rust unit
// test: in a source file whose change touches its inline test code), or
// whose status differs from the base's (a test a change elsewhere broke
// kills nothing on the head: confirm-kills never credits it).
func (im *impactMode) mutants(ctx context.Context, s *store.Store, j *job, mr *ModuleReport, req *MutantsRequest) error {
	ch := im.changes
	req.Changed = func(p string, lo, hi int) bool {
		f := ch.Files[p]
		return f != nil && f.Touches(lo, hi)
	}
	req.Renames, req.BaseStore = ch.Renames, im.base.Store
	req.ChangedTests = map[string]bool{}
	runs, ok := im.runsOf(j)
	if ok && runs.Has(store.Mutants) {
		req.BaseMutants = runs.Mutants.ID
	}
	var resultsRun int64
	for _, l := range mr.Layers {
		if l.Layer == store.Results {
			resultsRun = l.Run
		}
	}
	if resultsRun == 0 {
		return nil
	}
	head, err := s.Tests(ctx, resultsRun)
	if err != nil {
		return err
	}
	inBase := map[string]store.TestStatus{}
	if ok && runs.Has(store.Results) {
		base, err := im.base.Store.Tests(ctx, runs.Results.ID)
		if err != nil {
			return err
		}
		for _, t := range base {
			inBase[t.Key] = t.Status
		}
	}
	// a Rust unit test lives in a source file: it changed when the file's
	// change touches its inline test code, not when a source line changed
	testCode := map[string]bool{}
	if j.env.Module.Lang == "rust" {
		for p, f := range ch.Files {
			if strings.HasSuffix(p, ".rs") && !discover.IsTestFile(p) {
				testCode[p] = impact.RustTestChange(j.env.Root, im.base.Commit, p, f)
			}
		}
	}
	for _, t := range head {
		status, had := inBase[t.Key]
		changed := !had || status != t.Status || t.File != "" && ch.Files[t.File] != nil
		if t.File == "" && j.env.Module.Lang == "rust" {
			for p, touched := range testCode {
				changed = changed || touched && impact.RustUnitTestIn(t.Key, strings.TrimPrefix(p, modulePrefix(j.env.Module.Rel)))
			}
		}
		if changed {
			req.ChangedTests[t.Key] = true
		}
	}
	return nil
}

// selectsFiles are the families whose selection may name a whole test
// file (pytest node ids, the JS runners' files).
var selectsFiles = map[string]bool{"pytest": true, "vitest": true, "jest": true, "node --test": true}

// narrowable lets the plan p of inv narrow to the tests impact mode
// selects (Plan.Select), and to the new or changed test files where the
// family can name a file; elsewhere such a selection runs whole (a
// superset is fine). A family that cannot select keeps Select nil.
func narrowable(inv runner.Invocation, level Level, p *Plan) {
	if p.Hint != "" || !selects[inv.Runner.Name] {
		return
	}
	p.Select = func(keys, files []string) {
		tests := keys
		if len(files) > 0 {
			if !selectsFiles[inv.Runner.Name] {
				return
			}
			tests = append(append([]string(nil), keys...), files...)
		}
		narrowed := familyPlan(inv, level, runner.Selection{Tests: tests})
		narrowed.Mutate, narrowed.Select = p.Mutate, p.Select
		*p = *narrowed
	}
}

// dropFiltered removes the tests a name filter skipped (Jest and Vitest
// report a test --testNamePattern left out as skipped): neither selected
// nor in a selected file, they are carried from the base instead.
func dropFiltered(r *testresult.Run, doc *footprint.Doc, sel *impact.Selection) {
	picked, files := map[string]bool{}, map[string]bool{}
	for _, k := range sel.Keys() {
		picked[k] = true
	}
	for _, f := range sel.Files {
		files[f] = true
	}
	kept := r.Cases[:0]
	for _, c := range r.Cases {
		if c.Status == testresult.Skip && !picked[c.ID] && !files[c.File] {
			delete(doc.Tests, c.ID)
			continue
		}
		kept = append(kept, c)
	}
	r.Cases = kept
}

// runSelected prepares and executes the plan, then reads its footprints
// (nil, and why, when it has none).
func runSelected(tree *Tree, opts Options, j *job, mr *ModuleReport, stderr io.Writer) (outcome, *footprint.Doc, string, error) {
	if err := os.MkdirAll(j.env.Out, 0o777); err != nil { // as run does: a plan without Prepare writes there too
		return outcome{}, nil, "", err
	}
	if err := prepareRun(j); err != nil {
		return outcome{}, nil, "", err
	}
	out := stderr
	if opts.Quiet {
		out = io.Discard
	}
	o := execute(j.env, j.plan, opts.Repeat, out, stderr, opts.Verbose)
	if j.plan.Footprints == nil || o.results == nil {
		return o, nil, "the plan has no per-test collector", nil
	}
	doc, err := j.plan.Footprints()
	if err != nil {
		return o, nil, err.Error(), nil
	}
	return o, doc, "", nil
}

// freshCoverage is the run's coverage in impact's shape.
func freshCoverage(c *Coverage) (map[string]*impact.FileCov, []impact.Method) {
	files := make(map[string]*impact.FileCov, len(c.Files))
	for p, f := range c.Files {
		g := f.Granularity
		if g == "" {
			g = c.Granularity
		}
		files[p] = &impact.FileCov{Granularity: g, Lines: f.Lines, Units: f.Units, Hit: f.Hit, Taken: f.Taken}
	}
	methods := make([]impact.Method, len(c.Methods))
	for i, m := range c.Methods {
		methods[i] = impact.Method{File: m.File, Name: m.Name, Line: m.Line, Covered: m.Covered, Missed: m.Missed}
	}
	return files, methods
}

// merge puts the carried tests, the merged coverage and the carried
// footprints into the outcome and the footprint doc.
func merge(o *outcome, doc *footprint.Doc, m *impact.Merged) {
	for _, t := range m.Tests {
		o.results.Cases = append(o.results.Cases, testresult.Case{ID: t.Key, Locator: t.Locator, File: t.File, Suite: t.Suite,
			Name: t.Name, Base: t.Base, Parent: t.Parent, Status: testresult.Status(t.Status), Duration: t.Duration, Failure: t.Failure})
		if t.Flaky {
			if o.flaky == nil {
				o.flaky = map[string]bool{}
			}
			o.flaky[t.Key] = true
		}
	}
	sort.Slice(o.results.Cases, func(a, b int) bool { return o.results.Cases[a].ID < o.results.Cases[b].ID })
	o.coverage.Files = make(map[string]*CoverageFile, len(m.Files))
	for p, f := range m.Files {
		o.coverage.Files[p] = &CoverageFile{Granularity: f.Granularity, Lines: f.Lines, Hit: f.Hit, Units: f.Units, Taken: f.Taken}
	}
	o.coverage.Methods = o.coverage.Methods[:0]
	for _, mm := range m.Methods {
		o.coverage.Methods = append(o.coverage.Methods, MethodCount{File: mm.File, Name: mm.Name, Line: mm.Line, Covered: mm.Covered, Missed: mm.Missed})
	}
	for id, t := range m.Footprints {
		doc.Tests[id] = t
	}
	for p, f := range m.Universe {
		if doc.Files[p] == nil {
			doc.Files[p] = f
		}
	}
}
