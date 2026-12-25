package mutate

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// demoTests stand in for pytest on addSource: test_pos is add(1, 2) == 3
// (lines 2-3), test_neg add(-1, 2) == 1 (lines 2 and 4), test_path checks
// its own path and fails in any copy of the project (bug 5's flask test).
type demoSuite struct {
	mu     sync.Mutex
	runs   [][]string // the tests each run selected (nil = all)
	cwds   []string
	cancel func() // called on the run numbered cancelAt
	at     int
	// flaky, when set, adds test_flaky to the suite; it fails when flaky
	// says so, given the source lines and whether the run selected tests
	// (called under mu, so it may count).
	flaky func(lines []string, selected bool) bool
	// timing, when set, is how long a run of the source lines takes and
	// whether it outlasts its timeout (called under mu, so it may count);
	// the report of a run cut short fails every test it ran.
	timing func(lines []string, timeout time.Duration) (seconds float64, timedOut bool)
	// timed, when set, is timing given the run's selected tests (nil = all)
	// too; it wins over timing.
	timed func(tests, lines []string, timeout time.Duration) (seconds float64, timedOut bool)
	// memory, when set, is what the memory guard did to a run of the
	// source lines with these limits (called under mu, so it may count): a
	// run killed over its limit or for the system's sake reports nothing.
	memory func(lines []string, lim Limits) (over, evicted bool)
	limits []Limits // the limits of each run
	// unnamed is a test a run that selects tests never reports, as if the
	// selection could not name it.
	unnamed string
}

const demoFile = "tests/test_demo.py"

func demoID(name string) string { return demoFile + "::" + name }

func (d *demoSuite) IsVerbose() bool { return false }

func (d *demoSuite) Run(_ context.Context, c Command, cwd string, lim Limits) CommandResult {
	src, _ := os.ReadFile(filepath.Join(cwd, "src", "demo.py"))
	lines := strings.Split(string(src), "\n")
	selected := map[string]bool{}
	for _, id := range c.Argv[2:] {
		selected[strings.TrimPrefix(id, demoFile+"::")] = true
	}
	names := []string{"test_neg", "test_path", "test_pos"}
	d.mu.Lock()
	d.runs = append(d.runs, c.Argv[2:])
	d.cwds = append(d.cwds, cwd)
	d.limits = append(d.limits, lim)
	n := len(d.runs)
	flaky := false
	if d.flaky != nil && (len(selected) == 0 || selected["test_flaky"]) {
		names = append(names, "test_flaky")
		flaky = d.flaky(lines, len(selected) > 0)
	}
	seconds, timedOut := 0.01, false
	switch {
	case d.timed != nil:
		seconds, timedOut = d.timed(c.Argv[2:], lines, lim.Timeout)
	case d.timing != nil:
		seconds, timedOut = d.timing(lines, lim.Timeout)
	}
	over, evicted := false, false
	if d.memory != nil {
		over, evicted = d.memory(lines, lim)
	}
	d.mu.Unlock()
	if over || evicted {
		_ = os.Remove(c.Argv[1])
		return CommandResult{Code: -9, OverMemory: over, Evicted: evicted, Seconds: seconds}
	}
	if d.cancel != nil && n == d.at {
		d.cancel()
	}
	fails := map[string]bool{
		"test_pos":   strings.Contains(lines[2], "a - b"),
		"test_neg":   strings.Contains(lines[3], "a - b"),
		"test_path":  strings.Contains(cwd, "/.coderefinery/"),
		"test_flaky": flaky,
	}
	var b strings.Builder
	b.WriteString(`<testsuites name="pytest tests"><testsuite name="pytest">`)
	code := 0
	for _, name := range names {
		if len(selected) > 0 && (!selected[name] || name == d.unnamed) {
			continue
		}
		b.WriteString(`<testcase classname="tests.test_demo" name="` + name + `" file="` + demoFile + `" time="0.01">`)
		if fails[name] || timedOut {
			b.WriteString(`<failure message="assert">boom</failure>`)
			code = 1
		}
		b.WriteString(`</testcase>`)
	}
	b.WriteString(`</testsuite></testsuites>`)
	_ = os.MkdirAll(filepath.Dir(c.Argv[1]), 0o777)
	_ = os.WriteFile(c.Argv[1], []byte(b.String()), 0o666)
	if timedOut {
		return CommandResult{Code: 124, TimedOut: true, Seconds: seconds}
	}
	return CommandResult{Code: code, Seconds: seconds}
}

// demoCommand is a plan whose argv is ["fake", results, tests...].
var demoCommand = &TestCommand{Tool: "pytest", Selects: true, Command: func(_, results string, tests []string) Command {
	return Command{Argv: append([]string{"fake", results}, tests...)}
}}

type demoStore struct {
	s                 *store.Store
	root              string
	snap              int64
	mod               int64
	results, cov, fps int64
	extra             []store.Test     // results rows beside the demo's three
	peaks             map[string]int64 // the footprints run's peak of each test (none = not measured)
}

// newDemoStore writes the project and the level 0/1 layers measure would
// have stored: every test passes in the real tree in 0.01 s, lines 1-4
// covered, footprints per test.
func newDemoStore(t *testing.T, footprints bool, extra ...store.Test) *demoStore {
	t.Helper()
	return newPeakedDemoStore(t, footprints, nil, extra...)
}

// newPeakedDemoStore is newDemoStore whose footprints run stores peaks.
func newPeakedDemoStore(t *testing.T, footprints bool, peaks map[string]int64, extra ...store.Test) *demoStore {
	t.Helper()
	root := tempRoot(t)
	writeFile(t, filepath.Join(root, "pyproject.toml"), "[tool.pytest.ini_options]\n")
	writeFile(t, filepath.Join(root, "src", "demo.py"), addSource)
	writeFile(t, filepath.Join(root, demoFile), "def test_pos(): pass\n")
	s, err := store.Open(context.Background(), root, store.Options{Tool: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	d := &demoStore{s: s, root: root, extra: extra, peaks: peaks}
	d.layers(t, addSource, footprints)
	return d
}

// layers stores a snapshot of source with its results, coverage and
// (optionally) footprints runs.
func (d *demoStore) layers(t *testing.T, source string, footprints bool) {
	t.Helper()
	ctx := context.Background()
	writeFile(t, filepath.Join(d.root, "src", "demo.py"), source)
	blob := gitBlob([]byte(source))
	lines := strings.Count(source, "\n")
	var tests []store.Test
	for _, name := range []string{"test_neg", "test_path", "test_pos"} {
		tests = append(tests, store.Test{Key: demoID(name), Locator: demoFile, File: demoFile, Name: name, Base: demoID(name), Status: store.TestPass,
			Duration: 0.01})
	}
	tests = append(tests, d.extra...)
	err := d.s.Update(ctx, func(tx *store.Tx) error {
		snap, err := tx.Snapshot("c", blob, false)
		if err != nil {
			return err
		}
		d.snap = snap.ID
		mod, err := tx.Module(".", "python", "pytest")
		if err != nil {
			return err
		}
		d.mod = mod.ID
		fv, err := tx.FileVersion("src/demo.py", blob, lines)
		if err != nil {
			return err
		}
		key := func(l store.Layer) store.RunKey {
			return store.RunKey{Module: mod.ID, Layer: l, InputHash: blob, Producer: 1}
		}
		rw, err := tx.NewRun(snap.ID, key(store.Results))
		if err == nil {
			err = rw.Tests(tests)
		}
		if err == nil {
			err = rw.Finish(store.RunOK, "", 1)
		}
		if err != nil {
			return err
		}
		d.results = rw.ID()
		if rw, err = tx.NewRun(snap.ID, key(store.Coverage)); err == nil {
			err = rw.Coverage([]store.FileCoverage{{FileVersion: fv, Exec: store.BitsRange(1, lines), Hit: store.BitsRange(1, lines)}})
		}
		if err == nil {
			err = rw.Finish(store.RunOK, "", 1)
		}
		if err != nil {
			return err
		}
		d.cov = rw.ID()
		d.fps = 0
		if !footprints {
			return nil
		}
		peaked := slices.Clone(tests)
		for i := range peaked {
			peaked[i].Peak = d.peaks[peaked[i].Key]
		}
		if rw, err = tx.NewRun(snap.ID, key(store.Footprints)); err == nil {
			err = rw.Tests(peaked)
		}
		if err == nil {
			err = rw.Footprints([]store.Footprint{
				{Test: demoID("test_pos"), FileVersion: fv, Lines: store.BitsOf(1, 2, 3)},
				{Test: demoID("test_neg"), FileVersion: fv, Lines: store.BitsOf(1, 2, 4)},
			})
		}
		if err == nil {
			err = rw.Finish(store.RunOK, "", 1)
		}
		d.fps = rw.ID()
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (d *demoStore) request(runner Runner, mode Mode) Request {
	return Request{Root: d.root, Snapshot: d.snap, Key: store.RunKey{Module: d.mod, InputHash: "in"}, Lang: "python",
		ModuleDir: d.root, Files: []File{{Path: "src/demo.py"}}, Mode: mode, Coverage: d.cov, Footprints: d.fps,
		Results: d.results, Command: demoCommand, MaxWorkers: 2, Runner: runner, Stderr: &strings.Builder{}, CanaryRepeats: 1}
}

// outcomesByLine is "<line> <description>" -> "<outcome> <killers or sentinel>".
func outcomesByLine(ms []Mutant) map[string]string {
	out := map[string]string{}
	for _, m := range ms {
		site := Site{Original: m.Original, Mutant: m.Replacement, Label: m.Label}
		v := string(m.Outcome)
		if m.Sentinel != "" {
			v += " " + m.Sentinel
		}
		if len(m.KilledBy) > 0 {
			v += " " + strings.Join(m.KilledBy, ",")
		}
		out[fmt.Sprint(m.Line)+" "+site.Description()] = v
	}
	return out
}

var demoWant = map[string]string{
	"2 > -> >=": "survived",
	"2 0 -> 1":  "survived",
	"3 + -> -":  "killed " + demoID("test_pos"),
	"4 + -> -":  "killed " + demoID("test_neg"),
}

func TestMeasureCreditsKillersAndExcludesWorkerUnstableTests(t *testing.T) {
	d := newDemoStore(t, false)
	suite := &demoSuite{}
	rep, err := Measure(context.Background(), d.s, d.request(suite, ModeAll))
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomesByLine(rep.Mutants); !reflect.DeepEqual(got, demoWant) {
		t.Fatalf("outcomes %v", got)
	}
	if !reflect.DeepEqual(rep.Unstable, []string{demoID("test_path")}) || rep.Failing != nil || rep.Status != store.RunOK {
		t.Fatalf("unstable %v failing %v status %s", rep.Unstable, rep.Failing, rep.Status)
	}
	if !strings.Contains(rep.Note, "1 worker-unstable test(s) not credited: "+demoID("test_path")) {
		t.Fatalf("note %q", rep.Note)
	}
	if rep.Ran != 4 || rep.Killed != 2 || rep.Survived != 2 || rep.Carried != 0 || rep.Uncovered != 0 {
		t.Fatalf("counts %+v", rep)
	}
	// canary and its repeat + one full run per mutant + the killers on
	// unmutated code once per worker (confirmKills), every one inside a
	// worker; no kill is run again: no footprints to doubt it with, and its
	// killers have no flaky history
	if len(suite.runs) != 8 {
		t.Fatalf("runs %d: %v", len(suite.runs), suite.runs)
	}
	killers := 0
	for _, sel := range suite.runs {
		if reflect.DeepEqual(sel, []string{demoID("test_neg"), demoID("test_pos")}) {
			killers++
		}
	}
	if killers != 2 {
		t.Fatalf("the killers ran %d times on unmutated code, want once per worker: %v", killers, suite.runs)
	}
	for _, cwd := range suite.cwds {
		if !strings.HasPrefix(cwd, filepath.Join(d.root, ".coderefinery", "work", "workers")+"/") {
			t.Fatalf("a run outside the workers: %s", cwd)
		}
	}
	if discover.Exists(filepath.Join(d.root, ".coderefinery", "work", "workers")) {
		t.Error("workers are removed when the run ends")
	}
	for _, i := range []string{"0", "1"} {
		if tmp := workerTempPath(filepath.Join(d.root, ".coderefinery", "work", "workers", i)); discover.Exists(tmp) {
			t.Errorf("worker %s's temp dir %s is removed when the run ends", i, tmp)
		}
	}
	if src := readFile(t, filepath.Join(d.root, "src", "demo.py")); src != addSource {
		t.Errorf("the real source is never written: %q", src)
	}

	// what was stored equals the report
	stored, err := d.s.Mutants(context.Background(), rep.Run)
	if err != nil {
		t.Fatal(err)
	}
	reported := make([]store.Mutant, len(rep.Mutants))
	for i, m := range rep.Mutants {
		reported[i] = m.Mutant
	}
	sort.Slice(stored, func(i, j int) bool { return stored[i].StartByte < stored[j].StartByte })
	if !reflect.DeepEqual(stored, reported) {
		t.Fatalf("stored %+v\nreported %+v", stored, reported)
	}
	tests, _ := d.s.Tests(context.Background(), rep.Run)
	if len(tests) != 1 || tests[0].Key != demoID("test_path") || tests[0].Failure != "worker-unstable: assert\nboom" || tests[0].Status != store.TestFail {
		t.Fatalf("worker-unstable rows %+v", tests)
	}
	funcs, _ := d.s.MutantFuncs(context.Background(), rep.Run)
	if len(funcs) != 1 {
		t.Fatalf("funcs %+v", funcs)
	}
	for _, f := range funcs {
		if f.Path != "src/demo.py" || f.Namespace != "demo" || f.Form != "defn/add" || f.Name != "add" || len(f.Digest) != 64 {
			t.Fatalf("func %+v", f)
		}
	}
	runs, _ := d.s.Runs(context.Background(), d.snap)
	var layers []string
	for _, r := range runs {
		layers = append(layers, string(r.Key.Layer))
	}
	if !reflect.DeepEqual(layers, []string{"coverage", "mutants", "results"}) {
		t.Fatalf("snapshot runs %v", layers)
	}
}

// Without the canary every mutant would be "killed" by test_path: the
// counterfactual, so the exclusion is what keeps line 2's survivors.
func TestWithoutTheCanaryAWorkerOnlyFailureKillsEverything(t *testing.T) {
	d := newDemoStore(t, false)
	g := &groupPlan{tc: *demoCommand, cwd: d.root, moduleRel: ".", canary: &canary{clean: true, excluded: map[string]bool{}}}
	e := &engine{root: d.root, runner: &demoSuite{}}
	worker := filepath.Join(d.root, ".coderefinery", "work", "workers", "0")
	if err := mirror(worker, d.root, nil); err != nil {
		t.Fatal(err)
	}
	defer store.ClearWork(d.root, store.Workers)
	if o := e.decide(g, worker, nil, runLimits{suite: Limits{Timeout: time.Second}}, nil); o.status != store.Killed || !reflect.DeepEqual(o.by, []string{demoID("test_path")}) {
		t.Fatalf("unmutated worker: %+v", o)
	}
	g.canary.excluded[demoID("test_path")] = true
	g.canary.clean = false
	if o := e.decide(g, worker, nil, runLimits{suite: Limits{Timeout: time.Second}}, nil); o.status != store.Survived {
		t.Fatalf("excluded: %+v", o)
	}
}

func TestNarrowingRunsCoveringTestsAndMatchesTheFullSuite(t *testing.T) {
	full := newDemoStore(t, false)
	fullRep, err := Measure(context.Background(), full.s, full.request(&demoSuite{}, ModeAll))
	if err != nil {
		t.Fatal(err)
	}
	d := newDemoStore(t, true)
	suite := &demoSuite{}
	rep, err := Measure(context.Background(), d.s, d.request(suite, ModeAll))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := outcomesByLine(rep.Mutants), outcomesByLine(fullRep.Mutants); !reflect.DeepEqual(got, want) || !reflect.DeepEqual(got, demoWant) {
		t.Fatalf("narrowed %v\nfull %v", got, want)
	}
	selections := map[string]int{}
	for _, sel := range suite.runs {
		selections[strings.Join(sel, " ")]++
	}
	// the canary, its repeat and 2 confirmations of line 2's survivors run
	// everything; line 2's narrowed runs select both tests, line 3 test_pos,
	// line 4 test_neg; the killers (both tests) run on unmutated code once
	// per worker; no kill runs again: each was made by a test that covers it
	want := map[string]int{"": 4, demoID("test_neg") + " " + demoID("test_pos"): 4, demoID("test_pos"): 1, demoID("test_neg"): 1}
	if !reflect.DeepEqual(selections, want) {
		t.Fatalf("selections %v", selections)
	}
	for _, m := range rep.Mutants {
		if m.Narrowed != (m.Outcome == store.Killed) {
			t.Errorf("narrowed flag of %d %s: %v", m.Line, m.Outcome, m.Narrowed)
		}
	}
}

func TestChangedModeCarriesKillsOfUnchangedFunctions(t *testing.T) {
	d := newDemoStore(t, false)
	first, err := Measure(context.Background(), d.s, d.request(&demoSuite{}, ModeChanged))
	if err != nil {
		t.Fatal(err)
	}
	if first.Carried != 0 || first.Ran != 4 {
		t.Fatalf("first %+v", first)
	}
	suite := &demoSuite{}
	again, err := Measure(context.Background(), d.s, d.request(suite, ModeChanged))
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomesByLine(again.Mutants); !reflect.DeepEqual(got, demoWant) {
		t.Fatalf("outcomes %v", got)
	}
	// the two kills are carried from the first run's rows; the survivors
	// re-run (the canary, its repeat and 2)
	ids := map[int64]bool{}
	for _, m := range first.Mutants {
		if m.Outcome == store.Killed {
			ids[m.ID] = true
		}
	}
	for _, m := range again.Mutants {
		if (m.CarriedFrom != 0) != (m.Outcome == store.Killed) || m.CarriedFrom != 0 && !ids[m.CarriedFrom] {
			t.Errorf("line %d %s carried from %d", m.Line, m.Outcome, m.CarriedFrom)
		}
	}
	if again.Carried != 2 || again.Ran != 2 || len(suite.runs) != 4 {
		t.Fatalf("carried %d ran %d runs %d", again.Carried, again.Ran, len(suite.runs))
	}

	// a line added above moves every byte offset, the digest stays: still carried
	shifted := "import os\n" + addSource
	d.layers(t, shifted, false)
	suite = &demoSuite{}
	moved, err := Measure(context.Background(), d.s, d.request(suite, ModeChanged))
	if err != nil {
		t.Fatal(err)
	}
	if moved.Carried != 2 {
		t.Fatalf("an edit outside the function keeps its kills: %+v", moved.Mutants)
	}

	// editing the function re-runs all of it
	edited := strings.Replace(shifted, "return a + b\n    return", "return a + b  # x\n    return", 1)
	d.layers(t, edited, false)
	suite = &demoSuite{}
	changed, err := Measure(context.Background(), d.s, d.request(suite, ModeChanged))
	if err != nil {
		t.Fatal(err)
	}
	if changed.Carried != 0 || changed.Ran != 4 {
		t.Fatalf("a changed function re-runs: carried %d ran %d", changed.Carried, changed.Ran)
	}

	// --mutants=all never carries
	all, err := Measure(context.Background(), d.s, d.request(&demoSuite{}, ModeAll))
	if err != nil || all.Carried != 0 {
		t.Fatalf("all carried %d %v", all.Carried, err)
	}
}

func TestACarriedKillNeedsItsKillerToStillExist(t *testing.T) {
	d := newDemoStore(t, false)
	if _, err := Measure(context.Background(), d.s, d.request(&demoSuite{}, ModeChanged)); err != nil {
		t.Fatal(err)
	}
	e := &engine{req: Request{Results: 1}, results: map[string]store.Test{demoID("test_pos"): {}}}
	if !e.killersExist(store.Mutant{KilledBy: []string{demoID("test_pos")}}) ||
		e.killersExist(store.Mutant{KilledBy: []string{demoID("test_gone")}}) {
		t.Fatal("killers")
	}
}

func TestAnInterruptedRunWritesNothing(t *testing.T) {
	d := newDemoStore(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	suite := &demoSuite{cancel: cancel, at: 2} // canary, then the first mutant cancels
	req := d.request(suite, ModeAll)
	req.MaxWorkers = 1
	_, err := Measure(ctx, d.s, req)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	if _, ok, err := d.s.LatestRun(context.Background(), d.mod, 0, store.Mutants); ok || err != nil {
		t.Fatalf("a mutants run was written: %v %v", ok, err)
	}
	if discover.Exists(filepath.Join(d.root, ".coderefinery", "work", "workers")) {
		t.Error("workers are removed on an interrupted run too")
	}
	// the next run starts from a clean slate and stores everything
	rep, err := Measure(context.Background(), d.s, d.request(&demoSuite{}, ModeChanged))
	if err != nil || len(rep.Mutants) != 4 || rep.Carried != 0 {
		t.Fatalf("after interruption: %v %+v", err, rep)
	}
}

func TestUncoveredAndLinesFollowTheCoverageLayer(t *testing.T) {
	d := newDemoStore(t, false)
	req := d.request(&demoSuite{}, ModeAll)
	req.Coverage = 0
	rep, err := Measure(context.Background(), d.s, req)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Uncovered != 4 || rep.Ran != 0 || !strings.Contains(rep.Note, "no coverage layer") {
		t.Fatalf("no coverage: %+v", rep)
	}
	req.IncludeUncovered = true
	req.Lines = map[int]bool{3: true}
	rep, err = Measure(context.Background(), d.s, req)
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomesByLine(rep.Mutants); !reflect.DeepEqual(got, map[string]string{"3 + -> -": "killed " + demoID("test_pos")}) {
		t.Fatalf("--lines 3: %v", got)
	}
	// a file whose blob differs from the measured version is uncovered
	writeFile(t, filepath.Join(d.root, "src", "demo.py"), addSource+"\n")
	req = d.request(&demoSuite{}, ModeAll)
	rep, err = Measure(context.Background(), d.s, req)
	if err != nil || rep.Uncovered != 4 || !strings.Contains(rep.Note, "src/demo.py: no coverage for this version") {
		t.Fatalf("stale coverage: %v %+v", err, rep)
	}
}

func TestACanaryWithNoReportIsAModuleError(t *testing.T) {
	d := newDemoStore(t, false)
	req := d.request(runnerFunc(func(Command, string, Limits) CommandResult { return CommandResult{Code: 2} }), ModeAll)
	rep, err := Measure(context.Background(), d.s, req)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != store.RunError || !strings.Contains(rep.Note, "canary (module) wrote no test report") || rep.Ran != 0 {
		t.Fatalf("%+v", rep)
	}
}

// mutants.confirm-survivors false: a narrowed survivor is kept without the
// full-suite re-run (only the canary and its repeat run everything), and it
// says so.
func TestSurvivorsCanSkipTheFullSuiteConfirmation(t *testing.T) {
	d := newDemoStore(t, true)
	suite := &demoSuite{}
	req := d.request(suite, ModeAll)
	req.NoConfirmSurvivors = true
	rep, err := Measure(context.Background(), d.s, req)
	if err != nil {
		t.Fatal(err)
	}
	full := 0
	for _, sel := range suite.runs {
		if len(sel) == 0 {
			full++
		}
	}
	if full != 2 {
		t.Fatalf("%d full-suite runs, want the canary's and its repeat's only: %v", full, suite.runs)
	}
	for _, m := range rep.Mutants {
		if m.Outcome != store.Uncovered && !m.Narrowed {
			t.Errorf("line %d %s ran unnarrowed", m.Line, m.Outcome)
		}
	}
	// smoke: the demo's verdicts hold here (its survivors survive the full suite too)
	if got := outcomesByLine(rep.Mutants); !reflect.DeepEqual(got, demoWant) {
		t.Fatalf("outcomes %v", got)
	}
}

// failsOnceOn is a flaky hook: test_flaky fails the first time a full-suite
// run sees the source line holding text, and passes otherwise.
func failsOnceOn(line int, text string) func([]string, bool) bool {
	seen := false
	return func(lines []string, selected bool) bool {
		if selected || seen || !strings.Contains(lines[line-1], text) {
			return false
		}
		seen = true
		return true
	}
}

// flakyRows is the mutants run's flaky test rows, by key: their Failure.
func flakyRows(t *testing.T, d *demoStore, run int64) map[string]string {
	t.Helper()
	tests, err := d.s.Tests(context.Background(), run)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, tt := range tests {
		if tt.Flaky {
			out[tt.Key] = tt.Failure
		}
	}
	return out
}

// Final benchmark 2026-11-09, bug 2, the ripgrep shape: a test outside a
// site's footprints fails at random in the full-suite confirmation of a
// narrowed survivor. Without the check it is the mutant's only killer; with
// it the kill (outside every footprint: doubted) is run again with its
// killers only, test_flaky passes and loses that kill, and the mutant, run
// again without it, survives as it does in a deterministic suite. It is not
// flaky: it never failed on unmutated code (a kill that does not happen
// twice may be the mutant's randomness as much as the test's).
func TestAKillByATestThatFailsAtRandomIsNotCredited(t *testing.T) {
	d := newDemoStore(t, true)
	req := d.request(&demoSuite{flaky: failsOnceOn(2, "a >= 0")}, ModeAll)
	req.NoConfirmKills = true
	before, err := Measure(context.Background(), d.s, req)
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomesByLine(before.Mutants)["2 > -> >="]; got != "killed "+demoID("test_flaky") || before.Flaky != nil {
		t.Fatalf("smoke: without the check the random failure kills line 2's >=: %q, flaky %v", got, before.Flaky)
	}

	d = newDemoStore(t, true)
	suite := &demoSuite{flaky: failsOnceOn(2, "a >= 0")}
	rep, err := Measure(context.Background(), d.s, d.request(suite, ModeAll))
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomesByLine(rep.Mutants); !reflect.DeepEqual(got, demoWant) {
		t.Fatalf("outcomes %v, want %v", got, demoWant)
	}
	if rep.Flaky != nil || rep.Killed != 2 || rep.Survived != 2 {
		t.Fatalf("flaky %v killed %d survived %d", rep.Flaky, rep.Killed, rep.Survived)
	}
	if !strings.Contains(rep.Note, "1 kill(s) not confirmed: the killer passed when its mutant ran again with its killers only") {
		t.Fatalf("note %q", rep.Note)
	}
	if got := flakyRows(t, d, rep.Run); len(got) != 0 {
		t.Fatalf("stored flaky rows %v, want none", got)
	}
	reruns := 0
	for _, sel := range suite.runs {
		if reflect.DeepEqual(sel, []string{demoID("test_flaky")}) {
			reruns++
		}
	}
	if reruns != 1 {
		t.Errorf("the kill ran again %d times with its killer only, want once: %v", reruns, suite.runs)
	}
}

// A killer that fails on unmutated code when the killers run again in each
// worker (here its third unmutated run: the canary and its repeat pass it)
// is flaky: its kill of line 3 is dropped, and test_pos, which kills it for
// real, keeps it. Its kill is not run again (test_pos kills it too, and no
// footprint can doubt it): the unmutated run alone takes the credit away.
func TestAKillerThatFailsOnUnmutatedCodeIsNotCredited(t *testing.T) {
	d := newDemoStore(t, false)
	unmutated := 0
	suite := &demoSuite{flaky: func(lines []string, _ bool) bool {
		if strings.Join(lines, "\n") == addSource {
			unmutated++
			return unmutated == 3 // the canary and its repeat pass it
		}
		return strings.Contains(lines[2], "a - b")
	}}
	rep, err := Measure(context.Background(), d.s, d.request(suite, ModeAll))
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomesByLine(rep.Mutants); !reflect.DeepEqual(got, demoWant) {
		t.Fatalf("outcomes %v, want %v", got, demoWant)
	}
	want := map[string]string{demoID("test_flaky"): "flaky: fails on unmutated code"}
	if got := flakyRows(t, d, rep.Run); !reflect.DeepEqual(got, want) || !reflect.DeepEqual(rep.Flaky, []string{demoID("test_flaky")}) {
		t.Fatalf("flaky rows %v report %v, want %v", got, rep.Flaky, want)
	}
	if unmutated != 4 {
		t.Errorf("unmutated runs of test_flaky: %d, want the canary, its repeat and one per worker", unmutated)
	}
}

// A test that fails in one of the canary's unmutated runs and passes in the
// other (the canary repeat, mutants.canary-repeats) is flaky before any
// mutant runs: never selected, never credited, listed as flaky (not
// worker-unstable, whichever of the two failed it). With no repeat the
// canary alone fails it, and it reads as worker-unstable: the smoke run.
func TestATestThatVariesBetweenTheCanaryRunsIsNeverCredited(t *testing.T) {
	flakySuite := func() *demoSuite {
		unmutated := 0
		return &demoSuite{flaky: func(lines []string, _ bool) bool {
			if strings.Join(lines, "\n") == addSource {
				unmutated++
				return unmutated == 1 // one of the two concurrent canary runs
			}
			return strings.Contains(lines[3], "a - b") // a real kill of line 4, beside test_neg
		}}
	}
	d := newDemoStore(t, false)
	req := d.request(flakySuite(), ModeAll)
	req.CanaryRepeats = 0
	smoke, err := Measure(context.Background(), d.s, req)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(smoke.Unstable, []string{demoID("test_flaky"), demoID("test_path")}) || smoke.Flaky != nil {
		t.Fatalf("smoke: without the repeat the canary alone fails test_flaky, which reads as worker-unstable: unstable %v flaky %v",
			smoke.Unstable, smoke.Flaky)
	}

	d = newDemoStore(t, false)
	suite := flakySuite()
	rep, err := Measure(context.Background(), d.s, d.request(suite, ModeAll))
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomesByLine(rep.Mutants); !reflect.DeepEqual(got, demoWant) {
		t.Fatalf("outcomes %v, want %v (line 4 killed by test_neg only)", got, demoWant)
	}
	want := map[string]string{demoID("test_flaky"): "flaky: failed on unmutated code in one canary run, passed in another"}
	if got := flakyRows(t, d, rep.Run); !reflect.DeepEqual(got, want) {
		t.Fatalf("flaky rows %v, want %v", got, want)
	}
	if !reflect.DeepEqual(rep.Unstable, []string{demoID("test_path")}) || !reflect.DeepEqual(rep.Flaky, []string{demoID("test_flaky")}) {
		t.Fatalf("unstable %v flaky %v: test_path fails in every worker run, test_flaky in one", rep.Unstable, rep.Flaky)
	}
	for _, sel := range suite.runs {
		if slices.Contains(sel, demoID("test_flaky")) {
			t.Fatalf("a flaky test is never selected: %v", suite.runs)
		}
	}
}

// A kill whose only killer has a flaky row in the store (an earlier run of
// the suite caught it failing at random) is run again with its killer only:
// test_flaky, which fails once in a full-suite run of line 2's >=, passes
// there and loses the kill; line 2's >= survives. Without that history the
// kill is not doubted (no footprints, a killer the results know, passing on
// unmutated code) and is credited: the smoke run.
func TestAKillWhoseOnlyKillerHasAFlakyHistoryRunsAgain(t *testing.T) {
	known := store.Test{Key: demoID("test_flaky"), Locator: demoFile, File: demoFile, Name: "test_flaky", Base: demoID("test_flaky"), Status: store.TestPass}
	d := newDemoStore(t, false, known)
	smoke, err := Measure(context.Background(), d.s, d.request(&demoSuite{flaky: failsOnceOn(2, "a >= 0")}, ModeAll))
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomesByLine(smoke.Mutants)["2 > -> >="]; got != "killed "+demoID("test_flaky") || smoke.Flaky != nil {
		t.Fatalf("smoke: with no history the random failure is credited: %q, flaky %v", got, smoke.Flaky)
	}

	d = newDemoStore(t, false, known)
	unmutated := 0
	history := &demoSuite{flaky: func(lines []string, _ bool) bool { // varies between the canary runs: a flaky row
		if strings.Join(lines, "\n") == addSource {
			unmutated++
			return unmutated == 1
		}
		return false
	}}
	first, err := Measure(context.Background(), d.s, d.request(history, ModeAll))
	if err != nil || !reflect.DeepEqual(first.Flaky, []string{demoID("test_flaky")}) {
		t.Fatalf("the history run: %v, flaky %v", err, first.Flaky)
	}
	suite := &demoSuite{flaky: failsOnceOn(2, "a >= 0")}
	rep, err := Measure(context.Background(), d.s, d.request(suite, ModeAll))
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomesByLine(rep.Mutants); !reflect.DeepEqual(got, demoWant) {
		t.Fatalf("outcomes %v, want %v", got, demoWant)
	}
	if !strings.Contains(rep.Note, "1 kill(s) not confirmed") || rep.Flaky != nil {
		t.Fatalf("note %q flaky %v", rep.Note, rep.Flaky)
	}
	reruns := 0
	for _, sel := range suite.runs {
		if reflect.DeepEqual(sel, []string{demoID("test_flaky")}) {
			reruns++
		}
	}
	if reruns != 1 {
		t.Errorf("the doubted kill ran again %d times with its killer only, want once: %v", reruns, suite.runs)
	}
}

// Benchmark v0.2.0, finding 2 (bytes): a mutant with undefined behaviour
// (a pointer tag flipped in unsafe code) crashes a random subset of its
// killers. Its kill runs again (here: its only killer has no row in the
// measured results, a suspect), test_flaky passes this time: it loses that
// kill only. It is a deterministic test (it never fails on unmutated code),
// so it is not flaky and keeps its kill of line 4, which it makes every
// time. Before the fix it was flaky and lost every kill of the run.
func TestAKillThatDoesNotHappenTwiceCostsTheKillerThatKillOnly(t *testing.T) {
	d := newDemoStore(t, false)
	ub := 0
	suite := &demoSuite{flaky: func(lines []string, _ bool) bool {
		switch {
		case strings.Contains(lines[1], "a >= 0"): // the undefined behaviour: fails the first time only
			ub++
			return ub == 1
		case strings.Contains(lines[3], "a - b"): // a real kill, every time
			return true
		}
		return false
	}}
	rep, err := Measure(context.Background(), d.s, d.request(suite, ModeAll))
	if err != nil {
		t.Fatal(err)
	}
	want := maps.Clone(demoWant)
	want["4 + -> -"] = "killed " + demoID("test_flaky") + "," + demoID("test_neg")
	if got := outcomesByLine(rep.Mutants); !reflect.DeepEqual(got, want) {
		t.Fatalf("outcomes %v, want %v", got, want)
	}
	if rep.Flaky != nil || len(flakyRows(t, d, rep.Run)) != 0 || !strings.Contains(rep.Note, "1 kill(s) not confirmed") {
		t.Fatalf("flaky %v note %q: a kill that does not happen twice is not a flaky test", rep.Flaky, rep.Note)
	}
	if ub != 3 {
		t.Errorf("line 2's >= ran %d times, want 3: its run, its kill again, and once more without test_flaky", ub)
	}
}

// A doubted kill's re-run that does not report its killer (the selection
// could not name it) is no verdict: the killer keeps the kill. Here
// test_flaky kills line 2's >= in every full-suite run (outside every
// footprint: the kill is doubted) and the selected re-run never lists it.
func TestAKillerTheReRunDoesNotReportKeepsItsKill(t *testing.T) {
	d := newDemoStore(t, true)
	suite := &demoSuite{unnamed: "test_flaky", flaky: func(lines []string, selected bool) bool {
		return !selected && strings.Contains(lines[1], "a >= 0")
	}}
	rep, err := Measure(context.Background(), d.s, d.request(suite, ModeAll))
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomesByLine(rep.Mutants)["2 > -> >="]; got != "killed "+demoID("test_flaky") || rep.Flaky != nil {
		t.Fatalf("line 2's >=: %q, flaky %v: a killer the re-run does not report keeps its kill", got, rep.Flaky)
	}
	reran := false
	for _, sel := range suite.runs {
		reran = reran || reflect.DeepEqual(sel, []string{demoID("test_flaky")})
	}
	if !reran {
		t.Fatalf("smoke: the kill (outside every footprint) is doubted and runs again: %v", suite.runs)
	}
}

// A test the measured results fail that passes in the canary fails at
// random on unmutated code: it is never credited, from the first mutant.
func TestATestTheResultsFailIsNeverCreditedWhenTheCanaryPassesIt(t *testing.T) {
	d := newDemoStore(t, false, store.Test{Key: demoID("test_flaky"), Locator: demoFile, File: demoFile, Name: "test_flaky",
		Base: demoID("test_flaky"), Status: store.TestFail, Failure: "boom"})
	suite := &demoSuite{flaky: func(lines []string, _ bool) bool { return strings.Contains(lines[3], "a - b") }}
	rep, err := Measure(context.Background(), d.s, d.request(suite, ModeAll))
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomesByLine(rep.Mutants); !reflect.DeepEqual(got, demoWant) {
		t.Fatalf("outcomes %v, want %v (line 4 killed by test_neg only)", got, demoWant)
	}
	want := map[string]string{demoID("test_flaky"): "flaky: failed in the measured results, passed in the canary"}
	if got := flakyRows(t, d, rep.Run); !reflect.DeepEqual(got, want) {
		t.Fatalf("flaky rows %v, want %v", got, want)
	}
	for _, sel := range suite.runs {
		if len(sel) > 0 && slices.Contains(sel, demoID("test_flaky")) {
			t.Fatalf("a flaky test is never selected again: %v", suite.runs)
		}
	}
}

// slowMutants is a timing hook: unmutated code runs in 0.01s, a mutant in
// 0.5s (it rebuilds, beside the other workers), and the mutant of line 2
// holding text outlasts the timeout of its first run (load) or of every run
// (forever). timeouts records the timeout of each of that mutant's runs.
func slowMutants(text string, forever bool, timeouts *[]time.Duration) func([]string, time.Duration) (float64, bool) {
	return func(lines []string, timeout time.Duration) (float64, bool) {
		switch {
		case strings.Join(lines, "\n") == addSource:
			return 0.01, false
		case strings.Contains(lines[1], text):
			*timeouts = append(*timeouts, timeout)
			if forever || len(*timeouts) == 1 {
				return timeout.Seconds(), true
			}
		}
		return 0.5, false
	}
}

// A mutant whose first run outlasts the timeout under load (the canary's
// 0.01s gives the 2s minimum; the mutants take 0.5s) but ends when it runs
// again with the timeout raised to 10 x the mutants' median run (5s) is
// not a kill by timeout: line 2's >= survives, as it does without load.
func TestAMutantThatEndsWhenRunAgainIsNotKilledByTimeout(t *testing.T) {
	d := newDemoStore(t, false)
	var timeouts []time.Duration
	rep, err := Measure(context.Background(), d.s, d.request(&demoSuite{timing: slowMutants("a >= 0", false, &timeouts)}, ModeAll))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(timeouts, []time.Duration{2 * time.Second, 5 * time.Second}) {
		t.Fatalf("smoke: line 2's >= ran with timeouts %v, want 2s (timed out) then 5s", timeouts)
	}
	if got := outcomesByLine(rep.Mutants); !reflect.DeepEqual(got, demoWant) {
		t.Fatalf("outcomes %v, want %v", got, demoWant)
	}
	if rep.Killed != 2 || rep.Survived != 2 || rep.Flaky != nil {
		t.Fatalf("killed %d survived %d flaky %v", rep.Killed, rep.Survived, rep.Flaky)
	}
	if !strings.Contains(rep.Note, "1 <timeout> kill(s) not confirmed: the mutant ended when run again with a 5s timeout") {
		t.Fatalf("note %q", rep.Note)
	}
}

// A mutant that outlasts the raised timeout too never ends: it stays a
// kill by timeout, after one more run.
func TestAMutantThatTimesOutAgainIsKilledByTimeout(t *testing.T) {
	d := newDemoStore(t, false)
	var timeouts []time.Duration
	rep, err := Measure(context.Background(), d.s, d.request(&demoSuite{timing: slowMutants("a >= 0", true, &timeouts)}, ModeAll))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(timeouts, []time.Duration{2 * time.Second, 5 * time.Second}) {
		t.Fatalf("smoke: line 2's >= ran with timeouts %v, want 2s then 5s, both timed out", timeouts)
	}
	want := maps.Clone(demoWant)
	want["2 > -> >="] = "killed " + store.SentinelTimeout
	if got := outcomesByLine(rep.Mutants); !reflect.DeepEqual(got, want) {
		t.Fatalf("outcomes %v, want %v", got, want)
	}
	if rep.Killed != 3 || rep.Survived != 1 || strings.Contains(rep.Note, "not confirmed") {
		t.Fatalf("killed %d survived %d, note %q", rep.Killed, rep.Survived, rep.Note)
	}
}

// Benchmark v0.2.0 (flask, bytes): with --min-timeout far above the
// mutants' runs (here 30 s against 0.5 s: 10 x the median is 5 s), the
// confirmation could only wait for the same timeout again, so a mutant that
// never ends runs once and is a kill by timeout. The smoke run: with the
// 2 s minimum the timeout is raised to 5 s and the mutant runs twice.
func TestATimeoutTheConfirmationCannotRaiseIsNotRunAgain(t *testing.T) {
	d := newDemoStore(t, false)
	var timeouts []time.Duration
	req := d.request(&demoSuite{timing: slowMutants("a >= 0", true, &timeouts)}, ModeAll)
	req.MinTimeout = 30
	rep, err := Measure(context.Background(), d.s, req)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(timeouts, []time.Duration{30 * time.Second}) {
		t.Fatalf("line 2's >= ran with timeouts %v, want once, 30s", timeouts)
	}
	want := maps.Clone(demoWant)
	want["2 > -> >="] = "killed " + store.SentinelTimeout
	if got := outcomesByLine(rep.Mutants); !reflect.DeepEqual(got, want) {
		t.Fatalf("outcomes %v, want %v", got, want)
	}
	timeouts = nil
	d = newDemoStore(t, false)
	if _, err := Measure(context.Background(), d.s, d.request(&demoSuite{timing: slowMutants("a >= 0", true, &timeouts)}, ModeAll)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(timeouts, []time.Duration{2 * time.Second, 5 * time.Second}) {
		t.Fatalf("smoke: with a raisable timeout it runs again: %v", timeouts)
	}
}

// The killers' run on unmutated code (confirmKills) is cut short by the
// timeout under load, and its report fails the tests it was running: no
// verdict, so neither killer is flaky and both keep their kills.
func TestAKillerWhoseUnmutatedRunTimesOutIsNotFlaky(t *testing.T) {
	d := newDemoStore(t, false)
	cut := 0
	suite := &demoSuite{timing: func(lines []string, timeout time.Duration) (float64, bool) {
		if strings.Join(lines, "\n") == addSource && timeout > 0 { // the canary runs with no timeout
			cut++
			return timeout.Seconds(), true
		}
		return 0.01, false
	}}
	rep, err := Measure(context.Background(), d.s, d.request(suite, ModeAll))
	if err != nil {
		t.Fatal(err)
	}
	if cut != 2 {
		t.Fatalf("smoke: %d unmutated runs cut short, want the killers' run in each worker", cut)
	}
	if got := outcomesByLine(rep.Mutants); !reflect.DeepEqual(got, demoWant) {
		t.Fatalf("outcomes %v, want %v", got, demoWant)
	}
	if got := flakyRows(t, d, rep.Run); len(got) != 0 || rep.Flaky != nil {
		t.Fatalf("flaky rows %v report %v, want none", got, rep.Flaky)
	}
}
