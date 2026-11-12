package measure

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/testresult"
	"github.com/matheusAle/coderefinery/internal/testutil"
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
const fullPython = `{"python": "3.12.3", "pytest": "9.2.0", "coverage": "7.17.1", "pytest_cov": "7.0.0"}`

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
	covFlags := []string{"--cov=src", "--cov-branch", "--cov-context=test", "--cov-report=json:" + filepath.Join(cov, "coverage.json")}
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
	wantEq(t, "root: one --cov for the project api", argv[len(argv)-4], "--cov=api")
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
// project coverage as the README lists it. What api's suites cover of
// core is cross-project coverage (repo-wide --cov, P3): today's --cov per
// root of the project dir measures only the project's own files.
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
	wantEq(t, "core/unit: core's files only", covKeys(coreUnit.cov), []string{core})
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
	wantEq(t, "api/unit: api's files only (core's coverage by api is P3)", covKeys(apiUnit.cov),
		[]string{"api/src/mapi/__init__.py", checkout, pricing})
	cents := apiUnit.doc.Tests["api/tests/test_price.py::test_price_in_cents_converts_the_price"]
	wantEq(t, "api/unit: the cents test targets price_in_cents (core's to_cents is outside the project)", cents.Targets,
		[]footprint.Target{{File: pricing, Line: 9, Name: "price_in_cents"}})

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

// The wrapped command measures what today's plan measures for the
// default command: the same coverage and the same footprints.
func TestWrappedPytestMatchesThePlan(t *testing.T) {
	requirePytestVenv(t, "python-footprints")
	level := Level{Coverage: true, PerTest: true}
	planRoot := t.TempDir()
	copyProject(t, fixturePath(t, "python-footprints"), planRoot, ".venv")
	plan := runPlan(t, python{}, planEnv(planRoot, "python", ".", level))

	root := discover.Resolve(t.TempDir())
	copyProject(t, fixturePath(t, "python-footprints"), root, ".venv")
	w := runWrappedPython(t, pytestInvocation(t, root, ".", "unit", ".venv/bin/pytest"), runner.Level{Coverage: true, PerTest: true}, runner.Selection{})

	wantEq(t, "the same tests", caseStatuses(w.run), caseStatuses(plan.run))
	wantEq(t, "the same coverage", w.cov.Files, plan.cov.Files)
	wantEq(t, "the same granularity and tool", []string{w.doc.Granularity, w.doc.Tool}, []string{plan.doc.Granularity, plan.doc.Tool})
	wantEq(t, "the same footprints", w.doc.Tests, plan.doc.Tests)
	vip := w.doc.Tests["tests/unit/test_pricing.py::test_vip_customers_get_their_rate"]
	wantEq(t, "smoke: the VIP test targets the service it builds and price", vip.Targets,
		[]footprint.Target{{File: "src/shop/pricing.py", Line: 5, Name: "__init__"}, {File: "src/shop/pricing.py", Line: 8, Name: "price"}})
}
