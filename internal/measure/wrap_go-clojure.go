package measure

// The go test and kaocha families (docs/design-monorepo.md §5.2,
// family.go): the user's arguments first and never removed, measure's after
// them, built from internal/testrun's flag builders (go.go, kaocha.go).

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/testplan"
	"github.com/coderefinery-dev/coderefinery/internal/testrun"
)

// GoPerTestFiles are the per-test footprint collector's files of a go test
// invocation: the wrapper under inv.CoverageDir/footprints, one profile per
// test binary under inv.CoverageDir/tests. The collector reads the same.
func GoPerTestFiles(inv runner.Invocation) footprint.GoFiles {
	return footprint.GoFilesAt(inv.CoverageDir, filepath.Join(inv.CoverageDir, "footprints"))
}

// goTestPlan appends -json -count=1 and, with coverage, the count
// coverprofile (inv.CoverageDir/coverage.out) with -coverpkg over the call's
// module and the repo's other modules it builds (goCoverPackages); with
// PerTest, -exec of the collector's wrapper (Prepare writes it). A
// selection adds -run for the tests' top-level names; the user's package
// patterns and flags (-tags ...) stay. Flags go before the user's -args,
// which hand everything after them to the test binary. go test -json goes
// to the results through the step's stdout.
func goTestPlan(inv runner.Invocation, level Level, sel runner.Selection) *Plan {
	p := &Plan{Tool: "go", Results: inv.Results}
	if out, err := exec.Command("go", "version").Output(); err == nil {
		p.Toolchain = strings.TrimSpace(string(out))
	}
	profile, execPath := "", ""
	files := GoPerTestFiles(inv)
	var exe string
	if level.Coverage {
		profile = filepath.Join(inv.CoverageDir, "coverage.out")
		if level.PerTest {
			var err error
			if exe, err = os.Executable(); err != nil {
				p.Hint = fmt.Sprintf("cannot write the footprint collector: %v", err)
				return p
			}
			execPath = files.Exec
			p.Footprints = func() (*footprint.Doc, error) { return footprint.BuildGo(inv.Root, inv.Dir, profile, files) }
		}
		p.Coverage = func() (*Coverage, error) {
			got, ran, err := footprint.GoCoverage(inv.Root, inv.Dir, profile)
			if err != nil {
				return nil, err
			}
			return coverageOf("go test -covermode=count", footprint.GranBlock, got, ran), nil
		}
	}
	add := testrun.GoTestFlags(profile, execPath, goCoverPackages(inv.Root, inv.Dir))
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
	p.Steps = []Step{{Argv: append(append(append([]string(nil), user...), add...), binary...), Stdout: inv.Results}}
	p.Prepare = func() error {
		stale := []string{inv.Results}
		if profile != "" {
			stale = append(stale, profile)
		}
		if execPath != "" {
			stale = append(stale, files.Stale()...)
		}
		for _, pattern := range stale {
			matches, _ := filepath.Glob(pattern)
			for _, m := range matches {
				_ = os.Remove(m)
			}
		}
		if err := os.MkdirAll(inv.CoverageDir, 0o777); err != nil {
			return err
		}
		if execPath != "" {
			if err := files.Install(exe, inv.Dir); err != nil {
				return fmt.Errorf("cannot write the footprint collector: %v", err)
			}
		}
		return nil
	}
	return p
}

// kaochaPlan appends the kaocha-junit-xml plugin writing to inv.Results,
// with coverage the Cloverage plugin writing LCOV under inv.CoverageDir, and
// --focus per selected test. Kaocha has no per-test collector. The Check
// reads the project's deps.edn or project.clj for the plugins.
func kaochaPlan(inv runner.Invocation, level Level, sel runner.Selection) *Plan {
	p := &Plan{Tool: "kaocha", Results: inv.Results}
	setup := testplan.ReadOrEmpty(filepath.Join(inv.Dir, "deps.edn")) + testplan.ReadOrEmpty(filepath.Join(inv.Dir, "project.clj"))
	if !strings.Contains(setup, "kaocha-junit-xml") {
		p.Hint = "add lambdaisland/kaocha-junit-xml to the test alias (the JUnit reporter)"
		return p
	}
	argv := append(append([]string(nil), inv.Argv...), testrun.KaochaJUnitArgs(inv.Results)...)
	if level.Coverage {
		if !strings.Contains(setup, "kaocha-cloverage") {
			p.Hint = "add lambdaisland/kaocha-cloverage to the test alias (coverage), or pass --no-coverage"
			return p
		}
		argv = append(argv, testrun.KaochaCoverageArgs(inv.CoverageDir)...)
		lcov := filepath.Join(inv.CoverageDir, "lcov.info")
		m := Module{Lang: "clojure", Dir: inv.Dir, Rel: projectRel(inv), Files: discover.IterFiles([]string{inv.Dir}, func(path string) bool {
			return discover.LanguageOf(path) == "clojure"
		})}
		p.Coverage = func() (*Coverage, error) { return LoadCloverageLcov(inv.Root, m, lcov, "cloverage (kaocha)") }
	}
	if len(sel.Tests) > 0 {
		argv = append(argv, testrun.KaochaFocus(sel.Tests)...)
	}
	p.Steps = []Step{{Argv: argv}}
	p.Prepare = func() error {
		_ = os.Remove(inv.Results)
		_ = os.Remove(filepath.Join(inv.CoverageDir, "lcov.info"))
		return os.MkdirAll(inv.CoverageDir, 0o777)
	}
	if level.PerTest {
		p.Note = "kaocha has no per-test collector: level 0 data only"
	}
	return p
}
