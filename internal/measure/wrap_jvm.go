package measure

// The JVM families (docs/design-monorepo.md §5.2, family.go): mvn / ./mvnw
// and gradle / ./gradlew. The arguments come from internal/testrun's Java
// plan (testrun.WrapJava), the coverage from the JaCoCo reader of
// plan_java.go.

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/testrun"
)

// javaWrapPlan is the mvn and gradle families' plan: testrun.WrapJava's
// steps (the user's argv with measure's arguments, then Maven's report over
// the reactor), Prepare writing the listener or the init script and
// clearing stale reports, Collect copying the build dirs' reports into
// inv.Results and the coverage dir, Coverage reading them against every
// Java source of the repo. Results are read from inv.Dir, as
// Plan.LoadResults' default does.
func javaWrapPlan(inv runner.Invocation, level Level, sel runner.Selection) *Plan {
	mp := testrun.WrapJava(inv, level, sel)
	p := fromTestrun(Env{Level: level}, mp)
	if p.Hint != "" {
		return p
	}
	p.Toolchain = javaToolchain()
	if p.Tool == "gradle" {
		gradleLevel0(p, level)
	}
	if level.Coverage && mp.Coverage != "" {
		p.Coverage = func() (*Coverage, error) {
			return loadJacocoReports(mp.Coverage, newJacocoSources(inv.Root, javaSourcesUnder(inv.Root)))
		}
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

// javaSourcesUnder is every Java main source file below dir, the repo
// root (test files, build output and hidden dirs such as .coderefinery
// left out), absolute.
func javaSourcesUnder(dir string) []string {
	dir = discover.Resolve(dir)
	return discover.IterFiles([]string{dir}, func(path string) bool {
		rel, ok := discover.RelativeTo(path, dir)
		return ok && discover.LanguageOf(path) == "java" && !discover.IsTestFile(rel) &&
			!strings.HasPrefix(rel, ".") && !strings.Contains(rel, "/.")
	})
}

// loadJacocoReports reads every JaCoCo XML report in dir (one per module
// of the Maven reactor, or per Gradle project) into one
// coverage of the repo's sources (design-monorepo §5.3): each report names
// its own module's classes, whichever tests ran them, so an internal
// module's file and its method counters come from its dependents' tests
// too.
func loadJacocoReports(dir string, sources jacocoSources) (*Coverage, error) {
	reports, _ := filepath.Glob(filepath.Join(dir, "*.xml"))
	sort.Strings(reports)
	if len(reports) == 0 {
		return nil, fmt.Errorf("no JaCoCo report in %s", dir)
	}
	cov := &Coverage{Tool: "jacoco", Granularity: footprint.GranBranchCount, Files: map[string]*CoverageFile{}}
	for _, r := range reports {
		got, err := loadJacocoXML(r, sources, testrun.JacocoReportModule(r))
		if err != nil {
			return nil, err
		}
		mergeCoverage(cov, got)
	}
	return cov, nil
}
