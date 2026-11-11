package store

import (
	"context"
	"os"
	"path/filepath"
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
	eq(t, "schema", v.Schema, 5)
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
// schema; opened by this build (measure --base-bundle, diff), it migrates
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
