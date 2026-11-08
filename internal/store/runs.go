package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Snapshot is everything measured for one state of the code (§3.3).
type Snapshot struct {
	ID       int64
	Commit   string // HEAD sha; "" outside git
	Tree     string // sha256 over sorted (path, blob sha) of the working tree
	Dirty    bool   // the tree differs from the commit
	Tool     string // coderefinery version that created it
	Created  time.Time
	Complete bool // measure finished; readers prefer complete snapshots
}

// Layer is one kind of measured data; a run measures one layer of one module.
type Layer string

// Layers (§2.2): results and coverage are level 0, footprints level 1,
// mutants level 2, renders the React profile.
const (
	Results    Layer = "results"
	Coverage   Layer = "coverage"
	Footprints Layer = "footprints"
	Mutants    Layer = "mutants"
	Renders    Layer = "renders"
)

// Module is one measured project: a directory and a language.
type Module struct {
	ID   int64
	Dir  string // relative to the root, "." at the root
	Lang string // python, go, typescript, java, rust, clojure ...
	Tool string // the runner (pytest, go, vitest ...)
}

// RunKey identifies a reusable run (§3.3): the same key means the same
// inputs, so measure carries the stored run instead of re-running.
type RunKey struct {
	Module    int64
	Layer     Layer
	InputHash string // sha256 over the module's inputs and toolchain line
	Producer  int    // per-layer collector version, bumped when semantics change
	Options   string // canonical JSON of the options that change values ("{}" when none); see CanonicalJSON
}

// RunStatus is how a run ended.
type RunStatus string

// Run statuses: ok, tests failed (data stored), or could not measure
// (exit 2; Note says why, data may be partial or empty).
const (
	RunOK     RunStatus = "ok"
	RunFailed RunStatus = "failed"
	RunError  RunStatus = "error"
)

// Run is one complete stored run.
type Run struct {
	ID      int64
	Key     RunKey
	Module  Module
	Tool    string // coderefinery version that measured it (recorded, not a key)
	Status  RunStatus
	Note    string // one line: how a collector degraded, or why it could not measure
	Seconds float64
	Created time.Time
	Carried bool // set by Runs: linked to the snapshot from an earlier one
}

// CanonicalJSON encodes v with sorted object keys and no spaces, the form
// RunKey.Options must take so equal options compare equal. nil is "{}".
func CanonicalJSON(v any) (string, error) {
	if v == nil {
		return "{}", nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return "", err
	}
	raw, err = json.Marshal(generic)
	return string(raw), err
}

// Snapshot finds or creates the snapshot of (commit, tree): the same tree
// always maps to the same snapshot.
func (tx *Tx) Snapshot(commit, tree string, dirty bool) (Snapshot, error) {
	if tree == "" {
		return Snapshot{}, errors.New("store: snapshot needs a tree hash")
	}
	_, err := tx.exec(`INSERT INTO snapshot(commit_sha, tree_hash, dirty, tool, created) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(commit_sha, tree_hash) DO NOTHING`, commit, tree, dirty, tx.s.tool, tx.s.stamp())
	if err != nil {
		return Snapshot{}, err
	}
	return scanSnapshot(tx.tx.QueryRowContext(tx.ctx, snapshotSelect+" WHERE commit_sha = ? AND tree_hash = ?", commit, tree))
}

// CompleteSnapshot marks a snapshot complete: measure ended. The first
// completion in a store also runs ANALYZE so the planner has statistics.
func (tx *Tx) CompleteSnapshot(id int64) error {
	res, err := tx.exec("UPDATE snapshot SET complete = 1 WHERE id = ?", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("store: no snapshot %d", id)
	}
	var analyzed int
	if err := tx.tx.QueryRowContext(tx.ctx, "SELECT count(*) FROM sqlite_master WHERE name = 'sqlite_stat1'").Scan(&analyzed); err != nil {
		return err
	}
	if analyzed == 0 {
		_, err = tx.exec("ANALYZE")
	}
	return err
}

// Module finds or creates the module (dir, lang), updating its tool.
func (tx *Tx) Module(dir, lang, tool string) (Module, error) {
	id, err := tx.id(`INSERT INTO module(dir, lang, tool) VALUES (?, ?, ?)
		ON CONFLICT(dir, lang) DO UPDATE SET tool = excluded.tool RETURNING id`, dir, lang, tool)
	return Module{ID: id, Dir: dir, Lang: lang, Tool: tool}, err
}

// FindModule is the module (dir, lang) (ok = false when none was stored).
func (s *Store) FindModule(ctx context.Context, dir, lang string) (Module, bool, error) {
	m := Module{Dir: dir, Lang: lang}
	err := s.r.QueryRowContext(ctx, "SELECT id, tool FROM module WHERE dir = ? AND lang = ?", dir, lang).Scan(&m.ID, &m.Tool)
	if errors.Is(err, sql.ErrNoRows) {
		return Module{}, false, nil
	}
	return m, err == nil, err
}

// NewRun starts a run of key, linked to the snapshot, and returns its
// writer. The run stays invisible to readers (complete = 0) until Finish,
// and Update rolls everything back when a started run is not finished.
// A stored run with the same key (measure --fresh) is replaced: snapshots
// that referenced it are re-pointed to the new run, its data is deleted.
func (tx *Tx) NewRun(snapshotID int64, key RunKey) (*RunWriter, error) {
	if key.Options == "" {
		key.Options = "{}"
	}
	var old int64
	err := tx.tx.QueryRowContext(tx.ctx, `SELECT id FROM run WHERE module_id = ? AND layer = ? AND input_hash = ?
		AND producer = ? AND options = ?`, key.Module, key.Layer, key.InputHash, key.Producer, key.Options).Scan(&old)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var refs []int64
	if old != 0 {
		if refs, err = tx.ints("SELECT snapshot_id FROM snapshot_run WHERE run_id = ?", old); err != nil {
			return nil, err
		}
		if _, err := tx.exec("DELETE FROM run WHERE id = ?", old); err != nil {
			return nil, err
		}
	}
	id, err := tx.id(`INSERT INTO run(module_id, layer, input_hash, producer, options, tool, created)
		VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING id`, key.Module, key.Layer, key.InputHash, key.Producer, key.Options, tx.s.tool, tx.s.stamp())
	if err != nil {
		return nil, err
	}
	for _, snap := range append(refs, snapshotID) {
		if _, err := tx.exec(`INSERT INTO snapshot_run(snapshot_id, run_id, carried) VALUES (?, ?, ?)
			ON CONFLICT DO NOTHING`, snap, id, snap != snapshotID); err != nil {
			return nil, err
		}
	}
	rw := &RunWriter{tx: tx, id: id, key: key, tests: map[string]int64{}}
	tx.runs = append(tx.runs, rw)
	return rw, nil
}

// CarryRun links an existing complete run to a snapshot (carried = 1):
// reuse costs one row, no data is copied.
func (tx *Tx) CarryRun(snapshotID, runID int64) error {
	_, err := tx.exec(`INSERT INTO snapshot_run(snapshot_id, run_id, carried)
		SELECT ?, id, 1 FROM run WHERE id = ? AND complete = 1
		ON CONFLICT DO NOTHING`, snapshotID, runID)
	return err
}

func (tx *Tx) ints(q string, args ...any) ([]int64, error) {
	rows, err := tx.tx.QueryContext(tx.ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// RunWriter writes one run's data inside its transaction.
type RunWriter struct {
	tx       *Tx
	id       int64
	key      RunKey
	tests    map[string]int64 // test key -> row id, for footprints and targets
	finished bool
}

// ID is the run's row id.
func (w *RunWriter) ID() int64 { return w.id }

// Finish records how the run ended and makes it visible (complete = 1).
// Call it last, after every layer row is written.
func (w *RunWriter) Finish(status RunStatus, note string, seconds float64) error {
	if w.finished {
		return fmt.Errorf("store: run %d finished twice", w.id)
	}
	if _, err := w.tx.exec("UPDATE run SET status = ?, note = ?, seconds = ?, complete = 1 WHERE id = ?",
		status, note, seconds, w.id); err != nil {
		return err
	}
	w.finished = true
	return nil
}

// FindRun is the complete run of key, for reuse (ok = false when none).
func (s *Store) FindRun(ctx context.Context, key RunKey) (Run, bool, error) {
	if key.Options == "" {
		key.Options = "{}"
	}
	r, err := scanRun(s.r.QueryRowContext(ctx, runSelect+` WHERE r.complete = 1 AND r.module_id = ? AND r.layer = ?
		AND r.input_hash = ? AND r.producer = ? AND r.options = ?`, key.Module, key.Layer, key.InputHash, key.Producer, key.Options), false)
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, false, nil
	}
	return r, err == nil, err
}

// LatestRun is the newest complete run of a module's layer, whatever its
// input hash, producer or options (ok = false when none): the previous
// mutants run a differential run compares function digests with.
func (s *Store) LatestRun(ctx context.Context, module int64, layer Layer) (Run, bool, error) {
	r, err := scanRun(s.r.QueryRowContext(ctx, runSelect+` WHERE r.complete = 1 AND r.module_id = ? AND r.layer = ?
		ORDER BY r.id DESC LIMIT 1`, module, layer), false)
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, false, nil
	}
	return r, err == nil, err
}

// Runs is the complete runs of a snapshot, by module dir, lang and layer.
func (s *Store) Runs(ctx context.Context, snapshotID int64) ([]Run, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT r.id, r.module_id, r.layer, r.input_hash, r.producer, r.options, r.tool, r.status,
		r.note, r.seconds, r.created, m.dir, m.lang, m.tool, sr.carried
		FROM snapshot_run sr JOIN run r ON r.id = sr.run_id JOIN module m ON m.id = r.module_id
		WHERE sr.snapshot_id = ? AND r.complete = 1 ORDER BY m.dir, m.lang, r.layer`, snapshotID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows, true)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

const runSelect = `SELECT r.id, r.module_id, r.layer, r.input_hash, r.producer, r.options, r.tool, r.status,
	r.note, r.seconds, r.created, m.dir, m.lang, m.tool FROM run r JOIN module m ON m.id = r.module_id`

type scanner interface{ Scan(dest ...any) error }

func scanRun(row scanner, withCarried bool) (Run, error) {
	var r Run
	var created string
	dest := []any{&r.ID, &r.Key.Module, &r.Key.Layer, &r.Key.InputHash, &r.Key.Producer, &r.Key.Options, &r.Tool, &r.Status,
		&r.Note, &r.Seconds, &created, &r.Module.Dir, &r.Module.Lang, &r.Module.Tool}
	if withCarried {
		dest = append(dest, &r.Carried)
	}
	if err := row.Scan(dest...); err != nil {
		return Run{}, err
	}
	r.Module.ID = r.Key.Module
	r.Created, _ = time.Parse(time.RFC3339, created)
	return r, nil
}

const snapshotSelect = "SELECT id, commit_sha, tree_hash, dirty, tool, created, complete FROM snapshot"

func scanSnapshot(row scanner) (Snapshot, error) {
	var s Snapshot
	var created string
	if err := row.Scan(&s.ID, &s.Commit, &s.Tree, &s.Dirty, &s.Tool, &created, &s.Complete); err != nil {
		return Snapshot{}, err
	}
	s.Created, _ = time.Parse(time.RFC3339, created)
	return s, nil
}

// FindSnapshot is the snapshot of (commit, tree) (ok = false when none).
func (s *Store) FindSnapshot(ctx context.Context, commit, tree string) (Snapshot, bool, error) {
	snap, err := scanSnapshot(s.r.QueryRowContext(ctx, snapshotSelect+" WHERE commit_sha = ? AND tree_hash = ?", commit, tree))
	if errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, false, nil
	}
	return snap, err == nil, err
}

// Snapshots is every snapshot, newest first.
func (s *Store) Snapshots(ctx context.Context) ([]Snapshot, error) {
	rows, err := s.r.QueryContext(ctx, snapshotSelect+" ORDER BY created DESC, id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Snapshot
	for rows.Next() {
		snap, err := scanSnapshot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, snap)
	}
	return out, rows.Err()
}
