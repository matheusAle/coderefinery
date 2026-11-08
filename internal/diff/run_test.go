package diff

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/testutil"
)

func TestLinkDependenciesLinksTheHeadsDependencyDirsIntoTheCheckout(t *testing.T) {
	tmp := discover.Resolve(t.TempDir())
	head, checkout := filepath.Join(tmp, "head"), filepath.Join(tmp, "checkout")
	testutil.WriteFile(t, filepath.Join(head, "web", "node_modules", "vitest", "package.json"), "{}")
	testutil.WriteFile(t, filepath.Join(head, ".venv", "bin", "python"), "")
	testutil.WriteFile(t, filepath.Join(head, "gone", "node_modules", "x.js"), "")               // no such dir in the checkout
	testutil.WriteFile(t, filepath.Join(head, ".coderefinery", "work", "node_modules", "y"), "") // never entered
	testutil.WriteFile(t, filepath.Join(checkout, "web", "package.json"), "{}")
	testutil.WriteFile(t, filepath.Join(checkout, "pyproject.toml"), "")
	if err := LinkDependencies(head, checkout); err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]string{"web/node_modules": filepath.Join(head, "web", "node_modules"), ".venv": filepath.Join(head, ".venv")} {
		got, err := os.Readlink(filepath.Join(checkout, filepath.FromSlash(rel)))
		if err != nil || got != want {
			t.Errorf("%s -> %q (%v), want %q", rel, got, err, want)
		}
	}
	for _, rel := range []string{"gone", ".coderefinery"} {
		if _, err := os.Lstat(filepath.Join(checkout, rel)); !os.IsNotExist(err) {
			t.Errorf("%s was created in the checkout", rel)
		}
	}
	if data := testutil.ReadFile(t, filepath.Join(checkout, "web", "node_modules", "vitest", "package.json")); data != "{}" {
		t.Errorf("the link resolves to the head's files: %q", data)
	}
}
