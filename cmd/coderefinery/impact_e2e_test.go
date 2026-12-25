package main

// refine --base scopes its listing to the change, and the helpers the
// impact tests share. Measure's impact selection (--base REF --affected)
// and the equivalence of an --affected run and a full run are in
// affected_e2e_test.go.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// edit replaces old by new in root/rel (exactly once).
func edit(rel, old, new string) func(*testing.T, string) {
	return func(t *testing.T, root string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		text := testutil.ReadFile(t, p)
		if strings.Count(text, old) != 1 {
			t.Fatalf("%s: %q occurs %d times", rel, old, strings.Count(text, old))
		}
		testutil.WriteFile(t, p, strings.Replace(text, old, new, 1))
	}
}

func needsDir(rel string) func(*testing.T) {
	return func(t *testing.T) {
		if _, err := os.Stat(filepath.Join("..", "..", filepath.FromSlash(rel))); err != nil {
			t.Skip(rel + " missing: run fixtures/setup-tests.sh")
		}
	}
}

// dropStore removes the store files (the measured data; history and
// decisions stay): each side starts from an empty store.
func dropStore(t *testing.T, root string) {
	t.Helper()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(store.DBPath(root) + suffix); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}

// TestRefineBaseListsOnlyFindingsOfFilesChangedSinceTheBase: refine --base
// scopes the listing to the change (the math covers every test), like
// --changed for the working tree.
func TestRefineBaseListsOnlyFindingsOfFilesChangedSinceTheBase(t *testing.T) {
	if testing.Short() {
		t.Skip("runs pytest")
	}
	needsDir("fixtures/python-footprints/.venv")(t)
	root := copyFixture(t, "python-footprints")
	gitRoot(t, root)
	base := strings.TrimSpace(testutil.Git(t, root, "rev-parse", "HEAD"))
	measureOK(t, root, "--per-test")
	edit("tests/test_quote.py", "def test_two_items_are_counted", "# counted\ndef test_two_items_are_counted")(t, root)
	testutil.Git(t, root, "commit", "-qam", "comment")
	measureOK(t, root, "--per-test", "--base", base)
	all := refineRun(t, root, "--report-only")
	scoped := refineRun(t, root, "--report-only", "--base", base)
	var keys []string
	for _, f := range scoped.doc.Findings {
		keys = append(keys, f.Key)
		if strings.HasPrefix(f.Key, "arm:src/shop/") || strings.Contains(f.Key, "tests/unit/") {
			t.Errorf("--base listed %s, which concerns no changed file", f.Key)
		}
	}
	if len(keys) == 0 || len(all.doc.Findings) <= len(keys) {
		t.Fatalf("--base listed %v of %d findings", keys, len(all.doc.Findings))
	}
	if code, _, stderr := runCapture([]string{"refine", "--root", root, "--changed", "--base", base}, "v1"); code != 1 ||
		!strings.Contains(stderr, "--changed and --base exclude each other") {
		t.Fatalf("both: exit %d %s", code, stderr)
	}
}
