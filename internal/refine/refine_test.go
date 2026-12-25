package refine

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testreport"
)

// A Go module measured with mutants, written straight into a store: the
// algo package with a fuzz target whose corpus seeds are cases of their
// own, a table test and one test the canary found worker-unstable.
const algoGo = `package algo

func Match(a, b string) bool {
	if len(a) > len(b) {
		return false
	}
	return a == b
}
`

type world struct {
	root   string
	ctx    context.Context
	digest string // seed's clamp digest ("" = "d"): a new one is a changed clamp
}

func newWorld(t *testing.T) *world {
	t.Helper()
	root := t.TempDir()
	write(t, root, "go.mod", "module m\n\ngo 1.22\n")
	write(t, root, "algo/algo.go", algoGo)
	write(t, root, "algo/algo_test.go", "package algo\n")
	return &world{root: root, ctx: context.Background()}
}

func write(t *testing.T, root, rel, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o666); err != nil {
		t.Fatal(err)
	}
}

type measured struct {
	tests    []store.Test
	logs     []store.Log // what the results run's tests logged
	producer int         // the results run's producer (0: one that captures logs)
	mutants  []store.Mutant
	unstable []store.Test
	failed   map[store.Layer]string // layers stored as error runs with this note (measure's Missing)
}

// store writes one complete snapshot of the world's tree with the given
// results and mutants layers (mutants nil: level 0 only).
func (w *world) store(t *testing.T, m measured) {
	t.Helper()
	tree, err := measure.ReadTree(w.root)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(w.ctx, w.root, store.Options{Tool: "vtest"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	err = s.Update(w.ctx, func(tx *store.Tx) error {
		snap, err := tx.Snapshot(tree.Commit, tree.Hash, tree.Dirty)
		if err != nil {
			return err
		}
		mod, err := tx.Module(".", "go", "go")
		if err != nil {
			return err
		}
		producer := m.producer
		if producer == 0 {
			producer = store.LogsProducer
		}
		rw, err := tx.NewRun(snap.ID, store.RunKey{Module: mod.ID, Layer: store.Results, InputHash: "h", Producer: producer, Options: "{}"})
		if err != nil {
			return err
		}
		if err := rw.Tests(m.tests); err != nil {
			return err
		}
		if err := rw.Logs(m.logs); err != nil {
			return err
		}
		if err := rw.Finish(store.RunOK, "", 1); err != nil {
			return err
		}
		if m.mutants != nil {
			fv, err := tx.FileVersion("algo/algo.go", tree.Blobs["algo/algo.go"], 7)
			if err != nil {
				return err
			}
			fns := []store.Func{{FileVersion: fv, Namespace: "algo", Name: "Match", Form: "defn/Match", StartLine: 3, EndLine: 8,
				StartByte: 14, EndByte: 100, Complexity: 2, Digest: "d"}}
			if err := tx.Funcs(fns); err != nil {
				return err
			}
			for i := range m.mutants {
				m.mutants[i].Func = fns[0].ID
			}
			rw, err := tx.NewRun(snap.ID, store.RunKey{Module: mod.ID, Layer: store.Mutants, InputHash: "h", Producer: 1, Options: "{}"})
			if err != nil {
				return err
			}
			if err := rw.Tests(m.unstable); err != nil {
				return err
			}
			if err := rw.Mutants(m.mutants); err != nil {
				return err
			}
			if err := rw.Finish(store.RunOK, "", 1); err != nil {
				return err
			}
		}
		for l, note := range m.failed {
			rw, err := tx.NewRun(snap.ID, store.RunKey{Module: mod.ID, Layer: l, InputHash: "h", Producer: 1, Options: "{}"})
			if err != nil {
				return err
			}
			if err := rw.Finish(store.RunError, note, 0); err != nil {
				return err
			}
		}
		return tx.CompleteSnapshot(snap.ID)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func goTest(id, base string) store.Test {
	name := id[strings.LastIndex(id, "::")+2:]
	return store.Test{Key: id, Locator: "m/algo", File: "algo/algo_test.go", Name: name, Base: base, Status: store.TestPass, Duration: 0.01}
}

func mut(site string, line, at int, original, replacement string, outcome store.Outcome, killers ...string) store.Mutant {
	return store.Mutant{Site: site, Line: line, StartByte: at, EndByte: at + len(original), Op: "comparison", Original: original,
		Replacement: replacement, Outcome: outcome, KilledBy: killers}
}

const pkg = "m/algo::"

// algoMeasured: FuzzMatch's three seeds kill the same two mutants
// TestMatch kills, and take clearly longer (0.15 s folded, against 0.01 s:
// the covering set's tie goes to TestMatch); TestShort kills nothing;
// TestFlakyPath failed only in the canary's unmutated worker.
func algoMeasured() measured {
	seeds := []string{pkg + "FuzzMatch/seed#0", pkg + "FuzzMatch/seed#1", pkg + "FuzzMatch/582528ddfad69eb5"}
	tests := []store.Test{goTest(pkg+"TestMatch", pkg+"TestMatch"), goTest(pkg+"TestShort", pkg+"TestShort"),
		goTest(pkg+"TestFlakyPath", pkg+"TestFlakyPath")}
	parent := goTest(pkg+"FuzzMatch", pkg+"FuzzMatch")
	parent.Parent = true
	tests = append(tests, parent)
	for _, s := range seeds {
		seed := goTest(s, pkg+"FuzzMatch")
		seed.Duration = 0.05
		tests = append(tests, seed)
	}
	unstable := goTest(pkg+"TestFlakyPath", pkg+"TestFlakyPath")
	unstable.Status, unstable.Failure = store.TestFail, "worker-unstable: open testdata/x: no such file"
	return measured{tests: tests, unstable: []store.Test{unstable}, mutants: []store.Mutant{
		mut("s1", 4, 34, ">", ">=", store.Killed, append([]string{pkg + "TestMatch"}, seeds...)...),
		mut("s2", 7, 70, "==", "!=", store.Killed, append([]string{pkg + "TestMatch"}, seeds[:2]...)...),
		mut("s3", 4, 30, "len(a)", "len(b)", store.Survived),
	}}
}

func run(t *testing.T, w *world, mutate func(*Options)) *Result {
	t.Helper()
	opts := Options{Root: w.root, Config: config.Default()}
	if mutate != nil {
		mutate(&opts)
	}
	res, err := Run(w.ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func keys(fs []findings.Finding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, string(f.Key))
	}
	sort.Strings(out)
	return out
}

func killRows(t *testing.T, res *Result) map[string]killRow {
	t.Helper()
	out := map[string]killRow{}
	sec, _ := res.Sections[Kills].(map[string]any)
	rows, _ := sec["tests"].([]killRow)
	for _, r := range rows {
		out[r.ID] = r
	}
	return out
}

// docs/design-cli.md §6: fzf's 85 of 90 shadowed cases were fuzz corpus
// seeds. Refine folds seeds onto their fuzz target by default, so the
// target is one row with its seeds' kills, shadowed by TestMatch.
func TestFuzzSeedsAreOneRowPerFuzzTarget(t *testing.T) {
	w := newWorld(t)
	w.store(t, algoMeasured())
	res := run(t, w, nil)
	rows := killRows(t, res)
	fuzz, ok := rows[pkg+"FuzzMatch"]
	if !ok || fuzz.Cases != 3 || fuzz.Kills != 2 || fuzz.Unique != 0 || fuzz.InCover || !reflect.DeepEqual(fuzz.ShadowedBy, []string{pkg + "TestMatch"}) {
		t.Fatalf("FuzzMatch row: %+v (rows %v)", fuzz, rows)
	}
	for id := range rows {
		if strings.Contains(id, "seed#") || strings.HasSuffix(id, "582528ddfad69eb5") {
			t.Errorf("a seed is never its own row: %s", id)
		}
	}
	if m := rows[pkg+"TestMatch"]; m.Kills != 2 || !m.InCover || m.Cases != 1 {
		t.Errorf("TestMatch row: %+v", m)
	}
	want := []string{"shadowed:" + pkg + "FuzzMatch", "survivor:algo/algo.go#algo/defn/Match#comparison:len(a)→len(b)#0", "zero-kill:" + pkg + "TestShort"}
	if got := keys(res.Findings); !reflect.DeepEqual(got, want) {
		t.Errorf("findings:\n got %v\nwant %v", got, want)
	}
	if res.Exit != report.ExitGate {
		t.Errorf("exit %d, want 3", res.Exit)
	}
}

// Worker-unstable tests (mutate's canary, bug 5) are listed apart and
// left out of the math: never zero-kill, never shadowing.
func TestWorkerUnstableTestsAreListedApartAndLeftOutOfTheMath(t *testing.T) {
	w := newWorld(t)
	w.store(t, algoMeasured())
	res := run(t, w, nil)
	if _, ok := killRows(t, res)[pkg+"TestFlakyPath"]; ok {
		t.Error("a worker-unstable test is no row")
	}
	sec := res.Sections[Kills].(map[string]any)
	if lo := sec["left_out"].(map[string][]string); !reflect.DeepEqual(lo["worker-unstable"], []string{pkg + "TestFlakyPath"}) {
		t.Errorf("left out: %v", lo)
	}
	var out bytes.Buffer
	report.Text{Sections: res.Text}.Write(&out)
	if !strings.Contains(out.String(), "Left out of the math: 1 test; fix it, do not delete it\n") ||
		!strings.Contains(out.String(), pkg+"TestFlakyPath  worker-unstable: fails in an unmutated mutation worker (open testdata/x: no such file)") {
		t.Errorf("text:\n%s", out.String())
	}
}

// A test that failed at random within the mutants run (mutants.confirm-kills)
// is its own class: credited with no kill, no row, listed as flaky.
func TestFlakyInMutationTestsAreTheirOwnClass(t *testing.T) {
	w := newWorld(t)
	m := algoMeasured()
	racy := goTest(pkg+"TestRacy", pkg+"TestRacy")
	m.tests = append(m.tests, racy)
	racy.Status, racy.Flaky, racy.Failure = store.TestFail, true, "flaky: fails on unmutated code"
	m.unstable = append(m.unstable, racy)
	w.store(t, m)
	res := run(t, w, nil)
	if _, ok := killRows(t, res)[pkg+"TestRacy"]; ok {
		t.Error("a flaky test is no row")
	}
	lo := res.Sections[Kills].(map[string]any)["left_out"].(map[string][]string)
	if !reflect.DeepEqual(lo["flaky"], []string{pkg + "TestRacy"}) || !reflect.DeepEqual(lo["worker-unstable"], []string{pkg + "TestFlakyPath"}) {
		t.Errorf("left out: %v", lo)
	}
	var out bytes.Buffer
	report.Text{Sections: res.Text}.Write(&out)
	if !strings.Contains(out.String(), pkg+"TestRacy       flaky: fails at random, credited with no kill (fails on unmutated code)") {
		t.Errorf("text:\n%s", out.String())
	}
}

// --group folds every case onto its base; the fuzz row is the same.
func TestGroupFoldsEveryCase(t *testing.T) {
	w := newWorld(t)
	m := algoMeasured()
	m.tests = append(m.tests, goTest(pkg+"TestMatch/empty", pkg+"TestMatch"))
	w.store(t, m)
	plain := killRows(t, run(t, w, nil))
	if _, ok := plain[pkg+"TestMatch/empty"]; !ok {
		t.Fatalf("without --group a subtest is its own row: %v", plain)
	}
	grouped := killRows(t, run(t, w, func(o *Options) { o.Group = true }))
	if _, ok := grouped[pkg+"TestMatch/empty"]; ok || grouped[pkg+"TestMatch"].Cases != 2 || grouped[pkg+"FuzzMatch"].Cases != 3 {
		t.Errorf("--group rows: %v", grouped)
	}
}

// Degradation (§2.5): without the mutants layer, kills, gaps' survivors
// and levels are not judged with the command that adds it. A section named
// with --only is required: exit 4; the default run reports and exits 0.
func TestWithoutMutantsKillsAreNotJudged(t *testing.T) {
	w := newWorld(t)
	m := algoMeasured()
	m.mutants = nil
	w.store(t, m)
	res := run(t, w, nil)
	reasons := map[string]string{}
	for _, nj := range res.NotJudged {
		reasons[nj.Section] = nj.Reason
	}
	want := map[string]string{
		Kills:      "missing mutants: run coderefinery measure --project . --suite test --mutants -- <command>",
		Levels:     "missing mutants: run coderefinery measure --project . --suite test --mutants -- <command>",
		Gaps:       "missing coverage+mutants: run coderefinery measure --project . --suite test --mutants -- <command>",
		Footprints: "missing footprints+mutants: run coderefinery measure --project . --suite test --per-test --mutants -- <command>",
	}
	if !reflect.DeepEqual(reasons, want) || res.Exit != report.ExitOK || len(res.Findings) != 0 {
		t.Fatalf("not judged %v, exit %d, findings %v", reasons, res.Exit, keys(res.Findings))
	}
	only := run(t, w, func(o *Options) { o.Only = map[string]bool{Kills: true} })
	if only.Exit != report.ExitNotJudged || len(only.NotJudged) != 1 {
		t.Errorf("--only kills without mutants: exit %d, %v", only.Exit, only.NotJudged)
	}
	cfg := run(t, w, func(o *Options) { o.Config.Gates.Require = []string{"mutants"} })
	if cfg.Exit != report.ExitNotJudged {
		t.Errorf("gates.require mutants: exit %d", cfg.Exit)
	}
	if ro := run(t, w, func(o *Options) { o.Only = map[string]bool{Kills: true}; o.ReportOnly = true }); ro.Exit != report.ExitOK {
		t.Errorf("--report-only: exit %d", ro.Exit)
	}
}

// A layer measure could not store says why (its error run's note, e.g. a
// per-test collector that could not be set up) instead of a measure
// command that would not help.
func TestAMissingLayerSaysWhyMeasureCouldNotStoreIt(t *testing.T) {
	why := "per-test footprints need javac (a JDK): set JAVA_HOME or put javac on PATH (level 0 data only)"
	w := newWorld(t)
	m := algoMeasured()
	m.failed = map[store.Layer]string{store.Footprints: why}
	w.store(t, m)
	res := run(t, w, nil)
	reasons := map[string]string{}
	for _, nj := range res.NotJudged {
		reasons[nj.Section] = nj.Reason
	}
	want := map[string]string{Footprints: "missing footprints: go .: " + why, Gaps: "missing coverage: run coderefinery measure --project . --suite test -- <command>"}
	if !reflect.DeepEqual(reasons, want) {
		t.Fatalf("not judged:\n got %v\nwant %v", reasons, want)
	}
	if back := report.FromStore(res.NotJudged[0].ToStore()); len(back.Missing) == 0 {
		t.Errorf("the reason must still parse back to its layers: %+v", back)
	}
	var out bytes.Buffer
	report.Text{Sections: res.Text, NotJudged: res.NotJudged}.Write(&out)
	if !strings.Contains(out.String(), "  not judged: missing footprints: go .: per-test footprints need javac") {
		t.Errorf("text:\n%s", out.String())
	}
	// footprints needs mutants too: the reason adds the command for the layer without a why
	m.mutants = nil
	w = newWorld(t)
	w.store(t, m)
	if nj := run(t, w, func(o *Options) { o.Only = map[string]bool{Footprints: true} }).NotJudged; len(nj) != 1 ||
		nj[0].Reason != "missing footprints+mutants: go .: "+why+"; run coderefinery measure --project . --suite test --mutants -- <command>" {
		t.Errorf("footprints without mutants: %+v", nj)
	}
}

// No store at all: dups is judged (static), every other section says
// which measure level it needs; nothing is created.
func TestWithoutAStoreOnlyDupsIsJudged(t *testing.T) {
	w := newWorld(t)
	res := run(t, w, nil)
	var sections []string
	for _, nj := range res.NotJudged {
		sections = append(sections, nj.Section)
	}
	sort.Strings(sections)
	if !reflect.DeepEqual(sections, []string{Footprints, Gaps, Kills, Levels, Logs}) || res.Snapshot != nil {
		t.Fatalf("not judged %v, snapshot %v", sections, res.Snapshot)
	}
	if _, err := os.Stat(store.DBPath(w.root)); !os.IsNotExist(err) {
		t.Error("refine never creates a store")
	}
	if _, ok := res.Sections[Dups]; !ok {
		t.Error("dups is judged without a store")
	}
}

// Findings are written on the working tree's snapshot with their stable
// keys; an accepted one is reported with its status and does not gate.
func TestFindingsAreStoredAndDecisionsAccept(t *testing.T) {
	w := newWorld(t)
	w.store(t, algoMeasured())
	first := run(t, w, nil)
	s, err := store.Open(w.ctx, w.root, store.Options{Tool: "vtest"})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := s.Findings(w.ctx, first.Snapshot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(keys(stored), keys(first.Findings)) {
		t.Fatalf("stored %v, judged %v", keys(stored), keys(first.Findings))
	}
	for _, k := range []string{"shadowed:" + pkg + "FuzzMatch", "zero-kill:" + pkg + "TestShort", "survivor:algo/algo.go#algo/defn/Match#comparison:len(a)→len(b)#0"} {
		if err := s.AppendDecision(w.ctx, store.Decision{Key: findings.Key(k), Verdict: store.Accept, Who: "a@x", Why: "test"}); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	again := run(t, w, nil)
	if again.Exit != report.ExitOK {
		t.Errorf("every gate finding accepted: exit %d", again.Exit)
	}
	for _, f := range again.Findings {
		if f.Status != findings.Accepted {
			t.Errorf("%s: status %q", f.Key, f.Status)
		}
	}
	var text bytes.Buffer
	report.Text{Sections: again.Text}.Write(&text)
	if n := strings.Count(text.String(), "accepted (a@x: test)"); n != 3 {
		t.Errorf("text notes %d accepted rows, want 3 (a survivor, a zero-kill and a shadowed test):\n%s", n, text.String())
	}
	var doc bytes.Buffer
	d := report.NewDoc("refine", again.Snapshot)
	d.Findings = again.Shown
	if err := d.Write(&doc); err != nil {
		t.Fatal(err)
	}
	var back struct {
		Findings []findings.Finding `json:"findings"`
	}
	if err := json.Unmarshal(doc.Bytes(), &back); err != nil || len(back.Findings) != 3 || back.Findings[0].Status != findings.Accepted {
		t.Errorf("json: %v %s", err, doc.String())
	}
}

// Path and substring filters list only matching findings; the math (and
// the stored findings) cover everything.
func TestFiltersNarrowWhatIsListed(t *testing.T) {
	w := newWorld(t)
	w.store(t, algoMeasured())
	res := run(t, w, func(o *Options) { o.Positionals = []string{"nothing/here"} })
	if len(res.Shown) != 0 || len(res.Findings) != 3 {
		t.Fatalf("shown %v of %v", keys(res.Shown), keys(res.Findings))
	}
	res = run(t, w, func(o *Options) { o.Positionals = []string{"algo/algo.go"} })
	// the survivor is in the file, FuzzMatch kills there; TestShort neither tests nor kills there
	if got, want := keys(res.Shown), []string{"shadowed:" + pkg + "FuzzMatch", "survivor:algo/algo.go#algo/defn/Match#comparison:len(a)→len(b)#0"}; !reflect.DeepEqual(got, want) {
		t.Errorf("shown %v, want %v", got, want)
	}
}

// ts-pattern (2026-11-09 re-benchmark): 168 of 177 zero-kill cases assert
// types only (`type t = Expect<Equal<…>>`); runtime mutants cannot judge
// them. They are listed apart, out of the zero-kill and shadowed math.
const typesTest = `import { match } from '../src';

describe('types', () => {
  it('infers the narrowed type', () => {
    const f = (x: 1 | 2) => match(x).with(1, (v) => v).otherwise(() => 0);
    type t = Expect<Equal<ReturnType<typeof f>, 0 | 1>>;
  });

  it('checks with expectTypeOf', () => {
    expectTypeOf(match(1).with(1, () => 'a').exhaustive()).toEqualTypeOf<string>();
  });

  it('runs and checks a type', () => {
    type t = Expect<Equal<1, 1>>;
    expect(match(1).with(1, () => 'a').exhaustive()).toBe('a');
  });
});
`

func TestTypeOnlyTestsAreListedApartAndLeftOutOfTheMath(t *testing.T) {
	w := newWorld(t)
	write(t, w.root, "tests/types.test.ts", typesTest)
	m := algoMeasured()
	ts := func(name string) store.Test {
		return store.Test{Key: "tests/types.test.ts::types::" + name, Locator: "tests/types.test.ts", File: "tests/types.test.ts",
			Suite: []string{"types"}, Name: name, Base: "tests/types.test.ts::types::" + name, Status: store.TestPass, Duration: 0.01}
	}
	m.tests = append(m.tests, ts("infers the narrowed type"), ts("checks with expectTypeOf"), ts("runs and checks a type"))
	w.store(t, m)
	res := run(t, w, nil)
	rows := killRows(t, res)
	for _, name := range []string{"infers the narrowed type", "checks with expectTypeOf"} {
		if _, ok := rows["tests/types.test.ts::types::"+name]; ok {
			t.Errorf("a type-only test is no row: %s", name)
		}
	}
	sec := res.Sections[Kills].(map[string]any)
	if lo := sec["left_out"].(map[string][]string); !reflect.DeepEqual(lo["type-only"],
		[]string{"tests/types.test.ts::types::checks with expectTypeOf", "tests/types.test.ts::types::infers the narrowed type"}) {
		t.Errorf("left out: %v", lo)
	}
	got := keys(res.Findings)
	want := []string{"shadowed:" + pkg + "FuzzMatch", "survivor:algo/algo.go#algo/defn/Match#comparison:len(a)→len(b)#0",
		"zero-kill:" + pkg + "TestShort", "zero-kill:tests/types.test.ts::types::runs and checks a type"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("findings:\n got %v\nwant %v", got, want)
	}
	var out bytes.Buffer
	report.Text{Sections: res.Text}.Write(&out)
	if !strings.Contains(out.String(), "Type-only tests: 2 tests assert types only; mutation cannot judge them (the type checker does)\n") ||
		!strings.Contains(out.String(), "tests/types.test.ts::types::infers the narrowed type") ||
		strings.Contains(out.String(), "Left out of the math: 3") {
		t.Errorf("text:\n%s", out.String())
	}
}

func TestLevelsLeaveSetupCodeOut(t *testing.T) {
	groups := []testreport.LevelGroup{{Namespace: "flask.helpers", Form: "defn/get_debug_flag"}, {Namespace: "flask.cli", Form: "defn/get_version"}}
	fileOf := map[string]string{"flask.helpers\x00defn/get_debug_flag": "src/flask/helpers.py", "flask.cli\x00defn/get_version": "src/flask/cli.py"}
	got, dropped := withoutSetupCode(groups, fileOf, []string{"src/flask/helpers.py#flask.helpers/get_debug_flag"})
	if dropped != 1 || len(got) != 1 || got[0].Form != "defn/get_version" {
		t.Errorf("groups %+v, dropped %d", got, dropped)
	}
	// smoke: without footprints nothing is setup code
	if got, dropped := withoutSetupCode(groups, fileOf, nil); dropped != 0 || len(got) != 2 {
		t.Errorf("no setup: %+v %d", got, dropped)
	}
}
