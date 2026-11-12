package testplan

// Ported from upstream tests/test_runner.py (moved from internal/mutate).

import (
	"path/filepath"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/testutil"
)

func tempRoot(t *testing.T) string { return discover.Resolve(t.TempDir()) }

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

func TestCommandDisplayQuotesEachWordAfterItsEnv(t *testing.T) {
	c := Command{Argv: []string{"go", "test", "./a;echo no"}, Env: []string{"CI=true", "A=b c"}}
	if got := c.Display(); got != "CI=true 'A=b c' go test './a;echo no'" {
		t.Fatalf("display %q", got)
	}
}
