package measure

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/testplan"
	"github.com/coderefinery-dev/coderefinery/internal/testresult"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

func wantEq[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s\n got %#v\nwant %#v", what, got, want)
	}
}

// pytestInvocation is the call of suite at project dir rel under root,
// recognised, with its raw outputs under the store as P2 lays them out.
func pytestInvocation(t *testing.T, root, rel, suite string, argv ...string) runner.Invocation {
	t.Helper()
	r, ok := runner.Recognise(argv)
	if !ok || r.Name != "pytest" {
		t.Fatalf("%q is not recognised as pytest: %v", argv, r)
	}
	raw := filepath.Join(root, ".coderefinery", "work", "raw", strings.ReplaceAll(rel, "/", "__"), suite)
	return runner.Invocation{Runner: r, Argv: argv, Root: root, Dir: filepath.Join(root, filepath.FromSlash(rel)),
		Results: filepath.Join(raw, "results.xml"), CoverageDir: filepath.Join(raw, "coverage")}
}

// fakePythons puts interpreters and launchers on PATH whose probe finds
// pytest, coverage and pytest-cov (versions), whatever they are asked.
func fakePythons(t *testing.T, versions string) {
	t.Helper()
	bin := t.TempDir()
	for _, name := range []string{"python", "python3", "uv", "poetry"} {
		testutilWrite(t, filepath.Join(bin, name), "#!/bin/sh\necho '"+versions+"'\n")
	}
	testutilWrite(t, filepath.Join(bin, "pytest"), "#!"+filepath.Join(bin, "python")+"\n") // its shebang names the fake
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// fullPython is a probe of a modern toolchain.
const fullPython = `{"python": "3.12.3", "pytest": "9.2.0", "coverage": "7.17.1", "pytest_cov": "7.0.0", "pythonpath": "ok"}`

// pytest-cov writes a JSON report from 4.1 and takes --cov-context from
// 2.8: before, no report is asked of it and `coverage json` writes the
// one measure reads; before 2.8 the run has no contexts either
// (python-footprints' version matrix runs them for real).
func TestWrappedPytestAsksOldPytestCovOnlyForWhatItHas(t *testing.T) {
	// the report paths are relative to cov, each case's own root (the probe is cached per dir)
	cov := "<cov>"
	json := []string{"python", "-m", "coverage", "json", "--show-contexts", "--data-file=" + filepath.Join(cov, ".coverage"), "-o", filepath.Join(cov, "coverage.json")}
	for _, c := range []struct {
		pytestCov string
		flags     []string // measure's coverage flags, after --cov-branch
		steps     [][]string
	}{
		{"4.1.0", []string{"--cov-context=test", "--cov-report=json:" + filepath.Join(cov, "coverage.json")}, nil},
		{"4.0.0", []string{"--cov-context=test", "--cov-report="}, [][]string{json}},
		{"2.7.1", []string{"--cov-report="}, [][]string{json}},
	} {
		t.Run("pytest-cov "+c.pytestCov, func(t *testing.T) {
			fakePythons(t, `{"python": "3.12.3", "pytest": "9.2.0", "coverage": "7.0.0", "pytest_cov": "`+c.pytestCov+`"}`)
			root := discover.Resolve(t.TempDir())
			testutil.WriteFile(t, filepath.Join(root, "src", "shop", "price.py"), "def price():\n    return 1\n")
			inv := pytestInvocation(t, root, ".", "unit", "python", "-m", "pytest")
			p := prepared(t, inv, runner.Level{Coverage: true}, runner.Selection{})
			rel := func(words []string) []string { // cov's paths as <cov>/...
				out := make([]string, len(words))
				for i, w := range words {
					out[i] = strings.ReplaceAll(w, inv.CoverageDir, cov)
				}
				return out
			}
			argv := rel(p.Steps[0].Argv)
			at := slices.Index(argv, "--cov-branch")
			if at < 0 {
				t.Fatalf("no --cov-branch in %q", argv)
			}
			wantEq(t, "coverage flags", argv[at+1:], c.flags)
			var steps [][]string
			for _, s := range p.Steps[1:] {
				steps = append(steps, rel(s.Argv))
				if !s.Optional {
					t.Errorf("the report step %q is not optional", s.Argv)
				}
			}
			wantEq(t, "the steps after the run", steps, c.steps)
		})
	}
}

// The pytest family of design-monorepo §5.2 on each level and launcher:
// the user's words first and untouched, measure's appended.
func TestWrappedPytestKeepsTheUsersMarkers(t *testing.T) {
	fakePythons(t, fullPython)
	root := discover.Resolve(t.TempDir())
	testutil.WriteFile(t, filepath.Join(root, "api", "src", "mapi", "pricing.py"), "def price():\n    return 1\n")
	testutil.WriteFile(t, filepath.Join(root, "api", "tests", "test_price.py"), "def test_price():\n    pass\n")
	t.Setenv("PYTHONPATH", "/site")
	raw := filepath.Join(root, ".coderefinery", "work", "raw", "api", "unit")
	cov := filepath.Join(raw, "coverage")
	reporter := []string{"--junitxml=" + filepath.Join(raw, "results.xml"), "-o", "junit_family=xunit1", "--maxfail=0",
		"--ignore=" + filepath.Join(root, ".coderefinery")}
	covFlags := []string{"--cov=" + filepath.Join(root, "api", "src", "mapi"), "--cov-branch", "--cov-context=test", "--cov-report=json:" + filepath.Join(cov, "coverage.json")}
	plugins := filepath.Join(raw, "footprints")
	perTestEnv := []string{"COVERAGE_FILE=" + filepath.Join(cov, ".coverage"), "COVERAGE_CORE=ctrace",
		"CODEREFINERY_TARGETS_DIR=" + filepath.Join(cov, "targets"), "PYTHONPATH=" + plugins + ":/site",
		"CODEREFINERY_CONTEXTS=" + filepath.Join(cov, "contexts.json")}
	cat := func(lists ...[]string) []string {
		var out []string
		for _, l := range lists {
			out = append(out, l...)
		}
		return out
	}
	cases := []struct {
		name    string
		command []string
		level   runner.Level
		tests   []string
		argv    []string
		env     []string
	}{
		{"results only, behind uv run, the user's -m marker kept",
			[]string{"uv", "run", "pytest", "-m", "not integration"}, runner.Level{}, nil,
			cat([]string{"uv", "run", "pytest", "-m", "not integration"}, reporter), nil},
		{"coverage, python -m with the user's ini file and path",
			[]string{"python", "-m", "pytest", "-c", "pytest-integration.ini", "tests"}, runner.Level{Coverage: true}, nil,
			cat([]string{"python", "-m", "pytest", "-c", "pytest-integration.ini", "tests"}, reporter, covFlags),
			[]string{"COVERAGE_FILE=" + filepath.Join(cov, ".coverage")}},
		{"per-test behind poetry run: the user's -x stays, --maxfail=0 after it wins",
			[]string{"poetry", "run", "py.test", "-x"}, runner.Level{Coverage: true, PerTest: true}, nil,
			cat([]string{"poetry", "run", "py.test", "-x"}, reporter, covFlags, []string{"-p", "coderefinery_targets", "-p", "coderefinery_footprints"}),
			perTestEnv},
		{"a selection, the venv's script, the user's PYTHONPATH kept behind measure's plugins",
			[]string{"PYTHONPATH=lib", ".venv/bin/pytest", "tests"}, runner.Level{},
			[]string{"api/tests/test_price.py::test_price", "api/tests/test_cart.py"},
			cat([]string{".venv/bin/pytest", "tests"}, reporter, []string{"-p", "coderefinery_select"}),
			[]string{"PYTHONPATH=lib", "CODEREFINERY_SELECT=" + filepath.Join(raw, "select.json"), "PYTHONPATH=" + plugins + ":lib"}},
		{"per-test and a selection behind uv run python3 -m: one PYTHONPATH",
			[]string{"uv", "run", "python3", "-m", "pytest"}, runner.Level{Coverage: true, PerTest: true}, []string{"api/tests/test_price.py::test_price"},
			cat([]string{"uv", "run", "python3", "-m", "pytest"}, reporter, covFlags,
				[]string{"-p", "coderefinery_targets", "-p", "coderefinery_footprints", "-p", "coderefinery_select"}),
			cat(perTestEnv, []string{"CODEREFINERY_SELECT=" + filepath.Join(raw, "select.json")})},
		{"measure's flags go before the user's --: every word after it is a path",
			[]string{"python3", "-m", "pytest", "-k", "fast", "--", "tests/test_price.py"}, runner.Level{}, nil,
			cat([]string{"python3", "-m", "pytest", "-k", "fast"}, reporter, []string{"--", "tests/test_price.py"}), nil},
	}
	for _, c := range cases {
		inv := pytestInvocation(t, root, "api", "unit", c.command...)
		p := prepared(t, inv, c.level, runner.Selection{Tests: c.tests})
		argv, env := p.Steps[0].Argv, p.Steps[0].Env
		wantEq(t, c.name+": argv", argv, c.argv)
		wantEq(t, c.name+": env", env, c.env)
	}

	var sel map[string][]string
	if err := json.Unmarshal([]byte(testutil.ReadFile(t, filepath.Join(raw, "select.json"))), &sel); err != nil {
		t.Fatal(err)
	}
	wantEq(t, "the last selection, rootdir-relative (the project dir)", sel,
		map[string][]string{"ids": {"tests/test_price.py::test_price"}, "files": {}})
	for _, f := range []string{"coderefinery_select.py", "coderefinery_targets.py", "coderefinery_footprints.py"} {
		if !discover.IsFile(filepath.Join(plugins, f)) {
			t.Errorf("plugin %s not written under %s", f, plugins)
		}
	}
	if !discover.IsDir(cov) {
		t.Error("the coverage dir is created")
	}

	// smoke: at the repo root the plugins just written under the store are
	// no source root, and the env contract is not what a pytest run gets
	inv := pytestInvocation(t, root, ".", "unit", "pytest")
	argv, env := wrapStep(t, inv, runner.Level{Coverage: true}, runner.Selection{})
	wantEq(t, "root: one --cov for the package of the repo", argv[len(argv)-4], "--cov="+filepath.Join(root, "api", "src", "mapi"))
	for _, e := range env {
		if strings.HasPrefix(e, runner.EnvResults+"=") {
			t.Errorf("a recognised pytest got the env contract: %v", env)
		}
	}
}

func TestWrappedPytestSelectionSplitsIdsFromFiles(t *testing.T) {
	keys, files := pytestSelection([]string{"a/tests/test_x.py::test_y[1]", "a/tests/test_z.py", "a/tests/test_x.py::C::test_m"})
	wantEq(t, "ids", keys, []string{"a/tests/test_x.py::test_y[1]", "a/tests/test_x.py::C::test_m"})
	wantEq(t, "whole files", files, []string{"a/tests/test_z.py"})
}

// requirePytestVenv skips unless the fixture's .venv has pytest and
// pytest-cov (fixtures/setup-tests.sh links it).
func requirePytestVenv(t *testing.T, fixture string) string {
	t.Helper()
	requireTools(t, "python3")
	py := filepath.Join(fixturePath(t, fixture), ".venv", "bin", "python")
	if err := exec.Command(py, "-c", "import pytest, pytest_cov").Run(); err != nil {
		t.Skipf("%s has no pytest and pytest-cov (run fixtures/setup-tests.sh): %v", py, err)
	}
	return py
}

// wrappedRun is a wrapped call run natively from its project dir, its
// outputs read by the loaders measure uses.
type wrappedRun struct {
	inv    runner.Invocation
	argv   []string
	output string
	run    *testresult.Run
	cov    *Coverage
	doc    *footprint.Doc
}

// runWrappedPython wraps inv at level and sel, runs it and loads the results,
// the coverage (Coverage) and the footprints (PerTest).
func runWrappedPython(t *testing.T, inv runner.Invocation, level runner.Level, sel runner.Selection) wrappedRun {
	t.Helper()
	r := runFamily(t, inv, level, sel)
	w := wrappedRun{inv: inv, argv: r.plan.Steps[0].Argv, output: r.log, run: r.out.results}
	if r.out.exit != 0 || w.run == nil {
		t.Fatalf("%s: exit %d %s\n%s", strings.Join(w.argv, " "), r.out.exit, r.out.resultErr, r.log)
	}
	if level.Coverage {
		if w.cov = r.out.coverage; w.cov == nil {
			t.Fatalf("coverage: %s\n%s", r.out.covErr, r.log)
		}
	}
	if level.PerTest {
		w.doc = r.footprints(t)
	}
	return w
}

func caseStatuses(r *testresult.Run) map[string]string {
	out := map[string]string{}
	for _, c := range r.Cases {
		if !c.Parent {
			out[c.ID] = string(c.Status)
		}
	}
	return out
}

func hasLine(lines []int, l int) bool { return slices.Contains(lines, l) }

// monorepoPython is a copy of fixtures/monorepo-python with its .venv linked.
func monorepoPython(t *testing.T) (root, py string) {
	t.Helper()
	py = requirePytestVenv(t, "monorepo-python")
	root = discover.Resolve(t.TempDir())
	copyProject(t, fixturePath(t, "monorepo-python"), root, ".venv")
	return root, filepath.Join(root, ".venv", "bin", "python")
}

// The README's three suites, wrapped and run natively: each suite's own
// coverage as the README lists it. Coverage is repo-wide (P3): a suite
// reports the files of every project, those it never loads at 0%.
func TestWrappedPytestRunsTheMonorepoPythonSuites(t *testing.T) {
	root, py := monorepoPython(t)
	full := runner.Level{Coverage: true, PerTest: true}
	const core, pricing, checkout = "core/src/mcore/__init__.py", "api/src/mapi/pricing.py", "api/src/mapi/checkout.py"

	coreUnit := runWrappedPython(t, pytestInvocation(t, root, "core", "unit", py, "-m", "pytest"), full, runner.Selection{})
	wantEq(t, "core/unit: its 3 tests passed", caseStatuses(coreUnit.run), map[string]string{
		"core/tests/test_core.py::test_clamp_lifts_a_value_below_the_range":  "pass",
		"core/tests/test_core.py::test_clamp_keeps_a_value_inside_the_range": "pass",
		"core/tests/test_core.py::test_round2_keeps_two_decimals":            "pass",
	})
	wantEq(t, "core/unit: repo-wide: api's files are in the report, unexecuted", covKeys(coreUnit.cov),
		[]string{"api/src/mapi/__init__.py", checkout, pricing, core})
	wantEq(t, "core/unit: api's files are at 0%", []int{len(coreUnit.cov.Files[pricing].Hit), len(coreUnit.cov.Files[checkout].Hit)}, []int{0, 0})
	c := coreUnit.cov.Files[core]
	wantEq(t, "core/unit: clamp's high arm (5), to_cents (14) and percent_of (18) unexecuted",
		[]bool{hasLine(c.Hit, 3), hasLine(c.Hit, 5), hasLine(c.Hit, 10), hasLine(c.Hit, 14), hasLine(c.Hit, 18)},
		[]bool{true, false, true, false, false})
	taken := func(ids ...string) []bool {
		var out []bool
		for _, id := range ids {
			out = append(out, slices.Contains(c.Taken, id))
		}
		return out
	}
	wantEq(t, "core/unit: branch arcs, clamp's n > hi arm (4>5) not taken", taken("2>3", "2>4", "4>6", "4>5"), []bool{true, true, true, false})
	wantEq(t, "core/unit: branch footprints from the in-process helper (no line fallback)",
		[]string{coreUnit.doc.Granularity, coreUnit.doc.Note}, []string{footprint.GranBranch, ""})
	low := coreUnit.doc.Tests["core/tests/test_core.py::test_clamp_lifts_a_value_below_the_range"]
	if low == nil || low.Covered[core] == nil {
		t.Fatalf("core/unit: no footprint of the low-arm test: %v", coreUnit.doc.Tests)
	}
	wantEq(t, "core/unit: the low-arm test's lines and target", []any{low.Covered[core].Lines, low.Targets},
		[]any{[]int{2, 3}, []footprint.Target{{File: core, Line: 1, Name: "clamp"}}})

	apiUnit := runWrappedPython(t, pytestInvocation(t, root, "api", "unit", py, "-m", "pytest"), full, runner.Selection{})
	wantEq(t, "api/unit: addopts' -m 'not integration' kept: the 3 price tests", caseStatuses(apiUnit.run), map[string]string{
		"api/tests/test_price.py::test_price_applies_a_discount":              "pass",
		"api/tests/test_price.py::test_price_caps_the_discount_at_50_percent": "pass",
		"api/tests/test_price.py::test_price_in_cents_converts_the_price":     "pass",
	})
	wantEq(t, "api/unit: checkout_total (checkout.py 5) at 0%, pricing all run",
		[]bool{hasLine(apiUnit.cov.Files[checkout].Hit, 5), hasLine(apiUnit.cov.Files[pricing].Hit, 6), hasLine(apiUnit.cov.Files[pricing].Hit, 10)},
		[]bool{false, true, true})
	wantEq(t, "api/unit: repo-wide: core's file is in the report", covKeys(apiUnit.cov),
		[]string{"api/src/mapi/__init__.py", checkout, pricing, core})
	cents := apiUnit.doc.Tests["api/tests/test_price.py::test_price_in_cents_converts_the_price"]
	wantEq(t, "api/unit: the cents test calls price_in_cents only (to_cents is its callee, not a target)", cents.Targets,
		[]footprint.Target{{File: pricing, Line: 9, Name: "price_in_cents"}})
	wantEq(t, "api/unit: the footprint of the cents test names core's to_cents body (14)",
		hasLine(cents.Covered[core].Lines, 14), true)

	apiIntegration := runWrappedPython(t, pytestInvocation(t, root, "api", "integration", py, "-m", "pytest", "-c", "pytest-integration.ini"),
		runner.Level{Coverage: true}, runner.Selection{})
	wantEq(t, "api/integration: the ini's -m integration kept: the one checkout test", caseStatuses(apiIntegration.run),
		map[string]string{"api/tests/test_checkout.py::test_checkout_adds_the_lines": "pass"})
	wantEq(t, "api/integration: covers checkout_total, not price_in_cents (pricing.py 10)",
		[]bool{hasLine(apiIntegration.cov.Files[checkout].Hit, 5), hasLine(apiIntegration.cov.Files[pricing].Hit, 10)},
		[]bool{true, false})
	if apiIntegration.doc != nil || discover.Exists(filepath.Join(apiIntegration.inv.CoverageDir, "contexts.json")) {
		t.Error("api/integration at level 0: no footprints")
	}

	// smoke: the integration test is in the unit suite's files but not run by it
	if _, ran := caseStatuses(apiUnit.run)["api/tests/test_checkout.py::test_checkout_adds_the_lines"]; ran {
		t.Error("api/unit ran the integration test")
	}
}

// A selection (impact, a mutant's covering tests) runs only the selected
// tests and test files; the user's arguments still apply.
func TestWrappedPytestRunsOnlyTheSelection(t *testing.T) {
	requirePytestVenv(t, "python-tests")
	root := discover.Resolve(t.TempDir())
	copyProject(t, fixturePath(t, "python-tests"), root, ".venv")
	inv := pytestInvocation(t, root, ".", "unit", ".venv/bin/py.test", "-x", "-q")
	w := runWrappedPython(t, inv, runner.Level{}, runner.Selection{Tests: []string{
		"tests/unit/test_pricing.py::test_tier_rate[gold]", "tests/integration/test_checkout.py"}})
	wantEq(t, "the gold case and the whole checkout file", caseStatuses(w.run), map[string]string{
		"tests/unit/test_pricing.py::test_tier_rate[gold]":              "pass",
		"tests/integration/test_checkout.py::test_checkout_gold_member": "pass",
	})
	if !strings.Contains(w.output, "deselected") {
		t.Errorf("the rest is deselected, not skipped:\n%s", w.output)
	}
	all := runWrappedPython(t, inv, runner.Level{}, runner.Selection{})
	wantEq(t, "smoke: without a selection every test runs", len(caseStatuses(all.run)), 8)
}

// --per-test on python-footprints: every footprint is a stored case, the
// footprints name the coverage layer's arcs, and a test's targets are the
// functions it calls.
func TestWrappedPytestPerTestFootprintsMatchTheResults(t *testing.T) {
	requirePytestVenv(t, "python-footprints")
	root := discover.Resolve(t.TempDir())
	copyProject(t, fixturePath(t, "python-footprints"), root, ".venv")
	w := runWrappedPython(t, pytestInvocation(t, root, ".", "unit", ".venv/bin/pytest"), runner.Level{Coverage: true, PerTest: true}, runner.Selection{})

	tests := make([]string, 0, len(w.doc.Tests))
	for id := range w.doc.Tests {
		tests = append(tests, id)
	}
	sort.Strings(tests)
	wantEq(t, "a footprint per stored case", tests, sortedIDs(w.run))
	for path, f := range w.doc.Files {
		wantEq(t, path+" arcs shared with coverage", unitIDsOf(f.Units), unitIDsOf(w.cov.Files[path].Units))
	}
	wantEq(t, "the granularity", w.doc.Granularity, footprint.GranBranch)
	vip := w.doc.Tests["tests/unit/test_pricing.py::test_vip_customers_get_their_rate"]
	wantEq(t, "smoke: the VIP test targets the service it builds and price", vip.Targets,
		[]footprint.Target{{File: "src/shop/pricing.py", Line: 5, Name: "__init__"}, {File: "src/shop/pricing.py", Line: 8, Name: "price"}})
}

// pythonCLI runs only in the child process test_greets_by_name starts.
const pythonCLI = `import sys


def shout(name):
    if len(name) > 12:
        return "NAME TOO LONG"
    return "HELLO, %s!" % name.upper()


if __name__ == "__main__":
    print(shout(sys.argv[1]))
`

const pythonCLITest = `import os
import subprocess
import sys

CLI = os.path.join(os.path.dirname(__file__), "..", "src", "shop", "cli.py")


def test_greets_by_name():
    out = subprocess.run([sys.executable, CLI, "ada"], capture_output=True, text=True, check=True).stdout
    assert out == "HELLO, ADA!\n"


def test_spawns_nothing():
    assert True
`

// A Python child process a test starts is measured under the test's
// context (COVERAGE_PROCESS_CONFIG, coverage's .pth): its lines are in the
// footprint of that test only, and in the coverage.
func TestWrappedPytestCreditsAChildProcessToTheTestThatStartedIt(t *testing.T) {
	requirePytestVenv(t, "python-footprints")
	root := discover.Resolve(t.TempDir())
	copyProject(t, fixturePath(t, "python-footprints"), root, ".venv")
	for name, body := range map[string]string{"src/shop/cli.py": pythonCLI, "tests/test_cli.py": pythonCLITest} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	w := runWrappedPython(t, pytestInvocation(t, root, ".", "unit", ".venv/bin/pytest"), runner.Level{Coverage: true, PerTest: true}, runner.Selection{})

	const cli = "src/shop/cli.py"
	byTest := map[string][]int{}
	for id, test := range w.doc.Tests {
		if c := test.Covered[cli]; c != nil {
			byTest[id] = c.Lines
		}
	}
	wantEq(t, "cli.py's lines per test: the spawning test only", byTest,
		map[string][]int{"tests/test_cli.py::test_greets_by_name": {1, 4, 5, 7, 10, 11}})
	wantEq(t, "smoke: the coverage runs shout's body, not the too-long arm",
		[]bool{hasLine(w.cov.Files[cli].Hit, 7), hasLine(w.cov.Files[cli].Hit, 6)}, []bool{true, false})
}

// design-monorepo §5.3 and §8.1 on monorepo-python: api's unit suite covers
// core's functions, and core's own tests do not.
func TestDependentSuiteCoversTheInternalPackageOnMonorepoPython(t *testing.T) {
	root, py := monorepoPython(t)
	full := runner.Level{Coverage: true, PerTest: true}
	const core = "core/src/mcore/__init__.py"
	apiUnit := runWrappedPython(t, pytestInvocation(t, root, "api", "unit", py, "-m", "pytest"), full, runner.Selection{})
	coreUnit := runWrappedPython(t, pytestInvocation(t, root, "core", "unit", py, "-m", "pytest"), runner.Level{Coverage: true}, runner.Selection{})

	byApi, byCore := apiUnit.cov.Files[core], coreUnit.cov.Files[core]
	if byApi == nil || byCore == nil {
		t.Fatalf("core's file is in both reports: %v %v", covKeys(apiUnit.cov), covKeys(coreUnit.cov))
	}
	wantEq(t, "to_cents (14): api/unit covers it, core/unit does not",
		[]bool{hasLine(byApi.Hit, 14), hasLine(byCore.Hit, 14)}, []bool{true, false})
	wantEq(t, "clamp's n > hi arm (4>5): taken by api/unit only",
		[]bool{slices.Contains(byApi.Taken, "4>5"), slices.Contains(byCore.Taken, "4>5")}, []bool{true, false})
	wantEq(t, "clamp's low arm (2>3): taken by core/unit only",
		[]bool{slices.Contains(byApi.Taken, "2>3"), slices.Contains(byCore.Taken, "2>3")}, []bool{false, true})
	wantEq(t, "percent_of (18): covered by nobody", []bool{hasLine(byApi.Hit, 18), hasLine(byCore.Hit, 18)}, []bool{false, false})
	wantEq(t, "round2 (10) is covered by both", []bool{hasLine(byApi.Hit, 10), hasLine(byCore.Hit, 10)}, []bool{true, true})
	wantEq(t, "the footprints agree with the coverage: api's price test took clamp's high arm",
		slices.Contains(apiUnit.doc.Tests["api/tests/test_price.py::test_price_caps_the_discount_at_50_percent"].Covered[core].Units, "4>5"), true)
}

// A test that imports another project's package directly gets that
// function as a target (design-monorepo §8.3).
func TestTargetsResolveWorkspaceImports(t *testing.T) {
	root, py := monorepoPython(t)
	testutil.WriteFile(t, filepath.Join(root, "api", "tests", "test_direct.py"),
		"from mcore import to_cents\n\n\ndef test_direct():\n    assert to_cents(1) == 100\n")
	w := runWrappedPython(t, pytestInvocation(t, root, "api", "unit", py, "-m", "pytest"),
		runner.Level{Coverage: true, PerTest: true}, runner.Selection{})
	wantEq(t, "the direct test targets core's to_cents", w.doc.Tests["api/tests/test_direct.py::test_direct"].Targets,
		[]footprint.Target{{File: "core/src/mcore/__init__.py", Line: 13, Name: "to_cents"}})
}

// design-monorepo §9.3: a mutation worker mirrors the repo, but an editable
// install of core puts the REAL tree on sys.path (a .pth in the site dir,
// emulated here by a sitecustomize on the user's PYTHONPATH). The worker's
// run puts its own import roots first, so api's tests import the mutated
// copy of core.
func TestWorkerSeesTheMutatedInternalPackageThroughEditableInstalls(t *testing.T) {
	realRoot, py := monorepoPython(t)
	// api's pytest config no longer reaches core itself: only the install does
	apiToml := filepath.Join(realRoot, "api", "pyproject.toml")
	testutil.WriteFile(t, apiToml, strings.Replace(testutil.ReadFile(t, apiToml), `"src", "../core/src"`, `"src"`, 1))
	site := t.TempDir()
	testutil.WriteFile(t, filepath.Join(site, "mcore.pth"), filepath.Join(realRoot, "core", "src")+"\n")
	testutil.WriteFile(t, filepath.Join(site, "sitecustomize.py"), "import site, os\nsite.addsitedir(os.path.dirname(__file__))\n")
	t.Setenv("PYTHONPATH", site)
	t.Setenv("PYTHONDONTWRITEBYTECODE", "1")

	worker := discover.Resolve(t.TempDir())
	copyProject(t, realRoot, worker, ".venv")
	core := filepath.Join(worker, "core", "src", "mcore", "__init__.py")
	testutil.WriteFile(t, core, strings.Replace(testutil.ReadFile(t, core), "def to_cents(n):\n    return round(n * 100)", "def to_cents(n):\n    return round(n * 10)", 1)) // the to_cents mutant

	inv := pytestInvocation(t, realRoot, "api", "unit", py, "-m", "pytest")
	m := callMutate(inv)
	run := func(c testplan.Command) (string, error) {
		if c.Prepare != nil {
			if err := c.Prepare(); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command(c.Argv[0], c.Argv[1:]...)
		cmd.Dir, cmd.Env = filepath.Join(worker, "api"), append(os.Environ(), c.Env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	out, err := run(m.Command(filepath.Join(worker, "api"), filepath.Join(worker, "res", "results.xml"), nil))
	if err == nil || !strings.Contains(out, "test_price_in_cents_converts_the_price") {
		t.Fatalf("the dependent's test kills the core mutant in the worker: err %v\n%s", err, out)
	}
	// smoke: without the relinking the same run imports the unmutated core and survives
	plain := m.Command(filepath.Join(worker, "api"), filepath.Join(worker, "res", "results.xml"), nil)
	var env []string
	for _, e := range plain.Env {
		if !strings.HasPrefix(e, "PYTHONPATH=") {
			env = append(env, e)
		}
	}
	plain.Env = append(env, "PYTHONPATH="+site)
	if out, err := run(plain); err != nil {
		t.Fatalf("smoke: the editable install alone shows the real core, so the mutant survives: %v\n%s", err, out)
	}
}

// The README's mutant table, judged the way a worker does: each suite's
// wrapped command from its project dir in a mirror holding the mutant.
// clamp's high arm and to_cents are killed only by api's unit suite.
func TestCoreMutantIsKilledByTheDependentsTestOnMonorepoPython(t *testing.T) {
	realRoot, py := monorepoPython(t)
	t.Setenv("PYTHONDONTWRITEBYTECODE", "1")
	mutants := []struct{ name, from, to string }{
		{"clamp", "        return hi", "        return lo"},
		{"to_cents", "def to_cents(n):\n    return round(n * 100)", "def to_cents(n):\n    return round(n * 10)"},
		{"percent_of", "part / total * 100", "part / total * 10"},
		{"round2", "round(n * 100) / 100", "round(n * 100) / 10"},
	}
	suites := []struct{ project, suite string }{{"core", "unit"}, {"api", "unit"}}
	verdicts := map[string]string{}
	for _, m := range mutants {
		worker := discover.Resolve(t.TempDir())
		copyProject(t, realRoot, worker, ".venv")
		core := filepath.Join(worker, "core", "src", "mcore", "__init__.py")
		src := testutil.ReadFile(t, core)
		if !strings.Contains(src, m.from) {
			t.Fatalf("%s: %q is not in core", m.name, m.from)
		}
		testutil.WriteFile(t, core, strings.Replace(src, m.from, m.to, 1))
		for _, s := range suites {
			c := callMutate(pytestInvocation(t, realRoot, s.project, s.suite, py, "-m", "pytest")).
				Command(filepath.Join(worker, s.project), filepath.Join(worker, "res", s.project, "results.xml"), nil)
			cmd := exec.Command(c.Argv[0], c.Argv[1:]...)
			cmd.Dir, cmd.Env = filepath.Join(worker, s.project), append(os.Environ(), c.Env...)
			verdict := "survives"
			if c.Prepare != nil {
				if err := c.Prepare(); err != nil {
					t.Fatal(err)
				}
			}
			if err := cmd.Run(); err != nil {
				verdict = "killed"
			}
			verdicts[m.name+" "+s.project+"/"+s.suite] = verdict
		}
	}
	wantEq(t, "the README's mutant table", verdicts, map[string]string{
		"clamp core/unit": "survives", "clamp api/unit": "killed",
		"to_cents core/unit": "survives", "to_cents api/unit": "killed",
		"percent_of core/unit": "survives", "percent_of api/unit": "survives",
		"round2 core/unit": "killed", "round2 api/unit": "killed",
	})
}
