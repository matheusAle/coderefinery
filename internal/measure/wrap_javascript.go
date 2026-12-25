package measure

// The Vitest, Jest, Mocha and node --test families (docs/design-monorepo.md
// §5.2, family.go): the user's arguments first and never removed,
// measure's after them (node's options go right after `node`, where node
// reads them), or through a generated config wrapping the user's, built
// from plan_typescript.go and internal/testrun/node.go and reporters.go.

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/react"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testplan"
	"github.com/coderefinery-dev/coderefinery/internal/testresult"
	"github.com/coderefinery-dev/coderefinery/internal/testrun"
)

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

// selectedFiles is the selection's test files relative to the call's dir
// (testplan.NodeTestFiles: Jest gets path regexps, Mocha nothing).
func selectedFiles(name string, inv runner.Invocation, sel runner.Selection) []string {
	return testplan.NodeTestFiles(name, testrun.ModuleRel(inv.Root, inv.Dir), sel.Tests)
}

// jsPlan is what every JS family's plan starts with: the tool, results
// and toolchain.
func jsPlan(inv runner.Invocation, tool, runnerName string) *Plan {
	return &Plan{Tool: tool, Results: inv.Results, Toolchain: nodeToolchain(inv.Dir, inv.Root, runnerName)}
}

// istanbulCoverage reads the Istanbul JSON a JS run wrote into the call's
// coverage dir (Vitest's provider, Jest's babel, c8).
func istanbulCoverage(inv runner.Invocation, tool string) func() (*Coverage, error) {
	report := filepath.Join(inv.CoverageDir, "coverage-final.json")
	return func() (*Coverage, error) {
		files, ran, err := footprint.ReadIstanbulReport(report, inv.Root)
		if err != nil {
			return nil, err
		}
		return coverageOf("istanbul ("+tool+")", footprint.GranBranch, files, ran), nil
	}
}

// staleJS removes what an earlier run of the call left: the hooks' outputs
// (a test since deleted must not come back) and the coverage reports.
func staleJS(inv runner.Invocation, files footprint.JSFiles) error {
	for _, pattern := range append(files.Stale(), filepath.Join(inv.CoverageDir, "coverage-final.json"),
		filepath.Join(inv.CoverageDir, "lcov.info"), inv.Results) {
		matches, _ := filepath.Glob(pattern)
		for _, m := range matches {
			_ = os.Remove(m)
		}
	}
	return os.MkdirAll(inv.CoverageDir, 0o777)
}

// vitestPlan appends the selected test files (Vitest filters), the JUnit
// reporter, the exclusion of coderefinery's dir and, with coverage, the
// repo-wide coverage flags into inv.CoverageDir (testrun.VitestRepoCoverage). With PerTest the hook
// goes into every project's setupFiles through a generated config wrapping
// the user's (B1): the user's --config value is replaced by it, or
// --config is added. With @vitest/coverage-istanbul the hook diffs its
// counters in the run itself; with coverage-v8 only a second run (no
// Vitest coverage, its own results) carries the hook, and the converter
// turns its V8 takes into Istanbul.
func vitestPlan(inv runner.Invocation, level Level, sel runner.Selection) *Plan {
	p := jsPlan(inv, "vitest", "vitest")
	if level.Coverage {
		if _, _, hint := testrun.NodeCoverage("vitest", inv.Dir, inv.Root, inv.CoverageDir); hint != "" {
			p.Hint = hint
			return p
		}
	}
	files := JSPerTestFiles(inv)
	perTest, v8, version := level.PerTest && level.Coverage, false, ""
	if perTest {
		var err error
		if v8, version, err = testrun.VitestPerTest(inv.Dir, inv.Root); err != nil {
			p.missing(store.Footprints, oneLine("cannot set up per-test footprints: "+err.Error())+" (level 0 data only)")
			perTest = false
		}
	}
	user, at := testrun.ConfigFlag(inv.Argv)
	if user == "" {
		user = react.VitestConfigFile(inv.Dir)
	}
	config, write := testrun.VitestHookFiles(files, discover.Resolve(inv.Root), absIn(inv.Dir, user), v8)
	base := append(append([]string(nil), inv.Argv...), selectedFiles("vitest", inv, sel)...)
	argv := append(append(append([]string(nil), base...), testrun.VitestReporter(inv.Results)...), "--exclude="+jsIgnore)
	switch {
	case perTest && !v8:
		argv = withConfig(append(argv, testrun.VitestIstanbulArgs(inv.CoverageDir, inv.Root)...), at, config)
	case level.Coverage:
		_, cov, _ := testrun.NodeCoverage("vitest", inv.Dir, inv.Root, inv.CoverageDir)
		argv = append(argv, cov...)
	}
	p.Steps = []Step{{Argv: argv, Env: []string{"CI=true"}}}
	p.Prepare = func() error {
		if err := staleJS(inv, files); err != nil {
			return err
		}
		if perTest {
			return files.Install(write)
		}
		return nil
	}
	if level.Coverage {
		p.Coverage = istanbulCoverage(inv, "vitest")
	}
	if !perTest {
		return p
	}
	hooked := withConfig(append(append([]string(nil), base...), "--exclude="+jsIgnore), at, config)
	c := &testrun.JSCollector{Root: inv.Root, Dir: inv.Dir, Runner: "vitest", Files: files, V8: v8,
		Tool: testrun.VitestFootprintTool(version, v8), Final: filepath.Join(inv.CoverageDir, "coverage-final.json"),
		Rerun:   append(append([]string(nil), hooked...), testrun.VitestRerunArgs(v8, inv.Root)...),
		Results: func() (*testresult.Run, error) { return loadResults(callEnv(inv, level), p) }}
	if v8 {
		p.Steps = append(p.Steps,
			Step{Argv: append(append([]string(nil), c.Rerun...), "--reporter=dot"), Env: []string{"CI=true"}, Optional: true},
			Step{Argv: append(c.Converter(), files.Raw, files.Converted), Optional: true})
	}
	p.Footprints = c.Build
	return p
}

// jestPlan appends --ci (a boolean: it ends an array option the user's
// argv may end with, which would swallow the files), the selected test
// files (path regexps), the jest-junit reporter through its wrapper
// (writeJestWrapper), and with coverage (or PerTest, whose hook reads the babel
// counters) the coverage flags into inv.CoverageDir. coderefinery's dir is
// ignored, and with PerTest the hook added, through a generated config
// wrapping the user's that keeps every project's own patterns (C1,
// testrun.JestRunIn): the user's --config value is replaced by it, or
// --config is added; a TypeScript config gets CLI flags instead.
func jestPlan(inv runner.Invocation, level Level, sel runner.Selection) *Plan {
	p := jsPlan(inv, "jest", "jest")
	if p.Hint = testrun.NodePluginHint("jest", inv.Dir, inv.Root); p.Hint != "" {
		return p
	}
	work := jsWork(inv)
	files := JSPerTestFiles(inv)
	setup := ""
	if level.PerTest && level.Coverage {
		setup = testrun.JestSetupFile(files)
	}
	user, at := testrun.ConfigFlag(inv.Argv)
	var show []string
	if user != "" {
		user = absIn(inv.Dir, user)
		show = []string{"--config", user}
	} else {
		user = testrun.JestUserConfig(inv.Dir)
	}
	logs, logsHook := jestLogsOf(inv), ""
	if level.Logs {
		logsHook = logs.hook
		p.LogRecords = logs.records(inv)
	}
	jr, err := testrun.JestRunIn(inv.Dir, inv.Root, user, work, setup, logsHook, show)
	if err != nil {
		p.Hint = oneLine(err.Error())
		return p
	}
	withJestRun := func(argv []string) []string {
		if jr.Config != "" {
			argv = withConfig(argv, at, jr.Config)
		}
		return append(argv, jr.Args...)
	}
	wrapper := filepath.Join(work, "jest-junit-reporter.cjs")
	junit := testrun.NodeModule(inv.Dir, inv.Root, "jest-junit")
	reporter, env := testrun.JestReporter(inv.Results) // --ci, then the reporters
	argv := append(append(append([]string(nil), inv.Argv...), reporter[0]), selectedFiles("jest", inv, sel)...)
	argv = append(argv, jestReporterArgs(reporter[1:], wrapper)...)
	if level.Coverage || level.PerTest {
		argv = append(argv, testrun.JestCoverageArgs(inv.CoverageDir)...)
	}
	p.Steps = []Step{{Argv: withJestRun(argv), Env: append([]string{"CI=true"}, env...)}}
	p.Prepare = func() error {
		if err := staleJS(inv, files); err != nil {
			return err
		}
		if err := writeJestWrapper(wrapper, junit); err != nil {
			return err
		}
		if level.Logs {
			if err := logs.install(); err != nil {
				return err
			}
		}
		if setup != "" {
			if err := files.Install(map[string]string{setup: files.JestSetup()}); err != nil {
				return err
			}
		}
		return react.WriteGenerated(jr.Files)
	}
	if level.Coverage {
		p.Coverage = istanbulCoverage(inv, "jest")
		p.Note = joinNotes(p.Note, jestReachNote(inv))
	}
	if setup != "" {
		c := &testrun.JSCollector{Root: inv.Root, Dir: inv.Dir, Runner: "jest", Files: files, Tool: testrun.JestFootprintTool(inv.Dir, inv.Root),
			Final:   filepath.Join(inv.CoverageDir, "coverage-final.json"),
			Rerun:   withJestRun(append(append([]string(nil), inv.Argv...), testrun.JestRerunArgs...)),
			Results: func() (*testresult.Run, error) { return loadResults(callEnv(inv, level), p) }}
		p.Footprints = c.Build
	}
	return p
}

// jestReachNote is the note of a Jest call whose coverage cannot reach the
// other projects: Jest only instruments files under its working directory.
// Empty when the call runs at the repo root or no JS/TS source file lies
// outside its dir.
func jestReachNote(inv runner.Invocation) string {
	if discover.Resolve(inv.Dir) == discover.Resolve(inv.Root) {
		return ""
	}
	for _, f := range discover.IterSourceFiles([]string{inv.Root}) {
		if discover.LanguageOf(f) != "typescript" {
			continue
		}
		if _, in := discover.RelativeTo(f, discover.Resolve(inv.Dir)); !in {
			dir, _ := discover.RelativeTo(discover.Resolve(inv.Dir), discover.Resolve(inv.Root))
			return "jest covers only files under " + dir + ": run it from the workspace root with --selectProjects to cover other projects"
		}
	}
	return ""
}

// mochaPlan appends mocha-junit-reporter and the exclusion of
// coderefinery's dir, and with coverage runs the command under c8 writing
// into inv.CoverageDir. Mocha has no per-test collector, and adds files to
// its configured spec instead of narrowing it, so a selection runs it whole.
func mochaPlan(inv runner.Invocation, level Level, _ runner.Selection) *Plan {
	p := jsPlan(inv, "mocha", "mocha")
	if p.Hint = testrun.NodePluginHint("mocha", inv.Dir, inv.Root); p.Hint != "" {
		return p
	}
	argv := append(append(append([]string(nil), inv.Argv...), testrun.MochaReporter(inv.Results, level.Logs)...), "--ignore="+jsIgnore)
	if level.Coverage {
		before, _, hint := testrun.NodeCoverage("mocha", inv.Dir, inv.Root, inv.CoverageDir)
		if hint != "" {
			p.Hint = hint
			return p
		}
		argv = append(before, argv...)
		p.Coverage = istanbulCoverage(inv, "mocha")
	}
	p.Steps = []Step{{Argv: argv}}
	p.Prepare = func() error { return staleJS(inv, JSPerTestFiles(inv)) }
	if level.PerTest {
		p.Note = "mocha has no per-test collector (Jest and Vitest have one): level 0 data only"
	}
	return p
}

// nodeTestFamily puts node's reporter options right after `node` (node
// reads its options before the first file): the junit reporter and, with
// coverage, V8 coverage of the repo's files through the lcov reporter into
// inv.CoverageDir/lcov.info; the selected test files go last. node:test
// has no per-test collector.
func nodeTestFamily(inv runner.Invocation, level Level, sel runner.Selection) *Plan {
	p := jsPlan(inv, "node", "node")
	lcov := ""
	if level.Coverage {
		lcov = filepath.Join(inv.CoverageDir, "lcov.info")
		p.Coverage = func() (*Coverage, error) { return loadNodeLcov(lcov, inv.Dir, inv.Root) }
	}
	at := 0
	for i, a := range inv.Argv {
		if filepath.Base(a) == "node" {
			at = i
			break
		}
	}
	argv := append(append([]string(nil), inv.Argv[:at+1]...), nodeTestArgs(inv.Results, lcov, inv.Root)...)
	p.Steps = []Step{{Argv: append(append(argv, inv.Argv[at+1:]...), selectedFiles("node --test", inv, sel)...)}}
	p.Prepare = func() error {
		_ = os.Remove(inv.Results)
		if lcov != "" {
			_ = os.Remove(lcov)
		}
		if err := os.MkdirAll(filepath.Dir(inv.Results), 0o777); err != nil { // node does not make the reporter's dir
			return err
		}
		return os.MkdirAll(inv.CoverageDir, 0o777)
	}
	if level.PerTest {
		p.Note = "node:test has no per-test collector: level 0 data only"
	}
	return p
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

// oneLine is s on one line (a hint or note).
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
