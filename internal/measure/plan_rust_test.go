package measure

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/testplan"
)

// Bug 4 of docs/design-cli.md §6 (ripgrep): a workspace member was its own
// module, nextest wrote the JUnit file under the workspace's target/ and
// `test` recorded 0 results. The member's module is now the workspace; its
// results, coverage and footprints come from one run, with ids naming each
// member's files. Bug 7 in the same run: the integration test imports
// calc::Calc, re-exported from the private module ops.
func TestRustPlanMeasuresAWorkspaceFromItsRoot(t *testing.T) {
	requireTools(t, "cargo", "cargo-nextest", "cargo-llvm-cov")
	root := discover.Resolve(t.TempDir())
	copyProject(t, filepath.Join("testdata", "rust-workspace"), root)
	ops := filepath.Join(root, "crates", "calc", "src", "ops.rs")
	if old := testplan.NearestMarker(ops, root, "Cargo.toml"); old != filepath.Join(root, "crates", "calc") {
		t.Fatalf("before, the module was the member crate: %s", old)
	}
	if dir, note := (rust{}).ModuleOf(root, ops); dir != root || note != "" {
		t.Fatalf("module of a member: %q %q", dir, note)
	}
	r := runPlan(t, rust{}, planEnv(root, "rust", ".", Level{Coverage: true, PerTest: true}))
	if r.failed {
		t.Fatalf("nextest failed:\n%s", r.output)
	}
	want := []string{"calc::ops::tests::caps_at_the_limit", "crates/calc/tests/it.rs::adds", "other::tests::doubles"}
	if got := caseIDs(r.run); !reflect.DeepEqual(got, want) {
		t.Fatalf("ids %q, want %q\n%s", got, want, r.output)
	}
	if got := covKeys(r.cov); !reflect.DeepEqual(got, []string{"crates/calc/src/ops.rs", "crates/other/src/lib.rs"}) {
		t.Fatalf("coverage files %v", got)
	}
	if f := r.cov.Files["crates/calc/src/ops.rs"]; len(f.Taken) == 0 || len(f.Hit) == 0 || r.cov.Granularity != "region" {
		t.Errorf("ops coverage %+v", f)
	}
	if r.doc == nil || len(r.doc.Tests) != 3 {
		t.Fatalf("footprints %v", r.doc)
	}
	for path, f := range r.doc.Files {
		if cf := r.cov.Files[path]; cf == nil || !reflect.DeepEqual(unitIDsOf(cf.Units), unitIDsOf(f.Units)) {
			t.Errorf("%s: coverage and footprint units differ", path)
		}
	}
	it := r.doc.Tests["crates/calc/tests/it.rs::adds"]
	if it == nil || !reflect.DeepEqual(it.Targets, []footprint.Target{{File: "crates/calc/src/ops.rs", Line: 6, Name: "new"}, {File: "crates/calc/src/ops.rs", Line: 10, Name: "add"}}) {
		t.Errorf("the integration test targets ops through the re-export: %+v", it)
	}
	if got := strings.Join(r.plan.Mutate.Command(root, "", nil).Argv, " "); !strings.HasPrefix(got, "cargo nextest run --no-fail-fast --config-file ") || r.plan.Mutate.ReportFile != "target/nextest/coderefinery/junit.xml" {
		t.Errorf("mutate %q", got)
	}
	narrowed := strings.Join(r.plan.Mutate.Command(root, "", []string{"tests/ops.rs::adds"}).Argv, " ")
	if !r.plan.Mutate.Selects || !strings.HasSuffix(narrowed, " -E test(=adds)") {
		t.Errorf("mutants are narrowed to the covering tests: %q", narrowed)
	}
	if !strings.Contains(r.plan.Toolchain, "rustc ") {
		t.Errorf("toolchain %q", r.plan.Toolchain)
	}
}
