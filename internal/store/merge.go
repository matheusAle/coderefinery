package store

// Copying runs between stores for `coderefinery store merge`
// (docs/design-monorepo.md §11.3): the parallel jobs of one commit each
// store their (project, suite) calls, and the merge copies each suite's
// runs into one store's head snapshot. A run the target already holds
// under the same key (the baseline every job restored from one cache) is
// linked, never copied twice. Rows are read through the source store's
// typed readers and written through a RunWriter, so the copy obeys the
// same rules as a measure: file versions and functions are found or
// created by path and blob, and unit ordinals, which are append-only per
// file version and so may differ between two stores, are remapped by the
// collector's unit id.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// UnlinkSnapshot takes every run out of a snapshot: store merge rebuilds
// the union's head from the suites it picks. The runs stay stored (GC
// collects those no snapshot holds).
func (tx *Tx) UnlinkSnapshot(snapshotID int64) error {
	_, err := tx.exec("DELETE FROM snapshot_run WHERE snapshot_id = ?", snapshotID)
	return err
}

// CopyRun links run r of src (another open store, or this one) to the
// snapshot, with r.Carried as its carried flag, and returns its id in this
// store. A complete run of the same key and suite already stored here is
// linked as it is; otherwise the run and every row it holds are copied
// (tests and their logs, coverage, method counters, footprints, targets,
// mutants and kills, renders), keeping its status, note, seconds, tool and creation
// time.
func (tx *Tx) CopyRun(src *Store, r Run, snapshotID int64) (int64, error) {
	if src == tx.s {
		return r.ID, tx.link(snapshotID, r.ID, r.Carried)
	}
	mod, err := tx.Module(r.Module.Dir, r.Module.Lang, r.Module.Tool)
	if err != nil {
		return 0, err
	}
	key := r.Key
	key.Module, key.Suite = mod.ID, 0
	if r.Suite.ID != 0 {
		u, err := tx.Suite(mod.ID, r.Suite.Name, r.Suite.Runner, r.Suite.Kind)
		if err != nil {
			return 0, err
		}
		key.Suite = u.ID
	}
	var have, haveSuite int64
	var complete bool
	err = tx.tx.QueryRowContext(tx.ctx, `SELECT id, coalesce(suite_id, 0), complete FROM run WHERE module_id = ? AND layer = ?
		AND input_hash = ? AND producer = ? AND options = ?`, key.Module, key.Layer, key.InputHash, key.Producer, key.Options).
		Scan(&have, &haveSuite, &complete)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if have != 0 && complete && haveSuite == key.Suite {
		return have, tx.link(snapshotID, have, r.Carried)
	}
	rw, err := tx.NewRun(snapshotID, key)
	if err != nil {
		return 0, err
	}
	c := &copier{tx: tx, src: src, fvs: map[int64]int64{}, funcs: map[int64]int64{}, ords: map[int64]map[int]int{}}
	if err := c.rows(rw, r.ID); err != nil {
		return 0, fmt.Errorf("store: copying run %d (%s %s %s): %w", r.ID, r.Module.Dir, r.Suite.Name, r.Key.Layer, err)
	}
	if err := rw.Finish(r.Status, r.Note, r.Seconds); err != nil {
		return 0, err
	}
	if _, err := tx.exec("UPDATE run SET tool = ?, created = ? WHERE id = ?", r.Tool, stamp(r.Created), rw.id); err != nil {
		return 0, err
	}
	return rw.id, tx.link(snapshotID, rw.id, r.Carried)
}

// link puts a run into a snapshot with the carried flag given.
func (tx *Tx) link(snapshotID, runID int64, carried bool) error {
	_, err := tx.exec(`INSERT INTO snapshot_run(snapshot_id, run_id, carried) VALUES (?, ?, ?)
		ON CONFLICT DO UPDATE SET carried = excluded.carried`, snapshotID, runID, carried)
	return err
}

// copier maps one source run's ids onto this store's.
type copier struct {
	tx    *Tx
	src   *Store
	fvs   map[int64]int64       // source file version -> here
	funcs map[int64]int64       // source func -> here
	ords  map[int64]map[int]int // source file version -> source unit ordinal -> ordinal here
}

// rows copies every row of the source run into rw.
func (c *copier) rows(rw *RunWriter, run int64) error {
	ctx := c.tx.ctx
	tests, err := c.src.Tests(ctx, run)
	if err != nil {
		return err
	}
	if err := rw.Tests(tests); err != nil {
		return err
	}
	logs, err := c.src.Logs(ctx, run)
	if err != nil {
		return err
	}
	if err := rw.Logs(logs); err != nil {
		return err
	}
	cov, err := c.src.Coverage(ctx, run)
	if err != nil {
		return err
	}
	for i := range cov {
		fv := cov[i].FileVersion
		if cov[i].FileVersion, err = c.fv(fv); err != nil {
			return err
		}
		if cov[i].Units, err = c.units(fv, cov[i].Units); err != nil {
			return err
		}
		if cov[i].Taken, err = c.units(fv, cov[i].Taken); err != nil {
			return err
		}
	}
	if err := rw.Coverage(cov); err != nil {
		return err
	}
	methods, err := c.src.Methods(ctx, run)
	if err != nil {
		return err
	}
	for i := range methods {
		if methods[i].FileVersion, err = c.fv(methods[i].FileVersion); err != nil {
			return err
		}
	}
	if err := rw.Methods(methods); err != nil {
		return err
	}
	fps, err := c.src.Footprints(ctx, run)
	if err != nil {
		return err
	}
	for i := range fps {
		fv := fps[i].FileVersion
		if fps[i].FileVersion, err = c.fv(fv); err != nil {
			return err
		}
		if fps[i].Units, err = c.units(fv, fps[i].Units); err != nil {
			return err
		}
		if fps[i].SetupUnits, err = c.units(fv, fps[i].SetupUnits); err != nil {
			return err
		}
	}
	if err := rw.Footprints(fps); err != nil {
		return err
	}
	targets, err := c.src.Targets(ctx, run)
	if err != nil {
		return err
	}
	for i := range targets {
		if targets[i].FileVersion, err = c.fv(targets[i].FileVersion); err != nil {
			return err
		}
		if targets[i].Func != 0 {
			if targets[i].Func, err = c.fn(targets[i].Func); err != nil {
				return err
			}
		}
	}
	if err := rw.Targets(targets); err != nil {
		return err
	}
	ms, err := c.src.Mutants(ctx, run)
	if err != nil {
		return err
	}
	for i := range ms {
		// carried_from keeps the source's id: it is read only as "carried"
		if ms[i].Func, err = c.fn(ms[i].Func); err != nil {
			return err
		}
	}
	if err := rw.Mutants(ms); err != nil {
		return err
	}
	renders, err := c.src.Renders(ctx, run)
	if err != nil {
		return err
	}
	return rw.Renders(renders)
}

// fv is the file version here of a source one, created from its path,
// blob and line count.
func (c *copier) fv(id int64) (int64, error) {
	if to, ok := c.fvs[id]; ok {
		return to, nil
	}
	var path, blob string
	var lines int
	if err := c.src.r.QueryRowContext(c.tx.ctx, `SELECT f.path, v.blob, v.lines FROM file_version v JOIN file f ON f.id = v.file_id
		WHERE v.id = ?`, id).Scan(&path, &blob, &lines); err != nil {
		return 0, fmt.Errorf("file version %d: %w", id, err)
	}
	to, err := c.tx.FileVersion(path, blob, lines)
	if err == nil {
		c.fvs[id] = to
	}
	return to, err
}

// units is a source unit bitset of a file version as this store's
// ordinals: the source's units are registered here by their collector id
// (Tx.Units keeps a known uid's ordinal and appends new ones).
func (c *copier) units(fv int64, b Bits) (Bits, error) {
	if len(b) == 0 {
		return b, nil
	}
	ords, ok := c.ords[fv]
	if !ok {
		units, err := c.src.Units(c.tx.ctx, fv)
		if err != nil {
			return nil, err
		}
		to, err := c.fv(fv)
		if err != nil {
			return nil, err
		}
		here, err := c.tx.Units(to, units)
		if err != nil {
			return nil, err
		}
		ords = make(map[int]int, len(units))
		for _, u := range units {
			ords[u.Ord] = here[u.UID]
		}
		c.ords[fv] = ords
	}
	var out Bits
	for _, k := range b.Ints() {
		to, ok := ords[k]
		if !ok {
			return nil, fmt.Errorf("file version %d: unit ordinal %d is not stored", fv, k)
		}
		out.Set(to)
	}
	return out, nil
}

// fn is the function here of a source one: its file version's functions
// are stored here (an existing row is kept) and matched by namespace,
// name and start line, the function's key.
func (c *copier) fn(id int64) (int64, error) {
	if to, ok := c.funcs[id]; ok {
		return to, nil
	}
	var fv int64
	if err := c.src.r.QueryRowContext(c.tx.ctx, "SELECT fv_id FROM func WHERE id = ?", id).Scan(&fv); err != nil {
		return 0, fmt.Errorf("function %d: %w", id, err)
	}
	fs, err := c.src.Funcs(c.tx.ctx, fv)
	if err != nil {
		return 0, err
	}
	to, err := c.fv(fv)
	if err != nil {
		return 0, err
	}
	from := make([]int64, len(fs))
	for i := range fs {
		from[i], fs[i].FileVersion = fs[i].ID, to
	}
	if err := c.tx.Funcs(fs); err != nil {
		return 0, err
	}
	for i := range fs {
		c.funcs[from[i]] = fs[i].ID
	}
	if to, ok := c.funcs[id]; ok {
		return to, nil
	}
	return 0, fmt.Errorf("function %d is not among its file version's", id)
}

// HeadSnapshot is the newest snapshot of the store (ok = false when it
// has none): what a CI job's store measured last.
func (s *Store) HeadSnapshot(ctx context.Context) (Snapshot, bool, error) {
	snaps, err := s.Snapshots(ctx)
	if err != nil || len(snaps) == 0 {
		return Snapshot{}, false, err
	}
	return snaps[0], true, nil
}
