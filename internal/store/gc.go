package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// GCOptions bound the store's size (§3.5; config store.keep, store.max-mb).
type GCOptions struct {
	Keep     int     // snapshots kept, newest first; <= 0 means 20
	Protect  []int64 // snapshot ids kept regardless (the current base)
	MaxBytes int64   // VACUUM when the database is larger; 0 = never
}

// GCReport is what GC removed.
type GCReport struct {
	Snapshots    int   // snapshots dropped
	Runs         int   // runs no snapshot referenced any more
	FileVersions int   // file versions no run referenced any more
	Incremental  bool  // PRAGMA incremental_vacuum ran (freelist > 25 %)
	Vacuumed     bool  // VACUUM ran (size over MaxBytes)
	Bytes        int64 // database size after GC (page_count × page_size)
}

// GC drops snapshots beyond Keep (newest and protected kept), then every
// run no snapshot references, then file versions (with their functions and
// units) nothing references, then search entries for keys no row holds.
// It returns pages to the file system with incremental_vacuum when the
// freelist passes 25 %, and VACUUMs when the store is over MaxBytes. GC
// deletes rows only; it never touches a file. Call it after measure.
func (s *Store) GC(ctx context.Context, opt GCOptions) (GCReport, error) {
	if opt.Keep <= 0 {
		opt.Keep = 20
	}
	var rep GCReport
	err := s.Update(ctx, func(tx *Tx) error {
		ids, err := tx.ints("SELECT id FROM snapshot ORDER BY created DESC, id DESC")
		if err != nil {
			return err
		}
		protect := map[int64]bool{}
		for _, id := range opt.Protect {
			protect[id] = true
		}
		for i, id := range ids {
			if i < opt.Keep || protect[id] {
				continue
			}
			if _, err := tx.exec("DELETE FROM snapshot WHERE id = ?", id); err != nil {
				return err
			}
			rep.Snapshots++
		}
		counts := []*int{&rep.Runs, &rep.FileVersions}
		for i, q := range pruneQueries {
			res, err := tx.exec(q)
			if err != nil {
				return err
			}
			if i < len(counts) {
				n, _ := res.RowsAffected()
				*counts[i] = int(n)
			}
		}
		return nil
	})
	if err != nil {
		return rep, err
	}
	var free, pages int64
	if err := s.w.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&free); err != nil {
		return rep, err
	}
	if err := s.w.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pages); err != nil {
		return rep, err
	}
	if pages > 0 && free*4 > pages {
		if _, err := s.w.ExecContext(ctx, "PRAGMA incremental_vacuum"); err != nil {
			return rep, err
		}
		rep.Incremental = true
	}
	if err := s.w.QueryRowContext(ctx, "SELECT page_count * page_size FROM pragma_page_count(), pragma_page_size()").Scan(&rep.Bytes); err != nil {
		return rep, err
	}
	if opt.MaxBytes > 0 && rep.Bytes > opt.MaxBytes {
		if _, err := s.w.ExecContext(ctx, "VACUUM"); err != nil {
			return rep, err
		}
		rep.Vacuumed = true
		if err := s.w.QueryRowContext(ctx, "SELECT page_count * page_size FROM pragma_page_count(), pragma_page_size()").Scan(&rep.Bytes); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

// WorkDir names a scratch directory under .coderefinery/work/. Only the
// values below exist (the field is unexported), so ClearWork can never be
// handed a path built from config or input.
type WorkDir struct{ rel string }

// Scratch directories (§3.2, §3.7).
var (
	Work    = WorkDir{WorkDirName}              // everything: collector files, raw reports
	Workers = WorkDir{WorkDirName + "/workers"} // mutation workers, removed when a run ends
	Raw     = WorkDir{WorkDirName + "/raw"}     // --keep-raw tool reports
	// Base is diff's temporary checkout of the base commit (a git
	// worktree, removed when the diff ends); BaseStore the single-snapshot
	// store of the base it compares with (a --base-bundle, or what the
	// checkout measured), kept for the next diff of the same base.
	Base      = WorkDir{WorkDirName + "/base"}
	BaseStore = WorkDir{WorkDirName + "/basestore"}
)

// Path is the scratch directory of the project at root.
func (d WorkDir) Path(root string) string {
	return filepath.Join(Dir(filepath.Clean(root)), filepath.FromSlash(d.rel))
}

// ClearWork removes one scratch directory of the project at root and
// everything in it; a missing directory is not an error. The path is
// <root>/.coderefinery/ joined with the WorkDir's constant relative name,
// never with anything a caller or a config supplies, and it is checked
// before os.RemoveAll: root must be absolute, the result must lie strictly
// inside <root>/.coderefinery, and neither .coderefinery nor any directory
// on the way may be a symlink (a link could point the removal outside the
// project).
func ClearWork(root string, d WorkDir) error {
	if d.rel == "" {
		return errors.New("store: ClearWork needs store.Work, store.Workers, store.Raw, store.Base or store.BaseStore")
	}
	if !filepath.IsAbs(root) {
		return fmt.Errorf("store: ClearWork root %q is not absolute", root)
	}
	base := Dir(filepath.Clean(root))
	target := filepath.Join(base, filepath.FromSlash(d.rel))
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("store: %s is not inside %s", target, base)
	}
	dir := base
	for _, part := range append([]string{""}, strings.Split(rel, string(filepath.Separator))...) {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("store: refusing to clear %s: %s is a symlink", target, dir)
		}
	}
	return os.RemoveAll(target)
}

// pruneQueries delete, in order, what no snapshot reaches any more: runs no
// snapshot references, file versions nothing references (cascading their
// functions and units), files without versions, suites and modules without
// runs, and
// search entries for keys no row holds. GC and BundleSnapshot run them
// after dropping snapshots; GC reports the first two counts.
var pruneQueries = []string{
	"DELETE FROM run WHERE NOT EXISTS (SELECT 1 FROM snapshot_run WHERE run_id = run.id)",
	`DELETE FROM file_version WHERE
		NOT EXISTS (SELECT 1 FROM cov WHERE fv_id = file_version.id) AND
		NOT EXISTS (SELECT 1 FROM cov_method WHERE fv_id = file_version.id) AND
		NOT EXISTS (SELECT 1 FROM footprint WHERE fv_id = file_version.id) AND
		NOT EXISTS (SELECT 1 FROM target WHERE fv_id = file_version.id) AND
		NOT EXISTS (SELECT 1 FROM mutant m JOIN func f ON f.id = m.func_id WHERE f.fv_id = file_version.id) AND
		NOT EXISTS (SELECT 1 FROM target t JOIN func f ON f.id = t.func_id WHERE f.fv_id = file_version.id)`,
	"DELETE FROM file WHERE NOT EXISTS (SELECT 1 FROM file_version WHERE file_id = file.id)",
	"DELETE FROM suite WHERE NOT EXISTS (SELECT 1 FROM run WHERE suite_id = suite.id)",
	"DELETE FROM module WHERE NOT EXISTS (SELECT 1 FROM run WHERE module_id = module.id)",
	`DELETE FROM search_doc WHERE
		(kind = 'test' AND NOT EXISTS (SELECT 1 FROM test WHERE test.key = search_doc.key)) OR
		(kind = 'finding' AND NOT EXISTS (SELECT 1 FROM finding WHERE finding.key = search_doc.key)) OR
		(kind = 'decision' AND NOT EXISTS (SELECT 1 FROM decision WHERE decision.key = search_doc.key))`,
}
