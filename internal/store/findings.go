package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
)

// NotJudged is a section a layer could not judge, and why (§2.5).
type NotJudged struct {
	Layer   findings.Layer
	Section string // crap, dry, jsx, react, gaps, kills, footprints, dups, levels
	Reason  string // e.g. "run coderefinery measure --project DIR --suite NAME --mutants -- <command>"
}

// WriteFindings replaces one layer's findings and not-judged sections of a
// snapshot: assay and refine each own their layer's rows. Every finding is
// Filled (validated) first and must belong to layer. Status is not stored
// (the gate computes it).
func (tx *Tx) WriteFindings(snapshotID int64, layer findings.Layer, fs []findings.Finding, notJudged []NotJudged) error {
	if layer != findings.Assay && layer != findings.Refine {
		return fmt.Errorf("store: findings layer %q", layer)
	}
	if _, err := tx.exec("DELETE FROM finding WHERE snapshot_id = ? AND layer = ?", snapshotID, layer); err != nil {
		return err
	}
	if _, err := tx.exec("DELETE FROM not_judged WHERE snapshot_id = ? AND layer = ?", snapshotID, layer); err != nil {
		return err
	}
	if _, err := tx.exec("INSERT OR IGNORE INTO judged_layer(snapshot_id, layer) VALUES (?, ?)", snapshotID, layer); err != nil {
		return err
	}
	for _, f := range fs {
		if err := f.Fill(); err != nil {
			return err
		}
		if f.Layer != layer {
			return fmt.Errorf("store: finding %q belongs to %s, not %s", f.Key, f.Layer, layer)
		}
		var detail any
		if len(f.Detail) > 0 {
			detail = string(f.Detail)
		}
		if _, err := tx.exec(`INSERT INTO finding(snapshot_id, layer, kind, key, short, severity, file, line, value, threshold, over, detail)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, snapshotID, f.Layer, f.Kind, f.Key, f.Short, f.Severity, f.File, f.Line,
			f.Value, f.Threshold, f.Over, detail); err != nil {
			return fmt.Errorf("finding %q: %w", f.Key, err)
		}
	}
	for _, nj := range notJudged {
		if nj.Layer != layer {
			return fmt.Errorf("store: not-judged section %q belongs to %s, not %s", nj.Section, nj.Layer, layer)
		}
		if _, err := tx.exec("INSERT INTO not_judged(snapshot_id, layer, section, reason) VALUES (?, ?, ?, ?)",
			snapshotID, layer, nj.Section, nj.Reason); err != nil {
			return err
		}
	}
	return nil
}

// Findings is a snapshot's findings, worst first (findings.Sort).
func (s *Store) Findings(ctx context.Context, snapshotID int64) ([]findings.Finding, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT layer, kind, key, short, severity, file, line, value, threshold, over, detail
		FROM finding WHERE snapshot_id = ?`, snapshotID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []findings.Finding
	for rows.Next() {
		var f findings.Finding
		var detail sql.NullString
		if err := rows.Scan(&f.Layer, &f.Kind, &f.Key, &f.Short, &f.Severity, &f.File, &f.Line, &f.Value, &f.Threshold,
			&f.Over, &detail); err != nil {
			return nil, err
		}
		if detail.Valid {
			f.Detail = []byte(detail.String)
		}
		out = append(out, f)
	}
	findings.Sort(out)
	return out, rows.Err()
}

// JudgedLayers is the layers (assay, refine) that wrote findings for the
// snapshot: they ran, whether or not they found anything.
func (s *Store) JudgedLayers(ctx context.Context, snapshotID int64) (map[findings.Layer]bool, error) {
	rows, err := s.r.QueryContext(ctx, "SELECT layer FROM judged_layer WHERE snapshot_id = ?", snapshotID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[findings.Layer]bool{}
	for rows.Next() {
		var l findings.Layer
		if err := rows.Scan(&l); err != nil {
			return nil, err
		}
		out[l] = true
	}
	return out, rows.Err()
}

// NotJudged is a snapshot's not-judged sections, by layer and section.
func (s *Store) NotJudged(ctx context.Context, snapshotID int64) ([]NotJudged, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT layer, section, reason FROM not_judged WHERE snapshot_id = ?
		ORDER BY layer, section`, snapshotID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NotJudged
	for rows.Next() {
		var nj NotJudged
		if err := rows.Scan(&nj.Layer, &nj.Section, &nj.Reason); err != nil {
			return nil, err
		}
		out = append(out, nj)
	}
	return out, rows.Err()
}

// SearchKind is what a search hit names.
type SearchKind string

// Search kinds.
const (
	SearchTest     SearchKind = "test"     // a test id ever stored
	SearchFinding  SearchKind = "finding"  // a finding key (text: key and file)
	SearchDecision SearchKind = "decision" // a decided key (text: key and why)
)

// Hit is one search result.
type Hit struct {
	Kind SearchKind
	Key  string
	Text string
}

// Search finds test ids, finding keys and decisions containing query as a
// substring (FTS5 trigram; the query needs 3+ characters), best match
// first. kind "" searches every kind; limit <= 0 means 50.
func (s *Store) Search(ctx context.Context, query string, kind SearchKind, limit int) ([]Hit, error) {
	if len([]rune(query)) < 3 {
		return nil, fmt.Errorf("search needs at least 3 characters, got %q", query)
	}
	if limit <= 0 {
		limit = 50
	}
	phrase := `"` + strings.ReplaceAll(query, `"`, `""`) + `"`
	rows, err := s.r.QueryContext(ctx, `SELECT d.kind, d.key, d.text FROM search JOIN search_doc d ON d.id = search.rowid
		WHERE search MATCH ? AND (?2 = '' OR d.kind = ?2) ORDER BY rank, d.key LIMIT ?3`, phrase, kind, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Hit
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.Kind, &h.Key, &h.Text); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
