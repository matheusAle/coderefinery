package testplan

// Ported from upstream tests/test_runner.py and the command parts of
// tests/test_boundaries.py (moved from internal/mutate).

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/testutil"
)

func tempRoot(t *testing.T) string { return discover.Resolve(t.TempDir()) }

func executable(t *testing.T, path string) string {
	t.Helper()
	testutil.WriteFile(t, path, "#!/bin/sh\n")
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestNearestWalksUpToTheMarker(t *testing.T) {
	root := filepath.Join(tempRoot(t), "proj")
	testutil.WriteFile(t, filepath.Join(root, "pyproject.toml"), "")
	src := testutil.WriteFile(t, filepath.Join(root, "src", "demo", "app.py"), "x = 1\n")
	if Nearest(src, "pyproject.toml", root) != root || Nearest(filepath.Dir(src), "pyproject.toml", root) != root {
		t.Fatal("nearest")
	}
	if got := Nearest(src, "missing.toml", root); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestClojureCommands(t *testing.T) {
	base := tempRoot(t)
	for dir, c := range map[string]struct {
		files map[string]string
		want  []string
	}{
		"bb-spec":   {map[string]string{"bb.edn": `{:tasks {spec "spec"}}`}, []string{"bb", "spec", "--tag", "~no-mutate"}},
		"bb-test":   {map[string]string{"bb.edn": `{:tasks {test (clojure "-M:test")}}`}, []string{"bb", "test"}},
		"spec":      {map[string]string{"deps.edn": "{:aliases {:spec {:extra-deps {speclj/speclj {}}}}}"}, []string{"clj", "-M:spec", "--tag", "~no-mutate"}},
		"spec-only": {map[string]string{"deps.edn": "{:aliases {:spec {}}}"}, []string{"clj", "-M:spec"}},
		"plain":     {map[string]string{"deps.edn": "{:deps {}}"}, []string{"clj", "-M:test"}},
		"both":      {map[string]string{"bb.edn": "{:tasks {test (clojure)}}", "deps.edn": "{:deps {}}"}, []string{"clj", "-M:test"}},
	} {
		for name, text := range c.files {
			testutil.WriteFile(t, filepath.Join(base, dir, name), text)
		}
		if got := ClojureCommand(filepath.Join(base, dir)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v want %v", dir, got, c.want)
		}
	}
}

func TestPythonCommandUsesAnAbsoluteProjectInterpreter(t *testing.T) {
	base := tempRoot(t)
	project := filepath.Join(base, "proj")
	dot := executable(t, filepath.Join(project, ".venv", "bin", "python"))
	testutil.WriteFile(t, filepath.Join(project, "pytest.ini"), "[pytest]\n")
	if got := PythonCommand(project, base); !reflect.DeepEqual(got, []string{dot, "-m", "pytest"}) {
		t.Fatalf("got %v", got)
	}
	other := filepath.Join(base, "other")
	plain := executable(t, filepath.Join(other, "venv", "bin", "python"))
	if got := PythonCommand(other, base); !reflect.DeepEqual(got, []string{plain, "-m", "unittest", "discover"}) {
		t.Fatalf("got %v", got)
	}
	dot2 := executable(t, filepath.Join(other, ".venv", "bin", "python"))
	if got := PythonCommand(other, base); got[0] != dot2 {
		t.Fatalf(".venv wins over venv: %v", got)
	}

	linked := filepath.Join(base, "linked")
	target := executable(t, filepath.Join(linked, "real-python"))
	link := filepath.Join(linked, ".venv", "bin", "python")
	_ = os.MkdirAll(filepath.Dir(link), 0o777)
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if got := PythonCommand(linked, base); got[0] != link {
		t.Fatalf("the venv symlink is kept: %v", got)
	}

	broken := filepath.Join(base, "broken")
	testutil.WriteFile(t, filepath.Join(broken, ".venv", "bin", "python"), "")
	if got := PythonCommand(broken, base); got[0] != SelfPython() || got[len(got)-1] != "discover" {
		t.Fatalf("a non-executable venv falls back: %v", got)
	}
}

func TestPythonCommandsPickPytestOrUnittest(t *testing.T) {
	base := tempRoot(t)
	for dir, c := range map[string]struct {
		file, text string
		pytest     bool
	}{
		"py":   {"pytest.ini", "[pytest]\n", true},
		"unit": {"README", "", false},
		"cfg":  {"setup.cfg", "[tool:pytest]\n", true},
		"cfg2": {"setup.cfg", "[metadata]\n", false},
		"proj": {"pyproject.toml", "[project]\ndependencies=['pytest']\n", true},
		"conf": {"conftest.py", "", true},
	} {
		testutil.WriteFile(t, filepath.Join(base, dir, c.file), c.text)
		got := PythonCommand(filepath.Join(base, dir), base)
		if (got[len(got)-1] == "pytest") != c.pytest {
			t.Errorf("%s: %v", dir, got)
		}
	}
}

func TestTestPlansFollowTheNearestProject(t *testing.T) {
	root := filepath.Join(tempRoot(t), "proj")
	sub := filepath.Join(root, "svc")
	testutil.WriteFile(t, filepath.Join(sub, "bb.edn"), "{:tasks {test (clojure)}}\n")
	testutil.WriteFile(t, filepath.Join(sub, "pom.xml"), "<project/>\n")
	testutil.WriteFile(t, filepath.Join(sub, "package.json"), "{}\n")
	testutil.WriteFile(t, filepath.Join(sub, "Cargo.toml"), "[package]\nname='demo'\n")
	testutil.WriteFile(t, filepath.Join(sub, "go.mod"), "module example.com/demo\n")
	testutil.WriteFile(t, filepath.Join(sub, "pyproject.toml"), "[project]\ndependencies=['pytest']\n")
	cases := []struct {
		rel, language string
		want          []string
	}{
		{"src/a.clj", "clojure", []string{"bb", "test"}},
		{"src/A.java", "java", []string{"mvn", "-q", "test", "-DexcludeTags=no-mutate"}},
		{"src/a.ts", "typescript", []string{"npm", "test"}},
		{"src/lib.rs", "rust", []string{"cargo", "test"}},
		{"pkg/widget.go", "go", []string{"go", "test", "-count=1", "./pkg"}},
		{"main.go", "go", []string{"go", "test", "-count=1", "."}},
		{"app.py", "python", nil},
	}
	for _, c := range cases {
		src := testutil.WriteFile(t, filepath.Join(sub, c.rel), "x\n")
		command, dir := Plan(root, src, c.language, "")
		if dir != sub {
			t.Errorf("%s: dir %s", c.rel, dir)
		}
		if c.want != nil && !reflect.DeepEqual(command.Argv, c.want) {
			t.Errorf("%s: %v", c.rel, command.Argv)
		}
		if c.want == nil && strings.Join(command.Argv[len(command.Argv)-2:], " ") != "-m pytest" {
			t.Errorf("%s: %v", c.rel, command.Argv)
		}
	}
	if command, dir := Plan(root, filepath.Join(sub, "x.cobol"), "cobol", ""); !reflect.DeepEqual(command.Argv, []string{"false"}) || dir != root {
		t.Error("unknown language runs false at the root")
	}
	override, dir := Plan(root, filepath.Join(sub, "app.py"), "python", "go test ./...")
	if override.Shell != "go test ./..." || override.Argv != nil || dir != root {
		t.Error("an override is a shell string at the root")
	}
}

func TestCommandDisplayAndKey(t *testing.T) {
	argv := Command{Argv: []string{"go", "test", "./a;echo no"}}
	if argv.Display() != "go test './a;echo no'" {
		t.Fatalf("display %q", argv.Display())
	}
	shell := Command{Shell: "make test"}
	if shell.Display() != "make test" || shell.Key("/r") == argv.Key("/r") || shell.Key("/r") == shell.Key("/s") {
		t.Fatal("key distinguishes kind, text and cwd")
	}
}

// A uv or poetry workspace keeps one .venv at its root: a member's
// interpreter is the nearest one up to the repo root, never above it.
func TestPythonInterpreterWalksUpFromTheProjectToTheRepoRoot(t *testing.T) {
	base := tempRoot(t)
	root := filepath.Join(base, "repo")
	rootPy := executable(t, filepath.Join(root, ".venv", "bin", "python"))
	member := filepath.Join(root, "packages", "api")
	testutil.WriteFile(t, filepath.Join(member, "pytest.ini"), "[pytest]\n")
	if got := PythonCommand(member, root); !reflect.DeepEqual(got, []string{rootPy, "-m", "pytest"}) {
		t.Fatalf("a member uses the root .venv: %v", got)
	}
	ownPy := executable(t, filepath.Join(member, ".venv", "bin", "python"))
	if got := ProjectInterpreter(member, root); got != ownPy {
		t.Fatalf("the member's own .venv wins: %v", got)
	}
	aboveRoot := executable(t, filepath.Join(base, ".venv", "bin", "python"))
	outer := filepath.Join(base, "repo2", "svc")
	testutil.WriteFile(t, filepath.Join(outer, "x.py"), "")
	if got := ProjectInterpreter(outer, filepath.Join(base, "repo2")); got == aboveRoot || got != SelfPython() {
		t.Fatalf("a .venv above the repo root is not used: %v", got)
	}
}
