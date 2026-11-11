package mutate

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type runnerFunc func(Command, string, time.Duration) CommandResult

func (f runnerFunc) Run(_ context.Context, c Command, cwd string, t time.Duration) CommandResult {
	return f(c, cwd, t)
}
func (f runnerFunc) IsVerbose() bool { return false }

func TestAttributionPlansPerLanguage(t *testing.T) {
	root := tempRoot(t)
	writeFile(t, filepath.Join(root, "package.json"), `{"scripts":{"test":"vitest run"}}`)
	a, hint := newAttribution(root, filepath.Join(root, "a.ts"), "typescript", Command{Argv: []string{"npm", "test"}}, root, "")
	if hint != "" {
		t.Fatal(hint)
	}
	c := a.build("/w/.coderefinery/results.xml", nil)
	if strings.Join(c.Argv, " ") != "npm test -- --reporter=default --reporter=junit --outputFile.junit=/w/.coderefinery/results.xml" ||
		!reflect.DeepEqual(c.Env, []string{"CI=true"}) {
		t.Fatalf("vitest %v %v", c.Argv, c.Env)
	}
	g, _ := newAttribution(root, filepath.Join(root, "p", "x.go"), "go", Command{Argv: []string{"go", "test", "-count=1", "./p"}}, root, "")
	if strings.Join(g.build("", nil).Argv, " ") != "go test -json -count=1 ./p" || !g.goOutput {
		t.Fatal("go")
	}
	j, _ := newAttribution(root, filepath.Join(root, "A.java"), "java", Command{Argv: []string{"mvn", "-q", "test", "-DexcludeTags=no-mutate"}}, root, "")
	if strings.Join(j.build("", nil).Argv, " ") != "mvn -q test -DexcludeTags=no-mutate -Dsurefire.skipAfterFailureCount=0" {
		t.Fatal("java")
	}
	for lang, plan := range map[string][]string{"python": {"/py", "-m", "unittest", "discover"}, "clojure": {"bb", "test"}} {
		if _, hint := newAttribution(root, "x", lang, Command{Argv: plan}, root, ""); hint == "" {
			t.Errorf("%s %v has no reporter", lang, plan)
		}
	}
	if _, hint := newAttribution(root, "A.java", "java", Command{Argv: []string{"./gradlew", "test"}}, root, ""); hint != "only Maven projects have a built-in mutant command: pass --test-command" {
		t.Errorf("a Gradle plan never falls back to Maven: %q", hint)
	}
	writeFile(t, filepath.Join(root, "jest", "package.json"), `{"scripts":{"test":"jest"}}`)
	if _, hint := newAttribution(root, "x", "typescript", Command{Argv: []string{"npm", "test"}}, filepath.Join(root, "jest"), ""); hint != "install jest-junit: npm i -D jest-junit" {
		t.Errorf("jest hint %q", hint)
	}
}

func TestRustAttributionKeepsEachWorkersBuildDir(t *testing.T) {
	root := tempRoot(t)
	bin := filepath.Join(root, "bin")
	writeFile(t, filepath.Join(bin, "cargo-nextest"), "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(bin, "cargo-nextest"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CARGO_TARGET_DIR", "")
	a, hint := newAttribution(root, filepath.Join(root, "src", "lib.rs"), "rust", Command{Argv: []string{"cargo", "test"}}, root, "")
	if hint != "" {
		t.Fatal(hint)
	}
	results := "/w/crate/target/nextest/coderefinery/junit.xml"
	config := filepath.Join(root, ".coderefinery", "work", "nextest.toml")
	plain := a.build(results, nil)
	if plain.Env != nil ||
		strings.Join(plain.Argv, " ") != "cargo nextest run --workspace --no-fail-fast --no-tests=pass --config-file "+config+" --profile coderefinery" {
		t.Fatalf("nextest %s %v %v", results, plain.Argv, plain.Env)
	}
	t.Setenv("CARGO_TARGET_DIR", "/shared/target")
	if c := a.build(results, nil); !reflect.DeepEqual(c.Env, []string{"CARGO_TARGET_DIR=/w/crate/target"}) || !reflect.DeepEqual(c.Argv, plain.Argv) {
		t.Errorf("a shared CARGO_TARGET_DIR is replaced by the worker's own: %v", c.Env)
	}
}
