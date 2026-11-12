// Package impact is measure's impact mode (docs/design-cli.md §4.4 step 3,
// docs/product-direction.md §5 "what runs in CI on the diff"): from the
// base snapshot (the store's, or the one diff checked out) and the change set
// (internal/change: hunks, renames, the line map), pick the tests a change
// can affect (Select), and once they ran, carry every other test's
// results, coverage, footprints and targets onto the head with their lines
// remapped (Carry), so the head snapshot is complete without running the
// whole suite. A module whose base has no per-test footprints is selected
// whole (module level: unchanged modules keep their runs by input hash).
package impact

import (
	"context"
	"strings"

	"github.com/matheusAle/coderefinery/internal/store"
)

// FromStore is a base found in the project's store (Locate).
const FromStore = "store"

// Base is the snapshot a change is measured against.
type Base struct {
	Store  *store.Store
	Snap   store.Snapshot
	Commit string // the merge base the snapshot measured
	From   string // FromStore, or the caller's word (diff: store, bundle, cache, checkout)
	runs   map[string]ModuleRuns
}

// ModuleRuns are a module's runs in the base snapshot (ID 0 = not measured).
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

func moduleKey(dir, lang string) string { return lang + "\x00" + dir }

// NewBase wraps an open store and its snapshot of the base commit (diff's
// base: the store's, a bundle's or a checkout's).
func NewBase(ctx context.Context, s *store.Store, snap store.Snapshot, from string) (*Base, error) {
	b := &Base{Store: s, Snap: snap, Commit: snap.Commit, From: from}
	return b, b.load(ctx)
}

func (b *Base) load(ctx context.Context) error {
	runs, err := b.Store.Runs(ctx, b.Snap.ID)
	if err != nil {
		return err
	}
	b.runs = map[string]ModuleRuns{}
	for _, r := range runs {
		k := moduleKey(r.Module.Dir, r.Module.Lang)
		m := b.runs[k]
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
		b.runs[k] = m
	}
	return nil
}

// Module is the base runs of a module (ok false: the base never measured it).
func (b *Base) Module(dir, lang string) (ModuleRuns, bool) {
	m, ok := b.runs[moduleKey(dir, lang)]
	return m, ok
}

// Layers is every layer some module of the base measured.
func (b *Base) Layers() map[store.Layer]bool {
	out := map[store.Layer]bool{}
	for _, m := range b.runs {
		for _, l := range []store.Layer{store.Results, store.Coverage, store.Footprints, store.Mutants} {
			if m.of(l).ID != 0 {
				out[l] = true
			}
		}
	}
	return out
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
			return NewBase(ctx, local, snap, FromStore)
		}
	}
	return nil, nil
}

// trimModule is path relative to the module dir ("." = the root).
func trimModule(rel, path string) string {
	if rel == "." || rel == "" {
		return path
	}
	return strings.TrimPrefix(path, rel+"/")
}
