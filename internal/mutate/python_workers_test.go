package mutate

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

func TestPythonImportRootsAreTheDirsAboveTheTopLevelPackages(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	for _, f := range []string{"core/src/mcore/__init__.py", "core/src/mcore/sub/__init__.py", "core/src/mcore/sub/deep.py",
		"api/src/mapi/__init__.py", "api/src/mapi/pricing.py", "api/tests/test_price.py", "tools/run.py", "setup.py",
		".venv/lib/site-packages/x/__init__.py"} {
		testutil.WriteFile(t, filepath.Join(root, filepath.FromSlash(f)), "")
	}
	got := PythonImportRoots(root)
	if want := []string{".", "api/src", "core/src", "tools"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("roots = %v, want %v", got, want)
	}
}

// Benchmark v0.2.0, finding 2 (flask): src/flask/sansio has no __init__.py
// (a namespace subpackage of the flask package). It is part of the package,
// not an import root: on the workers' PYTHONPATH its app.py was a top-level
// "app", which flask's CLI imports when it looks for an app (two CLI tests
// failed in every worker). A dir of modules outside any package is still
// its own root.
func TestANamespaceSubpackageIsPartOfItsPackageNotAnImportRoot(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	for _, f := range []string{"src/flask/__init__.py", "src/flask/app.py", "src/flask/sansio/app.py", "src/flask/sansio/scaffold.py",
		"src/flask/json/__init__.py", "src/flask/json/tag.py", "examples/tutorial/flaskr/__init__.py", "examples/tutorial/flaskr/db.py",
		"docs/conf.py", "tests/test_cli.py", "tests/test_apps/cliapp/app.py"} {
		testutil.WriteFile(t, filepath.Join(root, filepath.FromSlash(f)), "")
	}
	got := PythonImportRoots(root)
	want := []string{"docs", "examples/tutorial", "src"} // tests/ holds test files only
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("roots = %v, want %v (never src/flask/sansio)", got, want)
	}
	// smoke: a namespace dir with no package above it stays a root of its own
	testutil.WriteFile(t, filepath.Join(root, "scripts", "ns", "tool.py"), "")
	if got := PythonImportRoots(root); !reflect.DeepEqual(got, []string{"docs", "examples/tutorial", "scripts/ns", "src"}) {
		t.Fatalf("roots = %v", got)
	}
}

func TestPythonWorkerEnvPutsTheWorkersRootsBeforeThePythonPathItHas(t *testing.T) {
	sep := string(os.PathListSeparator)
	roots := []string{"api/src", "core/src"}
	cases := []struct {
		name     string
		env      []string
		fallback string
		want     []string
	}{
		{"nothing set", []string{"A=1"}, "", []string{"A=1", "PYTHONPATH=/w/api/src" + sep + "/w/core/src"}},
		{"the user's", []string{"A=1"}, "/site", []string{"A=1", "PYTHONPATH=/w/api/src" + sep + "/w/core/src" + sep + "/site"}},
		{"a plan's replaces the user's, keeping its words", []string{"PYTHONPATH=/plugins" + sep + "/site", "B=2"}, "/other",
			[]string{"B=2", "PYTHONPATH=/w/api/src" + sep + "/w/core/src" + sep + "/plugins" + sep + "/site"}},
	}
	for _, c := range cases {
		if got := PythonWorkerEnv(c.env, "/w", roots, c.fallback); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: env = %v, want %v", c.name, got, c.want)
		}
	}
	env := []string{"A=1"}
	if got := PythonWorkerEnv(env, "/w", nil, "/site"); !reflect.DeepEqual(got, env) {
		t.Errorf("no roots: env = %v, want it unchanged", got)
	}
}
