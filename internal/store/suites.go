package store

// Suites as measure calls store and carry them, and test ids as readers
// see them (docs/design-monorepo.md §6.1, §7).

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// SuiteOf is a suite with its project's module.
type SuiteOf struct {
	Suite
	Module Module
}

// FindSuite is the suite name of a module (ok = false when none).
func (s *Store) FindSuite(ctx context.Context, module int64, name string) (Suite, bool, error) {
	u := Suite{Module: module, Name: name}
	err := s.r.QueryRowContext(ctx, "SELECT id, runner, kind FROM suite WHERE module_id = ? AND name = ?", module, name).
		Scan(&u.ID, &u.Runner, &u.Kind)
	if errors.Is(err, sql.ErrNoRows) {
		return Suite{}, false, nil
	}
	return u, err == nil, err
}

// Suites is every suite of the store with its module, by module dir, lang
// and suite name.
func (s *Store) Suites(ctx context.Context) ([]SuiteOf, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT u.id, u.module_id, u.name, u.runner, u.kind, m.dir, m.lang, m.tool
		FROM suite u JOIN module m ON m.id = u.module_id ORDER BY m.dir, m.lang, u.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SuiteOf
	for rows.Next() {
		var u SuiteOf
		if err := rows.Scan(&u.ID, &u.Suite.Module, &u.Name, &u.Runner, &u.Kind, &u.Module.Dir, &u.Module.Lang, &u.Module.Tool); err != nil {
			return nil, err
		}
		u.Module.ID = u.Suite.Module
		out = append(out, u)
	}
	return out, rows.Err()
}

// SuiteRuns is a suite's complete runs, every layer, newest first.
func (s *Store) SuiteRuns(ctx context.Context, suite int64) ([]Run, error) {
	rows, err := s.r.QueryContext(ctx, runSelect+` WHERE r.complete = 1 AND r.suite_id = ? ORDER BY r.id DESC`, suite)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows, false)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RunFiles is the repo paths a run names: the files its coverage rows hit
// (a file the run never executed is no input of it, design-monorepo §13.2
// G2: with repo-wide coverage every source file has a row) and the files
// of its test rows, sorted, each once.
func (s *Store) RunFiles(ctx context.Context, runID int64) ([]string, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT f.path FROM cov c JOIN file_version v ON v.id = c.fv_id JOIN file f ON f.id = v.file_id
		WHERE c.run_id = ? AND bits_count(c.hit) > 0 UNION SELECT file FROM test WHERE run_id = ? AND file != '' ORDER BY 1`, runID, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// UnlinkSuite takes a suite's runs out of a snapshot before a call links
// its own: every run of another input hash, and the runs of the layers the
// call writes. A run stays stored (another snapshot may hold it; GC
// collects the rest).
func (tx *Tx) UnlinkSuite(snapshotID, suite int64, inputHash string, layers []Layer) error {
	args := []any{snapshotID, suite, inputHash}
	in := make([]string, len(layers))
	for i, l := range layers {
		in[i] = "?"
		args = append(args, string(l))
	}
	layerList := "''"
	if len(in) > 0 {
		layerList = strings.Join(in, ", ")
	}
	_, err := tx.exec(`DELETE FROM snapshot_run WHERE snapshot_id = ? AND run_id IN (SELECT id FROM run WHERE suite_id = ?
		AND (input_hash != ? OR layer IN (`+layerList+`)))`, args...)
	return err
}

// TestIDs is how the test keys of a snapshot's runs read (design-monorepo
// §7): a key that two suites of one project (a module dir) both ran gets
// " @<suite>" appended in each, decided when the snapshot is read, so
// parallel jobs that each stored one suite agree once merged; every other
// key reads as stored. A run without a suite is the suite DefaultSuite.
type TestIDs struct {
	shared map[string]map[string]bool // project dir -> keys run by two or more of its suites
}

// ID is how key reads in run r (a run of any layer of the snapshot).
func (ids TestIDs) ID(r Run, key string) string {
	if ids.shared[r.Module.Dir][key] {
		return TestIDWithSuite(key, r.Suite.Name)
	}
	return key
}

// TestIDWithSuite is key with the " @<suite>" a collision appends (§7).
func TestIDWithSuite(key, suite string) string { return key + " @" + suite }

// BareTestID is id without the " @<suite>" a collision appended (§7); an id
// that does not end in it reads as given.
func BareTestID(id, suite string) string { return strings.TrimSuffix(id, " @"+suite) }

// Shared is whether some key of the snapshot reads with its suite.
func (ids TestIDs) Shared() bool { return len(ids.shared) > 0 }

// SnapshotTestIDs reads the results runs of a snapshot for the keys two
// suites of one project share.
func (s *Store) SnapshotTestIDs(ctx context.Context, snapshotID int64) (TestIDs, error) {
	ids := TestIDs{shared: map[string]map[string]bool{}}
	runs, err := s.Runs(ctx, snapshotID)
	if err != nil {
		return ids, err
	}
	suites := map[string]map[string]map[string]bool{} // dir -> key -> suite names
	for _, r := range runs {
		if r.Key.Layer != Results {
			continue
		}
		keys, err := s.testKeys(ctx, r.ID)
		if err != nil {
			return ids, err
		}
		dir := suites[r.Module.Dir]
		if dir == nil {
			dir = map[string]map[string]bool{}
			suites[r.Module.Dir] = dir
		}
		for _, k := range keys {
			if dir[k] == nil {
				dir[k] = map[string]bool{}
			}
			dir[k][r.Suite.Name] = true
		}
	}
	for d, keys := range suites {
		for k, names := range keys {
			if len(names) < 2 {
				continue
			}
			if ids.shared[d] == nil {
				ids.shared[d] = map[string]bool{}
			}
			ids.shared[d][k] = true
		}
	}
	return ids, nil
}

// testKeys is a run's test keys.
func (s *Store) testKeys(ctx context.Context, runID int64) ([]string, error) {
	rows, err := s.r.QueryContext(ctx, "SELECT key FROM test WHERE run_id = ?", runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}
