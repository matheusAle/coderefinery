package gate

import (
	"context"

	"github.com/coderefinery-dev/coderefinery/internal/change"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/refine"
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
	logsJudged(&side, runs)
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

// logsJudged leaves the logs section of a side unjudged when its results
// runs did not all capture logs (stored before log capture, or none): a
// baseline measured by an earlier version holds no logs, which is not "no
// logged errors", so its stored findings of the section are dropped too.
func logsJudged(side *Side, runs []store.Run) {
	ok, why := refine.LogsJudged(runs)
	if ok {
		return
	}
	kept := side.Findings[:0]
	for _, f := range side.Findings {
		if sectionOf[f.Kind] != refine.Logs {
			kept = append(kept, f)
		}
	}
	side.Findings = kept
	if side.judged(refine.Logs) {
		side.NotJudged = append(side.NotJudged, report.NotJudged{Layer: findings.Refine, Section: refine.Logs, Reason: why})
	}
}
