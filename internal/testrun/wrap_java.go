package testrun

// The JVM family of runner wrapping (docs/design-monorepo.md §5.2): the
// user's mvn / ./mvnw or gradle / ./gradlew command with what the Java plan
// adds to its default command. Maven: Surefire and Failsafe reports of every
// reactor module, JaCoCo's prepare-agent (+ prepare-agent-integration when
// the goals reach the integration tests) and report, the JUnit Platform
// listener with --per-test, -Dtest= / -Dit.test= for a selection. Gradle:
// build/test-results/<task> of every test task the command names, a
// generated JaCoCo init script per test task, --tests for a selection.

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/testplan"
)

// jacocoGoal prefixes the JaCoCo goals measure adds (the version the
// footprint collector's probe map is built against).
const jacocoGoal = "org.jacoco:jacoco-maven-plugin:" + footprint.JacocoVersion + ":"

// WrapJava is the plan of a wrapped mvn or gradle command (inv.Runner.Name):
// one step, the user's argv with measure's arguments, run in inv.Dir. The
// results land in inv.Results, a dir of JUnit files (Collect copies them
// from the build dirs); the JaCoCo XML reports in the dir ModulePlan.Coverage
// names, one per Maven module or Gradle project and test task; generated
// files (the listener, init scripts) under inv.CoverageDir.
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

// mavenArgs is argv (the default `mvn -q test` or the user's command) with
// measure's Maven arguments: JaCoCo's agent goals before argv's first goal
// (an agent set after the tests is never used), the report goal after its
// goals, test failures ignored and, with footprints, the listener. The
// project's own prepare-agent is reused (bug 3 of docs/design-cli.md §6).
// exec, when set, is the one exec file every agent of the run writes and
// the report reads (a reactor's modules and the integration tests share
// it); with footprints the listener's exec is that file.
func mavenArgs(p *plan, root string, argv []string, noCov, footprints bool, files footprint.JavaFiles, exec string) []string {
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
	args := append(append(append([]string(nil), argv[:at]...), pre...), argv[at:]...)
	if !noCov {
		report := jacocoGoal + "report"
		if hasOwn {
			report = own.reportGoal()
			p.note = "the project binds JaCoCo's prepare-agent: its agent is reused"
		}
		args = append(args, report)
	}
	args = append(args, "-Dmaven.test.failure.ignore=true", "-Dsurefire.skipAfterFailureCount=0")
	switch {
	case footprints && !noCov:
		args = javaFootprints(p, root, args, own.PropertyName, files)
	case !noCov && exec != "":
		args = append(args, "-Djacoco.destFile="+exec, "-Djacoco.dataFile="+exec)
	}
	return args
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

func wrapMaven(p *plan, root string, argv []string, noCov, footprints bool, tests []string) {
	p.tool = "surefire"
	modules := buildDirs(p.dir, func(dir string) bool { return discover.IsFile(filepath.Join(dir, "pom.xml")) })
	for _, m := range modules {
		for _, reports := range mavenReportDirs {
			p.cleanup = append(p.cleanup, filepath.Join(m, reports, "TEST-*.xml"))
		}
	}
	exec := ""
	if !noCov {
		reports := filepath.Join(p.covDir(), "jacoco")
		exec = filepath.Join(p.covDir(), "jacoco.exec")
		p.coverageRep, p.granularity = reports, "branch-count"
		p.cleanup = append(p.cleanup, filepath.Join(reports, "*.xml"), exec)
		for _, m := range modules {
			p.cleanup = append(p.cleanup, filepath.Join(m, mavenJacocoXML))
		}
	}
	files := footprint.JavaFilesAt(filepath.Join(p.out, "footprints"), p.covDir())
	args := mavenArgs(p, root, argv, noCov, footprints, files, exec)
	p.steps = []step{{argv: append(args, mavenSelectArgs(tests, reachesIntegrationTests(argv))...)}}
	p.collect = func() error {
		for _, m := range modules {
			for _, reports := range mavenReportDirs {
				copyGlob(filepath.Join(m, reports), "TEST-*.xml", p.results)
			}
			if p.coverageRep != "" {
				_ = copyFile(filepath.Join(m, mavenJacocoXML), filepath.Join(p.coverageRep, dirSlug(p.dir, m)+".xml"))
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

// dirSlug names a dir below base in one path segment ("." is "root").
func dirSlug(base, dir string) string {
	rel, err := filepath.Rel(base, dir)
	if err != nil || rel == "." {
		return "root"
	}
	return strings.ReplaceAll(filepath.ToSlash(rel), "/", "__")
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

// gradleInitTemplate applies JaCoCo to every Java project and finalizes the
// test task %[1]s (a Groovy string) with a report whose XML lands in the
// dir %[2]s (Gradle 7+: the reports' required and outputLocation).
const gradleInitTemplate = `// Generated by coderefinery measure (design-monorepo §5.2): JaCoCo for the
// test task %[1]s of every Java project, its XML report in the call's
// coverage dir.
allprojects { p ->
    p.pluginManager.withPlugin('java') {
        p.apply plugin: 'jacoco'
        p.afterEvaluate {
            def test = p.tasks.findByName(%[1]s)
            if (!(test instanceof Test)) {
                return
            }
            def slug = p.path == ':' ? 'root' : p.path.substring(1).replace(':', '__')
            def xmlFile = p.file(%[2]s + '/' + slug + '-' + %[1]s + '.xml')
            def main = p.sourceSets.main
            def report = p.tasks.register('coderefineryJacoco_' + %[1]s, JacocoReport) {
                executionData(test)
                sourceSets(main)
                reports {
                    xml.required = true
                    xml.outputLocation = xmlFile
                    html.required = false
                    csv.required = false
                }
            }
            test.finalizedBy(report)
        }
    }
}
`

// gradleInitScript is the generated JaCoCo init script of one test task,
// its reports written to the dir reports.
func gradleInitScript(task, reports string) string {
	return fmt.Sprintf(gradleInitTemplate, groovyString(task), groovyString(filepath.ToSlash(reports)))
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
		p.coverageRep, p.granularity = reports, "branch-count"
		p.cleanup = append(p.cleanup, filepath.Join(reports, "*.xml"))
		for _, name := range names {
			script := filepath.Join(p.out, "gradle", "jacoco-"+name+".gradle")
			text := gradleInitScript(name, reports)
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
