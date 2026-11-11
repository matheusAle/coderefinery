package measure

// The wrapping of a user's `go test` and kaocha commands (docs/design-
// monorepo.md §5.2): the user's arguments first and never removed, measure's
// after them, built from the same flag builders the default plans use
// (internal/testrun/go.go, kaocha.go).

import (
	"os"

	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/testplan"
	"github.com/matheusAle/coderefinery/internal/testrun"
)

func init() {
	runner.Register("go test", wrapGoTest)
	runner.Register("kaocha", wrapKaocha)
}

// GoPerTestFiles are the per-test footprint collector's files of a go test
// invocation: the wrapper under inv.CoverageDir/footprints, one profile per
// test binary under inv.CoverageDir/tests. The collector reads the same.
func GoPerTestFiles(inv runner.Invocation) footprint.GoFiles {
	return footprint.GoFilesAt(inv.CoverageDir, inv.CoverageDir+string(os.PathSeparator)+"footprints")
}

// wrapGoTest appends -json -count=1 and, with coverage, the count
// coverprofile (inv.CoverageDir/coverage.out) with -coverpkg=./...; with
// PerTest, -exec of the collector's wrapper (written here: Wrap has no
// setup step). A selection adds -run for the tests' top-level names; the
// user's package patterns and flags (-tags ...) stay. Flags go before the
// user's -args, which hand everything after them to the test binary.
func wrapGoTest(inv runner.Invocation, level runner.Level, sel runner.Selection) (argv, env []string) {
	profile, exec := "", ""
	if level.Coverage {
		profile = inv.CoverageDir + string(os.PathSeparator) + "coverage.out"
		if level.PerTest {
			exec = installGoExec(inv)
		}
	}
	add := testrun.GoTestFlags(profile, exec)
	if len(sel.Tests) > 0 {
		add = append(add, testplan.GoRunArgs(sel.Tests)...)
	}
	user, binary := inv.Argv, []string(nil)
	for i, a := range inv.Argv {
		if a == "-args" || a == "--args" {
			user, binary = inv.Argv[:i], inv.Argv[i:]
			break
		}
	}
	argv = append(append(append([]string(nil), user...), add...), binary...)
	return argv, nil
}

// installGoExec writes the -exec wrapper of the per-test collector and
// returns its path; "" when it cannot be written (the run then has no
// footprints).
func installGoExec(inv runner.Invocation) string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	files := GoPerTestFiles(inv)
	if err := files.Install(exe, inv.Dir); err != nil {
		return ""
	}
	return files.Exec
}

// wrapKaocha appends the kaocha-junit-xml plugin writing to inv.Results,
// with coverage the Cloverage plugin writing LCOV under inv.CoverageDir, and
// --focus per selected test. Kaocha has no per-test collector.
func wrapKaocha(inv runner.Invocation, level runner.Level, sel runner.Selection) (argv, env []string) {
	argv = append(append([]string(nil), inv.Argv...), testrun.KaochaJUnitArgs(inv.Results)...)
	if level.Coverage {
		argv = append(argv, testrun.KaochaCoverageArgs(inv.CoverageDir)...)
	}
	if len(sel.Tests) > 0 {
		argv = append(argv, testrun.KaochaFocus(sel.Tests)...)
	}
	return argv, nil
}
