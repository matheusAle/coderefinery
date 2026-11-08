package history

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/matheusAle/coderefinery/internal/findings"
	"github.com/matheusAle/coderefinery/internal/store"
)

func eq(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %#v\nwant %#v", what, got, want)
	}
}

func line(at, commit, event string, totals map[string]float64, layers ...string) store.HistoryLine {
	return store.HistoryLine{Schema: 1, At: at, Commit: commit, Tree: "t" + commit, Event: event, Layers: layers, Totals: totals}
}

// Counts names every judged kind, 0 when clean, and counts only findings
// over their threshold, accepted ones included.
func TestCountsAreOverThresholdFindingsOfJudgedKinds(t *testing.T) {
	fs := []findings.Finding{
		{Kind: findings.Crap, Over: true}, {Kind: findings.Crap, Over: true, Status: findings.Accepted},
		{Kind: findings.Crap, Over: false}, {Kind: findings.Dup, Over: true}, {Kind: findings.Survivor, Over: true},
	}
	got := Counts(fs, map[findings.Kind]bool{findings.Crap: true, findings.JSX: true, findings.Dup: false})
	eq(t, "totals", got, map[string]float64{"crap_over": 2, "jsx_pairs": 0})
	eq(t, "every kind has a total key", func() []findings.Kind {
		var missing []findings.Kind
		for _, k := range findings.Kinds() {
			if TotalKey(k) == "" {
				missing = append(missing, k)
			}
		}
		return missing
	}(), []findings.Kind(nil))
}

// Judged reads the latest assay and the latest refine line of one
// snapshot: an --only run after a full one narrows what counts as judged.
func TestJudgedIsTheLatestAssayAndRefineLineOfTheSnapshot(t *testing.T) {
	lines := []store.HistoryLine{
		line("2026-11-01T00:00:00Z", "a", Assay, map[string]float64{"crap_over": 3, "dup_pairs": 0}),
		line("2026-11-01T00:01:00Z", "a", Refine, map[string]float64{"zero_kill": 0, "shadowed": 1, "survived": 2}),
		line("2026-11-01T00:02:00Z", "a", Assay, map[string]float64{"crap_over": 2}),
		line("2026-11-01T00:03:00Z", "a", Measure, map[string]float64{"jsx_pairs": 1}), // not a judging event
		line("2026-11-01T00:04:00Z", "b", Assay, map[string]float64{"react_violations": 0}),
	}
	eq(t, "snapshot a", Judged(lines, "a", "ta"), map[findings.Kind]bool{findings.Crap: true, findings.ZeroKill: true,
		findings.Shadowed: true, findings.Survivor: true})
	eq(t, "unknown snapshot", Judged(lines, "c", "tc"), map[findings.Kind]bool{})
}

// Fold keeps one row per snapshot: each total from the latest line that
// carries it, the union of layers and events, newest first.
func TestFoldIsOneRowPerSnapshotNewestFirst(t *testing.T) {
	rows := Fold([]store.HistoryLine{
		line("2026-11-01T10:00:00Z", "a", Measure, map[string]float64{"tests": 8, "suite_s": 1.5}, "coverage", "results"),
		line("2026-11-01T10:01:00Z", "a", Assay, map[string]float64{"crap_over": 3}),
		line("2026-11-02T09:00:00Z", "b", Assay, map[string]float64{"crap_over": 2}),
		line("2026-11-02T09:05:00Z", "a", Assay, map[string]float64{"crap_over": 4}),
	})
	eq(t, "rows", len(rows), 2)
	eq(t, "newest", []any{rows[0].Commit, rows[0].At, rows[0].Events, rows[0].Layers, rows[0].Totals},
		[]any{"a", "2026-11-02T09:05:00Z", []string{"assay", "measure"}, []string{"coverage", "results"},
			map[string]float64{"tests": 8, "suite_s": 1.5, "crap_over": 4}})
	eq(t, "older", []any{rows[1].Commit, rows[1].Totals}, []any{"b", map[string]float64{"crap_over": 2}})
}

func TestWriteTableShowsTheTotalsAndTheTrend(t *testing.T) {
	rows := Fold([]store.HistoryLine{
		line("2026-11-01T10:00:00Z", "1111111111111", Assay, map[string]float64{"crap_over": 290, "dup_pairs": 41}),
		line("2026-11-02T10:00:00Z", "2222222222222", Assay, map[string]float64{"crap_over": 288, "dup_pairs": 41}),
		line("2026-11-01T10:01:00Z", "1111111111111", Measure, map[string]float64{"score": 85.7}, "mutants"),
		line("2026-11-02T10:01:00Z", "2222222222222", Measure, map[string]float64{"score": 100}, "mutants"),
	})
	var b bytes.Buffer
	WriteTable(&b, rows)
	want := `history: 2 snapshots, newest first

When              Commit        Branch  CRAP≥  Dups  Score%  Layers
2026-11-02 10:01  222222222222            288    41     100  mutants
2026-11-01 10:01  111111111111            290    41    85.7  mutants

trend 111111111111 → 222222222222: CRAP≥ 290 → 288 (-2) · Score% 85.7 → 100 (+14.3)
`
	eq(t, "table", b.String(), want)
	b.Reset()
	if err := WriteSeries(&b, rows, "crap_over"); err != nil {
		t.Fatal(err)
	}
	eq(t, "series", b.String(), `history: crap_over over 2 snapshots, newest first

When              Commit        crap_over  Change
2026-11-02 10:01  222222222222        288      -2
2026-11-01 10:01  111111111111        290
`)
	err := WriteSeries(&b, rows, "nope")
	eq(t, "unknown metric", err.Error(), "--metric nope: no history line has it (recorded: crap_over, dup_pairs, score)")
	b.Reset()
	WriteTable(&b, rows[1:])
	if strings.Contains(b.String(), "trend") {
		t.Errorf("one row has no trend:\n%s", b.String())
	}
	b.Reset()
	WriteTable(&b, nil)
	eq(t, "empty", b.String(), "history: no runs recorded yet (measure, assay and refine each add a line)\n")
}

// Append writes the line text first with the tool and the snapshot's
// layers; it survives deleting the database (schema 3 keeps the tool).
func TestAppendWritesToolAndLayersAndReimports(t *testing.T) {
	ctx, root := context.Background(), t.TempDir()
	now := func() time.Time { return time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC) }
	s, err := store.Open(ctx, root, store.Options{Tool: "vtest", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	var snap store.Snapshot
	if err := s.Update(ctx, func(tx *store.Tx) error {
		snap, err = tx.Snapshot("c1", "tree1", false)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := Append(ctx, s, Entry{Event: Assay, Commit: "c1", Tree: "tree1", Snapshot: snap.ID, Totals: map[string]float64{"crap_over": 2}, Tool: "v9"}); err != nil {
		t.Fatal(err)
	}
	if err := Measured(ctx, s, snap, "v9"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	raw, _ := os.ReadFile(filepath.Join(store.Dir(root), "history", "2026-11.jsonl"))
	eq(t, "text", string(raw), `{"schema":1,"at":"2026-11-08T12:00:00Z","commit":"c1","tree":"tree1","event":"assay","tool":"v9","layers":[],"totals":{"crap_over":2}}
{"schema":1,"at":"2026-11-08T12:00:00Z","commit":"c1","tree":"tree1","event":"measure","tool":"v9","layers":[],"totals":{}}
`)
	if err := os.Remove(store.DBPath(root)); err != nil {
		t.Fatal(err)
	}
	s, err = store.Open(ctx, root, store.Options{Tool: "vtest", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	lines, err := s.History(ctx)
	if err != nil || len(lines) != 2 {
		t.Fatalf("%v %+v", err, lines)
	}
	eq(t, "re-imported", []any{lines[0].Event, lines[0].Tool, lines[0].Totals, lines[1].Event, lines[1].Src, lines[1].Line},
		[]any{"assay", "v9", map[string]float64{"crap_over": 2}, "measure", "history/2026-11.jsonl", 2})
	if !strings.HasPrefix(string(raw), `{"schema":1,`) {
		t.Fatal("one JSON object per line")
	}
}
