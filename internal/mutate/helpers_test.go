package mutate

import (
	"context"
	"path/filepath"
	"sort"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/crap"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/lang"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// writeFile and readFile keep their local names: many tests here call them.
var (
	writeFile = testutil.WriteFile
	readFile  = testutil.ReadFile
)

// tempRoot is a resolved temp dir (macOS /var -> /private/var).
func tempRoot(t *testing.T) string { return discover.Resolve(t.TempDir()) }

// sitesOf is the upstream test helper _sites: write, then sites_in_file.
func sitesOf(t *testing.T, root, relative, source string) []Site {
	t.Helper()
	path := writeFile(t, filepath.Join(root, relative), source)
	return newFileUnit(source, path, root, relative).sites()
}

type pairT struct{ orig, mutant string }

func pairsOf(sites []Site) map[pairT]bool {
	out := map[pairT]bool{}
	for _, s := range sites {
		out[pairT{s.Original, s.Mutant}] = true
	}
	return out
}

func namespacesOf(sites []Site) []string {
	set := map[string]bool{}
	for _, s := range sites {
		set[s.Namespace] = true
	}
	var out []string
	for ns := range set {
		out = append(out, ns)
	}
	sort.Strings(out)
	return out
}

// needGrammar skips a test until that language's parser has landed.
func needGrammar(t *testing.T, grammars ...string) {
	t.Helper()
	for _, g := range grammars {
		if !lang.Supported(g) {
			t.Skipf("no %s parser registered yet", g)
		}
	}
}

// needReader skips a test until crapper's function reader for the
// language is registered (sites need owners).
func needReader(t *testing.T, language string) {
	t.Helper()
	if _, ok := crap.Readers[language]; !ok {
		t.Skipf("no crapper %s reader registered yet", language)
	}
}

const addSource = "def add(a, b):\n    if a > 0:\n        return a + b\n    return a + b\n"

// runnerFunc is a Runner from a function.
type runnerFunc func(Command, string, Limits) CommandResult

func (f runnerFunc) Run(_ context.Context, c Command, cwd string, lim Limits) CommandResult {
	return f(c, cwd, lim)
}
func (f runnerFunc) IsVerbose() bool { return false }
