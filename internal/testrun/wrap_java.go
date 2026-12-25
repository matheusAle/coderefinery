package testrun

// The JVM family of runner wrapping (docs/design-monorepo.md §5.2): the
// user's mvn / ./mvnw or gradle / ./gradlew command with what the Java plan
// adds to its default command. Maven: Surefire and Failsafe reports of every
// module under the project dir, JaCoCo's prepare-agent (+
// prepare-agent-integration when the goals reach the integration tests),
// then its report over every module of the reactor (§5.3), the JUnit
// Platform listener with --per-test, -Dtest= / -Dit.test= for a selection.
// Gradle: build/test-results/<task> of every test task the command names,
// one generated JaCoCo init script for them all, --tests for a selection.

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/testplan"
)

// jacocoGoal prefixes the JaCoCo goals measure adds (the version the
// footprint collector's probe map is built against).
const jacocoGoal = "org.jacoco:jacoco-maven-plugin:" + footprint.JacocoVersion + ":"

// WrapJava is the plan of a wrapped mvn or gradle command (inv.Runner.Name):
// the user's argv with measure's arguments, run in inv.Dir, and with Maven
// coverage the report step after it. The results land in inv.Results, a
// dir of JUnit files (Collect copies them from the build dirs); the JaCoCo
// XML reports in the dir ModulePlan.Coverage names, one per module of the
// Maven reactor or per Gradle project; generated files (the listener, the
// init script) under inv.CoverageDir.
func WrapJava(inv runner.Invocation, level runner.Level, sel runner.Selection) *ModulePlan {
	p := &plan{module: module{language: "java", dir: inv.Dir}, out: inv.CoverageDir, cov: inv.CoverageDir, results: inv.Results}
	noCov := !level.Coverage
	p.cleanup = []string{filepath.Join(p.results, "*.xml")}
	if inv.Runner.Name == "gradle" {
		wrapGradle(p, inv.Argv, noCov, sel.Tests)
	} else {
		wrapMaven(p, inv.Root, inv.Argv, noCov, level.PerTest, sel.Tests)
	}
	if noCov {
		p.coverageRep, p.granularity = "", "none"
	}
	return p.export()
}

// mavenArgs is the user's argv with measure's Maven arguments: JaCoCo's
// agent goals before argv's first goal (an agent set after the tests is
// never used), test failures ignored and, with footprints, the listener.
// The project's own prepare-agent is reused (bug 3 of docs/design-cli.md
// §6). exec, when set, is the one exec file every agent of the run writes
// (a reactor's modules and the integration tests share it); with
// footprints the listener's exec is that file. report is the JaCoCo report
// goal at the agent's version ("" without coverage): mavenReportStep runs it
// once every test of the reactor has run.
func mavenArgs(p *plan, root, reactor string, argv []string, noCov, footprints bool, files footprint.JavaFiles, exec string) (args []string, report string) {
	var own jacocoAgent
	hasOwn := false
	if !noCov {
		own, hasOwn = javaOwnAgent(p.dir, mavenOptions(argv))
	}
	goals := mavenGoals(argv)
	var pre []string
	if !noCov && !hasOwn {
		pre = append(pre, jacocoGoal+"prepare-agent")
		if reachesIntegrationTests(argv) {
			pre = append(pre, jacocoGoal+"prepare-agent-integration")
		}
	}
	at := len(argv)
	if len(goals) > 0 {
		at = goals[0]
	}
	args = append(append(append([]string(nil), argv[:at]...), pre...), argv[at:]...)
	if !noCov {
		report = jacocoGoal + "report"
		if hasOwn {
			report = own.reportGoal()
			p.note = "the project binds JaCoCo's prepare-agent: its agent is reused"
		}
	}
	args = append(args, "-Dmaven.test.failure.ignore=true", "-Dsurefire.skipAfterFailureCount=0")
	switch {
	case footprints && !noCov:
		args = javaFootprints(p, root, reactor, args, own.PropertyName, files)
	case !noCov && exec != "":
		args = append(args, "-Djacoco.destFile="+exec, "-Djacoco.dataFile="+exec)
	}
	return args, report
}

// mavenReportStep is the JaCoCo report over every module of the reactor
// the user's command builds (design-monorepo §5.3), run after it: the
// user's options (-f, -pl, -am, -o, -s, -P: the same reactor) with the
// report goal alone, reading the run's one exec file. Run inside the
// user's command, a module's report would come before the tests of the
// modules built after it, and an internal module's report would miss its
// dependents' tests. A report step: its failure leaves the coverage
// missing, not the run failed.
func mavenReportStep(argv []string, report, exec string) step {
	return step{argv: append(mavenOptions(argv), report, "-Djacoco.dataFile="+exec), optional: true}
}

// mavenValueOptions are the mvn options whose value is the next word.
var mavenValueOptions = map[string]bool{
	"-f": true, "--file": true, "-s": true, "--settings": true, "-gs": true, "--global-settings": true,
	"-t": true, "--toolchains": true, "-gt": true, "--global-toolchains": true, "-P": true, "--activate-profiles": true,
	"-pl": true, "--projects": true, "-rf": true, "--resume-from": true, "-T": true, "--threads": true,
	"-l": true, "--log-file": true, "-b": true, "--builder": true, "-D": true, "--define": true,
	"-emp": true, "--encrypt-master-password": true, "-ep": true, "--encrypt-password": true, "--color": true,
}

// mavenGoals are the indexes of argv's goals and phases (argv[0] is mvn).
func mavenGoals(argv []string) []int {
	var out []int
	for i := 1; i < len(argv); i++ {
		switch a := argv[i]; {
		case mavenValueOptions[a]:
			i++
		case !strings.HasPrefix(a, "-"):
			out = append(out, i)
		}
	}
	return out
}

// mavenOptions is argv without its goals: what the effective-POM probe runs
// with.
func mavenOptions(argv []string) []string {
	out := []string{argv[0]}
	goals := map[int]bool{}
	for _, i := range mavenGoals(argv) {
		goals[i] = true
	}
	for i := 1; i < len(argv); i++ {
		if !goals[i] {
			out = append(out, argv[i])
		}
	}
	return out
}

// integrationPhases are the lifecycle phases that run Failsafe's
// integration-test goal.
var integrationPhases = map[string]bool{"pre-integration-test": true, "integration-test": true, "post-integration-test": true,
	"verify": true, "install": true, "deploy": true}

// reachesIntegrationTests is whether argv's goals run the integration tests.
func reachesIntegrationTests(argv []string) bool {
	for _, i := range mavenGoals(argv) {
		if integrationPhases[argv[i]] || strings.HasSuffix(argv[i], ":integration-test") {
			return true
		}
	}
	return false
}

// noSelectedTest is a test filter no class matches: the side of a narrowed
// run (Surefire or Failsafe) that has none of the selected tests.
const noSelectedTest = "CodeRefineryNoSelectedTest"

// failsafeClass is whether Failsafe's default includes take the class
// (IT*, *IT, *ITCase).
func failsafeClass(class string) bool {
	return strings.HasPrefix(class, "IT") || strings.HasSuffix(class, "IT") || strings.HasSuffix(class, "ITCase")
}

// mavenSelectArgs narrow the run to the tests (canonical ids): -Dtest with
// their specs; when the run reaches the integration tests, Failsafe's
// classes go to -Dit.test instead, and a side with none of them runs none.
// Later -D values win, so the user's own -Dtest is narrowed, not kept.
func mavenSelectArgs(tests []string, integration bool) []string {
	specs := testplan.JavaTestSpecs(tests, nil)
	if len(specs) == 0 {
		return nil
	}
	if !integration {
		return testplan.SurefireArgs(specs)
	}
	unit, its := []string{}, []string{}
	for _, s := range specs {
		class, _, _ := strings.Cut(s, "#")
		if failsafeClass(class) {
			its = append(its, s)
		} else {
			unit = append(unit, s)
		}
	}
	orNone := func(specs []string) []string {
		if len(specs) == 0 {
			return []string{noSelectedTest}
		}
		return specs
	}
	return append(testplan.SurefireArgs(orNone(unit)), testplan.FailsafeArgs(orNone(its))...)
}

// mavenReportDirs are the report dirs below dir of every Maven module (a
// dir holding pom.xml, the reactor's included): Surefire's and Failsafe's.
var mavenReportDirs = []string{filepath.Join("target", "surefire-reports"), filepath.Join("target", "failsafe-reports")}

// mavenJacocoXML is a module's JaCoCo XML report, below its dir.
var mavenJacocoXML = filepath.Join("target", "site", "jacoco", "jacoco.xml")

// isMavenModule is whether dir holds a pom.xml.
func isMavenModule(dir string) bool { return discover.IsFile(filepath.Join(dir, "pom.xml")) }

// wrapMaven reads the results of the modules under the project dir and the
// coverage of every module of the reactor the command builds (its -f POM's
// dir, design-monorepo §5.3): an internal module's classes are reported
// from its dependents' tests too, each module's report named by its dir
// (JacocoReportName).
func wrapMaven(p *plan, root string, argv []string, noCov, footprints bool, tests []string) {
	p.tool = "surefire"
	reactor := mavenReactor(root, p.dir, argv)
	modules := buildDirs(p.dir, isMavenModule)
	for _, m := range modules {
		for _, reports := range mavenReportDirs {
			p.cleanup = append(p.cleanup, filepath.Join(m, reports, "TEST-*.xml"))
		}
	}
	built := buildDirs(reactor, isMavenModule)
	exec := ""
	if !noCov {
		reports := filepath.Join(p.covDir(), "jacoco")
		exec = filepath.Join(p.covDir(), "jacoco.exec")
		p.coverageRep, p.granularity = reports, "branch-count"
		p.cleanup = append(p.cleanup, filepath.Join(reports, "*.xml"), exec)
		for _, m := range built {
			p.cleanup = append(p.cleanup, filepath.Join(m, mavenJacocoXML))
		}
	}
	p.note = joinNote(p.note, mavenShadowNote(root, reactor, argv))
	files := footprint.JavaFilesAt(filepath.Join(p.out, "footprints"), p.covDir())
	args, report := mavenArgs(p, root, reactor, argv, noCov, footprints, files, exec)
	p.steps = []step{{argv: append(args, mavenSelectArgs(tests, reachesIntegrationTests(argv))...)}}
	if report != "" {
		p.steps = append(p.steps, mavenReportStep(argv, report, exec))
	}
	p.collect = func() error {
		for _, m := range modules {
			for _, reports := range mavenReportDirs {
				copyGlob(filepath.Join(m, reports), "TEST-*.xml", p.results)
			}
		}
		if p.coverageRep != "" {
			for _, m := range built {
				_ = copyFile(filepath.Join(m, mavenJacocoXML), filepath.Join(p.coverageRep, JacocoReportName(root, m)))
			}
		}
		return nil
	}
}

// buildDirs is dir and every dir below it keep accepts, sorted, leaving out
// build output, dependencies and hidden dirs.
func buildDirs(dir string, keep func(dir string) bool) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		name := d.Name()
		if path != dir && (strings.HasPrefix(name, ".") || name == "target" || name == "build" || name == "node_modules" || name == "src") {
			return filepath.SkipDir
		}
		if keep(path) {
			out = append(out, path)
		}
		return nil
	})
	return out
}

// gradleValueOptions are the gradle options whose value is the next word.
var gradleValueOptions = map[string]bool{
	"-b": true, "--build-file": true, "-c": true, "--settings-file": true, "-g": true, "--gradle-user-home": true,
	"-I": true, "--init-script": true, "-p": true, "--project-dir": true, "-x": true, "--exclude-task": true,
	"--include-build": true, "--tests": true, "--console": true, "--warning-mode": true, "--priority": true,
	"--project-cache-dir": true, "-D": true, "--system-prop": true, "-P": true, "--project-prop": true,
	"-M": true, "--write-verification-metadata": true, "-F": true, "--dependency-verification": true,
}

// gradleTask is a test task a gradle command runs.
type gradleTask struct {
	Path string // as named (":app:integrationTest", "test"); a derived one is the check/build path's test
	Name string // the task name, the last segment of Path: its results are build/test-results/<Name>
	At   int    // its word in argv; -1 when derived from check or build
}

// testTaskName is whether a task name names a test task: test, or one
// ending in Test (integrationTest, functionalTest) that is not cleanTest.
func testTaskName(name string) bool {
	return name == "test" || strings.HasSuffix(name, "Test") && !strings.HasPrefix(name, "clean")
}

// gradleTestTasks are the test tasks argv names (argv[0] is gradle), in
// order: every task word whose name is a test task's, and the test task of
// each check or build (":app:check" runs ":app:test"). A task named twice
// is listed once.
func gradleTestTasks(argv []string) []gradleTask {
	var out []gradleTask
	seen := map[string]bool{}
	add := func(t gradleTask) {
		if !seen[t.Path] {
			seen[t.Path] = true
			out = append(out, t)
		}
	}
	var derived []gradleTask
	for i := 1; i < len(argv); i++ {
		a := argv[i]
		if gradleValueOptions[a] {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		prefix, name := "", a
		if k := strings.LastIndexByte(a, ':'); k >= 0 {
			prefix, name = a[:k+1], a[k+1:]
		}
		switch {
		case testTaskName(name):
			add(gradleTask{Path: a, Name: name, At: i})
		case name == "check" || name == "build":
			derived = append(derived, gradleTask{Path: prefix + "test", Name: "test", At: -1})
		}
	}
	for _, t := range derived {
		add(t)
	}
	return out
}

// gradleSelectArgs narrows each test task to its share of the tests: the
// ids whose file lies in its source set (src/<task>/), or all of them when
// no task's source set holds an id. A task with tests gets one --tests
// filter per spec right after its word (a derived task is named again with
// them); a task with none is excluded with -x.
func gradleSelectArgs(argv []string, tasks []gradleTask, tests []string) []string {
	if len(testplan.JavaTestSpecs(tests, nil)) == 0 {
		return argv
	}
	share := map[string][]string{}
	var unplaced []string
	for _, id := range tests {
		file, _, _ := strings.Cut(id, "::")
		placed := false
		for _, t := range tasks {
			if strings.Contains("/"+file, "/src/"+t.Name+"/") {
				share[t.Path] = append(share[t.Path], id)
				placed = true
			}
		}
		if !placed {
			unplaced = append(unplaced, id)
		}
	}
	filters := map[string][]string{}
	for _, t := range tasks {
		ids := share[t.Path]
		if len(share) == 0 {
			ids = unplaced
		}
		for _, spec := range testplan.JavaTestSpecs(ids, nil) {
			class, methods, found := strings.Cut(spec, "#")
			if !found {
				filters[t.Path] = append(filters[t.Path], "--tests", class)
				continue
			}
			for _, m := range strings.Split(methods, "+") {
				filters[t.Path] = append(filters[t.Path], "--tests", class+"."+m)
			}
		}
	}
	at := map[int]string{}
	for _, t := range tasks {
		if t.At >= 0 {
			at[t.At] = t.Path
		}
	}
	var out []string
	for i, a := range argv {
		out = append(out, a)
		if path, ok := at[i]; ok {
			out = append(out, filters[path]...)
		}
	}
	for _, t := range tasks {
		switch {
		case len(filters[t.Path]) == 0:
			out = append(out, "-x", t.Path)
		case t.At < 0:
			out = append(append(out, t.Path), filters[t.Path]...)
		}
	}
	return out
}

// gradleInitTemplate applies JaCoCo to every Java project for the test
// tasks %[1]s (a Groovy list): each of them, in every project, writes one
// exec file, %[3]s, and every Java project gets a report of its main
// classes over that file, run after all those tasks, its XML in the dir
// %[2]s (Gradle 7+: the reports' required and outputLocation). So an
// internal project's classes are reported from its dependents' tests too
// (design-monorepo §5.3), and a class two test tasks run is in one report.
// The reports name the class dirs as files, not as the source set's output:
// a project the command does not build is not compiled for them.
const gradleInitTemplate = `// Generated by coderefinery measure (design-monorepo §5.2, §5.3): JaCoCo for
// the test tasks %[1]s of every Java project, one exec file for all of them,
// and a report of each project's main classes over it, run after them all.
def coderefineryTests = []
def coderefineryReports = []
allprojects { p ->
    p.pluginManager.withPlugin('java') {
        p.apply plugin: 'jacoco'
        p.afterEvaluate {
            def exec = p.file(%[3]s)
            %[1]s.each { name ->
                def test = p.tasks.findByName(name)
                if (test instanceof Test) {
                    test.jacoco.destinationFile = exec
                    coderefineryTests << test
                }
            }
            def slug = p.path == ':' ? 'root' : p.path.substring(1).replace(':', '__')
            def xmlFile = p.file(%[2]s + '/' + slug + '.xml')
            def main = p.sourceSets.main
            def classes = main.output.classesDirs.files
            coderefineryReports << p.tasks.register('coderefineryJacoco', JacocoReport) {
                executionData(exec)
                sourceDirectories.from(main.java.srcDirs)
                classDirectories.from(classes)
                onlyIf { exec.exists() && classes.any { it.exists() } }
                reports {
                    xml.required = true
                    xml.outputLocation = xmlFile
                    html.required = false
                    csv.required = false
                }
            }
        }
    }
}
gradle.projectsEvaluated {
    coderefineryReports.each { report -> report.configure { mustRunAfter(coderefineryTests) } }
    coderefineryTests.each { test -> test.finalizedBy(coderefineryReports) }
}
`

// gradleInitScript is the generated JaCoCo init script of the test tasks
// named, their exec file exec and their reports written to the dir
// reports.
func gradleInitScript(tasks []string, reports, exec string) string {
	list := make([]string, len(tasks))
	for i, t := range tasks {
		list[i] = groovyString(t)
	}
	return fmt.Sprintf(gradleInitTemplate, "["+strings.Join(list, ", ")+"]", groovyString(filepath.ToSlash(reports)),
		groovyString(filepath.ToSlash(exec)))
}

// groovyString is s as a single-quoted Groovy string (no interpolation).
func groovyString(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

func wrapGradle(p *plan, argv []string, noCov bool, tests []string) {
	p.tool = "gradle"
	tasks := gradleTestTasks(argv)
	args := gradleSelectArgs(argv, tasks, tests)
	names := []string{}
	for _, t := range tasks {
		if !slices.Contains(names, t.Name) {
			names = append(names, t.Name)
		}
	}
	if !noCov {
		reports := filepath.Join(p.covDir(), "jacoco")
		exec := filepath.Join(p.covDir(), "jacoco.exec")
		p.coverageRep, p.granularity = reports, "branch-count"
		p.cleanup = append(p.cleanup, filepath.Join(reports, "*.xml"), exec) // the agent appends to exec
		if len(names) > 0 {
			script := filepath.Join(p.out, "gradle", "jacoco.gradle")
			text := gradleInitScript(names, reports, exec)
			p.setup(func() error {
				if err := os.MkdirAll(filepath.Dir(script), 0o777); err != nil {
					return err
				}
				return os.WriteFile(script, []byte(text), 0o666)
			})
			args = append(args, "-I", script)
		}
	}
	p.steps = []step{{argv: append(args, "--continue")}}
	p.collect = func() error {
		for _, name := range names {
			results := filepath.Join("build", "test-results", name)
			for _, project := range buildDirs(p.dir, func(dir string) bool { return discover.IsDir(filepath.Join(dir, results)) }) {
				copyGlob(filepath.Join(project, results), "TEST-*.xml", p.results)
			}
		}
		return nil
	}
}
