package main

// monorepo-python, P3: the README's three calls store repo-wide coverage, so
// a suite reports the files of every project (design-monorepo §5.3, §8.1).

import "testing"

func TestDependentSuiteCoversTheInternalPackageThroughTheBinary(t *testing.T) {
	root := copyFixture(t, "monorepo-python")
	needPython(t, root)
	gitRoot(t, root)
	py := []string{"--", "../.venv/bin/python", "-m", "pytest"}
	callOK(t, root, append([]string{"--project", "core", "--suite", "unit"}, py...)...)
	callOK(t, root, append([]string{"--project", "api", "--suite", "unit", "--per-test"}, py...)...)
	callOK(t, root, append(append([]string{"--project", "api", "--suite", "integration", "--kind", "integration"}, py...), "-c", "pytest-integration.ini")...)
	doc := exportRuns(t, root)
	const core = "core/src/mcore/__init__.py"
	// lines: clamp low arm 3, high arm 5, round2 10, to_cents 14, percent_of 18
	eqCall(t, "core/unit: low arm, round2; not the high arm, to_cents, percent_of",
		doc.hitOf(t, "core", "unit", core, 3, 5, 10, 14, 18), []bool{true, false, true, false, false})
	eqCall(t, "api/unit: the high arm, round2 and to_cents of core; not the low arm, not percent_of",
		doc.hitOf(t, "api", "unit", core, 3, 5, 10, 14, 18), []bool{false, true, true, true, false})
	eqCall(t, "api/integration: only round2 of core (README: 3, 5, 14, 18 missing)",
		doc.hitOf(t, "api", "integration", core, 3, 5, 10, 14, 18), []bool{false, false, true, false, false})
	eqCall(t, "core/unit reports api's files it never loads, at 0%: checkout_total and price_in_cents",
		[]bool{doc.hitOf(t, "core", "unit", "api/src/mapi/checkout.py", 5)[0], doc.hitOf(t, "core", "unit", "api/src/mapi/pricing.py", 10)[0]},
		[]bool{false, false})
	eqCall(t, "smoke: api/integration runs checkout_total, which api/unit leaves at 0%",
		[]bool{doc.hitOf(t, "api", "unit", "api/src/mapi/checkout.py", 5)[0], doc.hitOf(t, "api", "integration", "api/src/mapi/checkout.py", 5)[0]},
		[]bool{false, true})
}

// §9.1 and §9.3 on pytest: api's call under --mutants-scope covered
// (§13.12) mutates core's to_cents (line 14) because its coverage runs it, and api's tests, importing the worker's
// mutated core through the worker's PYTHONPATH, kill it; core's own call
// leaves it uncovered.
func TestCoreMutantIsKilledByTheDependentsTestOnMonorepoPython(t *testing.T) {
	root := copyFixture(t, "monorepo-python")
	needPython(t, root)
	gitRoot(t, root)
	outcomes := func(project string) map[string]string {
		t.Helper()
		m := measureRun(t, root, "--project", project, "--suite", "unit", "--mutants=all", "--lines", "14", "--min-timeout", "120",
			"--mutants-scope", "covered", "--", "../.venv/bin/python", "-m", "pytest")
		if m.code != 0 && m.code != 3 {
			t.Fatalf("exit %d\n%s", m.code, m.stderr)
		}
		return mutantsAt(t, root, "core/src/mcore/__init__.py", 14)
	}
	core, api := outcomes("core"), outcomes("api")
	eqCall(t, "core/unit leaves to_cents' mutant unrun", core["*->/"], "uncovered")
	eqCall(t, "api/unit kills it", api["*->/"], "killed")
}
