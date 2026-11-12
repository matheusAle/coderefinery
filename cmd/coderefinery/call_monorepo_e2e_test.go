package main

// End to end: each monorepo fixture's README calls, one suite per call, in
// sequence on one tree. The snapshot holds every (project, suite), each
// suite its own project's facts of the README; the kind is stored on the
// suite. Cross-project coverage is P3 and not asserted.

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// suiteKinds is "project suite: kind" per results run of the export.
func (d exportedRuns) suiteKinds() []string {
	var out []string
	for _, r := range d.Sections.Runs {
		if r.Layer == "results" {
			out = append(out, r.Module+" "+r.Suite+": "+r.Kind)
		}
	}
	return out
}

// testCount is the number of leaf tests of (project, suite).
func (d exportedRuns) testCount(project, suite string) int { return len(d.testsOf(project, suite)) }

func needTools(t *testing.T, names ...string) {
	t.Helper()
	for _, n := range names {
		if _, err := exec.LookPath(n); err != nil {
			t.Skipf("%s is not installed", n)
		}
	}
}

func TestOneSuitePerCallOnMonorepoPython(t *testing.T) {
	root := copyFixture(t, "monorepo-python")
	needPython(t, root)
	gitRoot(t, root)
	py := []string{"--", "../.venv/bin/python", "-m", "pytest"}
	callOK(t, root, append([]string{"--project", "core", "--suite", "unit"}, py...)...)
	callOK(t, root, append([]string{"--project", "api", "--suite", "unit"}, py...)...)
	callOK(t, root, append(append([]string{"--project", "api", "--suite", "integration", "--kind", "integration"}, py...), "-c", "pytest-integration.ini")...)
	eqCall(t, "one snapshot, every suite", snapshotSuites(t, root), []string{
		"api integration: coverage, results", "api unit: coverage, results", "core unit: coverage, results"})
	doc := exportRuns(t, root)
	eqCall(t, "the kind is the suite's", doc.suiteKinds(), []string{"api integration: integration", "api unit: ", "core unit: "})
	eqCall(t, "tests per suite: the user's markers kept", []int{doc.testCount("core", "unit"), doc.testCount("api", "unit"),
		doc.testCount("api", "integration")}, []int{3, 3, 1})
	eqCall(t, "checkout_total: 0% in api/unit, run by api/integration", []bool{
		doc.hitOf(t, "api", "unit", "api/src/mapi/checkout.py", 5)[0], doc.hitOf(t, "api", "integration", "api/src/mapi/checkout.py", 5)[0]},
		[]bool{false, true})
	eqCall(t, "core/unit: clamp's high arm (5), to_cents (14), percent_of (18) unexecuted",
		doc.hitOf(t, "core", "unit", "core/src/mcore/__init__.py", 3, 5, 14, 18), []bool{true, false, false, false})
}

func TestOneSuitePerCallOnMonorepoGo(t *testing.T) {
	needTools(t, "go")
	root := copyFixture(t, "monorepo-go")
	gitRoot(t, root)
	callOK(t, root, "--project", "lib", "--suite", "unit", "--", "go", "test", "./...")
	callOK(t, root, "--project", "svc", "--suite", "unit", "--", "go", "test", "./...")
	callOK(t, root, "--project", "svc", "--suite", "integration", "--kind", "integration", "--", "go", "test", "-tags", "integration",
		"-run", "TestCheckout", "./...")
	eqCall(t, "one snapshot, every suite", snapshotSuites(t, root), []string{
		"lib unit: coverage, results", "svc integration: coverage, results", "svc unit: coverage, results"})
	doc := exportRuns(t, root)
	eqCall(t, "the kind is the suite's", doc.suiteKinds(), []string{"lib unit: ", "svc integration: integration", "svc unit: "})
	eqCall(t, "tests per suite: the build tag only in the integration call", doc.testsOf("svc", "integration"),
		[]string{"example.com/mono/svc::TestCheckoutAddsTheLines"})
	eqCall(t, "3 and 3", []int{doc.testCount("lib", "unit"), doc.testCount("svc", "unit")}, []int{3, 3})
	eqCall(t, "CheckoutTotal: 0% in svc/unit, run by svc/integration", []bool{
		doc.hitOf(t, "svc", "unit", "svc/checkout.go", 8)[0], doc.hitOf(t, "svc", "integration", "svc/checkout.go", 8)[0]}, []bool{false, true})
	eqCall(t, "lib/unit: Round2 runs; ToCents, the high arm and PercentOf do not",
		doc.hitOf(t, "lib", "unit", "lib/lib.go", 16, 20, 10, 27), []bool{true, false, false, false})
}

func TestOneSuitePerCallOnMonorepoRust(t *testing.T) {
	needTools(t, "cargo", "cargo-nextest", "cargo-llvm-cov")
	root := copyFixture(t, "monorepo-rust")
	gitRoot(t, root)
	callOK(t, root, "--project", "core_lib", "--suite", "unit", "--", "cargo", "nextest", "run", "-p", "core_lib")
	callOK(t, root, "--project", "app", "--suite", "unit", "--", "cargo", "nextest", "run", "-p", "app", "-E", "binary(price)")
	callOK(t, root, "--project", "app", "--suite", "integration", "--kind", "integration", "--", "cargo", "nextest", "run", "-p", "app",
		"-E", "binary(checkout)")
	// cargo writes target/ and Cargo.lock, untracked here: each call is a new
	// tree, and the head snapshot carries core_lib's suite (its files unchanged)
	eqCall(t, "the head snapshot, core_lib/unit carried", snapshotSuites(t, root), []string{
		"app integration: coverage, results", "app unit: coverage, results", "core_lib unit: coverage (carried), results (carried)"})
	doc := exportRuns(t, root)
	eqCall(t, "tests per suite", []int{doc.testCount("core_lib", "unit"), doc.testCount("app", "unit"), doc.testCount("app", "integration")},
		[]int{3, 3, 1})
	eqCall(t, "checkout_total: missed by app/unit, run by app/integration", []bool{
		doc.hitOf(t, "app", "unit", "app/src/lib.rs", 13)[0], doc.hitOf(t, "app", "integration", "app/src/lib.rs", 13)[0]}, []bool{false, true})
}

// fixtures/monorepo-jest: two suites of one project, one Jest project per
// call; the integration project's own ignore pattern holds (C1).
func TestOneSuitePerCallOnMonorepoJest(t *testing.T) {
	pinAsdfNode(t)
	root := copyFixture(t, "monorepo-jest", "node_modules")
	gitRoot(t, root)
	callOK(t, root, "--suite", "unit", "--", "npx", "jest", "--selectProjects", "unit")
	callOK(t, root, "--suite", "integration", "--kind", "integration", "--", "npx", "jest", "--selectProjects", "integration")
	eqCall(t, "one project, two suites", snapshotSuites(t, root), []string{". integration: coverage, results", ". unit: coverage, results"})
	doc := exportRuns(t, root)
	eqCall(t, "integration: flaky/ ignored by its project", doc.testsOf(".", "integration"), []string{
		"test/integration/price.test.js::a discount lowers the price", "test/integration/price.test.js::a discount never goes below zero"})
	eqCall(t, "unit", doc.testCount(".", "unit"), 3)
}

func TestOneSuitePerCallOnMonorepoJava(t *testing.T) {
	needTools(t, "mvn", "javac")
	if os.Getenv("MAVEN_OPTS") == "" && os.Getenv("MAVEN_ARGS") == "" {
		t.Skip("set MAVEN_OPTS=-Dmaven.repo.local=... (the repo's .local/m2) to run Maven offline")
	}
	root := copyFixture(t, "monorepo-java")
	gitRoot(t, root)
	callOK(t, root, "--project", "core", "--suite", "unit", "--", "mvn", "-o", "-q", "test")
	callOK(t, root, "--project", "app", "--suite", "unit", "--", "mvn", "-o", "-q", "-f", "../pom.xml", "-pl", "app", "-am", "test",
		"-Dtest=PricingTest", "-Dsurefire.failIfNoSpecifiedTests=false")
	callOK(t, root, append([]string{"--project", "app", "--suite", "integration", "--kind", "integration", "--"}, strings.Fields(
		"mvn -o -q -f ../pom.xml -pl app -am verify -Dtest=NoSuchTest -Dsurefire.failIfNoSpecifiedTests=false -Dit.test=CheckoutIT -Dit.failIfNoSpecifiedTests=false")...)...)
	eqCall(t, "one snapshot, every suite", snapshotSuites(t, root), []string{
		"app integration: coverage, results", "app unit: coverage, results", "core unit: coverage, results"})
	doc := exportRuns(t, root)
	eqCall(t, "app/integration runs the IT only", doc.testsOf("app", "integration"),
		[]string{"app/src/test/java/mono/app/CheckoutIT.java::CheckoutIT::checkoutAddsTheLines"})
	eqCall(t, "tests per suite", []int{doc.testCount("core", "unit"), doc.testCount("app", "unit")}, []int{3, 3})
}
