package main

// End to end on fixtures/monorepo-rust (design-monorepo §5.3, §8.1): the
// coverage of a suite names every workspace crate the test binaries ran, so
// app's tests credit core_lib's lines.

import (
	"testing"
)

func TestDependentSuiteCoversTheInternalPackageOnMonorepoRust(t *testing.T) {
	needTools(t, "cargo", "cargo-nextest", "cargo-llvm-cov")
	root := copyFixture(t, "monorepo-rust")
	gitRoot(t, root)
	callOK(t, root, "--project", "core_lib", "--suite", "unit", "--", "cargo", "nextest", "run", "-p", "core_lib")
	callOK(t, root, "--project", "app", "--suite", "unit", "--", "cargo", "nextest", "run", "-p", "app", "-E", "binary(price)")
	callOK(t, root, "--project", "app", "--suite", "integration", "--kind", "integration", "--", "cargo", "nextest", "run", "-p", "app",
		"-E", "binary(checkout)")
	doc := exportRuns(t, root)
	const lib = "core_lib/src/lib.rs"
	// clamp's low arm (3) and high arm (6), to_cents (15-17), percent_of (19-24)
	lines := []int{3, 6, 15, 16, 17, 19, 20, 21, 22, 23, 24}
	eqCall(t, "core_lib/unit: the low arm only; to_cents and percent_of unexecuted",
		doc.hitOf(t, "core_lib", "unit", lib, lines...), []bool{true, false, false, false, false, false, false, false, false, false, false})
	eqCall(t, "app/unit: core_lib's high arm and to_cents, run by the dependent alone",
		doc.hitOf(t, "app", "unit", lib, lines...), []bool{false, true, true, true, true, false, false, false, false, false, false})
	eqCall(t, "app/integration: price's clamp middle, not the arms nor to_cents",
		doc.hitOf(t, "app", "integration", lib, lines...), []bool{false, false, false, false, false, false, false, false, false, false, false})
	eqCall(t, "percent_of: covered by no suite", []bool{
		doc.hitOf(t, "core_lib", "unit", lib, 20)[0], doc.hitOf(t, "app", "unit", lib, 20)[0], doc.hitOf(t, "app", "integration", lib, 20)[0]},
		[]bool{false, false, false})
	eqCall(t, "round2 (11): run by all three suites", []bool{
		doc.hitOf(t, "core_lib", "unit", lib, 11)[0], doc.hitOf(t, "app", "unit", lib, 11)[0], doc.hitOf(t, "app", "integration", lib, 11)[0]},
		[]bool{true, true, true})
}

// §9.1 and §9.3 on Cargo: app's call under --mutants-scope covered
// (§13.12) mutates core_lib's to_cents (line 16) because its coverage runs it, and app's tests, building the worker's
// mutated core_lib through the relative path dependency, kill it; core_lib's
// own call leaves it uncovered.
func TestCoreMutantIsKilledByTheDependentsTestOnMonorepoRust(t *testing.T) {
	needTools(t, "cargo", "cargo-nextest", "cargo-llvm-cov")
	root := copyFixture(t, "monorepo-rust")
	gitRoot(t, root)
	core := []string{"--project", "core_lib", "--suite", "unit", "--", "cargo", "nextest", "run", "-p", "core_lib"}
	callOK(t, root, core...) // writes Cargo.lock, so the mutants calls' snapshot is the tree export reads
	outcomes := func(args ...string) map[string]string {
		t.Helper()
		m := measureRun(t, root, append([]string{"--mutants=all", "--lines", "16", "--min-timeout", "120"}, args...)...)
		if m.code != 0 && m.code != 3 {
			t.Fatalf("exit %d\n%s", m.code, m.stderr)
		}
		return mutantsAt(t, root, "core_lib/src/lib.rs", 16)
	}
	own := outcomes(core...)
	app := outcomes("--project", "app", "--suite", "unit", "--mutants-scope", "covered", "--", "cargo", "nextest", "run", "-p", "app", "-E", "binary(price)")
	eqCall(t, "core_lib/unit leaves to_cents' mutant unrun", own["*->/"], "uncovered")
	eqCall(t, "app/unit kills it", app["*->/"], "killed")
}
