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
	if want := append(append([]string(nil), mavenRun...), files.MavenArgsFor("shop.*", "")...); !reflect.DeepEqual(p.steps[0].argv, want) {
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

// effectivePOM is what `mvn help:effective-pom` prints for a project whose
// parent binds JaCoCo's prepare-agent (commons-cli through commons-parent's
// jacoco profile).
const effectivePOM = `<?xml version="1.0" encoding="UTF-8"?>
<project><build><plugins>
  <plugin><artifactId>maven-surefire-plugin</artifactId><version>3.6.0</version></plugin>
  <plugin><groupId>org.jacoco</groupId><artifactId>jacoco-maven-plugin</artifactId><version>0.8.16</version>
    <executions>
      <execution><id>prepare-agent</id><phase>process-test-classes</phase><goals><goal>prepare-agent</goal></goals>
        <configuration><exclClassLoaders>x</exclClassLoaders>%s</configuration></execution>
      <execution><id>report</id><phase>site</phase><goals><goal>report</goal></goals></execution>
    </executions></plugin>
</plugins><pluginManagement><plugins><plugin><artifactId>jacoco-maven-plugin</artifactId><version>9</version></plugin></plugins></pluginManagement></build></project>
`

// Bug 3 of docs/design-cli.md §6: with the project's own prepare-agent the
// test JVM got two agents of different versions (no results) unless
// MAVEN_ARGS='-P!jacoco'. The plan now reuses the project's agent: no
// prepare-agent goal of ours, the report at the agent's version, the
// footprint listener composed into the same argLine.
func TestJavaPlanReusesTheProjectsOwnJacocoAgent(t *testing.T) {
	root, m := mavenModule(t, false)
	repo := filepath.Join(root, "m2")
	t.Setenv("MAVEN_OPTS", "-Xmx1g -Dmaven.repo.local="+repo)
	t.Setenv("MAVEN_ARGS", "")
	write(t, filepath.Join(root, "pom.xml"), "<project><parent><groupId>org.apache.commons</groupId><artifactId>commons-parent</artifactId><version>107</version></parent></project>\n", 0o666)
	write(t, filepath.Join(repo, "org", "apache", "commons", "commons-parent", "107", "commons-parent-107.pom"),
		"<project><profiles><profile><id>jacoco</id><build><plugins><plugin><artifactId>jacoco-maven-plugin</artifactId></plugin></plugins></build></profile></profiles></project>\n", 0o666)
	effective := func(config string) {
		write(t, filepath.Join(root, "effective.xml"), strings.Replace(effectivePOM, "%s", config, 1), 0o666)
		write(t, filepath.Join(root, "bin", "mvn"), "#!/bin/sh\ncase \"$*\" in *help:effective-pom*) /bin/cat "+filepath.Join(root, "effective.xml")+";; esac\nexit 0\n", 0o755)
	}
	effective("")
	p := preparedPlan(t, root, m, Options{Footprints: true})
	files := footprint.NewJavaFiles(p.out)
	want := append([]string{"mvn", "-q", "test", "org.jacoco:jacoco-maven-plugin:0.8.16:report", "-Dmaven.test.failure.ignore=true",
		"-Dsurefire.skipAfterFailureCount=0"}, files.MavenArgsFor("shop.*", "")...)
	if p.hint != "" || !reflect.DeepEqual(p.steps[0].argv, want) {
		t.Fatalf("argv:\n got %q\nwant %q", p.steps[0].argv, want)
	}
	if p.note != "the project binds JaCoCo's prepare-agent: its agent is reused" {
		t.Errorf("note %q", p.note)
	}
	// an execution that names its own property: the argLine reads that one
	effective("<propertyName>jacocoArgLine</propertyName>")
	p = preparedPlan(t, root, m, Options{Footprints: true})
	if got := strings.Join(p.steps[0].argv, " "); !strings.Contains(got, "-DargLine=@{jacocoArgLine},includes=shop.*") {
		t.Errorf("explicit propertyName: %s", got)
	}
	// a skipped execution, or a POM chain without the plugin: ours, as before
	effective("<skip>true</skip>")
	if p := preparedPlan(t, root, m, Options{}); !reflect.DeepEqual(p.steps[0].argv, mavenRun) || p.note != "" {
		t.Errorf("skipped own agent: %q", p.steps[0].argv)
	}
	write(t, filepath.Join(root, "pom.xml"), "<project/>\n", 0o666)
	effective("")
	if p := preparedPlan(t, root, m, Options{}); !reflect.DeepEqual(p.steps[0].argv, mavenRun) {
		t.Errorf("no jacoco in the POM chain: %q (the probe is skipped)", p.steps[0].argv)
	}
	// smoke: a reactor's <projects> output is read too
	if a, ok := ownAgentIn([]byte("<projects>" + strings.Replace(strings.Replace(effectivePOM, "%s", "", 1), `<?xml version="1.0" encoding="UTF-8"?>`, "", 1) + "</projects>")); !ok || a.Version != "0.8.16" {
		t.Errorf("reactor: %+v %v", a, ok)
	}
}
