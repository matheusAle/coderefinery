package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// FileVersion is a file at one content.
type FileVersion struct {
	ID    int64
	Path  string // repo-relative POSIX path
	Blob  string // git blob sha (sha256 of the content outside git)
	Lines int
}

// FileVersion finds or creates the version (path, blob) and returns its id.
// Functions, units, coverage and footprints all hang off file versions, so
// unchanged files share rows across runs and snapshots.
func (tx *Tx) FileVersion(path, blob string, lines int) (int64, error) {
	k := fvKey{path, blob}
	if id, ok := tx.fvs[k]; ok {
		return id, nil
	}
	fileID, err := tx.id(`INSERT INTO file(path) VALUES (?) ON CONFLICT(path) DO UPDATE SET path = excluded.path RETURNING id`, path)
	if err != nil {
		return 0, err
	}
	id, err := tx.id(`INSERT INTO file_version(file_id, blob, lines) VALUES (?, ?, ?)
		ON CONFLICT(file_id, blob) DO UPDATE SET lines = excluded.lines RETURNING id`, fileID, blob, lines)
	if err != nil {
		return 0, err
	}
	tx.fvs[k] = id
	return id, nil
}

// FindFileVersion is the stored version (path, blob) (ok = false when none).
func (s *Store) FindFileVersion(ctx context.Context, path, blob string) (FileVersion, bool, error) {
	fv := FileVersion{Path: path, Blob: blob}
	err := s.r.QueryRowContext(ctx, `SELECT v.id, v.lines FROM file_version v JOIN file f ON f.id = v.file_id
		WHERE f.path = ? AND v.blob = ?`, path, blob).Scan(&fv.ID, &fv.Lines)
	if errors.Is(err, sql.ErrNoRows) {
		return FileVersion{}, false, nil
	}
	return fv, err == nil, err
}

// Func is one function of a file version (internal/model.Function plus the
// mutate form id and digest).
type Func struct {
	ID                 int64 // set by Funcs and by reads
	FileVersion        int64
	Namespace, Name    string
	Form               string // mutate form id ("" when not mutated)
	StartLine, EndLine int    // 1-based, inclusive
	StartByte, EndByte int    // -1 when the language does not record them
	Complexity         int
	Digest             string // mutate digest: unchanged digest => carried mutants (§3.5)
	Path               string // the file's path; set by MutantFuncs only
}

// Funcs stores the functions of their file versions and sets each ID.
// A file version's functions are immutable: an existing (fv, ns, name,
// start line) row is kept as is.
func (tx *Tx) Funcs(fs []Func) error {
	for i := range fs {
		f := &fs[i]
		err := tx.execP(`INSERT INTO func(fv_id, ns, name, form, start_line, end_line, start_byte, end_byte, cc, digest)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, f.FileVersion, f.Namespace, f.Name, f.Form,
			f.StartLine, f.EndLine, f.StartByte, f.EndByte, f.Complexity, f.Digest)
		if err != nil {
			return err
		}
		if f.ID, err = tx.idP(`SELECT id FROM func WHERE fv_id = ? AND ns = ? AND name = ? AND start_line = ?`,
			f.FileVersion, f.Namespace, f.Name, f.StartLine); err != nil {
			return err
		}
	}
	return nil
}

const funcSelect = `SELECT id, fv_id, ns, name, form, start_line, end_line, start_byte, end_byte, cc, digest FROM func`

func scanFuncs(rows *sql.Rows, err error) ([]Func, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Func
	for rows.Next() {
		var f Func
		if err := rows.Scan(&f.ID, &f.FileVersion, &f.Namespace, &f.Name, &f.Form, &f.StartLine, &f.EndLine,
			&f.StartByte, &f.EndByte, &f.Complexity, &f.Digest); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// Funcs is a file version's functions, by start line.
func (s *Store) Funcs(ctx context.Context, fileVersion int64) ([]Func, error) {
	return scanFuncs(s.r.QueryContext(ctx, funcSelect+" WHERE fv_id = ? ORDER BY start_line, ns, name", fileVersion))
}

// FuncsAt is the functions of a file version whose span overlaps lines
// lo..hi (R*Tree func_span): the functions a changed hunk touches, or the
// enclosing function of a pure insertion (lo == hi).
func (s *Store) FuncsAt(ctx context.Context, fileVersion int64, lo, hi int) ([]Func, error) {
	return scanFuncs(s.r.QueryContext(ctx, funcSelect+` WHERE id IN (SELECT id FROM func_span
		WHERE fv_lo <= ?1 AND fv_hi >= ?1 AND line_lo <= ?3 AND line_hi >= ?2) ORDER BY start_line, ns, name`, fileVersion, lo, hi))
}

// MutantFuncs is the functions a run's mutants belong to, by func id, with
// Path set: what a later mutants run compares digests with to carry
// outcomes (§3.5).
func (s *Store) MutantFuncs(ctx context.Context, runID int64) (map[int64]Func, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT u.id, u.fv_id, u.ns, u.name, u.form, u.start_line, u.end_line, u.start_byte,
		u.end_byte, u.cc, u.digest, f.path FROM func u JOIN file_version v ON v.id = u.fv_id JOIN file f ON f.id = v.file_id
		WHERE u.id IN (SELECT DISTINCT func_id FROM mutant WHERE run_id = ?)`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]Func{}
	for rows.Next() {
		var f Func
		if err := rows.Scan(&f.ID, &f.FileVersion, &f.Namespace, &f.Name, &f.Form, &f.StartLine, &f.EndLine,
			&f.StartByte, &f.EndByte, &f.Complexity, &f.Digest, &f.Path); err != nil {
			return nil, err
		}
		out[f.ID] = f
	}
	return out, rows.Err()
}

// Unit is one measurable arm, block, region or probe of a file version
// (internal/footprint.Unit). Ord is its bit in unit bitsets.
type Unit struct {
	Ord                int
	UID                string // the collector's id, unique in the file
	Kind               string // arc|block|region|branch|probe
	Line, Column       int
	EndLine, EndColumn int
	To, Arm, Of        int // arc target line; typed branches: arm k of Of
	Type               string
	FileVersion        int64 // set by reads
	ID                 int64 // set by reads
}

// Units registers units of a file version and returns uid -> ordinal.
// Ordinals are append-only per file version: a uid keeps its first
// ordinal, a new uid gets the next one, so stored bitsets stay valid when
// another tool or run reports more units. Unit.Ord is ignored on write.
func (tx *Tx) Units(fileVersion int64, units []Unit) (map[string]int, error) {
	out := make(map[string]int, len(units))
	var next int
	if err := tx.tx.QueryRowContext(tx.ctx, "SELECT coalesce(max(ord) + 1, 0) FROM unit WHERE fv_id = ?", fileVersion).Scan(&next); err != nil {
		return nil, err
	}
	for _, u := range units {
		var ord int
		st, err := tx.prep("SELECT ord FROM unit WHERE fv_id = ? AND uid = ?")
		if err == nil {
			err = st.QueryRowContext(tx.ctx, fileVersion, u.UID).Scan(&ord)
		}
		if errors.Is(err, sql.ErrNoRows) {
			ord = next
			next++
			err = tx.execP(`INSERT INTO unit(fv_id, ord, uid, kind, line, col, end_line, end_col, to_line, arm, arms, type)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, fileVersion, ord, u.UID, u.Kind, u.Line, u.Column,
				u.EndLine, u.EndColumn, u.To, u.Arm, u.Of, u.Type)
		}
		if err != nil {
			return nil, err
		}
		out[u.UID] = ord
	}
	return out, nil
}

const unitSelect = `SELECT id, fv_id, ord, uid, kind, line, col, end_line, end_col, to_line, arm, arms, type FROM unit`

func scanUnits(rows *sql.Rows, err error) ([]Unit, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Unit
	for rows.Next() {
		var u Unit
		if err := rows.Scan(&u.ID, &u.FileVersion, &u.Ord, &u.UID, &u.Kind, &u.Line, &u.Column, &u.EndLine, &u.EndColumn,
			&u.To, &u.Arm, &u.Of, &u.Type); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// Units is a file version's units by ordinal.
func (s *Store) Units(ctx context.Context, fileVersion int64) ([]Unit, error) {
	return scanUnits(s.r.QueryContext(ctx, unitSelect+" WHERE fv_id = ? ORDER BY ord", fileVersion))
}

// UnitsAt is the units of a file version whose lines overlap lo..hi
// (R*Tree unit_span), by ordinal.
func (s *Store) UnitsAt(ctx context.Context, fileVersion int64, lo, hi int) ([]Unit, error) {
	return scanUnits(s.r.QueryContext(ctx, unitSelect+` WHERE id IN (SELECT id FROM unit_span
		WHERE fv_lo <= ?1 AND fv_hi >= ?1 AND line_lo <= ?3 AND line_hi >= ?2) ORDER BY ord`, fileVersion, lo, hi))
}

// TestStatus is a test outcome (internal/testresult.Status values).
type TestStatus string

// Test statuses.
const (
	TestPass  TestStatus = "pass"
	TestFail  TestStatus = "fail"
	TestSkip  TestStatus = "skip"
	TestError TestStatus = "error"
)

// Test is one test case of a run (internal/testresult.Case, plus Flaky).
type Test struct {
	Key      string // canonical test id, the join key of kills and footprints
	Locator  string
	File     string
	Suite    []string
	Name     string
	Base     string
	Parent   bool
	Status   TestStatus
	Duration float64 // seconds
	Flaky    bool    // status changed across --repeat runs
	Failure  string
	// Peak is the test's own process tree at its largest, resident bytes
	// (schema 10): measured where each test runs in a process of its own
	// (the per-test footprint pass of go test and cargo nextest); 0 = not
	// measured.
	Peak int64
}

// Tests stores the run's test cases. Footprints and Targets name tests by
// Key, which must be stored here first, in the same run.
func (w *RunWriter) Tests(tests []Test) error {
	for _, t := range tests {
		suite, err := json.Marshal(nonNil(t.Suite))
		if err != nil {
			return err
		}
		id, err := w.tx.idP(`INSERT INTO test(run_id, key, locator, file, suite, name, base, parent, status, duration, flaky, failure, peak)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`, w.id, t.Key, t.Locator, t.File, string(suite), t.Name,
			t.Base, t.Parent, t.Status, t.Duration, t.Flaky, t.Failure, t.Peak)
		if err != nil {
			return fmt.Errorf("test %q: %w", t.Key, err)
		}
		w.tests[t.Key] = id
	}
	return nil
}

func nonNil[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}

// Tests is a run's test cases, by key.
func (s *Store) Tests(ctx context.Context, runID int64) ([]Test, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT key, locator, file, suite, name, base, parent, status, duration, flaky, failure, peak
		FROM test WHERE run_id = ? ORDER BY key`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Test
	for rows.Next() {
		var t Test
		var suite string
		if err := rows.Scan(&t.Key, &t.Locator, &t.File, &suite, &t.Name, &t.Base, &t.Parent, &t.Status, &t.Duration,
			&t.Flaky, &t.Failure, &t.Peak); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(suite), &t.Suite); err != nil {
			return nil, err
		}
		if len(t.Suite) == 0 {
			t.Suite = nil
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// FileCoverage is one file version's coverage in a coverage run.
type FileCoverage struct {
	FileVersion int64
	Path        string // set by reads
	Granularity string // footprint.Gran* ("line" when the tool has no units)
	Exec        Bits   // executable lines
	Hit         Bits   // lines executed at least once
	Units       Bits   // unit ordinals this tool reports for the file
	Taken       Bits   // unit ordinals executed
	// Parsed: Exec is coderefinery's parser's, not the tool's (a file the
	// tool never loaded, no hit). ExecOf reads such a row's lines only when
	// no tool row names its file version.
	Parsed bool
}

// Coverage stores the run's per-file coverage.
func (w *RunWriter) Coverage(files []FileCoverage) error {
	for _, c := range files {
		gran := c.Granularity
		if gran == "" {
			gran = "line"
		}
		if err := w.tx.execP(`INSERT INTO cov(run_id, fv_id, granularity, exec, hit, units, taken, parsed) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			w.id, c.FileVersion, gran, c.Exec.canon(), c.Hit.canon(), c.Units.canon(), c.Taken.canon(), c.Parsed); err != nil {
			return err
		}
	}
	return nil
}

// Coverage is a run's per-file coverage, by path.
func (s *Store) Coverage(ctx context.Context, runID int64) ([]FileCoverage, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT c.fv_id, f.path, c.granularity, c.exec, c.hit, c.units, c.taken, c.parsed
		FROM cov c JOIN file_version v ON v.id = c.fv_id JOIN file f ON f.id = v.file_id WHERE c.run_id = ? ORDER BY f.path`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FileCoverage
	for rows.Next() {
		var c FileCoverage
		if err := rows.Scan(&c.FileVersion, &c.Path, &c.Granularity, (*[]byte)(&c.Exec), (*[]byte)(&c.Hit),
			(*[]byte)(&c.Units), (*[]byte)(&c.Taken), &c.Parsed); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ToolExec is, per file version, the executable lines the coverage tools
// reported for it (the rows that are not Parsed, OR'ed): a file version has
// one set of executable lines, whichever suite reports it
// (docs/design-monorepo.md §13.4). A version only the parser's rows name
// is not in it.
type ToolExec map[int64]Bits

// Add adds a row's lines when a tool reported them.
func (t ToolExec) Add(c FileCoverage) {
	if !c.Parsed {
		t[c.FileVersion] = Or(t[c.FileVersion], c.Exec)
	}
}

// Exec is a row's executable lines: a tool's row keeps its own, a parser
// row takes the tools' lines of its version when some tool reported it. A
// tool's lines and the parser's are never OR'ed.
func (t ToolExec) Exec(c FileCoverage) Bits {
	if tool, ok := t[c.FileVersion]; ok && c.Parsed {
		return tool
	}
	return c.Exec
}

// ExecOf is the executable lines of one file version over its rows: the
// tool rows' OR'ed, the parser rows' only when there is no tool row.
func ExecOf(rows []FileCoverage) Bits {
	var tool, parsed Bits
	fromTool := false
	for _, r := range rows {
		if r.Parsed {
			parsed = Or(parsed, r.Exec)
		} else {
			tool, fromTool = Or(tool, r.Exec), true
		}
	}
	if fromTool {
		return tool
	}
	return parsed
}

// ToolExecOf is the ToolExec of the rows of runs (coverage runs).
func (s *Store) ToolExecOf(ctx context.Context, runs []int64) (ToolExec, error) {
	out := ToolExec{}
	for _, run := range runs {
		rows, err := s.r.QueryContext(ctx, `SELECT fv_id, exec FROM cov WHERE run_id = ? AND parsed = 0`, run)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var c FileCoverage
			if err := rows.Scan(&c.FileVersion, (*[]byte)(&c.Exec)); err != nil {
				rows.Close()
				return nil, err
			}
			out.Add(c)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Method is one method's instruction counters (JaCoCo; Cloverage forms).
type Method struct {
	FileVersion     int64
	Name            string
	Line            int
	Covered, Missed int
}

// Methods stores the run's method counters.
func (w *RunWriter) Methods(ms []Method) error {
	for _, m := range ms {
		if err := w.tx.execP(`INSERT INTO cov_method(run_id, fv_id, name, line, covered, missed) VALUES (?, ?, ?, ?, ?, ?)`,
			w.id, m.FileVersion, m.Name, m.Line, m.Covered, m.Missed); err != nil {
			return err
		}
	}
	return nil
}

// Methods is a run's method counters, by file version and line.
func (s *Store) Methods(ctx context.Context, runID int64) ([]Method, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT fv_id, name, line, covered, missed FROM cov_method WHERE run_id = ?
		ORDER BY fv_id, line, name`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Method
	for rows.Next() {
		var m Method
		if err := rows.Scan(&m.FileVersion, &m.Name, &m.Line, &m.Covered, &m.Missed); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Footprint is what one test executed in one file version.
type Footprint struct {
	Test        string // test key, stored by Tests in the same run
	FileVersion int64
	Path        string // set by reads
	Lines       Bits
	Units       Bits // unit ordinals (Units)
	// SetupLines and SetupUnits are the subsets of Lines and Units the test
	// executed only in its setup or teardown (fixtures), never in its own
	// body; empty when the collector has no phases (schema 2).
	SetupLines, SetupUnits Bits
}

func (w *RunWriter) testID(key string) (int64, error) {
	id, ok := w.tests[key]
	if !ok {
		return 0, fmt.Errorf("store: test %q is not in run %d (call Tests first)", key, w.id)
	}
	return id, nil
}

// Footprints stores per-test footprints.
func (w *RunWriter) Footprints(fps []Footprint) error {
	for _, fp := range fps {
		id, err := w.testID(fp.Test)
		if err != nil {
			return err
		}
		if err := w.tx.execP(`INSERT INTO footprint(test_id, fv_id, lines, units, setup_lines, setup_units) VALUES (?, ?, ?, ?, ?, ?)`,
			id, fp.FileVersion, fp.Lines.canon(), fp.Units.canon(), fp.SetupLines.canon(), fp.SetupUnits.canon()); err != nil {
			return err
		}
	}
	return nil
}

// Footprints is a run's footprints, by test key and path.
func (s *Store) Footprints(ctx context.Context, runID int64) ([]Footprint, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT t.key, p.fv_id, f.path, p.lines, p.units, p.setup_lines, p.setup_units FROM footprint p
		JOIN test t ON t.id = p.test_id JOIN file_version v ON v.id = p.fv_id JOIN file f ON f.id = v.file_id
		WHERE t.run_id = ? ORDER BY t.key, f.path`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Footprint
	for rows.Next() {
		var fp Footprint
		if err := rows.Scan(&fp.Test, &fp.FileVersion, &fp.Path, (*[]byte)(&fp.Lines), (*[]byte)(&fp.Units),
			(*[]byte)(&fp.SetupLines), (*[]byte)(&fp.SetupUnits)); err != nil {
			return nil, err
		}
		out = append(out, fp)
	}
	return out, rows.Err()
}

// TestsTouching is the keys of the run's tests whose footprint executes a
// line in lo..hi of the file version (bits_any over the lines bitset):
// test impact selection's core query (§4.4 step 3b).
func (s *Store) TestsTouching(ctx context.Context, runID, fileVersion int64, lo, hi int) ([]string, error) {
	// CROSS JOIN pins the order: one file's footprints first (footprint_fv),
	// not every test of the run.
	rows, err := s.r.QueryContext(ctx, `SELECT t.key FROM footprint p CROSS JOIN test t ON t.id = p.test_id
		WHERE t.run_id = ? AND p.fv_id = ? AND bits_any(p.lines, ?) ORDER BY t.key`, runID, fileVersion, BitsRange(lo, hi).canon())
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

// Target is a test's direct target (internal/footprint.Target): a function
// located by a line inside it, or the whole file (Line 0).
type Target struct {
	Test        string // test key, stored by Tests in the same run
	FileVersion int64
	Path        string // set by reads
	Line        int
	Name        string
	Func        int64 // func id once resolved, 0 when not
}

// Targets stores direct targets.
func (w *RunWriter) Targets(ts []Target) error {
	for _, t := range ts {
		id, err := w.testID(t.Test)
		if err != nil {
			return err
		}
		var fn any
		if t.Func != 0 {
			fn = t.Func
		}
		if err := w.tx.execP(`INSERT INTO target(test_id, fv_id, line, name, func_id) VALUES (?, ?, ?, ?, ?)`,
			id, t.FileVersion, t.Line, t.Name, fn); err != nil {
			return err
		}
	}
	return nil
}

// Targets is a run's direct targets, by test key, file version and line.
func (s *Store) Targets(ctx context.Context, runID int64) ([]Target, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT t.key, g.fv_id, f.path, g.line, g.name, coalesce(g.func_id, 0) FROM target g
		JOIN test t ON t.id = g.test_id JOIN file_version v ON v.id = g.fv_id JOIN file f ON f.id = v.file_id
		WHERE t.run_id = ? ORDER BY t.key, g.fv_id, g.line`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Target
	for rows.Next() {
		var t Target
		if err := rows.Scan(&t.Test, &t.FileVersion, &t.Path, &t.Line, &t.Name, &t.Func); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Outcome is a mutant's result.
type Outcome string

// Mutant outcomes.
const (
	Killed    Outcome = "killed"
	Survived  Outcome = "survived"
	Uncovered Outcome = "uncovered"
)

// Sentinel kills that name no test: the run timed out, its process tree
// outgrew its memory limit, or the mutant did not build.
const (
	SentinelTimeout = "<timeout>"
	SentinelMemory  = "<memory>"
	SentinelBuild   = "<build>"
)

// Mutant is one mutation site and its outcome (internal/mutate.Site plus
// the kill matrix row).
type Mutant struct {
	ID                 int64 // set by Mutants and by reads
	Func               int64 // func id (Funcs)
	Site               string
	Line               int
	StartByte, EndByte int
	Op                 string // mutate category
	Original           string
	Replacement        string
	Label              string // React operators' description
	Outcome            Outcome
	Sentinel           string   // SentinelTimeout, SentinelMemory or SentinelBuild when killed by no test
	Narrowed           bool     // run with the tests whose footprint covers the site only
	CarriedFrom        int64    // mutant id this outcome was carried from, 0 when measured
	KilledBy           []string // canonical test ids, sorted
	// Nth is the site's 1-based place among its form's sites with the same
	// Op, Original and Replacement in source order, every site of the file
	// counted (findings.MutantKey's n is Nth - 1); 0 = not recorded (rows
	// stored before schema 4).
	Nth int
}

// Mutants stores the run's mutants and their killers, and sets each ID.
func (w *RunWriter) Mutants(ms []Mutant) error {
	for i := range ms {
		m := &ms[i]
		var from any
		if m.CarriedFrom != 0 {
			from = m.CarriedFrom
		}
		id, err := w.tx.idP(`INSERT INTO mutant(run_id, func_id, site, line, start_byte, end_byte, op, original, replacement,
			label, outcome, sentinel, narrowed, carried_from, nth) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
			w.id, m.Func, m.Site, m.Line, m.StartByte, m.EndByte, m.Op, m.Original, m.Replacement, m.Label, m.Outcome,
			m.Sentinel, m.Narrowed, from, m.Nth)
		if err != nil {
			return fmt.Errorf("mutant %q: %w", m.Site, err)
		}
		m.ID = id
		for _, k := range m.KilledBy {
			if err := w.tx.execP("INSERT INTO kill(mutant_id, test_key) VALUES (?, ?)", id, k); err != nil {
				return err
			}
		}
	}
	return nil
}

// Mutants is a run's mutants with their killers, by function and line.
func (s *Store) Mutants(ctx context.Context, runID int64) ([]Mutant, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT m.id, m.func_id, m.site, m.line, m.start_byte, m.end_byte, m.op, m.original,
		m.replacement, m.label, m.outcome, m.sentinel, m.narrowed, coalesce(m.carried_from, 0), m.nth,
		coalesce((SELECT json_group_array(test_key) FROM (SELECT test_key FROM kill WHERE mutant_id = m.id ORDER BY test_key)), '[]')
		FROM mutant m WHERE m.run_id = ? ORDER BY m.func_id, m.line, m.start_byte, m.site`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Mutant
	for rows.Next() {
		var m Mutant
		var killers string
		if err := rows.Scan(&m.ID, &m.Func, &m.Site, &m.Line, &m.StartByte, &m.EndByte, &m.Op, &m.Original, &m.Replacement,
			&m.Label, &m.Outcome, &m.Sentinel, &m.Narrowed, &m.CarriedFrom, &m.Nth, &killers); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(killers), &m.KilledBy); err != nil {
			return nil, err
		}
		if len(m.KilledBy) == 0 {
			m.KilledBy = nil
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Render is one component's render profile (internal/react.RenderStats).
type Render struct {
	Path, Namespace, Component string
	Renders, Mounts, Updates   int
	TotalMs, MaxMs             float64
}

// Renders stores the run's render profile.
func (w *RunWriter) Renders(rs []Render) error {
	for _, r := range rs {
		if err := w.tx.execP(`INSERT INTO render(run_id, path, ns, component, renders, mounts, updates, total_ms, max_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, w.id, r.Path, r.Namespace, r.Component, r.Renders, r.Mounts, r.Updates,
			r.TotalMs, r.MaxMs); err != nil {
			return err
		}
	}
	return nil
}

// Renders is a run's render profile, by path and component.
func (s *Store) Renders(ctx context.Context, runID int64) ([]Render, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT path, ns, component, renders, mounts, updates, total_ms, max_ms FROM render
		WHERE run_id = ? ORDER BY path, component`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Render
	for rows.Next() {
		var r Render
		if err := rows.Scan(&r.Path, &r.Namespace, &r.Component, &r.Renders, &r.Mounts, &r.Updates, &r.TotalMs, &r.MaxMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
