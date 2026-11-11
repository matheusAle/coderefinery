package measure

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/config"
	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/store"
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
	if got := strings.Join(r.plan.Mutate.Command(root, "", nil).Argv, " "); !strings.HasPrefix(got, "cargo nextest run --workspace --no-fail-fast --no-tests=pass --config-file ") || r.plan.Mutate.ReportFile != "target/nextest/coderefinery/junit.xml" {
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

// 2026-11-09 re-benchmark, bug 3 (ripgrep): a workspace whose root
// Cargo.toml is also a package ran only the root package's tests (cargo's
// default members), 437 of 1208, and reported only its files' coverage.
// Every member's tests run, at both levels.
func TestRustPlanRunsEveryMemberOfAWorkspaceWhoseRootIsAPackage(t *testing.T) {
	requireTools(t, "cargo", "cargo-nextest", "cargo-llvm-cov")
	for _, level := range []Level{{Coverage: true}, {Coverage: true, PerTest: true}} {
		root := discover.Resolve(t.TempDir())
		copyProject(t, filepath.Join("testdata", "rust-root-workspace"), root)
		if dir, _ := (rust{}).ModuleOf(root, filepath.Join(root, "crates", "util", "src", "lib.rs")); dir != root {
			t.Fatalf("the member's module is the root workspace: %q", dir)
		}
		r := runPlan(t, rust{}, planEnv(root, "rust", ".", level))
		if r.failed {
			t.Fatalf("nextest failed:\n%s", r.output)
		}
		if got, want := caseIDs(r.run), []string{"app::tests::greets", "util::tests::shouts"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("per-test %v: ids %q, want %q\n%s", level.PerTest, got, want, r.output)
		}
		if got := covKeys(r.cov); !reflect.DeepEqual(got, []string{"crates/util/src/lib.rs", "src/lib.rs"}) {
			t.Fatalf("per-test %v: coverage files %v", level.PerTest, got)
		}
		if f := r.cov.Files["crates/util/src/lib.rs"]; len(f.Hit) == 0 {
			t.Errorf("per-test %v: the member's file ran: %+v", level.PerTest, f)
		}
		if level.PerTest && (r.doc == nil || r.doc.Tests["util::tests::shouts"] == nil || r.doc.Tests["app::tests::greets"] == nil || len(r.doc.Tests) != 2) {
			t.Errorf("footprints of both members' tests: %v", r.doc)
		}
	}
}

// 2026-11-09 re-benchmark, bug 4 (ripgrep fuzz/): a cargo workspace with no
// tests made nextest say "no tests to run", left llvm-cov without profiles
// and measure exited 2. Zero tests is a result: it is stored, nothing is
// covered, measure exits 0 with a note, at both levels.
func TestMeasureStoresACargoWorkspaceWithNoTestsAsZeroTests(t *testing.T) {
	requireTools(t, "cargo", "cargo-nextest", "cargo-llvm-cov")
	for _, perTest := range []bool{false, true} {
		root := discover.Resolve(t.TempDir())
		copyProject(t, filepath.Join("testdata", "rust-no-tests"), root)
		var log strings.Builder
		rep, err := Run(context.Background(), Options{Root: root, Config: config.Default(), PerTest: perTest, Repeat: 1, Stderr: &log})
		if err != nil {
			t.Fatal(err)
		}
		if rep.Exit != 0 || len(rep.Modules) != 1 {
			t.Fatalf("per-test %v: exit %d, modules %+v\n%s", perTest, rep.Exit, rep.Modules, log.String())
		}
		m := rep.Modules[0]
		want := []store.Layer{store.Results, store.Coverage}
		if perTest {
			want = append(want, store.Footprints)
		}
		var got []store.Layer
		for _, l := range m.Layers {
			got = append(got, l.Layer)
			if l.Status != store.RunOK {
				t.Errorf("per-test %v: %s %s: %s", perTest, l.Layer, l.Status, l.Note)
			}
			if l.Layer == store.Coverage && l.Note != "no tests ran: nothing is covered" {
				t.Errorf("per-test %v: coverage note %q", perTest, l.Note)
			}
		}
		if !reflect.DeepEqual(got, want) || m.Tests != (Counts{}) || m.Action != ActionRan {
			t.Errorf("per-test %v: %s layers %v tests %+v", perTest, m.Action, got, m.Tests)
		}
	}
}
