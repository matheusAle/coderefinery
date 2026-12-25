package measure

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// workspaceCall runs `cargo nextest run --workspace` from the root of a
// copy of testdata/<fixture> at level.
func workspaceCall(t *testing.T, fixture string, level Level) (string, familyRun) {
	t.Helper()
	requireTools(t, "cargo", "cargo-nextest", "cargo-llvm-cov")
	root := discover.Resolve(t.TempDir())
	copyProject(t, filepath.Join("testdata", fixture), root)
	inv := callInvocation(root, &Call{Project: ".", Suite: "test", Command: []string{"cargo", "nextest", "run", "--workspace"}})
	r := runFamily(t, inv, level, runner.Selection{})
	if r.out.exit != 0 || r.out.results == nil || r.out.coverage == nil {
		t.Fatalf("exit %d, results %q, coverage %q\n%s", r.out.exit, r.out.resultErr, r.out.covErr, r.log)
	}
	return root, r
}

// Bug 4 of docs/design-cli.md §6 (ripgrep): nextest wrote the JUnit file
// under the workspace's target/ and a member recorded 0 results. A call
// from the workspace root reads results, coverage and footprints of every
// member from one run, with ids naming each member's files. Bug 7 in the
// same run: the integration test imports calc::Calc, re-exported from the
// private module ops.
func TestRustCallMeasuresAWorkspaceFromItsRoot(t *testing.T) {
	root, r := workspaceCall(t, "rust-workspace", Level{Coverage: true, PerTest: true})
	want := []string{"calc::ops::tests::caps_at_the_limit", "crates/calc/tests/it.rs::adds", "other::tests::doubles"}
	if got := caseIDs(r.out.results); !reflect.DeepEqual(got, want) {
		t.Fatalf("ids %q, want %q\n%s", got, want, r.log)
	}
	cov := r.out.coverage
	if got := covKeys(cov); !reflect.DeepEqual(got, []string{"crates/calc/src/ops.rs", "crates/other/src/lib.rs"}) {
		t.Fatalf("coverage files %v", got)
	}
	if f := cov.Files["crates/calc/src/ops.rs"]; len(f.Taken) == 0 || len(f.Hit) == 0 || cov.Granularity != footprint.GranRegion {
		t.Errorf("ops coverage %+v", f)
	}
	doc := r.footprints(t)
	if len(doc.Tests) != 3 {
		t.Fatalf("footprints of %d tests", len(doc.Tests))
	}
	for path, f := range doc.Files {
		if cf := cov.Files[path]; cf == nil || !reflect.DeepEqual(unitIDsOf(cf.Units), unitIDsOf(f.Units)) {
			t.Errorf("%s: coverage and footprint units differ", path)
		}
	}
	it := doc.Tests["crates/calc/tests/it.rs::adds"]
	if it == nil || !reflect.DeepEqual(it.Targets, []footprint.Target{{File: "crates/calc/src/ops.rs", Line: 6, Name: "new"}, {File: "crates/calc/src/ops.rs", Line: 10, Name: "add"}}) {
		t.Errorf("the integration test targets ops through the re-export: %+v", it)
	}
	m := callMutate(r.inv)
	narrowed := m.Command(root, filepath.Join(root, "w", "results.xml"), []string{"tests/ops.rs::adds"})
	if got := strings.Join(narrowed.Argv, " "); !m.Selects || !strings.HasPrefix(got, "cargo nextest run --workspace ") || !strings.HasSuffix(got, " -E test(=adds)") {
		t.Errorf("mutants run the call's command narrowed to the covering tests: %q", got)
	}
}

// 2026-11-09 re-benchmark, bug 3 (ripgrep): a workspace whose root
// Cargo.toml is also a package ran only the root package's tests (cargo's
// default members). With --workspace in the call, every member's tests run
// and their files are covered, at both levels.
func TestRustCallRunsEveryMemberOfAWorkspaceWhoseRootIsAPackage(t *testing.T) {
	for _, level := range []Level{{Coverage: true}, {Coverage: true, PerTest: true}} {
		_, r := workspaceCall(t, "rust-root-workspace", level)
		if got, want := caseIDs(r.out.results), []string{"app::tests::greets", "util::tests::shouts"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("per-test %v: ids %q, want %q\n%s", level.PerTest, got, want, r.log)
		}
		if got := covKeys(r.out.coverage); !reflect.DeepEqual(got, []string{"crates/util/src/lib.rs", "src/lib.rs"}) {
			t.Fatalf("per-test %v: coverage files %v", level.PerTest, got)
		}
		if f := r.out.coverage.Files["crates/util/src/lib.rs"]; len(f.Hit) == 0 {
			t.Errorf("per-test %v: the member's file ran: %+v", level.PerTest, f)
		}
		if level.PerTest {
			if doc := r.footprints(t); doc.Tests["util::tests::shouts"] == nil || doc.Tests["app::tests::greets"] == nil || len(doc.Tests) != 2 {
				t.Errorf("footprints of both members' tests: %v", doc.Tests)
			}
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
		call := &Call{Project: ".", Suite: "test", Command: []string{"cargo", "nextest", "run", "--workspace"}}
		rep, err := Run(context.Background(), Options{Root: root, Config: config.Default(), Call: call, PerTest: perTest, Repeat: 1, Stderr: &log})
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
			// a member file llvm-cov never loaded counts at 0 % (design-monorepo §13.4)
			if l.Layer == store.Coverage && l.Note != "no tests ran: nothing is covered" && l.Note != "no tests ran: nothing is covered; "+UnloadedNote(1) {
				t.Errorf("per-test %v: coverage note %q", perTest, l.Note)
			}
		}
		if !reflect.DeepEqual(got, want) || m.Tests != (Counts{}) || m.Action != ActionRan || m.Suite != "test" {
			t.Errorf("per-test %v: %s %s layers %v tests %+v", perTest, m.Suite, m.Action, got, m.Tests)
		}
	}
}
