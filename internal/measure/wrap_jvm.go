package measure

// The JVM family of runner wrapping (docs/design-monorepo.md §5.2): mvn /
// ./mvnw and gradle / ./gradlew, registered with internal/runner. The
// arguments come from internal/testrun's Java plan (testrun.WrapJava), the
// coverage from the JaCoCo reader of plan_java.go.

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/testrun"
)

func init() {
	runner.Register("mvn", wrapJava)
	runner.Register("gradle", wrapJava)
}

// wrapJava is the JVM family's runner.WrapFunc: the run step of
// testrun.WrapJava.
func wrapJava(inv runner.Invocation, level runner.Level, sel runner.Selection) (argv, env []string) {
	run := testrun.WrapJava(inv, level, sel).Steps[0]
	return run.Argv, run.Env
}

// javaWrapPlan is the whole plan of a wrapped JVM command: Wrap's argv as
// the one step, then what runs around it (Prepare writes the listener or
// the init scripts and clears stale reports, Collect copies the build dirs'
// reports into inv.Results and the coverage dir, Coverage reads them).
// Results are read from inv.Dir, as Plan.LoadResults' default does.
func javaWrapPlan(inv runner.Invocation, level runner.Level, sel runner.Selection) *Plan {
	l := Level{Coverage: level.Coverage, PerTest: level.PerTest}
	mp := testrun.WrapJava(inv, level, sel)
	p := fromTestrun(Env{Level: l}, mp)
	if p.Hint != "" {
		return p
	}
	p.Toolchain = javaToolchain()
	if p.Tool == "gradle" {
		gradleLevel0(p, l)
	}
	if level.Coverage && mp.Coverage != "" {
		files := javaSourcesUnder(inv.Dir)
		p.Coverage = func() (*Coverage, error) { return loadJacocoReports(inv.Root, mp.Coverage, files) }
	}
	return p
}

// gradleLevel0 is Gradle at --per-test: it has no per-test collector yet,
// so the run stores level 0 data with a note.
func gradleLevel0(p *Plan, l Level) {
	if l.PerTest {
		p.Footprints = nil
		p.Note = joinNotes(p.Note, "Gradle has no per-test collector yet (Maven has one): level 0 data only")
	}
}

// javaSourcesUnder is every Java main source file below dir (test files,
// build output and hidden dirs such as .coderefinery left out), absolute.
func javaSourcesUnder(dir string) []string {
	dir = discover.Resolve(dir)
	return discover.IterFiles([]string{dir}, func(path string) bool {
		rel, ok := discover.RelativeTo(path, dir)
		return ok && discover.LanguageOf(path) == "java" && !discover.IsTestFile(rel) &&
			!strings.HasPrefix(rel, ".") && !strings.Contains(rel, "/.")
	})
}

// loadJacocoReports reads every JaCoCo XML report in dir (one per Maven
// module, or per Gradle project and test task) into one coverage: each
// report names its own module's classes.
func loadJacocoReports(root, dir string, files []string) (*Coverage, error) {
	reports, _ := filepath.Glob(filepath.Join(dir, "*.xml"))
	sort.Strings(reports)
	if len(reports) == 0 {
		return nil, fmt.Errorf("no JaCoCo report in %s", dir)
	}
	cov := &Coverage{Tool: "jacoco", Granularity: footprint.GranBranchCount, Files: map[string]*CoverageFile{}}
	for _, r := range reports {
		got, err := LoadJacocoXML(r, root, files)
		if err != nil {
			return nil, err
		}
		mergeCoverage(cov, got)
	}
	return cov, nil
}
