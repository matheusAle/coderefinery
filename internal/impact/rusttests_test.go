package impact

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// rustLib is the final benchmark's bug 1 repro: a test-only helper first,
// then count (lines 6-9) and one (11-13), then the tests module (15-28).
const rustLib = `#[cfg(test)]
fn helper() -> i64 {
    0
}

pub fn count(n: i64) -> i64 {
    let total = n + 1;
    total
}

pub fn one() -> i64 {
    1
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn counts() {
        assert_eq!(count(1) + helper(), 2);
    }

    #[test]
    fn ones() {
        assert_eq!(one(), 1);
    }
}
`

// newRustFixture: a crate measured at --per-test, its two unit tests
// (no file: their module path names src/lib.rs) running count and one.
func newRustFixture(t *testing.T) *fixture {
	return seedFixture(t, seed{
		files: map[string]string{"Cargo.toml": "[package]\nname = \"spin\"\nversion = \"0.1.0\"\nedition = \"2021\"\n", "src/lib.rs": rustLib},
		lang:  "rust", tool: "nextest", path: "src/lib.rs", lines: 28,
		tests: []store.Test{{Key: "spin::tests::counts", Status: store.TestPass, Duration: 0.1},
			{Key: "spin::tests::ones", Status: store.TestPass, Duration: 0.1}},
		footprints: func(fv int64, _ map[string]int) []store.Footprint {
			return []store.Footprint{{Test: "spin::tests::counts", FileVersion: fv, Lines: store.BitsOf(6, 7, 8)},
				{Test: "spin::tests::ones", FileVersion: fv, Lines: store.BitsOf(11, 12)}}
		},
	})
}

func TestARustChangeIsATestChangeOnlyInsideItsTestCode(t *testing.T) {
	cases := []struct {
		name, old, new string
		files          []string // run whole: the inline tests changed
		picks          []string // selected by footprint
	}{
		{"source below a test-only helper", "    let total = n + 1;\n    total\n", "    let sum = n + 1;\n    sum\n", []string{}, []string{"spin::tests::counts"}},
		{"source of the other function", "pub fn one() -> i64 {\n    1\n", "pub fn one() -> i64 {\n    2 - 1\n", []string{}, []string{"spin::tests::ones"}},
		{"the test-only helper", "    0\n}\n\npub fn count", "    0 + 0\n}\n\npub fn count", []string{"src/lib.rs"}, []string{}},
		{"a test in the tests module", "assert_eq!(one(), 1);", "assert_eq!(one(), 1, \"one\");", []string{"src/lib.rs"}, []string{}},
		{"a deleted test", "\n    #[test]\n    fn ones() {\n        assert_eq!(one(), 1);\n    }\n", "\n", []string{"src/lib.rs"}, []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newRustFixture(t)
			lib := filepath.Join(f.root, "src", "lib.rs")
			if !strings.Contains(rustLib, c.old) {
				t.Fatalf("the edit's text %q is not in lib.rs", c.old)
			}
			testutil.WriteFile(t, lib, strings.Replace(rustLib, c.old, c.new, 1))
			testutil.Git(t, f.root, "commit", "-qam", "head")
			in := f.input(t)
			sel, err := Select(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			if sel.Whole != "" || !reflect.DeepEqual(sel.Files, c.files) || !reflect.DeepEqual(sel.Keys(), c.picks) {
				t.Fatalf("whole %q files %v picks %v; want files %v picks %v", sel.Whole, sel.Files, picks(sel), c.files, c.picks)
			}
			carried := 0
			for _, tt := range sel.tests {
				if sel.carries(tt) {
					carried++
				}
			}
			if want := 2 - len(c.picks) - 2*len(c.files); carried != want {
				t.Errorf("carried %d of 2 tests, want %d", carried, want)
			}
			if got, want := RustTestChange(f.root, f.commit, "src/lib.rs", in.Changes.Files["src/lib.rs"]), len(c.files) > 0; got != want {
				t.Errorf("RustTestChange = %v, want %v (measure's changed tests use it)", got, want)
			}
		})
	}
}
