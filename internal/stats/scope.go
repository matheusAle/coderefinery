package stats

import (
	"context"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// Span is one scored function: its file, name and lines.
type Span struct {
	Path, NS, Name string
	Lo, Hi         int
}

// Ref is the function as findings name it.
func (sp *Span) Ref() string { return findings.Ref(sp.Path, sp.NS, sp.Name) }

func (sp *Span) is(r store.CrapRow) bool {
	return r.Path == sp.Path && r.NS == sp.NS && r.Name == sp.Name
}

// Scope is what a union tally counts: the files in it (In; nil every
// file) or one function (Fn), and the suites whose results count (Suites;
// nil: none, as for a file or a function).
type Scope struct {
	In     func(path string) bool
	Fn     *Span
	Suites func(r store.Run) bool
}

// Repo is the whole repository: every file, every suite.
func Repo() Scope { return Scope{Suites: func(store.Run) bool { return true }} }

func (sc Scope) file(path string) bool {
	if sc.Fn != nil {
		return path == sc.Fn.Path
	}
	return sc.In == nil || sc.In(path)
}

// lines is the scope's lines of bits in path: all of them, or the
// function's.
func (sc Scope) lines(b store.Bits) int {
	if sc.Fn == nil {
		return b.Count()
	}
	n := 0
	for _, l := range b.Ints() {
		if l >= sc.Fn.Lo && l <= sc.Fn.Hi {
			n++
		}
	}
	return n
}

// Tally counts the scope over the snapshot's union: the coverage of its
// files (lines hit by any suite that is not e2e; e2e apart), their sites
// (killed when any suite killed them), assay's rows and findings of them,
// and the tests of the suites in scope.
func (sn *Snap) Tally(ctx context.Context, s *store.Store, sc Scope) (Tally, error) {
	u, err := sn.Union(ctx, s)
	if err != nil {
		return Tally{}, err
	}
	t := tallyUnion(sn, u, sc)
	if sc.Fn != nil { // a function's arms: the units on its lines
		t.Arms, t.Took = 0, 0
		if l := u.Cov[sc.Fn.Path]; l != nil && l.Arms {
			if t.Arms, t.Took, err = fnArms(ctx, s, l, sc.Fn); err != nil {
				return t, err
			}
		}
	}
	if sc.Suites == nil {
		return t, nil
	}
	tests := map[string]bool{}
	for _, r := range sn.Runs {
		if r.Key.Layer == store.Results && sc.Suites(r) {
			if err := sn.results(ctx, s, r, &t, tests); err != nil {
				return t, err
			}
		}
	}
	if sc.In == nil && sc.Fn == nil {
		tests = nil // the repository: every test finding
	}
	sn.kills(&t, tests)
	return t, nil
}

// TallyUnion counts the files in of a union u of sn's runs (the merged
// gate's, which follows the change set): coverage, arms, sites and assay's
// numbers.
func TallyUnion(sn *Snap, u *Union, in func(string) bool) Tally {
	return tallyUnion(sn, u, Scope{In: in})
}

func tallyUnion(sn *Snap, u *Union, sc Scope) Tally {
	var t Tally
	for _, l := range u.Layers {
		t.Covered = t.Covered || l == string(store.Coverage)
		t.Mutated = t.Mutated || l == string(store.Mutants)
	}
	for path, l := range u.Cov {
		if !sc.file(path) {
			continue
		}
		t.Exec += sc.lines(l.Exec)
		t.Hit += sc.lines(store.And(l.Exec, l.Hit))
		if l.Arms {
			t.Armed = true
			t.Arms += l.Units.Count()
			t.Took += store.And(l.Units, l.Taken).Count()
		}
	}
	for path, l := range u.E2E {
		if sc.file(path) {
			t.E2E = true
			t.E2EExec += sc.lines(l.Exec)
			t.E2EHit += sc.lines(store.And(l.Exec, l.Hit))
		}
	}
	for _, site := range u.Sites {
		if !sc.file(site.Path) || sc.Fn != nil && (site.Line < sc.Fn.Lo || site.Line > sc.Fn.Hi) {
			continue
		}
		switch {
		case site.Killed && site.ByTest:
			t.mutant(store.Killed, "")
		case site.Killed:
			t.mutant(store.Killed, site.Sentinel)
		case site.Ran:
			t.mutant(store.Survived, "")
		default:
			t.mutant(store.Uncovered, "")
		}
	}
	sn.assayed(&t, sc.file, sc.Fn)
	sn.lostGuards(&t, sc.file)
	return t
}

// fnArms is the reported and taken arms on a function's lines.
func fnArms(ctx context.Context, s *store.Store, l *Lines, fn *Span) (arms, took int, err error) {
	units, err := s.Units(ctx, l.FileVersion)
	if err != nil {
		return 0, 0, err
	}
	for _, u := range units {
		if l.Units.Has(u.Ord) && u.Line >= fn.Lo && u.Line <= fn.Hi {
			arms++
			if l.Taken.Has(u.Ord) {
				took++
			}
		}
	}
	return arms, took, nil
}
