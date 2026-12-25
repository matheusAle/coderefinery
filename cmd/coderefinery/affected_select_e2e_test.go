package main

// measure --base REF --affected per suite (docs/design-monorepo.md §10.2):
// which tests a change selects across projects, and when a suite runs
// whole instead.

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// affectedRun is one --affected call against HEAD and its selection; it
// fails the test unless the call exits 0.
func affectedRun(t *testing.T, root string, c affectedCall, flags ...string) (measured, affectedModule) {
	t.Helper()
	m := measureRun(t, root, c.args(append([]string{"--base", "HEAD", "--affected"}, flags...)...)...)
	if m.code != 0 {
		t.Fatalf("%s --affected: exit %d\n%s\n%s", c.label(), m.code, m.stdout, m.stderr)
	}
	return m, impactOf(t, m.stdout)
}

// picksOf is "key: why" of each selected test.
func picksOf(m affectedModule) []string {
	out := []string{}
	if m.Impact == nil {
		return out
	}
	for _, p := range m.Impact.Selected {
		out = append(out, p.Key+": "+p.Why)
	}
	return out
}

// A2 under --base (design-monorepo §10.2 (a)): toCents of packages/core
// changes; apps/web's unit suite selects the price test that runs it
// through the @m/core link, by its baseline footprint in core's file; core's
// own suite has no test touching toCents, so it runs only the anchor that
// reports the changed file's coverage; web's dom suite selects the same
// shared test and carries the render test.
func TestAffectedSelectsDependentTestsOfAChangedInternalPackage(t *testing.T) {
	if testing.Short() {
		t.Skip("runs vitest")
	}
	pinAsdfNode(t)
	root := copyWorkspace(t, "monorepo-js")
	gitRoot(t, root)
	core := affectedCall{"packages/core", "unit", []string{"npx", "vitest", "run"}}
	unit := affectedCall{"apps/web", "unit", []string{"npx", "vitest", "run", "--project", "unit"}}
	dom := affectedCall{"apps/web", "dom", []string{"npx", "vitest", "run", "--project", "dom"}}
	for _, c := range []affectedCall{core, unit, dom} {
		callOK(t, root, c.args("--per-test")...)
	}
	edit("packages/core/src/index.js", "Math.round(n * 100);\n}\n\nexport function percentOf", "Math.round(100 * n);\n}\n\nexport function percentOf")(t, root)

	_, web := affectedRun(t, root, unit)
	eqCall(t, "web unit picks the dependent's test of toCents", picksOf(web),
		[]string{"apps/web/test/price.test.js::priceInCents converts the price: changes index/toCents (packages/core/src/index.js:15)"})
	eqCall(t, "web unit runs the test's file (Vitest narrows by file), carries none", web.outcome(), "ran 3 carried 0")

	_, own := affectedRun(t, root, core)
	if p := picksOf(own); len(p) != 1 || !strings.Contains(p[0], ": loads packages/core/src/index.js") {
		t.Fatalf("core's own suite: no test of it touches toCents, one anchor loads the file: %v", p)
	}
	eqCall(t, "core's own suite total", own.Impact.Total, 3)

	m, shared := affectedRun(t, root, dom)
	eqCall(t, "web dom picks the shared test", picksOf(shared),
		[]string{"apps/web/test/price.test.js::priceInCents converts the price: changes index/toCents (packages/core/src/index.js:15)"})
	eqCall(t, "web dom carries the render test", shared.outcome(), "ran 3 carried 1")
	if !strings.Contains(m.stderr, "affected: ran 3 of 4 tests (1 carried from the baseline") {
		t.Errorf("stderr lacks the selection counts:\n%s", m.stderr)
	}
	// smoke: the head snapshot holds every test of every suite, the
	// dependent's test run on the changed core
	status := map[string]string{}
	for _, r := range exportResults(t, root) {
		status[r.Key] = r.Status
	}
	eqCall(t, "the dependent's test, in both of web's suites, and core's carried test", []string{
		status["apps/web/test/price.test.js::priceInCents converts the price @unit"],
		status["apps/web/test/price.test.js::priceInCents converts the price @dom"],
		status["packages/core/test/core.test.js::clamp keeps a value inside the range"]}, []string{"pass", "pass", "pass"})
	eqCall(t, "every suite is in the head", snapshotSuites(t, root), []string{
		"apps/web dom: coverage, footprints, results", "apps/web unit: coverage, footprints, results",
		"packages/core unit: coverage, footprints, results"})
}

// §10.2: a suite whose baseline holds no footprints (a level-0 baseline)
// runs whole, as does an opaque command, and every suite runs whole when
// the store holds no baseline at all (§11.4); each says why.
func TestSuiteWithoutBaselineFootprintsRunsWhole(t *testing.T) {
	needTools(t, "go")
	root := copyFixture(t, "monorepo-go")
	gitRoot(t, root)
	svc := affectedCall{"svc", "unit", []string{"go", "test", "./..."}}
	opaque := affectedCall{"lib", "opaque", []string{"sh", "-c", `go test -json -coverprofile="$CODEREFINERY_COVERAGE_DIR/coverage.out" ./... > "$CODEREFINERY_RESULTS"`}}
	callOK(t, root, svc.args()...)
	callOK(t, root, opaque.args()...)
	edit("lib/lib.go", "math.Round(n * 100)", "math.Round(100 * n)")(t, root)

	m, level0 := affectedRun(t, root, svc)
	eqCall(t, "no footprints in the baseline", level0.outcome(),
		"whole: the baseline holds no per-test footprints for this suite (measure the baseline with --per-test)")
	eqCall(t, "the whole suite ran", []any{level0.Action, m.doc.Sections.Modules[0].Tests.Pass}, []any{"ran", 3})
	if !strings.Contains(m.stderr, "affected: the suite runs whole: the baseline holds no per-test footprints") {
		t.Errorf("stderr lacks the reason:\n%s", m.stderr)
	}

	_, sh := affectedRun(t, root, opaque)
	eqCall(t, "an opaque command", sh.outcome(), "whole: an opaque command is never trimmed")

	dropStore(t, root)
	m, first := affectedRun(t, root, svc)
	eqCall(t, "no baseline in the store: a plain run", []any{first.Action, first.Impact == nil, m.doc.Sections.Modules[0].Tests.Pass},
		[]any{"ran", true, 3})
	if !strings.Contains(m.stderr, "affected: no snapshot of ") || !strings.Contains(m.stderr, "in the store: the suite runs whole") {
		t.Errorf("stderr lacks the missing baseline:\n%s", m.stderr)
	}
}

// §10.2: a build file (impact.full-run-on) runs whole the suites of its
// project and the suites that execute that project's code (an internal
// package's go.mod reaches its dependents), not the others; a root
// workspace manifest runs every suite whole.
func TestBuildFileChangeRunsTheProjectWhole(t *testing.T) {
	needTools(t, "go")
	root := copyFixture(t, "monorepo-go")
	gitRoot(t, root)
	calls := []affectedCall{{"lib", "unit", []string{"go", "test", "./..."}}, {"svc", "unit", []string{"go", "test", "./..."}}}
	for _, c := range calls {
		callOK(t, root, c.args("--per-test")...)
	}
	baseline := filepath.Join(filepath.Dir(root), "baseline.db")
	copyStore(t, store.DBPath(root), baseline)
	outcomes := func(change func(*testing.T, string)) []string {
		t.Helper()
		resetTo(t, root)
		change(t, root)
		copyStore(t, baseline, store.DBPath(root))
		var out []string
		for _, c := range calls {
			_, m := affectedRun(t, root, c)
			out = append(out, c.label()+": "+m.outcome())
		}
		return out
	}
	appendTo := func(rel, text string) func(*testing.T, string) {
		return func(t *testing.T, root string) {
			p := filepath.Join(root, rel)
			testutil.WriteFile(t, p, testutil.ReadFile(t, p)+text)
		}
	}
	eqCall(t, "lib's go.mod: lib's suite and its dependent's", outcomes(appendTo("lib/go.mod", "// lib\n")), []string{
		"lib unit: whole: lib/go.mod changed (impact.full-run-on)", "svc unit: whole: lib/go.mod changed (impact.full-run-on)"})
	eqCall(t, "svc's go.mod: lib's suite never runs svc", outcomes(appendTo("svc/go.mod", "// svc\n")), []string{
		"lib unit: reused", "svc unit: whole: svc/go.mod changed (impact.full-run-on)"})
	eqCall(t, "the root go.work: every suite", outcomes(appendTo("go.work", "// work\n")), []string{
		"lib unit: whole: go.work changed (a root lockfile or workspace manifest runs every suite whole)",
		"svc unit: whole: go.work changed (a root lockfile or workspace manifest runs every suite whole)"})
}

// exportedResult is one results row of the working tree's snapshot.
type exportedResult struct {
	Key    string `json:"key"`
	Status string `json:"status"`
}

// exportResults is the results rows of the working tree's snapshot.
func exportResults(t *testing.T, root string) []exportedResult {
	t.Helper()
	code, stdout, stderr := runCapture([]string{"export", "--root", root, "--json", "-"}, "v0.0.0-test")
	if code != 0 {
		t.Fatalf("export: %s", stderr)
	}
	var doc struct {
		Sections struct {
			Layers struct {
				Results []exportedResult `json:"results"`
			} `json:"layers"`
		} `json:"sections"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Sections.Layers.Results
}
