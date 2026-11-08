// Package impact is measure's impact mode (docs/design-cli.md §4.4 step 3,
// docs/product-direction.md §5 "what runs in CI on the diff"): from the
// base snapshot (the store's, or a CI bundle's) and the change set
// (internal/change: hunks, renames, the line map), pick the tests a change
// can affect (Select), and once they ran, carry every other test's
// results, coverage, footprints and targets onto the head with their lines
// remapped (Carry), so the head snapshot is complete without running the
// whole suite. A module whose base has no per-test footprints is selected
// whole (module level: unchanged modules keep their runs by input hash).
package impact

import (
	"context"
	"fmt"
	"strings"

	"github.com/matheusAle/coderefinery/internal/change"
	"github.com/matheusAle/coderefinery/internal/store"
)

// Base sources.
const (
	FromStore  = "store"  // a snapshot of the base commit in the project's store
	FromBundle = "bundle" // --base-bundle, unpacked into .coderefinery/work/basestore
)

// Base is the snapshot a change is measured against.
type Base struct {
	Store  *store.Store
	Snap   store.Snapshot
	Commit string // the merge base the snapshot measured
	From   string // FromStore or FromBundle (or the caller's word: diff's checkout)
	owned  bool   // opened by Locate: Close closes it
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

// Close closes a store Locate opened.
func (b *Base) Close() {
	if b != nil && b.owned {
		b.Store.Close()
	}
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

// Fetch unpacks a bundle (a file or URL; export.ReadBundle) into the store
// file dst. measure cannot import export (export reads measure's tree), so
// the CLI passes it in.
type Fetch func(ctx context.Context, dst string) error

// Locate finds the base snapshot of commit: the newest complete, clean
// snapshot of it in the project's store (local), else the bundle (fetch,
// named source in messages) unpacked into .coderefinery/work/basestore/.
// nil without an error: neither has it (the caller measures everything).
func Locate(ctx context.Context, local *store.Store, root, commit, source string, fetch Fetch, tool string) (*Base, error) {
	if local != nil {
		snaps, err := local.Snapshots(ctx)
		if err != nil {
			return nil, err
		}
		for _, snap := range snaps {
			if snap.Commit == commit && !snap.Dirty && snap.Complete {
				return NewBase(ctx, local, snap, FromStore)
			}
		}
	}
	if fetch == nil {
		return nil, nil
	}
	if err := store.ClearWork(root, store.BaseStore); err != nil {
		return nil, err
	}
	if err := fetch(ctx, store.DBPath(store.BaseStore.Path(root))); err != nil {
		return nil, fmt.Errorf("--base-bundle %s: %w", source, err)
	}
	s, err := store.Open(ctx, store.BaseStore.Path(root), store.Options{Tool: tool})
	if err != nil {
		return nil, err
	}
	snaps, err := s.Snapshots(ctx)
	if err != nil || len(snaps) != 1 {
		s.Close()
		if err == nil {
			err = fmt.Errorf("--base-bundle %s holds %d snapshots, want 1", source, len(snaps))
		}
		return nil, err
	}
	if snaps[0].Commit != commit && !ancestor(root, snaps[0].Commit) {
		s.Close()
		return nil, &MismatchError{Source: source, Have: snaps[0].Commit, Want: commit}
	}
	b, err := NewBase(ctx, s, snaps[0], FromBundle)
	if err != nil {
		s.Close()
		return nil, err
	}
	b.owned = true
	return b, nil
}

// ancestor reports whether commit is an ancestor of HEAD: a bundle of an
// older commit of the branch (CI's latest main bundle when the merge base
// has none) is a valid base; the change set is then taken against it.
func ancestor(root, commit string) bool {
	_, err := change.Git(root, "merge-base", "--is-ancestor", commit, "HEAD")
	return commit != "" && err == nil
}

// MismatchError is a bundle of a commit that is not an ancestor of HEAD.
type MismatchError struct{ Source, Have, Want string }

func (e *MismatchError) Error() string {
	return fmt.Sprintf("--base-bundle %s holds a snapshot of %s, which is not an ancestor of HEAD (the merge base is %s)", e.Source, Short(e.Have), Short(e.Want))
}

// trimModule is path relative to the module dir ("." = the root).
func trimModule(rel, path string) string {
	if rel == "." || rel == "" {
		return path
	}
	return strings.TrimPrefix(path, rel+"/")
}
