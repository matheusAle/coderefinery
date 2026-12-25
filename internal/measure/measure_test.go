package measure

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testresult"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

func TestGitBlobIsGitHashObject(t *testing.T) {
	// printf 'hello\n' | git hash-object --stdin
	if got := GitBlob([]byte("hello\n")); got != "ce013625030ba8dba906f756967f9e9ca394464a" {
		t.Fatalf("GitBlob = %s", got)
	}
}

func TestReadTreeOutsideGitSkipsOwnAndCacheDirs(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, filepath.Join(root, "src", "a.py"), "A = 1\n")
	testutil.WriteFile(t, filepath.Join(root, ".coderefinery", "coderefinery.db"), "x")
	testutil.WriteFile(t, filepath.Join(root, "src", "__pycache__", "a.pyc"), "x")
	testutil.WriteFile(t, filepath.Join(root, ".coverage"), "x")
	tree, err := ReadTree(root)
	if err != nil {
		t.Fatal(err)
	}
	if tree.Git || tree.Commit != "" || len(tree.Blobs) != 1 || tree.Blobs["src/a.py"] != blobOf([]byte("A = 1\n"), false) {
		t.Fatalf("tree = %+v", tree)
	}
	again, _ := ReadTree(root)
	testutil.WriteFile(t, filepath.Join(root, ".coderefinery", "work", "raw", "x.xml"), "<x/>")
	third, _ := ReadTree(root)
	if again.Hash != tree.Hash || third.Hash != tree.Hash {
		t.Fatal("the tree hash must not depend on .coderefinery or caches")
	}
}

func TestReadTreeInGitUsesBlobsAndSeesEdits(t *testing.T) {
	root := t.TempDir()
	testutil.InitRepo(t, root)
	testutil.WriteFile(t, filepath.Join(root, "a.go"), "package a\n")
	testutil.Git(t, root, "add", "-A")
	testutil.Git(t, root, "commit", "-qm", "a")
	clean, err := ReadTree(root)
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(testutil.Git(t, root, "rev-parse", "HEAD"))
	if !clean.Git || clean.Commit != head || clean.Dirty || clean.Blobs["a.go"] != GitBlob([]byte("package a\n")) {
		t.Fatalf("clean tree = %+v", clean)
	}
	testutil.WriteFile(t, filepath.Join(root, "a.go"), "package a // edited\n")
	testutil.WriteFile(t, filepath.Join(root, "b.go"), "package a\n")
	edited, _ := ReadTree(root)
	if !edited.Dirty || edited.Hash == clean.Hash || edited.Blobs["a.go"] != GitBlob([]byte("package a // edited\n")) || edited.Blobs["b.go"] == "" {
		t.Fatalf("edited tree = %+v", edited)
	}
	if err := os.Remove(filepath.Join(root, "a.go")); err != nil {
		t.Fatal(err)
	}
	deleted, _ := ReadTree(root)
	if _, ok := deleted.Blobs["a.go"]; ok {
		t.Fatal("a deleted file is still in the tree")
	}
}

func TestReadTreeKeysARootGitIgnoresOnItsContent(t *testing.T) {
	repo := t.TempDir()
	testutil.InitRepo(t, repo)
	testutil.WriteFile(t, filepath.Join(repo, ".gitignore"), "/scratch/\n")
	testutil.WriteFile(t, filepath.Join(repo, "main.go"), "package main\n")
	testutil.Git(t, repo, "add", "-A")
	testutil.Git(t, repo, "commit", "-qm", "repo")
	one, two := filepath.Join(repo, "scratch", "one"), filepath.Join(repo, "scratch", "two")
	testutil.WriteFile(t, filepath.Join(one, "src", "a.py"), "A = 1\n")
	testutil.WriteFile(t, filepath.Join(two, "src", "a.py"), "A = 2\n")
	a, err := ReadTree(one)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := ReadTree(two)
	if a.Git || a.Commit != "" || a.Dirty || !reflect.DeepEqual(a.Blobs, map[string]string{"src/a.py": blobOf([]byte("A = 1\n"), false)}) {
		t.Fatalf("ignored root = %+v", a)
	}
	if a.Hash == b.Hash {
		t.Fatalf("two different copies under an ignored dir share the key %s", a.Hash)
	}
	testutil.WriteFile(t, filepath.Join(two, "src", "a.py"), "A = 1\n")
	if same, _ := ReadTree(two); same.Hash != a.Hash {
		t.Fatal("the same content under another ignored dir must have the same key")
	}
	// smoke: the repo itself is still read through git
	if top, _ := ReadTree(repo); !top.Git || top.Commit == "" || len(top.Blobs) != 2 {
		t.Fatalf("repo root = %+v", top)
	}
}

func TestExcludedMatchesPrefixesAndGlobs(t *testing.T) {
	for _, c := range []struct {
		rel  string
		want bool
	}{{"gen/a.py", true}, {"gen", true}, {"generic/a.py", false}, {"docs/x/y.md", true}, {"src/a_pb2.py", true}, {"src/a.py", false}} {
		if got := Excluded(c.rel, []string{"gen/", "docs/**", "src/*_pb2.py"}); got != c.want {
			t.Errorf("Excluded(%q) = %v", c.rel, got)
		}
	}
}

func TestFlakyIsAStatusChangeAcrossRepetitions(t *testing.T) {
	run := func(statuses map[string]testresult.Status) *testresult.Run {
		r := &testresult.Run{}
		for id, s := range statuses {
			r.Cases = append(r.Cases, testresult.Case{ID: id, Status: s})
		}
		return r
	}
	runs := []*testresult.Run{run(map[string]testresult.Status{"a": "pass", "b": "fail", "c": "pass"}), nil,
		run(map[string]testresult.Status{"a": "fail", "b": "fail", "c": "pass"})}
	if got := flaky(runs); !reflect.DeepEqual(got, map[string]bool{"a": true}) {
		t.Fatalf("flaky = %v", got)
	}
	if got := failing(runs[2], map[string]bool{"a": true}); !reflect.DeepEqual(got, []string{"b"}) {
		t.Fatalf("failing = %v", got)
	}
}

func TestLoadGoProfileMapsImportPathsAndBlocks(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, filepath.Join(root, "svc", "go.mod"), "module example.com/svc\n\ngo 1.22\n")
	profile := testutil.WriteFile(t, filepath.Join(root, "coverage.out"), `mode: count
example.com/svc/calc/calc.go:3.20,5.2 1 4
example.com/svc/calc/calc.go:5.2,7.3 1 0
example.com/svc/calc/calc.go:9.1,9.9 0 0
example.com/svc/calc/calc_test.go:3.1,4.2 1 1
example.com/other/x.go:1.1,2.2 1 1
`)
	cov, err := LoadGoProfile(root, profile)
	if err != nil {
		t.Fatal(err)
	}
	f := cov.Files["svc/calc/calc.go"]
	if len(cov.Files) != 1 || f == nil {
		t.Fatalf("files = %v", cov.Files)
	}
	want := &CoverageFile{Lines: []int{3, 4, 5, 6, 7}, Hit: []int{3, 4, 5},
		Units: []footprint.Unit{{ID: "3.20-5.2", Kind: "block", Line: 3, Column: 20, EndLine: 5, EndColumn: 2},
			{ID: "5.2-7.3", Kind: "block", Line: 5, Column: 2, EndLine: 7, EndColumn: 3}},
		Taken: []string{"3.20-5.2"}}
	if !reflect.DeepEqual(f, want) {
		t.Fatalf("calc.go = %+v\nwant %+v", f, want)
	}
	// with the source at hand, a block's lines are those its statements
	// start on: not the signature, the comment, the blank line or a brace
	testutil.WriteFile(t, filepath.Join(root, "svc", "calc", "sign.go"),
		"package calc\n\nfunc Sign(n int) int {\n\t// negative first\n\n\tif n < 0 {\n\t\treturn -1\n\t}\n\treturn 1\n}\n")
	testutil.WriteFile(t, profile, "mode: count\nexample.com/svc/calc/sign.go:3.22,6.11 1 2\n"+
		"example.com/svc/calc/sign.go:6.11,8.3 1 0\nexample.com/svc/calc/sign.go:9.2,9.10 1 2\n")
	cov, err = LoadGoProfile(root, profile)
	if err != nil {
		t.Fatal(err)
	}
	if sign := cov.Files["svc/calc/sign.go"]; sign == nil || !reflect.DeepEqual([][]int{sign.Lines, sign.Hit}, [][]int{{6, 7, 9}, {6, 9}}) {
		t.Errorf("sign.go = %+v", sign)
	}
}

func TestLoadCoverageDirReadsLcovRelativeToTheModuleAndNeedsAReport(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "out")
	testutil.WriteFile(t, filepath.Join(dir, "lcov.info"), "SF:src/a.js\nDA:1,1\nDA:2,0\nend_of_record\nSF:"+
		filepath.Join(root, "web", "b.js")+"\nDA:4,2\nend_of_record\nSF:/elsewhere/c.js\nDA:1,1\nend_of_record\n")
	cov, err := LoadCoverageDir(root, "web", dir)
	if err != nil {
		t.Fatal(err)
	}
	if cov.Tool != "lcov" || cov.Granularity != footprint.GranLine || len(cov.Files) != 2 ||
		!reflect.DeepEqual(cov.Files["web/src/a.js"], &CoverageFile{Lines: []int{1, 2}, Hit: []int{1}}) ||
		!reflect.DeepEqual(cov.Files["web/b.js"].Hit, []int{4}) {
		t.Fatalf("cov = %+v %+v", cov, cov.Files)
	}
	if _, err := LoadCoverageDir(root, ".", filepath.Join(root, "empty")); err == nil || !strings.Contains(err.Error(), "wrote no coverage.json") {
		t.Fatalf("empty dir: %v", err)
	}
}

// shCall is the call of the suite test at the root running a shell
// command opaque (the env contract).
func shCall(cmd string) *Call {
	return &Call{Project: ".", Suite: "test", Command: []string{"sh", "-c", cmd}}
}

func TestRunStoresCommandLayersWithBitsetsAndFlakyTests(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, filepath.Join(root, "calc.py"), "def f(x):\n    if x:\n        return 1\n    return 2\n")
	// a JUnit report with a test that fails on the 2nd of 2 repetitions,
	// and coverage.py JSON over calc.py
	cmd := `n=$(cat count 2>/dev/null || echo 0); n=$((n+1)); echo $n > count
if [ $n -eq 2 ]; then st='<failure message="x">x</failure>'; else st=''; fi
printf '<testsuite><testcase classname="t" name="test_f" file="test_calc.py">%s</testcase><testcase classname="t" name="test_g" file="test_calc.py"/></testsuite>' "$st" > "$CODEREFINERY_RESULTS"
printf '{"meta":{"version":"7.6","branch_coverage":true},"files":{"calc.py":{"executed_lines":[1,2,3],"missing_lines":[4],"executed_branches":[[2,3]],"missing_branches":[[2,4]]}}}' > "$CODEREFINERY_COVERAGE_DIR/coverage.json"`
	rep, err := Run(context.Background(), Options{Root: root, Config: config.Default(), Call: shCall(cmd), Repeat: 2, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Exit != 0 || len(rep.Modules) != 1 {
		t.Fatalf("exit %d modules %+v", rep.Exit, rep.Modules)
	}
	m := rep.Modules[0]
	if m.Action != ActionRan || m.Tests != (Counts{Pass: 1, Fail: 1, Flaky: 1}) {
		t.Fatalf("module = %+v", m)
	}
	s, err := store.Open(context.Background(), root, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tests, _ := s.Tests(context.Background(), m.Layers[0].Run)
	if len(tests) != 2 || tests[0].Key != "test_calc.py::t::test_f" || !tests[0].Flaky || tests[1].Flaky {
		t.Fatalf("tests = %+v", tests)
	}
	cov, _ := s.Coverage(context.Background(), m.Layers[1].Run)
	units, _ := s.Units(context.Background(), cov[0].FileVersion)
	if len(cov) != 1 || cov[0].Path != "calc.py" || !reflect.DeepEqual(cov[0].Exec.Ints(), []int{1, 2, 3, 4}) ||
		!reflect.DeepEqual(cov[0].Hit.Ints(), []int{1, 2, 3}) || len(units) != 2 || units[0].UID != "2>3" ||
		!reflect.DeepEqual(cov[0].Taken.Ints(), []int{units[0].Ord}) || cov[0].Units.Count() != 2 {
		t.Fatalf("coverage = %+v units %+v", cov, units)
	}
	if snaps, _ := s.Snapshots(context.Background()); len(snaps) != 1 || !snaps[0].Complete {
		t.Fatalf("snapshots = %+v", snaps)
	}
	var raw bytes.Buffer
	if err := rep.Doc().Write(&raw); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Schema   int
		Command  string
		Snapshot report.Snapshot
		Sections struct {
			Modules []ModuleReport
		}
		Findings  []any
		NotJudged []any `json:"not_judged"`
	}
	if err := json.Unmarshal(raw.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Schema != 1 || doc.Command != "measure" || doc.Snapshot.ID != rep.Snapshot.ID || !doc.Snapshot.Complete ||
		len(doc.Sections.Modules) != 1 || doc.Sections.Modules[0].Lang != rep.Modules[0].Lang || doc.Findings == nil || doc.NotJudged == nil {
		t.Errorf("measure JSON: %s", raw.String())
	}
}

// B2 (monorepo audit): a runner that exits non-zero with no failing case
// (Vitest with a browser project whose provider is missing) is a failed
// run with the exit code and the runner's last output, never ok.
func TestMeasureFailsWhenTheRunnerExitsNonZeroWithoutAFailingCase(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, filepath.Join(root, "calc.py"), "def f(x):\n    return x\n")
	cmd := `printf '<testsuite/>' > "$CODEREFINERY_RESULTS"
echo 'first line' >&2
echo 'Error: Cannot find package playwright' >&2
exit 1`
	rep, err := Run(context.Background(), Options{Root: root, Config: config.Default(), Call: shCall(cmd), NoCoverage: true, Repeat: 1, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Modules) != 1 || len(rep.Modules[0].Layers) == 0 {
		t.Fatalf("modules %+v", rep.Modules)
	}
	l := rep.Modules[0].Layers[0]
	if rep.Exit != 2 || l.Layer != store.Results || l.Status != store.RunFailed ||
		!strings.Contains(l.Note, "exited 1") || !strings.Contains(l.Note, "Cannot find package playwright") {
		t.Fatalf("exit %d layer %+v, want 2, a failed results run noting exit 1 and the runner's output", rep.Exit, l)
	}
	// smoke: the same runner exiting 0 is ok
	fine := t.TempDir()
	testutil.WriteFile(t, filepath.Join(fine, "calc.py"), "def f(x):\n    return x\n")
	ok, err := Run(context.Background(), Options{Root: fine, Config: config.Default(), Call: shCall(`printf '<testsuite/>' > "$CODEREFINERY_RESULTS"`), NoCoverage: true, Repeat: 1, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if ok.Exit != 0 || ok.Modules[0].Layers[0].Status != store.RunOK {
		t.Fatalf("smoke: exit %d modules %+v", ok.Exit, ok.Modules)
	}
}

// runner.EnvCoverageDir: an opaque command's coverage dir may hold an
// Istanbul coverage-final.json (c8, nyc, Jest) or a JaCoCo XML; each is
// read by the reader its runner family uses, made repo-relative, and its
// tool named. Both in one dir merge.
func TestLoadCoverageDirReadsIstanbulAndJacoco(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	js := testutil.WriteFile(t, filepath.Join(root, "web", "src", "a.js"), "export function a(x) {\n  if (x) return 1;\n  return 2;\n}\n")
	loc := func(line, from, to int) map[string]any {
		return map[string]any{"start": map[string]int{"line": line, "column": from}, "end": map[string]int{"line": line, "column": to}}
	}
	final, err := json.Marshal(map[string]any{js: map[string]any{"path": js,
		"statementMap": map[string]any{"0": loc(2, 2, 18), "1": loc(2, 9, 18), "2": loc(3, 2, 11)},
		"fnMap":        map[string]any{"0": map[string]any{"name": "a", "decl": loc(1, 16, 17), "loc": loc(1, 20, 4), "line": 1}},
		"branchMap": map[string]any{"0": map[string]any{"type": "if", "loc": loc(2, 2, 18), "line": 2,
			"locations": []any{loc(2, 2, 18), loc(2, 2, 18)}}},
		"s": map[string]int{"0": 1, "1": 1, "2": 0}, "f": map[string]int{"0": 1}, "b": map[string][]int{"0": {1, 0}}}})
	if err != nil {
		t.Fatal(err)
	}
	istanbul := filepath.Join(root, "out-js")
	testutil.WriteFile(t, filepath.Join(istanbul, "coverage-final.json"), string(final))
	cov, err := LoadCoverageDir(root, "web", istanbul)
	if err != nil {
		t.Fatal(err)
	}
	a := cov.Files["web/src/a.js"]
	eqCov(t, "istanbul", []any{cov.Tool, cov.Granularity, covKeys(cov), a.Lines, a.Hit, unitIDsOf(a.Units), a.Taken},
		[]any{"istanbul", footprint.GranBranch, []string{"web/src/a.js"}, []int{2, 3}, []int{2}, []string{"if@2#0.0", "if@2#0.1"},
			[]string{"if@2#0.0"}})

	testutil.WriteFile(t, filepath.Join(root, "svc", "src", "main", "java", "shop", "Calc.java"), "package shop;\n")
	jacoco := filepath.Join(root, "out-java")
	testutil.WriteFile(t, filepath.Join(jacoco, "jacoco.xml"), `<?xml version="1.0"?><!DOCTYPE report PUBLIC "-//JACOCO//DTD Report 1.1//EN" "report.dtd">
<report name="svc"><package name="shop">
 <class name="shop/Calc" sourcefilename="Calc.java"><method name="add" desc="(II)I" line="4"><counter type="INSTRUCTION" missed="2" covered="5"/></method></class>
 <sourcefile name="Calc.java"><line nr="4" mi="0" ci="2" mb="0" cb="0"/><line nr="5" mi="0" ci="2" mb="1" cb="1"/><line nr="6" mi="2" ci="0" mb="0" cb="0"/></sourcefile>
</package></report>`)
	cov, err = LoadCoverageDir(root, "svc", jacoco)
	if err != nil {
		t.Fatal(err)
	}
	calc := cov.Files["svc/src/main/java/shop/Calc.java"]
	eqCov(t, "jacoco", []any{cov.Tool, cov.Granularity, covKeys(cov), calc.Lines, calc.Hit, unitIDsOf(calc.Units), calc.Taken, cov.Methods},
		[]any{"jacoco", footprint.GranBranchCount, []string{"svc/src/main/java/shop/Calc.java"}, []int{4, 5, 6}, []int{4, 5},
			[]string{"5/0", "5/1"}, []string{"5/0"},
			[]MethodCount{{File: "svc/src/main/java/shop/Calc.java", Name: "add", Line: 4, Covered: 5, Missed: 2}}})

	// smoke: both reports in one dir merge, each file from its own report
	both := filepath.Join(root, "out-both")
	testutil.WriteFile(t, filepath.Join(both, "coverage-final.json"), string(final))
	testutil.WriteFile(t, filepath.Join(both, "jacoco.xml"), testutil.ReadFile(t, filepath.Join(jacoco, "jacoco.xml")))
	cov, err = LoadCoverageDir(root, ".", both)
	if err != nil {
		t.Fatal(err)
	}
	eqCov(t, "merged", []any{cov.Tool, covKeys(cov)}, []any{"istanbul + jacoco", []string{"svc/src/main/java/shop/Calc.java", "web/src/a.js"}})
}

func eqCov(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s:\n got %#v\nwant %#v", what, got, want)
	}
}
