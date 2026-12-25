package measure

// The wrapped JS commands run natively on the fixtures, their outputs read
// by the existing loaders (testresult.Load, the Istanbul and lcov readers,
// footprint.BuildJS). Facts are fixtures/monorepo-js/README.md's and the
// single-project fixtures'.

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/testresult"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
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

// wrapped is one call's family plan, run.
type wrapped struct {
	inv    runner.Invocation
	plan   *Plan
	out    outcome
	failed bool
	output string
}

// runWrappedJS runs command's family plan for the call in project rel (its
// own raw dir per suite).
func runWrappedJS(t *testing.T, root, rel, suite, command string, level runner.Level, sel runner.Selection) wrapped {
	t.Helper()
	inv := callInvocation(root, &Call{Project: rel, Suite: suite, Command: strings.Fields(command)})
	r := runFamily(t, inv, level, sel)
	var argv []string
	for _, st := range r.plan.Steps {
		argv = append(argv, st.Display())
	}
	return wrapped{inv: inv, plan: r.plan, out: r.out, failed: r.out.exit != 0 || r.out.results == nil,
		output: strings.Join(argv, "\n") + "\n" + r.log}
}

// results is the call's results, ids repo-relative.
func (w wrapped) results(t *testing.T, tool string) *testresult.Run {
	t.Helper()
	if w.out.results == nil {
		t.Fatalf("results: %s\n%s", w.out.resultErr, w.output)
	}
	eqWrap(t, "the plan's format hint", w.plan.Tool, tool)
	return w.out.results
}

// istanbul reads the call's coverage-final.json.
func (w wrapped) istanbul(t *testing.T) *Coverage {
	t.Helper()
	if w.out.coverage == nil {
		t.Fatalf("coverage: %s\n%s", w.out.covErr, w.output)
	}
	return w.out.coverage
}

// footprints reads the call's per-test footprints (the plan's reader: V8
// takes converted by its own step, fallback reruns included).
func (w wrapped) footprints(t *testing.T) *footprint.Doc {
	t.Helper()
	doc, err := w.plan.Footprints()
	if err != nil {
		t.Fatalf("footprints: %v\n%s", err, w.output)
	}
	return doc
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

	core := runWrappedJS(t, root, "packages/core", "unit", "npx vitest run", cov, runner.Selection{})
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

	unit := runWrappedJS(t, root, "apps/web", "unit", "npx vitest run --project unit", cov, runner.Selection{})
	if unit.failed {
		t.Fatalf("web unit:\n%s", unit.output)
	}
	eqWrap(t, "web/unit cases", sortedIDs(unit.results(t, "vitest")), []string{priceTest + "price applies a discount",
		priceTest + "price caps the discount at 50 percent", priceTest + "priceInCents converts the price"})
	unitCov := unit.istanbul(t)
	// repo-wide coverage (design-monorepo §5.3): core's file, run by web's
	// tests through the @m/core workspace link, is in web's report; render.js,
	// never loaded by unit, is in it at 0%.
	eqWrap(t, "web/unit coverage files", covKeys(unitCov), []string{"apps/web/src/price.js", "apps/web/src/render.js", coreSrc})
	if f := unitCov.Files["apps/web/src/render.js"]; len(f.Hit) != 0 || len(f.Lines) == 0 {
		t.Errorf("web/unit leaves render.js at 0%%: %+v", f)
	}
	eqWrap(t, "web/unit runs core's high arm and toCents, not the low arm or percentOf (lines 6 16 3 20)",
		hits(unitCov.Files[coreSrc], 6, 16, 3, 20), []bool{true, true, false, false})

	dom := runWrappedJS(t, root, "apps/web", "dom", "npx vitest run --project dom", runner.Level{Coverage: true, PerTest: true}, runner.Selection{})
	if dom.failed {
		t.Fatalf("web dom:\n%s", dom.output)
	}
	eqWrap(t, "web/dom cases: the shared file again, plus the dom test", sortedIDs(dom.results(t, "vitest")),
		[]string{priceTest + "price applies a discount", priceTest + "price caps the discount at 50 percent",
			priceTest + "priceInCents converts the price", renderID})
	if f := dom.istanbul(t).Files["apps/web/src/render.js"]; f == nil || len(f.Lines) == 0 || !reflect.DeepEqual(f.Hit, f.Lines) {
		t.Errorf("web/dom covers render.js fully: %+v", f)
	}

	// --per-test: coverage-v8 only, so the hook runs in a run of its own,
	// its V8 takes converted after it
	eqWrap(t, "the coverage run, the hook's run and the converter", len(dom.plan.Steps), 3)
	eqWrap(t, "the hook's run neither reports JUnit nor collects coverage", dom.plan.Steps[1].Argv[len(dom.plan.Steps[1].Argv)-2:],
		[]string{"--coverage.enabled=false", "--reporter=dot"})
	doc := dom.footprints(t)
	eqWrap(t, "every test of the dom project has a footprint (the hook reached the inline project)", testIDs(doc),
		[]string{priceTest + "price applies a discount", priceTest + "price caps the discount at 50 percent",
			priceTest + "priceInCents converts the price", renderID})
	if c := doc.Tests[renderID].Covered["apps/web/src/render.js"]; c == nil || len(c.Lines) == 0 {
		t.Errorf("the render test executed render.js: %+v", doc.Tests[renderID].Covered)
	}
	// the V8 hook keeps the scripts of the whole repo (§13.6): core's toCents is
	// in the priceInCents test's footprint, and not in the discount test's
	cents, discount := doc.Tests[priceTest+"priceInCents converts the price"].Covered[coreSrc], doc.Tests[priceTest+"price applies a discount"].Covered[coreSrc]
	if cents == nil || discount == nil {
		t.Fatalf("web's tests have no footprint in core: %+v", doc.Tests[priceTest+"priceInCents converts the price"].Covered)
	}
	eqWrap(t, "toCents (line 16) in the footprints: priceInCents yes, the discount test no",
		[]bool{slices.Contains(cents.Lines, 16), slices.Contains(discount.Lines, 16)}, []bool{true, false})

	// a selection narrows the dom suite to the render test's file
	one := runWrappedJS(t, root, "apps/web", "dom", "npx vitest run --project dom", runner.Level{}, runner.Selection{Tests: []string{renderID}})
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
	integration := runWrappedJS(t, root, ".", "integration", "npx jest --selectProjects integration",
		runner.Level{Coverage: true, PerTest: true}, runner.Selection{})
	if integration.failed {
		t.Fatalf("integration:\n%s", integration.output)
	}
	ids := []string{"test/integration/price.test.js::a discount lowers the price", "test/integration/price.test.js::a discount never goes below zero"}
	eqWrap(t, "integration cases: flaky/ and the worker copy are ignored", sortedIDs(integration.results(t, "jest")), ids)
	eqWrap(t, "integration coverage", covKeys(integration.istanbul(t)), []string{"src/clamp.js", "src/price.js"})
	doc := integration.footprints(t)
	eqWrap(t, "both integration tests have footprints", testIDs(doc), ids)
	if c := doc.Tests[ids[0]].Covered["src/price.js"]; c == nil || len(c.Lines) == 0 {
		t.Errorf("a discount lowers the price executed price.js: %+v", doc.Tests[ids[0]].Covered)
	}

	unit := runWrappedJS(t, root, ".", "unit", "npx jest --selectProjects unit", runner.Level{},
		runner.Selection{Tests: []string{"test/unit/clamp.test.js::clamps above"}})
	if unit.failed {
		t.Fatalf("unit:\n%s", unit.output)
	}
	eqWrap(t, "unit narrowed to clamp.test.js", sortedIDs(unit.results(t, "jest")), []string{"test/unit/clamp.test.js::clamps above",
		"test/unit/clamp.test.js::clamps below", "test/unit/clamp.test.js::keeps inside"})

	// repo-wide coverage (§13.4): collectCoverageFrom lists price.js, which
	// the unit project never loads, at 0%
	unitCov := runWrappedJS(t, root, ".", "unit", "npx jest --selectProjects unit", runner.Level{Coverage: true}, runner.Selection{})
	if unitCov.failed {
		t.Fatalf("unit with coverage:\n%s", unitCov.output)
	}
	cov := unitCov.istanbul(t)
	eqWrap(t, "unit coverage files: price.js too", covKeys(cov), []string{"src/clamp.js", "src/price.js"})
	if f := cov.Files["src/price.js"]; len(f.Lines) == 0 || len(f.Hit) != 0 {
		t.Errorf("price.js never loaded by unit counts at 0%%: %+v", f)
	}
	if f := cov.Files["src/clamp.js"]; len(f.Hit) == 0 {
		t.Errorf("unit runs clamp.js: %+v", f)
	}
}

// --per-test on Jest (babel hook) and Vitest (V8 hook + converter): every
// footprint is a stored case, and the coverage layer and the footprints
// name the same arms.
func TestWrappedPerTestFootprintsShareTheCoverageLayersArms(t *testing.T) {
	requireTools(t, "node", "npx")
	for _, c := range []struct{ fixture, command, pricing string }{
		{"ts-footprints", "npx vitest run", "src/pricing.ts"},
		{"js-footprints", "npx jest", "lib/pricing.js"},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			root := workspaceFixture(t, c.fixture)
			w := runWrappedJS(t, root, ".", "unit", c.command, runner.Level{Coverage: true, PerTest: true}, runner.Selection{})
			if w.failed {
				t.Fatalf("wrapped run failed:\n%s", w.output)
			}
			run := w.results(t, w.inv.Runner.Name)
			cov := w.istanbul(t)
			doc := w.footprints(t)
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
			if got := unitIDsOf(cov.Files[c.pricing].Units); len(got) != 6 || got[0] == "" {
				t.Errorf("pricing arms %v", got)
			}
		})
	}
}

// node --test: its own junit and lcov reporters, line coverage, and a
// selection of one file.
func TestWrappedNodeTestRunsWithJunitAndLcov(t *testing.T) {
	pinNode(t)
	root := discover.Resolve(t.TempDir())
	copyProject(t, filepath.Join("testdata", "node-test"), root)
	w := runWrappedJS(t, root, ".", "unit", "node --test test/calc.test.js", runner.Level{Coverage: true}, runner.Selection{})
	if w.failed {
		t.Fatalf("wrapped run failed:\n%s", w.output)
	}
	ids := []string{"test/calc.test.js::grade::big", "test/calc.test.js::grade::nested::mid $' x", "test/calc.test.js::top"}
	eqWrap(t, "cases", sortedIDs(w.results(t, "node")), ids)
	cov := w.istanbul(t) // the reader of node's lcov
	eqWrap(t, "coverage files", covKeys(cov), []string{"lib/calc.js"})
	if f := cov.Files["lib/calc.js"]; !reflect.DeepEqual(f.Hit, f.Lines) || len(f.Lines) < 5 || cov.Granularity != "line" {
		t.Errorf("lib/calc.js coverage %+v (%s)", f, cov.Granularity)
	}
	// smoke: a selection names the file again, which node runs once
	one := runWrappedJS(t, root, ".", "unit", "node --test", runner.Level{}, runner.Selection{Tests: []string{"test/calc.test.js::top"}})
	if one.failed {
		t.Fatalf("selected:\n%s", one.output)
	}
	eqWrap(t, "selected file", sortedIDs(one.results(t, "node")), ids)
}
