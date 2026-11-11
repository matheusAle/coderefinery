package mutate

// Attribution (docs/design-tests.md §3): which tests kill each mutant. When
// measure's plan gives no mutate command, the language's test plan gets a
// JUnit reporter (go: -json); a killed mutant is credited to the report's
// failing cases, "<timeout>" or "<build>".

import (
	"os"
	"os/exec"
	"path/filepath"

	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/store"
	"github.com/matheusAle/coderefinery/internal/testplan"
	"github.com/matheusAle/coderefinery/internal/testrun"
)

// attribution is how one plan reports per-test results.
type attribution struct {
	root, cwd  string                                       // project root and the real plan cwd
	moduleRel  string                                       // cwd relative to root: the prefix that makes IDs repo-relative
	tool       string                                       // testresult tool hint ("" = sniff)
	goOutput   bool                                         // go test -json: parse the captured output
	reportDir  string                                       // Surefire: the reports dir, relative to cwd
	reportFile string                                       // nextest: the JUnit file, relative to cwd
	noReport   string                                       // the hint when the baseline writes no parseable report
	build      func(results string, tests []string) Command // tests: canonical ids to narrow to, nil = all
	selects    bool                                         // build honours tests (selectors.go)
}

// newAttribution decides the reporter for a plan; hint != "" means the
// project cannot be attributed (exit 1 with that line).
func newAttribution(root, path, language string, plan Command, cwd, testCommand string) (*attribution, string) {
	a := &attribution{root: root, cwd: cwd, moduleRel: testrun.ModuleRel(root, cwd)}
	if testCommand != "" {
		a.noReport = "--test-command must write JUnit XML or go test -json to $CODEREFINERY_RESULTS"
		a.build = func(results string, _ []string) Command {
			return Command{Shell: testCommand, Env: runner.Contract(results, "", nil)}
		}
		return a, ""
	}
	argv := plan.Argv
	switch language {
	case "python":
		if len(argv) < 3 || argv[len(argv)-1] != "pytest" {
			return nil, "unittest has no JUnit reporter: install pytest (it runs unittest suites) or pass --test-command"
		}
		a.tool, a.noReport, a.selects = "pytest", "pytest wrote no JUnit report: is pytest installed for "+argv[0]+"?", true
		a.build = func(results string, tests []string) Command {
			args := append(append(append([]string(nil), argv...), testrun.PytestReporter(results)...), tests...)
			return Command{Argv: args}
		}
	case "go":
		a.tool, a.goOutput, a.noReport, a.selects = "go", true, "go test -json wrote no test events", true
		pkg := argv[len(argv)-1]
		a.build = func(_ string, tests []string) Command {
			return Command{Argv: append(append([]string{"go", "test", "-json", "-count=1"}, testplan.GoRunArgs(tests)...), pkg)}
		}
	case "typescript":
		runner, hint := testrun.NodeRunner(cwd)
		if hint == "" {
			hint = testrun.NodePluginHint(runner, cwd, root)
		}
		if hint != "" {
			return nil, hint
		}
		a.tool, a.noReport, a.selects = runner, runner+" wrote no JUnit report", runner != "mocha"
		moduleRel := a.moduleRel
		a.build = func(results string, tests []string) Command {
			args, env := testrun.NodeReporter(runner, results)
			// files first: Jest's array options (--reporters) swallow later positionals
			args = append(testplan.NodeTestFiles(runner, moduleRel, tests), args...)
			return Command{Argv: append(append(append([]string(nil), argv...), "--"), args...), Env: env}
		}
	case "java":
		if len(argv) == 0 || argv[0] != "mvn" {
			return nil, "only Maven projects have a built-in mutant command: pass --test-command"
		}
		a.tool, a.reportDir, a.noReport = "surefire", filepath.Join("target", "surefire-reports"), "Maven wrote no Surefire reports"
		a.selects = true
		a.build = func(_ string, tests []string) Command {
			return Command{Argv: append(append(append([]string(nil), argv...), "-Dsurefire.skipAfterFailureCount=0"), testplan.JavaTestArgs(tests)...)}
		}
	case "rust":
		if _, err := exec.LookPath("cargo-nextest"); err != nil {
			return nil, "install cargo-nextest: cargo install cargo-nextest --locked"
		}
		config := filepath.Join(store.Dir(root), store.WorkDirName, "nextest.toml") // the profile, the same for every crate
		if err := os.MkdirAll(filepath.Dir(config), 0o777); err == nil {
			_ = os.WriteFile(config, []byte(testrun.NextestConfig), 0o666)
		}
		a.tool, a.reportFile, a.noReport = "nextest", filepath.Join("target", "nextest", "coderefinery", "junit.xml"), "cargo nextest wrote no JUnit report"
		a.selects = true
		a.build = func(results string, tests []string) Command {
			cmd := Command{Argv: append(append([]string{"cargo", "nextest", "run"}, testrun.NextestArgs(config)...), testplan.RustFilterArgs(tests)...)}
			if os.Getenv("CARGO_TARGET_DIR") != "" {
				// one shared build dir would let parallel workers run each other's mutant
				cmd.Env = []string{"CARGO_TARGET_DIR=" + filepath.Dir(filepath.Dir(filepath.Dir(results)))}
			}
			return cmd
		}
	case "clojure":
		if len(argv) < 2 || argv[0] != "clj" || argv[1] != "-M:test" {
			return nil, "speclj, bb and clj -M:spec have no JUnit reporter: pass --test-command"
		}
		if _, hint := testrun.KaochaReporter(cwd, "x"); hint != "" {
			return nil, hint
		}
		a.tool, a.noReport = "kaocha", "Kaocha wrote no JUnit report"
		a.build = func(results string, _ []string) Command {
			reporter, _ := testrun.KaochaReporter(cwd, results)
			return Command{Argv: append(append([]string(nil), argv...), reporter...)}
		}
	default:
		return nil, "no test runner for " + language + ": pass --test-command"
	}
	return a, ""
}
