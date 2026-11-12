package testrun

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/testutil"
)

// nodeModuleProject is a JS project with these files (node_modules
// packages as "<name>": version).
func nodeModuleProject(t *testing.T, script string, packages map[string]string, extra map[string]string) (string, module) {
	root := discover.Resolve(t.TempDir())
	write(t, filepath.Join(root, "package.json"), `{"scripts":{"test":"`+script+`"}}`, 0o666)
	for name, version := range packages {
		write(t, filepath.Join(root, "node_modules", name, "package.json"), `{"version":"`+version+`"}`, 0o666)
	}
	for name, text := range extra {
		write(t, filepath.Join(root, name), text, 0o755)
	}
	src := write(t, filepath.Join(root, "src", "a.ts"), "export const a = 1;\n", 0o666)
	return root, module{language: "typescript", dir: root, files: []string{src}}
}

// A JavaScript config, or none, is wrapped by a generated config that puts
// the hook last in every project's setupFilesAfterEnv (no jest --showConfig).
func TestJestFootprintsPutTheHookInTheGeneratedConfig(t *testing.T) {
	root, m := nodeModuleProject(t, "jest --ci", map[string]string{"jest": "30.2.0", "jest-junit": "16.0.0"},
		map[string]string{"node_modules/.bin/jest": "#!/bin/sh\nexit 1\n"})
	p := preparedPlan(t, root, m, Options{Footprints: true})
	setup := filepath.Join(p.out, "footprints", "setup.jest.cjs")
	config := filepath.Join(p.out, "jest.config.cjs")
	if p.hint != "" || p.footprints == nil || len(p.steps) != 1 {
		t.Fatalf("plan: hint %q, %d steps", p.hint, len(p.steps))
	}
	argv := strings.Join(p.steps[0].argv, " ")
	if !strings.HasPrefix(argv, "npm test -- --ci --reporters=default --reporters=jest-junit --coverage ") ||
		!strings.HasSuffix(argv, " --config="+config) || strings.Contains(argv, "setupFilesAfterEnv") {
		t.Errorf("jest argv: %s", argv)
	}
	generated := testutil.ReadFile(t, config)
	for _, want := range []string{"const USER = \"\";", "const SETUP = " + strconv.Quote(setup) + ";", `coverageProvider: "babel"`} {
		if !strings.Contains(generated, want) {
			t.Errorf("generated config lacks %q", want)
		}
	}
	if !discover.IsFile(setup) || !discover.IsFile(filepath.Join(p.out, "footprints", "v8_convert.mjs")) || discover.Exists(filepath.Join(root, "jest.config.js")) {
		t.Error("the hook is written under .coderefinery/work, the project is untouched")
	}
	// smoke: without the flag the config wraps the user's without a hook
	plain := preparedPlan(t, root, m, Options{})
	if plain.footprints != nil || !strings.Contains(testutil.ReadFile(t, config), "const SETUP = \"\";") {
		t.Errorf("plain plan changed: %v", plain.steps[0].argv)
	}
}

// A TypeScript config cannot be loaded by the generated one: the hook goes
// on the command line after the user's setup files, read from --showConfig.
func TestJestFootprintsWithATypeScriptConfigAddTheHookAfterTheUsersSetupFiles(t *testing.T) {
	show := `#!/bin/sh
echo '{"configs":[{"setupFiles":["/u/env.js"],"setupFilesAfterEnv":["/u/after.js"],"testPathIgnorePatterns":["/node_modules/"]}]}'
`
	root, m := nodeModuleProject(t, "jest --ci", map[string]string{"jest": "30.2.0", "jest-junit": "16.0.0"},
		map[string]string{"node_modules/.bin/jest": show, "jest.config.ts": "export default {};\n"})
	p := preparedPlan(t, root, m, Options{Footprints: true})
	setup := filepath.Join(p.out, "footprints", "setup.jest.cjs")
	if p.hint != "" || p.footprints == nil || len(p.steps) != 1 {
		t.Fatalf("plan: hint %q, %d steps", p.hint, len(p.steps))
	}
	argv := strings.Join(p.steps[0].argv, " ")
	if !strings.HasPrefix(argv, "npm test -- --ci --reporters=default --reporters=jest-junit --coverage ") ||
		!strings.HasSuffix(argv, ` --testPathIgnorePatterns=/node_modules/ --testPathIgnorePatterns=<rootDir>/\.coderefinery/`+
			" --coverageProvider=babel --setupFilesAfterEnv /u/after.js --setupFilesAfterEnv "+setup) {
		t.Errorf("jest argv: %s", argv)
	}
	if discover.Exists(filepath.Join(p.out, "jest.config.cjs")) {
		t.Error("a TypeScript config got a generated config")
	}
	// smoke: without the flag only the ignore list is added
	plain := preparedPlan(t, root, m, Options{})
	if plain.footprints != nil || strings.Contains(strings.Join(plain.steps[0].argv, " "), "setupFilesAfterEnv") {
		t.Errorf("plain plan changed: %v", plain.steps[0].argv)
	}
}

func TestJestFootprintsWithATypeScriptConfigNeedOneJestProject(t *testing.T) {
	root, m := nodeModuleProject(t, "jest", map[string]string{"jest": "30.2.0", "jest-junit": "16.0.0"},
		map[string]string{"node_modules/.bin/jest": "#!/bin/sh\necho '{\"configs\":[{},{}]}'\n", "jest.config.ts": "export default {};\n"})
	if p := preparedPlan(t, root, m, Options{Footprints: true}); p.hint != "cannot set up per-test footprints: Jest projects (2 configs) are not supported" {
		t.Errorf("hint %q", p.hint)
	}
}

func TestVitestWithCoverageV8RunsTheHookInASecondRunAndConverts(t *testing.T) {
	root, m := nodeModuleProject(t, "vitest run", map[string]string{"vitest": "3.2.7", "@vitest/coverage-v8": "3.2.7", "ast-v8-to-istanbul": "0.3.12"},
		map[string]string{"vitest.config.ts": "export default {};\n"})
	p := preparedPlan(t, root, m, Options{Footprints: true})
	if p.hint != "" || p.footprints == nil || len(p.steps) != 3 {
		t.Fatalf("plan: hint %q, %d steps", p.hint, len(p.steps))
	}
	files := footprint.NewJSFiles(p.out)
	config := filepath.Join(files.Dir, "vitest.config.mjs")
	main, hook, convert := p.steps[0], p.steps[1], p.steps[2]
	if !strings.Contains(strings.Join(main.argv, " "), "--coverage.experimentalAstAwareRemapping=true") || main.optional {
		t.Errorf("the normal run stays: %v", main.argv)
	}
	if got := strings.Join(hook.argv, " "); got != "npx --no-install vitest run --config "+config+" --root "+root+" --coverage.enabled=false --reporter=dot" || !hook.optional {
		t.Errorf("hook run: %s", got)
	}
	if got := strings.Join(convert.argv, " "); got != "node "+files.Converter()+" "+root+" "+files.Raw+" "+files.Converted || !convert.optional {
		t.Errorf("convert: %s", got)
	}
	generated := testutil.ReadFile(t, config)
	if !strings.Contains(generated, `import base from "`+filepath.Join(root, "vitest.config.ts")+`";`) || !strings.HasPrefix(generated, "// Generated by coderefinery measure --per-test.") {
		t.Errorf("config:\n%s", generated)
	}
	if setup := testutil.ReadFile(t, filepath.Join(files.Dir, "setup.vitest.mjs")); !strings.Contains(setup, "Profiler.takePreciseCoverage") {
		t.Error("the V8 hook")
	}
}

func TestVitestWithCoverageIstanbulHooksTheRunItself(t *testing.T) {
	root, m := nodeModuleProject(t, "vitest run", map[string]string{"vitest": "3.2.7", "@vitest/coverage-istanbul": "3.2.7"}, nil)
	p := preparedPlan(t, root, m, Options{Footprints: true})
	if p.hint != "" || p.footprints == nil || len(p.steps) != 1 {
		t.Fatalf("plan: hint %q, %d steps", p.hint, len(p.steps))
	}
	config := filepath.Join(p.out, "footprints", "vitest.config.mjs")
	argv := strings.Join(p.steps[0].argv, " ")
	if !strings.HasPrefix(argv, "npx --no-install vitest run --config "+config+" --root "+root+" --reporter=default --reporter=junit --outputFile.junit="+p.results) ||
		!strings.HasSuffix(argv, " --coverage.enabled=true --coverage.provider=istanbul --coverage.reporter=json --coverage.reporter=lcov --coverage.reportsDirectory="+p.covDir()+" --coverage.reportOnFailure=true") {
		t.Errorf("istanbul argv: %s", argv)
	}
	if !strings.Contains(testutil.ReadFile(t, filepath.Join(p.out, "footprints", "setup.vitest.mjs")), `var KEY = "__VITEST_COVERAGE__";`) {
		t.Error("the Istanbul hook")
	}
}

func TestOldVitestWithoutIstanbulGetsAnInstallHint(t *testing.T) {
	root, m := nodeModuleProject(t, "vitest run", map[string]string{"vitest": "3.1.0", "@vitest/coverage-v8": "3.1.0"}, nil)
	p := preparedPlan(t, root, m, Options{Footprints: true})
	if p.hint != "cannot set up per-test footprints: Vitest 3.1.0 has no ast-v8-to-istanbul: npm i -D @vitest/coverage-istanbul@3.1.0" {
		t.Errorf("hint %q", p.hint)
	}
}
