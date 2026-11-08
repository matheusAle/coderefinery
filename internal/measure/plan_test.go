package measure

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/footprint"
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
