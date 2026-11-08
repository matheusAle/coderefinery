package testrun

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
)

// mavenModule is a Maven project with a stand-in mvn (and javac unless
// noJavac) first on PATH.
func mavenModule(t *testing.T, noJavac bool) (string, module) {
	root := discover.Resolve(t.TempDir())
	bin := filepath.Join(root, "bin")
	write(t, filepath.Join(bin, "mvn"), "#!/bin/sh\nexit 0\n", 0o755)
	if !noJavac {
		write(t, filepath.Join(bin, "javac"), "#!/bin/sh\nexit 0\n", 0o755)
	}
	t.Setenv("PATH", bin)
	t.Setenv("JAVA_HOME", "")
	write(t, filepath.Join(root, "pom.xml"), "<project/>\n", 0o666)
	src := write(t, filepath.Join(root, "src", "main", "java", "shop", "A.java"), "package shop;\nclass A {}\n", 0o666)
	return root, module{language: "java", dir: root, files: []string{src}}
}

var mavenRun = []string{"mvn", "-q", "org.jacoco:jacoco-maven-plugin:0.8.12:prepare-agent", "test",
	"org.jacoco:jacoco-maven-plugin:0.8.12:report", "-Dmaven.test.failure.ignore=true", "-Dsurefire.skipAfterFailureCount=0"}

func TestJavaFootprintsExtendTheMavenRunWithTheListener(t *testing.T) {
	root, m := mavenModule(t, false)
	p := preparedPlan(t, root, m, Options{Footprints: true})
	if p.hint != "" || p.footprints == nil || len(p.steps) != 1 {
		t.Fatalf("plan: hint %q, %d steps", p.hint, len(p.steps))
	}
	files := footprint.NewJavaFiles(p.out)
	if want := append(append([]string(nil), mavenRun...), files.MavenArgs("shop.*")...); !reflect.DeepEqual(p.steps[0].argv, want) {
		t.Errorf("argv:\n got %q\nwant %q", p.steps[0].argv, want)
	}
	if !strings.HasPrefix(files.Classes, filepath.Join(root, ".metrics", "tests", "java")+string(filepath.Separator)) ||
		!discover.IsFile(filepath.Join(files.Classes, "META-INF", "services", "org.junit.platform.launcher.TestExecutionListener")) ||
		!discover.IsFile(filepath.Join(files.Dir, "coderefinery", "footprints", "PerTestListener.java")) {
		t.Error("the listener is written under .metrics, never into the project")
	}
	if !reflect.DeepEqual(p.cleanup[len(p.cleanup)-3:], files.Stale()) || p.granularity != "branch-count" {
		t.Errorf("cleanup %v granularity %s", p.cleanup, p.granularity)
	}
	// smoke: without the flag the plan is today's
	plain := preparedPlan(t, root, m, Options{})
	if !reflect.DeepEqual(plain.steps[0].argv, mavenRun) || plain.footprints != nil || len(plain.cleanup) != 3 {
		t.Errorf("plain plan changed: %q %v", plain.steps[0].argv, plain.cleanup)
	}
}

func TestJavaFootprintsNeedJavac(t *testing.T) {
	root, _ := mavenModule(t, true)
	code, _, stderr := runTest(t, "--root", root, "--footprints")
	if code != 1 || stderr != "per-test footprints need javac (a JDK): set JAVA_HOME or put javac on PATH\n" {
		t.Fatalf("exit %d %q", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(root, ".metrics", "tests", "java", "footprints")); !os.IsNotExist(err) {
		t.Error("nothing is installed without javac")
	}
}

func TestGradleFootprintsAreOneLine(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	write(t, filepath.Join(root, "gradlew"), "#!/bin/sh\n", 0o755)
	write(t, filepath.Join(root, "build.gradle"), "plugins { id 'jacoco' }\n", 0o666)
	src := write(t, filepath.Join(root, "src", "main", "java", "A.java"), "class A {}\n", 0o666)
	p := preparedPlan(t, root, module{language: "java", dir: root, files: []string{src}}, Options{Footprints: true})
	if p.hint != "" || p.tool != "gradle" || p.footprints == nil {
		t.Fatalf("plan: %+v", p)
	}
	var stderr strings.Builder
	rec := RunRecord{Module: ".", Results: "results"}
	if doc := footprints(root, p, &rec, &stderr); doc != nil || rec.Footprints != "" ||
		stderr.String() != "java .: no footprints: Gradle footprints not supported yet (Maven only)\n" {
		t.Errorf("doc %v stderr %q", doc, stderr.String())
	}
	if plain := preparedPlan(t, root, module{language: "java", dir: root, files: []string{src}}, Options{}); plain.footprints != nil {
		t.Error("smoke: a plain Gradle plan has no collector")
	}
}
