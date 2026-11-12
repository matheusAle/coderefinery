package measure

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/store"
	"github.com/matheusAle/coderefinery/internal/testutil"
)

func TestPythonIsRegisteredWithItsMarkers(t *testing.T) {
	l, ok := Lookup("python")
	if !ok {
		t.Fatal("python not registered")
	}
	if got, want := l.Markers(), []string{"pyproject.toml", "pytest.ini", "setup.cfg"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("markers = %v, want %v", got, want)
	}
	if _, ok := Lookup("cobol"); ok {
		t.Fatal("cobol should not be registered")
	}
}

func TestRegisterTwicePanics(t *testing.T) {
	defer func() {
		if r := recover(); r == nil || !strings.Contains(r.(string), `"python" registered twice`) {
			t.Fatalf("recover = %v", r)
		}
	}()
	Register(python{})
}

func TestSlugNamesTheModuleDirBelowTheLanguage(t *testing.T) {
	cases := map[[2]string]string{
		{"python", "."}:       "python",
		{"go", "svc/api"}:     "go/svc__api",
		{"typescript", "web"}: "typescript/web",
	}
	for in, want := range cases {
		if got := Slug(in[0], in[1]); got != want {
			t.Errorf("Slug(%q, %q) = %q, want %q", in[0], in[1], got, want)
		}
	}
}

func TestVersionAtLeastTreatsUnknownAsRecent(t *testing.T) {
	cases := []struct {
		v      string
		ma, mi int
		want   bool
	}{{"7.6.1", 6, 3, true}, {"6.2", 6, 3, false}, {"6.3rc1", 6, 3, true}, {"", 5, 0, true}, {"7", 5, 0, false}, {"2.12.1", 2, 8, true}}
	for _, c := range cases {
		if got := versionAtLeast(c.v, c.ma, c.mi); got != c.want {
			t.Errorf("versionAtLeast(%q, %d, %d) = %v, want %v", c.v, c.ma, c.mi, got, c.want)
		}
	}
}

func TestPythonSourceRootsAreOneCovPerTopLevelPackage(t *testing.T) {
	dir := t.TempDir()
	files := []string{filepath.Join(dir, "src", "shop", "cart.py"), filepath.Join(dir, "docs", "conf.py"),
		filepath.Join(dir, "tests", "test_cart.py"), filepath.Join(dir, "setup.py")}
	if got, want := PythonSourceRoots(dir, files), []string{"docs", "setup", "src"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("roots = %v, want %v", got, want)
	}
}

func TestLoadCoveragePyKeepsArcsAsUnitsAndDropsTestFiles(t *testing.T) {
	path := testutil.WriteFile(t, filepath.Join(t.TempDir(), "coverage.json"), `{
 "meta": {"version": "7.6.1", "branch_coverage": true},
 "files": {
  "src/calc.py": {"executed_lines": [1, 2, 4], "missing_lines": [5],
                   "executed_branches": [[2, 4]], "missing_branches": [[2, 5]]},
  "tests/test_calc.py": {"executed_lines": [1], "missing_lines": [], "executed_branches": [], "missing_branches": []}
 }}`)
	cov, err := LoadCoveragePy(path, "svc/")
	if err != nil {
		t.Fatal(err)
	}
	if cov.Tool != "coverage.py 7.6.1" || cov.Granularity != footprint.GranBranch || cov.Note != "" {
		t.Fatalf("header = %q %q %q", cov.Tool, cov.Granularity, cov.Note)
	}
	if len(cov.Files) != 1 {
		t.Fatalf("files = %v, want only svc/src/calc.py", cov.Files)
	}
	f := cov.Files["svc/src/calc.py"]
	want := &CoverageFile{Lines: []int{1, 2, 4, 5}, Hit: []int{1, 2, 4},
		Units: []footprint.Unit{{ID: "2>4", Kind: "arc", Line: 2, To: 4}, {ID: "2>5", Kind: "arc", Line: 2, To: 5}},
		Taken: []string{"2>4"}}
	if !reflect.DeepEqual(f, want) {
		t.Fatalf("file = %+v, want %+v", f, want)
	}
}

func TestLoadCoveragePyWithoutArcsIsLineCoverageWithANote(t *testing.T) {
	path := testutil.WriteFile(t, filepath.Join(t.TempDir(), "coverage.json"), `{
 "meta": {"version": "6.0", "branch_coverage": false},
 "files": {"calc.py": {"executed_lines": [3, 1], "missing_lines": [2]}}}`)
	cov, err := LoadCoveragePy(path, "")
	if err != nil {
		t.Fatal(err)
	}
	f := cov.Files["calc.py"]
	if cov.Granularity != footprint.GranLine || !strings.Contains(cov.Note, "no branch arcs") ||
		!reflect.DeepEqual(f.Lines, []int{1, 2, 3}) || !reflect.DeepEqual(f.Hit, []int{1, 3}) || f.Units != nil {
		t.Fatalf("got %+v / %+v", cov, f)
	}
}

func TestPythonPlanRunsPytestWithACovPerRootAndIgnoresTheStore(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, filepath.Join(root, "pyproject.toml"), "[tool.pytest.ini_options]\n")
	src := testutil.WriteFile(t, filepath.Join(root, "src", "calc.py"), "def f():\n    return 1\n")
	env := Env{Root: root, Out: filepath.Join(root, ".coderefinery", "work", "raw", "python"),
		Module: Module{Lang: "python", Dir: root, Rel: ".", Files: []string{src}}, Level: Level{Coverage: true}}
	p, err := python{}.Plan(env)
	if err != nil {
		t.Fatal(err)
	}
	if p.Hint != "" {
		t.Skipf("python toolchain not available: %s", p.Hint)
	}
	run := strings.Join(p.Steps[0].Argv, " ")
	covFlags := []string{"--cov=src", "--cov-branch"} // pytest-cov
	if !strings.Contains(run, "pytest-cov") && strings.Contains(run, "-m coverage run") {
		covFlags = []string{"--branch", "--source=src"} // coverage run -m pytest
	}
	for _, want := range append(covFlags, "-m pytest", "--junitxml="+p.Results,
		"--ignore="+filepath.Join(root, ".coderefinery")) {
		if !strings.Contains(run, want) {
			t.Errorf("run step %q lacks %q", run, want)
		}
	}
	if p.Tool != "pytest" || p.Results != filepath.Join(env.Out, "results.xml") || p.Coverage == nil || p.Footprints != nil {
		t.Fatalf("plan = %+v", p)
	}
	if !strings.Contains(p.Toolchain, "python 3.") || !strings.Contains(p.Toolchain, "pytest ") {
		t.Fatalf("toolchain = %q", p.Toolchain)
	}
	cmd := p.Mutate.Command(root, "/w/results.xml", []string{"tests/test_calc.py::test_f"})
	if got := strings.Join(cmd.Argv[len(cmd.Argv)-1:], ""); got != "tests/test_calc.py::test_f" || !p.Mutate.Selects {
		t.Fatalf("mutate command = %v", cmd.Argv)
	}
}

func TestLoadLcovLinesKeepsBranchCountsPerLine(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, filepath.Join(root, "src", "a.ts"), "x\n")
	lcov := filepath.Join(root, "lcov.info")
	testutil.WriteFile(t, lcov, "SF:src/a.ts\nDA:1,3\nDA:2,0\nBRDA:1,0,0,2\nBRDA:1,0,1,0\nBRDA:1,1,0,-\nend_of_record\n"+
		"SF:src/a.test.ts\nDA:1,1\nend_of_record\n")
	cov, err := LoadLcovLines(root, ".", lcov)
	if err != nil {
		t.Fatal(err)
	}
	if len(cov.Files) != 1 {
		t.Fatalf("files = %v (the test file is left out)", cov.Files)
	}
	f := cov.Files["src/a.ts"]
	if f == nil || !reflect.DeepEqual(f.Lines, []int{1, 2}) || !reflect.DeepEqual(f.Hit, []int{1}) || f.Granularity != footprint.GranBranchCount {
		t.Fatalf("file = %+v", f)
	}
	want := []footprint.Unit{
		{ID: "1/0", Kind: footprint.GranBranchCount, Line: 1, Arm: 1, Of: 3},
		{ID: "1/1", Kind: footprint.GranBranchCount, Line: 1, Arm: 2, Of: 3},
		{ID: "1/2", Kind: footprint.GranBranchCount, Line: 1, Arm: 3, Of: 3},
	}
	if !reflect.DeepEqual(f.Units, want) || !reflect.DeepEqual(f.Taken, []string{"1/0"}) {
		t.Fatalf("units = %+v taken = %v", f.Units, f.Taken)
	}
	testutil.WriteFile(t, lcov, "SF:src/a.ts\nDA:1,1\nend_of_record\n")
	if cov, _ := LoadLcovLines(root, ".", lcov); cov.Files["src/a.ts"].Granularity != "" || len(cov.Files["src/a.ts"].Units) != 0 {
		t.Fatalf("no BRDA: %+v", cov.Files["src/a.ts"])
	}
}

// fakePython is a project whose .venv python answers measure's probe with
// these versions ("" = the module is not installed).
func fakePython(t *testing.T, coverage, pytestCov string) (string, Env) {
	t.Helper()
	root := discover.Resolve(t.TempDir())
	probe := `{"python":"3.12.3","pytest":"9.2.0"`
	if coverage != "" {
		probe += `,"coverage":"` + coverage + `"`
	}
	if pytestCov != "" {
		probe += `,"pytest_cov":"` + pytestCov + `"`
	}
	writeMode(t, filepath.Join(root, ".venv", "bin", "python"), "#!/bin/sh\necho '"+probe+"}'\n", 0o755)
	testutil.WriteFile(t, filepath.Join(root, "pyproject.toml"), "[tool.pytest.ini_options]\n")
	src := testutil.WriteFile(t, filepath.Join(root, "app", "a.py"), "x = 1\n")
	return root, Env{Root: root, Out: filepath.Join(root, ".coderefinery", "work", "raw", "python"),
		Module: Module{Lang: "python", Dir: root, Rel: ".", Files: []string{src}}, Level: Level{Coverage: true, PerTest: true}}
}

func TestPythonPerTestAddsThePluginAndTheHelper(t *testing.T) {
	root, env := fakePython(t, "7.17.1", "7.0.0")
	p, err := python{}.Plan(env)
	if err != nil || p.Hint != "" || p.Footprints == nil || len(p.Steps) != 3 {
		t.Fatalf("plan %+v (%v)", p, err)
	}
	run, helper := p.Steps[0], p.Steps[2]
	data := filepath.Join(env.Out, "coverage", ".coverage")
	files := footprint.NewPythonFiles(env.Out)
	if got := strings.Join(run.Argv, " "); !strings.Contains(got, " --cov=app --cov-branch --cov-context=test --cov-report= ") ||
		!strings.HasSuffix(got, " -p "+footprint.PythonPlugin) {
		t.Errorf("pytest argv %s", got)
	}
	if want := append([]string{"COVERAGE_FILE=" + data}, files.Env(os.Getenv("PYTHONPATH"))...); !reflect.DeepEqual(run.Env, want) {
		t.Errorf("env %v", run.Env)
	}
	py := filepath.Join(root, ".venv", "bin", "python")
	if !reflect.DeepEqual(helper.Argv, []string{py, "-I", files.Helper, data, root, files.Contexts}) || !helper.Optional {
		t.Errorf("helper step %+v", helper)
	}
	if discover.Exists(files.Dir) {
		t.Error("planning writes nothing")
	}
	if err := p.Prepare(); err != nil || !discover.IsFile(files.Helper) || !discover.IsFile(filepath.Join(files.Dir, footprint.PythonPlugin+".py")) {
		t.Errorf("prepare writes the collector under the raw dir: %v", err)
	}
}

// coverage.py 4.x has no `coverage json` and no contexts: the plain pytest
// run, coverage and footprints Missing with the upgrade line (not a Hint:
// the results are still measured).
func TestCoveragePyBefore5RunsPytestWithCoverageMissing(t *testing.T) {
	root, env := fakePython(t, "4.5.4", "2.10.1")
	p, err := python{}.Plan(env)
	if err != nil {
		t.Fatal(err)
	}
	py := filepath.Join(root, ".venv", "bin", "python")
	want := map[store.Layer]string{
		store.Coverage:   "coverage.py 4.5.4 has no `coverage json` (5.0+ does): run " + py + " -m pip install -U coverage pytest-cov",
		store.Footprints: "no footprints: no per-test contexts (they need coverage.py 5+ and pytest-cov 2.8+): run " + py + " -m pip install -U coverage pytest-cov",
	}
	if p.Hint != "" || p.Coverage != nil || p.Footprints != nil || !reflect.DeepEqual(p.Missing, want) || len(p.Steps) != 1 {
		t.Fatalf("plan: hint %q, missing %v, steps %+v", p.Hint, p.Missing, p.Steps)
	}
	if got := p.Steps[0].Display(); !strings.HasPrefix(got, py+" -m pytest --junitxml=") || strings.Contains(got, "--cov") {
		t.Errorf("run %s", got)
	}
	env.Level.PerTest = false
	if p, _ = (python{}).Plan(env); !reflect.DeepEqual(p.missingLayers(), []store.Layer{store.Coverage}) {
		t.Errorf("level 0 missing %v", p.Missing)
	}
	// smoke: 5.0 has `coverage json`: nothing is missing
	_, env = fakePython(t, "5.0", "2.10.1")
	if p, _ = (python{}).Plan(env); p.Missing != nil || p.Coverage == nil {
		t.Errorf("5.0 plan: missing %v", p.Missing)
	}
}

func TestOldCoveragePyGetsNoContextsAndCOVERAGE_FILE(t *testing.T) {
	// coverage.py 5.0 with pytest-cov 2.7: pytest-cov rejects --cov-context, coverage has no --data-file
	root, env := fakePython(t, "5.0", "2.7.1")
	p, _ := python{}.Plan(env)
	data := filepath.Join(env.Out, "coverage", ".coverage")
	if run := strings.Join(p.Steps[0].Argv, " "); p.Hint != "" || strings.Contains(run, "--cov-context") || !strings.Contains(run, "--cov-branch --cov-report=") {
		t.Fatalf("pytest argv %s", run)
	}
	if report := p.Steps[1]; strings.Contains(strings.Join(report.Argv, " "), "--data-file") || !reflect.DeepEqual(report.Env, []string{"COVERAGE_FILE=" + data}) || !report.Optional {
		t.Errorf("report step %+v", report)
	}
	py := filepath.Join(root, ".venv", "bin", "python")
	if _, err := p.Footprints(); err == nil || err.Error() != "no per-test contexts (they need coverage.py 5+ and pytest-cov 2.8+): run "+py+" -m pip install -U coverage pytest-cov" {
		t.Errorf("footprints: %v", err)
	}
	// coverage.py 5.5 with pytest-cov 2.12: contexts and the collector, still COVERAGE_FILE for the report
	_, env = fakePython(t, "5.5", "2.12.1")
	if p, _ = (python{}).Plan(env); len(p.Steps) != 3 || !strings.Contains(strings.Join(p.Steps[0].Argv, " "), "--cov-context=test") ||
		p.Steps[1].Env == nil || strings.Contains(strings.Join(p.Steps[1].Argv, " "), "--data-file") {
		t.Errorf("5.5 plan: %+v", p.Steps)
	}
	// pytest-cov 2.7 predates --cov-context even with coverage.py 7
	_, env = fakePython(t, "7.17", "2.7.1")
	if p, _ = (python{}).Plan(env); strings.Contains(strings.Join(p.Steps[0].Argv, " "), "--cov-context") {
		t.Errorf("pytest-cov 2.7 plan: %+v", p.Steps[0])
	}
	// coverage.py 6.2 without pytest-cov: `coverage run` reads COVERAGE_FILE too
	_, env = fakePython(t, "6.2", "")
	if p, _ = (python{}).Plan(env); !strings.Contains(strings.Join(p.Steps[0].Argv, " "), "-m coverage run --branch --source=app -m pytest") ||
		!reflect.DeepEqual(p.Steps[0].Env, []string{"COVERAGE_FILE=" + filepath.Join(env.Out, "coverage", ".coverage")}) {
		t.Errorf("6.2 coverage run: %+v", p.Steps[0])
	}
	// smoke: 6.3 and later pass --data-file and no extra env
	_, env = fakePython(t, "6.3", "")
	if p, _ = (python{}).Plan(env); !strings.Contains(strings.Join(p.Steps[1].Argv, " "), "--data-file="+filepath.Join(env.Out, "coverage", ".coverage")) || p.Steps[1].Env != nil {
		t.Errorf("6.3 report: %+v", p.Steps[1])
	}
}
