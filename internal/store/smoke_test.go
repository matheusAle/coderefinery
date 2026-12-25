package store

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"testing"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
)

// TestSmokeMeasureAssayReopen walks the life of a store the way the CLI
// will: measure writes a snapshot, assay writes findings, the run is
// recorded in history, the process exits; the next process reuses the run
// by key and reads everything back.
func TestSmokeMeasureAssayReopen(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	s := openTest(t, root)
	key := RunKey{Layer: Results, InputHash: "sha256:in", Producer: 1}
	var snapID int64
	must(t, s.Update(ctx, func(tx *Tx) error {
		snap, err := tx.Snapshot("abc123", "tree-abc", false)
		if err != nil {
			return err
		}
		snapID = snap.ID
		mod, err := tx.Module("svc", "go", "go")
		if err != nil {
			return err
		}
		key.Module = mod.ID
		fv, err := tx.FileVersion("svc/calc.go", "blob1", 30)
		if err != nil {
			return err
		}
		if err := tx.Funcs([]Func{{FileVersion: fv, Namespace: "calc", Name: "Add", StartLine: 3, EndLine: 9, StartByte: -1, EndByte: -1, Complexity: 4}}); err != nil {
			return err
		}
		res, err := tx.NewRun(snap.ID, key)
		if err != nil {
			return err
		}
		if err := res.Tests([]Test{{Key: "example.com/svc::TestAdd", Status: TestPass, Duration: 0.01}}); err != nil {
			return err
		}
		cov, err := tx.NewRun(snap.ID, RunKey{Module: mod.ID, Layer: Coverage, InputHash: "sha256:in", Producer: 1})
		if err != nil {
			return err
		}
		if err := cov.Coverage([]FileCoverage{{FileVersion: fv, Granularity: "block", Exec: BitsRange(3, 9), Hit: BitsRange(3, 5)}}); err != nil {
			return err
		}
		if err := res.Finish(RunOK, "", 0.4); err != nil {
			return err
		}
		if err := cov.Finish(RunOK, "", 0.4); err != nil {
			return err
		}
		return tx.CompleteSnapshot(snap.ID)
	}))
	crap := findings.Finding{Key: findings.CrapKey("svc/calc.go", "calc", "Add"), File: "svc/calc.go", Line: 3, Value: 10.1, Threshold: 10, Over: true}
	must(t, s.Update(ctx, func(tx *Tx) error {
		return tx.WriteFindings(snapID, findings.Assay, []findings.Finding{crap}, nil)
	}))
	must(t, s.AppendHistory(ctx, HistoryLine{Commit: "abc123", Tree: "tree-abc", Event: "assay", Layers: []string{"results", "coverage"},
		Totals: map[string]float64{TotalFunctions: 1, TotalCrapOver: 1}}))
	_, err := s.GC(ctx, GCOptions{})
	must(t, err)
	must(t, s.Close())

	s = openTest(t, root)
	run, ok, err := s.FindRun(ctx, key)
	must(t, err)
	eq(t, "run reusable after reopen", []any{ok, run.Module.Dir, run.Status}, []any{true, "svc", RunOK})
	tests, err := s.Tests(ctx, run.ID)
	must(t, err)
	eq(t, "tests after reopen", tests, []Test{{Key: "example.com/svc::TestAdd", Status: TestPass, Duration: 0.01}})
	fs, err := s.Findings(ctx, snapID)
	must(t, err)
	must(t, crap.Fill())
	eq(t, "findings after reopen", fs, []findings.Finding{crap})
	hist, err := s.History(ctx)
	must(t, err)
	eq(t, "history after reopen", []any{len(hist), hist[0].Totals[TotalCrapOver]}, []any{1, 1.0})
	hits, err := s.Search(ctx, "TestAdd", "", 0)
	must(t, err)
	eq(t, "search after reopen", []string{hits[0].Key}, []string{"example.com/svc::TestAdd"})
	snap, _, err := s.FindSnapshot(ctx, "abc123", "tree-abc")
	must(t, err)
	eq(t, "snapshot complete", snap.Complete, true)
}

// BenchmarkFootprints10k stores a synthetic per-test footprint set (10 000
// tests × 20 of 500 source files, ~40 lines each) in one run, then runs the
// impact query (which tests touch a changed hunk) and a union/Jaccard query
// over it. Run: go test ./internal/store -run '^$' -bench Footprints10k -benchtime 1x
func BenchmarkFootprints10k(b *testing.B) {
	const tests, files, perTest, linesPerFile = 10000, 500, 20, 400
	ctx := context.Background()
	for range b.N {
		b.StopTimer()
		rng := rand.New(rand.NewSource(1))
		root := b.TempDir()
		s, err := Open(ctx, root, Options{Tool: "bench"})
		if err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		start := time.Now()
		var runID int64
		fvs := make([]int64, files)
		err = s.Update(ctx, func(tx *Tx) error {
			snap, err := tx.Snapshot("c", "t", false)
			if err != nil {
				return err
			}
			mod, err := tx.Module(".", "python", "pytest")
			if err != nil {
				return err
			}
			for i := range fvs {
				if fvs[i], err = tx.FileVersion(fmt.Sprintf("src/pkg%03d/mod%03d.py", i/50, i), fmt.Sprintf("blob%d", i), linesPerFile); err != nil {
					return err
				}
			}
			rw, err := tx.NewRun(snap.ID, RunKey{Module: mod.ID, Layer: Footprints, InputHash: "h", Producer: 1})
			if err != nil {
				return err
			}
			runID = rw.ID()
			ts := make([]Test, tests)
			for i := range ts {
				ts[i] = Test{Key: fmt.Sprintf("tests/test_mod%03d.py::test_case_%05d", i%files, i), Status: TestPass, Duration: 0.01}
			}
			if err := rw.Tests(ts); err != nil {
				return err
			}
			fps := make([]Footprint, 0, tests*perTest)
			for i := range ts {
				for _, f := range rng.Perm(files)[:perTest] {
					start := 1 + rng.Intn(linesPerFile-60)
					var lines Bits
					for l := start; l < start+40; l += 1 + rng.Intn(2) {
						lines.Set(l)
					}
					fps = append(fps, Footprint{Test: ts[i].Key, FileVersion: fvs[f], Lines: lines})
				}
			}
			if err := rw.Footprints(fps); err != nil {
				return err
			}
			return rw.Finish(RunOK, "", 0)
		})
		if err != nil {
			b.Fatal(err)
		}
		insert := time.Since(start)

		start = time.Now()
		touched := 0
		for q := range 100 {
			lo := 1 + q*3
			ks, err := s.TestsTouching(ctx, runID, fvs[q*5%files], lo, lo+5)
			if err != nil {
				b.Fatal(err)
			}
			touched += len(ks)
		}
		impact := time.Since(start) / 100

		start = time.Now()
		var union []byte
		var meanJaccard float64
		if err := s.r.QueryRowContext(ctx, `SELECT bits_union(lines), avg(bits_jaccard(lines, x'ffffffffffff'))
			FROM footprint WHERE fv_id = ?`, fvs[7]).Scan(&union, &meanJaccard); err != nil {
			b.Fatal(err)
		}
		agg := time.Since(start)
		b.StopTimer()
		if touched == 0 || Bits(union).Count() == 0 {
			b.Fatalf("synthetic data matched nothing: touched %d, union %d", touched, Bits(union).Count())
		}
		must(b, s.Close())
		var size int64
		for _, suffix := range []string{"", "-wal"} {
			if info, err := os.Stat(DBPath(root) + suffix); err == nil {
				size += info.Size()
			}
		}
		b.ReportMetric(insert.Seconds(), "insert-s")
		b.ReportMetric(float64(impact.Microseconds())/1000, "impact-query-ms")
		b.ReportMetric(float64(agg.Microseconds())/1000, "union-query-ms")
		b.ReportMetric(float64(size)/(1<<20), "db-MB")
		b.ReportMetric(float64(tests*perTest), "footprint-rows")
		b.StartTimer()
	}
}
