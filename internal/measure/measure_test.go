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

	"github.com/matheusAle/coderefinery/internal/config"
	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/report"
	"github.com/matheusAle/coderefinery/internal/store"
	"github.com/matheusAle/coderefinery/internal/testresult"
	"github.com/matheusAle/coderefinery/internal/testutil"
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

func TestInputHashChangesWithModuleFilesInputsAndToolchainOnly(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, filepath.Join(root, "a", "x.py"), "X = 1\n")
	testutil.WriteFile(t, filepath.Join(root, "b", "y.py"), "Y = 1\n")
	testutil.WriteFile(t, filepath.Join(root, "uv.lock"), "v1")
	m := Module{Lang: "python", Dir: filepath.Join(root, "a"), Rel: "a"}
	p := &Plan{Tool: "pytest", Toolchain: "python 3.12"}
	hash := func() string {
		tree, err := ReadTree(root)
		if err != nil {
			t.Fatal(err)
		}
		return tree.InputHash(m, p, []string{"uv.lock", "absent.lock"})
	}
	base := hash()
	testutil.WriteFile(t, filepath.Join(root, "b", "y.py"), "Y = 2\n")
	if hash() != base {
		t.Fatal("another module's file changed a's hash")
	}
	testutil.WriteFile(t, filepath.Join(root, "uv.lock"), "v2")
	lock := hash()
	if lock == base {
		t.Fatal("a root input did not change the hash")
	}
	p.Toolchain = "python 3.13"
	if hash() == lock {
		t.Fatal("the toolchain did not change the hash")
	}
}

type fakeLang struct {
	name string
	find func(root, file string) (string, string)
}

func (f fakeLang) Name() string                { return f.name }
func (f fakeLang) Markers() []string           { return []string{"mod.txt"} }
func (f fakeLang) Plan(env Env) (*Plan, error) { return &Plan{Tool: "fake"}, nil }

type finderLang struct{ fakeLang }

func (f finderLang) ModuleOf(root, file string) (string, string) { return f.find(root, file) }

func TestGroupUsesMarkersFindersAndNamesUnmeasuredFiles(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, filepath.Join(root, "svc", "pyproject.toml"), "")
	files := []string{
		testutil.WriteFile(t, filepath.Join(root, "svc", "pkg", "a.py"), ""),
		testutil.WriteFile(t, filepath.Join(root, "tool.py"), ""),
		testutil.WriteFile(t, filepath.Join(root, "lib.rb"), ""), // no language
	}
	modules, unmeasured := group(root, files)
	var got []string
	for _, m := range modules {
		got = append(got, m.Lang+":"+m.Rel+":"+strings.Join(relAll(root, m.Files), ","))
	}
	if want := []string{"python:.:tool.py", "python:svc:svc/pkg/a.py"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("modules = %v, want %v", got, want)
	}
	if len(unmeasured) != 0 {
		t.Fatalf("unmeasured = %v", unmeasured)
	}
	unregister := func(name string) { registryMu.Lock(); delete(registry, name); registryMu.Unlock() }
	if _, ok := Lookup("go"); !ok {
		Register(finderLang{fakeLang{name: "go", find: func(root, file string) (string, string) {
			if strings.Contains(file, "stray") {
				return "", "no go.mod above stray.go"
			}
			return root, ""
		}}})
		defer unregister("go")
		goFiles := []string{testutil.WriteFile(t, filepath.Join(root, "stray.go"), ""), testutil.WriteFile(t, filepath.Join(root, "x", "ok.go"), "")}
		mods, un := group(root, goFiles)
		if len(mods) != 1 || mods[0].Rel != "." || !reflect.DeepEqual(un, []Unmeasured{{File: "stray.go", Note: "no go.mod above stray.go"}}) {
			t.Fatalf("finder: modules %+v unmeasured %+v", mods, un)
		}
	}
	if _, ok := Lookup("rust"); !ok {
		_, un := group(root, []string{testutil.WriteFile(t, filepath.Join(root, "r.rs"), "")})
		if !reflect.DeepEqual(un, []Unmeasured{{File: "r.rs", Note: "no measure plan for rust yet: pass --test-command"}}) {
			t.Fatalf("unregistered language: %+v", un)
		}
	}
}

func relAll(root string, files []string) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = rel(root, f)
	}
	return out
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

func TestStoreKeepsOneModuleFailurePerModule(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, filepath.Join(root, "a", "pyproject.toml"), "")
	testutil.WriteFile(t, filepath.Join(root, "a", "x.py"), "")
	testutil.WriteFile(t, filepath.Join(root, "b", "pyproject.toml"), "")
	testutil.WriteFile(t, filepath.Join(root, "b", "y.py"), "")
	cfg := config.Default()
	cfg.Measure.TestCommand = map[string]string{
		"a": `printf '<testsuite><testcase classname="t" name="ok" file="t.py"/></testsuite>' > "$CODEREFINERY_RESULTS"`,
		"b": "exit 3",
	}
	rep, err := Run(context.Background(), Options{Root: root, Config: cfg, NoCoverage: true, Repeat: 1, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, m := range rep.Modules {
		got[m.Dir] = string(m.Layers[0].Status) + " " + m.Layers[0].Note
	}
	want := map[string]string{"a": "ok ", "b": "error the runner wrote no results (results); exit 3"}
	if rep.Exit != 2 || !reflect.DeepEqual(got, want) {
		t.Fatalf("exit %d layers %v, want 2 and %v", rep.Exit, got, want)
	}
}

// Bug 8 of the 2026-11-09 re-benchmark: a measure of some files keeps the
// files it measures, and gives each module every source file a whole
// measure would select, for what its coverage covers (Python: one --cov per
// top-level package of them all, not of the selected file's alone).
func TestAFileScopedModuleKnowsAllItsSources(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	testutil.WriteFile(t, filepath.Join(root, "pyproject.toml"), "")
	docs := testutil.WriteFile(t, filepath.Join(root, "docs", "conf.py"), "x = 1\n")
	testutil.WriteFile(t, filepath.Join(root, "src", "pkg", "calc.py"), "def f():\n    return 1\n")
	testutil.WriteFile(t, filepath.Join(root, "tests", "test_calc.py"), "def test_f():\n    pass\n")
	testutil.WriteFile(t, filepath.Join(root, "other", "pyproject.toml"), "")
	testutil.WriteFile(t, filepath.Join(root, "other", "o.py"), "y = 2\n")
	files, err := SelectFiles(root, []string{"docs/conf.py"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	modules, _ := group(root, files)
	if err := addSources(root, nil, nil, modules); err != nil {
		t.Fatal(err)
	}
	if len(modules) != 1 || !reflect.DeepEqual(modules[0].Files, []string{docs}) {
		t.Fatalf("modules %+v", modules)
	}
	if got := modules[0].sources(); !reflect.DeepEqual(relAll(root, got), []string{"docs/conf.py", "src/pkg/calc.py"}) {
		t.Fatalf("sources %v (want the module's own source files, not other/)", relAll(root, got))
	}
	if roots := PythonSourceRoots(root, modules[0].sources()); !reflect.DeepEqual(roots, []string{"docs", "src"}) {
		t.Errorf("--cov roots %v", roots)
	}
	if roots := PythonSourceRoots(root, modules[0].Files); !reflect.DeepEqual(roots, []string{"docs"}) {
		t.Errorf("smoke: the selection alone has one root: %v", roots)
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
