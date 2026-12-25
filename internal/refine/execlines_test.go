package refine

import (
	"context"
	"slices"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// refine's gaps read one set of executable lines per file version: a
// suite's row of a file its tool never loaded (our parser's lines, more of
// them) takes the lines the other suite's tool reported, so neither the
// union nor that suite's own row counts the parser's.
func TestRefineReadsTheToolsLinesOfAFileASuiteNeverLoaded(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, t.TempDir(), store.Options{Tool: "vtest"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var snap store.Snapshot
	err = s.Update(ctx, func(tx *store.Tx) error {
		if snap, err = tx.Snapshot("c1", "tree1", false); err != nil {
			return err
		}
		fv, err := tx.FileVersion(corePath, "blob", 18)
		if err != nil {
			return err
		}
		for _, su := range []struct {
			project string
			row     store.FileCoverage
		}{
			{"core", store.FileCoverage{FileVersion: fv, Granularity: "branch", Exec: store.BitsOf(2, 3, 4, 10), Hit: store.BitsOf(2, 10)}},
			{"api", store.FileCoverage{FileVersion: fv, Granularity: "line", Exec: store.BitsOf(1, 2, 3, 4, 9, 10), Parsed: true}},
		} {
			mod, err := tx.Module(su.project, "python", "pytest")
			if err != nil {
				return err
			}
			u, err := tx.Suite(mod.ID, "unit", "pytest", "")
			if err != nil {
				return err
			}
			rw, err := tx.NewRun(snap.ID, store.RunKey{Module: mod.ID, Suite: u.ID, Layer: store.Coverage, InputHash: "h", Producer: 5, Options: `{"suite":"unit"}`})
			if err != nil {
				return err
			}
			if err := rw.Coverage([]store.FileCoverage{su.row}); err != nil {
				return err
			}
			if err := rw.Finish(store.RunOK, "", 1); err != nil {
				return err
			}
		}
		return tx.CompleteSnapshot(snap.ID)
	})
	if err != nil {
		t.Fatal(err)
	}
	d, err := load(ctx, s, snap, nil)
	if err != nil {
		t.Fatal(err)
	}
	union := d.union()
	if len(union) != 1 || !slices.Equal(union[0].exec.Ints(), []int{2, 3, 4, 10}) || !slices.Equal(union[0].hit.Ints(), []int{2, 10}) {
		t.Fatalf("union %+v", union)
	}
	for _, rc := range d.covRuns {
		if got := rc.files[corePath].exec.Ints(); !slices.Equal(got, []int{2, 3, 4, 10}) {
			t.Errorf("%s's row: exec %v", rc.run.Module.Dir, got)
		}
	}
	if len(d.covRuns) != 2 {
		t.Errorf("smoke: both suites' runs are read: %d", len(d.covRuns))
	}
}
