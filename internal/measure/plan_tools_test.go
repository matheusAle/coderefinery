package measure

// The Maven and Rust families against fake tools on PATH: what they clear
// before a run, what they need for --per-test, and how mutation workers
// build.

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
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

// A Maven run's reports are read after the run: a report a previous run
// left in target/surefire-reports is cleared first, never collected.
func TestWrappedMavenClearsStaleReportsBeforeTheRun(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	writeMode(t, filepath.Join(root, "pom.xml"), "<project/>\n", 0o666)
	writeMode(t, filepath.Join(root, "src", "main", "java", "com", "example", "Calc.java"), "class Calc {}\n", 0o666)
	writeMode(t, filepath.Join(root, "src", "test", "java", "com", "example", "CalcTest.java"), "class CalcTest {}\n", 0o666)
	writeMode(t, filepath.Join(root, "target", "surefire-reports", "TEST-stale.Old.xml"), "<testsuite name='stale'><testcase classname='stale.Old' name='gone'/></testsuite>", 0o666)
	fakeTools(t, map[string]string{"mvn": `echo "mvn $*" >> mvn.args
mkdir -p target/surefire-reports
cp "` + resultSample(t, "surefire") + `"/TEST-*.xml target/surefire-reports/`})
	r := runFamily(t, jvmInvocation(t, root, ".", "unit", "mvn -q test"), Level{}, runner.Selection{})
	if args, _ := os.ReadFile(filepath.Join(root, "mvn.args")); !strings.HasPrefix(string(args), "mvn -q test ") {
		t.Errorf("mvn args %q", args)
	}
	if r.out.results == nil {
		t.Fatalf("results: %s\n%s", r.out.resultErr, r.log)
	}
	if failing := r.out.results.Failing(); len(failing) != 2 || failing[0] != "src/test/java/com/example/CalcTest.java::CalcTest::explodes" {
		t.Errorf("failing %v", failing)
	}
	for _, id := range caseIDs(r.out.results) {
		if strings.Contains(id, "stale") {
			t.Errorf("a stale report was collected: %s", id)
		}
	}
}

// Maven without javac cannot build the per-test JUnit listener: the plan
// names what to install, and building it writes nothing.
func TestWrappedMavenPerTestWithoutJavacNamesWhatToInstall(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	writeMode(t, filepath.Join(root, "bin", "mvn"), "#!/bin/sh\nexit 0\n", 0o755)
	t.Setenv("PATH", filepath.Join(root, "bin"))
	t.Setenv("JAVA_HOME", "")
	writeMode(t, filepath.Join(root, "pom.xml"), "<project/>\n", 0o666)
	writeMode(t, filepath.Join(root, "src", "main", "java", "shop", "A.java"), "package shop;\nclass A {}\n", 0o666)
	p := familyPlan(jvmInvocation(t, root, ".", "unit", "mvn test"), Level{Coverage: true, PerTest: true}, runner.Selection{})
	if p.Hint != "per-test footprints need javac (a JDK): set JAVA_HOME or put javac on PATH" {
		t.Fatalf("hint %q", p.Hint)
	}
	if _, err := os.Stat(filepath.Join(root, ".coderefinery")); !os.IsNotExist(err) {
		t.Error("planning installs nothing")
	}
}

// Parallel mutation workers never share a cargo build dir: the call's
// mutant command points CARGO_TARGET_DIR into the worker, whatever the
// environment or a .cargo/config target-dir say.
func TestRustMutantsBuildInTheWorkersOwnTargetDir(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	writeMode(t, filepath.Join(root, "Cargo.toml"), "[package]\nname='calc'\n", 0o666)
	writeMode(t, filepath.Join(root, "src", "lib.rs"), "fn a() {}\n", 0o666)
	fakeTools(t, map[string]string{"cargo": "exit 0", "cargo-nextest": "exit 0", "cargo-llvm-cov": "exit 0"})
	for _, shared := range []string{"", "/shared/target"} {
		t.Setenv("CARGO_TARGET_DIR", shared)
		m := callMutate(callInvocation(root, &Call{Project: ".", Suite: "test", Command: []string{"cargo", "nextest", "run"}}))
		w1 := m.Command("/w/1/crate", "/w/1/crate/.coderefinery/results.xml", nil)
		w2 := m.Command("/w/2/crate", "/w/2/crate/.coderefinery/results.xml", nil)
		if !reflect.DeepEqual(w1.Env, []string{"CARGO_TARGET_DIR=/w/1/crate/target"}) || !reflect.DeepEqual(w2.Env, []string{"CARGO_TARGET_DIR=/w/2/crate/target"}) {
			t.Errorf("CARGO_TARGET_DIR=%q: worker envs %v %v", shared, w1.Env, w2.Env)
		}
		if strings.Join(w1.Argv[:3], " ") != "cargo nextest run" {
			t.Errorf("argv %v", w1.Argv)
		}
	}
}
