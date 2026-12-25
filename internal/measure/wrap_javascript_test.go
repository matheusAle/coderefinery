package measure

// The wrapping of the JS runners (wrap_javascript.go): the user's argv in, the
// exact wrapped argv and env out, per level and with a selection.

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testrun"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// jsProject is a temp repo with a JS project at rel whose node_modules (at
// the repo root) holds these packages (name -> version), plus files.
func jsProject(t *testing.T, rel string, packages, files map[string]string) (root, dir string) {
	t.Helper()
	root = discover.Resolve(t.TempDir())
	dir = filepath.Join(root, filepath.FromSlash(rel))
	testutil.WriteFile(t, filepath.Join(dir, "package.json"), `{"name":"p"}`)
	for name, version := range packages {
		testutil.WriteFile(t, filepath.Join(root, "node_modules", name, "package.json"), `{"version":"`+version+`"}`)
	}
	for name, text := range files {
		testutil.WriteFile(t, filepath.Join(root, filepath.FromSlash(name)), text)
	}
	return root, dir
}

// call is the Invocation of command run from dir, writing under the
// call's raw dir the way P2 lays it out.
func call(t *testing.T, root, dir, command string) runner.Invocation {
	t.Helper()
	argv := strings.Fields(command)
	r, ok := runner.Recognise(argv)
	if !ok {
		t.Fatalf("%q is not recognised", command)
	}
	raw := filepath.Join(root, ".coderefinery", "work", "raw", "p", "unit")
	return runner.Invocation{Runner: r, Argv: argv, Root: root, Dir: dir,
		Results: filepath.Join(raw, "results.xml"), CoverageDir: filepath.Join(raw, "coverage")}
}

func words(s string) []string { return strings.Fields(s) }

// built is inv's family plan (no generic Check), its hint failing the test.
func built(t *testing.T, inv runner.Invocation, level runner.Level, sel runner.Selection) *Plan {
	t.Helper()
	p := buildFamily(inv, level, sel)
	if p.Hint != "" {
		t.Fatalf("hint: %s", p.Hint)
	}
	return p
}

// prepared is inv's family plan with its Prepare run (the generated files
// written).
func prepared(t *testing.T, inv runner.Invocation, level runner.Level, sel runner.Selection) *Plan {
	t.Helper()
	p := built(t, inv, level, sel)
	if err := p.Prepare(); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	return p
}

var vitestPackages = map[string]string{"vitest": "3.2.7", "@vitest/coverage-v8": "3.2.7", "ast-v8-to-istanbul": "0.3.12"}

func TestWrappedVitestAppendsAfterTheUsersArguments(t *testing.T) {
	root, dir := jsProject(t, "apps/web", vitestPackages, map[string]string{"apps/web/vitest.config.js": "export default {};\n"})
	sel := runner.Selection{Tests: []string{"apps/web/test/price.test.js::price::x", "apps/web/test/price.test.js::price::y", "apps/web/test/render.dom.test.js::r"}}
	for _, c := range []struct {
		name, command string
		level         runner.Level
		sel           runner.Selection
		want          string
	}{
		{"results only, behind pnpm exec", "pnpm exec vitest run --project dom", runner.Level{}, runner.Selection{},
			"pnpm exec vitest run --project dom --reporter=default --reporter=junit --outputFile.junit=$R --exclude=.coderefinery/**"},
		{"coverage, behind npx", "npx vitest run --project unit", runner.Level{Coverage: true}, runner.Selection{},
			"npx vitest run --project unit --reporter=default --reporter=junit --outputFile.junit=$R --exclude=.coderefinery/** " +
				"--coverage --coverage.reporter=json --coverage.reporter=lcov --coverage.reportsDirectory=$C --coverage.reportOnFailure=true " +
				"$V --coverage.experimentalAstAwareRemapping=true"},
		{"a selection: the files as filters after the user's own", "bunx vitest run test/", runner.Level{}, sel,
			"bunx vitest run test/ test/price.test.js test/render.dom.test.js --reporter=default --reporter=junit --outputFile.junit=$R --exclude=.coderefinery/**"},
		{"per-test with coverage (coverage-v8): no hook in the coverage run", "yarn vitest run", runner.Level{Coverage: true, PerTest: true}, runner.Selection{},
			"yarn vitest run --reporter=default --reporter=junit --outputFile.junit=$R --exclude=.coderefinery/** " +
				"--coverage --coverage.reporter=json --coverage.reporter=lcov --coverage.reportsDirectory=$C --coverage.reportOnFailure=true " +
				"$V --coverage.experimentalAstAwareRemapping=true"},
	} {
		t.Run(c.name, func(t *testing.T) {
			inv := call(t, root, dir, c.command)
			argv, env := wrapStep(t, inv, c.level, c.sel)
			generated := filepath.Join(jsWork(inv), "footprints", "vitest.config.mjs")
			want := strings.NewReplacer("$R", inv.Results, "$C", inv.CoverageDir, "$G", generated,
				"$V", strings.Join(testrun.VitestRepoCoverage(root), " ")).Replace(c.want)
			eqWrap(t, "argv", argv, words(want))
			eqWrap(t, "env", env, []string{"CI=true"})
		})
	}
	// per-test on coverage-v8: the hook through the generated config in a run
	// of its own (no JUnit, no Vitest coverage), then the converter
	inv := call(t, root, dir, "pnpm vitest run --project dom")
	p := built(t, inv, runner.Level{Coverage: true, PerTest: true}, runner.Selection{})
	files := JSPerTestFiles(inv)
	generated := filepath.Join(files.Dir, "vitest.config.mjs")
	eqWrap(t, "three steps", len(p.Steps), 3)
	eqWrap(t, "the hook's run", p.Steps[1].Argv, words("pnpm vitest run --project dom --exclude=.coderefinery/** --config "+generated+
		" --coverage.enabled=false --reporter=dot"))
	eqWrap(t, "the hook's run is optional, its env CI=true", []any{p.Steps[1].Optional, p.Steps[1].Env}, []any{true, []string{"CI=true"}})
	eqWrap(t, "the converter", p.Steps[2].Argv, []string{"node", files.Converter(), dir, files.Raw, files.Converted})
	// the user's --config value is replaced by the config wrapping it
	p = built(t, call(t, root, dir, "vitest run -c vitest.config.js --project unit"), runner.Level{Coverage: true, PerTest: true}, runner.Selection{})
	eqWrap(t, "the user's -c in the hook's run", p.Steps[1].Argv, words("vitest run -c "+generated+" --project unit --exclude=.coderefinery/** "+
		"--coverage.enabled=false --reporter=dot"))
	if _, err := os.Stat(generated); !os.IsNotExist(err) {
		t.Fatalf("the generated config before Prepare: %v", err)
	}
	// the generated config imports the user's and reaches every inline project (B1)
	inv = call(t, root, dir, "npx vitest run --project dom")
	prepared(t, inv, runner.Level{Coverage: true, PerTest: true}, runner.Selection{})
	config := testutil.ReadFile(t, filepath.Join(JSPerTestFiles(inv).Dir, "vitest.config.mjs"))
	for _, want := range []string{`import base from "` + filepath.Join(dir, "vitest.config.js") + `";`,
		`const SETUP = "` + filepath.Join(JSPerTestFiles(inv).Dir, "setup.vitest.mjs") + `";`,
		`for (const key of ["projects", "workspace"])`, `entry.extends !== true ? first(entry) : entry`} {
		if !strings.Contains(config, want) {
			t.Errorf("generated config lacks %q:\n%s", want, config)
		}
	}
	setup := testutil.ReadFile(t, filepath.Join(JSPerTestFiles(inv).Dir, "setup.vitest.mjs"))
	if !strings.Contains(setup, `var ROOT = "`+root+`";`) || !strings.Contains(setup, "takePreciseCoverage") {
		t.Errorf("the V8 hook keeps the scripts of the whole repo (§13.6), not only the project dir's:\n%.400s", setup)
	}
	// smoke: an assignment before the command becomes environment ahead of the family's
	inv = call(t, root, dir, "CI=1 npx vitest run")
	argv, env := wrapStep(t, inv, runner.Level{}, runner.Selection{})
	eqWrap(t, "argv without the assignment", argv[:3], []string{"npx", "vitest", "run"})
	eqWrap(t, "env", env, []string{"CI=1", "CI=true"})
}

func TestWrappedVitestWithIstanbulRunsTheHookInTheCoverageRun(t *testing.T) {
	root, dir := jsProject(t, ".", map[string]string{"vitest": "3.2.7", "@vitest/coverage-istanbul": "3.2.7"}, nil)
	inv := call(t, root, dir, "npx vitest run")
	p := prepared(t, inv, runner.Level{Coverage: true, PerTest: true}, runner.Selection{})
	generated := filepath.Join(JSPerTestFiles(inv).Dir, "vitest.config.mjs")
	eqWrap(t, "argv", p.Steps[0].Argv, words("npx vitest run --reporter=default --reporter=junit --outputFile.junit="+inv.Results+" --exclude=.coderefinery/** "+
		"--coverage.enabled=true --coverage.provider=istanbul --coverage.reporter=json --coverage.reporter=lcov "+
		"--coverage.reportsDirectory="+inv.CoverageDir+" --coverage.reportOnFailure=true "+strings.Join(testrun.VitestRepoCoverage(root), " ")+" --config "+generated))
	eqWrap(t, "istanbul: the hook is in the coverage run, one step", len(p.Steps), 1)
	if config := testutil.ReadFile(t, generated); !strings.Contains(config, "const base = {};") {
		t.Errorf("no user config: an empty base\n%s", config)
	}
}

// A Vitest before 3.2 on coverage-v8 has no ast-v8-to-istanbul for the
// per-test hook: the run keeps its level 0 data and footprints are a
// Missing layer naming what to install.
func TestOldVitestOnCoverageV8MissesFootprintsWithAnInstallHint(t *testing.T) {
	root, dir := jsProject(t, ".", map[string]string{"vitest": "3.1.0", "@vitest/coverage-v8": "3.1.0"}, nil)
	p := familyPlan(call(t, root, dir, "npx vitest run"), runner.Level{Coverage: true, PerTest: true}, runner.Selection{})
	eqWrap(t, "hint", p.Hint, "")
	eqWrap(t, "missing", p.Missing, map[store.Layer]string{store.Footprints: "cannot set up per-test footprints: " +
		"Vitest 3.1.0 has no ast-v8-to-istanbul: npm i -D @vitest/coverage-istanbul@3.1.0 (level 0 data only)"})
	eqWrap(t, "smoke: the coverage run stays, alone", len(p.Steps), 1)
}

var jestPackages = map[string]string{"jest": "30.2.0", "jest-junit": "16.0.0"}

func TestWrappedJestAppendsAfterTheUsersArguments(t *testing.T) {
	root, dir := jsProject(t, "web", jestPackages, map[string]string{"web/jest.config.js": "module.exports = {};\n", "web/jest.ci.config.js": "module.exports = {};\n"})
	sel := runner.Selection{Tests: []string{"web/__tests__/a.test.js::s::x", "web/test/b.spec.ts::z"}}
	for _, c := range []struct {
		name, command string
		level         runner.Level
		sel           runner.Selection
		want          string
	}{
		{"results only, behind yarn: an array option ends with --ci", "yarn jest --selectProjects unit", runner.Level{}, runner.Selection{},
			"yarn jest --selectProjects unit --ci --reporters=default --reporters=$W --config $G"},
		{"coverage, behind npx", "npx jest", runner.Level{Coverage: true}, runner.Selection{},
			"npx jest --ci --reporters=default --reporters=$W --coverage --coverageReporters=json --coverageReporters=lcov --coverageDirectory=$C --config $G"},
		{"a selection: path regexps right after --ci", "pnpm exec jest --selectProjects unit integration", runner.Level{}, sel,
			`pnpm exec jest --selectProjects unit integration --ci __tests__/a\.test\.js test/b\.spec\.ts --reporters=default --reporters=$W --config $G`},
		{"per-test: coverage for the babel counters, the hook in the config", "bunx jest", runner.Level{Coverage: true, PerTest: true}, runner.Selection{},
			"bunx jest --ci --reporters=default --reporters=$W --coverage --coverageReporters=json --coverageReporters=lcov --coverageDirectory=$C --config $G"},
		{"the user's --config value is replaced by the config wrapping it", "npx jest --config=jest.ci.config.js -i", runner.Level{}, runner.Selection{},
			"npx jest --config=$G -i --ci --reporters=default --reporters=$W"},
	} {
		t.Run(c.name, func(t *testing.T) {
			inv := call(t, root, dir, c.command)
			p := prepared(t, inv, c.level, c.sel)
			argv, env := p.Steps[0].Argv, p.Steps[0].Env
			wrapper, generated := filepath.Join(jsWork(inv), "jest-junit-reporter.cjs"), filepath.Join(jsWork(inv), "jest.config.cjs")
			want := strings.NewReplacer("$R", inv.Results, "$C", inv.CoverageDir, "$W", wrapper, "$G", generated).Replace(c.want)
			eqWrap(t, "argv", argv, words(want))
			eqWrap(t, "env", env, []string{"CI=true", "JEST_JUNIT_OUTPUT_FILE=" + inv.Results, "JEST_JUNIT_ADD_FILE_ATTRIBUTE=true",
				"JEST_JUNIT_CLASSNAME={classname}", "JEST_JUNIT_TITLE={title}", "JEST_JUNIT_ANCESTOR_SEPARATOR= › ",
				"JEST_JUNIT_REPORT_TEST_SUITE_ERRORS=true"})
			if !discover.IsFile(wrapper) || !strings.Contains(testutil.ReadFile(t, wrapper), filepath.Join(root, "node_modules", "jest-junit")) {
				t.Error("the jest-junit wrapper is written beside the results, around the project's jest-junit")
			}
		})
	}
	inv := call(t, root, dir, "npx jest --config=jest.ci.config.js")
	prepared(t, inv, runner.Level{Coverage: true, PerTest: true}, runner.Selection{})
	config := testutil.ReadFile(t, filepath.Join(jsWork(inv), "jest.config.cjs"))
	setup := filepath.Join(JSPerTestFiles(inv).Dir, "setup.jest.cjs")
	for _, want := range []string{`const USER = "` + filepath.Join(dir, "jest.ci.config.js") + `";`, `const ROOT = "` + dir + `";`,
		`const SETUP = "` + setup + `";`, `coverageProvider: "babel"`} {
		if !strings.Contains(config, want) {
			t.Errorf("generated config lacks %q:\n%s", want, config)
		}
	}
	if !discover.IsFile(setup) {
		t.Error("the hook's setup file is written")
	}
}

// A TypeScript config cannot be loaded by the generated one: CLI flags from
// jest --showConfig of the user's config instead.
func TestWrappedJestWithATypeScriptConfigGetsCLIFlags(t *testing.T) {
	show := "#!/bin/sh\necho \"$@\" > \"$(dirname \"$0\")/args\"\n" +
		`echo '{"configs":[{"rootDir":"'"$PWD"'","setupFilesAfterEnv":["/u/after.js"],"testPathIgnorePatterns":["/node_modules/","/slow/"]}]}'` + "\n"
	root, dir := jsProject(t, ".", jestPackages, map[string]string{"node_modules/.bin/jest": show, "jest.unit.config.ts": "export default {};\n"})
	if err := os.Chmod(filepath.Join(root, "node_modules", ".bin", "jest"), 0o755); err != nil {
		t.Fatal(err)
	}
	inv := call(t, root, dir, "npx jest -c jest.unit.config.ts")
	argv, _ := wrapStep(t, inv, runner.Level{Coverage: true, PerTest: true}, runner.Selection{})
	// the project's rootDir is the repo root: one level of the repo's source globs
	if !strings.HasPrefix(argv[len(argv)-6], `--collectCoverageFrom=["**/*.{cjs,cts,js,jsx,mjs,mts,ts,tsx}","!**/venv/**",`) {
		t.Errorf("the repo's sources as one JSON array: %s", argv[len(argv)-6])
	}
	coverFromFlag := argv[len(argv)-6]
	setup := filepath.Join(JSPerTestFiles(inv).Dir, "setup.jest.cjs")
	eqWrap(t, "argv", argv, words("npx jest -c jest.unit.config.ts --ci --reporters=default --reporters="+filepath.Join(jsWork(inv), "jest-junit-reporter.cjs")+
		" --coverage --coverageReporters=json --coverageReporters=lcov --coverageDirectory="+inv.CoverageDir+
		` --testPathIgnorePatterns=/node_modules/ --testPathIgnorePatterns=/slow/ --testPathIgnorePatterns=<rootDir>/\.coderefinery/ `+
		coverFromFlag+" --coverageProvider=babel --setupFilesAfterEnv /u/after.js --setupFilesAfterEnv "+setup))
	if got := strings.TrimSpace(testutil.ReadFile(t, filepath.Join(root, "node_modules", ".bin", "args"))); got != "--config "+filepath.Join(dir, "jest.unit.config.ts")+" --showConfig" {
		t.Errorf("showConfig read the user's config: %q", got)
	}
}

func TestWrappedMochaRunsUnderC8AndWhole(t *testing.T) {
	root, dir := jsProject(t, ".", map[string]string{"mocha": "11.0.0", "mocha-junit-reporter": "2.2.1", "c8": "10.1.3"}, nil)
	inv := call(t, root, dir, "npx mocha test/ --timeout 5000")
	reporter := "--reporter mocha-junit-reporter --reporter-options mochaFile=" + inv.Results + ",useFullSuiteTitle=true,suiteTitleSeparatedBy=›,includePending=true"
	argv, env := wrapStep(t, inv, runner.Level{}, runner.Selection{Tests: []string{"test/a.spec.js::x"}})
	eqWrap(t, "results only; a selection runs it whole", argv, words("npx mocha test/ --timeout 5000 "+reporter+" --ignore=.coderefinery/**"))
	eqWrap(t, "env", env, []string(nil))
	argv, _ = wrapStep(t, inv, runner.Level{Coverage: true, PerTest: true}, runner.Selection{})
	eqWrap(t, "coverage: c8 around the command; per-test adds nothing", argv,
		words("npx --no-install c8 --reporter=json --reporter=lcov --reports-dir="+inv.CoverageDir+" --all --allowExternal --src="+root+
			" --include="+root+"/**/*.{cjs,cts,js,jsx,mjs,mts,ts,tsx} --exclude=**/node_modules/** "+strings.Join(repoExcludes(root), " ")+
			" npx mocha test/ --timeout 5000 "+reporter+" --ignore=.coderefinery/**"))
}

func TestWrappedNodeTestPutsItsOptionsAfterNode(t *testing.T) {
	root, dir := jsProject(t, "api", nil, nil)
	inv := call(t, root, dir, "node --experimental-strip-types --test test/")
	junit := "--test-reporter=junit --test-reporter-destination=" + inv.Results + " --test-reporter=spec --test-reporter-destination=stderr"
	argv, env := wrapStep(t, inv, runner.Level{}, runner.Selection{})
	eqWrap(t, "results only", argv, words("node "+junit+" --experimental-strip-types --test test/"))
	eqWrap(t, "env", env, []string(nil))
	p := built(t, inv, runner.Level{Coverage: true, PerTest: true}, runner.Selection{Tests: []string{"api/test/a.test.js::x", "api/test/b.test.js::y"}})
	eqWrap(t, "coverage of the repo's files through lcov, the selected files last", p.Steps[0].Argv, words("node "+junit+
		" --experimental-test-coverage --test-reporter=lcov --test-reporter-destination="+filepath.Join(inv.CoverageDir, "lcov.info")+
		" --test-coverage-include="+root+"/**/*.{cjs,cts,js,jsx,mjs,mts,ts,tsx} "+strings.Join(prefixed("--test-coverage-exclude=", repoExcludes(root)), " ")+
		" --experimental-strip-types --test test/ test/a.test.js test/b.test.js"))
	if discover.IsDir(inv.CoverageDir) {
		t.Error("the plan made the lcov reporter's dir before Prepare")
	}
	if err := p.Prepare(); err != nil || !discover.IsDir(inv.CoverageDir) {
		t.Errorf("node does not make the lcov reporter's dir: Prepare does (%v)", err)
	}
	// smoke: behind an assignment
	inv = call(t, root, dir, "NODE_ENV=test node --test")
	argv, env = wrapStep(t, inv, runner.Level{}, runner.Selection{})
	eqWrap(t, "behind an assignment", []any{argv, env}, []any{words("node " + junit + " --test"), []string{"NODE_ENV=test"}})
}

// repoExcludes are the repo-wide exclusions anchored at root, as c8's
// flags (testrun's jsRepoGlobs, spelled out: the walk's pruned and test
// dirs, test files, declarations, dotted paths, runner configs).
func repoExcludes(root string) []string {
	var out []string
	for _, g := range []string{"**/venv/**", "**/node_modules/**", "**/vendor/**", "**/target/**", "**/dist/**", "**/build/**",
		"**/out/**", "**/coverage/**", "**/testdata/**", "**/__pycache__/**", "**/test/**", "**/tests/**", "**/spec/**", "**/specs/**",
		"**/__tests__/**"} {
		out = append(out, "--exclude="+root+"/"+g)
	}
	for _, s := range discover.JSTestSuffixes {
		out = append(out, "--exclude="+root+"/**/*"+s)
	}
	for _, g := range []string{"**/*.d.ts", "**/.*", "**/.*/**",
		"**/{ava,babel,build,cypress,eslint,jest,karma,next,nuxt,nyc,playwright,postcss,prettier,rollup,svelte,tailwind,tsup,vite,vitest,webpack}.config.*",
		"**/karma.conf.*"} {
		out = append(out, "--exclude="+root+"/"+g)
	}
	return out
}

// prefixed swaps --exclude= for flag in every word.
func prefixed(flag string, words []string) []string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = flag + strings.TrimPrefix(w, "--exclude=")
	}
	return out
}

func eqWrap[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s\n got %#v\nwant %#v", what, got, want)
	}
}

// Jest only instruments files under its working dir: a call from a project
// dir notes it when other projects have JS/TS source outside it.
func TestJestCallNotesThatItCoversOnlyFilesUnderItsDir(t *testing.T) {
	const note = "jest covers only files under apps/web: run it from the workspace root with --selectProjects to cover other projects"
	files := map[string]string{"jest.config.js": "module.exports = {};\n", "apps/web/jest.config.js": "module.exports = {};\n",
		"apps/web/src/price.js": "exports.p = 1;\n", "packages/core/src/clamp.js": "exports.c = 1;\n", "packages/core/vitest.config.ts": "export default {};\n"}
	root, dir := jsProject(t, "apps/web", jestPackages, files)
	web := prepared(t, call(t, root, dir, "npx jest"), runner.Level{Coverage: true}, runner.Selection{})
	eqWrap(t, "from a project dir with another project's source", web.Note, note)
	eqWrap(t, "results only: no coverage, no note", prepared(t, call(t, root, dir, "npx jest"), runner.Level{}, runner.Selection{}).Note, "")
	eqWrap(t, "from the workspace root", prepared(t, call(t, root, root, "npx jest --selectProjects web"), runner.Level{Coverage: true}, runner.Selection{}).Note, "")
	// only a runner config outside the dir: nothing to reach
	lone, loneDir := jsProject(t, "apps/web", jestPackages, map[string]string{"apps/web/src/price.js": "exports.p = 1;\n", "packages/core/vitest.config.ts": "export default {};\n"})
	eqWrap(t, "no source of another project", prepared(t, call(t, lone, loneDir, "npx jest"), runner.Level{Coverage: true}, runner.Selection{}).Note, "")
}
