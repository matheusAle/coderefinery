package gate

import (
	"context"

	"github.com/matheusAle/coderefinery/internal/findings"
	"github.com/matheusAle/coderefinery/internal/report"
	"github.com/matheusAle/coderefinery/internal/store"
)

// ReadSide reads what the ratchet compares from one snapshot.
func ReadSide(ctx context.Context, s *store.Store, snap store.Snapshot) (Side, error) {
	var side Side
	var err error
	if side.Findings, err = s.Findings(ctx, snap.ID); err != nil {
		return side, err
	}
	rows, err := s.NotJudged(ctx, snap.ID)
	if err != nil {
		return side, err
	}
	for _, r := range rows {
		side.NotJudged = append(side.NotJudged, report.FromStore(r))
	}
	runs, err := s.Runs(ctx, snap.ID)
	if err != nil {
		return side, err
	}
	for _, r := range runs {
		switch r.Key.Layer {
		case store.Results:
			tests, err := s.Tests(ctx, r.ID)
			if err != nil {
				return side, err
			}
			if side.Tests == nil {
				side.Tests = map[string]bool{}
			}
			for _, t := range tests {
				side.Tests[t.Key] = true
			}
		case store.Mutants:
			if err := addScores(ctx, s, r.ID, &side); err != nil {
				return side, err
			}
		}
	}
	return side, nil
}

// addScores adds a mutants run's per-function counts.
func addScores(ctx context.Context, s *store.Store, runID int64, side *Side) error {
	ms, err := s.Mutants(ctx, runID)
	if err != nil {
		return err
	}
	funcs, err := s.MutantFuncs(ctx, runID)
	if err != nil {
		return err
	}
	if side.Scores == nil {
		side.Scores = map[string]Score{}
	}
	for _, m := range ms {
		f, ok := funcs[m.Func]
		if !ok {
			continue
		}
		ref := findings.Ref(f.Path, f.Namespace, f.Form)
		sc := side.Scores[ref]
		sc.Total++
		if m.Outcome == store.Killed {
			sc.Killed++
		}
		side.Scores[ref] = sc
	}
	return nil
}
