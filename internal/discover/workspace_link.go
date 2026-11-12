package discover

import (
	"os"
	"path/filepath"
	"strings"
)

// WorkspaceLink is the package dir a node_modules entry links to when the
// entry is a workspace link (docs/design-monorepo.md §6.2, §8.3, §9.3): a
// symlink whose target lies inside root and outside every node_modules dir
// (npm, pnpm and yarn workspace links, a root-hoisted @scope/x). link is
// the entry's path under root, and a relative target is read from there,
// so a node_modules dir that is itself linked in from elsewhere still
// names the repo's own package. The target is returned as a path under
// root; ok is false for any other entry (a dependency, .pnpm, a plain dir).
func WorkspaceLink(link, root string) (target string, ok bool) {
	text, err := os.Readlink(link)
	if err != nil {
		return "", false
	}
	if !filepath.IsAbs(text) {
		text = filepath.Join(filepath.Dir(link), text)
	}
	text = filepath.Clean(text)
	rel, ok := RelativeTo(filepath.ToSlash(text), filepath.ToSlash(filepath.Clean(root)))
	if !ok {
		// an absolute link names the resolved tree
		if rel, ok = RelativeTo(Resolve(text), Resolve(root)); !ok {
			return "", false
		}
	}
	if rel == "." || strings.Contains("/"+rel+"/", "/node_modules/") || !IsDir(filepath.Join(root, rel)) {
		return "", false
	}
	return filepath.Join(root, filepath.FromSlash(rel)), true
}
