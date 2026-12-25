package testrun

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// mavenRepo is a reactor at root (aggregator, groupId g, version 1.0)
// with modules core, app (depends on core) and tools/cli (depends on app),
// and a local repository under root/m2 holding the artifacts installed.
func mavenRepo(t *testing.T, installed ...string) (root, repo string) {
	t.Helper()
	root = discover.Resolve(t.TempDir())
	testutil.WriteFile(t, filepath.Join(root, "pom.xml"), `<project xmlns="http://maven.apache.org/POM/4.0.0">
  <groupId>g</groupId><artifactId>parent</artifactId><version>1.0</version><packaging>pom</packaging>
  <modules><module>core</module><module>app</module><module>tools/cli</module></modules>
  <dependencyManagement><dependencies><dependency><groupId>g</groupId><artifactId>app</artifactId><version>1.0</version></dependency></dependencies></dependencyManagement>
</project>`)
	module := func(dir, artifact, deps string) {
		testutil.WriteFile(t, filepath.Join(root, dir, "pom.xml"), `<project xmlns="http://maven.apache.org/POM/4.0.0">
  <parent><groupId>g</groupId><artifactId>parent</artifactId><version>1.0</version></parent>
  <artifactId>`+artifact+`</artifactId>
  <dependencies>`+deps+`<dependency><groupId>org.junit.jupiter</groupId><artifactId>junit-jupiter</artifactId></dependency></dependencies>
</project>`)
	}
	module("core", "core", "")
	module("app", "app", "<dependency><groupId>${project.groupId}</groupId><artifactId>core</artifactId></dependency>")
	module(filepath.Join("tools", "cli"), "cli", "<dependency><groupId>g</groupId><artifactId>app</artifactId></dependency>")
	repo = filepath.Join(root, "m2")
	for _, a := range installed {
		testutil.WriteFile(t, filepath.Join(repo, "g", a, "1.0", a+"-1.0.pom"), "<project/>")
	}
	t.Setenv("MAVEN_ARGS", "")
	t.Setenv("MAVEN_OPTS", "-Dmaven.repo.local="+repo)
	return root, repo
}

// The reactor a command builds is its -f POM's dir (a dir names its
// pom.xml), else the dir it runs in; one outside the root is not taken.
func TestMavenReactorIsTheDirOfTheFilePOM(t *testing.T) {
	root, _ := mavenRepo(t)
	app := filepath.Join(root, "app")
	cases := map[string]string{
		"mvn -o test":                       app,
		"mvn -o -f ../pom.xml -pl app test": root,
		"mvn --file .. test":                root,
		"mvn --file=../pom.xml test":        root,
		"mvn -f " + root + "/core test":     filepath.Join(root, "core"),
		"mvn -f ../../pom.xml test":         app, // outside the root
	}
	for command, want := range cases {
		if got := mavenReactor(root, app, strings.Fields(command)); got != want {
			t.Errorf("%s: %s, want %s", command, got, want)
		}
	}
}

// A collected report's name gives back its module dir; a Gradle report's
// name gives none that resolves.
func TestJacocoReportNamesRoundTripTheModuleDir(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	for _, rel := range []string{".", "core", "services/api", "a b/c%d"} {
		name := JacocoReportName(root, filepath.Join(root, filepath.FromSlash(rel)))
		if strings.Contains(strings.TrimSuffix(name, ".xml"), "/") || !strings.HasSuffix(name, ".xml") {
			t.Errorf("%s: %q is not one file name", rel, name)
		}
		if got := JacocoReportModule(filepath.Join("/raw/jacoco", name)); got != rel {
			t.Errorf("%s: %q reads back %q", rel, name, got)
		}
	}
	if got := JacocoReportModule("..%2F..%2Fetc.xml"); got != "" {
		t.Errorf("a name leaving the root: %q", got)
	}
	// smoke: the two names of the fixture's reactor
	if a, c := JacocoReportName(root, filepath.Join(root, "app")), JacocoReportName(root, filepath.Join(root, "core")); a != "app.xml" || c != "core.xml" {
		t.Errorf("%q %q", a, c)
	}
}
