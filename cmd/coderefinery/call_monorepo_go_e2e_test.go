package main

// End to end: the cross-project facts of fixtures/monorepo-go
// (design-monorepo §5.3, §8.1, §9.3), the real binary on a copy of the
// fixture.

import (
	"strings"
	"testing"
)

// lib/lib.go: line 10 is Clamp's `return hi` (the n > hi arm), 20 is
// ToCents, 27 is PercentOf.
func TestDependentSuiteCoversTheInternalPackageOnMonorepoGo(t *testing.T) {
	needTools(t, "go")
	root := copyFixture(t, "monorepo-go")
	gitRoot(t, root)
	callOK(t, root, "--project", "lib", "--suite", "unit", "--", "go", "test", "./...")
	callOK(t, root, "--project", "svc", "--suite", "unit", "--", "go", "test", "./...")
	callOK(t, root, "--project", "svc", "--suite", "integration", "--kind", "integration", "--", "go", "test", "-tags", "integration",
		"-run", "TestCheckout", "./...")
	doc := exportRuns(t, root)
	eqCall(t, "lib/unit: ToCents, Clamp's high arm and PercentOf are not run",
		doc.hitOf(t, "lib", "unit", "lib/lib.go", 16, 10, 20, 27), []bool{true, false, false, false})
	eqCall(t, "svc/unit: lib's ToCents and Clamp's high arm are run through the dependent, PercentOf by nobody",
		doc.hitOf(t, "svc", "unit", "lib/lib.go", 16, 10, 20, 27), []bool{true, true, true, false})
	eqCall(t, "svc/integration covers Round2 of lib, which TestCheckout reaches, not ToCents",
		doc.hitOf(t, "svc", "integration", "lib/lib.go", 16, 20), []bool{true, false})
	eqCall(t, "CheckoutTotal stays the integration suite's", []bool{
		doc.hitOf(t, "svc", "unit", "svc/checkout.go", 8)[0], doc.hitOf(t, "svc", "integration", "svc/checkout.go", 8)[0]}, []bool{false, true})
}

// ToCents' `*` to `/` (line 20) is covered by no lib test: the lib suite
// leaves it alive, and lib's tests plus svc's, run in a worker that mirrors
// the go.work root, kill it: svc resolves the mutated lib through
// `use ./lib` (design-monorepo §9.3, "a test proves it per language").
// svc's own call mutates lib too under --mutants-scope covered: its
// coverage runs ToCents, so lib.go is one of its site files (§9.1), and its
// run note says so. Under the default scope, project (§13.12), svc's call
// leaves lib's covered sites out and its plan says how many.
func TestCoreMutantIsKilledByTheDependentsTestOnMonorepoGo(t *testing.T) {
	needTools(t, "go")
	root := copyFixture(t, "monorepo-go")
	gitRoot(t, root)
	var stderr string
	outcome := func(project string, args ...string) string {
		t.Helper()
		scope := []string{}
		if project == "svc" {
			scope = []string{"--mutants-scope", "covered"}
		}
		m := measureRun(t, root, append(append([]string{"--project", project, "--suite", "unit", "--mutants=all", "--include-uncovered", "--fresh",
			"--min-timeout", "120"}, scope...), append([]string{"--"}, args...)...)...)
		if m.code != 0 && m.code != 3 {
			t.Fatalf("exit %d\n%s", m.code, m.stderr)
		}
		stderr = m.stderr
		for _, mu := range exportMutants(t, root) {
			if mu.File == "lib/lib.go" && mu.Line == 20 {
				return mu.Original + "->" + mu.Replacement + " " + mu.Outcome
			}
		}
		t.Fatalf("no mutant at lib/lib.go:20 (%d sites)", len(exportMutants(t, root)))
		return ""
	}
	eqCall(t, "lib's own tests", outcome("lib", "go", "test", "./..."), "*->/ survived")
	eqCall(t, "lib's own tests run lib's files only: no scope note", strings.Contains(stderr, " outside "), false)
	eqCall(t, "with the dependent's tests", outcome("lib", "go", "test", "./...", "../svc/..."), "*->/ killed")
	eqCall(t, "svc's own call, covered", outcome("svc", "go", "test", "./..."), "*->/ killed")
	eqCall(t, "svc's call says how many of its sites are lib's and how to leave them out",
		strings.Contains(stderr, "mutants: 13 sites, 8 outside svc (lib 8): pass svc to mutate this project's files only\n"), true)
	code, plan, _ := runCapture([]string{"measure", "--root", root, "--project", "svc", "--suite", "unit", "--mutants", "--plan",
		"--", "go", "test", "./..."}, "v0.0.0-test")
	eqCall(t, "by default svc's plan leaves lib's 8 covered sites out", []any{code, strings.Contains(plan,
		"  mutant scope: project: svc's files; 8 covered sites of other projects skipped (--mutants-scope covered mutates them)\n")},
		[]any{0, true})
	if strings.Contains(plan, "lib/lib.go:") {
		t.Errorf("smoke: the default plan lists lib's sites:\n%s", plan)
	}
}
