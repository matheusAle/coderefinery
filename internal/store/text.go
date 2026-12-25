package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
)

// History and decisions are text first (§3.6): each event is one JSON line
// appended to a file under .coderefinery/ that a team may commit and
// union-merge; the history and decision tables are an index rebuilt from
// those files. text_import records, per file, the size and sha256 of the
// complete lines imported, so an open imports only what changed: appended
// lines when the stored prefix still matches, else the whole file again.

// TextSchema is the schema of history lines and decision events.
const TextSchema = 1

// HistorySchema is the schema history lines are written in (§11.4): one
// line per (commit, project, suite). Schema 4: metrics and totals carry
// every metric internal/stats defines (totals the union over suites, the
// suite's seconds named suite_s). Lines of schema TextSchema (1) to 3
// still read and fold.
const HistorySchema = 4

// History totals keys (§4.1). Totals may carry others; these are indexed.
const (
	TotalFunctions       = "functions"
	TotalCrapOver        = "crap_over"
	TotalDupPairs        = "dup_pairs"
	TotalJSXPairs        = "jsx_pairs"
	TotalReactViolations = "react_violations"
	TotalMutants         = "mutants"
	TotalKilled          = "killed"
	TotalSurvived        = "survived"
	// TotalMutationScore is killed / every site (an uncovered site is not
	// killed): the repository's totals. TotalKillRate is killed / (killed +
	// survived): a suite's own, the number the gates' kill-rate rules judge.
	// Lines written before schema 3 name both "score" (LegacyScore): a line's
	// totals held the first, its metrics the second (History reads them so).
	TotalMutationScore = "mutation_score"
	TotalKillRate      = "kill_rate"
	LegacyScore        = "score"
	TotalTests         = "tests"
	TotalZeroKill      = "zero_kill"
	TotalShadowed      = "shadowed"
	TotalSuiteSeconds  = "suite_s"
	TotalRegressions   = "regressions"
)

// HistoryLine is one line of .coderefinery/history/<YYYY-MM>.jsonl (§4.1).
type HistoryLine struct {
	Schema int    `json:"schema"`
	At     string `json:"at"` // RFC 3339 UTC, whole seconds; also picks the month file
	Commit string `json:"commit"`
	Tree   string `json:"tree"`
	Branch string `json:"branch,omitempty"`
	Event  string `json:"event"`          // record (schema 2); measure|assay|refine|diff (schema 1, diff)
	Tool   string `json:"tool,omitempty"` // coderefinery version that wrote the line
	// Project, Suite and Kind name the suite a schema 2 record line is for.
	Project string             `json:"project,omitempty"`
	Suite   string             `json:"suite,omitempty"`
	Kind    string             `json:"kind,omitempty"`
	Layers  []string           `json:"layers"`
	Metrics map[string]float64 `json:"metrics,omitempty"` // the suite's own numbers (schema 2)
	Totals  map[string]float64 `json:"totals"`            // the repository's, from the snapshot's view
	Src     string             `json:"-"`                 // set by reads: file relative to .coderefinery/
	Line    int                `json:"-"`                 // set by reads: 1-based line in Src
}

// Verdict is a decision event's verdict.
type Verdict string

// Verdicts.
const (
	Accept Verdict = "accept"
	Revoke Verdict = "revoke"
)

// Decision is one event of .coderefinery/decisions/decisions.jsonl (§4.2).
type Decision struct {
	Schema  int          `json:"schema"`
	Key     findings.Key `json:"key"`
	Verdict Verdict      `json:"verdict"`
	Who     string       `json:"who"`
	Why     string       `json:"why"`
	At      string       `json:"at"`      // RFC 3339 UTC, whole seconds
	Expires *string      `json:"expires"` // YYYY-MM-DD, last day the acceptance holds; null = never
	Commit  string       `json:"commit"`
	Src     string       `json:"-"` // set by reads
	Line    int          `json:"-"` // set by reads
}

// Active reports whether d accepts its key at now: an accept whose expiry
// date (inclusive, UTC) has not passed.
func (d Decision) Active(now time.Time) bool {
	return d.Verdict == Accept && (d.Expires == nil || now.UTC().Format(time.DateOnly) <= *d.Expires)
}

// DecisionState folds events (in Decisions order) into the last event per
// key. Accepted keys are those whose last event is Active.
func DecisionState(events []Decision) map[findings.Key]Decision {
	out := map[findings.Key]Decision{}
	for _, d := range events {
		out[d.Key] = d
	}
	return out
}

// AppendHistory appends line to history/<YYYY-MM>.jsonl (At's month; At
// defaults to now) and indexes it. Schema is set to TextSchema.
func (s *Store) AppendHistory(ctx context.Context, line HistoryLine) error {
	line.Schema = HistorySchema
	if line.At == "" {
		line.At = s.stamp()
	}
	at, err := time.Parse(time.RFC3339, line.At)
	if err != nil {
		return fmt.Errorf("history line: at %q: %v", line.At, err)
	}
	if line.Event == "" {
		return errors.New("history line: event is required")
	}
	line.Layers = nonNil(line.Layers)
	if line.Totals == nil {
		line.Totals = map[string]float64{}
	}
	return s.appendText(ctx, filepath.Join(HistoryDir, at.UTC().Format("2006-01")+".jsonl"), line)
}

// AppendDecision appends d to decisions/decisions.jsonl and indexes it.
// Key, a verdict and Why are required; At defaults to now.
func (s *Store) AppendDecision(ctx context.Context, d Decision) error {
	d.Schema = TextSchema
	if d.At == "" {
		d.At = s.stamp()
	}
	if _, err := time.Parse(time.RFC3339, d.At); err != nil {
		return fmt.Errorf("decision: at %q: %v", d.At, err)
	}
	if err := d.Key.Validate(); err != nil {
		return err
	}
	if d.Verdict != Accept && d.Verdict != Revoke {
		return fmt.Errorf("decision: verdict %q", d.Verdict)
	}
	if d.Why == "" {
		return errors.New("decision: why is required")
	}
	if d.Expires != nil {
		if _, err := time.Parse(time.DateOnly, *d.Expires); err != nil {
			return fmt.Errorf("decision: expires %q: want YYYY-MM-DD", *d.Expires)
		}
	}
	return s.appendText(ctx, filepath.Join(DecisionsDir, DecisionsFile), d)
}

// appendText writes v as one line with one write(2) on an O_APPEND file,
// fsyncs, then imports the file (only the new line when nothing else
// changed). A crash between the two steps converges on the next open.
func (s *Store) appendText(ctx context.Context, rel string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	abs := filepath.Join(Dir(s.root), rel)
	if err := os.MkdirAll(filepath.Dir(abs), 0o777); err != nil {
		return err
	}
	f, err := os.OpenFile(abs, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o666)
	if err != nil {
		return err
	}
	_, err = f.Write(append(raw, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	_, err = s.importFiles(ctx, []string{filepath.ToSlash(rel)})
	return err
}

// ImportReport is what ImportText did.
type ImportReport struct {
	Files      int       // files read (changed since the last import)
	Lines      int       // lines inserted
	Reimported []string  // files re-imported whole (rewritten, merged, edited)
	Removed    []string  // files gone since the last import (their rows deleted)
	Bad        []BadLine // lines that are not a valid event (skipped)
}

// BadLine is a line ImportText skipped.
type BadLine struct {
	Src  string
	Line int
	Err  string
}

// ImportText brings the history and decision tables in line with the text
// files. Open calls it; call it again after a git checkout or merge.
func (s *Store) ImportText(ctx context.Context) (ImportReport, error) {
	var rels []string
	for _, dir := range []string{HistoryDir, DecisionsDir} {
		matches, err := filepath.Glob(filepath.Join(Dir(s.root), dir, "*.jsonl"))
		if err != nil {
			return ImportReport{}, err
		}
		for _, m := range matches {
			rels = append(rels, dir+"/"+filepath.Base(m))
		}
	}
	// Compare with text_import on the read pool first: an open with nothing
	// new never takes the write lock (assay may run beside a measure).
	rows, err := s.r.QueryContext(ctx, "SELECT path, size, sha256 FROM text_import")
	if err != nil {
		return ImportReport{}, err
	}
	type mark struct {
		size int
		sum  string
	}
	stored := map[string]mark{}
	for rows.Next() {
		var p string
		var m mark
		if err := rows.Scan(&p, &m.size, &m.sum); err != nil {
			rows.Close()
			return ImportReport{}, err
		}
		stored[p] = m
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return ImportReport{}, err
	}
	sort.Strings(rels)
	var changed []string
	for _, rel := range rels {
		m, ok := stored[rel]
		delete(stored, rel)
		data, err := os.ReadFile(filepath.Join(Dir(s.root), filepath.FromSlash(rel)))
		if errors.Is(err, os.ErrNotExist) { // removed since the glob
			changed = append(changed, rel)
			continue
		}
		if err != nil {
			return ImportReport{}, err
		}
		complete := completeLines(data)
		if !ok || len(complete) != m.size || hexSum(complete) != m.sum {
			changed = append(changed, rel)
		}
	}
	for rel := range stored { // imported before, file gone
		changed = append(changed, rel)
	}
	if len(changed) == 0 {
		return ImportReport{}, nil
	}
	return s.importFiles(ctx, changed)
}

// completeLines is data up to its last '\n': a crash mid-append leaves a
// tail without one, imported once it is completed.
func completeLines(data []byte) []byte { return data[:bytes.LastIndexByte(data, '\n')+1] }

// importFiles imports each rel path (relative to .coderefinery/, slash
// separated) in one transaction.
func (s *Store) importFiles(ctx context.Context, rels []string) (ImportReport, error) {
	var rep ImportReport
	err := s.Update(ctx, func(tx *Tx) error {
		rep = ImportReport{}
		for _, rel := range rels {
			if err := tx.importFile(rel, &rep); err != nil {
				return fmt.Errorf("import %s: %w", rel, err)
			}
		}
		return nil
	})
	return rep, err
}

func (tx *Tx) importFile(rel string, rep *ImportReport) error {
	table := "history"
	if filepath.Dir(filepath.FromSlash(rel)) == DecisionsDir {
		table = "decision"
	}
	var size, lines int
	var sum string
	err := tx.tx.QueryRowContext(tx.ctx, "SELECT size, sha256, lines FROM text_import WHERE path = ?", rel).Scan(&size, &sum, &lines)
	stored := err == nil
	data, rerr := os.ReadFile(filepath.Join(Dir(tx.s.root), filepath.FromSlash(rel)))
	if errors.Is(rerr, os.ErrNotExist) {
		if stored {
			rep.Removed = append(rep.Removed, rel)
			if _, err := tx.exec("DELETE FROM "+table+" WHERE src = ?", rel); err != nil {
				return err
			}
			_, err := tx.exec("DELETE FROM text_import WHERE path = ?", rel)
			return err
		}
		return nil
	}
	if rerr != nil {
		return rerr
	}
	complete := completeLines(data)
	if stored && len(complete) == size && hexSum(complete) == sum {
		return nil
	}
	rep.Files++
	start := 0
	if stored && len(complete) >= size && hexSum(complete[:size]) == sum {
		start = size // appended only
	} else {
		if stored {
			rep.Reimported = append(rep.Reimported, rel)
		}
		lines = 0
		if _, err := tx.exec("DELETE FROM "+table+" WHERE src = ?", rel); err != nil {
			return err
		}
	}
	for _, raw := range bytes.SplitAfter(complete[start:], []byte("\n")) {
		if len(raw) == 0 {
			continue
		}
		lines++
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 {
			continue
		}
		var err error
		if table == "history" {
			err = tx.insertHistory(raw, rel, lines)
		} else {
			err = tx.insertDecision(raw, rel, lines)
		}
		if errors.Is(err, errBadLine) {
			rep.Bad = append(rep.Bad, BadLine{Src: rel, Line: lines, Err: err.Error()})
			continue
		}
		if err != nil {
			return err
		}
		rep.Lines++
	}
	_, err = tx.exec(`INSERT INTO text_import(path, size, sha256, lines) VALUES (?, ?, ?, ?)
		ON CONFLICT(path) DO UPDATE SET size = excluded.size, sha256 = excluded.sha256, lines = excluded.lines`,
		rel, len(complete), hexSum(complete), lines)
	return err
}

var errBadLine = errors.New("bad line")

func hexSum(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (tx *Tx) insertHistory(raw []byte, src string, line int) error {
	var h HistoryLine
	if err := json.Unmarshal(raw, &h); err != nil {
		return fmt.Errorf("%w: %v", errBadLine, err)
	}
	if (h.Schema < TextSchema || h.Schema > HistorySchema) || h.Event == "" {
		return fmt.Errorf("%w: schema %d, event %q", errBadLine, h.Schema, h.Event)
	}
	if _, err := time.Parse(time.RFC3339, h.At); err != nil {
		return fmt.Errorf("%w: at %q", errBadLine, h.At)
	}
	layers, _ := json.Marshal(nonNil(h.Layers))
	// Totals are stored as written, so keys this build does not know survive.
	var obj struct {
		Totals json.RawMessage `json:"totals"`
	}
	_ = json.Unmarshal(raw, &obj)
	totals := string(obj.Totals)
	if len(obj.Totals) == 0 || string(obj.Totals) == "null" {
		totals = "{}"
	}
	if h.Metrics == nil {
		h.Metrics = map[string]float64{}
	}
	metrics, _ := json.Marshal(h.Metrics)
	err := tx.execP(`INSERT INTO history(at, commit_sha, tree_hash, branch, event, tool, layers, totals, src, line,
		schema, project, suite, kind, metrics) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		h.At, h.Commit, h.Tree, h.Branch, h.Event, h.Tool, string(layers), totals, src, line,
		h.Schema, h.Project, h.Suite, h.Kind, string(metrics))
	return err
}

func (tx *Tx) insertDecision(raw []byte, src string, line int) error {
	var d Decision
	if err := json.Unmarshal(raw, &d); err != nil {
		return fmt.Errorf("%w: %v", errBadLine, err)
	}
	if d.Schema != TextSchema || d.Key.Validate() != nil || (d.Verdict != Accept && d.Verdict != Revoke) {
		return fmt.Errorf("%w: schema %d, key %q, verdict %q", errBadLine, d.Schema, d.Key, d.Verdict)
	}
	if _, err := time.Parse(time.RFC3339, d.At); err != nil {
		return fmt.Errorf("%w: at %q", errBadLine, d.At)
	}
	err := tx.execP(`INSERT INTO decision(key, verdict, who, why, at, expires, commit_sha, src, line)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, d.Key, d.Verdict, d.Who, d.Why, d.At, d.Expires, d.Commit, src, line)
	return err
}

// History is every indexed history line, oldest first (at, file, line).
func (s *Store) History(ctx context.Context) ([]HistoryLine, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT at, commit_sha, tree_hash, branch, event, tool, layers, totals, src, line,
		schema, project, suite, kind, metrics FROM history ORDER BY at, src, line`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HistoryLine
	for rows.Next() {
		h := HistoryLine{}
		var layers, totals, metrics string
		if err := rows.Scan(&h.At, &h.Commit, &h.Tree, &h.Branch, &h.Event, &h.Tool, &layers, &totals, &h.Src, &h.Line,
			&h.Schema, &h.Project, &h.Suite, &h.Kind, &metrics); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(metrics), &h.Metrics); err != nil {
			return nil, err
		}
		if len(h.Metrics) == 0 {
			h.Metrics = nil
		}
		if err := json.Unmarshal([]byte(layers), &h.Layers); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(totals), &h.Totals); err != nil {
			return nil, err
		}
		h.renameLegacyScore()
		out = append(out, h)
	}
	return out, rows.Err()
}

// renameLegacyScore reads a line written before schema 3 with the names of
// schema 3: its totals' "score" is the mutation score and its metrics'
// "score" the kill rate.
func (h *HistoryLine) renameLegacyScore() {
	if h.Schema >= 3 {
		return
	}
	if v, ok := h.Totals[LegacyScore]; ok {
		delete(h.Totals, LegacyScore)
		h.Totals[TotalMutationScore] = v
	}
	if v, ok := h.Metrics[LegacyScore]; ok {
		delete(h.Metrics, LegacyScore)
		h.Metrics[TotalKillRate] = v
	}
}

// Decisions is every indexed decision event, oldest first (at, file,
// line): the order DecisionState folds in.
func (s *Store) Decisions(ctx context.Context) ([]Decision, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT key, verdict, who, why, at, expires, commit_sha, src, line
		FROM decision ORDER BY at, src, line`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Decision
	for rows.Next() {
		d := Decision{Schema: TextSchema}
		if err := rows.Scan(&d.Key, &d.Verdict, &d.Who, &d.Why, &d.At, &d.Expires, &d.Commit, &d.Src, &d.Line); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
