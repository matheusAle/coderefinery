package main

// Impact against a base on the paths that still have it: diff measures
// the head in impact mode against the base it checked out (its module
// path, R3), and refine --base scopes its listing to the change. Measure's
// own impact selection (--base REF --affected) comes with P6, which
// brings back the equivalence of an impact run and a full run per
// fixture (TestImpactSelectionIsEquivalentToAFullRun, R1's git history).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/store"
	"github.com/matheusAle/coderefinery/internal/testutil"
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

// TestDiffMeasuresTheBaseInACheckoutWithTheHeadsVenvAndTheHeadByImpact:
// a Python repository whose .venv is untracked (git worktree has only
// tracked files): diff links it into the base checkout, measures the base
// there, then measures the head against it in impact mode.
func TestDiffMeasuresTheBaseInACheckoutWithTheHeadsVenvAndTheHeadByImpact(t *testing.T) {
	if testing.Short() {
		t.Skip("runs pytest twice")
	}
	needsDir("fixtures/python-footprints/.venv")(t)
	root := copyFixture(t, "python-footprints")
	testutil.InitRepo(t, root)
	testutil.WriteFile(t, filepath.Join(root, ".gitignore"), "/.coderefinery/*\n!/.coderefinery/config.json\n.venv\n__pycache__/\n")
	testutil.Git(t, root, "add", "-A")
	testutil.Git(t, root, "commit", "-qm", "base")
	testutil.Git(t, root, "branch", "-M", "main")
	testutil.Git(t, root, "checkout", "-qb", "change")
	edit("tests/unit/test_pricing.py", "== 25", "== 25.0")(t, root)
	testutil.Git(t, root, "commit", "-qam", "change")
	// the head's per-test call sets the levels diff measures both sides at;
	// the store has no snapshot of the base, so diff checks it out
	measureOK(t, root, "--per-test")
	d := diffRun(t, root, "--base", "main", "--verbose")
	if d.code != 0 {
		t.Fatalf("diff exit %d\n%s", d.code, d.stderr)
	}
	for _, want := range []string{"measuring the base", "impact: base", "from the checkout", "impact: ran 4 tests, carried 4",
		filepath.Join("work", "base", ".venv", "bin", "python") + " -m pytest"} {
		if !strings.Contains(d.stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, d.stderr)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, ".coderefinery", "work", "base")); !os.IsNotExist(err) {
		t.Errorf("the checkout is removed after the diff: %v", err)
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
