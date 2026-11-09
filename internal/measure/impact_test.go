package measure

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/config"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/store"
	"github.com/matheusAle/coderefinery/internal/testresult"
	"github.com/matheusAle/coderefinery/internal/testutil"
)

// selectiveFake stands in for the Python plan: a shell run writing two
// JUnit cases, coverage of calc.py and per-test footprints, except that a
// selected run (Plan.Select) writes no footprints, as ripgrep's selected
// integration tests did (2026-11-09 re-benchmark, bug 6). With
// FAKE_NO_FOOTPRINTS set no run writes them.
type selectiveFake struct{}

func (selectiveFake) Name() string      { return "python" }
func (selectiveFake) Markers() []string { return []string{"pyproject.toml"} }
func (selectiveFake) Plan(env Env) (*Plan, error) {
	results := filepath.Join(env.Out, "results.xml")
	both := `printf '<testsuite><testcase classname="t" name="test_a" file="test_calc.py"/><testcase classname="t" name="test_b" file="test_calc.py"/></testsuite>' > '` + results + `'`
	p := &Plan{Tool: "pytest", Results: results, Steps: []Step{{Shell: both}}}
	p.Coverage = func() (*Coverage, error) {
		return &Coverage{Tool: "fake", Files: map[string]*CoverageFile{"calc.py": {Lines: []int{2, 5}, Hit: []int{2, 5}}}}, nil
	}
	selected := false
	p.Footprints = func() (*footprint.Doc, error) {
		if selected || os.Getenv("FAKE_NO_FOOTPRINTS") != "" {
			return nil, errors.New("the coverage report maps no source file")
		}
		lines := func(n int) map[string]*footprint.Covered {
			return map[string]*footprint.Covered{"calc.py": {Lines: []int{n}}}
		}
		return &footprint.Doc{Format: footprint.Format, Language: "python", Module: ".",
			Files: map[string]*footprint.File{"calc.py": {Lines: []int{2, 5}}},
			Tests: map[string]*footprint.Test{"test_calc.py::t::test_a": {Covered: lines(2)}, "test_calc.py::t::test_b": {Covered: lines(5)}}}, nil
	}
	p.Select = func(keys, files []string) {
		selected = true
		p.Steps[0].Shell = strings.Replace(both, `<testcase classname="t" name="test_b" file="test_calc.py"/>`, "", 1)
	}
	return p, nil
}

// impactWithFake measures a base commit at --per-test, commits a change to
// a() and measures the head with --base HEAD~1 (headEnv set), the Python
// plan replaced by selectiveFake. It returns the head's report.
func impactWithFake(t *testing.T, headEnv ...string) *Report {
	t.Helper()
	registryMu.Lock()
	real := registry["python"]
	registry["python"] = selectiveFake{}
	registryMu.Unlock()
	defer func() { registryMu.Lock(); registry["python"] = real; registryMu.Unlock() }()
	root := t.TempDir()
	testutil.InitRepo(t, root)
	testutil.WriteFile(t, filepath.Join(root, ".gitignore"), "/.coderefinery/*\n")
	testutil.WriteFile(t, filepath.Join(root, "pyproject.toml"), "")
	calc := testutil.WriteFile(t, filepath.Join(root, "calc.py"), "def a():\n    return 1\n\ndef b():\n    return 2\n")
	testutil.Git(t, root, "add", "-A")
	testutil.Git(t, root, "commit", "-qm", "base")
	var log strings.Builder
	opts := Options{Root: root, Config: config.Default(), PerTest: true, Repeat: 1, Verbose: true, Stderr: &log}
	t.Cleanup(func() { t.Log(log.String()) })
	if base, err := Run(context.Background(), opts); err != nil || base.Exit != 0 || len(base.Modules[0].Layers) != 3 {
		t.Fatalf("base: %v %+v", err, base)
	}
	testutil.WriteFile(t, calc, "def a():\n    return 1 + 0\n\ndef b():\n    return 2\n")
	testutil.Git(t, root, "commit", "-qam", "head")
	opts.Base = "HEAD~1"
	for i := 0; i+1 < len(headEnv); i += 2 {
		t.Setenv(headEnv[i], headEnv[i+1])
	}
	head, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(head.Modules) != 1 || head.Modules[0].Impact == nil {
		t.Fatalf("head modules %+v", head.Modules)
	}
	return head
}

// Bug 6: the selected run wrote no footprints; the head snapshot used to
// keep the selection's results alone (1 of 2 tests) and an error footprints
// run, with exit 0. The module is measured whole instead.
func TestImpactMeasuresTheWholeModuleWhenTheSelectedRunLacksALayer(t *testing.T) {
	head := impactWithFake(t)
	m := head.Modules[0]
	if m.Action != ActionRan || !strings.HasPrefix(m.Impact.Fallback, "the selected run stored no footprints: the coverage report maps") {
		t.Fatalf("action %s fallback %q note %q", m.Action, m.Impact.Fallback, m.Note)
	}
	want := []layerRow{{store.Results, store.RunOK, false, false, ""}, {store.Coverage, store.RunOK, false, false, ""},
		{store.Footprints, store.RunOK, false, false, ""}}
	if head.Exit != 0 || m.Tests != (Counts{Pass: 2}) || !reflect.DeepEqual(layerRows(m), want) || len(m.Lost) != 0 {
		t.Fatalf("exit %d tests %+v layers %+v lost %v", head.Exit, m.Tests, layerRows(m), m.Lost)
	}
}

// The guard: a layer the base held that the head cannot have (here no run
// writes footprints) fails measure, named in Lost and the note.
func TestImpactFailsWhenTheHeadLacksALayerTheBaseHad(t *testing.T) {
	head := impactWithFake(t, "FAKE_NO_FOOTPRINTS", "1") // the base has footprints, no head run writes them
	m := head.Modules[0]
	if head.Exit != 2 || !reflect.DeepEqual(m.Lost, []store.Layer{store.Footprints}) ||
		!strings.Contains(m.Note, "impact: the head snapshot lacks the base's footprints") {
		t.Fatalf("exit %d lost %v note %q layers %+v", head.Exit, m.Lost, m.Note, layerRows(m))
	}
	if m.Tests != (Counts{Pass: 2}) {
		t.Errorf("smoke: the whole module still ran: %+v", m.Tests)
	}
}

// Final benchmark 2026-11-09, bug 3: a Go parent row (a test holding
// subtests) is neither a ran nor a carried test, as it is not in Total.
func TestImpactCountsLeaveParentRowsOutAsTheTotalDoes(t *testing.T) {
	run := &testresult.Run{Cases: []testresult.Case{{ID: "pkg/TestTable", Parent: true}, {ID: "pkg/TestTable/a"}}}
	fresh := map[string]bool{"pkg/TestTable": true, "pkg/TestTable/a": true}
	carried := []store.Test{{Key: "pkg/TestOther", Parent: true}, {Key: "pkg/TestOther/x"}, {Key: "pkg/TestOther/y"}, {Key: "pkg/TestPlain"}}
	ran, kept := impactCounts(run, fresh, carried)
	if ran != 1 || kept != 3 {
		t.Fatalf("ran %d carried %d; want 1 (TestTable/a) and 3 (TestOther/x, TestOther/y, TestPlain)", ran, kept)
	}
	if ran, kept := impactCounts(&testresult.Run{}, map[string]bool{}, nil); ran != 0 || kept != 0 {
		t.Errorf("smoke: nothing ran or carried: %d %d", ran, kept)
	}
}
