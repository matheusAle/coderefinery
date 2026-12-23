// Package store is coderefinery's one store (docs/design-cli.md §3): a
// SQLite database in <root>/.coderefinery/coderefinery.db that measure
// writes and assay, refine, diff and export read, plus the text history and
// decision files it indexes. The database is a cache: deleting it loses only
// measured data; history and decisions re-import from their JSONL files.
//
// This is the only package that may import database/sql and
// modernc.org/sqlite (imports_test.go enforces it); every other package
// talks to the store through the typed API here. Schema and layout:
// README.md in this directory.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	sqlite "modernc.org/sqlite"
)

// Layout under <root>/.coderefinery/ (docs/design-cli.md §3.2). Every path
// the store reads, writes or removes is built from these constants.
const (
	DirName       = ".coderefinery"   // the folder coderefinery owns
	DBName        = "coderefinery.db" // the store (+ -wal, -shm)
	ConfigName    = "config.json"     // committed config (internal/config, Phase 1)
	HistoryDir    = "history"         // <YYYY-MM>.jsonl, append-only
	DecisionsDir  = "decisions"       // decisions.jsonl, append-only
	DecisionsFile = "decisions.jsonl"
	WorkDirName   = "work" // scratch: collector files, raw reports, workers
)

// SchemaVersion is the schema this build creates and reads
// (PRAGMA user_version). Older stores are migrated, newer ones refused.
const SchemaVersion = 10

// ErrNewerSchema is returned by Open for a store a newer coderefinery built.
var ErrNewerSchema = errors.New("store built by a newer coderefinery")

// Dir is <root>/.coderefinery.
func Dir(root string) string { return filepath.Join(root, DirName) }

// DBPath is <root>/.coderefinery/coderefinery.db.
func DBPath(root string) string { return filepath.Join(root, DirName, DBName) }

// PathFor is the store file Open uses for root and Options.Path: path,
// else DBPath(root).
func PathFor(root, path string) string {
	if path != "" {
		return path
	}
	return DBPath(root)
}

// Options configure Open.
type Options struct {
	// Tool is the coderefinery version recorded on snapshots, runs and in
	// meta (e.g. "v0.2.0"); "dev" when empty.
	Tool string
	// Now is the clock (tests pin it); time.Now when nil.
	Now func() time.Time
	// Path is the database file (design-cli §3.2: --store,
	// $CODEREFINERY_STORE or store.path, resolved by the CLI); DBPath(root)
	// when "". History, decisions and work files stay under the root.
	Path string
}

// Store is an open store. It is safe for concurrent use: writes are
// serialised on one connection, reads use a separate read-only pool, so a
// reader never waits for a measure in progress (WAL).
type Store struct {
	root    string
	path    string
	tool    string
	now     func() time.Time
	w       *sql.DB // single connection, BEGIN IMMEDIATE
	r       *sql.DB // read-only pool
	rebuilt string
	opened  ImportReport
	wrote   atomic.Bool // an Update committed: Close runs PRAGMA optimize
}

// Open opens (creating when absent) the store of the project at root (the
// file at opt.Path when set, <root>/.coderefinery/coderefinery.db otherwise),
// migrates it to SchemaVersion and imports the history and decision files
// that changed since the last open. A store that cannot be opened or
// migrated is a broken cache: it is renamed to coderefinery.db.broken-<ts>
// (Store.Rebuilt) and rebuilt empty. A store with a newer schema is
// refused with ErrNewerSchema. Rebuilt and Opened report what Open did.
func Open(ctx context.Context, root string, opt Options) (*Store, error) {
	return open(ctx, root, opt, embedded)
}

func open(ctx context.Context, root string, opt Options, migs func() ([]migration, error)) (*Store, error) {
	registerFuncs()
	if opt.Tool == "" {
		opt.Tool = "dev"
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	path, err := filepath.Abs(PathFor(abs, opt.Path))
	if err != nil {
		return nil, err
	}
	for _, dir := range []string{Dir(abs), filepath.Dir(path)} {
		if err := os.MkdirAll(dir, 0o777); err != nil {
			return nil, err
		}
	}
	list, err := migs()
	if err != nil {
		return nil, err
	}
	s := &Store{root: abs, path: path, tool: opt.Tool, now: opt.Now}
	err = s.openWriter(ctx, list)
	if isBroken(err) {
		if s.w != nil {
			s.w.Close()
		}
		moved, mvErr := moveBroken(s.path, s.now())
		if mvErr != nil {
			return nil, fmt.Errorf("%v; moving the broken store: %v", err, mvErr)
		}
		s.rebuilt = moved
		err = s.openWriter(ctx, list)
	}
	if err != nil {
		if s.w != nil {
			s.w.Close()
		}
		return nil, err
	}
	s.r, err = sql.Open("sqlite", dsn(s.path, false))
	if err == nil {
		s.r.SetMaxOpenConns(8)
		err = s.r.PingContext(ctx)
	}
	if err == nil {
		s.opened, err = s.ImportText(ctx)
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// dsn is the connection string: WAL, foreign keys, a 5 s busy timeout;
// the writer begins every transaction IMMEDIATE, readers are query-only.
func dsn(path string, writer bool) string {
	q := "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
	if writer {
		q += "&_pragma=journal_mode(WAL)&_txlock=immediate"
	} else {
		q += "&_pragma=query_only(1)"
	}
	return "file:" + path + "?" + q
}

func (s *Store) openWriter(ctx context.Context, list []migration) error {
	var err error
	s.w, err = sql.Open("sqlite", dsn(s.path, true))
	if err != nil {
		return err
	}
	s.w.SetMaxOpenConns(1)
	if err := s.w.PingContext(ctx); err != nil {
		return err
	}
	return migrate(ctx, s.w, list, s.tool, s.now())
}

// SQLite primary result codes that mean the file itself is unusable.
const (
	sqliteCorrupt = 11
	sqliteNotADB  = 26
)

// isBroken reports whether err means the store file is a broken cache to
// move aside and rebuild: not a database, corrupt, or a migration script
// that failed on its data. Busy, locked, I/O, permission and context
// errors are not: renaming a store another process is using would lose it.
func isBroken(err error) bool {
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() & 0xff {
		case sqliteCorrupt, sqliteNotADB:
			return true
		}
		return errors.Is(err, errMigration) && se.Code()&0xff != 5 && se.Code()&0xff != 6 // SQLITE_BUSY, SQLITE_LOCKED
	}
	return errors.Is(err, errMigration)
}

// moveBroken renames the store and its WAL files to <name>.broken-<ts>.
func moveBroken(path string, now time.Time) (string, error) {
	moved := path + ".broken-" + now.UTC().Format("20060102T150405Z")
	if err := os.Rename(path, moved); err != nil && !os.IsNotExist(err) {
		return "", err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Rename(path+suffix, moved+suffix); err != nil && !os.IsNotExist(err) {
			return "", err
		}
	}
	return moved, nil
}

// Close closes the store. A store that wrote runs PRAGMA optimize first;
// a read-only one does not, since optimize may need the write lock and a
// reader (assay) must never wait for a writer (measure).
func (s *Store) Close() error {
	var errs []error
	if s.w != nil {
		if s.wrote.Load() {
			_, err := s.w.Exec("PRAGMA optimize")
			errs = append(errs, err)
		}
		errs = append(errs, s.w.Close())
		s.w = nil
	}
	if s.r != nil {
		errs = append(errs, s.r.Close())
		s.r = nil
	}
	return errors.Join(errs...)
}

// Rebuilt is where Open moved a broken store before rebuilding it ("" when
// it did not); the CLI prints it once on stderr.
func (s *Store) Rebuilt() string { return s.rebuilt }

// Opened is what Open imported from the history and decision files.
func (s *Store) Opened() ImportReport { return s.opened }

// Root is the project root the store belongs to.
func (s *Store) Root() string { return s.root }

// Path is the database file.
func (s *Store) Path() string { return s.path }

// Versions is what `coderefinery version` prints about the store.
type Versions struct {
	SQLite string // sqlite_version()
	Schema int    // PRAGMA user_version of this store
}

// Versions reads the SQLite library and schema versions.
func (s *Store) Versions(ctx context.Context) (Versions, error) {
	var v Versions
	err := s.r.QueryRowContext(ctx, "SELECT sqlite_version()").Scan(&v.SQLite)
	if err == nil {
		err = s.r.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v.Schema)
	}
	return v, err
}

func (s *Store) stamp() string { return stamp(s.now()) }

// stamp is the one time format of the store and its text files: RFC 3339,
// UTC, whole seconds, so text order is time order.
func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// Update runs fn in one write transaction (BEGIN IMMEDIATE). It commits
// when fn returns nil and every run fn started is finished; otherwise (an
// error, a panic, an unfinished run) nothing fn wrote is kept. Writes are
// serialised: a second Update waits for the first.
func (s *Store) Update(ctx context.Context, fn func(tx *Tx) error) (err error) {
	sqlTx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	tx := &Tx{s: s, ctx: ctx, tx: sqlTx, fvs: map[fvKey]int64{}, stmts: map[string]*sql.Stmt{}}
	done := false
	defer func() {
		if !done {
			sqlTx.Rollback()
		}
	}()
	if err := fn(tx); err != nil {
		return err
	}
	for _, rw := range tx.runs {
		if !rw.finished {
			return fmt.Errorf("store: run %d (%s) not finished; nothing written", rw.id, rw.key.Layer)
		}
	}
	done = true
	if err := sqlTx.Commit(); err != nil {
		return err
	}
	s.wrote.Store(true)
	return nil
}

// Tx is one write transaction; only valid inside Update's fn.
type Tx struct {
	s     *Store
	ctx   context.Context
	tx    *sql.Tx
	fvs   map[fvKey]int64
	runs  []*RunWriter
	stmts map[string]*sql.Stmt // prepared once per transaction for row-per-call inserts
}

type fvKey struct{ path, blob string }

func (tx *Tx) exec(q string, args ...any) (sql.Result, error) {
	return tx.tx.ExecContext(tx.ctx, q, args...)
}

func (tx *Tx) id(q string, args ...any) (int64, error) {
	var id int64
	err := tx.tx.QueryRowContext(tx.ctx, q, args...).Scan(&id)
	return id, err
}

// prep is q prepared once per transaction: bulk writers call it per row.
func (tx *Tx) prep(q string) (*sql.Stmt, error) {
	if st, ok := tx.stmts[q]; ok {
		return st, nil
	}
	st, err := tx.tx.PrepareContext(tx.ctx, q)
	if err == nil {
		tx.stmts[q] = st
	}
	return st, err
}

// execP is exec through prep.
func (tx *Tx) execP(q string, args ...any) error {
	st, err := tx.prep(q)
	if err == nil {
		_, err = st.ExecContext(tx.ctx, args...)
	}
	return err
}

// idP is id through prep.
func (tx *Tx) idP(q string, args ...any) (int64, error) {
	st, err := tx.prep(q)
	if err != nil {
		return 0, err
	}
	var id int64
	err = st.QueryRowContext(tx.ctx, args...).Scan(&id)
	return id, err
}

var registerOnce sync.Once

// registerFuncs registers the bitset SQL functions with the driver, once
// per process, before the first connection opens.
func registerFuncs() {
	registerOnce.Do(func() {
		for name, impl := range sqlFuncs() {
			sqlite.MustRegisterFunction(name, impl)
		}
	})
}
