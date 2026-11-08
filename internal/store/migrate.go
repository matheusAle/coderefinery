package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Migrations are embedded SQL scripts migrations/NNN_name.sql. Script N
// takes a store from schema N-1 to N; 001 creates schema 1 from nothing.
// Each runs in one transaction that also sets PRAGMA user_version = N, so
// a store is always at a whole version. Never edit a released script: add
// the next one and bump SchemaVersion.
//
//go:embed migrations/*.sql
var migrationFS embed.FS

// errMigration marks a migration script that failed on the store's data.
var errMigration = errors.New("migration failed")

type migration struct {
	version int
	name    string
	sql     string
}

func embedded() ([]migration, error) { return loadMigrations(migrationFS, "migrations") }

// loadMigrations reads NNN_name.sql files, which must number 1..N with no gap.
func loadMigrations(fsys fs.FS, dir string) ([]migration, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	var out []migration
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".sql") {
			continue
		}
		num, _, ok := strings.Cut(name, "_")
		v, err := strconv.Atoi(num)
		if !ok || err != nil || v < 1 {
			return nil, fmt.Errorf("migration %s: want NNN_name.sql", name)
		}
		body, err := fs.ReadFile(fsys, path.Join(dir, name))
		if err != nil {
			return nil, err
		}
		out = append(out, migration{version: v, name: name, sql: string(body)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	for i, m := range out {
		if m.version != i+1 {
			return nil, fmt.Errorf("migration %s: expected version %d", m.name, i+1)
		}
	}
	return out, nil
}

// migrate brings db to the last version of list. A fresh store first gets
// auto_vacuum=INCREMENTAL (only possible before the first table exists).
func migrate(ctx context.Context, db *sql.DB, list []migration, tool string, now time.Time) error {
	var current int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
		return err
	}
	target := len(list)
	if current > target {
		return fmt.Errorf("%w (schema %d, this build reads %d)", ErrNewerSchema, current, target)
	}
	if current == 0 {
		// The WAL switch already wrote page 1, so the new mode only takes
		// effect through a VACUUM (instant on an empty file).
		if _, err := db.ExecContext(ctx, "PRAGMA auto_vacuum = INCREMENTAL"); err != nil {
			return err
		}
		if _, err := db.ExecContext(ctx, "VACUUM"); err != nil {
			return err
		}
	}
	for _, m := range list[current:] {
		if err := applyMigration(ctx, db, m, tool, now); err != nil {
			return fmt.Errorf("store migration %s: %w", m.name, err)
		}
	}
	return nil
}

func applyMigration(ctx context.Context, db *sql.DB, m migration, tool string, now time.Time) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, m.sql); err != nil {
		return fmt.Errorf("%w: %w", errMigration, err)
	}
	key := "migrated_by"
	if m.version == 1 {
		key = "created_by"
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES (?, ?), ('schema', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, tool+" "+stamp(now), strconv.Itoa(m.version)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "PRAGMA user_version = "+strconv.Itoa(m.version)); err != nil {
		return err
	}
	return tx.Commit()
}
