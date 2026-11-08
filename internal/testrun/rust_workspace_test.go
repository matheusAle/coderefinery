package testrun

import (
	"path/filepath"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
)

func TestRustWorkspaceRootIsTheNearestWorkspaceThatHasTheCrate(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	write(t, filepath.Join(root, "Cargo.toml"), "[package]\nname = \"rg\"\n\n[workspace]\nmembers = [\"crates/*\"]\nexclude = [\"crates/vendored\", \"./tools/\"]\n", 0o666)
	for _, c := range []string{"crates/globset", "crates/vendored", "tools/gen", "standalone"} {
		write(t, filepath.Join(root, c, "Cargo.toml"), "[package]\nname = \"x\"\n", 0o666)
	}
	write(t, filepath.Join(root, "standalone", "Cargo.toml"), "[package]\nname = \"s\"\n\n[workspace]\n", 0o666)
	for crate, want := range map[string]string{
		".": root, "crates/globset": root, "crates/vendored": filepath.Join(root, "crates/vendored"),
		"tools/gen": filepath.Join(root, "tools/gen"), "standalone": filepath.Join(root, "standalone"),
	} {
		if got := RustWorkspaceRoot(filepath.Join(root, crate), root); got != want {
			t.Errorf("%s: %s, want %s", crate, got, want)
		}
	}
	// smoke: a workspace above the measured root is not looked at
	if got := RustWorkspaceRoot(filepath.Join(root, "crates/globset"), filepath.Join(root, "crates")); got != filepath.Join(root, "crates/globset") {
		t.Errorf("above the root: %s", got)
	}
}
