package store

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
)

var t0 = time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)

// openTest opens a store in a fresh project dir with a pinned clock.
func openTest(t testing.TB, root string) *Store {
	t.Helper()
	if root == "" {
		root = t.TempDir()
	}
	s, err := Open(context.Background(), root, Options{Tool: "v9.9.9-test", Now: func() time.Time { return t0 }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func eq[T any](t testing.TB, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s\n got %#v\nwant %#v", what, got, want)
	}
}

func strs(t testing.TB, s *Store, q string, args ...any) []string {
	t.Helper()
	rows, err := s.r.Query(q, args...)
	must(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		must(t, rows.Scan(&v))
		out = append(out, v)
	}
	must(t, rows.Err())
	return out
}

func TestOpenCreatesTheCurrentSchema(t *testing.T) {
	s := openTest(t, "")
	ctx := context.Background()
	if !strings.HasSuffix(s.Path(), "/.coderefinery/coderefinery.db") {
		t.Fatalf("path %s", s.Path())
	}
	var jm string
	var fk, av, uv int
	must(t, s.w.QueryRow("PRAGMA journal_mode").Scan(&jm))
	must(t, s.w.QueryRow("PRAGMA foreign_keys").Scan(&fk))
	must(t, s.w.QueryRow("PRAGMA auto_vacuum").Scan(&av))
	must(t, s.w.QueryRow("PRAGMA user_version").Scan(&uv))
	eq(t, "pragmas journal_mode/foreign_keys/auto_vacuum/user_version", []any{jm, fk, av, uv}, []any{"wal", 1, 2, SchemaVersion})

	wantTables := []string{"cov", "cov_method", "crap_row", "decision", "file", "file_version", "finding", "footprint", "func", "history", "judged_layer",
		"kill", "log", "meta", "module", "mutant", "not_judged", "render", "run", "search_doc", "snapshot", "snapshot_run",
		"suite", "target", "test", "text_import", "unit"}
	eq(t, "STRICT tables", strs(t, s, "SELECT name FROM pragma_table_list WHERE schema = 'main' AND type = 'table' AND strict = 1 ORDER BY name"), wantTables)
	eq(t, "non-STRICT regular tables (only SQLite's and virtual tables' shadows)",
		strs(t, s, `SELECT name FROM pragma_table_list WHERE schema = 'main' AND type = 'table' AND strict = 0
			AND name NOT LIKE 'sqlite_%' AND name NOT LIKE 'func_span_%' AND name NOT LIKE 'unit_span_%' AND name NOT LIKE 'search_%'`), []string(nil))
	eq(t, "virtual tables", strs(t, s, "SELECT name FROM pragma_table_list WHERE schema = 'main' AND type = 'virtual' ORDER BY name"),
		[]string{"func_span", "search", "unit_span"})
	eq(t, "meta", strs(t, s, "SELECT key || '=' || value FROM meta ORDER BY key"),
		[]string{"created_by=v9.9.9-test 2026-11-08T12:00:00Z", "migrated_by=v9.9.9-test 2026-11-08T12:00:00Z", "schema=" + strconv.Itoa(SchemaVersion)})

	v, err := s.Versions(ctx)
	must(t, err)
	if v.Schema != SchemaVersion || !strings.HasPrefix(v.SQLite, "3.") {
		t.Fatalf("versions %+v", v)
	}

	// STRICT rejects a wrong type instead of storing it.
	_, err = s.w.Exec("INSERT INTO snapshot(commit_sha, tree_hash, dirty, tool, created) VALUES ('c', 't', 'yes', 'x', 'y')")
	if err == nil || !strings.Contains(err.Error(), "cannot store TEXT value in INTEGER column snapshot.dirty") {
		t.Fatalf("STRICT accepted TEXT in an INTEGER column: %v", err)
	}
	// Foreign keys are enforced.
	if _, err := s.w.Exec("INSERT INTO run(module_id, layer, input_hash, producer, tool, created) VALUES (999, 'results', 'h', 1, 't', 'c')"); err == nil {
		t.Fatal("foreign key not enforced")
	}

	// Reopening an existing store changes nothing.
	root := s.Root()
	must(t, s.Close())
	s2 := openTest(t, root)
	eq(t, "rebuilt on reopen", s2.Rebuilt(), "")
	eq(t, "meta after reopen", strs(t, s2, "SELECT key || '=' || value FROM meta ORDER BY key"),
		[]string{"created_by=v9.9.9-test 2026-11-08T12:00:00Z", "migrated_by=v9.9.9-test 2026-11-08T12:00:00Z", "schema=" + strconv.Itoa(SchemaVersion)})
}

// fixture writes one snapshot with one run of every layer and returns the ids.
type fixture struct {
	snap                       Snapshot
	mod                        Module
	results, cover, fp, mu, re int64
	fvCalc, fvUtil             int64
	funcs                      []Func
}

// fixtureLogs are what writeFixture's results run logged.
var fixtureLogs = []Log{
	{Test: "(suite)", Kind: "warning", Signature: "setup is slow", Sample: "setup is slow", Count: 1},
	{Test: "tests/test_calc.py::test_add", Kind: "error", Signature: "rate <n> missing", Sample: "rate 7 missing", File: "src/calc.py",
		Line: 12, Count: 3},
	{Test: "tests/test_calc.py::test_add", Kind: "swallowed", Signature: "panic: boom", Count: 1},
}

func writeFixture(t *testing.T, s *Store) fixture {
	t.Helper()
	var fx fixture
	must(t, s.Update(context.Background(), func(tx *Tx) error {
		var err error
		if fx.snap, err = tx.Snapshot("c0ffee", "tree1", false); err != nil {
			return err
		}
		if fx.mod, err = tx.Module(".", "python", "pytest"); err != nil {
			return err
		}
		if fx.fvCalc, err = tx.FileVersion("src/calc.py", "blob-calc", 40); err != nil {
			return err
		}
		if fx.fvUtil, err = tx.FileVersion("src/util.py", "blob-util", 10); err != nil {
			return err
		}
		fx.funcs = []Func{
			{FileVersion: fx.fvCalc, Namespace: "calc", Name: "add", Form: "add", StartLine: 1, EndLine: 10, StartByte: 0, EndByte: 120, Complexity: 3, Digest: "d-add"},
			{FileVersion: fx.fvCalc, Namespace: "calc", Name: "rate", Form: "rate", StartLine: 12, EndLine: 20, StartByte: -1, EndByte: -1, Complexity: 1, Digest: "d-rate"},
			{FileVersion: fx.fvCalc, Namespace: "calc.Box", Name: "outer", StartLine: 22, EndLine: 40, StartByte: -1, EndByte: -1, Complexity: 2},
			{FileVersion: fx.fvCalc, Namespace: "calc.Box", Name: "inner", StartLine: 25, EndLine: 30, StartByte: -1, EndByte: -1, Complexity: 1},
		}
		if err := tx.Funcs(fx.funcs); err != nil {
			return err
		}
		ords, err := tx.Units(fx.fvCalc, []Unit{
			{UID: "3->4", Kind: "arc", Line: 3, To: 4},
			{UID: "3->6", Kind: "arc", Line: 3, To: 6},
			{UID: "14.2,16.9", Kind: "block", Line: 14, Column: 2, EndLine: 16, EndColumn: 9},
			{UID: "b27", Kind: "branch", Line: 27, Arm: 2, Of: 2, Type: "if"},
		})
		if err != nil {
			return err
		}
		eq(t, "unit ordinals", ords, map[string]int{"3->4": 0, "3->6": 1, "14.2,16.9": 2, "b27": 3})

		key := func(l Layer) RunKey {
			return RunKey{Module: fx.mod.ID, Layer: l, InputHash: "in-1", Producer: 1, Options: `{"branch":true}`}
		}
		tests := []Test{
			{Key: "tests/test_calc.py::test_add", Locator: "tests/test_calc.py", File: "tests/test_calc.py", Name: "test_add", Base: "tests/test_calc.py::test_add", Status: TestPass, Duration: 0.25},
			{Key: "tests/test_calc.py::Rates::test_rate[gold]", Locator: "tests/test_calc.py", File: "tests/test_calc.py", Suite: []string{"Rates"}, Name: "test_rate[gold]", Base: "tests/test_calc.py::Rates::test_rate", Status: TestFail, Duration: 1.5, Flaky: true, Failure: "assert 2 == 3"},
		}
		rw, err := tx.NewRun(fx.snap.ID, key(Results))
		if err != nil {
			return err
		}
		if err := rw.Tests(tests); err != nil {
			return err
		}
		if err := rw.Logs(fixtureLogs); err != nil {
			return err
		}
		if err := rw.Finish(RunFailed, "", 2.5); err != nil {
			return err
		}
		fx.results = rw.ID()

		rw, err = tx.NewRun(fx.snap.ID, key(Coverage))
		if err != nil {
			return err
		}
		if err := rw.Coverage([]FileCoverage{
			{FileVersion: fx.fvCalc, Granularity: "branch", Exec: BitsOf(1, 2, 3, 4, 6, 12, 14), Hit: BitsOf(1, 2, 3, 4), Units: BitsOf(0, 1, 2, 3), Taken: BitsOf(0)},
			{FileVersion: fx.fvUtil, Exec: BitsOf(1, 2), Hit: BitsOf(), Parsed: true}, // a file the tool never loaded
		}); err != nil {
			return err
		}
		if err := rw.Methods([]Method{{FileVersion: fx.fvUtil, Name: "Util.go", Line: 1, Covered: 0, Missed: 7}}); err != nil {
			return err
		}
		if err := rw.Finish(RunOK, "", 2.5); err != nil {
			return err
		}
		fx.cover = rw.ID()

		rw, err = tx.NewRun(fx.snap.ID, key(Footprints))
		if err != nil {
			return err
		}
		if err := rw.Tests(tests); err != nil {
			return err
		}
		if err := rw.Footprints([]Footprint{
			{Test: tests[0].Key, FileVersion: fx.fvCalc, Lines: BitsOf(1, 2, 3, 4), Units: BitsOf(0)},
			{Test: tests[1].Key, FileVersion: fx.fvCalc, Lines: BitsOf(12, 14), Units: BitsOf(2)},
			{Test: tests[1].Key, FileVersion: fx.fvUtil, Lines: BitsOf(1)},
		}); err != nil {
			return err
		}
		if err := rw.Targets([]Target{
			{Test: tests[0].Key, FileVersion: fx.fvCalc, Line: 1, Name: "add", Func: fx.funcs[0].ID},
			{Test: tests[1].Key, FileVersion: fx.fvUtil},
		}); err != nil {
			return err
		}
		if err := rw.Finish(RunOK, "coverage.py 7.17.1: no per-test arcs", 3); err != nil {
			return err
		}
		fx.fp = rw.ID()

		rw, err = tx.NewRun(fx.snap.ID, key(Mutants))
		if err != nil {
			return err
		}
		if err := rw.Mutants([]Mutant{
			{Func: fx.funcs[0].ID, Site: "s1", Line: 3, StartByte: 40, EndByte: 41, Op: "arith", Original: "+", Replacement: "-", Outcome: Killed,
				KilledBy: []string{tests[1].Key, tests[0].Key}},
			{Func: fx.funcs[0].ID, Site: "s2", Line: 6, StartByte: 70, EndByte: 72, Op: "cmp", Original: "<", Replacement: "<=", Outcome: Survived, Narrowed: true},
			{Func: fx.funcs[1].ID, Site: "s3", Line: 14, StartByte: 200, EndByte: 204, Op: "const", Original: "True", Replacement: "False", Outcome: Killed, Sentinel: SentinelTimeout},
			{Func: fx.funcs[1].ID, Site: "s4", Line: 18, StartByte: 300, EndByte: 301, Op: "arith", Original: "*", Replacement: "/", Outcome: Uncovered, CarriedFrom: 77},
		}); err != nil {
			return err
		}
		if err := rw.Finish(RunOK, "", 9); err != nil {
			return err
		}
		fx.mu = rw.ID()

		rw, err = tx.NewRun(fx.snap.ID, key(Renders))
		if err != nil {
			return err
		}
		if err := rw.Renders([]Render{{Path: "src/Card.tsx", Namespace: "Card", Component: "Card", Renders: 4, Mounts: 1, Updates: 3, TotalMs: 2.5, MaxMs: 1.25}}); err != nil {
			return err
		}
		if err := rw.Finish(RunOK, "", 1); err != nil {
			return err
		}
		fx.re = rw.ID()
		return tx.CompleteSnapshot(fx.snap.ID)
	}))
	return fx
}

func TestEveryLayerRoundTrips(t *testing.T) {
	s := openTest(t, "")
	ctx := context.Background()
	fx := writeFixture(t, s)

	snap, ok, err := s.FindSnapshot(ctx, "c0ffee", "tree1")
	must(t, err)
	eq(t, "snapshot", []any{ok, snap}, []any{true, Snapshot{ID: fx.snap.ID, Commit: "c0ffee", Tree: "tree1", Tool: "v9.9.9-test", Created: t0, Complete: true}})

	runs, err := s.Runs(ctx, snap.ID)
	must(t, err)
	var layers []string
	for _, r := range runs {
		layers = append(layers, string(r.Key.Layer)+":"+string(r.Status))
	}
	eq(t, "runs by layer", layers, []string{"coverage:ok", "footprints:ok", "mutants:ok", "renders:ok", "results:failed"})
	eq(t, "run fields", runs[1], Run{ID: fx.fp, Key: RunKey{Module: fx.mod.ID, Layer: Footprints, InputHash: "in-1", Producer: 1, Options: `{"branch":true}`},
		Module: Module{ID: fx.mod.ID, Dir: ".", Lang: "python", Tool: "pytest"}, Suite: Suite{Module: fx.mod.ID, Name: DefaultSuite},
		Tool: "v9.9.9-test", Status: RunOK,
		Note: "coverage.py 7.17.1: no per-test arcs", Seconds: 3, Created: t0})

	found, ok, err := s.FindRun(ctx, RunKey{Module: fx.mod.ID, Layer: Mutants, InputHash: "in-1", Producer: 1, Options: `{"branch":true}`})
	must(t, err)
	eq(t, "reusable run", []any{ok, found.ID}, []any{true, fx.mu})
	_, ok, err = s.FindRun(ctx, RunKey{Module: fx.mod.ID, Layer: Mutants, InputHash: "in-2", Producer: 1, Options: `{"branch":true}`})
	must(t, err)
	eq(t, "other input hash is not reusable", ok, false)

	tests, err := s.Tests(ctx, fx.results)
	must(t, err)
	eq(t, "tests", tests, []Test{
		{Key: "tests/test_calc.py::Rates::test_rate[gold]", Locator: "tests/test_calc.py", File: "tests/test_calc.py", Suite: []string{"Rates"}, Name: "test_rate[gold]", Base: "tests/test_calc.py::Rates::test_rate", Status: TestFail, Duration: 1.5, Flaky: true, Failure: "assert 2 == 3"},
		{Key: "tests/test_calc.py::test_add", Locator: "tests/test_calc.py", File: "tests/test_calc.py", Name: "test_add", Base: "tests/test_calc.py::test_add", Status: TestPass, Duration: 0.25},
	})

	cov, err := s.Coverage(ctx, fx.cover)
	must(t, err)
	eq(t, "coverage", cov, []FileCoverage{
		{FileVersion: fx.fvCalc, Path: "src/calc.py", Granularity: "branch", Exec: BitsOf(1, 2, 3, 4, 6, 12, 14), Hit: BitsOf(1, 2, 3, 4), Units: BitsOf(0, 1, 2, 3), Taken: BitsOf(0)},
		{FileVersion: fx.fvUtil, Path: "src/util.py", Granularity: "line", Exec: BitsOf(1, 2), Parsed: true}, // empty sets read back nil
	})
	methods, err := s.Methods(ctx, fx.cover)
	must(t, err)
	eq(t, "methods", methods, []Method{{FileVersion: fx.fvUtil, Name: "Util.go", Line: 1, Covered: 0, Missed: 7}})

	fps, err := s.Footprints(ctx, fx.fp)
	must(t, err)
	eq(t, "footprints", fps, []Footprint{
		{Test: "tests/test_calc.py::Rates::test_rate[gold]", FileVersion: fx.fvCalc, Path: "src/calc.py", Lines: BitsOf(12, 14), Units: BitsOf(2)},
		{Test: "tests/test_calc.py::Rates::test_rate[gold]", FileVersion: fx.fvUtil, Path: "src/util.py", Lines: BitsOf(1)},
		{Test: "tests/test_calc.py::test_add", FileVersion: fx.fvCalc, Path: "src/calc.py", Lines: BitsOf(1, 2, 3, 4), Units: BitsOf(0)},
	})
	targets, err := s.Targets(ctx, fx.fp)
	must(t, err)
	eq(t, "targets", targets, []Target{
		{Test: "tests/test_calc.py::Rates::test_rate[gold]", FileVersion: fx.fvUtil, Path: "src/util.py"},
		{Test: "tests/test_calc.py::test_add", FileVersion: fx.fvCalc, Path: "src/calc.py", Line: 1, Name: "add", Func: fx.funcs[0].ID},
	})

	funcs, err := s.Funcs(ctx, fx.fvCalc)
	must(t, err)
	eq(t, "funcs", funcs, fx.funcs)
	units, err := s.Units(ctx, fx.fvCalc)
	must(t, err)
	eq(t, "unit uids by ordinal", []string{units[0].UID, units[1].UID, units[2].UID, units[3].UID}, []string{"3->4", "3->6", "14.2,16.9", "b27"})
	eq(t, "block unit", units[2], Unit{Ord: 2, UID: "14.2,16.9", Kind: "block", Line: 14, Column: 2, EndLine: 16, EndColumn: 9, FileVersion: fx.fvCalc, ID: units[2].ID})
	eq(t, "branch unit", units[3], Unit{Ord: 3, UID: "b27", Kind: "branch", Line: 27, Arm: 2, Of: 2, Type: "if", FileVersion: fx.fvCalc, ID: units[3].ID})

	mutants, err := s.Mutants(ctx, fx.mu)
	must(t, err)
	for i := range mutants {
		mutants[i].ID = 0
	}
	eq(t, "mutants", mutants, []Mutant{
		{Func: fx.funcs[0].ID, Site: "s1", Line: 3, StartByte: 40, EndByte: 41, Op: "arith", Original: "+", Replacement: "-", Outcome: Killed,
			KilledBy: []string{"tests/test_calc.py::Rates::test_rate[gold]", "tests/test_calc.py::test_add"}},
		{Func: fx.funcs[0].ID, Site: "s2", Line: 6, StartByte: 70, EndByte: 72, Op: "cmp", Original: "<", Replacement: "<=", Outcome: Survived, Narrowed: true},
		{Func: fx.funcs[1].ID, Site: "s3", Line: 14, StartByte: 200, EndByte: 204, Op: "const", Original: "True", Replacement: "False", Outcome: Killed, Sentinel: SentinelTimeout},
		{Func: fx.funcs[1].ID, Site: "s4", Line: 18, StartByte: 300, EndByte: 301, Op: "arith", Original: "*", Replacement: "/", Outcome: Uncovered, CarriedFrom: 77},
	})

	owners, err := s.MutantFuncs(ctx, fx.mu)
	must(t, err)
	withPath := func(f Func) Func { f.Path = "src/calc.py"; return f }
	eq(t, "mutant functions with their path", owners, map[int64]Func{fx.funcs[0].ID: withPath(fx.funcs[0]), fx.funcs[1].ID: withPath(fx.funcs[1])})
	latest, ok, err := s.LatestRun(ctx, fx.mod.ID, 0, Mutants)
	must(t, err)
	eq(t, "latest mutants run of the module", []any{ok, latest.ID, latest.Key.Layer}, []any{true, fx.mu, Mutants})
	_, ok, err = s.LatestRun(ctx, fx.mod.ID+1, 0, Mutants)
	must(t, err)
	eq(t, "no run of another module", ok, false)

	renders, err := s.Renders(ctx, fx.re)
	must(t, err)
	eq(t, "renders", renders, []Render{{Path: "src/Card.tsx", Namespace: "Card", Component: "Card", Renders: 4, Mounts: 1, Updates: 3, TotalMs: 2.5, MaxMs: 1.25}})

	fv, ok, err := s.FindFileVersion(ctx, "src/calc.py", "blob-calc")
	must(t, err)
	eq(t, "file version", []any{ok, fv}, []any{true, FileVersion{ID: fx.fvCalc, Path: "src/calc.py", Blob: "blob-calc", Lines: 40}})
}

func TestCarryAndReplaceRuns(t *testing.T) {
	s := openTest(t, "")
	ctx := context.Background()
	fx := writeFixture(t, s)
	var next Snapshot
	must(t, s.Update(ctx, func(tx *Tx) error {
		var err error
		if next, err = tx.Snapshot("beef", "tree2", true); err != nil {
			return err
		}
		return tx.CarryRun(next.ID, fx.results)
	}))
	runs, err := s.Runs(ctx, next.ID)
	must(t, err)
	eq(t, "carried run", []any{len(runs), runs[0].ID, runs[0].Carried}, []any{1, fx.results, true})

	// Same snapshot twice: same row (deterministic keys).
	must(t, s.Update(ctx, func(tx *Tx) error {
		again, err := tx.Snapshot("beef", "tree2", true)
		eq(t, "same tree, same snapshot", again.ID, next.ID)
		return err
	}))

	// measure --fresh: same key again replaces the run, both snapshots follow.
	var fresh int64
	must(t, s.Update(ctx, func(tx *Tx) error {
		rw, err := tx.NewRun(next.ID, RunKey{Module: fx.mod.ID, Layer: Results, InputHash: "in-1", Producer: 1, Options: `{"branch":true}`})
		if err != nil {
			return err
		}
		if err := rw.Tests([]Test{{Key: "t::only", Status: TestPass}}); err != nil {
			return err
		}
		fresh = rw.ID()
		return rw.Finish(RunOK, "", 1)
	}))
	for _, snap := range []int64{fx.snap.ID, next.ID} {
		runs, err := s.Runs(ctx, snap)
		must(t, err)
		var ids []int64
		for _, r := range runs {
			if r.Key.Layer == Results {
				ids = append(ids, r.ID)
			}
		}
		eq(t, "results run re-pointed", ids, []int64{fresh})
	}
	tests, err := s.Tests(ctx, fx.results)
	must(t, err)
	eq(t, "old run's tests gone", len(tests), 0)
}

func TestFailedWriteLeavesNothing(t *testing.T) {
	s := openTest(t, "")
	ctx := context.Background()
	count := func() []string {
		return strs(t, s, `SELECT (SELECT count(*) FROM snapshot) || ',' || (SELECT count(*) FROM run) || ',' ||
			(SELECT count(*) FROM test) || ',' || (SELECT count(*) FROM file_version) || ',' || (SELECT count(*) FROM search_doc)`)
	}
	write := func(tx *Tx, finish bool) error {
		snap, err := tx.Snapshot("c", "t", false)
		if err != nil {
			return err
		}
		mod, err := tx.Module(".", "go", "go")
		if err != nil {
			return err
		}
		if _, err := tx.FileVersion("a.go", "b", 3); err != nil {
			return err
		}
		rw, err := tx.NewRun(snap.ID, RunKey{Module: mod.ID, Layer: Results, InputHash: "h", Producer: 1})
		if err != nil {
			return err
		}
		if err := rw.Tests([]Test{{Key: "pkg::TestA", Status: TestPass}}); err != nil {
			return err
		}
		if finish {
			return rw.Finish(RunOK, "", 1)
		}
		return nil
	}
	boom := errors.New("collector crashed")
	err := s.Update(ctx, func(tx *Tx) error {
		if err := write(tx, true); err != nil {
			return err
		}
		return boom
	})
	eq(t, "error returned", errors.Is(err, boom), true)
	eq(t, "after error", count(), []string{"0,0,0,0,0"})

	err = s.Update(ctx, func(tx *Tx) error { return write(tx, false) })
	if err == nil || !strings.Contains(err.Error(), "not finished") {
		t.Fatalf("unfinished run committed: %v", err)
	}
	eq(t, "after unfinished run", count(), []string{"0,0,0,0,0"})

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("panic swallowed")
			}
		}()
		_ = s.Update(ctx, func(tx *Tx) error {
			if err := write(tx, true); err != nil {
				return err
			}
			panic("parser bug")
		})
	}()
	eq(t, "after panic", count(), []string{"0,0,0,0,0"})

	must(t, s.Update(ctx, func(tx *Tx) error { return write(tx, true) }))
	eq(t, "after success", count(), []string{"1,1,1,1,1"})
}

func TestFindingsRoundTripPerLayer(t *testing.T) {
	s := openTest(t, "")
	ctx := context.Background()
	fx := writeFixture(t, s)
	crap := findings.Finding{Key: findings.CrapKey("src/calc.py", "calc", "add"), File: "src/calc.py", Line: 1, Value: 12.5, Threshold: 10, Over: true,
		Detail: []byte(`{"cc":3,"coverage":0.25}`)}
	surv := findings.Finding{Key: findings.MutantKey(findings.Survivor, "src/calc.py", "calc", "add", "cmp", "<", "<=", 0), File: "src/calc.py", Line: 6, Over: true}
	arm := findings.Finding{Key: findings.AdviceKey(findings.Arm, "src/calc.py#calc/add#if:false"), File: "src/calc.py", Line: 3, Over: true}
	must(t, s.Update(ctx, func(tx *Tx) error {
		if err := tx.WriteFindings(fx.snap.ID, findings.Assay, []findings.Finding{crap}, []NotJudged{{Layer: findings.Assay, Section: "react", Reason: "no TSX files"}}); err != nil {
			return err
		}
		return tx.WriteFindings(fx.snap.ID, findings.Refine, []findings.Finding{arm, surv}, []NotJudged{{Layer: findings.Refine, Section: "footprints", Reason: "run coderefinery measure --per-test"}})
	}))
	for _, f := range []*findings.Finding{&crap, &surv, &arm} {
		must(t, f.Fill())
	}
	got, err := s.Findings(ctx, fx.snap.ID)
	must(t, err)
	eq(t, "findings worst first", got, []findings.Finding{crap, surv, arm})
	nj, err := s.NotJudged(ctx, fx.snap.ID)
	must(t, err)
	eq(t, "not judged", nj, []NotJudged{{findings.Assay, "react", "no TSX files"}, {findings.Refine, "footprints", "run coderefinery measure --per-test"}})

	// Re-running refine replaces refine's rows only.
	must(t, s.Update(ctx, func(tx *Tx) error { return tx.WriteFindings(fx.snap.ID, findings.Refine, nil, nil) }))
	got, err = s.Findings(ctx, fx.snap.ID)
	must(t, err)
	eq(t, "assay kept, refine replaced", got, []findings.Finding{crap})

	err = s.Update(ctx, func(tx *Tx) error {
		return tx.WriteFindings(fx.snap.ID, findings.Refine, []findings.Finding{crap}, nil)
	})
	if err == nil || !strings.Contains(err.Error(), "belongs to assay") {
		t.Fatalf("assay finding written as refine: %v", err)
	}
	err = s.Update(ctx, func(tx *Tx) error {
		return tx.WriteFindings(fx.snap.ID, findings.Assay, []findings.Finding{{Key: "bogus:x"}}, nil)
	})
	if err == nil {
		t.Fatal("invalid key stored")
	}
}

func TestCanonicalJSON(t *testing.T) {
	got, err := CanonicalJSON(map[string]any{"z": 1, "a": []int{2, 1}, "m": map[string]bool{"y": true, "b": false}})
	must(t, err)
	eq(t, "canonical", got, `{"a":[2,1],"m":{"b":false,"y":true},"z":1}`)
	type opts struct {
		Lines  []int `json:"lines,omitempty"`
		Branch bool  `json:"branch"`
	}
	got, err = CanonicalJSON(opts{Branch: true})
	must(t, err)
	eq(t, "struct", got, `{"branch":true}`)
	got, err = CanonicalJSON(nil)
	must(t, err)
	eq(t, "nil", got, "{}")
}

func TestFindModuleReadsWhatModuleWrote(t *testing.T) {
	s := openTest(t, "")
	ctx := context.Background()
	_, ok, err := s.FindModule(ctx, "svc", "go")
	must(t, err)
	eq(t, "absent module found", ok, false)
	var made Module
	must(t, s.Update(ctx, func(tx *Tx) error {
		var err error
		made, err = tx.Module("svc", "go", "go")
		return err
	}))
	got, ok, err := s.FindModule(ctx, "svc", "go")
	must(t, err)
	eq(t, "found", ok, true)
	eq(t, "module", got, made)
	_, ok, _ = s.FindModule(ctx, "svc", "python")
	eq(t, "other language found", ok, false)
}
