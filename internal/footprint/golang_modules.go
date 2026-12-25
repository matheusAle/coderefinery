package footprint

// The Go modules of a repo (docs/design-monorepo.md §5.3, §8.1, §8.3): a
// test of one module covers and calls packages of the others (a go.work
// layout, or a replace), so coverprofile keys, files and import paths
// resolve through every go.mod below the root, not only the call's.

import (
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/crap"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
)

// GoModule is a go.mod below the root: its module path and its dir relative
// to the root ("." at the root).
type GoModule struct {
	Path string
	Rel  string
}

// GoModules lists every go.mod below root (dependency and test-data dirs
// skipped, as the source walk does), ordered by dir.
func GoModules(root string) []GoModule {
	var out []GoModule
	root = discover.Resolve(root)
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != root && (slices.Contains(discover.SkipDirs, d.Name()) || d.Name() == ".coderefinery") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != "go.mod" {
			return nil
		}
		path, err := crap.GoPackageNamespace(p, "")
		if err != nil || path == "" {
			return nil
		}
		rel, ok := discover.RelativeTo(filepath.Dir(p), root)
		if !ok || rel == "" {
			rel = "."
		}
		out = append(out, GoModule{Path: path, Rel: rel})
		return nil
	})
	return out
}

// goWorld is every module of the repo; the call's own module is the one
// the doc is about.
type goWorld []goModule

func newGoWorld(root string) goWorld {
	var w goWorld
	for _, m := range GoModules(root) {
		abs := filepath.Join(discover.Resolve(root), filepath.FromSlash(m.Rel))
		if gm, err := newGoModule(root, abs); err == nil {
			w = append(w, gm)
		}
	}
	return w
}

// file is the repo-relative path of a coverprofile key, through the module
// with the longest path holding it.
func (w goWorld) file(key string) (string, bool) {
	var best *goModule
	for i := range w {
		if _, ok := w[i].file(key); ok && (best == nil || len(w[i].path) > len(best.path)) {
			best = &w[i]
		}
	}
	if best == nil {
		return "", false
	}
	return best.file(key)
}

// within is the deepest module holding the absolute path.
func (w goWorld) within(abs string) *goModule {
	abs = discover.Resolve(abs)
	var best *goModule
	for i := range w {
		if _, ok := discover.RelativeTo(abs, w[i].dir); ok && (best == nil || len(w[i].dir) > len(best.dir)) {
			best = &w[i]
		}
	}
	return best
}

// fileOf is the repo-relative path of a source file (not a test file) of
// any module.
func (w goWorld) fileOf(abs string) (string, bool) {
	if m := w.within(abs); m != nil {
		return m.fileOf(abs)
	}
	return "", false
}

// importPath is the import path of a package dir of any module, "" outside.
func (w goWorld) importPath(dir string) string {
	if m := w.within(dir); m != nil {
		return m.importPath(dir)
	}
	return ""
}

// packageDir is the dir of an import path of any module, "" outside them.
func (w goWorld) packageDir(path string) string {
	var best *goModule
	for i := range w {
		if (path == w[i].path || strings.HasPrefix(path, w[i].path+"/")) && (best == nil || len(w[i].path) > len(best.path)) {
			best = &w[i]
		}
	}
	if best == nil {
		return ""
	}
	if path == best.path {
		return best.dir
	}
	return filepath.Join(best.dir, filepath.FromSlash(strings.TrimPrefix(path, best.path+"/")))
}
