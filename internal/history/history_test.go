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

// measuredEvent is the event schema 1 lines of the old `measure` runs carry.
const measuredEvent = "measure"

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

// Fold keeps one row per snapshot: each total from the latest line that
// carries it, the union of layers and events, newest first.
func TestFoldIsOneRowPerSnapshotNewestFirst(t *testing.T) {
	rows := Fold([]store.HistoryLine{
		line("2026-11-01T10:00:00Z", "a", measuredEvent, map[string]float64{"tests": 8, "suite_s": 1.5}, "coverage", "results"),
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
		line("2026-11-01T10:01:00Z", "1111111111111", measuredEvent, map[string]float64{"mutation_score": 85.7}, "mutants"),
		line("2026-11-02T10:01:00Z", "2222222222222", measuredEvent, map[string]float64{"mutation_score": 100}, "mutants"),
	})
	var b bytes.Buffer
	WriteTable(&b, rows)
	want := `history: 2 snapshots, newest first

When              Commit        Branch  CRAP≥  Dups  Mutation score%  Layers
2026-11-02 10:01  222222222222            288    41              100  mutants
2026-11-01 10:01  111111111111            290    41             85.7  mutants

trend 111111111111 → 222222222222: CRAP≥ 290 → 288 (-2) · Mutation score% 85.7 → 100 (+14.3)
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
	eq(t, "unknown metric", err.Error(), "--metric nope: no history line has it (recorded: crap_over, dup_pairs, mutation_score)")
	b.Reset()
	WriteTable(&b, rows[1:])
	if strings.Contains(b.String(), "trend") {
		t.Errorf("one row has no trend:\n%s", b.String())
	}
	b.Reset()
	WriteTable(&b, nil)
	eq(t, "empty", b.String(), "history: no runs recorded yet (measure --record adds a line)\n")
}

// Recorded writes the line text first with the tool and the suite; it
// survives deleting the database (schema 3 keeps the tool).
func TestRecordedWritesToolAndSuiteAndReimports(t *testing.T) {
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
	if err := Recorded(ctx, s, Recording{Snapshot: snap, Project: "apps/web", Suite: "dom", Kind: "unit", Tool: "v9"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	raw, _ := os.ReadFile(filepath.Join(store.Dir(root), "history", "2026-11.jsonl"))
	eq(t, "text", string(raw), `{"schema":3,"at":"2026-11-08T12:00:00Z","commit":"c1","tree":"tree1","event":"record","tool":"v9","project":"apps/web","suite":"dom","kind":"unit","layers":[],"totals":{}}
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
	if err != nil || len(lines) != 1 {
		t.Fatalf("%v %+v", err, lines)
	}
	eq(t, "re-imported", []any{lines[0].Event, lines[0].Tool, lines[0].Src, lines[0].Line},
		[]any{"record", "v9", "history/2026-11.jsonl", 1})
	eq(t, "the record line's suite", []any{lines[0].Schema, lines[0].Project, lines[0].Suite, lines[0].Kind},
		[]any{3, "apps/web", "dom", "unit"})
	if !strings.HasPrefix(string(raw), `{"schema":3,`) {
		t.Fatal("one JSON object per line")
	}
}

// Lines of schema 1 (totals only, no project or suite) keep folding next to
// schema 2 record lines, and --suite drops them.
func TestSchemaOneLinesStillFold(t *testing.T) {
	ctx, root := context.Background(), t.TempDir()
	dir := filepath.Join(store.Dir(root), "history")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := `{"schema":1,"at":"2026-10-01T10:00:00Z","commit":"old","tree":"told","event":"assay","layers":[],"totals":{"crap_over":7}}
{"schema":1,"at":"2026-10-01T10:01:00Z","commit":"old","tree":"told","event":"measure","layers":["results"],"totals":{"tests":9,"suite_s":1.5}}
`
	if err := os.WriteFile(filepath.Join(dir, "2026-10.jsonl"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC) }
	s, err := store.Open(ctx, root, store.Options{Tool: "vtest", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.AppendHistory(ctx, store.HistoryLine{Commit: "new", Tree: "tnew", Event: Record, Project: "apps/web", Suite: "dom",
		Layers: []string{"results"}, Metrics: map[string]float64{"tests": 3, "coverage": 81.2}, Totals: map[string]float64{"tests": 12}}); err != nil {
		t.Fatal(err)
	}
	lines, err := s.History(ctx)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "schemas", []int{lines[0].Schema, lines[1].Schema, lines[2].Schema}, []int{1, 1, 3})
	rows := Fold(lines)
	eq(t, "rows", []any{len(rows), rows[0].Commit, rows[0].Totals, rows[1].Commit, rows[1].Totals, rows[1].Events},
		[]any{2, "new", map[string]float64{"tests": 12}, "old", map[string]float64{"crap_over": 7, "tests": 9, "suite_s": 1.5},
			[]string{"assay", "measure"}})
	suite := Fold(OfSuite(lines, "apps/web/dom"))
	eq(t, "one suite", []any{len(suite), suite[0].Commit, suite[0].Totals}, []any{1, "new", map[string]float64{"tests": 3, "coverage": 81.2}})
	eq(t, "another suite", len(OfSuite(lines, "apps/web/e2e")), 0)
}

// A record line's totals carry the counts of the layers that judged the
// snapshot, 0 when clean: crap_over and dup_pairs once assay judged it,
// zero_kill and shadowed once refine did. Without a judgement they are
// absent, and --metric says they are not recorded instead of failing.
func TestRecordedTotalsCarryTheJudgedLayersCounts(t *testing.T) {
	ctx := context.Background()
	record := func(t *testing.T, judge func(tx *store.Tx, snap int64) error) map[string]float64 {
		t.Helper()
		root := t.TempDir()
		s, err := store.Open(ctx, root, store.Options{Tool: "vtest"})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		var snap store.Snapshot
		if err := s.Update(ctx, func(tx *store.Tx) error {
			if snap, err = tx.Snapshot("c1", "tree1", false); err != nil {
				return err
			}
			return judge(tx, snap.ID)
		}); err != nil {
			t.Fatal(err)
		}
		if err := Recorded(ctx, s, Recording{Snapshot: snap, Project: ".", Suite: "unit", Tool: "v9"}); err != nil {
			t.Fatal(err)
		}
		lines, err := s.History(ctx)
		if err != nil || len(lines) != 1 {
			t.Fatalf("%v %+v", err, lines)
		}
		return lines[0].Totals
	}
	shadowed := findings.Finding{Key: findings.TestKey(findings.Shadowed, "t_test.go::TestB"), File: "t_test.go", Over: true}
	crap := findings.Finding{Key: findings.CrapKey("a.go", "p", "F"), File: "a.go", Over: true}

	eq(t, "assay judged clean, refine not run", record(t, func(tx *store.Tx, snap int64) error {
		return tx.WriteFindings(snap, findings.Assay, nil, nil)
	}), map[string]float64{"crap_over": 0, "dup_pairs": 0})
	eq(t, "both judged", record(t, func(tx *store.Tx, snap int64) error {
		if err := tx.WriteFindings(snap, findings.Assay, []findings.Finding{crap}, nil); err != nil {
			return err
		}
		return tx.WriteFindings(snap, findings.Refine, []findings.Finding{shadowed}, nil)
	}), map[string]float64{"crap_over": 1, "dup_pairs": 0, "zero_kill": 0, "shadowed": 1})
	eq(t, "refine without kills (no mutants layer)", record(t, func(tx *store.Tx, snap int64) error {
		return tx.WriteFindings(snap, findings.Refine, nil, []store.NotJudged{{Layer: findings.Refine, Section: "kills", Reason: "no mutants"}})
	}), map[string]float64{})
	eq(t, "nothing judged", record(t, func(*store.Tx, int64) error { return nil }), map[string]float64{})

	rows := Fold([]store.HistoryLine{{Schema: 2, At: "2026-11-02T10:00:00Z", Commit: "2222222222222", Event: Record,
		Totals: map[string]float64{"tests": 3}}})
	var b bytes.Buffer
	for _, c := range []struct{ metric, want string }{
		{"crap_over", "history: crap_over is not recorded in the 1 snapshot shown: assay judges it; run coderefinery assay before measure --record\n"},
		{"shadowed", "history: shadowed is not recorded in the 1 snapshot shown: refine judges it; run coderefinery refine before measure --record\n"},
		{"mutation_score", "history: mutation_score is not recorded in the 1 snapshot shown: the mutants layer measures it; record a call with --mutants\n"},
	} {
		b.Reset()
		if err := WriteSeries(&b, rows, c.metric); err != nil {
			t.Fatalf("%s: %v", c.metric, err)
		}
		eq(t, c.metric+" not recorded", b.String(), c.want)
	}
	// smoke: a name no line can record still fails, naming the recorded ones
	err := WriteSeries(&b, rows, "crap")
	eq(t, "unknown metric", err.Error(), "--metric crap: no history line has it (recorded: tests)")
}

// Lines written before schema 3 named two numbers "score": a line's totals
// held the mutation score (killed / every site), its metrics the kill rate
// (killed / (killed + survived)). They read under the names of schema 3,
// and --metric score still finds the number a view has.
func TestLinesBeforeSchemaThreeReadWithTheNewScoreNames(t *testing.T) {
	ctx, root := context.Background(), t.TempDir()
	dir := filepath.Join(store.Dir(root), "history")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := `{"schema":2,"at":"2026-10-01T10:00:00Z","commit":"old","tree":"told","event":"record","project":"apps/web","suite":"unit","layers":["mutants"],"metrics":{"score":83.3,"mutants":12},"totals":{"score":58.8,"mutants":17}}
{"schema":1,"at":"2026-10-02T10:00:00Z","commit":"older","tree":"tolder","event":"measure","layers":["mutants"],"totals":{"score":40}}
`
	if err := os.WriteFile(filepath.Join(dir, "2026-10.jsonl"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(ctx, root, store.Options{Tool: "vtest"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	lines, err := s.History(ctx)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "the record line's metrics and totals", []any{lines[0].Metrics, lines[0].Totals},
		[]any{map[string]float64{"kill_rate": 83.3, "mutants": 12}, map[string]float64{"mutation_score": 58.8, "mutants": 17}})
	eq(t, "a schema 1 line's totals", lines[1].Totals, map[string]float64{"mutation_score": 40})
	eq(t, "the suite view's numbers", Fold(OfSuite(lines, "apps/web/unit"))[0].Totals, map[string]float64{"kill_rate": 83.3, "mutants": 12})

	var b bytes.Buffer
	if err := WriteSeries(&b, Fold(lines), "score"); err != nil {
		t.Fatal(err)
	}
	eq(t, "--metric score reads the mutation score", b.String(), `history: mutation_score over 2 snapshots, newest first

When              Commit  mutation_score  Change
2026-10-02 10:00  older               40   -18.8
2026-10-01 10:00  old               58.8
`)
	b.Reset()
	if err := WriteSeries(&b, Fold(OfSuite(lines, "apps/web/unit")), "score"); err != nil {
		t.Fatal(err)
	}
	// smoke: a view with only the kill rate answers to the old name too
	if !strings.Contains(b.String(), "kill_rate") || !strings.Contains(b.String(), "83.3") {
		t.Fatalf("--metric score on a suite view:\n%s", b.String())
	}
}
