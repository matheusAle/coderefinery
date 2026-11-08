package testrun

// Cargo workspaces (bug 4 of docs/design-cli.md §6): nextest writes its
// JUnit file under the workspace's target/, and a member crate shares the
// workspace's lockfile and build, so a Rust module is the workspace.

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/matheusAle/coderefinery/internal/discover"
)

var (
	cargoWorkspace = regexp.MustCompile(`(?m)^\s*\[workspace\]\s*$`)
	cargoExclude   = regexp.MustCompile(`(?s)\bexclude\s*=\s*\[(.*?)\]`)
	tomlString     = regexp.MustCompile(`"([^"]*)"`)
)

// RustWorkspaceRoot is the dir of the cargo workspace a crate (crateDir,
// holding its Cargo.toml) belongs to: the nearest dir from the crate up to
// stop whose Cargo.toml has a [workspace] table that does not exclude it;
// the crate dir itself when there is none.
func RustWorkspaceRoot(crateDir, stop string) string {
	crate, top := discover.Resolve(crateDir), discover.Resolve(stop)
	for cur := crate; ; cur = filepath.Dir(cur) {
		if raw, err := os.ReadFile(filepath.Join(cur, "Cargo.toml")); err == nil && cargoWorkspace.Match(raw) {
			if cur == crate || !excluded(raw, cur, crate) {
				return cur
			}
		}
		if cur == top || filepath.Dir(cur) == cur || !strings.HasPrefix(cur, top) {
			return crate
		}
	}
}

// excluded is whether the workspace manifest at dir excludes crate.
func excluded(manifest []byte, dir, crate string) bool {
	rel, _ := filepath.Rel(dir, crate)
	rel = filepath.ToSlash(rel)
	for _, m := range cargoExclude.FindAllSubmatch(manifest, -1) {
		for _, s := range tomlString.FindAllSubmatch(m[1], -1) {
			path := strings.TrimSuffix(strings.TrimPrefix(string(s[1]), "./"), "/")
			if rel == path || strings.HasPrefix(rel, path+"/") {
				return true
			}
		}
	}
	return false
}
