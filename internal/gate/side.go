package gate

import (
	"context"

	"github.com/matheusAle/coderefinery/internal/change"
	"github.com/matheusAle/coderefinery/internal/report"
	"github.com/matheusAle/coderefinery/internal/store"
)

// ReadSide reads what the ratchet compares from one snapshot. Its
// per-function scores are the union's (each site once, whatever the runs
// that mutated it: readUnion); ch is the change set since the tree its
// carried runs measured (nil: the snapshot's tree is theirs).
func ReadSide(ctx context.Context, s *store.Store, snap store.Snapshot, ch *change.Changes) (Side, error) {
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
	cur, err := currentTree(ctx, s, runs, ch)
	if err != nil {
		return side, err
	}
	at, mutated := map[string]*unionSite{}, false
	var sites []*unionSite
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
			if r.Status == store.RunError {
				continue
			}
			mutated = true
			if err := addSites(ctx, s, r, cur, at, &sites); err != nil {
				return side, err
			}
		}
	}
	if mutated {
		side.Scores = scoresOf(sites)
	}
	return side, nil
}
