package mutate

// Python workers see the mutated internal packages (docs/design-monorepo.md
// §9.3, §9.4). A worker copies the repo's sources, but an editable install
// of a workspace member (uv sync, pip install -e) puts the REAL tree on
// sys.path through a .pth file, so a dependent's test would import the
// unmutated package and every mutant of it would survive. The worker's run
// gets PYTHONPATH = the worker's import roots, which come before the site
// directories and shadow those installs.

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// PythonImportRoots are the import roots of the Python sources below root,
// repo-relative and sorted: the directory above each top-level package (the
// highest ancestor holding an __init__.py, through dirs without one between:
// a namespace subpackage of a regular package, as flask's src/flask/sansio,
// is part of it), or holding a module outside a package ("." for a module at
// the root). Test files are left out. A namespace subpackage's dir taken for
// a root (benchmark v0.2.0, finding 2) put src/flask/sansio on the workers'
// PYTHONPATH: its app.py was importable as a top-level "app", which flask's
// CLI imports when it looks for an app, so two CLI tests failed in every
// worker and lost their kills as worker-unstable.
func PythonImportRoots(root string) []string {
	root = discover.Resolve(root)
	skip := filepath.Join(root, store.DirName)
	files := discover.IterFiles([]string{root}, func(p string) bool {
		return discover.Suffix(p) == ".py" && !discover.IsTestFile(p) && !discover.IsRelativeTo(discover.Resolve(p), skip)
	})
	set := map[string]bool{}
	for _, f := range files {
		dir := filepath.Dir(f)
		top := "" // the highest package dir above the file
		for d := dir; d != root && discover.IsRelativeTo(d, root); d = filepath.Dir(d) {
			if discover.IsFile(filepath.Join(d, "__init__.py")) {
				top = d
			}
		}
		if top != "" {
			dir = filepath.Dir(top)
		}
		if rel, ok := discover.RelativeTo(dir, root); ok {
			set[rel] = true
		}
	}
	out := make([]string, 0, len(set))
	for rel := range set {
		out = append(out, rel)
	}
	sort.Strings(out)
	return out
}

// PythonWorkerEnv is env with PYTHONPATH set to the worker's import roots
// (roots from PythonImportRoots, joined onto workerRoot) in front of the
// PYTHONPATH the run already has: the last assignment in env, else fallback
// (the user's). env is returned unchanged when there are no roots.
func PythonWorkerEnv(env []string, workerRoot string, roots []string, fallback string) []string {
	if len(roots) == 0 {
		return env
	}
	paths := make([]string, 0, len(roots)+1)
	for _, r := range roots {
		paths = append(paths, filepath.Join(workerRoot, filepath.FromSlash(r)))
	}
	old := fallback
	out := make([]string, 0, len(env)+1)
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "PYTHONPATH="); ok {
			old = v
			continue
		}
		out = append(out, e)
	}
	if old != "" {
		paths = append(paths, old)
	}
	return append(out, "PYTHONPATH="+strings.Join(paths, string(os.PathListSeparator)))
}
