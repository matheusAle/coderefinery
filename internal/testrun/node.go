package testrun

// The JS/TS run pieces of a wrapped user command
// (internal/measure/wrap_javascript.go): coverage flags, how coderefinery's
// own ignore pattern and the per-test hook reach a Jest run, and the
// Vitest per-test hook's generated files.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/react"
)

// NodeCoverage is the coverage part of a Vitest, Jest or Mocha run in dir
// writing Istanbul JSON and lcov into cd: before goes in front of the
// command (c8 around Mocha), args after the runner's arguments. Coverage is
// repo-wide (node_repo.go): Vitest's and c8's flags here, Jest's through
// its config (JestRunIn). hint names a missing coverage plugin ("" =
// none); the args are built either way.
func NodeCoverage(runner, dir, root, cd string) (before, args []string, hint string) {
	switch runner {
	case "vitest":
		vitest := nodeModule(dir, root, "vitest")
		if nodeModule(dir, root, "@vitest/coverage-v8") == "" && nodeModule(dir, root, "@vitest/coverage-istanbul") == "" {
			version := packageVersion(vitest)
			if version == "" {
				version = "latest"
			}
			hint = "install the Vitest coverage provider: npm i -D @vitest/coverage-v8@" + version
		}
		args = append(append([]string{"--coverage"}, vitestReports(cd)...), VitestRepoCoverage(root)...)
		if atLeast(packageVersion(vitest), 3, 2) {
			args = append(args, "--coverage.experimentalAstAwareRemapping=true")
		}
	case "jest":
		args = JestCoverageArgs(cd)
	case "mocha":
		if nodeModule(dir, root, "c8") == "" {
			hint = "install c8: npm i -D c8"
		}
		before = append([]string{"npx", "--no-install", "c8", "--reporter=json", "--reporter=lcov", "--reports-dir=" + cd}, c8RepoCoverage(root)...)
	}
	return before, args, hint
}

// JestCoverageArgs is Jest's coverage writing Istanbul JSON and lcov into cd.
func JestCoverageArgs(cd string) []string {
	return []string{"--coverage", "--coverageReporters=json", "--coverageReporters=lcov", "--coverageDirectory=" + cd}
}

// vitestReports writes Vitest's Istanbul JSON and lcov into cd, also when a
// test fails.
func vitestReports(cd string) []string {
	return []string{"--coverage.reporter=json", "--coverage.reporter=lcov", "--coverage.reportsDirectory=" + cd, "--coverage.reportOnFailure=true"}
}

// vitestIstanbul turns on Vitest's coverage through
// @vitest/coverage-istanbul, whose counters the per-test hook diffs.
var vitestIstanbul = []string{"--coverage.enabled=true", "--coverage.provider=istanbul"}

// VitestIstanbulArgs is Vitest's coverage through @vitest/coverage-istanbul,
// which the per-test hook diffs in the run itself, reported into cd, over
// the repo at root.
func VitestIstanbulArgs(cd, root string) []string {
	return append(append(append([]string(nil), vitestIstanbul...), vitestReports(cd)...), VitestRepoCoverage(root)...)
}

// VitestPerTest is how the per-test hook runs with the Vitest of dir: in the
// run itself with @vitest/coverage-istanbul (v8 false), or with
// coverage-v8 only (Vitest >= 3.2 and its ast-v8-to-istanbul) in a run of
// its own without Vitest's coverage, whose report our takes would starve
// (v8 true). An error names what to install when neither works.
func VitestPerTest(dir, root string) (v8 bool, version string, err error) {
	version = packageVersion(nodeModule(dir, root, "vitest"))
	if nodeModule(dir, root, "@vitest/coverage-istanbul") != "" {
		return false, version, nil
	}
	if v8 := nodeModule(dir, root, "@vitest/coverage-v8"); v8 == "" || !atLeast(version, 3, 2) || nodeModule(v8, root, "ast-v8-to-istanbul") == "" {
		return true, version, fmt.Errorf("Vitest %s has no ast-v8-to-istanbul: npm i -D @vitest/coverage-istanbul@%s", version, version)
	}
	return true, version, nil
}

// VitestHookFiles are the generated setup file (the hook, V8 or Istanbul)
// and the config extending userConfig ("" = none) of a Vitest run with the
// per-test hook, whose V8 takes keep the scripts under root (the repo
// root: design-monorepo §13.6): the config's path and the files to write
// (files.Install).
func VitestHookFiles(files footprint.JSFiles, root, userConfig string, v8 bool) (config string, write map[string]string) {
	setup, config := filepath.Join(files.Dir, "setup.vitest.mjs"), filepath.Join(files.Dir, "vitest.config.mjs")
	return config, map[string]string{setup: files.VitestSetup(root, v8),
		config: react.ExtendVitestConfig("measure --per-test", userConfig, setup)}
}

// JestSetupFile is where the per-test hook's Jest setup file is written.
func JestSetupFile(files footprint.JSFiles) string { return filepath.Join(files.Dir, "setup.jest.cjs") }

// JestUserConfig is the config file Jest loads in dir without --config:
// jest.config.{js,cjs,mjs,json,ts,mts,cts}, else package.json's "jest" key;
// "" when there is none.
func JestUserConfig(dir string) string {
	for _, name := range []string{"jest.config.js", "jest.config.cjs", "jest.config.mjs", "jest.config.json",
		"jest.config.ts", "jest.config.mts", "jest.config.cts"} {
		if discover.IsFile(filepath.Join(dir, name)) {
			return filepath.Join(dir, name)
		}
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		var pkg struct {
			Jest json.RawMessage `json:"jest"`
		}
		if json.Unmarshal(raw, &pkg) == nil && len(pkg.Jest) > 0 {
			return filepath.Join(dir, "package.json")
		}
	}
	return ""
}

// jestOwnIgnore is coderefinery's dir as a Jest path pattern, anchored:
// Jest matches absolute paths, and a mutation worker lives under
// .coderefinery.
const jestOwnIgnore = `<rootDir>/\.coderefinery/`

// JestIgnorePatterns is the first project's resolved testPathIgnorePatterns
// plus .coderefinery (Jest's CLI list replaces the config's). args go to
// `jest --showConfig` (the user's --config).
func JestIgnorePatterns(dir, root string, args ...string) ([]string, error) {
	show, err := react.JestShowConfig(dir, root, args...)
	if err != nil {
		return nil, err
	}
	return jestIgnoreOf(show, dir)
}

// jestIgnoreOf reads JestIgnorePatterns from the output of jest --showConfig.
func jestIgnoreOf(show []byte, dir string) ([]string, error) {
	var sc struct {
		Configs []struct {
			TestPathIgnorePatterns []string `json:"testPathIgnorePatterns"`
		} `json:"configs"`
	}
	if err := json.Unmarshal(show, &sc); err != nil || len(sc.Configs) == 0 {
		return nil, fmt.Errorf("cannot read jest --showConfig in %s", dir)
	}
	return append(sc.Configs[0].TestPathIgnorePatterns, jestOwnIgnore), nil
}

// JestRun is how coderefinery's own ignore pattern and, with a setup file,
// the per-test hook reach a Jest run.
type JestRun struct {
	// Config is a generated config to run with (--config), wrapping the
	// user's; "" when the run gets CLI flags instead.
	Config string
	Args   []string          // CLI flags to add
	Files  map[string]string // generated files to write before the run
}

// JestRunIn is the JestRun of a Jest run in dir whose config is userConfig
// ("" = none; JestUserConfig without the user's --config). A JavaScript or
// JSON config, or none, is wrapped by a generated config (JestWrapperConfig)
// that keeps every project's own ignore patterns (C1) and puts setup (the
// per-test footprint hook) and logs (the console log hook), each when not
// "", in every project's setupFilesAfterEnv. A TypeScript config
// cannot be loaded by the generated one: the flags then come from `jest
// --showConfig` (showArgs: the user's --config), the CLI ignore list from
// the first project, and the hook needs a single project. Either way the
// run's collectCoverageFrom is the repo's source files (§5.3). The
// generated files go to out.
func JestRunIn(dir, root, userConfig, out, setup, logs string, showArgs []string) (JestRun, error) {
	switch filepath.Ext(userConfig) {
	case "", ".js", ".cjs", ".mjs", ".json":
		rootDir := dir
		if userConfig != "" {
			rootDir = filepath.Dir(userConfig)
		}
		config := filepath.Join(out, "jest.config.cjs")
		return JestRun{Config: config, Files: map[string]string{config: JestWrapperConfig(userConfig, rootDir, setup, logs, root)}}, nil
	}
	show, err := react.JestShowConfig(dir, root, showArgs...)
	if err != nil {
		return JestRun{}, err
	}
	ignore, err := jestIgnoreOf(show, dir)
	if err != nil {
		return JestRun{}, err
	}
	var run JestRun
	for _, pat := range ignore {
		run.Args = append(run.Args, "--testPathIgnorePatterns="+pat)
	}
	if dirs := jestRootDirs(show); len(dirs) > 0 {
		run.Args = append(run.Args, jestCoverFromArg(root, dirs))
	}
	if setup == "" && logs == "" {
		return run, nil
	}
	_, after, err := react.JestSetupLists(show)
	switch {
	case err != nil && setup != "":
		return JestRun{}, fmt.Errorf("cannot set up per-test footprints: %v", err)
	case err != nil:
		return run, nil // no log hook: the run's own report is what is read
	}
	// Jest's CLI list replaces setupFilesAfterEnv: the user's entries go back first
	if setup != "" {
		run.Args = append(run.Args, "--coverageProvider=babel")
		after = append(after, setup)
	}
	if logs != "" {
		after = append(after, logs)
	}
	for _, f := range after {
		run.Args = append(run.Args, "--setupFilesAfterEnv", f)
	}
	return run, nil
}

// jestRootDirs are the rootDirs of the projects in `jest --showConfig`.
func jestRootDirs(show []byte) []string {
	var sc struct {
		Configs []struct {
			RootDir string `json:"rootDir"`
		} `json:"configs"`
	}
	_ = json.Unmarshal(show, &sc)
	var dirs []string
	for _, c := range sc.Configs {
		if c.RootDir != "" {
			dirs = append(dirs, c.RootDir)
		}
	}
	return dirs
}

// ConfigFlag is the value of a --config/-c flag in argv and the index of
// the word holding it (-1 when absent); the forms are `--config X`,
// `--config=X`, `-c X` and `-c=X`.
func ConfigFlag(argv []string) (value string, at int) {
	for i, a := range argv {
		if v, ok := strings.CutPrefix(a, "--config="); ok {
			return v, i
		}
		if v, ok := strings.CutPrefix(a, "-c="); ok {
			return v, i
		}
		if (a == "--config" || a == "-c") && i+1 < len(argv) {
			return argv[i+1], i + 1
		}
	}
	return "", -1
}
