package testrun

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
)

// What the command builds: the reactor's modules, narrowed by -pl (dirs or
// [group]:artifact, `!x` left out), widened by -am to their dependencies.
func TestMavenBuiltFollowsPlAndAlsoMake(t *testing.T) {
	root, _ := mavenRepo(t)
	modules := mavenModules(root)
	if len(modules) != 4 || modules[1].artifact != "app" || modules[1].group != "g" || modules[1].version != "1.0" ||
		len(modules[1].deps) != 2 || modules[1].deps[0].ArtifactID != "core" {
		t.Fatalf("modules %+v", modules)
	}
	built := func(reactor, command string) []string {
		var out []string
		for _, m := range modules {
			if mavenBuilt(reactor, strings.Fields(command), modules)[m.dir] {
				rel, _ := discover.RelativeTo(m.dir, root)
				out = append(out, rel)
			}
		}
		return out
	}
	cases := []struct {
		reactor, command string
		want             []string
	}{
		{root, "mvn test", []string{".", "app", "core", "tools/cli"}},
		{root, "mvn -pl app test", []string{"app"}},
		{root, "mvn -pl app -am test", []string{"app", "core"}},
		{root, "mvn --projects :cli --also-make test", []string{"app", "core", "tools/cli"}},
		{root, "mvn -pl g:app,!core,?tools/cli test", []string{"app", "tools/cli"}},
		{filepath.Join(root, "app"), "mvn test", []string{"app"}},
	}
	for _, c := range cases {
		if got := built(c.reactor, c.command); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s (from %s): %q, want %q", c.command, c.reactor, got, c.want)
		}
	}
}

// design-monorepo §9.3: a repo module a built module depends on, left out
// of the reactor and present in the local repository, comes from there:
// measure says so once, in the plan's note. Built through -am, or not
// installed, it is not shadowed.
func TestMavenWarnsWhenTheReposOwnArtifactShadowsTheWorkingTree(t *testing.T) {
	root, repo := mavenRepo(t, "core", "app")
	app := filepath.Join(root, "app")
	shadowed := func(dir, command string) []string {
		argv := strings.Fields(command)
		return mavenShadowed(root, mavenReactor(root, dir, argv), argv)
	}
	if got := shadowed(app, "mvn -o test"); !reflect.DeepEqual(got, []string{"core"}) {
		t.Errorf("app alone: %q", got)
	}
	if got := shadowed(root, "mvn -o -pl tools/cli test"); !reflect.DeepEqual(got, []string{"app"}) {
		t.Errorf("cli alone from the root: %q (core is app's dependency, not cli's)", got)
	}
	for _, command := range []string{"mvn -o -f ../pom.xml -pl app -am test", "mvn -o -f .. test"} {
		if got := shadowed(app, command); got != nil {
			t.Errorf("%s builds core: %q", command, got)
		}
	}
	if got := shadowed(filepath.Join(root, "core"), "mvn -o test"); got != nil {
		t.Errorf("core depends on no repo module: %q", got)
	}
	// the command's own -Dmaven.repo.local wins over MAVEN_OPTS
	empty := filepath.Join(root, "empty-m2")
	if got := shadowed(app, "mvn -o -Dmaven.repo.local="+empty+" test"); got != nil {
		t.Errorf("an empty local repository shadows nothing: %q", got)
	}
	note := mavenShadowNote(root, app, []string{"mvn", "-o", "test"})
	if note != "core is resolved from "+repo+", not the working tree: run the reactor from its root (-f <root>/pom.xml -pl <project> -am)" {
		t.Errorf("note %q", note)
	}
	// smoke: the wrapped plan carries the note, and a reactor call has none
	if p := WrapJava(javaInvocation(root, "app", "mvn -o test"), runner.Level{}, runner.Selection{}); !strings.Contains(p.Note, "core is resolved from") {
		t.Errorf("plan note %q", p.Note)
	}
	if p := WrapJava(javaInvocation(root, "app", "mvn -o -f ../pom.xml -pl app -am test"), runner.Level{}, runner.Selection{}); p.Note != "" {
		t.Errorf("reactor plan note %q", p.Note)
	}
}

// javaInvocation is a recognised mvn command run from root/project, its
// raw dirs under root's .coderefinery.
func javaInvocation(root, project, command string) runner.Invocation {
	raw := filepath.Join(root, ".coderefinery", "work", "raw", "java", project, "unit")
	return runner.Invocation{Runner: runner.Runner{Name: "mvn", Lang: "java"}, Argv: strings.Fields(command), Root: root,
		Dir: filepath.Join(root, project), Results: filepath.Join(raw, "results"), CoverageDir: filepath.Join(raw, "coverage")}
}
