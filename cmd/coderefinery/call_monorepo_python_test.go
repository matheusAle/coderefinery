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
