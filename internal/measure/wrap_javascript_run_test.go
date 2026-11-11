package measure

// The wrapped JS commands run natively on the fixtures, their outputs read
// by the existing loaders (testresult.Load, the Istanbul and lcov readers,
// footprint.BuildJS). Facts are fixtures/monorepo-js/README.md's; the
// single-project fixtures are checked against today's default plan.

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/testresult"
	"github.com/matheusAle/coderefinery/internal/testrun"
	"github.com/matheusAle/coderefinery/internal/testutil"
)

// workspaceFixture copies a JS fixture, its node_modules rebuilt from
// links: each package links to the installed one, and a workspace link
// (relative, @m/core -> ../../packages/core) points into the copy, as npm
// ci would make it there.
func workspaceFixture(t *testing.T, name string) string {
	t.Helper()
	pinNode(t)
	src := fixturePath(t, name)
	if _, err := os.Stat(filepath.Join(src, "node_modules")); err != nil {
		t.Skipf("fixtures/%s/node_modules missing: run fixtures/setup-tests.sh", name)
	}
	root := discover.Resolve(t.TempDir())
	copyProject(t, src, root)
	linkPackages(t, filepath.Join(src, "node_modules"), filepath.Join(root, "node_modules"))
	return root
}

func linkPackages(t *testing.T, src, dst string) {
	t.Helper()
	if err := os.MkdirAll(dst, 0o777); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		from, to := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		if strings.HasPrefix(e.Name(), "@") && e.IsDir() {
			linkPackages(t, from, to)
			continue
		}
		target, err := os.Readlink(from)
		if err != nil || filepath.IsAbs(target) {
			target = from // a package: the installed one
		}
		if err := os.Symlink(target, to); err != nil {
			t.Fatal(err)
		}
	}
}

// wrapped is one wrapped call's run.
type wrapped struct {
	inv    runner.Invocation
	failed bool
	output string
}

// runWrapped wraps command for the call in project rel (its own raw dir
// per suite) and runs it there.
func runWrapped(t *testing.T, root, rel, suite, command string, level runner.Level, sel runner.Selection) wrapped {
	t.Helper()
	dir := filepath.Join(root, filepath.FromSlash(rel))
	inv := call(t, root, dir, command)
	raw := filepath.Join(root, ".coderefinery", "work", "raw", strings.ReplaceAll(rel, "/", "__"), suite)
	inv.Results, inv.CoverageDir = filepath.Join(raw, "results.xml"), filepath.Join(raw, "coverage")
	return runInvocation(t, inv, level, sel)
}

func runInvocation(t *testing.T, inv runner.Invocation, level runner.Level, sel runner.Selection) wrapped {
	t.Helper()
	argv, env := inv.Wrap(level, sel)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = inv.Dir
	cmd.Env = append(os.Environ(), env...)
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	err := cmd.Run()
	return wrapped{inv: inv, failed: err != nil, output: strings.Join(argv, " ") + "\n" + log.String()}
}

// results reads the call's JUnit with repo-relative ids.
func (w wrapped) results(t *testing.T, tool string) *testresult.Run {
	t.Helper()
	run, err := testresult.Load(w.inv.Results, w.inv.Dir, tool)
	if err != nil {
		t.Fatalf("results: %v\n%s", err, w.output)
	}
	run.Rebase(testrun.ModuleRel(w.inv.Root, w.inv.Dir))
	return run
}

// istanbul reads the call's coverage-final.json.
func (w wrapped) istanbul(t *testing.T) *Coverage {
	t.Helper()
	files, ran, err := footprint.ReadIstanbulReport(filepath.Join(w.inv.CoverageDir, "coverage-final.json"), w.inv.Root)
	if err != nil {
		t.Fatalf("coverage: %v\n%s", err, w.output)
	}
	return coverageOf("istanbul", footprint.GranBranch, files, ran)
}

// footprints reads the hooks' files of the call (V8 takes converted first).
func (w wrapped) footprints(t *testing.T, v8 bool) *footprint.Doc {
	t.Helper()
	files := JSPerTestFiles(w.inv)
	dir := files.Raw
	if v8 {
		conv := exec.Command("node", files.Converter(), w.inv.Dir, files.Raw, files.Converted)
		conv.Dir = w.inv.Dir
		if out, err := conv.CombinedOutput(); err != nil {
			t.Fatalf("converter: %v\n%s", err, out)
		}
		dir = files.Converted
	}
	raws, err := footprint.ReadJSRaw(dir)
	if err != nil {
		t.Fatal(err)
	}
	final := filepath.Join(w.inv.CoverageDir, "coverage-final.json")
	if !fileExists(final) {
		final = ""
	}
	doc, err := footprint.BuildJS(footprint.JSInput{Root: w.inv.Root, Module: testrun.ModuleRel(w.inv.Root, w.inv.Dir), Tool: w.inv.Runner.Name,
		Main: raws, CoverageFinal: final})
	if err != nil {
		t.Fatalf("footprints: %v\n%s", err, w.output)
	}
	return doc
}

func sortedIDs(r *testresult.Run) []string {
	ids := caseIDs(r)
	sort.Strings(ids)
	return ids
}

func testIDs(doc *footprint.Doc) []string {
	var out []string
	for id := range doc.Tests {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// hits says, per line, whether the file's coverage hit it.
func hits(f *CoverageFile, lines ...int) []bool {
	hit := map[int]bool{}
	for _, l := range f.Hit {
		hit[l] = true
	}
	var out []bool
	for _, l := range lines {
		out = append(out, hit[l])
	}
	return out
}

const (
	coreTest  = "packages/core/test/core.test.js::"
	priceTest = "apps/web/test/price.test.js::"
	renderID  = "apps/web/test/render.dom.test.js::renderPrice writes the price into the element"
	coreSrc   = "packages/core/src/index.js"
)

// The three suites of fixtures/monorepo-js, one call each, with coverage;
// web's dom suite with --per-test (the hook in the dom inline project, B1)
// and narrowed to one test.
func TestWrappedVitestRunsTheMonorepoSuites(t *testing.T) {
	requireTools(t, "node", "npx")
	root := workspaceFixture(t, "monorepo-js")
	cov := runner.Level{Coverage: true}

	core := runWrapped(t, root, "packages/core", "unit", "npx vitest run", cov, runner.Selection{})
	if core.failed {
		t.Fatalf("core unit:\n%s", core.output)
	}
	eqWrap(t, "core/unit cases", sortedIDs(core.results(t, "vitest")), []string{coreTest + "clamp keeps a value inside the range",
		coreTest + "clamp lifts a value below the range", coreTest + "round2 keeps two decimals"})
	coreCov := core.istanbul(t).Files[coreSrc]
	if coreCov == nil {
		t.Fatalf("core's coverage has no %s", coreSrc)
	}
	eqWrap(t, "core/unit: the low arm and round2 run; the high arm, toCents and percentOf do not (lines 3 12 6 16 20)",
		hits(coreCov, 3, 12, 6, 16, 20), []bool{true, true, false, false, false})

	unit := runWrapped(t, root, "apps/web", "unit", "npx vitest run --project unit", cov, runner.Selection{})
	if unit.failed {
		t.Fatalf("web unit:\n%s", unit.output)
	}
	eqWrap(t, "web/unit cases", sortedIDs(unit.results(t, "vitest")), []string{priceTest + "price applies a discount",
		priceTest + "price caps the discount at 50 percent", priceTest + "priceInCents converts the price"})
	unitCov := unit.istanbul(t)
	// web's own project: render.js never loaded by unit is in the report at 0%.
	// Core's files executed by web's tests need repo-wide coverage
	// (allowExternal, include): P3, not today's flags.
	eqWrap(t, "web/unit coverage files", covKeys(unitCov), []string{"apps/web/src/price.js", "apps/web/src/render.js"})
	if f := unitCov.Files["apps/web/src/render.js"]; len(f.Hit) != 0 || len(f.Lines) == 0 {
		t.Errorf("web/unit leaves render.js at 0%%: %+v", f)
	}

	dom := runWrapped(t, root, "apps/web", "dom", "npx vitest run --project dom", cov, runner.Selection{})
	if dom.failed {
		t.Fatalf("web dom:\n%s", dom.output)
	}
	eqWrap(t, "web/dom cases: the shared file again, plus the dom test", sortedIDs(dom.results(t, "vitest")),
		[]string{priceTest + "price applies a discount", priceTest + "price caps the discount at 50 percent",
			priceTest + "priceInCents converts the price", renderID})
	if f := dom.istanbul(t).Files["apps/web/src/render.js"]; f == nil || len(f.Lines) == 0 || !reflect.DeepEqual(f.Hit, f.Lines) {
		t.Errorf("web/dom covers render.js fully: %+v", f)
	}

	// --per-test: coverage-v8 only, so the hook runs in a run of its own
	if !footprintRun(dom.inv) {
		t.Fatal("coverage-v8 only: the footprints need their own run")
	}
	hook := runInvocation(t, dom.inv, runner.Level{PerTest: true}, runner.Selection{})
	if hook.failed {
		t.Fatalf("hook run:\n%s", hook.output)
	}
	doc := dom.footprints(t, true)
	eqWrap(t, "every test of the dom project has a footprint (the hook reached the inline project)", testIDs(doc),
		[]string{priceTest + "price applies a discount", priceTest + "price caps the discount at 50 percent",
			priceTest + "priceInCents converts the price", renderID})
	if c := doc.Tests[renderID].Covered["apps/web/src/render.js"]; c == nil || len(c.Lines) == 0 {
		t.Errorf("the render test executed render.js: %+v", doc.Tests[renderID].Covered)
	}

	// a selection narrows the dom suite to the render test's file
	one := runWrapped(t, root, "apps/web", "dom", "npx vitest run --project dom", runner.Level{}, runner.Selection{Tests: []string{renderID}})
	if one.failed {
		t.Fatalf("selected run:\n%s", one.output)
	}
	eqWrap(t, "the selected file only", sortedIDs(one.results(t, "vitest")), []string{renderID})
}

// fixtures/monorepo-jest: Jest projects, one per call (--selectProjects);
// the integration project's own ignore pattern holds (C1) and the hook
// reaches the project through the generated config.
func TestWrappedJestKeepsEachProjectsIgnoresAndHooksTheProject(t *testing.T) {
	requireTools(t, "node", "npx")
	root := workspaceFixture(t, "monorepo-jest")
	testutil.WriteFile(t, filepath.Join(root, ".coderefinery", "work", "workers", "1", "test", "integration", "copy.test.js"),
		"test(\"copy\", () => { throw new Error(\"collected a worker copy\"); });\n")
	integration := runWrapped(t, root, ".", "integration", "npx jest --selectProjects integration",
		runner.Level{Coverage: true, PerTest: true}, runner.Selection{})
	if integration.failed {
		t.Fatalf("integration:\n%s", integration.output)
	}
	ids := []string{"test/integration/price.test.js::a discount lowers the price", "test/integration/price.test.js::a discount never goes below zero"}
	eqWrap(t, "integration cases: flaky/ and the worker copy are ignored", sortedIDs(integration.results(t, "jest")), ids)
	eqWrap(t, "integration coverage", covKeys(integration.istanbul(t)), []string{"src/clamp.js", "src/price.js"})
	doc := integration.footprints(t, false)
	eqWrap(t, "both integration tests have footprints", testIDs(doc), ids)
	if c := doc.Tests[ids[0]].Covered["src/price.js"]; c == nil || len(c.Lines) == 0 {
		t.Errorf("a discount lowers the price executed price.js: %+v", doc.Tests[ids[0]].Covered)
	}

	unit := runWrapped(t, root, ".", "unit", "npx jest --selectProjects unit", runner.Level{},
		runner.Selection{Tests: []string{"test/unit/clamp.test.js::clamps above"}})
	if unit.failed {
		t.Fatalf("unit:\n%s", unit.output)
	}
	eqWrap(t, "unit narrowed to clamp.test.js", sortedIDs(unit.results(t, "jest")), []string{"test/unit/clamp.test.js::clamps above",
		"test/unit/clamp.test.js::clamps below", "test/unit/clamp.test.js::keeps inside"})
}

// The single-project fixtures: the wrapped user command stores what
// today's default plan stores (same cases, same coverage), and --per-test
// gives footprints on the arms of the coverage layer.
func TestWrappedCommandsMatchTheDefaultPlan(t *testing.T) {
	requireTools(t, "node", "npx")
	for _, c := range []struct {
		fixture, command string
		perTest          bool
	}{
		{"ts-tests", "npx vitest run", false},
		{"js-jest-tests", "npx jest", false},
		{"ts-footprints", "npx vitest run", true},
		{"js-footprints", "npx jest", true},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			root := workspaceFixture(t, c.fixture)
			old := runPlan(t, typescript{}, planEnv(root, "typescript", ".", Level{Coverage: true}))
			level := runner.Level{Coverage: true, PerTest: c.perTest}
			w := runWrapped(t, root, ".", "unit", c.command, level, runner.Selection{})
			if w.failed || old.failed {
				t.Fatalf("wrapped %v, plan %v:\n%s\n%s", w.failed, old.failed, w.output, old.output)
			}
			run := w.results(t, w.inv.Runner.Name)
			eqWrap(t, "cases", sortedIDs(run), sortedIDs(old.run))
			cov := w.istanbul(t)
			eqWrap(t, "coverage files", covKeys(cov), covKeys(old.cov))
			for path, f := range old.cov.Files {
				eqWrap(t, path+" lines hit", cov.Files[path].Hit, f.Hit)
				eqWrap(t, path+" arms taken", cov.Files[path].Taken, f.Taken)
			}
			if !c.perTest {
				return
			}
			v8 := footprintRun(w.inv)
			if v8 && runInvocation(t, w.inv, runner.Level{PerTest: true}, runner.Selection{}).failed {
				t.Fatal("hook run failed")
			}
			doc := w.footprints(t, v8)
			if len(doc.Tests) != 8 {
				t.Fatalf("footprints of %d tests, want 8: %v", len(doc.Tests), testIDs(doc))
			}
			for id := range doc.Tests {
				if !contains(caseIDs(run), id) {
					t.Errorf("footprint %q has no result", id)
				}
			}
			for path, f := range doc.Files {
				eqWrap(t, path+" arms", unitIDsOf(f.Units), unitIDsOf(cov.Files[path].Units))
			}
		})
	}
}

// node --test: the wrapped command against the default plan of the same
// script, and a selection of one file.
func TestWrappedNodeTestMatchesTheDefaultPlan(t *testing.T) {
	pinNode(t)
	root := discover.Resolve(t.TempDir())
	copyProject(t, filepath.Join("testdata", "node-test"), root)
	old := runPlan(t, typescript{}, planEnv(root, "typescript", ".", Level{Coverage: true}))
	w := runWrapped(t, root, ".", "unit", "node --test test/calc.test.js", runner.Level{Coverage: true}, runner.Selection{})
	if w.failed || old.failed {
		t.Fatalf("wrapped %v, plan %v:\n%s", w.failed, old.failed, w.output)
	}
	eqWrap(t, "cases", sortedIDs(w.results(t, "node")), sortedIDs(old.run))
	cov, err := loadNodeLcov(filepath.Join(w.inv.CoverageDir, "lcov.info"), root, "")
	if err != nil {
		t.Fatal(err)
	}
	eqWrap(t, "coverage files", covKeys(cov), covKeys(old.cov))
	eqWrap(t, "lib/calc.js lines hit", cov.Files["lib/calc.js"].Hit, old.cov.Files["lib/calc.js"].Hit)
	// smoke: a selection names the file again, which node runs once
	one := runWrapped(t, root, ".", "unit", "node --test", runner.Level{}, runner.Selection{Tests: []string{"test/calc.test.js::top"}})
	if one.failed {
		t.Fatalf("selected:\n%s", one.output)
	}
	eqWrap(t, "selected file", sortedIDs(one.results(t, "node")), sortedIDs(old.run))
}
