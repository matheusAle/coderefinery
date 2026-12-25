package refine

// Lost guards: a mutation site the baseline killed that no test runs now
// (the same site, store.SiteKey, its file followed through a rename). A
// change that deletes the only tests running a line leaves its mutants
// uncovered, which alone is advice; a kill the baseline had is a guard the
// change removed, so it is a gate finding (findings.LostGuard). Only a
// refine given a baseline (the gates' Options.Baseline, or --base) knows
// what the baseline killed; one without stores a not-judged row named
// stats.LostGuardsSection (no section of its own: lost guards are listed in
// gaps; the row is never printed), so `decide prune` keeps the lost-guard
// decisions and stats has no lost_guards number.

import (
	"context"
	"fmt"
	"strings"

	gitchange "github.com/coderefinery-dev/coderefinery/internal/change"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/impact"
	"github.com/coderefinery-dev/coderefinery/internal/stats"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// noBaseline is the stored reason of a refine that judged no lost guard.
const noBaseline = "no baseline: lost guards need refine --base REF or a gate run (measure --base REF --gate, store merge --gate)"

// baseKills is the sites the baseline killed, by store.SiteKey on the
// working tree (stats.Kills, through the change set since the baseline's
// commit); ok is false with no baseline. A baseline that is the snapshot
// itself has no kill to lose.
func baseKills(ctx context.Context, s *store.Store, opts Options, head store.Snapshot) (map[string]*stats.Kill, bool, error) {
	base, ok, err := baselineOf(ctx, s, opts)
	if err != nil || !ok {
		return nil, false, err
	}
	if base.ID == head.ID {
		return map[string]*stats.Kill{}, true, nil
	}
	ch, err := gitchange.ReadChanges(opts.Root, base.Commit)
	if err != nil {
		return nil, false, err
	}
	kills, err := stats.Kills(ctx, s, base.ID, ch)
	return kills, err == nil, err
}

// baselineOf is opts.Baseline, else with --base the store's snapshot of
// merge-base(HEAD, REF) or of its newest stored ancestor (the gates'
// baseline, impact.Baseline); ok is false when there is none.
func baselineOf(ctx context.Context, s *store.Store, opts Options) (store.Snapshot, bool, error) {
	if opts.Baseline != 0 {
		snap, ok, err := s.SnapshotByID(ctx, opts.Baseline)
		if err == nil && !ok {
			err = fmt.Errorf("refine: the baseline snapshot %d is not in the store", opts.Baseline)
		}
		return snap, ok, err
	}
	if opts.Base == "" {
		return store.Snapshot{}, false, nil
	}
	b, _, err := impact.Baseline(ctx, s, opts.Root, opts.Base)
	if err != nil || b == nil {
		return store.Snapshot{}, false, err
	}
	return b.Snap, true, nil
}

// lostText is a lost guard's row text: the mutation and the tests that
// killed it on the base (up to shownCovering, then +N more).
func lostText(mu mutant, killers []string) string {
	by := ""
	if len(killers) > 0 {
		by = " by " + strings.Join(killers[:min(shownCovering, len(killers))], ", ")
		if len(killers) > shownCovering {
			by += fmt.Sprintf(" +%d more", len(killers)-shownCovering)
		}
	}
	return "lost guard: " + change(mu) + " · killed on the base" + by + ", no test runs this line now"
}

// lostNote closes a gaps section with lost guards: what fixes one.
const lostNote = `lost guard (the base killed it, no test runs its line now): restore a test that runs the line and kills it, ` +
	`or coderefinery decide accept ID --why "<reason>"`

// lostNotJudged is the stored row of a refine that judged no lost guard.
func lostNotJudged() store.NotJudged {
	return store.NotJudged{Layer: findings.Refine, Section: stats.LostGuardsSection, Reason: noBaseline}
}
