package impact

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/change"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// calc.py: foo is lines 1-4, bar lines 6-9.
const calcBase = `def foo(x):
    if x:
        return 1
    return 2

def bar(y):
    if y:
        return 3
    return 4
`

// fixture is a git repo whose base commit a store snapshot measured (one
// module, one footprinted source file).
type fixture struct {
	root   string
	commit string
	lang   string
	s      *store.Store
	base   *Base
	runs   ModuleRuns
}

// seed is what a fixture's repo and base snapshot hold: the committed
// files, the module's language and tool, and the layers of one source file
// (path, its line count, units; coverage, footprints and targets built from
// its file version and the units' ordinals; nil: none).
type seed struct {
	files      map[string]string
	lang, tool string
	path       string
	lines      int
	units      []store.Unit
	tests      []store.Test
	coverage   func(fv int64, ords map[string]int) []store.FileCoverage
	footprints func(fv int64, ords map[string]int) []store.Footprint
	targets    func(fv int64) []store.Target
}

// newFixture: calc.py and tests/test_calc.py committed, and a base
// snapshot of that commit holding three tests: test_foo runs foo (lines
// 1-3, arc 2>3), test_bar runs bar (lines 6-8, arc 7>8), test_none has no
// footprint. Line 5 is executed at import (def lines are 1 and 6: coverage
// hit 1, 5?, 6 here: 1 and 6 are the import-time lines no test owns).
func newFixture(t *testing.T) *fixture {
	return seedFixture(t, seed{
		files: map[string]string{"calc.py": calcBase, "tests/test_calc.py": "def test_foo():\n    pass\n"},
		lang:  "python", tool: "pytest", path: "calc.py", lines: 9,
		units: []store.Unit{{UID: "2>3", Kind: "arc", Line: 2, To: 3}, {UID: "2>4", Kind: "arc", Line: 2, To: 4},
			{UID: "7>8", Kind: "arc", Line: 7, To: 8}, {UID: "7>9", Kind: "arc", Line: 7, To: 9}},
		tests: []store.Test{{Key: "tests/test_calc.py::test_foo", File: "tests/test_calc.py", Status: store.TestPass, Duration: 0.2},
			{Key: "tests/test_calc.py::test_bar", File: "tests/test_calc.py", Status: store.TestPass, Duration: 0.1},
			{Key: "tests/other.py::test_none", File: "tests/other.py", Status: store.TestPass, Duration: 0.3}},
		coverage: func(fv int64, ords map[string]int) []store.FileCoverage {
			return []store.FileCoverage{{FileVersion: fv, Granularity: "branch", Exec: store.BitsOf(1, 2, 3, 4, 6, 7, 8, 9),
				Hit: store.BitsOf(1, 2, 3, 6, 7, 8), Units: store.BitsOf(0, 1, 2, 3), Taken: store.BitsOf(ords["2>3"], ords["7>8"])}}
		},
		footprints: func(fv int64, ords map[string]int) []store.Footprint {
			return []store.Footprint{
				{Test: "tests/test_calc.py::test_foo", FileVersion: fv, Lines: store.BitsOf(2, 3), Units: store.BitsOf(ords["2>3"])},
				{Test: "tests/test_calc.py::test_bar", FileVersion: fv, Lines: store.BitsOf(7, 8), Units: store.BitsOf(ords["7>8"])}}
		},
		targets: func(fv int64) []store.Target {
			return []store.Target{{Test: "tests/test_calc.py::test_bar", FileVersion: fv, Line: 6, Name: "bar"}}
		},
	})
}

func seedFixture(t *testing.T, sd seed) *fixture {
	t.Helper()
	root := filepath.Join(discover.Resolve(t.TempDir()), "proj")
	if err := os.MkdirAll(root, 0o777); err != nil {
		t.Fatal(err)
	}
	testutil.InitRepo(t, root)
	for rel, text := range sd.files {
		testutil.WriteFile(t, filepath.Join(root, filepath.FromSlash(rel)), text)
	}
	testutil.WriteFile(t, filepath.Join(root, ".gitignore"), "/.coderefinery/\n")
	testutil.Git(t, root, "add", "-A")
	testutil.Git(t, root, "commit", "-q", "-m", "base")
	commit := strings.TrimSpace(testutil.Git(t, root, "rev-parse", "HEAD"))
	ctx := context.Background()
	s, err := store.Open(ctx, root, store.Options{Tool: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	err = s.Update(ctx, func(tx *store.Tx) error {
		snap, err := tx.Snapshot(commit, "tree", false)
		if err != nil {
			return err
		}
		mod, err := tx.Module(".", sd.lang, sd.tool)
		if err != nil {
			return err
		}
		fv, err := tx.FileVersion(sd.path, "blob", sd.lines)
		if err != nil {
			return err
		}
		ords, err := tx.Units(fv, sd.units)
		if err != nil {
			return err
		}
		run := func(l store.Layer, write func(*store.RunWriter) error) error {
			rw, err := tx.NewRun(snap.ID, store.RunKey{Module: mod.ID, Layer: l, InputHash: "h", Producer: 1, Options: "{}"})
			if err != nil {
				return err
			}
			if err := write(rw); err != nil {
				return err
			}
			return rw.Finish(store.RunOK, "", 1)
		}
		if err := run(store.Results, func(rw *store.RunWriter) error { return rw.Tests(sd.tests) }); err != nil {
			return err
		}
		if sd.coverage != nil {
			if err := run(store.Coverage, func(rw *store.RunWriter) error { return rw.Coverage(sd.coverage(fv, ords)) }); err != nil {
				return err
			}
		}
		err = run(store.Footprints, func(rw *store.RunWriter) error {
			if err := rw.Tests(sd.tests); err != nil {
				return err
			}
			if err := rw.Footprints(sd.footprints(fv, ords)); err != nil {
				return err
			}
			if sd.targets == nil {
				return nil
			}
			return rw.Targets(sd.targets(fv))
		})
		if err != nil {
			return err
		}
		return tx.CompleteSnapshot(snap.ID)
	})
	if err != nil {
		t.Fatal(err)
	}
	base, err := Locate(ctx, s, commit)
	if err != nil || base == nil {
		t.Fatalf("locate: %v %v", base, err)
	}
	runs, ok := base.Suite(".", sd.lang, store.DefaultSuite)
	if !ok || !runs.Has(store.Footprints) || runs.Has(store.Mutants) {
		t.Fatalf("suite runs %+v", runs)
	}
	return &fixture{root: root, commit: commit, lang: sd.lang, s: s, base: base, runs: runs}
}

func (f *fixture) input(t *testing.T) Input {
	t.Helper()
	ch, err := change.ReadChanges(f.root, f.commit)
	if err != nil {
		t.Fatal(err)
	}
	return Input{Root: f.root, Base: f.base, Runs: f.runs, Changes: ch, Module: ".", Lang: f.lang,
		Owns: func(string) bool { return true }, Ignore: []string{"**/*.md"}, FullRunOn: []string{"pyproject.toml"}}
}

func picks(sel *Selection) map[string]string {
	out := map[string]string{}
	for _, p := range sel.Picks {
		out[p.Key] = p.Why
	}
	return out
}

func TestAChangedFunctionSelectsTheTestsRunningItAndCarriesTheRest(t *testing.T) {
	f := newFixture(t)
	// foo's line 3 becomes two lines: bar moves down by one
	testutil.WriteFile(t, filepath.Join(f.root, "calc.py"), strings.Replace(calcBase, "        return 1\n", "        one = 1\n        return one\n", 1))
	in := f.input(t)
	sel, err := Select(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"tests/test_calc.py::test_foo": "changes calc/foo (calc.py:1)", "tests/other.py::test_none": "no footprint in the base"}
	if got := picks(sel); !reflect.DeepEqual(got, want) || sel.Whole != "" || sel.Total != 3 || !sel.Runs() {
		t.Fatalf("picks %v whole %q total %d", got, sel.Whole, sel.Total)
	}
	if got := sel.Keys(); !reflect.DeepEqual(got, []string{"tests/other.py::test_none", "tests/test_calc.py::test_foo"}) {
		t.Fatalf("keys %v", got)
	}
	// the run: test_foo and test_none ran; the head file has bar at 7-10
	headUnits := []footprint.Unit{{ID: "2>3", Kind: "arc", Line: 2, To: 3}, {ID: "2>5", Kind: "arc", Line: 2, To: 5},
		{ID: "8>9", Kind: "arc", Line: 8, To: 9}, {ID: "8>10", Kind: "arc", Line: 8, To: 10}}
	fresh := &Fresh{Tests: map[string]bool{"tests/test_calc.py::test_foo": true, "tests/other.py::test_none": true},
		Files:    map[string]*FileCov{"calc.py": {Granularity: "branch", Lines: []int{1, 2, 3, 4, 5, 7, 8, 9, 10}, Units: headUnits, Hit: []int{1, 2, 3, 4, 7}, Taken: []string{"2>3"}}},
		Universe: map[string]*footprint.File{"calc.py": {Lines: []int{1, 2, 3, 4, 5, 7, 8, 9, 10}, Units: headUnits}}}
	m, err := Carry(context.Background(), in, sel, fresh)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Unresolved) != 0 || len(m.Tests) != 1 || m.Tests[0].Key != "tests/test_calc.py::test_bar" || m.Tests[0].Duration != 0.1 {
		t.Fatalf("carried %+v unresolved %v", m.Tests, m.Unresolved)
	}
	bar := m.Footprints["tests/test_calc.py::test_bar"]
	if bar == nil || !reflect.DeepEqual(bar.Covered["calc.py"], &footprint.Covered{Lines: []int{8, 9}, Units: []string{"8>9"}, SetupLines: []int{}}) {
		t.Fatalf("bar's footprint moved down one line: %+v", bar.Covered["calc.py"])
	}
	if !reflect.DeepEqual(bar.Targets, []footprint.Target{{File: "calc.py", Line: 7, Name: "bar"}}) {
		t.Fatalf("bar's target %+v", bar.Targets)
	}
	cov := m.Files["calc.py"]
	if !reflect.DeepEqual(cov.Hit, []int{1, 2, 3, 4, 7, 8, 9}) || !reflect.DeepEqual(cov.Taken, []string{"2>3", "8>9"}) {
		t.Fatalf("head coverage = run ∪ carried ∪ import time: hit %v taken %v", cov.Hit, cov.Taken)
	}
	if !reflect.DeepEqual(m.Universe["calc.py"].Lines, fresh.Universe["calc.py"].Lines) {
		t.Fatalf("universe %+v", m.Universe["calc.py"])
	}
}

func TestATestOnlyChangeRunsTheWholeTestFile(t *testing.T) {
	f := newFixture(t)
	testutil.WriteFile(t, filepath.Join(f.root, "tests", "test_calc.py"), "def test_foo():\n    assert True\n")
	testutil.WriteFile(t, filepath.Join(f.root, "README.md"), "ignored\n")
	sel, err := Select(context.Background(), f.input(t))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sel.Files, []string{"tests/test_calc.py"}) || !reflect.DeepEqual(picks(sel), map[string]string{"tests/other.py::test_none": "no footprint in the base"}) {
		t.Fatalf("files %v picks %v", sel.Files, picks(sel))
	}
	if !reflect.DeepEqual(sel.Changed, []string{"tests/test_calc.py"}) {
		t.Fatalf("README.md is impact.ignore'd: changed %v", sel.Changed)
	}
	if sel.carries(store.Test{Key: "tests/test_calc.py::test_bar"}) || !sel.carries(store.Test{Key: "tests/other.py::test_x"}) {
		t.Fatal("the changed file's tests run with it; others carry")
	}
}

func TestBuildFilesDataFilesAndHelpersRunTheWholeModule(t *testing.T) {
	cases := map[string]struct{ path, content, want string }{
		"full-run-on": {"pyproject.toml", "[project]\n", "pyproject.toml changed (impact.full-run-on)"},
		"data file":   {"tests/data.json", "{}\n", "tests/data.json changed and is not a source file (a test may read it)"},
		"tool config": {"babel.config.js", "module.exports = {};\n", "babel.config.js changed and is not a source file (a test may read it)"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			testutil.WriteFile(t, filepath.Join(f.root, c.path), c.content)
			sel, err := Select(context.Background(), f.input(t))
			if err != nil || sel.Whole != c.want || len(sel.Picks) != 0 {
				t.Fatalf("whole %q picks %v err %v; want %q", sel.Whole, sel.Picks, err, c.want)
			}
		})
	}
	t.Run("helper", func(t *testing.T) {
		f := newFixture(t)
		testutil.WriteFile(t, filepath.Join(f.root, "tests", "helpers.py"), "X = 1\n")
		testutil.Git(t, f.root, "add", "-A")
		testutil.Git(t, f.root, "commit", "-q", "-m", "helper")
		f.commit = strings.TrimSpace(testutil.Git(t, f.root, "rev-parse", "HEAD"))
		f.base.Commit = f.commit
		testutil.WriteFile(t, filepath.Join(f.root, "tests", "helpers.py"), "X = 2\n")
		sel, err := Select(context.Background(), f.input(t))
		if err != nil || sel.Whole != "test helper tests/helpers.py changed (which tests use it is not recorded)" {
			t.Fatalf("whole %q err %v", sel.Whole, err)
		}
	})
}

func TestANewFileNoTestCoversRunsTheCheapestTestOnly(t *testing.T) {
	f := newFixture(t)
	testutil.WriteFile(t, filepath.Join(f.root, "grade.py"), "def grade(n):\n    return n\n")
	sel, err := Select(context.Background(), f.input(t))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"tests/other.py::test_none": "no footprint in the base"}
	if got := picks(sel); !reflect.DeepEqual(got, want) {
		t.Fatalf("picks %v", got)
	}
	// with every test footprinted the anchor is the fastest test
	sel.Picks, sel.picked = nil, map[string]bool{}
	sel.footprints = append(sel.footprints, store.Footprint{Test: "tests/other.py::test_none"})
	sel.anchor(nil, "anchor")
	if got := picks(sel); !reflect.DeepEqual(got, map[string]string{"tests/test_calc.py::test_bar": "anchor"}) {
		t.Fatalf("anchor %v", got)
	}
}

func TestAnUnmappableFootprintIsUnresolved(t *testing.T) {
	f := newFixture(t)
	testutil.WriteFile(t, filepath.Join(f.root, "calc.py"), strings.Replace(calcBase, "    return 4\n", "    return 5\n", 1))
	in := f.input(t)
	sel, err := Select(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	// bar changed: test_bar runs; force it carried to see the guard
	delete(sel.picked, "tests/test_calc.py::test_bar")
	sel.Picks = nil
	sel.footprints[1].Lines = store.BitsOf(7, 9) // pretend it ran the changed line
	m, err := Carry(context.Background(), in, sel, &Fresh{Tests: map[string]bool{}, Files: map[string]*FileCov{}})
	if err != nil {
		t.Fatal(err)
	}
	if !contains(m.Unresolved, "the footprint of tests/test_calc.py::test_bar in calc.py does not map onto the head") {
		t.Fatalf("unresolved %v", m.Unresolved)
	}
}

func TestGlobsAndRustModulePaths(t *testing.T) {
	for _, c := range []struct {
		globs   []string
		module  string
		path    string
		matches bool
	}{
		{[]string{"**/*.md"}, ".", "docs/a/b.md", true},
		{[]string{"docs/**"}, ".", "docs/x.py", true},
		{[]string{"docs/**"}, "svc", "svc/docs/x.py", true},
		{[]string{"go.mod"}, ".", "sub/go.mod", true},
		{[]string{"vitest.config.*"}, ".", "web/vitest.config.ts", true},
		{[]string{"fixtures/**"}, ".", "src/fixtures.py", false},
		{[]string{"**/*.md"}, ".", "a.py", false},
	} {
		if got := Matches(c.globs, c.module, c.path); got != c.matches {
			t.Errorf("Matches(%v, %s, %s) = %v", c.globs, c.module, c.path, got)
		}
	}
	for rel, want := range map[string]string{"src/lib.rs": "", "src/pricing.rs": "pricing", "src/a/mod.rs": "a", "src/a/b.rs": "a::b",
		"crates/x/src/q.rs": "q"} {
		if got := RustModulePath(rel); got != want {
			t.Errorf("RustModulePath(%s) = %q, want %q", rel, got, want)
		}
	}
	if !RustUnitTestIn("shop::pricing::tests::x", "src/pricing.rs") || RustUnitTestIn("shop::quote::tests::x", "src/pricing.rs") {
		t.Error("RustUnitTestIn names a unit test's file by its module path")
	}
}

func TestLocateFindsOnlyTheStoresSnapshotOfTheCommit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if b, err := Locate(ctx, f.s, f.commit); err != nil || b == nil || b.From != FromStore || b.Snap.ID != f.base.Snap.ID {
		t.Fatalf("the merge base's snapshot: %+v %v", b, err)
	}
	testutil.WriteFile(t, filepath.Join(f.root, "later.py"), "x = 1\n")
	testutil.Git(t, f.root, "add", "-A")
	testutil.Git(t, f.root, "commit", "-q", "-m", "later")
	head := strings.TrimSpace(testutil.Git(t, f.root, "rev-parse", "HEAD"))
	if none, err := Locate(ctx, f.s, head); none != nil || err != nil {
		t.Fatalf("a commit the store never measured: %v %v", none, err)
	}
}

// design-monorepo §10.1: the baseline of --base REF is the store's
// snapshot of the merge base, else the newest of an ancestor of it (whose
// commit is then the base); a branch the store never measured below has
// none.
func TestBaselineIsTheMergeBasesSnapshotElseAnAncestors(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	git := func(args ...string) string { return strings.TrimSpace(testutil.Git(t, f.root, args...)) }
	commit := func(file string) string {
		testutil.WriteFile(t, filepath.Join(f.root, file), "x = 1\n")
		git("add", "-A")
		git("commit", "-qm", file)
		return git("rev-parse", "HEAD")
	}
	git("branch", "-M", "main")
	git("checkout", "-qb", "side")
	side := commit("side.py") // measured later, but no ancestor of the merge base
	git("checkout", "-q", "main")
	mainHead := commit("main.py") // main moves on; the store measured only its parent
	git("checkout", "-qb", "change")
	commit("change.py")
	if err := f.s.Update(ctx, func(tx *store.Tx) error {
		snap, err := tx.Snapshot(side, "side-tree", false)
		if err != nil {
			return err
		}
		return tx.CompleteSnapshot(snap.ID)
	}); err != nil {
		t.Fatal(err)
	}
	b, mergeBase, err := Baseline(ctx, f.s, f.root, "main")
	if err != nil || b == nil {
		t.Fatalf("baseline: %v %v", b, err)
	}
	if got := []string{mergeBase, b.Commit, b.From}; !reflect.DeepEqual(got, []string{mainHead, f.commit, FromStore}) {
		t.Fatalf("merge base, base commit, from = %v, want %v", got, []string{mainHead, f.commit, FromStore})
	}
	if b.Snap.ID != f.base.Snap.ID {
		t.Errorf("snapshot %d, want the ancestor's %d", b.Snap.ID, f.base.Snap.ID)
	}
	git("checkout", "-q", "--orphan", "other")
	git("rm", "-rqf", ".")
	commit("orphan.py")
	git("checkout", "-q", "main")
	none, _, err := Baseline(ctx, f.s, f.root, "other")
	if none != nil || err == nil {
		t.Errorf("an unrelated branch: %+v %v, want no merge base", none, err)
	}
	if _, _, err := Baseline(ctx, f.s, f.root, "no-such-ref"); err == nil {
		t.Error("an unknown ref has no merge base")
	}
}

// 2026-11-09 re-benchmark, bug 5 (commons-cli): JaCoCo probes share
// (kind, line, to) keys (CommandLine.java: 262 probes, 231 distinct keys)
// and their ids embed the class id, which any edit changes. A carried
// footprint over two probes of one line found two head candidates, so even
// a line-preserving rename ran the whole module. A probe is carried by its
// index in the class (with its mapped line and edge); when the class's
// probes are renumbered, nothing matches and the fallback stays.
func TestJavaProbesSharingALineCarryByTheirIndex(t *testing.T) {
	const fv = 7
	probe := func(class string, index, line, to int) store.Unit {
		return store.Unit{Ord: index, UID: class + ":" + itoa(index), Kind: footprint.KindProbe, Line: line, To: to}
	}
	head := func(class string, index, line, to int) footprint.Unit {
		u := probe(class, index, line, to)
		return footprint.Unit{ID: u.UID, Kind: u.Kind, Line: u.Line, To: u.To}
	}
	// one edited line (12) of a method the carried test never runs; lines keep their numbers
	f := &change.File{Path: "Cli.java", Hunks: []change.Hunk{{OldStart: 12, OldLines: 1, NewStart: 12, NewLines: 1}}}
	carrier := func(heads ...footprint.Unit) *carrier {
		return &carrier{units: map[int64][]store.Unit{fv: {probe("00000000000000aa", 0, 5, 0), probe("00000000000000aa", 1, 5, 0),
			probe("00000000000000aa", 2, 9, 10)}}, heads: map[string]map[unitKey][]string{},
			fresh: &Fresh{Files: map[string]*FileCov{"Cli.java": {Granularity: "probe", Units: heads}}}}
	}
	c := carrier(head("00000000000000bb", 0, 5, 0), head("00000000000000bb", 1, 5, 0), head("00000000000000bb", 2, 9, 10))
	got, ok, err := c.mapUnits(fv, store.BitsOf(0, 1, 2), "Cli.java", "Cli.java", f)
	if err != nil || !ok || !reflect.DeepEqual(got, []string{"00000000000000bb:0", "00000000000000bb:1", "00000000000000bb:2"}) {
		t.Fatalf("probes of one line: %v %v %v", got, ok, err)
	}
	// renumbered probes (a probe added before them): identity changed, not carried
	c = carrier(head("00000000000000cc", 1, 5, 0), head("00000000000000cc", 2, 5, 0), head("00000000000000cc", 3, 9, 10), head("00000000000000cc", 0, 3, 0))
	if got, ok, _ := c.mapUnits(fv, store.BitsOf(0, 1), "Cli.java", "Cli.java", f); ok {
		t.Errorf("renumbered probes must not carry: %v", got)
	}
	// smoke: an arc keeps its structural key (no index in its id)
	if k, _ := keyOf(footprint.Unit{ID: "2>3", Kind: "arc", Line: 2, To: 3}, nil); k != (unitKey{kind: "arc", line: 2, to: 3}) {
		t.Errorf("arc key %+v", k)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

// commons-cli Option.java (2026-11-09 impact demo, after the probe fix):
// two constructors whose field initializers start on line 390 are both
// `<init>` at 390 (73 and 32 instructions). The base counter was the first
// `<init>` at 390, so the 32-instruction one "mixed selected and carried
// tests" and the whole module ran. Same-line methods pair by their size,
// and a method's range ends before the next line holding another method.
func TestSameLineConstructorsPairWithTheirOwnBaseCounter(t *testing.T) {
	base := []store.Method{{FileVersion: 1, Name: "<init>", Line: 390, Covered: 73}, {FileVersion: 1, Name: "<init>", Line: 390, Covered: 32},
		{FileVersion: 1, Name: "<init>", Line: 466, Covered: 7}}
	c := &carrier{in: Input{Changes: &change.Changes{Files: map[string]*change.File{}, Deleted: map[string]bool{}, Renames: map[string]string{}}}}
	baseFV := map[int64]string{1: "Option.java"}
	used := map[int]bool{}
	for _, m := range []Method{{File: "Option.java", Name: "<init>", Line: 390, Covered: 10, Missed: 22}, {File: "Option.java", Name: "<init>", Line: 390, Missed: 73}} {
		b, ok := c.baseMethod(base, baseFV, "Option.java", m, used)
		if !ok || b.Covered+b.Missed != m.Covered+m.Missed {
			t.Errorf("%+v paired with %+v (%v)", m, b, ok)
		}
	}
	if _, ok := c.baseMethod(base, baseFV, "Option.java", Method{File: "Option.java", Name: "<init>", Line: 390, Covered: 32}, used); ok {
		t.Error("each base counter pairs once")
	}
	// smoke: the range of a method ends before the next line holding another method
	ms := []Method{{Line: 390}, {Line: 390}, {Line: 466}}
	if hi := rangeEnd(ms, 0); hi != 465 {
		t.Errorf("range end %d", hi)
	}
	if hi := rangeEnd(ms, 2); hi != 1<<30 {
		t.Errorf("last range end %d", hi)
	}
}
