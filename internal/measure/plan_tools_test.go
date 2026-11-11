package measure

// The plans that need a tool or plugin name it in one line (Plan.Hint, the
// module's "cannot measure" note), and the Maven and Rust plans run
// their tools as expected, here against fake tools on PATH.

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/testrun"
)

func writeMode(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func resultSample(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("..", "testresult", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// fakeTools puts executables first on PATH (script bodies are /bin/sh).
func fakeTools(t *testing.T, tools map[string]string) {
	t.Helper()
	bin := filepath.Join(discover.Resolve(t.TempDir()), "bin")
	for name, body := range tools {
		writeMode(t, filepath.Join(bin, name), "#!/bin/sh\n"+body+"\n", 0o755)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestPlansNameTheMissingToolInOneLine(t *testing.T) {
	cases := map[string]struct {
		lang  string
		files map[string]string
		hint  string
	}{
		"jest": {"typescript", map[string]string{"package.json": `{"scripts":{"test":"jest --ci"}}`, "lib/a.js": "x\n"},
			"install jest-junit: npm i -D jest-junit"},
		"mocha": {"typescript", map[string]string{"package.json": `{"scripts":{"test":"mocha"}}`, "lib/a.js": "x\n", "node_modules/mocha-junit-reporter/package.json": "{}"},
			"install c8: npm i -D c8"},
		"vitest": {"typescript", map[string]string{"package.json": `{"scripts":{"test":"vitest run"}}`, "src/a.ts": "x\n", "node_modules/vitest/package.json": `{"version":"3.2.7"}`},
			"install the Vitest coverage provider: npm i -D @vitest/coverage-v8@3.2.7"},
		"gradle": {"java", map[string]string{"build.gradle": "plugins { id 'java' }\n", "gradlew": "#!/bin/sh\n", "src/main/java/A.java": "class A {}\n"},
			"apply the jacoco plugin to get coverage, or pass --no-coverage"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			root := discover.Resolve(t.TempDir())
			for p, text := range c.files {
				mode := os.FileMode(0o666)
				if strings.HasPrefix(text, "#!") {
					mode = 0o755
				}
				writeMode(t, filepath.Join(root, p), text, mode)
			}
			l, _ := Lookup(c.lang)
			p, err := l.Plan(planEnv(root, c.lang, ".", Level{Coverage: true}))
			if err != nil || p.Hint != c.hint {
				t.Fatalf("hint %q (%v), want %q", p.Hint, err, c.hint)
			}
		})
	}
	t.Run("rust", func(t *testing.T) {
		root := discover.Resolve(t.TempDir())
		writeMode(t, filepath.Join(root, "Cargo.toml"), "[package]\nname='calc'\n", 0o666)
		writeMode(t, filepath.Join(root, "src", "lib.rs"), "fn a() {}\n", 0o666)
		t.Setenv("PATH", "/usr/bin:/bin")
		l, _ := Lookup("rust")
		if p, err := l.Plan(planEnv(root, "rust", ".", Level{Coverage: true})); err != nil || p.Hint != "install cargo-nextest: cargo install cargo-nextest --locked" {
			t.Fatalf("hint %q (%v)", p.Hint, err)
		}
	})
}

func TestMavenPlanCollectsSurefireReports(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	writeMode(t, filepath.Join(root, "pom.xml"), "<project/>\n", 0o666)
	writeMode(t, filepath.Join(root, "src", "main", "java", "com", "example", "Calc.java"), "class Calc {}\n", 0o666)
	writeMode(t, filepath.Join(root, "src", "test", "java", "com", "example", "CalcTest.java"), "class CalcTest {}\n", 0o666)
	writeMode(t, filepath.Join(root, "target", "surefire-reports", "TEST-stale.Old.xml"), "<testsuite name='stale'><testcase classname='stale.Old' name='gone'/></testsuite>", 0o666)
	fakeTools(t, map[string]string{"mvn": `echo "mvn $*" >> mvn.args
mkdir -p target/surefire-reports target/site/jacoco
cp "` + resultSample(t, "surefire") + `"/TEST-*.xml target/surefire-reports/
echo '<report name="x"/>' > target/site/jacoco/jacoco.xml`})
	l, _ := Lookup("java")
	r := runPlan(t, l, planEnv(root, "java", ".", Level{Coverage: true}))
	args, _ := os.ReadFile(filepath.Join(root, "mvn.args"))
	if !strings.Contains(string(args), "mvn -q org.jacoco:jacoco-maven-plugin:0.8.12:prepare-agent test org.jacoco:jacoco-maven-plugin:0.8.12:report -Dmaven.test.failure.ignore=true -Dsurefire.skipAfterFailureCount=0") {
		t.Errorf("mvn args %q", args)
	}
	if failing := r.run.Failing(); len(failing) != 2 || failing[0] != "src/test/java/com/example/CalcTest.java::CalcTest::explodes" {
		t.Errorf("failing %v (the stale report was cleared first)", failing)
	}
	for _, id := range caseIDs(r.run) {
		if strings.Contains(id, "stale") {
			t.Errorf("a stale report was collected: %s", id)
		}
	}
}

func TestRustPlanRunsNextestWithTheGeneratedProfile(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	writeMode(t, filepath.Join(root, "Cargo.toml"), "[package]\nname='calc'\n", 0o666)
	writeMode(t, filepath.Join(root, "src", "lib.rs"), "fn a() {}\n", 0o666)
	writeMode(t, filepath.Join(root, "tests", "integration.rs"), "#[test] fn checkout_works() {}\n", 0o666)
	fakeTools(t, map[string]string{
		"cargo-nextest":  "exit 0",
		"cargo-llvm-cov": "exit 0",
		"rustc":          `echo "rustc 1.99.1 (fake)"`,
		"cargo": `echo "cargo $*" >> cargo.args
case "$*" in
  *"llvm-cov nextest"*) mkdir -p target/nextest/coderefinery && cp "` + resultSample(t, "nextest-junit.xml") + `" target/nextest/coderefinery/junit.xml; exit 100 ;;
  *--json*) echo '{"data":[]}' > "$5" ;;
  *--lcov*) echo 'TN:' > "$5" ;;
esac`,
	})
	t.Setenv("CARGO_TARGET_DIR", "")
	l, _ := Lookup("rust")
	env := planEnv(root, "rust", ".", Level{Coverage: true})
	r := runPlan(t, l, env)
	args, _ := os.ReadFile(filepath.Join(root, "cargo.args"))
	if !strings.Contains(string(args), "cargo llvm-cov nextest --no-report --workspace --no-fail-fast --no-tests=pass --config-file ") ||
		!strings.Contains(string(args), "nextest.toml --profile coderefinery\n") {
		t.Errorf("cargo calls:\n%s", args)
	}
	cfgs, _ := filepath.Glob(filepath.Join(env.Out, "*", "nextest.toml"))
	if direct, _ := filepath.Glob(filepath.Join(env.Out, "nextest.toml")); len(direct) == 1 {
		cfgs = direct
	}
	if len(cfgs) != 1 {
		t.Fatalf("nextest profiles under %s: %v", env.Out, cfgs)
	}
	if cfg, _ := os.ReadFile(cfgs[0]); string(cfg) != testrun.NextestConfig {
		t.Errorf("profile %q", cfg)
	}
	if !r.failed || len(r.run.Failing()) != 2 || len(caseIDs(r.run)) != 6 {
		t.Errorf("failed %v, cases %v, failing %v", r.failed, caseIDs(r.run), r.run.Failing())
	}
}

// --per-test degrades in one line where no collector exists: Gradle keeps
// level 0 data with a note, Mocha's footprints layer says why it is empty;
// Maven without javac cannot build the JUnit listener and names what to
// install.
func TestPerTestDegradesInOneLineWithoutACollector(t *testing.T) {
	perTest := Level{Coverage: true, PerTest: true}
	t.Run("gradle", func(t *testing.T) {
		root := discover.Resolve(t.TempDir())
		writeMode(t, filepath.Join(root, "gradlew"), "#!/bin/sh\n", 0o755)
		writeMode(t, filepath.Join(root, "build.gradle"), "plugins { id 'jacoco' }\n", 0o666)
		writeMode(t, filepath.Join(root, "src", "main", "java", "A.java"), "class A {}\n", 0o666)
		l, _ := Lookup("java")
		p, err := l.Plan(planEnv(root, "java", ".", perTest))
		if err != nil || p.Hint != "" || p.Tool != "gradle" || p.Footprints != nil ||
			!strings.Contains(p.Note, "Gradle has no per-test collector yet (Maven has one): level 0 data only") {
			t.Fatalf("plan %+v (%v)", p, err)
		}
	})
	t.Run("mocha", func(t *testing.T) {
		root := discover.Resolve(t.TempDir())
		writeMode(t, filepath.Join(root, "package.json"), `{"scripts":{"test":"mocha"}}`, 0o666)
		for name, version := range map[string]string{"mocha-junit-reporter": "2.2.1", "c8": "10.1.3"} {
			writeMode(t, filepath.Join(root, "node_modules", name, "package.json"), `{"version":"`+version+`"}`, 0o666)
		}
		writeMode(t, filepath.Join(root, "src", "a.ts"), "export const a = 1;\n", 0o666)
		l, _ := Lookup("typescript")
		p, err := l.Plan(planEnv(root, "typescript", ".", perTest))
		if err != nil || p.Hint != "" || p.Tool != "mocha" || p.Footprints == nil {
			t.Fatalf("plan %+v (%v)", p, err)
		}
		// the footprints layer is stored as an error with this one line
		if doc, err := p.Footprints(); doc != nil || err == nil || err.Error() != "mocha has no per-test collector yet (Jest and Vitest have one)" {
			t.Fatalf("footprints %v %v", doc, err)
		}
	})
	t.Run("maven without javac", func(t *testing.T) {
		root := discover.Resolve(t.TempDir())
		bin := filepath.Join(root, "bin")
		writeMode(t, filepath.Join(bin, "mvn"), "#!/bin/sh\nexit 0\n", 0o755)
		t.Setenv("PATH", bin)
		t.Setenv("JAVA_HOME", "")
		writeMode(t, filepath.Join(root, "pom.xml"), "<project/>\n", 0o666)
		writeMode(t, filepath.Join(root, "src", "main", "java", "shop", "A.java"), "package shop;\nclass A {}\n", 0o666)
		l, _ := Lookup("java")
		p, err := l.Plan(planEnv(root, "java", ".", perTest))
		if err != nil || p.Hint != "per-test footprints need javac (a JDK): set JAVA_HOME or put javac on PATH" {
			t.Fatalf("hint %q (%v)", p.Hint, err)
		}
		if _, err := os.Stat(filepath.Join(root, ".coderefinery")); !os.IsNotExist(err) {
			t.Error("planning installs nothing")
		}
	})
}

// Parallel mutation workers never share a cargo build dir: the mutant
// command points CARGO_TARGET_DIR into the worker, whatever the
// environment or a .cargo/config target-dir say.
func TestRustMutantsBuildInTheWorkersOwnTargetDir(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	writeMode(t, filepath.Join(root, "Cargo.toml"), "[package]\nname='calc'\n", 0o666)
	writeMode(t, filepath.Join(root, "src", "lib.rs"), "fn a() {}\n", 0o666)
	fakeTools(t, map[string]string{"cargo-nextest": "exit 0", "cargo-llvm-cov": "exit 0"})
	for _, shared := range []string{"", "/shared/target"} {
		t.Setenv("CARGO_TARGET_DIR", shared)
		l, _ := Lookup("rust")
		p, err := l.Plan(planEnv(root, "rust", ".", Level{Coverage: true}))
		if err != nil || p.Hint != "" || p.Mutate == nil {
			t.Fatalf("plan %+v (%v)", p, err)
		}
		w1 := p.Mutate.Command("/w/1/crate", "", nil)
		w2 := p.Mutate.Command("/w/2/crate", "", nil)
		if !reflect.DeepEqual(w1.Env, []string{"CARGO_TARGET_DIR=/w/1/crate/target"}) || !reflect.DeepEqual(w2.Env, []string{"CARGO_TARGET_DIR=/w/2/crate/target"}) {
			t.Errorf("CARGO_TARGET_DIR=%q: worker envs %v %v", shared, w1.Env, w2.Env)
		}
		if strings.Join(w1.Argv[:3], " ") != "cargo nextest run" {
			t.Errorf("argv %v", w1.Argv)
		}
	}
}

// A Gradle module's mutants run Gradle (never Maven), with the test task
// forced to run and its JUnit reports read from build/test-results/test.
func TestGradleMutantsRunGradle(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	writeMode(t, filepath.Join(root, "gradlew"), "#!/bin/sh\n", 0o755)
	writeMode(t, filepath.Join(root, "build.gradle"), "plugins { id 'jacoco' }\n", 0o666)
	writeMode(t, filepath.Join(root, "src", "main", "java", "A.java"), "class A {}\n", 0o666)
	l, _ := Lookup("java")
	p, err := l.Plan(planEnv(root, "java", ".", Level{Coverage: true}))
	if err != nil || p.Hint != "" || p.Tool != "gradle" || p.Mutate == nil {
		t.Fatalf("plan %+v (%v)", p, err)
	}
	c := p.Mutate.Command("/w/1", "/w/1/.coderefinery/results.xml", []string{"src/test/java/ATest.java::ATest::x"})
	if !reflect.DeepEqual(c.Argv, []string{"./gradlew", "cleanTest", "test", "--continue"}) || p.Mutate.Tool != "gradle" ||
		p.Mutate.ReportDir != filepath.Join("build", "test-results", "test") || p.Mutate.Selects {
		t.Errorf("mutant command %+v %+v", c, p.Mutate)
	}
}
