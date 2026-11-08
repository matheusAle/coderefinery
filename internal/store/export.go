package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Reads and copies for `coderefinery export` (docs/design-cli.md §2.6).

// SnapshotByID is the snapshot with id (ok = false when none).
func (s *Store) SnapshotByID(ctx context.Context, id int64) (Snapshot, bool, error) {
	snap, err := scanSnapshot(s.r.QueryRowContext(ctx, snapshotSelect+" WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, false, nil
	}
	return snap, err == nil, err
}

// FilePaths maps file version ids to their paths (ids not stored are left
// out): what layers that name a file version only by id (targets, JaCoCo
// methods) print.
func (s *Store) FilePaths(ctx context.Context, fileVersions []int64) (map[int64]string, error) {
	out := map[int64]string{}
	for _, id := range fileVersions {
		if _, ok := out[id]; ok {
			continue
		}
		var path string
		err := s.r.QueryRowContext(ctx, `SELECT f.path FROM file_version v JOIN file f ON f.id = v.file_id WHERE v.id = ?`, id).Scan(&path)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out[id] = path
	}
	return out, nil
}

// VacuumInto writes a compacted copy of the whole store to path (VACUUM
// INTO: one consistent read of the last committed state). path must not
// exist or be an empty file. It goes through the writer connection
// because the read pool is query_only, which refuses VACUUM INTO, but it
// only reads the store: WAL lets it run beside another process's measure.
func (s *Store) VacuumInto(ctx context.Context, path string) error {
	_, err := s.w.ExecContext(ctx, "VACUUM INTO ?", path)
	return err
}

// BundleSnapshot writes a single-snapshot store to path: a VacuumInto copy
// from which every other snapshot, the runs and file versions only they
// reached, and the history and decision index (text-first: the project's
// JSONL files are the truth) are deleted, then vacuumed again. The bundle
// is a valid store of SchemaVersion that Open reads as is (diff
// --base-bundle opens it as the base; diff also keeps the base it
// measured in a checkout this way).
func (s *Store) BundleSnapshot(ctx context.Context, snapshotID int64, path string) error {
	if _, ok, err := s.SnapshotByID(ctx, snapshotID); err != nil {
		return err
	} else if !ok {
		return fmt.Errorf("store: no snapshot %d", snapshotID)
	}
	if err := s.VacuumInto(ctx, path); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	queries := append([]string{
		"DELETE FROM snapshot WHERE id <> ?",
		"DELETE FROM history",
		"DELETE FROM decision",
		"DELETE FROM text_import",
	}, pruneQueries...)
	for i, q := range queries {
		var args []any
		if i == 0 {
			args = []any{snapshotID}
		}
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return fmt.Errorf("bundle: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, "VACUUM")
	return err
}
