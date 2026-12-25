package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
)

// withExtra is the embedded migrations plus test-only ones after them.
func withExtra(extra ...string) func() ([]migration, error) {
	return func() ([]migration, error) {
		list, err := embedded()
		for i, q := range extra {
			v := len(list) + 1
			list = append(list, migration{version: v, name: "test_" + string(rune('a'+i)) + ".sql", sql: q})
		}
		return list, err
	}
}

func openWith(t *testing.T, root string, migs func() ([]migration, error)) (*Store, error) {
	t.Helper()
	s, err := open(context.Background(), root, Options{Tool: "vtest", Now: func() time.Time { return t0 }}, migs)
	if s != nil {
		t.Cleanup(func() { s.Close() })
	}
	return s, err
}

func TestMigrationUpgradeKeepsData(t *testing.T) {
	root := t.TempDir()
	s := openTest(t, root)
	writeFixture(t, s)
	must(t, s.Close())

	up, err := openWith(t, root, withExtra("CREATE TABLE extra(x INTEGER NOT NULL) STRICT; INSERT INTO extra VALUES (7);"))
	must(t, err)
	var uv, x int
	must(t, up.r.QueryRow("PRAGMA user_version").Scan(&uv))
	must(t, up.r.QueryRow("SELECT x FROM extra").Scan(&x))
	eq(t, "upgraded one past SchemaVersion with the new table", []int{uv, x}, []int{SchemaVersion + 1, 7})
	eq(t, "rebuilt", up.Rebuilt(), "")
	snaps, err := up.Snapshots(context.Background())
	must(t, err)
	eq(t, "measured data survived", len(snaps), 1)
	eq(t, "meta records the migration", strs(t, up, "SELECT key || '=' || value FROM meta ORDER BY key"),
		[]string{"created_by=v9.9.9-test 2026-11-08T12:00:00Z", "migrated_by=vtest 2026-11-08T12:00:00Z", "schema=" + strconv.Itoa(SchemaVersion+1)})
	must(t, up.Close())

	// This build only knows SchemaVersion: refuse, never downgrade.
	_, err = openWith(t, root, embedded)
	if !errors.Is(err, ErrNewerSchema) || !strings.Contains(err.Error(), fmt.Sprintf("schema %d, this build reads %d", SchemaVersion+1, SchemaVersion)) {
		t.Fatalf("newer schema: %v", err)
	}
	if _, err := os.Stat(DBPath(root)); err != nil {
		t.Fatalf("a newer store must be left alone: %v", err)
	}
}

// Schema 1 -> 2 (002_footprint_setup.sql): footprints measured before the
// setup bitsets existed keep their lines and units and read back with no
// setup-only part; new rows store and read it.
func TestMigrationTwoAddsFootprintSetupBitsets(t *testing.T) {
	root := t.TempDir()
	v1 := func() ([]migration, error) { list, err := embedded(); return list[:1], err }
	old, err := openWith(t, root, v1)
	must(t, err)
	_, err = old.w.Exec(`INSERT INTO module(dir, lang, tool) VALUES ('.', 'python', 'pytest');
		INSERT INTO run(module_id, layer, input_hash, producer, options, tool, status, created, complete)
			VALUES (1, 'footprints', 'h', 1, '{}', 'v', 'ok', '2026-11-08T12:00:00Z', 1);
		INSERT INTO test(run_id, key, locator, file, suite, name, base, status) VALUES (1, 't::a', 't', 't', '[]', 'a', 't::a', 'pass');
		INSERT INTO file(path) VALUES ('src/a.py');
		INSERT INTO file_version(file_id, blob, lines) VALUES (1, 'b', 9);
		INSERT INTO footprint(test_id, fv_id, lines, units) VALUES (1, 1, x'06', x'01');`)
	must(t, err)
	must(t, old.Close())

	s, err := openWith(t, root, embedded)
	must(t, err)
	eq(t, "rebuilt", s.Rebuilt(), "")
	fps, err := s.Footprints(context.Background(), 1)
	must(t, err)
	eq(t, "old row: lines 1,2, unit 0, nothing setup-only", []any{len(fps), fps[0].Lines.Ints(), fps[0].Units.Ints(), fps[0].SetupLines, fps[0].SetupUnits},
		[]any{1, []int{1, 2}, []int{0}, Bits(nil), Bits(nil)})
	must(t, s.Update(context.Background(), func(tx *Tx) error {
		snap, err := tx.Snapshot("c1", "tree2", false)
		if err != nil {
			return err
		}
		rw, err := tx.NewRun(snap.ID, RunKey{Module: 1, Layer: Footprints, InputHash: "h2", Producer: 2, Options: "{}"})
		if err != nil {
			return err
		}
		if err := rw.Tests([]Test{{Key: "t::b", Status: TestPass}}); err != nil {
			return err
		}
		if err := rw.Footprints([]Footprint{{Test: "t::b", FileVersion: 1, Lines: BitsOf(3, 4, 5), SetupLines: BitsOf(5), SetupUnits: BitsOf(1)}}); err != nil {
			return err
		}
		return rw.Finish(RunOK, "", 0)
	}))
	fps, err = s.Footprints(context.Background(), 2)
	must(t, err)
	eq(t, "new row keeps its setup-only lines and units", []any{fps[0].Lines.Ints(), fps[0].SetupLines.Ints(), fps[0].SetupUnits.Ints()},
		[]any{[]int{3, 4, 5}, []int{5}, []int{1}})
}

func TestFailedMigrationRebuilds(t *testing.T) {
	root := t.TempDir()
	s := openTest(t, root)
	writeFixture(t, s)
	must(t, s.AppendHistory(context.Background(), HistoryLine{Event: "measure", Commit: "c0ffee", Tree: "tree1", Totals: map[string]float64{TotalCrapOver: 3}}))
	must(t, s.Close())

	// A migration that fails on this store's data (json() raises once a
	// module row exists) but succeeds on an empty store.
	rebuilt, err := openWith(t, root, withExtra("CREATE TABLE guard(n INTEGER) STRICT; INSERT INTO guard SELECT count(*) FROM module; "+
		"SELECT CASE WHEN (SELECT n FROM guard) > 0 THEN json('not json') END;"))
	must(t, err)
	if !strings.HasPrefix(rebuilt.Rebuilt(), DBPath(root)+".broken-20261108T120000Z") {
		t.Fatalf("broken store moved to %q", rebuilt.Rebuilt())
	}
	if _, err := os.Stat(rebuilt.Rebuilt()); err != nil {
		t.Fatalf("broken store kept for inspection: %v", err)
	}
	snaps, err := rebuilt.Snapshots(context.Background())
	must(t, err)
	eq(t, "measured data is gone (a cache)", len(snaps), 0)
	hist, err := rebuilt.History(context.Background())
	must(t, err)
	eq(t, "history re-imported from text", []string{hist[0].Event, hist[0].Commit}, []string{"measure", "c0ffee"})

	// A migration that fails on an empty store too is a bug: an error, not a loop.
	_, err = openWith(t, t.TempDir(), withExtra("CREATE TABLE broken("))
	if err == nil || !strings.Contains(err.Error(), "store migration test_a.sql") {
		t.Fatalf("broken migration: %v", err)
	}
}

func TestCorruptStoreRebuilds(t *testing.T) {
	root := t.TempDir()
	must(t, os.MkdirAll(Dir(root), 0o777))
	must(t, os.WriteFile(DBPath(root), []byte(strings.Repeat("not a database ", 100)), 0o666))
	s := openTest(t, root)
	if s.Rebuilt() == "" {
		t.Fatal("corrupt store not rebuilt")
	}
	v, err := s.Versions(context.Background())
	must(t, err)
	eq(t, "fresh schema", v.Schema, SchemaVersion)
}

func TestLoadMigrations(t *testing.T) {
	list, err := embedded()
	must(t, err)
	eq(t, "embedded migrations", []any{len(list), list[0].name, list[0].version}, []any{SchemaVersion, "001_schema.sql", 1})
	_, err = loadMigrations(fstest.MapFS{"m/001_a.sql": {}, "m/003_c.sql": {}}, "m")
	if err == nil || !strings.Contains(err.Error(), "003_c.sql: expected version 2") {
		t.Fatalf("gap: %v", err)
	}
	_, err = loadMigrations(fstest.MapFS{"m/one.sql": {}}, "m")
	if err == nil {
		t.Fatal("unnumbered migration accepted")
	}
}

func appendRaw(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o666)
	must(t, err)
	_, err = f.WriteString(text)
	must(t, err)
	must(t, f.Close())
}

func whys(t *testing.T, s *Store) []string {
	t.Helper()
	ds, err := s.Decisions(context.Background())
	must(t, err)
	var out []string
	for _, d := range ds {
		out = append(out, d.Why)
	}
	return out
}

func TestTextFilesAreTheTruth(t *testing.T) {
	root := t.TempDir()
	s := openTest(t, root)
	ctx := context.Background()
	key := findings.CrapKey("src/parse.py", "p", "parse")
	until := "2026-12-31"
	must(t, s.AppendDecision(ctx, Decision{Key: key, Verdict: Accept, Who: "a@x", Why: "dispatch table", At: "2026-11-01T10:00:00Z", Expires: &until, Commit: "c1"}))
	must(t, s.AppendHistory(ctx, HistoryLine{At: "2026-10-31T23:00:00Z", Commit: "c1", Tree: "t1", Branch: "main", Event: "measure",
		Layers: []string{"results", "coverage"}, Totals: map[string]float64{TotalCrapOver: 290, TotalMutationScore: 0.8, "future_total": 1}}))
	must(t, s.AppendHistory(ctx, HistoryLine{At: "2026-11-02T08:00:00Z", Commit: "c2", Tree: "t2", Event: "diff", Totals: map[string]float64{TotalCrapOver: 288}}))

	decPath := filepath.Join(Dir(root), DecisionsDir, DecisionsFile)
	raw, err := os.ReadFile(decPath)
	must(t, err)
	eq(t, "decision line on disk", string(raw),
		`{"schema":1,"key":"crap:src/parse.py#p/parse","verdict":"accept","who":"a@x","why":"dispatch table","at":"2026-11-01T10:00:00Z","expires":"2026-12-31","commit":"c1"}`+"\n")
	if _, err := os.Stat(filepath.Join(Dir(root), HistoryDir, "2026-10.jsonl")); err != nil {
		t.Fatalf("history goes to the month of at: %v", err)
	}
	hist, err := s.History(ctx)
	must(t, err)
	eq(t, "history round trip", hist[0], HistoryLine{Schema: HistorySchema, At: "2026-10-31T23:00:00Z", Commit: "c1", Tree: "t1", Branch: "main", Event: "measure",
		Layers: []string{"results", "coverage"}, Totals: map[string]float64{TotalCrapOver: 290, TotalMutationScore: 0.8, "future_total": 1}, Src: "history/2026-10.jsonl", Line: 1})
	var crapOver float64
	must(t, s.r.QueryRow("SELECT json_extract(totals, '$.crap_over') FROM history WHERE commit_sha = 'c2'").Scan(&crapOver))
	eq(t, "totals queryable in SQL", crapOver, 288.0)

	// Another process appends a line: only that line is imported.
	appendRaw(t, decPath, `{"schema":1,"key":"crap:src/parse.py#p/parse","verdict":"revoke","who":"b@x","why":"split it","at":"2026-11-03T09:00:00Z","expires":null,"commit":"c3"}`+"\n")
	rep, err := s.ImportText(ctx)
	must(t, err)
	eq(t, "append imported incrementally", []any{rep.Files, rep.Lines, rep.Reimported}, []any{1, 1, []string(nil)})
	eq(t, "decisions after append", whys(t, s), []string{"dispatch table", "split it"})
	state := DecisionState(mustDecisions(t, s))
	eq(t, "last event wins", []any{state[key].Verdict, state[key].Active(t0)}, []any{Revoke, false})

	// A crash mid-append leaves a line without '\n': not imported until complete.
	appendRaw(t, decPath, `{"schema":1,"key":"crap:src/parse.py#p/parse","verdict":"accept","who":"c@x","why":"half`)
	rep, err = s.ImportText(ctx)
	must(t, err)
	eq(t, "partial line ignored", []any{rep.Files, rep.Lines}, []any{0, 0})
	appendRaw(t, decPath, ` done","at":"2026-11-04T09:00:00Z","expires":null,"commit":"c4"}`+"\n")
	rep, err = s.ImportText(ctx)
	must(t, err)
	eq(t, "completed line imported", []any{rep.Lines, rep.Reimported}, []any{1, []string(nil)})
	eq(t, "decisions after completion", whys(t, s), []string{"dispatch table", "split it", "half done"})
	eq(t, "accepted again without expiry", DecisionState(mustDecisions(t, s))[key].Active(t0), true)

	// A hand edit (or a union merge interleaving lines) rewrites the file: re-imported whole.
	raw, err = os.ReadFile(decPath)
	must(t, err)
	edited := strings.Replace(string(raw), "split it", "split it later", 1)
	merged := strings.SplitAfter(edited, "\n")
	merged = append([]string{merged[0], `{"schema":1,"key":"zero-kill:t::x","verdict":"accept","who":"d@x","why":"seam test","at":"2026-11-01T11:00:00Z","expires":null,"commit":"c9"}` + "\n"}, merged[1:]...)
	must(t, os.WriteFile(decPath, []byte(strings.Join(merged, "")+"not json\n"), 0o666))
	rep, err = s.ImportText(ctx)
	must(t, err)
	eq(t, "rewrite re-imported", []any{rep.Reimported, rep.Lines, len(rep.Bad), rep.Bad[0].Line}, []any{[]string{"decisions/decisions.jsonl"}, 4, 1, 5})
	eq(t, "decisions after rewrite, in time order", whys(t, s), []string{"dispatch table", "seam test", "split it later", "half done"})

	// Deleting the database loses nothing that lives in text.
	must(t, s.Close())
	for _, name := range []string{DBName, DBName + "-wal", DBName + "-shm"} {
		if err := os.Remove(filepath.Join(Dir(root), name)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	s2 := openTest(t, root)
	eq(t, "re-imported on open", []any{s2.Opened().Files, s2.Opened().Lines}, []any{3, 6}) // 2 history + 4 valid decision lines
	eq(t, "decisions after DB deletion", whys(t, s2), []string{"dispatch table", "seam test", "split it later", "half done"})
	hist, err = s2.History(ctx)
	must(t, err)
	eq(t, "history after DB deletion", []string{hist[0].Commit, hist[1].Commit}, []string{"c1", "c2"})

	// A removed file drops its rows.
	must(t, os.Remove(filepath.Join(Dir(root), HistoryDir, "2026-10.jsonl")))
	rep, err = s2.ImportText(ctx)
	must(t, err)
	eq(t, "removed file", rep.Removed, []string{"history/2026-10.jsonl"})
	hist, err = s2.History(ctx)
	must(t, err)
	eq(t, "history after removal", len(hist), 1)
}

func mustDecisions(t *testing.T, s *Store) []Decision {
	t.Helper()
	ds, err := s.Decisions(context.Background())
	must(t, err)
	return ds
}

func TestAppendValidates(t *testing.T) {
	s := openTest(t, "")
	ctx := context.Background()
	bad := "31/12/2026"
	for name, d := range map[string]Decision{
		"no why":      {Key: "crap:a#b/c", Verdict: Accept},
		"bad key":     {Key: "nope", Verdict: Accept, Why: "x"},
		"bad verdict": {Key: "crap:a#b/c", Verdict: "maybe", Why: "x"},
		"bad expiry":  {Key: "crap:a#b/c", Verdict: Accept, Why: "x", Expires: &bad},
	} {
		if s.AppendDecision(ctx, d) == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if s.AppendHistory(ctx, HistoryLine{}) == nil {
		t.Error("history line without event accepted")
	}
	if _, err := os.Stat(filepath.Join(Dir(s.Root()), DecisionsDir)); !os.IsNotExist(err) {
		t.Fatalf("invalid events must not touch the files: %v", err)
	}
	day := "2026-11-08"
	d := Decision{Verdict: Accept, Expires: &day}
	eq(t, "expiry is inclusive", []bool{d.Active(t0), d.Active(t0.Add(24 * time.Hour))}, []bool{true, false})
}

func TestGC(t *testing.T) {
	s := openTest(t, "")
	ctx := context.Background()
	fx := writeFixture(t, s) // snapshot 1: every layer
	clock := t0
	s.now = func() time.Time { clock = clock.Add(time.Minute); return clock }
	var snaps []Snapshot
	for i, tree := range []string{"t2", "t3", "t4"} {
		must(t, s.Update(ctx, func(tx *Tx) error {
			snap, err := tx.Snapshot("c", tree, false)
			if err != nil {
				return err
			}
			snaps = append(snaps, snap)
			if err := tx.CarryRun(snap.ID, fx.cover); err != nil { // shared, zero copy
				return err
			}
			fv, err := tx.FileVersion("src/only"+tree+".py", "b", 1)
			if err != nil {
				return err
			}
			rw, err := tx.NewRun(snap.ID, RunKey{Module: fx.mod.ID, Layer: Results, InputHash: tree, Producer: 1})
			if err != nil {
				return err
			}
			if err := rw.Tests([]Test{{Key: "t::own" + tree, Status: TestPass}}); err != nil {
				return err
			}
			rw2, err := tx.NewRun(snap.ID, RunKey{Module: fx.mod.ID, Layer: Coverage, InputHash: tree, Producer: 1})
			if err != nil {
				return err
			}
			if err := rw2.Coverage([]FileCoverage{{FileVersion: fv, Exec: BitsOf(1), Hit: BitsOf(1)}}); err != nil {
				return err
			}
			if err := rw2.Finish(RunOK, "", float64(i)); err != nil {
				return err
			}
			return rw.Finish(RunOK, "", 1)
		}))
	}
	// Keep the newest two (t4, t3) and the protected base (snapshot 1).
	rep, err := s.GC(ctx, GCOptions{Keep: 2, Protect: []int64{fx.snap.ID}})
	must(t, err)
	eq(t, "dropped t2 with its two own runs and its file version", []int{rep.Snapshots, rep.Runs, rep.FileVersions}, []int{1, 2, 1})
	left, err := s.Snapshots(ctx)
	must(t, err)
	var trees []string
	for _, sn := range left {
		trees = append(trees, sn.Tree)
	}
	eq(t, "snapshots left, newest first", trees, []string{"t4", "t3", "tree1"})
	cov, err := s.Coverage(ctx, fx.cover)
	must(t, err)
	eq(t, "the shared carried run survives", len(cov), 2)
	eq(t, "search entries of dropped tests are gone", len(strs(t, s, "SELECT key FROM search_doc WHERE key = 't::ownt2'")), 0)
	eq(t, "search entries of kept tests stay", len(strs(t, s, "SELECT key FROM search_doc WHERE key = 't::ownt3'")), 1)
	if rep.Bytes <= 0 {
		t.Fatalf("size %d", rep.Bytes)
	}

	// Keep 1 without protection drops the base too, then VACUUM past max size.
	rep, err = s.GC(ctx, GCOptions{Keep: 1, MaxBytes: 1})
	must(t, err)
	eq(t, "second pass", []any{rep.Snapshots, rep.Vacuumed}, []any{2, true})
	eq(t, "runs left: t4's two and the carried coverage run", strs(t, s, "SELECT count(*) FROM run"), []string{"3"})
}

func TestClearWork(t *testing.T) {
	root := t.TempDir()
	keep := filepath.Join(Dir(root), WorkDirName, "raw", "report.xml")
	gone := filepath.Join(Dir(root), WorkDirName, "workers", "1", "src", "a.py")
	for _, p := range []string{keep, gone} {
		must(t, os.MkdirAll(filepath.Dir(p), 0o777))
		must(t, os.WriteFile(p, []byte("x"), 0o666))
	}
	must(t, ClearWork(root, Workers))
	if _, err := os.Stat(filepath.Join(Dir(root), WorkDirName, "workers")); !os.IsNotExist(err) {
		t.Fatalf("workers not removed: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("raw removed with workers: %v", err)
	}
	must(t, ClearWork(root, Workers)) // missing: fine
	must(t, ClearWork(root, Work))
	if _, err := os.Stat(filepath.Join(Dir(root), WorkDirName)); !os.IsNotExist(err) {
		t.Fatalf("work not removed: %v", err)
	}
	if _, err := os.Stat(Dir(root)); err != nil {
		t.Fatalf(".coderefinery itself must stay: %v", err)
	}

	if ClearWork(root, WorkDir{}) == nil {
		t.Fatal("zero WorkDir accepted")
	}
	if ClearWork("relative/root", Work) == nil {
		t.Fatal("relative root accepted")
	}
	// .coderefinery is a symlink to somewhere else: refuse, delete nothing.
	outside := t.TempDir()
	victim := filepath.Join(outside, WorkDirName, "workers", "precious")
	must(t, os.MkdirAll(filepath.Dir(victim), 0o777))
	must(t, os.WriteFile(victim, []byte("x"), 0o666))
	linked := t.TempDir()
	must(t, os.Symlink(outside, Dir(linked)))
	if err := ClearWork(linked, Workers); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlinked .coderefinery: %v", err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("followed the symlink: %v", err)
	}
}

func TestClearWorkEntryRemovesOneListedEntryOnly(t *testing.T) {
	root := t.TempDir()
	gone := filepath.Join(Dir(root), WorkDirName, "mutants", "r1-a", "bin", "x.test")
	sibling := filepath.Join(Dir(root), WorkDirName, "mutants", "r2-b", "lock")
	for _, p := range []string{gone, sibling} {
		must(t, os.MkdirAll(filepath.Dir(p), 0o777))
		must(t, os.WriteFile(p, []byte("x"), 0o666))
	}
	must(t, ClearWorkEntry(root, MutantRuns, "r1-a"))
	if _, err := os.Stat(filepath.Dir(filepath.Dir(gone))); !os.IsNotExist(err) {
		t.Fatalf("entry not removed: %v", err)
	}
	if _, err := os.Stat(sibling); err != nil {
		t.Fatalf("a sibling run was removed: %v", err)
	}
	for _, name := range []string{"", ".", "..", "../raw", "r2-b/lock", `r2-b\lock`} {
		if err := ClearWorkEntry(root, MutantRuns, name); err == nil || !strings.Contains(err.Error(), "is not one entry") {
			t.Errorf("%q: %v", name, err)
		}
	}
	if _, err := os.Stat(sibling); err != nil {
		t.Fatalf("a refused name removed something: %v", err)
	}
	// a symlinked .coderefinery is refused as by ClearWork
	outside := t.TempDir()
	victim := filepath.Join(outside, WorkDirName, "mutants", "r3-c", "precious")
	must(t, os.MkdirAll(filepath.Dir(victim), 0o777))
	must(t, os.WriteFile(victim, []byte("x"), 0o666))
	linked := t.TempDir()
	must(t, os.Symlink(outside, Dir(linked)))
	if err := ClearWorkEntry(linked, MutantRuns, "r3-c"); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlinked .coderefinery: %v", err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("followed the symlink: %v", err)
	}
}
