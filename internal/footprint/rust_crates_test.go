package footprint

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
)

// design-monorepo §8.3: a test names the functions of another crate of the
// repo through its crate name (a dash in the package name is an underscore),
// by path, by `use`, and through the `pub use` of the crate it calls.
func TestRustTargetsResolveWorkspaceCratesByName(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	files := map[string]string{
		"Cargo.toml":          "[workspace]\nmembers = [\"core-lib\", \"app\"]\n",
		"core-lib/Cargo.toml": "[package]\nname = \"core-lib\"\nversion = \"0.1.0\"\n",
		"core-lib/src/lib.rs": "pub fn clamp(n: f64) -> f64 {\n    n\n}\n\npub fn to_cents(n: f64) -> i64 {\n    n as i64\n}\n\npub fn round2(n: f64) -> f64 {\n    n\n}\n",
		"app/Cargo.toml":      "[package]\nname = \"app\"\nversion = \"0.1.0\"\n\n[dependencies]\ncore-lib = { path = \"../core-lib\" }\n",
		"app/src/lib.rs":      "pub use core_lib::round2;\n\npub fn price(n: f64) -> f64 {\n    core_lib::clamp(n)\n}\n",
		"app/tests/price.rs":  "use app::{price, round2};\nuse core_lib::to_cents;\n\n#[test]\nfn by_path() {\n    assert_eq!(core_lib::clamp(1.0), 1.0);\n}\n\n#[test]\nfn by_use() {\n    assert_eq!(to_cents(1.0), 1);\n}\n\n#[test]\nfn through_the_dependents_reexport() {\n    assert_eq!(round2(price(1.0)), 1.0);\n}\n",
	}
	for rel, text := range files {
		writeFile(t, filepath.Join(root, rel), text, 0o666)
	}
	targets := newRustTargets(newIndex(root), root, "app")
	lib := func(line int, name string) Target { return Target{File: "core-lib/src/lib.rs", Line: line, Name: name} }
	for _, c := range []struct {
		name string
		want []Target
	}{
		{"by_path", []Target{lib(1, "clamp")}},
		{"by_use", []Target{lib(5, "to_cents")}},
		{"through_the_dependents_reexport", []Target{lib(9, "round2"), {File: "app/src/lib.rs", Line: 3, Name: "price"}}},
	} {
		if got := targets.of("app::price", c.name); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %v\nwant %v", c.name, got, c.want)
		}
	}
	// smoke: the crates below the root, own crate left out
	if !reflect.DeepEqual(targets.crates, map[string]bool{"core_lib": true}) {
		t.Errorf("crates %v", targets.crates)
	}
}
