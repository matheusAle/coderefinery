package main

// End to end on fixtures/monorepo-java (docs/design-monorepo.md §5.3, §8.1,
// §9.3), its README's calls: app's unit suite, run through the reactor,
// covers core's classes and kills core's mutants in its workers.

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/cli"
	"github.com/matheusAle/coderefinery/internal/measure"
	"github.com/matheusAle/coderefinery/internal/store"
)

const monoMathX = "core/src/main/java/mono/core/MathX.java"

// The README's calls of core's and app's unit suites.
var (
	coreUnitCall = []string{"--project", "core", "--suite", "unit", "--", "mvn", "-o", "-q", "test"}
	appUnitCall  = []string{"--project", "app", "--suite", "unit", "--", "mvn", "-o", "-q", "-f", "../pom.xml", "-pl", "app", "-am", "test",
		"-Dtest=PricingTest", "-Dsurefire.failIfNoSpecifiedTests=false"}
)

// requireOfflineMaven skips without mvn and javac, or without a local
// repository the fixture's plugins are in (the repo's .local/m2).
func requireOfflineMaven(t *testing.T) {
	t.Helper()
	needTools(t, "mvn", "javac")
	if os.Getenv("MAVEN_OPTS") == "" && os.Getenv("MAVEN_ARGS") == "" {
		t.Skip("set MAVEN_OPTS=-Dmaven.repo.local=... (the repo's .local/m2) to run Maven offline")
	}
}

// coverageFiles is the files the coverage run of (project, suite) names;
// with hitOnly, those it ran at least one line of (a never-loaded file is
// listed at 0 %, design-monorepo §13.4).
func (d exportedRuns) coverageFiles(project, suite string, hitOnly bool) []string {
	runs := map[int64]bool{}
	for _, r := range d.Sections.Runs {
		if r.Module == project && r.Suite == suite && r.Layer == "coverage" {
			runs[r.ID] = true
		}
	}
	var out []string
	for _, c := range d.Sections.Layers.Coverage {
		if runs[c.Run] && (!hitOnly || len(c.Hit) > 0) && !slices.Contains(out, c.File) {
			out = append(out, c.File)
		}
	}
	sort.Strings(out)
	return out
}

// A1 for Maven: app's unit suite reports core's MathX, so toCents (22)
// and clamp's `return hi;` (12), which no core test runs, are covered by
// the dependent; percentOf (26) by nobody. core's own suite takes the low
// arm (9) only.
func TestDependentSuiteCoversTheInternalPackageOnMonorepoJava(t *testing.T) {
	requireOfflineMaven(t)
	root := copyFixture(t, "monorepo-java")
	gitRoot(t, root)
	callOK(t, root, coreUnitCall...)
	app := callOK(t, root, appUnitCall...)
	doc := exportRuns(t, root)
	eqCall(t, "app/unit: MathX's high arm (12) and toCents (22) run, percentOf (26) and the low arm (9) do not",
		doc.hitOf(t, "app", "unit", monoMathX, 12, 22, 26, 9), []bool{true, true, false, false})
	eqCall(t, "core/unit: the low arm (9) only", doc.hitOf(t, "core", "unit", monoMathX, 12, 22, 26, 9), []bool{false, false, false, true})
	all := []string{"app/src/main/java/mono/app/Checkout.java", "app/src/main/java/mono/app/Pricing.java", monoMathX}
	eqCall(t, "app/unit (PricingTest only) runs Pricing and core's MathX, not Checkout", doc.coverageFiles("app", "unit", true), []string{
		"app/src/main/java/mono/app/Pricing.java", monoMathX})
	eqCall(t, "app/unit's coverage names both projects' files", doc.coverageFiles("app", "unit", false), all)
	eqCall(t, "core/unit's runs core's only", doc.coverageFiles("core", "unit", true), []string{monoMathX})
	eqCall(t, "core/unit lists app's files it never loaded, at 0 %", doc.coverageFiles("core", "unit", false), all)
	// smoke: the call ran from app's dir and stored app's tests only
	eqCall(t, "app/unit tests", doc.testCount("app", "unit"), 3)
	if strings.Contains(app.stderr, "resolved from") {
		t.Errorf("the reactor call builds core: no shadow warning\n%s", app.stderr)
	}
}

// mutatorWith is the mutants engine with the sites of file added to every
// call's: a call's sites in another project's functions are chosen by the
// mutate wiring (§9.1, not this family); this test is about the workers
// (§9.3), which must build the mutated core in app's reactor.
func mutatorWith(file string) measure.Mutator {
	return func(ctx context.Context, s *store.Store, r measure.MutantsRequest) (measure.MutantsResult, error) {
		if !slices.ContainsFunc(r.Files, func(f measure.SourceFile) bool { return f.Path == file }) {
			r.Files = append(r.Files, measure.SourceFile{Path: file})
		}
		return mutantsEngine(ctx, s, r)
	}
}

// The README's mutants table, by the engine's own operators: toCents'
// `*` mutant is killed by app's unit suite (its workers run the reactor
// from the worker's root, -pl app -am, so the mutated core is what app's
// tests run) and survives core's own suite. The engine has no operator for
// the README's hand-made `return hi;` -> `return lo;`; clamp's `n > hi`
// boundary mutant (>=) is equivalent at the values the tests use, so it
// survives both. percentOf's are uncovered by app/unit and, run anyway,
// survive core/unit.
func TestCoreMutantIsKilledByTheDependentsTestOnMonorepoJava(t *testing.T) {
	requireOfflineMaven(t)
	root := copyFixture(t, "monorepo-java")
	gitRoot(t, root)
	killers := map[string][]string{}
	outcomes := func(args ...string) map[string]string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := cli.Main(append([]string{"measure", "--root", root, "--json"}, args...),
			cli.Env{Version: "v0.0.0-test", Mutator: mutatorWith(monoMathX), Sites: mutantSites, Context: context.Background()}, &stdout, &stderr)
		if code != 0 && code != 3 {
			t.Fatalf("measure %v: exit %d\n%s", args, code, stderr.String())
		}
		out := map[string]string{}
		for _, m := range latestMutants(t, root) {
			if m.File == monoMathX {
				site := m.Original + "->" + m.Replacement + "@" + strconv.Itoa(m.Line)
				out[site] = m.Outcome
				if len(m.KilledBy) > 0 {
					killers[args[1]+" "+site] = m.KilledBy
				}
			}
		}
		return out
	}
	mutants := []string{"--mutants=all", "--lines", "11,12,22,26", "--min-timeout", "120"}
	app := outcomes(append(append([]string{}, appUnitCall[:4]...), append(mutants, appUnitCall[4:]...)...)...)
	core := outcomes(append(append([]string{}, coreUnitCall[:4]...), append(append(mutants, "--include-uncovered"), coreUnitCall[4:]...)...)...)
	eqCall(t, "app/unit: toCents' mutant killed, clamp's boundary alive, percentOf uncovered", app, map[string]string{
		"*->/@22": "killed", ">->>=@11": "survived",
		"*->/@26": "uncovered", "/->*@26": "uncovered", "0->1@26": "uncovered", "==->!=@26": "uncovered"})
	eqCall(t, "core/unit: every one of them survives", core, map[string]string{
		"*->/@22": "survived", ">->>=@11": "survived",
		"*->/@26": "survived", "/->*@26": "survived", "0->1@26": "survived", "==->!=@26": "survived"})
	// smoke: the kill is credited to app's test that runs core's toCents
	eqCall(t, "killers", killers, map[string][]string{
		"app *->/@22": {"app/src/test/java/mono/app/PricingTest.java::PricingTest::priceInCentsConvertsThePrice"}})
}

// latestMutants is the latest mutants run's rows of the export, with
// their killers.
func latestMutants(t *testing.T, root string) []struct {
	exportedMutant
	KilledBy []string `json:"killed_by"`
} {
	t.Helper()
	code, stdout, stderr := runCapture([]string{"export", "--root", root, "--json", "-"}, "v0.0.0-test")
	if code != 0 {
		t.Fatalf("export: %s", stderr)
	}
	type row = struct {
		exportedMutant
		KilledBy []string `json:"killed_by"`
	}
	var doc struct {
		Sections struct {
			Runs []struct {
				ID    int64  `json:"id"`
				Layer string `json:"layer"`
			} `json:"runs"`
			Layers struct {
				Mutants []struct {
					row
					Run int64 `json:"run"`
				} `json:"mutants"`
			} `json:"layers"`
		} `json:"sections"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	var last int64
	for _, r := range doc.Sections.Runs {
		if r.Layer == "mutants" && r.ID > last {
			last = r.ID
		}
	}
	var out []row
	for _, m := range doc.Sections.Layers.Mutants {
		if m.Run == last {
			out = append(out, m.row)
		}
	}
	return out
}
