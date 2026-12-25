package stats

import (
	"context"
	"testing"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// execWorld is pdfxray's report in miniature: crates/raw/src/parser.rs is
// loaded by raw's unit suite (the tool's 4 executable lines, 3 hit) and
// never by the root project's integration suite (our parser's 6 lines, no
// hit); crates/raw/src/extra.rs no
// suite's tool loaded (the parser's 2 lines in both); crates/raw/src/e2e.rs
// only an e2e suite's tool loaded (3 lines, 1 hit), the unit suites hold the
// parser's 5.
const (
	parserRs = "crates/raw/src/parser.rs"
	extraRs  = "crates/raw/src/extra.rs"
	e2eRs    = "crates/raw/src/e2e.rs"
)

type execRow struct {
	path      string
	exec, hit []int
	parsed    bool
}

func execWorld(t *testing.T) (*store.Store, *Snap) {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(ctx, t.TempDir(), store.Options{Tool: "vtest", Now: func() time.Time { return time.Unix(0, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	suites := []struct {
		project, suite, kind string
		rows                 []execRow
	}{
		{"crates/raw", "unit", "", []execRow{{parserRs, []int{37, 60, 61, 62}, []int{60, 61, 62}, false},
			{extraRs, []int{3, 4}, nil, true}, {e2eRs, []int{2, 3, 4, 5, 9}, nil, true}}},
		{".", "integration", "", []execRow{{parserRs, []int{37, 38, 39, 60, 61, 62}, nil, true},
			{extraRs, []int{3, 4}, nil, true}, {e2eRs, []int{2, 3, 4, 5, 9}, nil, true}}},
		{"crates/app", "browser", store.KindE2E, []execRow{{e2eRs, []int{2, 3, 4}, []int{2}, false}}},
	}
	var snapID int64
	err = s.Update(ctx, func(tx *store.Tx) error {
		snap, err := tx.Snapshot("c1", "tree1", false)
		if err != nil {
			return err
		}
		snapID = snap.ID
		fvs := map[string]int64{}
		for _, p := range []string{parserRs, extraRs, e2eRs} {
			if fvs[p], err = tx.FileVersion(p, "blob-"+p, 80); err != nil {
				return err
			}
		}
		for _, su := range suites {
			mod, err := tx.Module(su.project, "rust", "nextest")
			if err != nil {
				return err
			}
			u, err := tx.Suite(mod.ID, su.suite, "nextest", su.kind)
			if err != nil {
				return err
			}
			rw, err := tx.NewRun(snap.ID, store.RunKey{Module: mod.ID, Suite: u.ID, Layer: store.Coverage, InputHash: "h", Producer: 5,
				Options: `{"suite":"` + su.suite + `"}`})
			if err != nil {
				return err
			}
			var rows []store.FileCoverage
			for _, r := range su.rows {
				gran := "region"
				if r.parsed {
					gran = "line"
				}
				rows = append(rows, store.FileCoverage{FileVersion: fvs[r.path], Granularity: gran, Exec: store.BitsOf(r.exec...),
					Hit: store.BitsOf(r.hit...), Parsed: r.parsed})
			}
			if err := rw.Coverage(rows); err != nil {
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
	snap, ok, err := s.SnapshotByID(ctx, snapID)
	if err != nil || !ok {
		t.Fatal(err)
	}
	sn, err := Load(ctx, s, snap)
	if err != nil {
		t.Fatal(err)
	}
	return s, sn
}

// The union of a suite that loaded a file and one that never did is the
// loading suite's numbers: the tool's executable lines are the file
// version's, the parser's never OR'ed with them; a file no suite's tool
// loaded keeps the parser's; an e2e suite's tool speaks for the version
// too, its hits still apart.
func TestTheUnionReadsTheToolsExecutableLinesNeverTheParsers(t *testing.T) {
	ctx := context.Background()
	s, sn := execWorld(t)
	u, err := sn.Union(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "parser.rs exec", u.Cov[parserRs].Exec.Ints(), []int{37, 60, 61, 62})
	eq(t, "parser.rs hit", u.Cov[parserRs].Hit.Ints(), []int{60, 61, 62})
	eq(t, "extra.rs: only the parser", u.Cov[extraRs].Exec.Ints(), []int{3, 4})
	eq(t, "e2e.rs: the e2e suite's tool", u.Cov[e2eRs].Exec.Ints(), []int{2, 3, 4})
	eq(t, "e2e.rs hit by no unit suite", u.Cov[e2eRs].Hit.Ints(), []int(nil))
	eq(t, "e2e apart", []any{u.E2E[e2eRs].Exec.Ints(), u.E2E[e2eRs].Hit.Ints()}, []any{[]int{2, 3, 4}, []int{2}})
	tally := TallyUnion(sn, u, func(p string) bool { return p == parserRs })
	eq(t, "the union of both suites is raw unit's numbers", tally.Numbers()[Coverage], 75.0)
	// smoke: the whole repository counts 4 + 2 + 3 executable lines, 3 hit
	eq(t, "repository", TallyUnion(sn, u, nil).Numbers()[Coverage], 33.3)
}

// A suite's own numbers count a file its tool never loaded with the lines
// another suite's tool reported: the root's integration suite counts 4
// lines of parser.rs (raw unit's tool), not the parser's 6, and e2e.rs's 3
// (the e2e suite's tool), not 5: 4 + 2 + 3.
func TestASuitesOwnNumbersCountTheToolsLinesOfAFileItNeverLoaded(t *testing.T) {
	ctx := context.Background()
	s, sn := execWorld(t)
	raw, _, err := Own(ctx, s, sn, "crates/raw", "unit")
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "raw unit: 3 hit of 4 + 2 + 3", raw[Coverage], 33.3)
	it, _, err := sn.own(ctx, s, ".", "integration")
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "the root's integration suite: exec and hit", []int{it.Exec, it.Hit}, []int{9, 0})
	tool, err := sn.toolExec(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "smoke: the tools' lines by version", []any{len(tool), tool.Exec(store.FileCoverage{FileVersion: 1, Exec: store.BitsOf(1), Parsed: true}).Count()},
		[]any{2, 4})
}
