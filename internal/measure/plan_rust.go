package measure

// The Rust pieces the cargo families use (wrap_rust.go): the toolchain
// line and the path dependencies a crate's runs depend on.

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
)

// rustToolchain is rustc's and cargo-nextest's versions.
func rustToolchain(dir string) string {
	var parts []string
	for _, argv := range [][]string{{"rustc", "--version"}, {"cargo", "nextest", "--version"}} {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir = dir
		if out, err := cmd.Output(); err == nil {
			line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
			parts = append(parts, line)
		}
	}
	return strings.Join(parts, "; ")
}

var cargoPathDep = regexp.MustCompile(`\bpath\s*=\s*"([^"]+)"`)

// rustPathDeps are the manifests and sources of local path dependencies
// outside the module dir (Cargo `path = "../x"`), for the input hash.
func rustPathDeps(dir string) []string {
	var out []string
	seen := map[string]bool{}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != dir && (d.Name() == "target" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != "Cargo.toml" {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		for _, m := range cargoPathDep.FindAllSubmatch(raw, -1) {
			dep := filepath.Clean(filepath.Join(filepath.Dir(p), string(m[1])))
			if _, inside := discover.RelativeTo(dep, dir); inside || seen[dep] {
				continue
			}
			seen[dep] = true
			_ = filepath.WalkDir(dep, func(q string, e fs.DirEntry, err error) error {
				if err == nil && e.IsDir() && q != dep && (e.Name() == "target" || strings.HasPrefix(e.Name(), ".")) {
					return filepath.SkipDir
				}
				if err == nil && !e.IsDir() && (strings.HasSuffix(q, ".rs") || e.Name() == "Cargo.toml") {
					out = append(out, q)
				}
				return nil
			})
		}
		return nil
	})
	return out
}
