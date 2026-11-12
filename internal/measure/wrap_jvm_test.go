package measure

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/testresult"
	"github.com/matheusAle/coderefinery/internal/testutil"
)

const jacoco = "org.jacoco:jacoco-maven-plugin:0.8.12:"

// jvmProject is a Maven and Gradle project in a temp dir with stand-in
// mvn, gradle and javac first on PATH, ./mvnw and ./gradlew in the
// project; each stand-in appends its argv to <root>/calls.log.
func jvmProject(t *testing.T, pom string) string {
	t.Helper()
	root := discover.Resolve(t.TempDir())
	log := filepath.Join(root, "calls.log")
	stub := "#!/bin/sh\necho \"$0 $*\" >> " + log + "\nexit 0\n"
	for _, tool := range []string{"bin/mvn", "bin/gradle", "bin/javac", "mvnw", "gradlew"} {
		writeMode(t, filepath.Join(root, tool), stub, 0o755)
	}
	t.Setenv("PATH", filepath.Join(root, "bin"))
	t.Setenv("JAVA_HOME", "")
	testutil.WriteFile(t, filepath.Join(root, "pom.xml"), pom)
	testutil.WriteFile(t, filepath.Join(root, "src", "main", "java", "shop", "A.java"), "package shop;\nclass A {}\n")
	return root
}

// jvmInvocation is the command recognised and placed in a call's raw dir
// (.coderefinery/work/raw/<project>/<suite>/{results,coverage}).
func jvmInvocation(t *testing.T, root, project, suite, command string) runner.Invocation {
	t.Helper()
	argv := strings.Fields(command)
	r, ok := runner.Recognise(argv)
	if !ok || r.Lang != "java" {
		t.Fatalf("%q is not a JVM command: %+v", command, r)
	}
	slug := strings.ReplaceAll(project, "/", "__")
	if project == "." {
		slug = "root"
	}
	raw := filepath.Join(root, ".coderefinery", "work", "raw", slug, suite)
	return runner.Invocation{Runner: r, Argv: argv, Root: root, Dir: filepath.Join(root, filepath.FromSlash(project)),
		Results: filepath.Join(raw, "results"), CoverageDir: filepath.Join(raw, "coverage")}
}

func TestJvmFamilyIsRegisteredForMavenAndGradle(t *testing.T) {
	root := jvmProject(t, "<project/>")
	for _, command := range []string{"mvn test", "./mvnw test", "gradle test", "./gradlew test"} {
		inv := jvmInvocation(t, root, ".", "unit", command)
		argv, env := inv.Wrap(runner.Level{}, runner.Selection{})
		if env != nil || len(argv) <= 2 || argv[0] != inv.Argv[0] {
			t.Errorf("%s: a registered family wraps it, without the env contract: %q %q", command, argv, env)
		}
	}
	// smoke: an opaque command still gets the env contract
	inv := runner.Invocation{Runner: runner.Runner{Name: runner.Opaque}, Argv: []string{"make", "test"}, Results: "r"}
	if _, env := inv.Wrap(runner.Level{}, runner.Selection{}); !reflect.DeepEqual(env, []string{"CODEREFINERY_RESULTS=r"}) {
		t.Errorf("opaque env %q", env)
	}
}

// What measure appends to a Maven command per level and selection
// (design-monorepo §5.2): the user's words first and in order, JaCoCo's
// agent goals before the first goal.
func TestWrapMavenAppendsReportsCoverageListenerAndSelection(t *testing.T) {
	root := jvmProject(t, "<project/>")
	cov := filepath.Join(root, ".coderefinery", "work", "raw", "root", "unit", "coverage")
	if err := os.MkdirAll(filepath.Dir(cov), 0o777); err != nil {
		t.Fatal(err)
	}
	ignore := []string{"-Dmaven.test.failure.ignore=true", "-Dsurefire.skipAfterFailureCount=0"}
	exec := []string{"-Djacoco.destFile=" + cov + "/jacoco.exec", "-Djacoco.dataFile=" + cov + "/jacoco.exec"}
	listener := []string{"-Djacoco.propertyName=coderefineryAgent",
		`-DargLine=@{coderefineryAgent},includes=shop.* "-Dcoderefinery.footprints.dir=` + cov + `" -Djunit.jupiter.execution.parallel.enabled=false`,
		"-Dmaven.test.additionalClasspath=" + cov + "/footprints/classes"}
	unit := "app/src/test/java/mono/app/PricingTest.java::PricingTest::priceAppliesADiscount"
	it := "app/src/test/java/mono/app/CheckoutIT.java::CheckoutIT::checkoutAddsTheLines"
	cat := func(parts ...[]string) []string {
		var out []string
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}
	w := func(s ...string) []string { return s }
	cases := []struct {
		name    string
		command string
		level   runner.Level
		tests   []string
		argv    []string
		env     []string
	}{
		{"results only, behind ./mvnw, the user's flags kept", "./mvnw -o -q -pl core test", runner.Level{}, nil,
			cat(w("./mvnw", "-o", "-q", "-pl", "core", "test"), ignore), nil},
		{"coverage: the agent before the first goal, the report after the user's words", "CI=1 mvn -o -q -pl app -am test -Dtest=PricingTest",
			runner.Level{Coverage: true}, nil,
			cat(w("mvn", "-o", "-q", "-pl", "app", "-am", jacoco+"prepare-agent", "test", "-Dtest=PricingTest", jacoco+"report"), ignore, exec),
			[]string{"CI=1"}},
		{"coverage reaching verify: the integration agent too", "mvn -o -f pom.xml verify", runner.Level{Coverage: true}, nil,
			cat(w("mvn", "-o", "-f", "pom.xml", jacoco+"prepare-agent", jacoco+"prepare-agent-integration", "verify", jacoco+"report"), ignore, exec), nil},
		{"per-test: the listener and its exec", "mvn -q test", runner.Level{Coverage: true, PerTest: true}, nil,
			cat(w("mvn", "-q", jacoco+"prepare-agent", "test", jacoco+"report"), ignore, listener, exec), nil},
		{"selection: methods of the selected tests, after the user's -Dtest", "mvn -q test -Dtest=PricingTest", runner.Level{}, []string{unit},
			cat(w("mvn", "-q", "test", "-Dtest=PricingTest"), ignore, w("-Dtest=PricingTest#priceAppliesADiscount", "-Dsurefire.failIfNoSpecifiedTests=false")), nil},
		{"selection reaching verify: Failsafe's classes to -Dit.test", "mvn -o verify", runner.Level{}, []string{unit, it},
			cat(w("mvn", "-o", "verify"), ignore, w("-Dtest=PricingTest#priceAppliesADiscount", "-Dsurefire.failIfNoSpecifiedTests=false",
				"-Dit.test=CheckoutIT#checkoutAddsTheLines", "-Dfailsafe.failIfNoSpecifiedTests=false")), nil},
		{"selection of integration tests only: Surefire runs none", "mvn -o verify", runner.Level{}, []string{it},
			cat(w("mvn", "-o", "verify"), ignore, w("-Dtest=CodeRefineryNoSelectedTest", "-Dsurefire.failIfNoSpecifiedTests=false",
				"-Dit.test=CheckoutIT#checkoutAddsTheLines", "-Dfailsafe.failIfNoSpecifiedTests=false")), nil},
	}
	for _, c := range cases {
		inv := jvmInvocation(t, root, ".", "unit", c.command)
		argv, env := inv.Wrap(c.level, runner.Selection{Tests: c.tests})
		if !reflect.DeepEqual(argv, c.argv) || !reflect.DeepEqual(env, c.env) {
			t.Errorf("%s:\n got %q %q\nwant %q %q", c.name, argv, env, c.argv, c.env)
		}
		// smoke: every word the user typed is still there, in order
		if user := inv.Argv[len(inv.Argv)-1]; !strings.Contains(strings.Join(argv, " "), user) {
			t.Errorf("%s: lost %q", c.name, user)
		}
	}
}

// Bug 3 of design-cli §6 on a wrapped command: the project's own
// prepare-agent is reused, the probe asked with the user's options.
func TestWrapMavenReusesTheProjectsOwnAgentProbedWithTheUsersOptions(t *testing.T) {
	root := jvmProject(t, "<project><build><plugins><plugin><artifactId>jacoco-maven-plugin</artifactId></plugin></plugins></build></project>")
	effective := testutil.WriteFile(t, filepath.Join(root, "effective.xml"), effectivePOMForWrap)
	writeMode(t, filepath.Join(root, "bin", "mvn"), "#!/bin/sh\necho \"$0 $*\" >> "+filepath.Join(root, "calls.log")+
		"\ncase \"$*\" in *help:effective-pom*) /bin/cat "+effective+";; esac\nexit 0\n", 0o755)
	inv := jvmInvocation(t, root, ".", "unit", "mvn -o -pl app -am test")
	p := javaWrapPlan(inv, runner.Level{Coverage: true}, runner.Selection{})
	cov := inv.CoverageDir
	want := []string{"mvn", "-o", "-pl", "app", "-am", "test", "org.jacoco:jacoco-maven-plugin:0.8.16:report",
		"-Dmaven.test.failure.ignore=true", "-Dsurefire.skipAfterFailureCount=0", "-Djacoco.destFile=" + cov + "/jacoco.exec", "-Djacoco.dataFile=" + cov + "/jacoco.exec"}
	if !reflect.DeepEqual(p.Steps[0].Argv, want) || p.Note != "the project binds JaCoCo's prepare-agent: its agent is reused" {
		t.Errorf("argv %q note %q", p.Steps[0].Argv, p.Note)
	}
	calls, _ := os.ReadFile(filepath.Join(root, "calls.log"))
	if probe := strings.TrimSpace(string(calls)); probe != filepath.Join(root, "bin", "mvn")+" -o -pl app -am -q help:effective-pom -Doutput=/dev/stdout" {
		t.Errorf("probe %q", probe)
	}
	// smoke: the plan reads JaCoCo from the call's coverage dir
	if p.Tool != "surefire" || p.Results != inv.Results || p.Coverage == nil || p.Footprints != nil {
		t.Errorf("plan %+v", p)
	}
}

const effectivePOMForWrap = `<?xml version="1.0" encoding="UTF-8"?>
<project><build><plugins>
  <plugin><groupId>org.jacoco</groupId><artifactId>jacoco-maven-plugin</artifactId><version>0.8.16</version>
    <executions><execution><id>agent</id><goals><goal>prepare-agent</goal></goals><configuration/></execution></executions></plugin>
</plugins></build></project>
`

// What measure appends to a Gradle command (design-monorepo §5.2). Gradle
// is not installed here: these are argv tests, the run itself is not.
func TestWrapGradleAppendsInitScriptsPerTestTaskAndTestsFilters(t *testing.T) {
	root := jvmProject(t, "<project/>")
	cov := filepath.Join(root, ".coderefinery", "work", "raw", "root", "unit", "coverage")
	init := func(task string) []string { return []string{"-I", cov + "/gradle/jacoco-" + task + ".gradle"} }
	unit := "app/src/test/java/mono/app/PricingTest.java::PricingTest::priceAppliesADiscount"
	it := "app/src/integrationTest/java/mono/app/CheckoutIT.java::CheckoutIT::checkoutAddsTheLines"
	cases := []struct {
		name    string
		command string
		level   runner.Level
		tests   []string
		argv    string
	}{
		{"results only, behind ./gradlew", "./gradlew :app:integrationTest test --offline", runner.Level{}, nil,
			"./gradlew :app:integrationTest test --offline --continue"},
		{"coverage: one init script per test task", "./gradlew :app:integrationTest test", runner.Level{Coverage: true}, nil,
			"./gradlew :app:integrationTest test " + strings.Join(append(init("integrationTest"), init("test")...), " ") + " --continue"},
		{"coverage of check: its test task", "gradle check -x javadoc", runner.Level{Coverage: true}, nil,
			"gradle check -x javadoc " + strings.Join(init("test"), " ") + " --continue"},
		{"per-test: no collector, level 0 flags", "gradle test", runner.Level{Coverage: true, PerTest: true}, nil,
			"gradle test " + strings.Join(init("test"), " ") + " --continue"},
		{"selection: each task its source set's tests", "./gradlew test integrationTest --offline", runner.Level{}, []string{unit, it},
			"./gradlew test --tests PricingTest.priceAppliesADiscount integrationTest --tests CheckoutIT.checkoutAddsTheLines --offline --continue"},
		{"selection: a task with none of them is excluded", "./gradlew test integrationTest", runner.Level{}, []string{unit},
			"./gradlew test --tests PricingTest.priceAppliesADiscount integrationTest -x integrationTest --continue"},
		{"selection through check: its test task named with the filters", "gradle :app:check", runner.Level{}, []string{unit},
			"gradle :app:check :app:test --tests PricingTest.priceAppliesADiscount --continue"},
	}
	for _, c := range cases {
		inv := jvmInvocation(t, root, ".", "unit", c.command)
		argv, env := inv.Wrap(c.level, runner.Selection{Tests: c.tests})
		if got := strings.Join(argv, " "); got != c.argv || env != nil {
			t.Errorf("%s:\n got %s %q\nwant %s", c.name, got, env, c.argv)
		}
		// smoke: the user's first words lead
		if !reflect.DeepEqual(argv[:2], inv.Argv[:2]) {
			t.Errorf("%s: %q", c.name, argv)
		}
	}
}

// F2: a Gradle call reads build/test-results/<task> of every test task it
// names, in every project, and nothing of a task it does not name; the
// generated JaCoCo init scripts are written by Prepare. Gradle is not
// installed here: the build dirs are written as Gradle would.
func TestGradleReadsEveryNamedTestTask(t *testing.T) {
	root := jvmProject(t, "<project/>")
	junit := func(dir, class, name string) {
		testutil.WriteFile(t, filepath.Join(root, dir, "TEST-"+class+".xml"), `<?xml version="1.0"?>
<testsuite name="`+class+`" tests="1"><testcase classname="`+class+`" name="`+name+`()" time="0.01"/></testsuite>`)
	}
	testutil.WriteFile(t, filepath.Join(root, "app", "src", "test", "java", "mono", "app", "PricingTest.java"), "package mono.app;\n")
	testutil.WriteFile(t, filepath.Join(root, "app", "src", "integrationTest", "java", "mono", "app", "CheckoutIT.java"), "package mono.app;\n")
	testutil.WriteFile(t, filepath.Join(root, "src", "test", "java", "shop", "ATest.java"), "package shop;\n")
	testutil.WriteFile(t, filepath.Join(root, "app", "src", "functionalTest", "java", "mono", "app", "FlowTest.java"), "package mono.app;\n")
	inv := jvmInvocation(t, root, ".", "unit", "./gradlew test :app:integrationTest")
	p := javaWrapPlan(inv, runner.Level{Coverage: true, PerTest: true}, runner.Selection{})
	if err := p.Prepare(); err != nil {
		t.Fatal(err)
	}
	junit("build/test-results/test", "shop.ATest", "a")
	junit("app/build/test-results/test", "mono.app.PricingTest", "priceAppliesADiscount")
	junit("app/build/test-results/integrationTest", "mono.app.CheckoutIT", "checkoutAddsTheLines")
	junit("app/build/test-results/functionalTest", "mono.app.FlowTest", "flows")
	if err := p.Collect(); err != nil {
		t.Fatal(err)
	}
	run, err := testresult.Load(p.Results, inv.Dir, p.Tool)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"app/src/integrationTest/java/mono/app/CheckoutIT.java::CheckoutIT::checkoutAddsTheLines",
		"app/src/test/java/mono/app/PricingTest.java::PricingTest::priceAppliesADiscount", "src/test/java/shop/ATest.java::ATest::a"}
	if got := sortedIDs(run); !reflect.DeepEqual(got, want) {
		t.Errorf("ids %q", got)
	}
	for _, task := range []string{"test", "integrationTest"} {
		script, err := os.ReadFile(filepath.Join(inv.CoverageDir, "gradle", "jacoco-"+task+".gradle"))
		if err != nil || !strings.Contains(string(script), "p.tasks.findByName('"+task+"')") ||
			!strings.Contains(string(script), "p.file('"+filepath.ToSlash(inv.CoverageDir)+"/jacoco' + '/' + slug + '-' + '"+task+"' + '.xml')") {
			t.Errorf("init script of %s: %v\n%s", task, err, script)
		}
	}
	if p.Footprints != nil || p.Note != "Gradle has no per-test collector yet (Maven has one): level 0 data only" || p.Tool != "gradle" {
		t.Errorf("per-test on Gradle: %q", p.Note)
	}
	// smoke: the other task's results stayed out
	if entries, _ := os.ReadDir(p.Results); len(entries) != 3 {
		t.Errorf("results dir holds %d files", len(entries))
	}
}

func sortedIDs(r *testresult.Run) []string {
	ids := caseIDs(r)
	sort.Strings(ids)
	return ids
}

// mavenSuite runs one of fixtures/monorepo-java's suites (README) wrapped,
// from the reactor root.
func mavenSuite(t *testing.T, root, suite, command string, level runner.Level, tests ...string) planRun {
	t.Helper()
	inv := jvmInvocation(t, root, ".", suite, command)
	p := javaWrapPlan(inv, level, runner.Selection{Tests: tests})
	if p.Hint != "" {
		t.Skipf("java toolchain not available: %s", p.Hint)
	}
	env := Env{Root: root, Out: filepath.Dir(inv.Results), Module: Module{Lang: "java", Dir: inv.Dir, Rel: "."},
		Level: Level{Coverage: level.Coverage, PerTest: level.PerTest}}
	r := runBuiltPlan(t, p, env)
	if r.failed {
		t.Fatalf("%s failed:\n%s", strings.Join(p.Steps[0].Argv, " "), r.output)
	}
	return r
}

func requireMaven(t *testing.T) {
	t.Helper()
	requireTools(t, "mvn", "javac")
	if os.Getenv("MAVEN_OPTS") == "" && os.Getenv("MAVEN_ARGS") == "" {
		t.Skip("set MAVEN_OPTS=-Dmaven.repo.local=... (the repo's .local/m2) to run Maven offline-friendly")
	}
}

// methodCovered is the instruction counters of a JaCoCo method by file
// suffix and name.
func methodCovered(t *testing.T, cov *Coverage, file, name string) MethodCount {
	t.Helper()
	for _, m := range cov.Methods {
		if strings.HasSuffix(m.File, file) && m.Name == name {
			return m
		}
	}
	t.Fatalf("no method %s.%s in %v", file, name, covKeys(cov))
	return MethodCount{}
}

// The README's three calls of fixtures/monorepo-java, wrapped and run with
// Maven offline: results from Surefire and Failsafe of the reactor, the
// suite's own project coverage. Cross-project coverage (core's toCents by
// app's tests) is P3 (§5.3): app's report names app's classes only.
func TestWrappedMavenMeasuresTheMonorepoJavaSuites(t *testing.T) {
	requireMaven(t)
	root := discover.Resolve(t.TempDir())
	copyProject(t, fixturePath(t, "monorepo-java"), root)
	cov := runner.Level{Coverage: true}

	core := mavenSuite(t, root, "unit", "mvn -o -q -pl core test", cov)
	if got := sortedIDs(core.run); !reflect.DeepEqual(got, []string{
		"core/src/test/java/mono/core/MathXTest.java::MathXTest::clampKeepsAValueInsideTheRange",
		"core/src/test/java/mono/core/MathXTest.java::MathXTest::clampLiftsAValueBelowTheRange",
		"core/src/test/java/mono/core/MathXTest.java::MathXTest::round2KeepsTwoDecimals"}) {
		t.Errorf("core/unit ids %q", got)
	}
	for name, covered := range map[string]bool{"clamp": true, "round2": true, "toCents": false, "percentOf": false} {
		if m := methodCovered(t, core.cov, "core/src/main/java/mono/core/MathX.java", name); (m.Covered > 0) != covered {
			t.Errorf("core/unit %s: %+v (covered %v)", name, m, covered)
		}
	}
	mathx := core.cov.Files["core/src/main/java/mono/core/MathX.java"]
	if mathx == nil || !containsInt(mathx.Hit, 9) || containsInt(mathx.Hit, 12) || !containsInt(mathx.Lines, 12) {
		t.Errorf("core/unit takes clamp's low arm (line 9), not `return hi;` (line 12): %+v", mathx)
	}

	app := mavenSuite(t, root, "unit", "mvn -o -q -pl app -am test -Dtest=PricingTest -Dsurefire.failIfNoSpecifiedTests=false", cov)
	if got := sortedIDs(app.run); !reflect.DeepEqual(got, []string{
		"app/src/test/java/mono/app/PricingTest.java::PricingTest::priceAppliesADiscount",
		"app/src/test/java/mono/app/PricingTest.java::PricingTest::priceCapsTheDiscountAt50Percent",
		"app/src/test/java/mono/app/PricingTest.java::PricingTest::priceInCentsConvertsThePrice"}) {
		t.Errorf("app/unit ids %q", got)
	}
	if m := methodCovered(t, app.cov, "app/src/main/java/mono/app/Checkout.java", "total"); m.Covered != 0 {
		t.Errorf("app/unit misses Checkout.total: %+v", m)
	}
	if m := methodCovered(t, app.cov, "app/src/main/java/mono/app/Pricing.java", "priceInCents"); m.Covered == 0 {
		t.Errorf("app/unit covers Pricing.priceInCents: %+v", m)
	}
	if _, ok := app.cov.Files["core/src/main/java/mono/core/MathX.java"]; ok {
		t.Errorf("core's MathX in app/unit's coverage: cross-project coverage is P3, update this test")
	}

	integration := mavenSuite(t, root, "integration", "mvn -o -q -pl app -am verify -Dtest=NoSuchTest -Dsurefire.failIfNoSpecifiedTests=false "+
		"-Dit.test=CheckoutIT -Dit.failIfNoSpecifiedTests=false", cov)
	if got := sortedIDs(integration.run); !reflect.DeepEqual(got, []string{"app/src/test/java/mono/app/CheckoutIT.java::CheckoutIT::checkoutAddsTheLines"}) {
		t.Errorf("app/integration ids %q", got)
	}
	if m := methodCovered(t, integration.cov, "app/src/main/java/mono/app/Checkout.java", "total"); m.Covered == 0 {
		t.Errorf("only the integration suite covers Checkout.total: %+v", m)
	}
	// smoke: each suite's reports went to its own raw dir
	for _, suite := range []string{"unit", "integration"} {
		if !discover.IsDir(filepath.Join(root, ".coderefinery", "work", "raw", "root", suite, "coverage", "jacoco")) {
			t.Errorf("no coverage reports for %s", suite)
		}
	}
}

// A selection narrows the wrapped run natively: one unit test of app's
// suite; the integration test alone on verify (Surefire then runs none).
func TestWrappedMavenRunsOnlyTheSelectedTests(t *testing.T) {
	requireMaven(t)
	root := discover.Resolve(t.TempDir())
	copyProject(t, fixturePath(t, "monorepo-java"), root)
	unit := "app/src/test/java/mono/app/PricingTest.java::PricingTest::priceCapsTheDiscountAt50Percent"
	r := mavenSuite(t, root, "unit", "mvn -o -q -pl app -am test -Dtest=PricingTest -Dsurefire.failIfNoSpecifiedTests=false", runner.Level{}, unit)
	if got := sortedIDs(r.run); !reflect.DeepEqual(got, []string{unit}) {
		t.Errorf("selected unit run %q", got)
	}
	it := "app/src/test/java/mono/app/CheckoutIT.java::CheckoutIT::checkoutAddsTheLines"
	r = mavenSuite(t, root, "integration", "mvn -o -q -pl app -am verify", runner.Level{}, it)
	if got := sortedIDs(r.run); !reflect.DeepEqual(got, []string{it}) {
		t.Errorf("selected integration run %q", got)
	}
	// smoke: no coverage was asked, none was read
	if r.cov != nil {
		t.Errorf("coverage %+v", r.cov)
	}
}

// --per-test on a wrapped reactor command: the listener's footprints are
// keyed by the Surefire results' ids.
func TestWrappedMavenPerTestFootprintsMatchTheResults(t *testing.T) {
	requireMaven(t)
	root := discover.Resolve(t.TempDir())
	copyProject(t, fixturePath(t, "monorepo-java"), root)
	r := mavenSuite(t, root, "unit", "mvn -o -q -pl app -am test -Dtest=PricingTest -Dsurefire.failIfNoSpecifiedTests=false",
		runner.Level{Coverage: true, PerTest: true})
	ids := sortedIDs(r.run)
	if r.doc == nil || len(ids) != 3 {
		t.Fatalf("footprints %v for %q", r.doc, ids)
	}
	var keys []string
	for id := range r.doc.Tests {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	if !reflect.DeepEqual(keys, ids) {
		t.Errorf("footprint ids %q, results %q", keys, ids)
	}
	cents := r.doc.Tests["app/src/test/java/mono/app/PricingTest.java::PricingTest::priceInCentsConvertsThePrice"]
	if cents == nil || cents.Covered["app/src/main/java/mono/app/Pricing.java"] == nil {
		t.Errorf("priceInCents covers Pricing.java: %+v", cents)
	}
	// smoke: coverage was read from the same run
	if m := methodCovered(t, r.cov, "app/src/main/java/mono/app/Pricing.java", "price"); m.Covered == 0 {
		t.Errorf("price %+v", m)
	}
}

// fixtures/java-footprints (one Maven module): the wrapped default command
// measures what the Java plan measures (the same ids, coverage files and
// footprint tests), as P1 adds the wrap path beside the old one.
func TestWrappedMavenMatchesTheJavaPlanOnJavaFootprints(t *testing.T) {
	requireMaven(t)
	root := discover.Resolve(t.TempDir())
	copyProject(t, fixturePath(t, "java-footprints"), root)
	level := runner.Level{Coverage: true, PerTest: true}
	old := runPlan(t, java{}, planEnv(root, "java", ".", Level{Coverage: true, PerTest: true}))
	wrapped := mavenSuite(t, root, "unit", "mvn -q test", level)
	if got, want := sortedIDs(wrapped.run), sortedIDs(old.run); !reflect.DeepEqual(got, want) || len(got) == 0 {
		t.Errorf("ids\n got %q\nwant %q", got, want)
	}
	if got, want := covKeys(wrapped.cov), covKeys(old.cov); !reflect.DeepEqual(got, want) {
		t.Errorf("coverage files %q, the plan's %q", got, want)
	}
	for _, f := range covKeys(old.cov) {
		if got, want := wrapped.cov.Files[f].Hit, old.cov.Files[f].Hit; !reflect.DeepEqual(got, want) {
			t.Errorf("%s hit %v, the plan's %v", f, got, want)
		}
	}
	if wrapped.doc == nil || len(wrapped.doc.Tests) != len(old.doc.Tests) {
		t.Fatalf("footprints of %d tests, the plan's %d", len(wrapped.doc.Tests), len(old.doc.Tests))
	}
	// smoke: the methods' counters came through the merged reports
	if len(wrapped.cov.Methods) != len(old.cov.Methods) {
		t.Errorf("%d methods, the plan's %d", len(wrapped.cov.Methods), len(old.cov.Methods))
	}
}
