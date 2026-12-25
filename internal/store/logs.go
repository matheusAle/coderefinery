package store

import "context"

// LogsProducer is the results layer's producer from which a run holds what
// its passing tests logged (schema 11): a results run of an earlier
// producer captured nothing, which is not "nothing logged".
const LogsProducer = 2

// LogsCaptured reports whether r is a results run that captured logs.
func LogsCaptured(r Run) bool { return r.Key.Layer == Results && r.Key.Producer >= LogsProducer }

// Log is one signature a test of a results run logged (schema 11,
// internal/logged.Entry): its kind (error, warning or swallowed), the
// normalized signature, a sample as logged, the source location the output
// named and how many times.
type Log struct {
	Test      string // canonical test id as the run's test rows hold it; "(suite)" for output no test owns
	Kind      string
	Signature string
	Sample    string
	File      string // repo-relative, "" when the output named none
	Line      int
	Count     int
}

// Logs stores what the run's tests logged.
func (w *RunWriter) Logs(logs []Log) error {
	for _, l := range logs {
		if err := w.tx.execP(`INSERT INTO log(run_id, test, kind, signature, sample, file, line, count) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			w.id, l.Test, l.Kind, l.Signature, l.Sample, l.File, l.Line, l.Count); err != nil {
			return err
		}
	}
	return nil
}

// Logs is what a run's tests logged, by test, kind and signature.
func (s *Store) Logs(ctx context.Context, runID int64) ([]Log, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT test, kind, signature, sample, file, line, count FROM log WHERE run_id = ?
		ORDER BY test, kind, signature`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Log
	for rows.Next() {
		var l Log
		if err := rows.Scan(&l.Test, &l.Kind, &l.Signature, &l.Sample, &l.File, &l.Line, &l.Count); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
