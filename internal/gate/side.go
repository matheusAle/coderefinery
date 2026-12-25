package gate

import (
	"context"

	"github.com/coderefinery-dev/coderefinery/internal/change"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/stats"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// ReadSide reads what the ratchet compares from one snapshot. Its
// per-function scores are the union's (each site once, whatever the runs
// that mutated it: stats.SitesOf); ch is the change set since the tree its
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
	for _, r := range runs {
		if r.Key.Layer != store.Results {
			continue
		}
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
	}
	sites, mutated, err := stats.SitesOf(ctx, s, runs, ch)
	if err != nil {
		return side, err
	}
	if mutated {
		side.Scores = scoresOf(sites)
	}
	return side, nil
}
