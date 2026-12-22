package store

import (
	"context"
	"database/sql"
	"strings"
)

// CrapRow is one function assay scored on a snapshot (schema 8): crapper's
// row, a React entry counting as one. Coverage and Crap are nil where the
// function's coverage was not judged (CRAP N/A).
type CrapRow struct {
	Path               string
	NS, Name           string // Name carries "#2" for a second function of one name, as the crap key does
	StartLine, EndLine int
	CC                 int
	Coverage, Crap     *float64
	Kind               string // React entry kind, "" for a crapper row
}

// WriteCrapRows replaces the snapshot's rows of the files in paths (every
// row of the snapshot when all is set) with rows.
func (tx *Tx) WriteCrapRows(snapshotID int64, rows []CrapRow, paths []string, all bool) error {
	if all {
		if _, err := tx.exec("DELETE FROM crap_row WHERE snapshot_id = ?", snapshotID); err != nil {
			return err
		}
	} else {
		for _, p := range paths {
			if err := tx.execP("DELETE FROM crap_row WHERE snapshot_id = ? AND path = ?", snapshotID, p); err != nil {
				return err
			}
		}
	}
	for _, r := range rows {
		if err := tx.execP(`INSERT OR REPLACE INTO crap_row(snapshot_id, path, ns, name, start_line, end_line, cc, coverage, crap, kind)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, snapshotID, r.Path, r.NS, r.Name, r.StartLine, r.EndLine, r.CC,
			nullFloat(r.Coverage), nullFloat(r.Crap), r.Kind); err != nil {
			return err
		}
	}
	return nil
}

func nullFloat(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

// CrapRows is the snapshot's scored functions by path and line (nil: assay
// stored none, e.g. it ran before schema 8).
func (s *Store) CrapRows(ctx context.Context, snapshotID int64) ([]CrapRow, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT path, ns, name, start_line, end_line, cc, coverage, crap, kind
		FROM crap_row WHERE snapshot_id = ? ORDER BY path, start_line, ns, name`, snapshotID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CrapRow
	for rows.Next() {
		var r CrapRow
		var cov, crap sql.NullFloat64
		if err := rows.Scan(&r.Path, &r.NS, &r.Name, &r.StartLine, &r.EndLine, &r.CC, &cov, &crap, &r.Kind); err != nil {
			return nil, err
		}
		if cov.Valid {
			r.Coverage = &cov.Float64
		}
		if crap.Valid {
			r.Crap = &crap.Float64
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MeasuredIn is the commit of the snapshot each run was measured in (linked
// to, not carried), by run id; a run no snapshot measured is left out.
func (s *Store) MeasuredIn(ctx context.Context, runIDs []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(runIDs) == 0 {
		return out, nil
	}
	args := make([]any, len(runIDs))
	for i, id := range runIDs {
		args[i] = id
	}
	rows, err := s.r.QueryContext(ctx, `SELECT sr.run_id, s.commit_sha FROM snapshot_run sr JOIN snapshot s ON s.id = sr.snapshot_id
		WHERE sr.carried = 0 AND sr.run_id IN (?`+strings.Repeat(", ?", len(runIDs)-1)+`) ORDER BY s.created, s.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var commit string
		if err := rows.Scan(&id, &commit); err != nil {
			return nil, err
		}
		if _, ok := out[id]; !ok {
			out[id] = commit
		}
	}
	return out, rows.Err()
}
