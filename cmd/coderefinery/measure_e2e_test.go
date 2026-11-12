package main

// End to end: `coderefinery measure` through the dispatcher on scratch
// copies of the fixtures, reading back what it stored.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/measure"
	"github.com/matheusAle/coderefinery/internal/store"
	"github.com/matheusAle/coderefinery/internal/testutil"
)

type measured struct {
	code           int
	stdout, stderr string
	doc            measureDoc
}

type measureDoc struct {
	Schema   int    `json:"schema"`
	Command  string `json:"command"`
	Snapshot struct {
		ID     int64  `json:"id"`
		Commit string `json:"commit"`
		Tree   string `json:"tree"`
		Dirty  bool   `json:"dirty"`
	} `json:"snapshot"`
	Sections struct {
		Modules []struct {
			Dir, Lang, Tool, Action string
			Suite, Runner, Kind     string
			InputHash               string   `json:"input_hash"`
			Commands                []string `json:"commands"`
			Layers                  []struct {
				Layer   string `json:"layer"`
				Run     int64  `json:"run"`
				Status  string `json:"status"`
				Carried bool   `json:"carried"`
				Note    string `json:"note"`
			} `json:"layers"`
			Tests struct{ Pass, Fail, Skip, Error, Flaky int } `json:"tests"`
			Note  string                                       `json:"note"`
		} `json:"modules"`
		Unmeasured []struct{ File, Note string } `json:"unmeasured"`
		Carried    []string                      `json:"carried"`
	} `json:"sections"`
	Findings  []any `json:"findings"`
	NotJudged []any `json:"not_judged"`
}

// fixtureCalls is the measure call of each single-project fixture: the
// command its tests ran before every measure was a call (the commands of
// harness/suites.txt), run from the fixture root as the suite test.
var fixtureCalls = map[string][]string{
	"python": words(".venv/bin/python -m pytest"), "python-footprints": words(".venv/bin/python -m pytest"),
	"python-tests": words(".venv/bin/python -m pytest"), "python-setup": words(".venv/bin/python -m pytest"),
	"typescript": words("npx vitest run"), "ts-footprints": words("npx vitest run"), "ts-tests": words("npx vitest run"),
	"react": words("npx vitest run"), "javascript": words("node --test"), "js-footprints": words("npx jest"),
	"js-jest-tests": words("npx jest"), "go": words("go test ./..."), "go-footprints": words("go test ./..."),
	"go-tests": words("go test ./..."), "java-footprints": words("mvn -q test"),
	"rust-footprints": words("cargo nextest run --workspace"),
}

func words(s string) []string { return strings.Fields(s) }

// withCall is args with root's fixture call appended (--suite test --
// <command>), unless args name a call already.
func withCall(root string, args []string) []string {
	if slices.Contains(args, "--") || slices.ContainsFunc(args, func(a string) bool { return a == "--suite" || strings.HasPrefix(a, "--suite=") }) {
		return args
	}
	command, ok := fixtureCalls[filepath.Base(root)]
	if !ok {
		return args
	}
	return append(append(append([]string(nil), args...), "--suite", "test", "--"), command...)
}

// measureRun runs `measure --json` on root: the call args name, else the
// call of root's fixture (withCall).
func measureRun(t *testing.T, root string, args ...string) measured {
	t.Helper()
	code, stdout, stderr := runCapture(append([]string{"measure", "--root", root, "--json"}, withCall(root, args)...), "v0.0.0-test")
	m := measured{code: code, stdout: stdout, stderr: stderr}
	if strings.HasPrefix(stdout, "{") {
		if err := json.Unmarshal([]byte(stdout), &m.doc); err != nil {
			t.Fatalf("stdout is not the JSON document: %v\n%s", err, stdout)
		}
	}
	return m
}

// gitRoot makes root a committed repository that ignores the store.
func gitRoot(t *testing.T, root string) {
	t.Helper()
	testutil.InitRepo(t, root)
	testutil.WriteFile(t, filepath.Join(root, ".gitignore"), "/.coderefinery/*\n!/.coderefinery/config.json\n.venv\n__pycache__/\n")
	testutil.Git(t, root, "add", "-A")
	testutil.Git(t, root, "commit", "-qm", "fixture")
}

// actions is module dir -> action.
func (m measured) actions() map[string]string {
	out := map[string]string{}
	for _, mod := range m.doc.Sections.Modules {
		out[mod.Dir] = mod.Action
	}
	return out
}

// layers is "layer:status" per module dir, in order.
func (m measured) layers(dir string) []string {
	var out []string
	for _, mod := range m.doc.Sections.Modules {
		if mod.Dir != dir {
			continue
		}
		for _, l := range mod.Layers {
			out = append(out, l.Layer+":"+l.Status)
		}
	}
	return out
}

func openStore(t *testing.T, root string) *store.Store {
	t.Helper()
	s, err := store.Open(context.Background(), root, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// runOf is the snapshot's run of a layer for module dir.
func runOf(t *testing.T, s *store.Store, snapshot int64, dir string, layer store.Layer) store.Run {
	t.Helper()
	runs, err := s.Runs(context.Background(), snapshot)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runs {
		if r.Module.Dir == dir && r.Key.Layer == layer {
			return r
		}
	}
	t.Fatalf("no %s run for %s in snapshot %d (have %+v)", layer, dir, snapshot, runs)
	return store.Run{}
}

func needPython(t *testing.T, root string) {
	t.Helper()
	py := filepath.Join(root, ".venv", "bin", "python")
	if err := exec.Command(py, "-c", "import pytest, coverage, pytest_cov").Run(); err != nil {
		t.Skipf("the fixture venv lacks pytest/coverage/pytest-cov (run fixtures/setup-tests.sh): %v", err)
	}
}

func TestMeasurePerTestStoresResultsCoverageAndFootprintsThenReusesThem(t *testing.T) {
	root := copyFixture(t, "python-footprints")
	needPython(t, root)
	gitRoot(t, root)

	first := measureRun(t, root, "--per-test")
	if first.code != 0 {
		t.Fatalf("exit %d\nstdout %s\nstderr %s", first.code, first.stdout, first.stderr)
	}
	if first.doc.Schema != 1 || first.doc.Command != "measure" || first.doc.Snapshot.ID == 0 || first.doc.Snapshot.Dirty {
		t.Fatalf("header = %+v", first.doc)
	}
	if got := first.actions(); !reflect.DeepEqual(got, map[string]string{".": "ran"}) {
		t.Fatalf("actions = %v", got)
	}
	if got, want := first.layers("."), []string{"results:ok", "coverage:ok", "footprints:ok"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("layers = %v, want %v", got, want)
	}
	if mod := first.doc.Sections.Modules[0]; mod.Tool != "pytest" || mod.Tests.Pass != 8 || mod.Tests.Fail != 0 {
		t.Fatalf("module = %+v", mod)
	}
	if strings.Contains(first.stdout, "test session starts") || !strings.Contains(first.stderr, "test session starts") {
		t.Fatal("test output must go to stderr, never into the JSON on stdout")
	}
	if entries, _ := os.ReadDir(filepath.Join(root, ".coderefinery", "work", "raw")); len(entries) != 0 {
		t.Fatalf("raw reports left behind without --keep-raw: %v", entries)
	}

	s := openStore(t, root)
	ctx := context.Background()
	snap := first.doc.Snapshot.ID
	tests, err := s.Tests(ctx, runOf(t, s, snap, ".", store.Results).ID)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]store.TestStatus{}
	for _, tc := range tests {
		keys[tc.Key] = tc.Status
	}
	for _, want := range []string{"tests/test_quote.py::test_vip_quote_total", "tests/unit/test_pricing.py::test_negative_totals_are_rejected"} {
		if keys[want] != store.TestPass {
			t.Errorf("test %q = %q, want pass (have %v)", want, keys[want], keys)
		}
	}
	cov, err := s.Coverage(ctx, runOf(t, s, snap, ".", store.Coverage).ID)
	if err != nil {
		t.Fatal(err)
	}
	var pricing *store.FileCoverage
	for i := range cov {
		if cov[i].Path == "src/shop/pricing.py" {
			pricing = &cov[i]
		}
		if strings.HasPrefix(cov[i].Path, "tests/") {
			t.Errorf("a test file has coverage: %s", cov[i].Path)
		}
	}
	if pricing == nil {
		t.Fatalf("no coverage for src/shop/pricing.py in %+v", cov)
	}
	if pricing.Granularity != "branch" || !pricing.Hit.Has(10) || !pricing.Hit.Has(17) || !pricing.Exec.Has(13) || pricing.Units.Count() < 6 {
		t.Fatalf("pricing coverage = gran %s exec %v hit %v units %d", pricing.Granularity, pricing.Exec.Ints(), pricing.Hit.Ints(), pricing.Units.Count())
	}
	fps, err := s.Footprints(ctx, runOf(t, s, snap, ".", store.Footprints).ID)
	if err != nil {
		t.Fatal(err)
	}
	var negative []int
	for _, fp := range fps {
		if fp.Test == "tests/unit/test_pricing.py::test_negative_totals_are_rejected" && fp.Path == "src/shop/pricing.py" {
			negative = fp.Lines.Ints()
		}
	}
	if !containsAll(negative, 9, 10) || containsAny(negative, 11, 12, 13) {
		t.Fatalf("footprint of the negative-total test in pricing.py = %v, want 9,10 and not 11-13", negative)
	}

	// unchanged inputs: nothing runs, every layer is the stored one
	second := measureRun(t, root, "--per-test")
	if second.code != 0 || second.actions()["."] != "reused" || strings.Contains(second.stderr, "test session starts") {
		t.Fatalf("rerun: exit %d actions %v\nstderr %s", second.code, second.actions(), second.stderr)
	}
	if second.doc.Snapshot.ID != snap {
		t.Fatalf("same tree, snapshot %d then %d", snap, second.doc.Snapshot.ID)
	}
	for i, l := range second.doc.Sections.Modules[0].Layers {
		if l.Run != first.doc.Sections.Modules[0].Layers[i].Run {
			t.Fatalf("reused layer %s points at run %d, first run was %d", l.Layer, l.Run, first.doc.Sections.Modules[0].Layers[i].Run)
		}
	}
	// a lower level is in the stored runs too: still nothing runs
	if low := measureRun(t, root); low.actions()["."] != "reused" || strings.Contains(low.stderr, "test session starts") {
		t.Fatalf("level 0 after --per-test: %v\n%s", low.actions(), low.stderr)
	}
	// --fresh re-runs and replaces the run of the same key
	fresh := measureRun(t, root, "--per-test", "--fresh")
	if fresh.actions()["."] != "ran" || !strings.Contains(fresh.stderr, "test session starts") {
		t.Fatalf("--fresh: %v", fresh.actions())
	}
	// a new commit with an edited source is a new snapshot whose module re-runs
	testutil.WriteFile(t, filepath.Join(root, "src", "shop", "pricing.py"),
		testutil.ReadFile(t, filepath.Join(root, "src", "shop", "pricing.py"))+"\n\ndef unused():\n    return 1\n")
	edited := measureRun(t, root, "--per-test")
	if edited.actions()["."] != "ran" || edited.doc.Snapshot.ID == snap || !edited.doc.Snapshot.Dirty {
		t.Fatalf("after an edit: actions %v snapshot %+v", edited.actions(), edited.doc.Snapshot)
	}
}

func containsAll(list []int, want ...int) bool {
	set := map[int]bool{}
	for _, v := range list {
		set[v] = true
	}
	for _, w := range want {
		if !set[w] {
			return false
		}
	}
	return true
}

func containsAny(list []int, want ...int) bool {
	for _, w := range want {
		if containsAll(list, w) {
			return true
		}
	}
	return false
}

// twoModules is a root with two Python projects, a/ (python-tests) and
// b/ (python-footprints).
func twoModules(t *testing.T) string {
	t.Helper()
	root := filepath.Join(filepath.Dir(copyFixture(t, "python-tests")), "mono")
	for dir, fixture := range map[string]string{"a": "python-tests", "b": "python-footprints"} {
		src := copyFixture(t, fixture)
		needPython(t, src)
		if err := os.MkdirAll(root, 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(src, filepath.Join(root, dir)); err != nil {
			t.Fatal(err)
		}
	}
	gitRoot(t, root)
	return root
}

func TestMeasureChangedRunsOnlyTheModulesWithChanges(t *testing.T) {
	root := twoModules(t)
	// --changed and module grouping are the module path's (diff's) until R1
	all := legacyMeasure(t, root)
	if all.code != 0 || !reflect.DeepEqual(all.actions(), map[string]string{"a": "ran", "b": "ran"}) {
		t.Fatalf("first: exit %d %v\n%s", all.code, all.actions(), all.stderr)
	}
	if got := all.layers("b"); !reflect.DeepEqual(got, []string{"results:ok", "coverage:ok"}) {
		t.Fatalf("b layers = %v", got)
	}
	testutil.WriteFile(t, filepath.Join(root, "b", "src", "shop", "extra.py"), "def extra():\n    return 2\n")

	changed := legacyMeasure(t, root, "--changed", "--fresh")
	if changed.code != 0 || !reflect.DeepEqual(changed.actions(), map[string]string{"a": "reused", "b": "ran"}) {
		t.Fatalf("--changed --fresh: exit %d %v\n%s", changed.code, changed.actions(), changed.stderr)
	}
	if strings.Count(changed.stderr, "test session starts") != 1 {
		t.Fatalf("--changed ran %d suites, want 1\n%s", strings.Count(changed.stderr, "test session starts"), changed.stderr)
	}
	for _, mod := range changed.doc.Sections.Modules {
		if mod.Dir == "a" && !mod.Layers[0].Carried {
			t.Fatalf("a's results should be carried from the first snapshot: %+v", mod.Layers)
		}
	}

	// a module never measured at its inputs, unchanged in git: --changed skips it
	testutil.Git(t, root, "add", "-A")
	testutil.Git(t, root, "commit", "-qm", "extra")
	testutil.WriteFile(t, filepath.Join(root, "a", "src", "billing", "note.py"), "X = 1\n")
	testutil.Git(t, root, "add", "-A")
	testutil.Git(t, root, "commit", "-qm", "note")
	testutil.WriteFile(t, filepath.Join(root, "b", "src", "shop", "extra.py"), "def extra():\n    return 3\n")
	skipped := legacyMeasure(t, root, "--changed")
	if !reflect.DeepEqual(skipped.actions(), map[string]string{"a": "skipped", "b": "ran"}) {
		t.Fatalf("--changed after a committed edit of a: %v", skipped.actions())
	}
}

func TestMeasurePlanRunsNothingAndCreatesNoStore(t *testing.T) {
	root := copyFixture(t, "python-footprints")
	needPython(t, root)
	code, stdout, stderr := runCapture(append([]string{"measure", "--root", root, "--plan", "--per-test"}, withCall(root, nil)...), "v1")
	if code != 0 || strings.Contains(stderr, "test session starts") {
		t.Fatalf("exit %d\n%s", code, stderr)
	}
	for _, want := range []string{". test: pytest (behind .venv/bin/python -m): would run", "--cov=src --cov-branch --cov-context=test", "-p coderefinery_targets"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("plan lacks %q:\n%s", want, stdout)
		}
	}
	if _, err := os.Stat(filepath.Join(root, ".coderefinery")); !os.IsNotExist(err) {
		t.Fatalf(".coderefinery exists after --plan: %v", err)
	}
}

// junitCommand writes a JUnit report with the named passing and failing tests.
func junitCommand(pass, fail string) string {
	xml := `<testsuite name="s"><testcase classname="suite" name="` + pass + `" file="t.py"/>`
	if fail != "" {
		xml += `<testcase classname="suite" name="` + fail + `" file="t.py"><failure message="boom">boom</failure></testcase>`
	}
	return `printf '%s' '` + xml + `</testsuite>' > "$CODEREFINERY_RESULTS"`
}

func commandRoot(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "cmd")
	testutil.WriteFile(t, filepath.Join(root, "calc.py"), "def f():\n    return 1\n")
	return root
}

func TestMeasureExitCodes(t *testing.T) {
	root := commandRoot(t)
	ok := measureRun(t, root, "--no-coverage", "--suite", "test", "--", "sh", "-c", junitCommand("test_a", ""))
	if ok.code != 0 || ok.doc.Sections.Modules[0].Tests.Pass != 1 || ok.doc.Sections.Modules[0].Lang != "command" {
		t.Fatalf("passing command: %d %+v\n%s", ok.code, ok.doc.Sections.Modules, ok.stderr)
	}
	failed := measureRun(t, root, "--no-coverage", "--suite", "test", "--", "sh", "-c", junitCommand("test_a", "test_b"))
	if failed.code != 2 || !reflect.DeepEqual(failed.layers("."), []string{"results:failed"}) ||
		!strings.Contains(failed.doc.Sections.Modules[0].Layers[0].Note, "1 failing: t.py::suite::test_b") {
		t.Fatalf("failing test: exit %d %+v", failed.code, failed.doc.Sections.Modules)
	}
	none := measureRun(t, root, "--no-coverage", "--suite", "test", "--", "true")
	if none.code != 2 || !strings.Contains(none.doc.Sections.Modules[0].Layers[0].Note, "the runner wrote no results") {
		t.Fatalf("no results: exit %d %+v", none.code, none.doc.Sections.Modules)
	}
	noCov := measureRun(t, root, "--suite", "test", "--", "sh", "-c", junitCommand("test_a", ""))
	if noCov.code != 2 || !reflect.DeepEqual(noCov.layers("."), []string{"results:ok", "coverage:error"}) {
		t.Fatalf("command without coverage reports: exit %d %v", noCov.code, noCov.layers("."))
	}
	usage := []struct {
		args []string
		want string
	}{
		{[]string{"--bogus"}, "coderefinery: unknown flag --bogus\nRun \"coderefinery measure --help\" for its flags.\n"},
		{[]string{"--per-test", "--no-coverage"}, "coderefinery: --per-test needs coverage: drop --no-coverage\n"},
		{[]string{"--repeat", "0"}, "coderefinery: --repeat needs an integer ≥ 1, got \"0\"\n"},
		{[]string{"--mutants=some"}, "coderefinery: --mutants=some: want changed or all\n"},
		{[]string{"--base", "main", "--changed"}, "coderefinery: --changed does not combine with --suite: use --base HEAD --affected\n"},
		{[]string{"--base-bundle", "x.db.gz"}, "coderefinery: --base-bundle needs --base REF\n"},
		{[]string{"--set", "store.keep=0"}, "coderefinery: config: store.keep must be ≥ 1, got 0\n"},
		{[]string{"--set", "thresholds.crapp=3"}, "coderefinery: --set thresholds.crapp=3: unknown key thresholds.crapp\n"},
		{[]string{"--config", filepath.Join(root, "missing.json")}, "coderefinery: " + filepath.Join(root, "missing.json") + ": cannot read: no such file or directory\n"},
	}
	for _, u := range usage {
		code, stdout, stderr := runCapture(append(append([]string{"measure", "--root", root}, u.args...), "--suite", "test", "--", "true"), "v1")
		if code != 1 || stdout != "" || !strings.HasPrefix(stderr, u.want) {
			t.Errorf("%v: exit %d stdout %q stderr %q, want exit 1 and %q", u.args, code, stdout, stderr, u.want)
		}
	}
	// the engine is wired (cmd/coderefinery/mutator.go): a module with no results is exit 2, not "not wired"
	if code, _, stderr := runCapture([]string{"--root", root, "measure", "--mutants", "--suite", "test", "--", "true"}, "v1"); code != 2 ||
		strings.Contains(stderr, "not wired") || !strings.Contains(stderr, "the runner wrote no results") {
		t.Errorf("--mutants with no results: exit %d %q", code, stderr)
	}
}

func TestMeasureConfigTestCommandAndPrecedence(t *testing.T) {
	root := commandRoot(t)
	testutil.WriteFile(t, filepath.Join(root, ".coderefinery", "config.json"),
		`{"measure": {"test-command": {".": "`+strings.ReplaceAll(junitCommand("from_file", ""), `"`, `\"`)+`"}}}`)
	other := testutil.WriteFile(t, filepath.Join(root, "other.json"),
		`{"measure": {"test-command": {".": "`+strings.ReplaceAll(junitCommand("from_flag", ""), `"`, `\"`)+`"}}}`)
	names := func(m measured) []string {
		s := openStore(t, root)
		tests, err := s.Tests(context.Background(), m.doc.Sections.Modules[0].Layers[0].Run)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, tc := range tests {
			out = append(out, tc.Name)
		}
		sort.Strings(out)
		return out
	}
	// config measure.test-command is the module path's (diff's) until R1
	fromFile := legacyMeasure(t, root, "--no-coverage")
	if fromFile.code != 0 || fromFile.doc.Sections.Modules[0].Lang != "python" || !reflect.DeepEqual(names(fromFile), []string{"from_file"}) {
		t.Fatalf("config test-command: exit %d %+v\n%s", fromFile.code, fromFile.doc.Sections.Modules, fromFile.stderr)
	}
	fromConfig := legacyMeasure(t, root, "--no-coverage", "--config", other)
	if !reflect.DeepEqual(names(fromConfig), []string{"from_flag"}) {
		t.Fatalf("--config: %v", names(fromConfig))
	}
	// --set beats the file (the root key "." cannot be addressed, a module's can)
	if err := os.MkdirAll(filepath.Join(root, "svc"), 0o777); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, filepath.Join(root, "svc", "pyproject.toml"), "")
	testutil.WriteFile(t, filepath.Join(root, "svc", "m.py"), "X = 1\n")
	set := legacyMeasure(t, root, "--no-coverage", "--set", "measure.test-command.svc="+junitCommand("from_set", ""))
	if set.actions()["svc"] != "ran" {
		t.Fatalf("svc not measured: %v\n%s", set.actions(), set.stderr)
	}
	for _, mod := range set.doc.Sections.Modules {
		if mod.Dir == "svc" && (mod.Tests.Pass != 1 || !strings.Contains(mod.Commands[0], "from_set")) {
			t.Fatalf("--set test-command for svc: %+v", mod)
		}
	}
}

func TestMeasureGoThroughATestCommand(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	root := copyFixture(t, "go-tests")
	gitRoot(t, root)
	cmd := `go test -json -count=1 -covermode=count -coverprofile="$CODEREFINERY_COVERAGE_DIR/coverage.out" ./... > "$CODEREFINERY_RESULTS"`
	m := measureRun(t, root, "--suite", "test", "--", "sh", "-c", cmd)
	if m.code != 2 && m.code != 0 {
		t.Fatalf("exit %d\n%s", m.code, m.stderr)
	}
	if got := m.layers("."); len(got) != 2 || got[1] != "coverage:ok" {
		t.Fatalf("layers = %v\n%s", got, m.stderr)
	}
	s := openStore(t, root)
	cov, err := s.Coverage(context.Background(), m.doc.Sections.Modules[0].Layers[1].Run)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, c := range cov {
		paths = append(paths, c.Path)
		if c.Granularity != "block" || c.Units.Count() == 0 {
			t.Errorf("%s: granularity %s, %d units", c.Path, c.Granularity, c.Units.Count())
		}
	}
	if want := []string{"pricing/checkout.go", "pricing/pricing.go"}; !reflect.DeepEqual(paths, want) {
		t.Fatalf("covered files = %v, want %v", paths, want)
	}
	tests, err := s.Tests(context.Background(), m.doc.Sections.Modules[0].Layers[0].Run)
	if err != nil || len(tests) == 0 || !strings.HasPrefix(tests[0].Key, "example.com/gotests/pricing::Test") {
		t.Fatalf("go tests = %+v, %v", tests, err)
	}
}

// Two different project copies under a git-ignored dir (the oracle's and
// bench's scratch copies) get their own snapshot keys, from their content:
// git lists none of their files.
func TestMeasureKeysCopiesUnderAnIgnoredDirOnTheirContent(t *testing.T) {
	repo := t.TempDir()
	testutil.InitRepo(t, repo)
	testutil.WriteFile(t, filepath.Join(repo, ".gitignore"), "/scratch/\n")
	testutil.Git(t, repo, "add", "-A")
	testutil.Git(t, repo, "commit", "-qm", "repo")
	trees := map[string]string{}
	for _, copy := range []string{"one", "two"} {
		root := filepath.Join(repo, "scratch", copy)
		testutil.WriteFile(t, filepath.Join(root, "pyproject.toml"), "[project]\nname = \"p\"\n")
		testutil.WriteFile(t, filepath.Join(root, "src", "p.py"), "def f():\n    return \""+copy+"\"\n")
		m := measureRun(t, root, "--plan", "--suite", "test", "--", "true")
		if m.code != 0 || m.doc.Snapshot.Commit != "" || len(m.doc.Snapshot.Tree) != 64 {
			t.Fatalf("%s: exit %d snapshot %+v\n%s", copy, m.code, m.doc.Snapshot, m.stderr)
		}
		trees[copy] = m.doc.Snapshot.Tree
	}
	const emptyTree = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	if trees["one"] == trees["two"] || trees["one"] == emptyTree || trees["two"] == emptyTree {
		t.Fatalf("snapshot trees %v", trees)
	}
}

// measure --mutants --plan lists exactly the sites upstream's mutator
// judges in its --no-coverage run (harness/values: every site), by byte
// span and text, runs nothing and writes no store. The mutant ids and
// outcomes are the oracle's; this proves the plan names the same sites.
func TestMeasureMutantsPlanListsUpstreamsSites(t *testing.T) {
	for _, fixture := range []string{"python", "go"} {
		t.Run(fixture, func(t *testing.T) {
			root := copyFixture(t, fixture)
			m := measureRun(t, root, "--mutants", "--plan")
			var doc struct {
				Sections struct {
					Modules []struct {
						Mutants *measure.SitesPlan `json:"mutants"`
					} `json:"modules"`
				} `json:"sections"`
			}
			if err := json.Unmarshal([]byte(m.stdout), &doc); err != nil || m.code != 0 || len(doc.Sections.Modules) == 0 {
				t.Fatalf("exit %d (%v):\n%s\n%s", m.code, err, m.stdout, m.stderr)
			}
			var got []string
			total := 0
			for _, mod := range doc.Sections.Modules {
				if mod.Mutants == nil {
					t.Fatalf("a module without sites:\n%s", m.stdout)
				}
				total += mod.Mutants.Sites
				for _, f := range mod.Mutants.Files {
					for _, fn := range f.Functions {
						for _, s := range fn.Sites {
							got = append(got, fmt.Sprintf("%s %d-%d %s -> %s", s.File, s.Start, s.End, s.Original, s.Replacement))
						}
					}
				}
			}
			raw, err := os.ReadFile(filepath.Join("..", "..", "harness", "values", "mutate", fixture, "include-uncovered.json"))
			if err != nil {
				t.Fatal(err)
			}
			var values struct {
				Mutants []struct {
					File, Original, Replacement string
					Start, End                  int
				} `json:"mutants"`
			}
			if err := json.Unmarshal(raw, &values); err != nil {
				t.Fatal(err)
			}
			var want []string
			for _, v := range values.Mutants {
				want = append(want, fmt.Sprintf("%s %d-%d %s -> %s", v.File, v.Start, v.End, v.Original, v.Replacement))
			}
			sort.Strings(got)
			sort.Strings(want)
			if total != len(want) || !reflect.DeepEqual(got, want) {
				t.Fatalf("%d sites, upstream %d:\n got %v\nwant %v", total, len(want), got, want)
			}
			if _, err := os.Stat(filepath.Join(root, ".coderefinery", "coderefinery.db")); err == nil {
				t.Error("--plan wrote a store")
			}
			code, text, _ := runCapture(append([]string{"measure", "--root", root, "--mutants", "--plan"}, withCall(root, nil)...), "v0.0.0-test")
			if code != 0 || !strings.Contains(text, fmt.Sprintf("  mutant sites: %d in ", len(want))) {
				t.Errorf("text (exit %d):\n%s", code, text)
			}
		})
	}
}
