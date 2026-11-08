package refine

// Reading one snapshot's layers back from the store into the shapes the
// analyses take: the kill matrix (internal/testreport), footprint docs
// (internal/footprint) and the coverage universe of the gaps section.

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/store"
)

// unstablePrefix marks a worker-unstable test row of a mutants run
// (internal/mutate.UnstablePrefix: the canary's worker-only failures).
const unstablePrefix = "worker-unstable: "

// mutant is one stored mutant with the names of its function.
type mutant struct {
	store.Mutant
	Path, Namespace, Name, Form string
}

// fileCov is one file's coverage layer: its universe and what ran.
type fileCov struct {
	path, lang string
	gran       string
	exec       store.Bits
	units      []store.Unit // the units this tool reported for the file (cov.Units)
	taken      store.Bits
}

// data is everything refine reads from one snapshot.
type data struct {
	snap      store.Snapshot
	tests     []store.Test          // results rows of every module, parents left out
	unstable  map[string]store.Test // worker-unstable tests (mutate's canary), by key
	mutants   []mutant
	docs      []*footprint.Doc
	coverage  []fileCov
	has       map[store.Layer]bool     // some module has a usable run of the layer
	partial   map[store.Layer][]string // layer -> modules without it
	stale     map[string]bool          // files whose stored version is not the working tree's
	modules   []string
	notes     []string
	runsOfMod map[string]map[store.Layer]store.Run
}

// usable is whether a run can be read: complete (Runs lists only those)
// and measured; a failed results run still holds its tests.
func usable(r store.Run) bool { return r.Status != store.RunError }

// load reads the snapshot's runs. blobs is the working tree's blob per
// path (nil: no staleness check).
func load(ctx context.Context, s *store.Store, snap store.Snapshot, blobs map[string]string) (*data, error) {
	d := &data{snap: snap, unstable: map[string]store.Test{}, has: map[store.Layer]bool{}, partial: map[store.Layer][]string{},
		stale: map[string]bool{}, runsOfMod: map[string]map[store.Layer]store.Run{}}
	runs, err := s.Runs(ctx, snap.ID)
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		mod := r.Module.Lang + " " + r.Module.Dir
		if d.runsOfMod[mod] == nil {
			d.runsOfMod[mod] = map[store.Layer]store.Run{}
			d.modules = append(d.modules, mod)
		}
		if usable(r) {
			d.runsOfMod[mod][r.Key.Layer] = r
		}
	}
	sort.Strings(d.modules)
	for _, mod := range d.modules {
		have := d.runsOfMod[mod]
		for _, l := range []store.Layer{store.Results, store.Coverage, store.Footprints, store.Mutants} {
			if _, ok := have[l]; ok {
				d.has[l] = true
			} else {
				d.partial[l] = append(d.partial[l], mod)
			}
		}
	}
	for _, mod := range d.modules {
		have := d.runsOfMod[mod]
		if r, ok := have[store.Results]; ok {
			tests, err := s.Tests(ctx, r.ID)
			if err != nil {
				return nil, err
			}
			for _, t := range tests {
				if !t.Parent {
					d.tests = append(d.tests, t)
				}
			}
		}
		if r, ok := have[store.Mutants]; ok {
			if err := d.loadMutants(ctx, s, r); err != nil {
				return nil, err
			}
		}
		var cov map[int64]fileCov
		if r, ok := have[store.Coverage]; ok {
			if cov, err = d.loadCoverage(ctx, s, r, blobs); err != nil {
				return nil, err
			}
		}
		if r, ok := have[store.Footprints]; ok {
			if err := d.loadFootprints(ctx, s, r, cov, blobs); err != nil {
				return nil, err
			}
		}
	}
	return d, nil
}

func (d *data) loadMutants(ctx context.Context, s *store.Store, r store.Run) error {
	ms, err := s.Mutants(ctx, r.ID)
	if err != nil {
		return err
	}
	funcs, err := s.MutantFuncs(ctx, r.ID)
	if err != nil {
		return err
	}
	for _, m := range ms {
		f := funcs[m.Func]
		d.mutants = append(d.mutants, mutant{Mutant: m, Path: f.Path, Namespace: f.Namespace, Name: f.Name, Form: f.Form})
	}
	tests, err := s.Tests(ctx, r.ID)
	if err != nil {
		return err
	}
	for _, t := range tests {
		if strings.HasPrefix(t.Failure, unstablePrefix) {
			t.Failure = strings.TrimPrefix(t.Failure, unstablePrefix)
			d.unstable[t.Key] = t
		}
	}
	return nil
}

// current is whether the stored version of path is the working tree's.
func current(ctx context.Context, s *store.Store, blobs map[string]string, path string, fv int64) (bool, error) {
	if blobs == nil {
		return true, nil
	}
	blob, ok := blobs[path]
	if !ok {
		return false, nil
	}
	v, found, err := s.FindFileVersion(ctx, path, blob)
	return found && v.ID == fv, err
}

func (d *data) loadCoverage(ctx context.Context, s *store.Store, r store.Run, blobs map[string]string) (map[int64]fileCov, error) {
	files, err := s.Coverage(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	out := map[int64]fileCov{}
	for _, f := range files {
		ok, err := current(ctx, s, blobs, f.Path, f.FileVersion)
		if err != nil {
			return nil, err
		}
		if !ok {
			d.stale[f.Path] = true
			continue
		}
		units, err := s.Units(ctx, f.FileVersion)
		if err != nil {
			return nil, err
		}
		fc := fileCov{path: f.Path, lang: r.Module.Lang, gran: f.Granularity, exec: f.Exec, taken: f.Taken}
		for _, u := range units {
			if f.Units.Has(u.Ord) {
				fc.units = append(fc.units, u)
			}
		}
		out[f.FileVersion] = fc
		d.coverage = append(d.coverage, fc)
	}
	return out, nil
}

// loadFootprints rebuilds the module's footprint doc: the universe of each
// file (its units, and the executable lines of the coverage layer), each
// test's lines, units and setup-only parts, and its direct targets.
func (d *data) loadFootprints(ctx context.Context, s *store.Store, r store.Run, cov map[int64]fileCov, blobs map[string]string) error {
	fps, err := s.Footprints(ctx, r.ID)
	if err != nil {
		return err
	}
	targets, err := s.Targets(ctx, r.ID)
	if err != nil {
		return err
	}
	doc := &footprint.Doc{Format: footprint.Format, Language: r.Module.Lang, Module: r.Module.Dir, Files: map[string]*footprint.File{},
		Tests: map[string]*footprint.Test{}, Targets: footprint.TargetFunction}
	units := map[int64]map[int]store.Unit{}
	paths := map[int64]string{}
	ok := map[int64]bool{}
	file := func(fv int64, path string) (bool, error) {
		if seen, done := ok[fv]; done {
			return seen, nil
		}
		cur, err := current(ctx, s, blobs, path, fv)
		if err != nil || !cur {
			if !cur {
				d.stale[path] = true
			}
			ok[fv] = false
			return false, err
		}
		us, err := s.Units(ctx, fv)
		if err != nil {
			return false, err
		}
		f := &footprint.File{Lines: []int{}, Units: []footprint.Unit{}}
		units[fv] = map[int]store.Unit{}
		for _, u := range us {
			units[fv][u.Ord] = u
			f.Units = append(f.Units, footprint.Unit{ID: u.UID, Kind: u.Kind, Line: u.Line, Column: u.Column, EndLine: u.EndLine,
				EndColumn: u.EndColumn, To: u.To, Arm: u.Arm, Of: u.Of, Type: u.Type})
		}
		if c, has := cov[fv]; has {
			f.Lines = c.exec.Ints()
			if c.gran != "" {
				f.Granularity = c.gran
				if doc.Granularity == "" {
					doc.Granularity = c.gran
				}
			}
		}
		doc.Files[path] = f
		paths[fv] = path
		ok[fv] = true
		return true, nil
	}
	uids := func(fv int64, b store.Bits) []string {
		out := []string{}
		for _, o := range b.Ints() {
			if u, has := units[fv][o]; has {
				out = append(out, u.UID)
			}
		}
		return out
	}
	test := func(key string) *footprint.Test {
		t := doc.Tests[key]
		if t == nil {
			t = &footprint.Test{Covered: map[string]*footprint.Covered{}, Targets: []footprint.Target{}}
			doc.Tests[key] = t
		}
		return t
	}
	for _, fp := range fps {
		keep, err := file(fp.FileVersion, fp.Path)
		if err != nil {
			return err
		}
		t := test(fp.Test)
		if !keep {
			continue
		}
		c := &footprint.Covered{Lines: fp.Lines.Ints(), Units: uids(fp.FileVersion, fp.Units)}
		if len(fp.SetupLines) > 0 {
			c.SetupLines = fp.SetupLines.Ints()
		}
		if len(fp.SetupUnits) > 0 {
			c.SetupUnits = uids(fp.FileVersion, fp.SetupUnits)
		}
		t.Covered[fp.Path] = c
	}
	for _, g := range targets {
		keep, err := file(g.FileVersion, g.Path)
		if err != nil {
			return err
		}
		t := test(g.Test)
		if keep {
			t.Targets = append(t.Targets, footprint.Target{File: g.Path, Line: g.Line, Name: g.Name})
		}
	}
	if doc.Granularity == "" {
		doc.Granularity = footprint.GranLine
	}
	if len(doc.Tests) == 0 {
		d.notes = append(d.notes, fmt.Sprintf("%s %s: the footprints run holds no test", r.Module.Lang, r.Module.Dir))
		return nil
	}
	d.docs = append(d.docs, doc)
	return nil
}
