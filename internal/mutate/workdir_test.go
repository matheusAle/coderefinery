package mutate

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// kindOf is "file", "dir", "link -> <target>" or "" (absent).
func kindOf(t *testing.T, p string) string {
	t.Helper()
	info, err := os.Lstat(p)
	switch {
	case err != nil:
		return ""
	case info.Mode()&os.ModeSymlink != 0:
		target, _ := os.Readlink(p)
		return "link -> " + target
	case info.IsDir():
		return "dir"
	}
	return "file"
}

func TestWorkersCopySourcesLinkDependenciesAndNeverNest(t *testing.T) {
	root := tempRoot(t)
	for _, p := range []string{"src/pkg/a.py", "tests/test_a.py", "package.json", "node_modules/x/index.js", ".venv/bin/python",
		".git/HEAD", ".coderefinery/config.json", ".coderefinery/coderefinery.db", ".metrics/crap.edn", "target/classes/A.class",
		"src/pkg/__pycache__/a.pyc", ".pytest_cache/v", ".mvn/jvm.config", ".env", "src/build/b.py", "dist/out.js"} {
		writeFile(t, filepath.Join(root, p), "x")
	}
	if err := os.Symlink("src/pkg/a.py", filepath.Join(root, "alias.py")); err != nil {
		t.Fatal(err)
	}
	pool, err := newWorkerPool(root, "python", 4, 10, 0, &strings.Builder{})
	if err != nil {
		t.Fatal(err)
	}
	w, err := pool.worker(1) // mirrors 0 and 1
	if err != nil {
		t.Fatal(err)
	}
	if w != filepath.Join(root, ".coderefinery", "work", "workers", "1") || len(pool.dirs) != 2 {
		t.Fatalf("worker %s dirs %v", w, pool.dirs)
	}
	got := map[string]string{}
	for _, p := range []string{"src/pkg/a.py", "tests/test_a.py", "package.json", ".env", "node_modules", ".venv", ".mvn", "alias.py",
		"src/build/b.py", ".git", ".coderefinery", ".metrics", "target", "src/pkg/__pycache__", ".pytest_cache", "dist"} {
		got[p] = kindOf(t, filepath.Join(w, p))
	}
	want := map[string]string{
		"src/pkg/a.py": "file", "tests/test_a.py": "file", "package.json": "file", ".env": "file",
		"node_modules": "link -> " + filepath.Join(root, "node_modules"), ".venv": "link -> " + filepath.Join(root, ".venv"),
		".mvn": "link -> " + filepath.Join(root, ".mvn"), "alias.py": "link -> src/pkg/a.py",
		"src/build/b.py": "file", // a package named build holding the language's sources (old --fix-overlay, on by default)
		".git":           "", ".coderefinery": "", ".metrics": "", "target": "", "src/pkg/__pycache__": "", ".pytest_cache": "", "dist": "",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mirror\n got %v\nwant %v", got, want)
	}
	if !isWorkerHome(w) || isWorkerHome(filepath.Join(w, "src")) || workerHome(filepath.Join(w, "src", "pkg")) != w {
		t.Fatal("worker home")
	}
	var pythonPath string
	env, err := commandEnv(filepath.Join(w, "tests"))
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PYTHONPATH="); ok {
			pythonPath = v
		}
	}
	sep := string(os.PathListSeparator)
	if want := filepath.Join(w, "tests") + sep + filepath.Join(w, "src") + sep + w; !strings.HasPrefix(pythonPath, want) {
		t.Fatalf("worker sources come first on PYTHONPATH:\n got %s\nwant %s", pythonPath, want)
	}
	if err := pool.close(); err != nil {
		t.Fatal(err)
	}
	if discover.Exists(workersHome(root)) || !discover.IsFile(filepath.Join(root, ".coderefinery", "coderefinery.db")) {
		t.Fatal("close removes the workers and nothing else of .coderefinery")
	}
	if !discover.IsFile(filepath.Join(root, "src", "pkg", "a.py")) || !discover.IsFile(filepath.Join(root, "node_modules", "x", "index.js")) {
		t.Fatal("the project is untouched")
	}
}

func TestTheWorkerPoolFitsTheSizeCapAndClearsLeftovers(t *testing.T) {
	root := tempRoot(t)
	writeFile(t, filepath.Join(root, "src", "big.py"), strings.Repeat("x", 600<<10)) // 0.6 MB per copy
	leftover := writeFile(t, filepath.Join(workersHome(root), "7", "stale.py"), "x")
	var stderr strings.Builder
	pool, err := newWorkerPool(root, "python", 8, 100, 2, &stderr) // 2 MB fit 3 copies
	if err != nil {
		t.Fatal(err)
	}
	if pool.limit != min(8, workerCount(100, 8), 3) || discover.Exists(leftover) {
		t.Fatalf("limit %d, leftover removed: %v", pool.limit, !discover.Exists(leftover))
	}
	pool, err = newWorkerPool(root, "python", 8, 100, 0, &stderr)
	if err != nil || pool.limit != workerCount(100, 8) {
		t.Fatalf("no cap: %d %v", pool.limit, err)
	}
	writeFile(t, filepath.Join(root, "src", "huge.py"), strings.Repeat("x", 2<<20))
	pool, err = newWorkerPool(root, "python", 8, 100, 1, &stderr)
	if err != nil || pool.limit != 1 || !strings.Contains(stderr.String(), "one mutation worker copies 2 MB, over work.max-mb 1; running one") {
		t.Fatalf("over the cap: %d %v %q", pool.limit, err, stderr.String())
	}
}

// A symlinked .coderefinery is refused by store.ClearWork: the pool never
// removes anything through a link.
func TestTheWorkerPoolRefusesASymlinkedStoreDir(t *testing.T) {
	root := tempRoot(t)
	elsewhere := tempRoot(t)
	writeFile(t, filepath.Join(elsewhere, "work", "workers", "0", "keep.py"), "x")
	if err := os.Symlink(elsewhere, filepath.Join(root, store.DirName)); err != nil {
		t.Fatal(err)
	}
	if _, err := newWorkerPool(root, "python", 1, 1, 0, &strings.Builder{}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("err %v", err)
	}
	if !discover.IsFile(filepath.Join(elsewhere, "work", "workers", "0", "keep.py")) {
		t.Fatal("nothing outside the project is removed")
	}
}
