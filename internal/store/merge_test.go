package store

import (
	"context"
	"testing"
)

// uidsOf names a unit bitset of a file version by unit id.
func uidsOf(t *testing.T, s *Store, fv int64, b Bits) []string {
	t.Helper()
	units, err := s.Units(context.Background(), fv)
	must(t, err)
	byOrd := map[int]string{}
	for _, u := range units {
		byOrd[u.Ord] = u.UID
	}
	var out []string
	for _, k := range b.Ints() {
		out = append(out, byOrd[k])
	}
	return out
}

// Every layer of writeFixture's snapshot copied into another store reads
// back the same, with the unit bitsets remapped onto the target's own
// ordinals (it already knew src/calc.py's units in another order), and a
// second copy of the same runs links them instead of copying again.
func TestCopyRunCopiesEveryLayerAndRemapsUnits(t *testing.T) {
	ctx := context.Background()
	src := openTest(t, "")
	fx := writeFixture(t, src)
	dst := openTest(t, "")
	var head Snapshot
	must(t, dst.Update(ctx, func(tx *Tx) error {
		fv, err := tx.FileVersion("src/calc.py", "blob-calc", 40)
		if err != nil {
			return err
		}
		if _, err := tx.Units(fv, []Unit{{UID: "b27", Kind: "branch", Line: 27}, {UID: "other", Kind: "arc", Line: 9}}); err != nil {
			return err
		}
		head, err = tx.Snapshot("c0ffee", "tree1", false)
		return err
	}))
	runs, err := src.Runs(ctx, fx.snap.ID)
	must(t, err)
	copied := map[Layer]int64{}
	copyAll := func() {
		must(t, dst.Update(ctx, func(tx *Tx) error {
			for _, r := range runs {
				id, err := tx.CopyRun(src, r, head.ID)
				if err != nil {
					return err
				}
				copied[r.Key.Layer] = id
			}
			return nil
		}))
	}
	copyAll()
	got, err := dst.Runs(ctx, head.ID)
	must(t, err)
	var layers []string
	for _, r := range got {
		layers = append(layers, string(r.Key.Layer)+":"+string(r.Status)+" "+r.Module.Dir+" "+r.Module.Lang+" "+r.Tool)
	}
	eq(t, "runs of the copy", layers, []string{"coverage:ok . python v9.9.9-test", "footprints:ok . python v9.9.9-test",
		"mutants:ok . python v9.9.9-test", "renders:ok . python v9.9.9-test", "results:failed . python v9.9.9-test"})
	eq(t, "the footprints run keeps its note and seconds", []any{got[1].Note, got[1].Seconds, got[1].Created},
		[]any{"coverage.py 7.17.1: no per-test arcs", 3.0, t0})

	tests, err := dst.Tests(ctx, copied[Results])
	must(t, err)
	want, err := src.Tests(ctx, fx.results)
	must(t, err)
	eq(t, "tests", tests, want)
	logs, err := dst.Logs(ctx, copied[Results])
	must(t, err)
	eq(t, "the results run's logs, by test, kind and signature", logs, fixtureLogs)

	cov, err := dst.Coverage(ctx, copied[Coverage])
	must(t, err)
	eq(t, "coverage paths and lines", []any{cov[0].Path, cov[0].Exec, cov[0].Hit, cov[1].Path, cov[1].Exec},
		[]any{"src/calc.py", BitsOf(1, 2, 3, 4, 6, 12, 14), BitsOf(1, 2, 3, 4), "src/util.py", BitsOf(1, 2)})
	eq(t, "a parser row stays one", []bool{cov[0].Parsed, cov[1].Parsed}, []bool{false, true})
	eq(t, "the reported units by id, on the target's ordinals", uidsOf(t, dst, cov[0].FileVersion, cov[0].Units),
		[]string{"b27", "3->4", "3->6", "14.2,16.9"})
	eq(t, "the taken unit", uidsOf(t, dst, cov[0].FileVersion, cov[0].Taken), []string{"3->4"})
	methods, err := dst.Methods(ctx, copied[Coverage])
	must(t, err)
	paths, err := dst.FilePaths(ctx, []int64{methods[0].FileVersion})
	must(t, err)
	eq(t, "the method counter's file", []any{paths[methods[0].FileVersion], methods[0].Missed}, []any{"src/util.py", 7})

	fps, err := dst.Footprints(ctx, copied[Footprints])
	must(t, err)
	eq(t, "footprints", []any{len(fps), fps[1].Test, fps[1].Path, fps[1].Lines, uidsOf(t, dst, fps[1].FileVersion, fps[1].Units)},
		[]any{3, "tests/test_calc.py::Rates::test_rate[gold]", "src/util.py", BitsOf(1), []string(nil)})
	eq(t, "the footprint's unit", uidsOf(t, dst, fps[0].FileVersion, fps[0].Units), []string{"14.2,16.9"})
	targets, err := dst.Targets(ctx, copied[Footprints])
	must(t, err)
	funcs, err := dst.MutantFuncs(ctx, copied[Mutants])
	must(t, err)
	eq(t, "the target resolves to the copied function", []any{targets[1].Name, funcs[targets[1].Func].Name, funcs[targets[1].Func].Digest},
		[]any{"add", "add", "d-add"})

	ms, err := dst.Mutants(ctx, copied[Mutants])
	must(t, err)
	var rows []string
	for _, m := range ms {
		rows = append(rows, funcs[m.Func].Path+" "+funcs[m.Func].Name+" "+m.Site+" "+string(m.Outcome))
	}
	eq(t, "mutants by function", rows, []string{"src/calc.py add s1 killed", "src/calc.py add s2 survived",
		"src/calc.py rate s3 killed", "src/calc.py rate s4 uncovered"})
	eq(t, "killers and sentinels", []any{ms[0].KilledBy, ms[2].Sentinel, ms[1].Narrowed, ms[3].CarriedFrom != 0},
		[]any{[]string{"tests/test_calc.py::Rates::test_rate[gold]", "tests/test_calc.py::test_add"}, SentinelTimeout, true, true})
	renders, err := dst.Renders(ctx, copied[Renders])
	must(t, err)
	eq(t, "renders", renders[0].Component, "Card")

	before := copied[Mutants]
	copyAll()
	eq(t, "a run stored under the same key is linked, not copied again", copied[Mutants], before)
	eq(t, "runs in the store", strs(t, dst, "SELECT count(*) FROM run"), []string{"5"})
}

// UnlinkSnapshot empties a snapshot; the runs stay for GC.
func TestUnlinkSnapshotKeepsTheRuns(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, "")
	fx := writeFixture(t, s)
	must(t, s.Update(ctx, func(tx *Tx) error { return tx.UnlinkSnapshot(fx.snap.ID) }))
	runs, err := s.Runs(ctx, fx.snap.ID)
	must(t, err)
	eq(t, "runs linked", len(runs), 0)
	eq(t, "runs stored", strs(t, s, "SELECT count(*) FROM run"), []string{"5"})
	head, ok, err := s.HeadSnapshot(ctx)
	must(t, err)
	eq(t, "the head snapshot", []any{ok, head.ID}, []any{true, fx.snap.ID})
}
