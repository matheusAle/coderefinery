package stats

// The kills of a baseline, in the tree that followed it: what a lost guard
// (findings.LostGuard) is judged against. A site the baseline killed that
// no test of the head runs is a guard the change removed.

import (
	"context"
	"slices"
	"sort"

	"github.com/coderefinery-dev/coderefinery/internal/change"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// Kill is one mutation site a snapshot's runs killed.
type Kill struct {
	Func   store.Func   // its function, its Path in the later tree
	Mutant store.Mutant // a killed row of the site
	// Tests is the tests that killed it as the snapshot reads their ids
	// (store.TestIDs), sorted; the sentinel ("<timeout>") of a kill no
	// test made.
	Tests  []string
	Suites []string // "project suite" of the runs that killed it, sorted
}

// Key is the site's finding key of kind (findings.MutantKey) in the later
// tree. A row stored without Nth (before schema 4) is placed first.
func (k *Kill) Key(kind findings.Kind) findings.Key {
	f, m := k.Func, k.Mutant
	return findings.MutantKey(kind, f.Path, f.Namespace, f.Form, m.Op, m.Original, m.Replacement, max(m.Nth-1, 0))
}

// Kills is the sites a snapshot's usable mutants runs killed (an error run
// is left out), by store.SiteKey in a later tree: ch is the change set from
// the snapshot's tree to it (nil: the same tree). A site of a file ch
// renamed is the renamed path's (store.Current.Follow), so a rename keeps
// its kills; a site of a file ch deleted is left out. A carried run counts
// where it describes the snapshot's tree (store.Current.Site), as the
// union reads it.
func Kills(ctx context.Context, s *store.Store, snap int64, ch *change.Changes) (map[string]*Kill, error) {
	runs, err := s.Runs(ctx, snap)
	if err != nil {
		return nil, err
	}
	ids, err := s.SnapshotTestIDs(ctx, snap)
	if err != nil {
		return nil, err
	}
	cur, err := CurrentTree(ctx, s, runs, nil)
	if err != nil {
		return nil, err
	}
	var later store.Current
	if ch != nil {
		later.Follow(ch.Deleted, ch.Renames)
	}
	out := map[string]*Kill{}
	for _, r := range runs {
		if r.Key.Layer != store.Mutants || r.Status == store.RunError {
			continue
		}
		ms, err := s.Mutants(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		funcs, err := s.MutantFuncs(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			f, ok := funcs[m.Func]
			if !ok || m.Outcome != store.Killed {
				continue
			}
			if f, ok = cur.Site(r.Carried, f); !ok {
				continue
			}
			if f.Path, ok = later.Head(f.Path); !ok {
				continue
			}
			k := store.SiteKey(f, m)
			kill := out[k]
			if kill == nil {
				kill = &Kill{Func: f, Mutant: m, Tests: []string{}}
				out[k] = kill
			}
			by := make([]string, 0, len(m.KilledBy))
			for _, t := range m.KilledBy {
				by = append(by, ids.ID(r, t))
			}
			if len(by) == 0 && m.Sentinel != "" {
				by = []string{m.Sentinel}
			}
			for _, t := range by {
				if !slices.Contains(kill.Tests, t) {
					kill.Tests = append(kill.Tests, t)
				}
			}
			if !slices.Contains(kill.Suites, Label(r)) {
				kill.Suites = append(kill.Suites, Label(r))
			}
			sort.Strings(kill.Tests)
			sort.Strings(kill.Suites)
		}
	}
	return out, nil
}
