package measure

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/config"
	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/store"
	"github.com/matheusAle/coderefinery/internal/testrun"
	"github.com/matheusAle/coderefinery/internal/testutil"
)

// pinNode makes the asdf node shim work outside the repo (the go wrapper's
// HOME has no .tool-versions): the newest installed nodejs.
func pinNode(t *testing.T) {
	t.Helper()
	requireTools(t, "node", "npm")
	if os.Getenv("ASDF_NODEJS_VERSION") != "" {
		return
	}
	shim, _ := filepath.Abs(filepath.Join(os.Getenv("HOME"), ".asdf", "shims", "node"))
	versions, _ := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(shim)), "installs", "nodejs", "*"))
	if len(versions) == 0 {
		real := filepath.Join(os.Getenv("ASDF_DATA_DIR"), "installs", "nodejs")
		versions, _ = filepath.Glob(filepath.Join(real, "*"))
	}
	if len(versions) > 0 {
		sort.Strings(versions)
		t.Setenv("ASDF_NODEJS_VERSION", filepath.Base(versions[len(versions)-1]))
	}
}

// nodeFixture copies a fixture with its node_modules linked; skipped when
// fixtures/setup-tests.sh has not installed them.
func nodeFixture(t *testing.T, name string) string {
	t.Helper()
	pinNode(t)
	src := fixturePath(t, name)
	if _, err := os.Stat(filepath.Join(src, "node_modules")); err != nil {
		t.Skipf("fixtures/%s/node_modules missing: run fixtures/setup-tests.sh", name)
	}
	root := t.TempDir()
	copyProject(t, src, root, "node_modules")
	return root
}

// Bug 2 of docs/design-cli.md §6 (commons-cli): a stray .js with no
// package.json above it (src/site/.../diagrams.js) made `test` exit 1 for
// the whole repo ("cannot add a JUnit reporter to npm test"). Its module is
// now "not measured", with a note.
func TestTypescriptModuleOfLeavesAFileWithoutPackageJSONUnmeasured(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	stray := testutil.WriteFile(t, filepath.Join(root, "src", "site", "resources", "diagrams.js"), "var x = 1;\n")
	web := testutil.WriteFile(t, filepath.Join(root, "web", "src", "app.ts"), "export const a = 1;\n")
	testutil.WriteFile(t, filepath.Join(root, "web", "package.json"), `{"scripts":{"test":"vitest run"}}`)
	// before: the stray file's module is the root, whose plan cannot run
	if old := testrun.PlanModule(root, "typescript", root, []string{stray}, filepath.Join(root, "out"), true, false); old.Hint != `cannot add a JUnit reporter to npm test (""): pass --test-command` {
		t.Fatalf("the old plan's hint changed: %q", old.Hint)
	}
	dir, note := typescript{}.ModuleOf(root, stray)
	if dir != "" || note != "no package.json above it" {
		t.Errorf("stray: %q %q", dir, note)
	}
	if dir, note := (typescript{}).ModuleOf(root, web); dir != filepath.Join(root, "web") || note != "" {
		t.Errorf("web: %q %q", dir, note)
	}
}

// ts-pattern: jest-junit filled its title template with String.replace, so
// `P.string.regex('^[a-z]+$')` was stored as "P.string.regex('^[a-z]+)";
// and repeated titles in one file merged. Copies of the tests under
// .coderefinery (mutation workers) are never collected.
func TestJestPlanKeepsTitlesExactRepeatsDistinctAndSkipsTheStoreDir(t *testing.T) {
	root := nodeFixture(t, "js-jest-tests")
	titles := "const { checkout } = require(\"../lib/checkout\");\n" +
		"describe(\"titles\", () => {\n" +
		"  it(\"regex('^[a-z]+$') and $& stay\", () => expect(1).toBe(1));\n" +
		"  it(\"twice\", () => expect(1).toBe(1));\n" +
		"  it(\"twice\", () => expect(2).toBe(2));\n" +
		"});\n"
	testutil.WriteFile(t, filepath.Join(root, "__tests__", "titles.test.js"), titles)
	testutil.WriteFile(t, filepath.Join(root, ".coderefinery", "work", "workers", "1", "__tests__", "copy.test.js"), "it(\"copy\", () => { throw new Error(\"collected a worker copy\"); });\n")
	r := runPlan(t, typescript{}, planEnv(root, "typescript", ".", Level{Coverage: true}))
	if r.failed || r.plan.Tool != "jest" {
		t.Fatalf("jest run failed:\n%s", r.output)
	}
	ids := caseIDs(r.run)
	for _, want := range []string{"__tests__/titles.test.js::titles::regex('^[a-z]+$') and $& stay",
		"__tests__/titles.test.js::titles::twice", "__tests__/titles.test.js::titles::twice #2"} {
		if !contains(ids, want) {
			t.Errorf("no %q in %q", want, ids)
		}
	}
	for _, id := range ids {
		if strings.Contains(id, ".coderefinery") || strings.Contains(id, "copy") {
			t.Errorf("collected %q", id)
		}
	}
	if want := []string{"lib/checkout.js", "lib/pricing.js"}; !reflect.DeepEqual(covKeys(r.cov), want) {
		t.Fatalf("coverage %v, want %v", covKeys(r.cov), want)
	}
	f := r.cov.Files["lib/pricing.js"]
	if len(f.Units) == 0 || !strings.HasPrefix(f.Units[0].ID, "if@") || len(f.Hit) == 0 || r.cov.Granularity != "branch" {
		t.Errorf("pricing coverage %+v", f)
	}
	cmd := r.plan.Mutate.Command(root, "/w/results.xml", nil)
	if got := strings.Join(cmd.Argv, " "); !strings.Contains(got, "--reporters="+filepath.Join(r.env.Out, "jest-junit-reporter.cjs")) || !strings.HasPrefix(got, "npm test -- --ci") {
		t.Errorf("mutate %q", got)
	}
	if !strings.Contains(r.plan.Toolchain, "node v") || !strings.Contains(r.plan.Toolchain, "jest 30.") {
		t.Errorf("toolchain %q", r.plan.Toolchain)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// --per-test on Jest (babel hook) and Vitest (V8 hook + converter): the
// coverage layer and the footprints name the same arms.
func TestJSPerTestSharesArmIDsWithTheCoverageLayer(t *testing.T) {
	for _, c := range []struct{ fixture, runner, pricing string }{
		{"js-footprints", "jest", "lib/pricing.js"}, {"ts-footprints", "vitest", "src/pricing.ts"},
	} {
		t.Run(c.runner, func(t *testing.T) {
			root := nodeFixture(t, c.fixture)
			r := runPlan(t, typescript{}, planEnv(root, "typescript", ".", Level{Coverage: true, PerTest: true}))
			if r.failed || r.doc == nil || len(r.doc.Tests) != 8 {
				t.Fatalf("per-test run: %v %v\n%s", r.failed, r.doc, r.output)
			}
			for path, f := range r.doc.Files {
				if cf := r.cov.Files[path]; cf == nil || !reflect.DeepEqual(unitIDsOf(cf.Units), unitIDsOf(f.Units)) {
					t.Errorf("%s: coverage %v footprints %v", path, cf, unitIDsOf(f.Units))
				}
			}
			ids := caseIDs(r.run)
			for id := range r.doc.Tests {
				if !contains(ids, id) {
					t.Errorf("footprint %q has no result in %q", id, ids)
				}
			}
			if got := unitIDsOf(r.cov.Files[c.pricing].Units); len(got) != 6 || got[0] == "" {
				t.Errorf("pricing arms %v", got)
			}
		})
	}
}

func TestNodeTestPlanRunsTheScriptWithJunitAndLcov(t *testing.T) {
	pinNode(t)
	root := t.TempDir()
	copyProject(t, filepath.Join("testdata", "node-test"), root)
	r := runPlan(t, typescript{}, planEnv(root, "typescript", ".", Level{Coverage: true, PerTest: true}))
	if r.failed || r.plan.Tool != "node" {
		t.Fatalf("node --test failed:\n%s", r.output)
	}
	if want := []string{"test/calc.test.js::grade::big", "test/calc.test.js::grade::nested::mid $' x", "test/calc.test.js::top"}; !reflect.DeepEqual(caseIDs(r.run), want) {
		t.Errorf("ids %q", caseIDs(r.run))
	}
	f := r.cov.Files["lib/calc.js"]
	if len(r.cov.Files) != 1 || f == nil || !reflect.DeepEqual(f.Hit, f.Lines) || len(f.Lines) < 5 || r.cov.Granularity != "line" {
		t.Errorf("coverage %v %+v", covKeys(r.cov), f)
	}
	if r.plan.Note != "node:test has no per-test collector: level 0 data only" || r.plan.Footprints != nil {
		t.Errorf("note %q", r.plan.Note)
	}
	if p, _ := (typescript{}).Plan(Env{Root: root, Out: filepath.Join(root, "o"), Module: Module{Lang: "typescript", Dir: root, Rel: "."}}); p == nil {
		t.Fatal("no plan")
	}
	testutil.WriteFile(t, filepath.Join(root, "package.json"), `{"scripts":{"test":"node --test && echo done"}}`)
	if p, _ := (typescript{}).Plan(planEnv(root, "typescript", ".", Level{})); !strings.HasPrefix(p.Hint, "cannot add a JUnit reporter to npm test") {
		t.Errorf("a shell script: %q", p.Hint)
	}
}

func TestNodeMutateNarrowsToTheSelectedTestFilesBeforeTheReporters(t *testing.T) {
	ids := []string{"web/__tests__/a.test.js::s::x", "web/__tests__/a.test.js::s::y", "web/test/b.spec.ts::z"}
	jest := nodeMutate("jest", "web", nil)
	got := strings.Join(jest.Command("/w", "/w/r.xml", ids).Argv, " ")
	if !jest.Selects || !strings.HasPrefix(got, `npm test -- __tests__/a\.test\.js test/b\.spec\.ts --ci --reporters=default`) {
		t.Errorf("jest %q", got)
	}
	vitest := strings.Join(nodeMutate("vitest", "web", nil).Command("/w", "/w/r.xml", ids).Argv, " ")
	if !strings.HasPrefix(vitest, "npm test -- __tests__/a.test.js test/b.spec.ts --reporter=default") {
		t.Errorf("vitest %q", vitest)
	}
	if full := strings.Join(nodeMutate("mocha", ".", nil).Command("/w", "/w/r.xml", nil).Argv, " "); !strings.HasPrefix(full, "npm test -- --reporter mocha-junit-reporter") {
		t.Errorf("full suite %q", full)
	}
	// Mocha appends file arguments to its configured spec (checked with
	// mocha 11: `npm test -- test/a.spec.js` still ran b.spec.js), so it is
	// never narrowed: no file argument, Selects false
	mocha := nodeMutate("mocha", "web", nil)
	if got := strings.Join(mocha.Command("/w", "/w/r.xml", ids).Argv, " "); mocha.Selects || !strings.HasPrefix(got, "npm test -- --reporter mocha-junit-reporter") || strings.Contains(got, "a.test.js") {
		t.Errorf("mocha %q selects=%v", got, mocha.Selects)
	}
}

// C1 (monorepo audit): with Jest `projects`, the CLI's testPathIgnorePatterns
// replaced every project's own list by the first project's, so a suite one
// project excludes ran and failed.
func TestJestProjectsKeepEachProjectsIgnorePatterns(t *testing.T) {
	root := nodeFixture(t, "monorepo-jest")
	testutil.WriteFile(t, filepath.Join(root, ".coderefinery", "work", "workers", "1", "test", "unit", "copy.test.js"),
		"test(\"copy\", () => { throw new Error(\"collected a worker copy\"); });\n")
	r := runPlan(t, typescript{}, planEnv(root, "typescript", ".", Level{Coverage: true}))
	if r.failed || r.plan.Tool != "jest" {
		t.Fatalf("jest run failed:\n%s", r.output)
	}
	want := []string{"test/integration/price.test.js::a discount lowers the price",
		"test/integration/price.test.js::a discount never goes below zero",
		"test/unit/clamp.test.js::clamps above", "test/unit/clamp.test.js::clamps below", "test/unit/clamp.test.js::keeps inside"}
	got := caseIDs(r.run)
	sort.Strings(got)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cases\n%q\nwant\n%q\n%s", got, want, r.output)
	}
	for _, c := range r.run.Cases {
		if !c.Parent && c.Status != "pass" {
			t.Errorf("%s is %s", c.ID, c.Status)
		}
	}
	// smoke: the coverage layer still sees both projects' sources
	if want := []string{"src/clamp.js", "src/price.js"}; !reflect.DeepEqual(covKeys(r.cov), want) {
		t.Fatalf("coverage %v, want %v", covKeys(r.cov), want)
	}
}

// B2 with the real runner: a Vitest browser project whose provider is not
// installed makes Vitest exit 1 with no test case.
func TestVitestBrowserProjectWithoutProviderIsAFailedRun(t *testing.T) {
	pinNode(t)
	nm := filepath.Join(fixturePath(t, "typescript"), "node_modules")
	if _, err := os.Stat(nm); err != nil {
		t.Skip("fixtures/typescript/node_modules missing: run fixtures/setup.sh")
	}
	root := t.TempDir()
	src, _ := filepath.Abs(filepath.Join("testdata", "vitest-browser-project"))
	copyProject(t, src, root)
	if err := os.Symlink(nm, filepath.Join(root, "node_modules")); err != nil {
		t.Fatal(err)
	}
	rep, err := Run(context.Background(), Options{Root: root, Config: config.Default(), NoCoverage: true, Repeat: 1, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Modules) != 1 || len(rep.Modules[0].Layers) == 0 {
		t.Fatalf("modules %+v", rep.Modules)
	}
	l := rep.Modules[0].Layers[0]
	if rep.Exit != 2 || l.Status != store.RunFailed || !strings.Contains(l.Note, "exited 1") {
		t.Fatalf("exit %d layer %+v", rep.Exit, l)
	}
}
