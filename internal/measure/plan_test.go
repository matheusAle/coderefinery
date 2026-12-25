package measure

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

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

func TestPythonRepoRootsAreOneCovPerTopLevelPackageOfTheRepo(t *testing.T) {
	dir := discover.Resolve(t.TempDir())
	var files []string
	for _, f := range []string{"core/src/mcore/__init__.py", "core/src/mcore/sub/__init__.py", "core/src/mcore/sub/deep.py",
		"api/src/mapi/__init__.py", "api/src/mapi/pricing.py", "docs/conf.py", "setup.py"} {
		files = append(files, testutil.WriteFile(t, filepath.Join(dir, filepath.FromSlash(f)), ""))
	}
	files = append(files, filepath.Join(dir, "api", "tests", "test_price.py"))
	got := PythonRepoRoots(dir, files)
	want := []string{filepath.Join(dir, "api/src/mapi"), filepath.Join(dir, "core/src/mcore"), filepath.Join(dir, "docs"), "setup"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("roots = %v, want %v", got, want)
	}
}

func TestLoadCoveragePyReadsFilesOfOtherProjectsByAbsolutePath(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	core := testutil.WriteFile(t, filepath.Join(root, "core", "src", "mcore", "__init__.py"), "")
	path := testutil.WriteFile(t, filepath.Join(t.TempDir(), "coverage.json"), `{
 "meta": {"version": "7.6.1", "branch_coverage": false},
 "files": {"src/mapi/pricing.py": {"executed_lines": [1, 2], "missing_lines": [3]},
           "`+core+`": {"executed_lines": [1], "missing_lines": [2]},
           "/elsewhere/site-packages/x.py": {"executed_lines": [1], "missing_lines": []}}}`)
	cov, err := LoadCoveragePy(path, root, "api/")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]int{}
	for rel, f := range cov.Files {
		got[rel] = f.Hit
	}
	want := map[string][]int{"api/src/mapi/pricing.py": {1, 2}, "core/src/mcore/__init__.py": {1}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("files = %v, want %v", got, want)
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
	cov, err := LoadCoveragePy(path, t.TempDir(), "svc/")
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
	cov, err := LoadCoveragePy(path, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	f := cov.Files["calc.py"]
	if cov.Granularity != footprint.GranLine || !strings.Contains(cov.Note, "no branch arcs") ||
		!reflect.DeepEqual(f.Lines, []int{1, 2, 3}) || !reflect.DeepEqual(f.Hit, []int{1, 3}) || f.Units != nil {
		t.Fatalf("got %+v / %+v", cov, f)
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
