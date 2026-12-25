package mutate

// Workers must see mutated internal packages (docs/design-monorepo.md
// §9.3). A worker links each node_modules dir whole (workdir.go), and a
// workspace link inside it (node_modules/@m/core -> ../../packages/core) is
// relative to the real node_modules, so a dependent's test in the worker
// would load the real, unmutated core: every such mutant would survive. A
// node_modules dir holding workspace links is therefore recreated in the
// worker as a dir whose entries link to the real ones, except the
// workspace links (npm, pnpm and yarn workspace links, a root-hoisted
// @scope/x: discover.WorkspaceLink), which point at the worker's own copy
// of the package. .pnpm, .bin and every dependency stay linked to the real
// tree. No workspace manifest is read.

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
)

// relinkNodeModules rewires every node_modules link of the worker (a
// mirror of root) that holds a workspace link.
func relinkNodeModules(worker, root string) error {
	return filepath.WalkDir(worker, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() != "node_modules" || d.Type()&fs.ModeSymlink == 0 {
			return nil // a symlinked dir is not walked: only the mirror's own dirs are
		}
		rel, err := filepath.Rel(worker, p)
		if err != nil {
			return err
		}
		return workerNodeModules(p, filepath.Join(root, rel), root, worker)
	})
}

// workerNodeModules replaces the worker's link dst to the real
// node_modules dir real (named under root) with a dir of links when real
// holds a workspace link; otherwise the link stays.
func workerNodeModules(dst, real, root, worker string) error {
	entries, err := os.ReadDir(real)
	if err != nil || !holdsWorkspaceLink(real, root, entries) {
		return nil // unreadable or nothing to relink: the whole link is right
	}
	if err := os.Remove(dst); err != nil {
		return err
	}
	return linkEntries(dst, real, root, worker, entries)
}

// linkEntries fills the new dir dst with one link per entry of real: a
// workspace link to the worker's copy, a scope dir holding one (@m)
// recreated the same way, anything else to the real entry.
func linkEntries(dst, real, root, worker string, entries []fs.DirEntry) error {
	if err := os.Mkdir(dst, 0o777); err != nil {
		return err
	}
	for _, e := range entries {
		from, to := filepath.Join(real, e.Name()), filepath.Join(dst, e.Name())
		if pkg, ok := discover.WorkspaceLink(from, root); ok {
			if err := linkIntoWorker(to, pkg, root, worker); err != nil {
				return err
			}
			continue
		}
		if strings.HasPrefix(e.Name(), "@") && e.IsDir() {
			scoped, err := os.ReadDir(from)
			if err == nil && holdsWorkspaceLink(from, root, scoped) {
				if err := linkEntries(to, from, root, worker, scoped); err != nil {
					return err
				}
				continue
			}
		}
		if err := os.Symlink(from, to); err != nil {
			return err
		}
	}
	return nil
}

// holdsWorkspaceLink is whether a node_modules dir (or one of its scope
// dirs) links a workspace package.
func holdsWorkspaceLink(dir, root string, entries []fs.DirEntry) bool {
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if _, ok := discover.WorkspaceLink(p, root); ok {
			return true
		}
		if strings.HasPrefix(e.Name(), "@") && e.IsDir() {
			if scoped, err := os.ReadDir(p); err == nil && holdsWorkspaceLink(p, root, scoped) {
				return true
			}
		}
	}
	return false
}

// linkIntoWorker links to (in the worker) to the worker's copy of the
// package pkg (a dir under root), relative, as the package manager wrote
// it.
func linkIntoWorker(to, pkg, root, worker string) error {
	rel, err := filepath.Rel(root, pkg)
	if err != nil {
		return err
	}
	target, err := filepath.Rel(filepath.Dir(to), filepath.Join(worker, rel))
	if err != nil {
		return err
	}
	return os.Symlink(target, to)
}
