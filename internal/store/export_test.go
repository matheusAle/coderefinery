package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// secondSnapshot adds a snapshot with its own results run and file
// version beside writeFixture's, and returns it.
func secondSnapshot(t *testing.T, s *Store, fx fixture) Snapshot {
	t.Helper()
	var snap Snapshot
	must(t, s.Update(context.Background(), func(tx *Tx) error {
		var err error
		if snap, err = tx.Snapshot("c0ffee", "tree2", true); err != nil {
			return err
		}
		if _, err := tx.FileVersion("src/other.py", "blob-other", 3); err != nil {
			return err
		}
		rw, err := tx.NewRun(snap.ID, RunKey{Module: fx.mod.ID, Layer: Results, InputHash: "other", Producer: 1})
		if err != nil {
			return err
		}
		if err := rw.Tests([]Test{{Key: "t::onlyInTwo", Status: TestPass}}); err != nil {
			return err
		}
		return rw.Finish(RunOK, "", 1)
	}))
	return snap
}

func TestSnapshotByIDAndFilePaths(t *testing.T) {
	s := openTest(t, "")
	ctx := context.Background()
	fx := writeFixture(t, s)
	got, ok, err := s.SnapshotByID(ctx, fx.snap.ID)
	must(t, err)
	eq(t, "snapshot by id", []any{ok, got.Commit, got.Tree}, []any{true, "c0ffee", "tree1"})
	_, ok, err = s.SnapshotByID(ctx, 999)
	must(t, err)
	eq(t, "absent snapshot", ok, false)
	paths, err := s.FilePaths(ctx, []int64{fx.fvUtil, fx.fvCalc, fx.fvCalc, 999})
	must(t, err)
	eq(t, "paths by file version", paths, map[int64]string{fx.fvCalc: "src/calc.py", fx.fvUtil: "src/util.py"})
}

func TestVacuumIntoCopiesTheWholeStore(t *testing.T) {
	s := openTest(t, "")
	ctx := context.Background()
	fx := writeFixture(t, s)
	two := secondSnapshot(t, s, fx)
	copyRoot := t.TempDir()
	must(t, os.MkdirAll(Dir(copyRoot), 0o777))
	must(t, s.VacuumInto(ctx, DBPath(copyRoot)))
	c := openTest(t, copyRoot)
	snaps, err := c.Snapshots(ctx)
	must(t, err)
	eq(t, "both snapshots copied", len(snaps), 2)
	runs, err := c.Runs(ctx, two.ID)
	must(t, err)
	tests, err := c.Tests(ctx, runs[0].ID)
	must(t, err)
	eq(t, "the copy reads its rows", tests[0].Key, "t::onlyInTwo")
	if err := s.VacuumInto(ctx, DBPath(copyRoot)); err == nil {
		t.Fatal("VACUUM INTO an existing non-empty file must fail")
	}
}

func TestBundleSnapshotKeepsOneSnapshotAndWhatItReaches(t *testing.T) {
	s := openTest(t, "")
	ctx := context.Background()
	fx := writeFixture(t, s)
	secondSnapshot(t, s, fx)
	must(t, s.AppendHistory(ctx, HistoryLine{Commit: "c0ffee", Tree: "tree1", Event: "measure"}))
	wantRuns, err := s.Runs(ctx, fx.snap.ID)
	must(t, err)
	wantMutants, err := s.Mutants(ctx, fx.mu)
	must(t, err)

	root := t.TempDir()
	must(t, os.MkdirAll(Dir(root), 0o777))
	must(t, s.BundleSnapshot(ctx, fx.snap.ID, DBPath(root)))
	b := openTest(t, root)
	snaps, err := b.Snapshots(ctx)
	must(t, err)
	eq(t, "one snapshot", len(snaps), 1)
	eq(t, "the bundled one", []any{snaps[0].ID, snaps[0].Tree}, []any{fx.snap.ID, "tree1"})
	runs, err := b.Runs(ctx, fx.snap.ID)
	must(t, err)
	eq(t, "its runs", runs, wantRuns)
	mutants, err := b.Mutants(ctx, fx.mu)
	must(t, err)
	eq(t, "its mutants and kills", mutants, wantMutants)
	eq(t, "the other snapshot's run is gone", strs(t, b, "SELECT count(*) FROM test WHERE key = 't::onlyInTwo'"), []string{"0"})
	eq(t, "the other snapshot's file is gone", strs(t, b, "SELECT count(*) FROM file WHERE path = 'src/other.py'"), []string{"0"})
	eq(t, "no history in a bundle", strs(t, b, "SELECT count(*) FROM history"), []string{"0"})
	if err := s.BundleSnapshot(ctx, 999, filepath.Join(root, "x.db")); err == nil {
		t.Fatal("bundling an absent snapshot must fail")
	}
}
