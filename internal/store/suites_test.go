package store

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// atSchema is the embedded migrations up to schema n: a store an older
// coderefinery built.
func atSchema(n int) func() ([]migration, error) {
	return func() ([]migration, error) { list, err := embedded(); return list[:n], err }
}

// schemaFourRuns is what a schema-4 coderefinery stored for one snapshot:
// two modules, each with results and coverage, written before suites
// existed.
const schemaFourRuns = `
	INSERT INTO snapshot(commit_sha, tree_hash, tool, created, complete) VALUES ('c0ffee', 'tree1', 'v0.2.0', '2026-11-08T12:00:00Z', 1);
	INSERT INTO module(dir, lang, tool) VALUES ('.', 'go', 'go'), ('web', 'typescript', 'vitest');
	INSERT INTO run(module_id, layer, input_hash, producer, options, tool, status, created, complete) VALUES
		(1, 'results', 'h-go', 1, '{}', 'v0.2.0', 'ok', '2026-11-08T12:00:00Z', 1),
		(1, 'coverage', 'h-go', 1, '{}', 'v0.2.0', 'ok', '2026-11-08T12:00:00Z', 1),
		(2, 'results', 'h-web', 1, '{}', 'v0.2.0', 'ok', '2026-11-08T12:00:00Z', 1),
		(2, 'coverage', 'h-web', 1, '{}', 'v0.2.0', 'ok', '2026-11-08T12:00:00Z', 1);
	INSERT INTO snapshot_run(snapshot_id, run_id) VALUES (1, 1), (1, 2), (1, 3), (1, 4);`

// runSuites is "dir lang layer: suite (id) runner kind" per run of the snapshot.
func runSuites(t *testing.T, s *Store, snapshot int64) []string {
	t.Helper()
	runs, err := s.Runs(context.Background(), snapshot)
	must(t, err)
	var out []string
	for _, r := range runs {
		out = append(out, r.Module.Dir+" "+r.Module.Lang+" "+string(r.Key.Layer)+": "+r.Suite.Name+
			" ("+itoa(r.Suite.ID)+"="+itoa(r.Key.Suite)+") "+r.Suite.Runner+" "+r.Suite.Kind)
	}
	return out
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// Schema 4 -> 5 (005_suites.sql): runs measured before suites read as the
// suite "test" of their module; new runs belong to the suite they name.
func TestMigrationFiveAddsSuites(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	old, err := openWith(t, root, atSchema(4))
	must(t, err)
	_, err = old.w.Exec(schemaFourRuns)
	must(t, err)
	must(t, old.Close())

	s, err := openWith(t, root, embedded)
	must(t, err)
	eq(t, "migrated in place, not rebuilt", s.Rebuilt(), "")
	v, err := s.Versions(ctx)
	must(t, err)
	eq(t, "schema", v.Schema, SchemaVersion)
	eq(t, "suite columns", strs(t, s, "SELECT name FROM pragma_table_info('suite') ORDER BY cid"),
		[]string{"id", "module_id", "name", "runner", "kind"})
	eq(t, "run.suite_id added, nullable, old rows NULL", strs(t, s, "SELECT coalesce(suite_id, 'NULL') FROM run ORDER BY id"),
		[]string{"NULL", "NULL", "NULL", "NULL"})
	eq(t, "old runs: one suite test per module", runSuites(t, s, 1), []string{
		". go coverage: test (0=0)  ", ". go results: test (0=0)  ",
		"web typescript coverage: test (0=0)  ", "web typescript results: test (0=0)  "})

	var unit, dom Suite
	must(t, s.Update(ctx, func(tx *Tx) error {
		if unit, err = tx.Suite(2, "unit", "vitest", KindUnit); err != nil {
			return err
		}
		if dom, err = tx.Suite(2, "dom", "vitest", ""); err != nil {
			return err
		}
		for _, su := range []Suite{unit, dom} {
			rw, err := tx.NewRun(1, RunKey{Module: 2, Suite: su.ID, Layer: Results, InputHash: "h-web", Producer: 1, Options: `{"suite":"` + su.Name + `"}`})
			if err != nil {
				return err
			}
			if err := rw.Finish(RunOK, "", 1); err != nil {
				return err
			}
		}
		return nil
	}))
	eq(t, "created suites", []Suite{unit, dom}, []Suite{
		{ID: 1, Module: 2, Name: "unit", Runner: "vitest", Kind: "unit"},
		{ID: 2, Module: 2, Name: "dom", Runner: "vitest", Kind: ""}})
	eq(t, "new runs keep their suite beside the old ones", runSuites(t, s, 1), []string{
		". go coverage: test (0=0)  ", ". go results: test (0=0)  ",
		"web typescript coverage: test (0=0)  ", "web typescript results: dom (2=2) vitest ",
		"web typescript results: test (0=0)  ", "web typescript results: unit (1=1) vitest unit"})

	found, ok, err := s.FindRun(ctx, RunKey{Module: 2, Suite: dom.ID, Layer: Results, InputHash: "h-web", Producer: 1, Options: `{"suite":"dom"}`})
	must(t, err)
	eq(t, "FindRun by suite", []any{ok, found.Suite.Name, found.Key.Suite}, []any{true, "dom", dom.ID})
	_, ok, err = s.FindRun(ctx, RunKey{Module: 2, Suite: unit.ID, Layer: Results, InputHash: "h-web", Producer: 1, Options: `{"suite":"dom"}`})
	must(t, err)
	eq(t, "another suite's run is not reusable", ok, false)
	found, ok, err = s.FindRun(ctx, RunKey{Module: 2, Layer: Results, InputHash: "h-web", Producer: 1})
	must(t, err)
	eq(t, "the old run is found without a suite", []any{ok, found.ID, found.Suite.Name}, []any{true, int64(3), DefaultSuite})

	err = s.Update(ctx, func(tx *Tx) error {
		_, err := tx.NewRun(1, RunKey{Module: 2, Suite: unit.ID, Layer: Results, InputHash: "h-web", Producer: 1, Options: `{"suite":"dom"}`})
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "the suite name belongs in RunKey.Options") {
		t.Fatalf("a key shared by two suites: %v", err)
	}
	must(t, s.Update(ctx, func(tx *Tx) error {
		again, err := tx.Suite(2, "unit", "jest", KindIntegration)
		eq(t, "the same suite, runner and kind updated", again, Suite{ID: unit.ID, Module: 2, Name: "unit", Runner: "jest", Kind: "integration"})
		return err
	}))
	err = s.Update(ctx, func(tx *Tx) error { _, err := tx.Suite(2, "smoke", "", "smoke"); return err })
	if err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
		t.Fatalf("an unknown kind: %v", err)
	}
	err = s.Update(ctx, func(tx *Tx) error { _, err := tx.Suite(2, "", "", ""); return err })
	if err == nil || !strings.Contains(err.Error(), "a suite needs a name") {
		t.Fatalf("an empty name: %v", err)
	}
}

// A bundle an older coderefinery exported is a single-snapshot store of its
// schema; opened by this build (measure --store on a gunzipped bundle), it migrates
// and reads as one suite "test" per module.
func TestOldBundleReadsAsOneSuiteTestPerModule(t *testing.T) {
	ctx := context.Background()
	exporter := t.TempDir()
	old, err := openWith(t, exporter, atSchema(4))
	must(t, err)
	_, err = old.w.Exec(schemaFourRuns)
	must(t, err)
	must(t, old.Close())
	bundle, err := os.ReadFile(DBPath(exporter))
	must(t, err)

	importer := t.TempDir()
	must(t, os.MkdirAll(Dir(importer), 0o777))
	must(t, os.WriteFile(DBPath(importer), bundle, 0o666))
	s := openTest(t, importer)
	eq(t, "not rebuilt", s.Rebuilt(), "")
	snaps, err := s.Snapshots(ctx)
	must(t, err)
	eq(t, "the bundle's one snapshot", []any{len(snaps), snaps[0].Commit}, []any{1, "c0ffee"})
	eq(t, "one suite test per module", runSuites(t, s, snaps[0].ID), []string{
		". go coverage: test (0=0)  ", ". go results: test (0=0)  ",
		"web typescript coverage: test (0=0)  ", "web typescript results: test (0=0)  "})
	eq(t, "no suite rows invented", strs(t, s, "SELECT name FROM suite"), []string(nil))

	// Smoke: the migrated bundle bundles again (GC prunes suites too).
	must(t, s.BundleSnapshot(ctx, snaps[0].ID, filepath.Join(t.TempDir(), "again.db")))
}

// storeSuiteRun writes a run of a suite with these test keys into the
// snapshot, its options naming the suite.
func storeSuiteRun(t *testing.T, s *Store, snap, module int64, suite, hash string, layer Layer, keys ...string) Run {
	t.Helper()
	var id int64
	must(t, s.Update(context.Background(), func(tx *Tx) error {
		u, err := tx.Suite(module, suite, "vitest", "")
		if err != nil {
			return err
		}
		rw, err := tx.NewRun(snap, RunKey{Module: module, Suite: u.ID, Layer: layer, InputHash: hash, Producer: 1, Options: `{"suite":"` + suite + `"}`})
		if err != nil {
			return err
		}
		var tests []Test
		for _, k := range keys {
			tests = append(tests, Test{Key: k, Status: TestPass})
		}
		if err := rw.Tests(tests); err != nil {
			return err
		}
		id = rw.ID()
		return rw.Finish(RunOK, "", 1)
	}))
	runs, err := s.SuiteRuns(context.Background(), 0)
	must(t, err)
	eq(t, "no suite 0 runs", len(runs), 0)
	r, ok, err := s.FindRun(context.Background(), RunKey{Module: module, Suite: suiteOf(t, s, module, suite).ID, Layer: layer, InputHash: hash,
		Producer: 1, Options: `{"suite":"` + suite + `"}`})
	must(t, err)
	eq(t, "stored", []any{ok, r.ID}, []any{true, id})
	return r
}

func suiteOf(t *testing.T, s *Store, module int64, name string) Suite {
	t.Helper()
	u, ok, err := s.FindSuite(context.Background(), module, name)
	must(t, err)
	if !ok {
		t.Fatalf("no suite %s", name)
	}
	return u
}

// design-monorepo §7: a key two suites of one project ran reads with its
// suite in each; one suite's own keys, and another project's same key,
// read as stored.
func TestSnapshotTestIDsAppendTheSuiteOnlyOnACollision(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, t.TempDir())
	var snap, web, core int64
	must(t, s.Update(ctx, func(tx *Tx) error {
		sn, err := tx.Snapshot("c1", "tree1", false)
		if err != nil {
			return err
		}
		w, err := tx.Module("apps/web", "typescript", "vitest")
		if err != nil {
			return err
		}
		c, err := tx.Module("packages/core", "typescript", "vitest")
		snap, web, core = sn.ID, w.ID, c.ID
		return err
	}))
	unit := storeSuiteRun(t, s, snap, web, "unit", "h1", Results, "test/price.test.js::a", "test/unit.test.js::u")
	dom := storeSuiteRun(t, s, snap, web, "dom", "h2", Results, "test/price.test.js::a", "test/render.test.js::r")
	other := storeSuiteRun(t, s, snap, core, "unit", "h3", Results, "test/price.test.js::a")
	ids, err := s.SnapshotTestIDs(ctx, snap)
	must(t, err)
	read := func(r Run, keys ...string) []string {
		var out []string
		for _, k := range keys {
			out = append(out, ids.ID(r, k))
		}
		return out
	}
	eq(t, "web unit", read(unit, "test/price.test.js::a", "test/unit.test.js::u"), []string{"test/price.test.js::a @unit", "test/unit.test.js::u"})
	eq(t, "web dom", read(dom, "test/price.test.js::a", "test/render.test.js::r"), []string{"test/price.test.js::a @dom", "test/render.test.js::r"})
	eq(t, "core: another project's same key", read(other, "test/price.test.js::a"), []string{"test/price.test.js::a"})
	eq(t, "shared", ids.Shared(), true)
	eq(t, "the stored keys are untouched", strs(t, s, "SELECT key FROM test WHERE run_id = ? ORDER BY key", unit.ID),
		[]string{"test/price.test.js::a", "test/unit.test.js::u"})
	eq(t, "RunFiles: no file column set", func() int { f, err := s.RunFiles(ctx, unit.ID); must(t, err); return len(f) }(), 0)
	suites, err := s.Suites(ctx)
	must(t, err)
	var names []string
	for _, u := range suites {
		names = append(names, u.Module.Dir+" "+u.Name)
	}
	eq(t, "every suite with its project", names, []string{"apps/web dom", "apps/web unit", "packages/core unit"})
}

// A call replaces its suite's runs in the head snapshot (UnlinkSuite): runs
// of another input hash and of the layers it writes leave the snapshot,
// the suite's other runs and every other suite's stay.
func TestUnlinkSuiteKeepsOneRunSetPerSuite(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, t.TempDir())
	var snap, web int64
	must(t, s.Update(ctx, func(tx *Tx) error {
		sn, err := tx.Snapshot("c1", "tree1", false)
		if err != nil {
			return err
		}
		w, err := tx.Module("apps/web", "typescript", "vitest")
		snap, web = sn.ID, w.ID
		return err
	}))
	old := storeSuiteRun(t, s, snap, web, "dom", "old", Results)
	mut := storeSuiteRun(t, s, snap, web, "dom", "new", Mutants)
	res := storeSuiteRun(t, s, snap, web, "dom", "new", Results)
	unit := storeSuiteRun(t, s, snap, web, "unit", "old", Results)
	must(t, s.Update(ctx, func(tx *Tx) error { return tx.UnlinkSuite(snap, suiteOf(t, s, web, "dom").ID, "new", []Layer{Results}) }))
	linked := strs(t, s, "SELECT run_id FROM snapshot_run WHERE snapshot_id = ? ORDER BY run_id", snap)
	eq(t, "dom's old hash and its results left; its mutants run of the new hash and unit's stay", linked,
		[]string{itoa(mut.ID), itoa(unit.ID)})
	eq(t, "unlinked: the old hash's run and the rewritten layer's", []bool{slices.Contains(linked, itoa(old.ID)), slices.Contains(linked, itoa(res.ID))},
		[]bool{false, false})
	runs, err := s.SuiteRuns(ctx, suiteOf(t, s, web, "dom").ID)
	must(t, err)
	eq(t, "the runs stay stored, newest first", len(runs), 3)
	eq(t, "newest first", runs[0].ID > runs[1].ID && runs[1].ID > runs[2].ID, true)
}

// RunFiles names the files a coverage run hit: a row with no hit line (a
// file the tool never loaded, at 0 %) is no input of the run.
func TestRunFilesNamesOnlyTheFilesTheRunHit(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, t.TempDir())
	var run int64
	must(t, s.Update(ctx, func(tx *Tx) error {
		sn, err := tx.Snapshot("c1", "tree1", false)
		if err != nil {
			return err
		}
		m, err := tx.Module(".", "python", "pytest")
		if err != nil {
			return err
		}
		ran, err := tx.FileVersion("core/a.py", "b1", 3)
		if err != nil {
			return err
		}
		unloaded, err := tx.FileVersion("api/b.py", "b2", 3)
		if err != nil {
			return err
		}
		w, err := tx.NewRun(sn.ID, RunKey{Module: m.ID, Layer: Coverage, InputHash: "h", Producer: 1, Options: "{}"})
		if err != nil {
			return err
		}
		run = w.ID()
		if err := w.Coverage([]FileCoverage{{FileVersion: ran, Exec: BitsOf(1, 2), Hit: BitsOf(1)},
			{FileVersion: unloaded, Exec: BitsOf(1, 2)}}); err != nil {
			return err
		}
		return w.Finish(RunOK, "", 1)
	}))
	files, err := s.RunFiles(ctx, run)
	must(t, err)
	eq(t, "files", files, []string{"core/a.py"})
}

// FlakyTests is a suite's flaky history: every key with a flaky row in any
// complete run of the module's suite, any layer; another suite's and
// another module's rows, and rows that only failed, are not.
func TestFlakyTestsIsTheSuitesFlakyHistory(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, t.TempDir())
	var snap, web, core int64
	must(t, s.Update(ctx, func(tx *Tx) error {
		sn, err := tx.Snapshot("c1", "tree1", false)
		if err != nil {
			return err
		}
		w, err := tx.Module("apps/web", "typescript", "vitest")
		if err != nil {
			return err
		}
		c, err := tx.Module("packages/core", "typescript", "vitest")
		snap, web, core = sn.ID, w.ID, c.ID
		return err
	}))
	unit := storeSuiteRun(t, s, snap, web, "unit", "h1", Results, "a", "b", "c")
	dom := storeSuiteRun(t, s, snap, web, "dom", "h2", Mutants, "d")
	other := storeSuiteRun(t, s, snap, core, "unit", "h3", Results, "e")
	mark := func(run int64, key, set string) {
		_, err := s.w.ExecContext(ctx, `UPDATE test SET `+set+` WHERE run_id = ? AND key = ?`, run, key)
		must(t, err)
	}
	mark(unit.ID, "a", "flaky = 1")
	mark(unit.ID, "b", "status = 'fail', failure = 'boom'")
	mark(dom.ID, "d", "flaky = 1, failure = 'flaky: fails on unmutated code'")
	mark(other.ID, "e", "flaky = 1")
	mutants := storeSuiteRun(t, s, snap, web, "unit", "h4", Mutants, "c")
	mark(mutants.ID, "c", "flaky = 1, failure = 'flaky: failed on a mutant, passed when it ran again'")
	got, err := s.FlakyTests(ctx, web, unit.Key.Suite)
	must(t, err)
	eq(t, "web unit's flaky history", got, map[string]bool{"a": true, "c": true})
	got, err = s.FlakyTests(ctx, web, dom.Key.Suite)
	must(t, err)
	eq(t, "web dom's", got, map[string]bool{"d": true})
	got, err = s.FlakyTests(ctx, core, 0)
	must(t, err)
	eq(t, "smoke: no suite 0 runs, none", len(got), 0)
}

// Schema 10 -> 11 (011_logs.sql): a results run stored before holds no
// log rows (its producer says it captured none) and keeps its tests; a run
// stored after holds its logs, and deleting the run deletes them.
func TestMigrationElevenAddsLogsToResultsRuns(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	old, err := openWith(t, root, atSchema(10))
	must(t, err)
	var snap, mod int64
	must(t, old.Update(ctx, func(tx *Tx) error {
		sn, err := tx.Snapshot("c0ffee", "tree1", false)
		if err != nil {
			return err
		}
		m, err := tx.Module(".", "python", "pytest")
		snap, mod = sn.ID, m.ID
		return err
	}))
	before := storeSuiteRun(t, old, snap, mod, "unit", "h1", Results, "tests/test_a.py::test_x")
	must(t, old.Close())

	s, err := openWith(t, root, embedded)
	must(t, err)
	eq(t, "migrated in place", s.Rebuilt(), "")
	logs, err := s.Logs(ctx, before.ID)
	must(t, err)
	eq(t, "a run stored before schema 11 has no logs", logs, []Log(nil))
	tests, err := s.Tests(ctx, before.ID)
	must(t, err)
	eq(t, "and keeps its tests", len(tests), 1)
	var after int64
	must(t, s.Update(ctx, func(tx *Tx) error {
		rw, err := tx.NewRun(snap, RunKey{Module: mod, Layer: Results, InputHash: "h2", Producer: 2})
		if err != nil {
			return err
		}
		if err := rw.Logs([]Log{{Test: "(suite)", Kind: "error", Signature: "db down", Sample: "db down", Count: 2}}); err != nil {
			return err
		}
		after = rw.ID()
		return rw.Finish(RunOK, "", 1)
	}))
	logs, err = s.Logs(ctx, after)
	must(t, err)
	eq(t, "a run stored after holds its logs", logs, []Log{{Test: "(suite)", Kind: "error", Signature: "db down", Sample: "db down", Count: 2}})
	err = s.Update(ctx, func(tx *Tx) error {
		rw, err := tx.NewRun(snap, RunKey{Module: mod, Layer: Results, InputHash: "h3", Producer: 2})
		if err != nil {
			return err
		}
		if err := rw.Logs([]Log{{Test: "a", Kind: "info", Signature: "x", Count: 1}}); err != nil {
			return err
		}
		return rw.Finish(RunOK, "", 1)
	})
	if err == nil {
		t.Error("smoke: a kind other than error, warning or swallowed is refused")
	}
	_, err = s.w.Exec(`DELETE FROM run WHERE id = ?`, after)
	must(t, err)
	eq(t, "the logs go with their run", strs(t, s, "SELECT signature FROM log"), []string(nil))
}

// Schema 6 -> 7 (007_memory_sentinel.sql): mutant, rebuilt to take
// <memory> kills, keeps every row and killer, and kill still references it
// and cascades from it.
func TestMigrationSevenTakesMemoryKills(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	old, err := openWith(t, root, atSchema(6))
	must(t, err)
	// the fixture's writers are today's: cov's parsed column (schema 9) and
	// test's peak (schema 10) are there while they write, then gone, as a
	// schema-6 store had them
	logTable, err := os.ReadFile("migrations/011_logs.sql") // and the log table (schema 11)
	must(t, err)
	_, err = old.w.Exec(`ALTER TABLE cov ADD COLUMN parsed INTEGER NOT NULL DEFAULT 0; ALTER TABLE test ADD COLUMN peak INTEGER NOT NULL DEFAULT 0;` +
		string(logTable))
	must(t, err)
	fx := writeFixture(t, old)
	_, err = old.w.Exec(`ALTER TABLE cov DROP COLUMN parsed; ALTER TABLE test DROP COLUMN peak; DROP TABLE log`)
	must(t, err)
	before, err := old.Mutants(ctx, fx.mu)
	must(t, err)
	if _, err := old.w.Exec(`UPDATE mutant SET sentinel = '<memory>' WHERE site = 's3'`); err == nil {
		t.Fatal("smoke: schema 6 refuses a <memory> kill")
	}
	must(t, old.Close())

	s, err := openWith(t, root, embedded)
	must(t, err)
	eq(t, "migrated in place, not rebuilt", s.Rebuilt(), "")
	after, err := s.Mutants(ctx, fx.mu)
	must(t, err)
	eq(t, "every mutant and its killers kept", after, before)
	_, err = s.w.Exec(`UPDATE mutant SET sentinel = '<memory>' WHERE site = 's3'`)
	must(t, err)
	eq(t, "a <memory> kill", strs(t, s, "SELECT site || ' ' || sentinel FROM mutant WHERE sentinel != '' ORDER BY site"), []string{"s3 <memory>"})
	eq(t, "kill references the new mutant", strs(t, s, `SELECT "table" || '.' || "to" FROM pragma_foreign_key_list('kill')`), []string{"mutant.id"})
	eq(t, "both indexes rebuilt", strs(t, s, `SELECT name FROM sqlite_schema WHERE type = 'index' AND tbl_name IN ('mutant', 'kill')
		AND sql IS NOT NULL ORDER BY name`), []string{"kill_test", "mutant_func"})
	eq(t, "no copy left", strs(t, s, `SELECT name FROM sqlite_schema WHERE name LIKE '%\_new' ESCAPE '\'`), []string(nil))
	eq(t, "kills before", strs(t, s, "SELECT count(*) FROM kill"), []string{"2"})
	_, err = s.w.Exec("DELETE FROM mutant WHERE run_id = ?", fx.mu)
	must(t, err)
	eq(t, "kills cascade from their mutants", strs(t, s, "SELECT count(*) FROM kill"), []string{"0"})
}

// schemaEightCoverage is what a schema-8 coderefinery stored: a Rust run
// whose tool reports regions and that filled two files with our parser
// (granularity line, no hit, no unit, the run's note), and a coverage.py run
// whose tool reports plain lines (every row 'line') with the same note.
const schemaEightCoverage = `
	INSERT INTO snapshot(commit_sha, tree_hash, tool, created, complete) VALUES ('c0ffee', 'tree1', 'v0.2.0', '2026-12-20T12:00:00Z', 1);
	INSERT INTO module(dir, lang, tool) VALUES ('.', 'rust', 'nextest'), ('py', 'python', 'pytest');
	INSERT INTO run(module_id, layer, input_hash, producer, options, tool, status, note, created, complete) VALUES
		(1, 'coverage', 'h-rs', 4, '{}', 'v0.2.0', 'ok', '2 source files the tool never loaded: executable lines from our parser, none hit', '2026-12-20T12:00:00Z', 1),
		(2, 'coverage', 'h-py', 4, '{}', 'v0.2.0', 'ok', '1 source file the tool never loaded: executable lines from our parser, none hit', '2026-12-20T12:00:00Z', 1);
	INSERT INTO file(path) VALUES ('src/lib.rs'), ('src/a.rs'), ('src/b.rs'), ('py/m.py'), ('py/n.py');
	INSERT INTO file_version(file_id, blob, lines) VALUES (1, 'b1', 9), (2, 'b2', 9), (3, 'b3', 9), (4, 'b4', 9), (5, 'b5', 9);
	INSERT INTO cov(run_id, fv_id, granularity, exec, hit, units, taken) VALUES
		(1, 1, 'region', x'0e', x'06', x'01', x'01'),
		(1, 2, 'line', x'06', x'', x'', x''),
		(1, 3, 'line', x'02', x'', x'', x''),
		(2, 4, 'line', x'0e', x'', x'', x''),
		(2, 5, 'line', x'06', x'', x'', x'');`

// Schema 8 -> 9 (009_cov_parsed.sql): cov gains parsed; a run's parser rows
// stored before are marked when its tool reports units, never a plain-line
// tool's rows.
func TestMigrationNineMarksTheParsersRows(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	old, err := openWith(t, root, atSchema(8))
	must(t, err)
	_, err = old.w.Exec(schemaEightCoverage)
	must(t, err)
	must(t, old.Close())

	s, err := openWith(t, root, embedded)
	must(t, err)
	eq(t, "migrated in place, not rebuilt", s.Rebuilt(), "")
	eq(t, "parsed rows", strs(t, s, `SELECT f.path || ' ' || c.parsed FROM cov c JOIN file_version v ON v.id = c.fv_id
		JOIN file f ON f.id = v.file_id ORDER BY f.path`), []string{"py/m.py 0", "py/n.py 0", "src/a.rs 1", "src/b.rs 1", "src/lib.rs 0"})
	rows, err := s.Coverage(ctx, 1)
	must(t, err)
	eq(t, "read back", []bool{rows[0].Parsed, rows[1].Parsed, rows[2].Parsed}, []bool{true, true, false})
	eq(t, "smoke: the rows keep their lines", rows[2].Exec.Ints(), []int{1, 2, 3})
}

// Schema 9 -> 10 (010_test_peak.sql): test gains peak, 0 (not measured)
// on every row stored before; new rows store and read it back, and a
// negative peak is refused.
func TestMigrationTenAddsATestsPeak(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	old, err := openWith(t, root, atSchema(9))
	must(t, err)
	_, err = old.w.Exec(`INSERT INTO module(dir, lang, tool) VALUES ('.', 'go', 'go test');
		INSERT INTO run(module_id, layer, input_hash, producer, options, tool, status, created, complete)
			VALUES (1, 'footprints', 'h', 4, '{}', 'v0.2.0', 'ok', '2026-12-22T12:00:00Z', 1);
		INSERT INTO test(run_id, key, status, duration) VALUES (1, 'p::TestOld', 'pass', 0.25);`)
	must(t, err)
	must(t, old.Close())

	s, err := openWith(t, root, embedded)
	must(t, err)
	eq(t, "migrated in place, not rebuilt", s.Rebuilt(), "")
	must(t, s.Update(ctx, func(tx *Tx) error {
		snap, err := tx.Snapshot("c1", "tree2", false)
		if err != nil {
			return err
		}
		rw, err := tx.NewRun(snap.ID, RunKey{Module: 1, Layer: Footprints, InputHash: "h2", Producer: 4, Options: "{}"})
		if err != nil {
			return err
		}
		if err := rw.Tests([]Test{{Key: "p::TestNew", Status: TestPass, Duration: 0.5, Peak: 48 << 20}}); err != nil {
			return err
		}
		return rw.Finish(RunOK, "", 0)
	}))
	before, err := s.Tests(ctx, 1)
	must(t, err)
	eq(t, "the row stored before: not measured, its duration kept", []any{len(before), before[0].Key, before[0].Peak, before[0].Duration},
		[]any{1, "p::TestOld", int64(0), 0.25})
	after, err := s.Tests(ctx, 2)
	must(t, err)
	eq(t, "a new row reads its peak back", []any{len(after), after[0].Key, after[0].Peak}, []any{1, "p::TestNew", int64(48 << 20)})
	eq(t, "smoke: the column", strs(t, s, "SELECT key || ' ' || peak FROM test ORDER BY key"), []string{"p::TestNew 50331648", "p::TestOld 0"})
	if _, err := s.w.Exec(`UPDATE test SET peak = -1`); err == nil {
		t.Fatal("a negative peak is refused")
	}
}
