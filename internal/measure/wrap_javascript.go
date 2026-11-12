package measure

// The wrapping of a user's Vitest, Jest, Mocha and node --test commands
// (docs/design-monorepo.md §5.2): the user's arguments first and never
// removed, measure's after them (node's options go right after `node`,
// where node reads them), or through a generated config wrapping the
// user's, built from the pieces the default plan uses (plan_typescript.go,
// internal/testrun/node.go and reporters.go). WrapFunc has no setup step
// and no error: the generated files are written here, and a missing plugin
// shows when the runner fails (P2 adds the install hint).

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/react"
	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/testplan"
	"github.com/matheusAle/coderefinery/internal/testrun"
)

func init() {
	runner.Register("vitest", wrapVitest)
	runner.Register("jest", wrapJest)
	runner.Register("mocha", wrapMocha)
	runner.Register("node --test", wrapNodeTest)
}

// jsWork is the dir of a JS call's generated files (the jest-junit wrapper,
// the configs wrapping the user's) and per-test outputs: beside the
// results, outside the coverage dir, which Vitest empties when its run
// starts.
func jsWork(inv runner.Invocation) string { return filepath.Join(filepath.Dir(inv.Results), "js") }

// JSPerTestFiles are the per-test collector's files of a Vitest or Jest
// call: the generated setup and config in Dir, the hooks' pertest-*.json in
// Raw, the V8 converter's output in Converted (footprint.ReadJSRaw,
// footprint.BuildJS read them).
func JSPerTestFiles(inv runner.Invocation) footprint.JSFiles {
	return footprint.JSFilesAt(filepath.Join(jsWork(inv), "footprints"))
}

// footprintRun is true when the per-test footprints of a Vitest call need a
// run of their own, Wrap(Level{PerTest: true}) after the coverage run:
// with coverage-v8 only, the hook's V8 takes would starve Vitest's report
// (design-footprints §8), so a Level{Coverage, PerTest} run carries no
// hook. The footprint run's V8 takes are converted by JSPerTestFiles'
// Converter (node <converter> <dir> <Raw> <Converted>).
func footprintRun(inv runner.Invocation) bool {
	if inv.Runner.Name != "vitest" {
		return false
	}
	v8, _, err := testrun.VitestPerTest(inv.Dir, inv.Root)
	return v8 && err == nil
}

// selectedFiles is the selection's test files relative to the call's dir
// (testplan.NodeTestFiles: Jest gets path regexps, Mocha nothing).
func selectedFiles(name string, inv runner.Invocation, sel runner.Selection) []string {
	return testplan.NodeTestFiles(name, testrun.ModuleRel(inv.Root, inv.Dir), sel.Tests)
}

// wrapVitest appends the selected test files (Vitest filters), the JUnit
// reporter, the exclusion of coderefinery's dir and, with coverage, the
// default plan's coverage flags into inv.CoverageDir. With PerTest the hook
// goes into every project's setupFiles through a generated config wrapping
// the user's (B1): the user's --config value is replaced by it, or
// --config is added. With @vitest/coverage-istanbul the hook diffs its
// counters in this run; with coverage-v8 only it runs without Vitest's
// coverage, so a coverage run carries no hook (footprintRun).
func wrapVitest(inv runner.Invocation, level runner.Level, sel runner.Selection) (argv, env []string) {
	argv = append(append([]string(nil), inv.Argv...), selectedFiles("vitest", inv, sel)...)
	argv = append(append(argv, testrun.VitestReporter(inv.Results)...), "--exclude="+jsIgnore)
	perTest, v8 := level.PerTest, false
	if perTest {
		var err error
		if v8, _, err = testrun.VitestPerTest(inv.Dir, inv.Root); err != nil {
			perTest = false // no collector: the run goes on without footprints
		}
	}
	switch {
	case perTest && !v8:
		argv = append(argv, testrun.VitestIstanbulArgs(inv.CoverageDir)...)
	case level.Coverage:
		_, cov, _ := testrun.NodeCoverage("vitest", inv.Dir, inv.Root, inv.CoverageDir)
		argv = append(argv, cov...)
	}
	if perTest && (!v8 || !level.Coverage) {
		files := JSPerTestFiles(inv)
		user, at := testrun.ConfigFlag(inv.Argv)
		if user == "" {
			user = react.VitestConfigFile(inv.Dir)
		}
		config, write := testrun.VitestHookFiles(files, inv.Dir, absIn(inv.Dir, user), v8)
		removeStale(files)
		_ = files.Install(write)
		argv = withConfig(argv, at, config)
		if v8 {
			argv = append(argv, "--coverage.enabled=false")
		}
	}
	return argv, []string{"CI=true"}
}

// wrapJest appends --ci (a boolean: it ends an array option the user's
// argv may end with, which would swallow the files), the selected test
// files (path regexps), the jest-junit reporter through the wrapper of the
// default plan, and with coverage (or PerTest, whose hook reads the babel
// counters) the coverage flags into inv.CoverageDir. coderefinery's dir is
// ignored, and with PerTest the hook added, through a generated config
// wrapping the user's that keeps every project's own patterns (C1,
// testrun.JestRunIn): the user's --config value is replaced by it, or
// --config is added; a TypeScript config gets CLI flags instead.
func wrapJest(inv runner.Invocation, level runner.Level, sel runner.Selection) (argv, env []string) {
	work := jsWork(inv)
	wrapper := filepath.Join(work, "jest-junit-reporter.cjs")
	_ = writeJestWrapper(wrapper, testrun.NodeModule(inv.Dir, inv.Root, "jest-junit"))
	reporter, env := testrun.JestReporter(inv.Results) // --ci, then the reporters
	argv = append(append(append([]string(nil), inv.Argv...), reporter[0]), selectedFiles("jest", inv, sel)...)
	argv = append(argv, jestReporterArgs(reporter[1:], wrapper)...)
	if level.Coverage || level.PerTest {
		argv = append(argv, testrun.JestCoverageArgs(inv.CoverageDir)...)
	}
	setup := ""
	if level.PerTest {
		files := JSPerTestFiles(inv)
		setup = testrun.JestSetupFile(files)
		removeStale(files)
		_ = files.Install(map[string]string{setup: files.JestSetup()})
	}
	user, at := testrun.ConfigFlag(inv.Argv)
	var show []string
	if user != "" {
		user = absIn(inv.Dir, user)
		show = []string{"--config", user}
	} else {
		user = testrun.JestUserConfig(inv.Dir)
	}
	if jr, err := testrun.JestRunIn(inv.Dir, inv.Root, user, work, setup, show); err == nil {
		_ = react.WriteGenerated(jr.Files)
		if jr.Config != "" {
			argv = withConfig(argv, at, jr.Config)
		}
		argv = append(argv, jr.Args...)
	}
	return argv, append([]string{"CI=true"}, env...)
}

// wrapMocha appends mocha-junit-reporter and the exclusion of
// coderefinery's dir, and with coverage runs the command under c8 writing
// into inv.CoverageDir. Mocha has no per-test collector, and adds files to
// its configured spec instead of narrowing it, so a selection runs it whole.
func wrapMocha(inv runner.Invocation, level runner.Level, _ runner.Selection) (argv, env []string) {
	argv = append(append(append([]string(nil), inv.Argv...), testrun.MochaReporter(inv.Results)...), "--ignore="+jsIgnore)
	if level.Coverage {
		before, _, _ := testrun.NodeCoverage("mocha", inv.Dir, inv.Root, inv.CoverageDir)
		argv = append(before, argv...)
	}
	return argv, nil
}

// wrapNodeTest puts node's reporter options right after `node` (node reads
// its options before the first file): the junit reporter and, with
// coverage, V8 coverage through the lcov reporter into
// inv.CoverageDir/lcov.info; the selected test files go last. node:test
// has no per-test collector.
func wrapNodeTest(inv runner.Invocation, level runner.Level, sel runner.Selection) (argv, env []string) {
	_ = os.MkdirAll(filepath.Dir(inv.Results), 0o777) // node does not make the reporter's dir
	lcov := ""
	if level.Coverage {
		lcov = filepath.Join(inv.CoverageDir, "lcov.info")
		_ = os.MkdirAll(inv.CoverageDir, 0o777)
	}
	at := 0
	for i, a := range inv.Argv {
		if filepath.Base(a) == "node" {
			at = i
			break
		}
	}
	argv = append(append([]string(nil), inv.Argv[:at+1]...), nodeTestArgs(inv.Results, lcov)...)
	argv = append(append(argv, inv.Argv[at+1:]...), selectedFiles("node --test", inv, sel)...)
	return argv, nil
}

// withConfig points a --config at config: the user's value (at, from
// testrun.ConfigFlag) is replaced, the flag kept as typed; at < 0 adds it.
func withConfig(argv []string, at int, config string) []string {
	if at < 0 {
		return append(argv, "--config", config)
	}
	out := append([]string(nil), argv...)
	if flag, _, ok := strings.Cut(out[at], "="); ok && strings.HasPrefix(flag, "-") {
		out[at] = flag + "=" + config
	} else {
		out[at] = config
	}
	return out
}

// absIn is path made absolute against dir ("" stays "").
func absIn(dir, path string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dir, path)
}

// removeStale removes the hooks' outputs of an earlier run: a test since
// deleted must not come back.
func removeStale(files footprint.JSFiles) {
	for _, pattern := range files.Stale() {
		matches, _ := filepath.Glob(pattern)
		for _, m := range matches {
			_ = os.Remove(m)
		}
	}
}
