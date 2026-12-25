// Package impact is measure's impact mode (docs/design-cli.md §4.4 step 3,
// docs/design-monorepo.md §10, measure --base REF --affected): from the
// baseline snapshot in the store and the change set (internal/change:
// hunks, renames, the line map), pick the tests of a call's suite a change
// can affect (Select), and once they ran, carry every other test's
// results, coverage, footprints and targets onto the head with their lines
// remapped (Carry), so the head snapshot is complete without running the
// whole suite. A suite whose baseline has no per-test footprints runs
// whole.
package impact

import (
	"context"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/change"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// FromStore is a base found in the project's store (Locate).
const FromStore = "store"

// Base is the snapshot a change is measured against.
type Base struct {
	Store  *store.Store
	Snap   store.Snapshot
	Commit string                // the commit the snapshot measured
	From   string                // FromStore
	suites map[string]ModuleRuns // by module and suite name (Suite)
}

// ModuleRuns are a suite's runs in the base snapshot (ID 0 = not measured).
type ModuleRuns struct {
	Results, Coverage, Footprints, Mutants store.Run
}

// Has reports whether the layer was measured (a complete run that is not
// an error run).
func (m ModuleRuns) Has(l store.Layer) bool {
	r := m.of(l)
	return r.ID != 0 && r.Status != store.RunError
}

func (m ModuleRuns) of(l store.Layer) store.Run {
	switch l {
	case store.Results:
		return m.Results
	case store.Coverage:
		return m.Coverage
	case store.Footprints:
		return m.Footprints
	case store.Mutants:
		return m.Mutants
	}
	return store.Run{}
}

func suiteKey(dir, lang, suite string) string { return lang + "\x00" + dir + "\x00" + suite }

// newBase wraps an open store and its snapshot of the base commit.
func newBase(ctx context.Context, s *store.Store, snap store.Snapshot) (*Base, error) {
	b := &Base{Store: s, Snap: snap, Commit: snap.Commit, From: FromStore}
	return b, b.load(ctx)
}

func (b *Base) load(ctx context.Context) error {
	runs, err := b.Store.Runs(ctx, b.Snap.ID)
	if err != nil {
		return err
	}
	b.suites = map[string]ModuleRuns{}
	for _, r := range runs {
		u := suiteKey(r.Module.Dir, r.Module.Lang, r.Suite.Name)
		b.suites[u] = b.suites[u].with(r)
	}
	return nil
}

// with is m holding r as its run of r's layer.
func (m ModuleRuns) with(r store.Run) ModuleRuns {
	switch r.Key.Layer {
	case store.Results:
		m.Results = r
	case store.Coverage:
		m.Coverage = r
	case store.Footprints:
		m.Footprints = r
	case store.Mutants:
		m.Mutants = r
	}
	return m
}

// Suite is the base runs of a (project, suite) of a call (ok false: the
// base never measured it): the project's module of the runner's language.
func (b *Base) Suite(dir, lang, suite string) (ModuleRuns, bool) {
	m, ok := b.suites[suiteKey(dir, lang, suite)]
	return m, ok
}

// Short is the base commit as printed.
func (b *Base) Short() string { return Short(b.Commit) }

// Short is a commit's first 10 characters.
func Short(commit string) string {
	if len(commit) > 10 {
		return commit[:10]
	}
	return commit
}

// Locate finds the base snapshot of commit in the project's store: the
// newest complete, clean snapshot of it. nil without an error: the store
// has none.
func Locate(ctx context.Context, local *store.Store, commit string) (*Base, error) {
	snaps, err := local.Snapshots(ctx)
	if err != nil {
		return nil, err
	}
	for _, snap := range snaps {
		if snap.Commit == commit && !snap.Dirty && snap.Complete {
			return newBase(ctx, local, snap)
		}
	}
	return nil, nil
}

// Baseline is the baseline of --base ref (docs/design-monorepo.md §10.1):
// the store's snapshot of merge-base(HEAD, ref) (Locate), else the newest
// complete, clean snapshot of an ancestor of the merge base, whose commit
// is then the base (and the change set's). It returns the merge base too;
// a nil Base without an error: the store has no usable snapshot.
func Baseline(ctx context.Context, s *store.Store, root, ref string) (*Base, string, error) {
	commit, err := change.MergeBase(root, ref)
	if err != nil || s == nil {
		return nil, commit, err
	}
	if b, err := Locate(ctx, s, commit); err != nil || b != nil {
		return b, commit, err
	}
	snaps, err := s.Snapshots(ctx)
	if err != nil {
		return nil, commit, err
	}
	tried := map[string]bool{commit: true}
	for _, snap := range snaps { // newest first
		if snap.Dirty || !snap.Complete || tried[snap.Commit] {
			continue
		}
		tried[snap.Commit] = true
		if _, err := change.Git(root, "merge-base", "--is-ancestor", snap.Commit, commit); err == nil {
			b, err := newBase(ctx, s, snap)
			return b, commit, err
		}
	}
	return nil, commit, nil
}

// trimModule is path relative to the module dir ("." = the root).
func trimModule(rel, path string) string {
	if rel == "." || rel == "" {
		return path
	}
	return strings.TrimPrefix(path, rel+"/")
}
