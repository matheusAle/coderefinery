package refine

// Reading one snapshot's layers back from the store into the shapes the
// analyses take: the kill matrix (internal/testreport), footprint docs
// (internal/footprint) and the coverage universe of the gaps section.

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/logged"
	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// The test rows of a mutants run (internal/mutate's unstablePrefix and
// flakyPrefix) name tests mutate credited with no kill, by class: the
// canary's worker-only failures and the tests that failed at random within
// the run (mutants.confirm-kills). Both are left out of the math.
const (
	unstableWhy = "worker-unstable"
	flakyWhy    = "flaky"
)

// apartTest is a mutants-run row: the test, its class, and why (the row's
// Failure without the class prefix).
type apartTest struct {
	store.Test
	class string
}

// mutant is one stored mutant with the names of its function.
type mutant struct {
	store.Mutant
	Path, Namespace, Name, Form string
	key                         string // store.SiteKey
	own                         bool   // on a version the snapshot's own runs mutated (store.Current.Own)
}

// fileCov is one file's coverage layer: its universe and what ran.
type fileCov struct {
	path, lang string
	gran       string
	exec       store.Bits
	hit        store.Bits
	units      []store.Unit // the units this tool reported for the file (cov.Units)
	taken      store.Bits
}

// runCov is one coverage run's files (their current versions) and its suite.
type runCov struct {
	run   store.Run
	files map[string]fileCov // by path
}

func (r runCov) e2e() bool { return r.run.Suite.Kind == store.KindE2E }

// label is "project suite".
func (r runCov) label() string { return r.run.Module.Dir + " " + r.run.Suite.Name }

// suiteRef names a suite of a project.
type suiteRef struct{ project, suite string }

// data is everything refine reads from one snapshot.
type data struct {
	snap      store.Snapshot
	tests     []store.Test         // results rows of every module, parents left out
	apart     map[string]apartTest // worker-unstable and flaky tests (mutants-run rows), by key
	mutants   []mutant
	docs      []*footprint.Doc
	coverage  []fileCov                         // per file, the union over the suites that are not e2e (design-monorepo §8.2)
	covRuns   []runCov                          // every coverage run, e2e ones included
	projects  []string                          // the project dirs the snapshot's suites name
	kinds     map[string]string                 // test key (as read) -> its suite's declared kind
	noMutants map[string]suiteRef               // test key -> its suite, for tests of a suite with no mutants run in the snapshot
	scoped    map[string]suiteRef               // test key -> its suite, for tests of a suite whose mutants run mutated its project only (measure.ProjectScoped)
	projectOf map[string]string                 // test key (as read) -> its suite's project dir
	copyOf    map[string]string                 // test key (as read, " @<suite>") -> its project dir and bare key: one test's copies share it
	has       map[store.Layer]bool              // some module has a usable run of the layer
	partial   map[store.Layer][]string          // layer -> modules without it
	failed    map[store.Layer]map[string]string // layer -> module -> the note of its error run (why measure could not)
	stale     map[string]bool                   // files whose stored version is not the working tree's
	modules   []string
	notes     []string
	runsOfMod map[string]map[store.Layer]store.Run
	tool      store.ToolExec // the tools' executable lines of the coverage runs: a parser row takes them (store.ToolExec.Exec)
	ids       store.TestIDs  // how test keys read: " @<suite>" on a key two suites of a project share
	logs      []logRow       // what the passing tests of the results runs that captured logs logged
	// uncaptured are the modules whose results run captured no logs
	// (measured before log capture, producer 1); logSuites the suites,
	// per project, whose results run did
	uncaptured []string
	logSuites  map[string][]string
	call       report.Call // the snapshot's one (project, suite), for the measure hints; zero when several
}

// why is, per layer, why measure could not store it, from the error
// runs' notes ("python .: <note>"; modules joined by "; "); a layer is
// left out unless every module without it stored why.
func (d *data) why(layers []store.Layer) map[store.Layer]string {
	if d == nil {
		return nil
	}
	out := map[store.Layer]string{}
	for _, l := range layers {
		var parts []string
		for _, mod := range d.partial[l] {
			note := d.failed[l][mod]
			if note == "" {
				parts = nil
				break
			}
			parts = append(parts, mod+": "+note)
		}
		if len(parts) > 0 {
			out[l] = strings.Join(parts, "; ")
		}
	}
	return out
}

// usable is whether a run can be read: complete (Runs lists only those)
// and measured; a failed results run still holds its tests.
func usable(r store.Run) bool { return r.Status != store.RunError }

// load reads the snapshot's runs. blobs is the working tree's blob per
// path (nil: no staleness check).
func load(ctx context.Context, s *store.Store, snap store.Snapshot, blobs map[string]string) (*data, error) {
	d := &data{snap: snap, apart: map[string]apartTest{}, has: map[store.Layer]bool{}, partial: map[store.Layer][]string{},
		stale: map[string]bool{}, runsOfMod: map[string]map[store.Layer]store.Run{}, failed: map[store.Layer]map[string]string{},
		kinds: map[string]string{}, noMutants: map[string]suiteRef{}, scoped: map[string]suiteRef{}, projectOf: map[string]string{}, copyOf: map[string]string{}}
	runs, err := s.Runs(ctx, snap.ID)
	if err != nil {
		return nil, err
	}
	if d.ids, err = s.SnapshotTestIDs(ctx, snap.ID); err != nil {
		return nil, err
	}
	d.call = report.CallOf(runs)
	cur, err := s.CurrentVersions(ctx, runs)
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		if !slices.Contains(d.projects, r.Module.Dir) {
			d.projects = append(d.projects, r.Module.Dir)
		}
		mod := r.Module.Lang + " " + r.Module.Dir
		if r.Suite.Name != store.DefaultSuite { // a project's suites are read apart (design-monorepo §7)
			mod += " " + r.Suite.Name
		}
		if d.runsOfMod[mod] == nil {
			d.runsOfMod[mod] = map[store.Layer]store.Run{}
			d.modules = append(d.modules, mod)
		}
		if usable(r) {
			d.runsOfMod[mod][r.Key.Layer] = r
		} else if r.Note != "" {
			if d.failed[r.Key.Layer] == nil {
				d.failed[r.Key.Layer] = map[string]string{}
			}
			d.failed[r.Key.Layer][mod] = r.Note
		}
	}
	sort.Strings(d.modules)
	var covRuns []int64
	for _, mod := range d.modules {
		if r, ok := d.runsOfMod[mod][store.Coverage]; ok {
			covRuns = append(covRuns, r.ID)
		}
	}
	if d.tool, err = s.ToolExecOf(ctx, covRuns); err != nil {
		return nil, err
	}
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
			if err := d.loadLogs(ctx, s, mod, r); err != nil {
				return nil, err
			}
			tests, err := s.Tests(ctx, r.ID)
			if err != nil {
				return nil, err
			}
			for _, t := range tests {
				if !t.Parent {
					bare := t.Key
					if t.Key = d.ids.ID(r, bare); t.Key != bare {
						d.copyOf[t.Key] = r.Module.Dir + "\x00" + bare
					}
					d.tests = append(d.tests, t)
					d.projectOf[t.Key] = r.Module.Dir
					if r.Suite.Kind != "" {
						d.kinds[t.Key] = r.Suite.Kind
					}
					if mr, ok := have[store.Mutants]; !ok {
						d.noMutants[t.Key] = suiteRef{project: r.Module.Dir, suite: r.Suite.Name}
					} else if measure.ProjectScoped(mr) {
						d.scoped[t.Key] = suiteRef{project: r.Module.Dir, suite: r.Suite.Name}
					}
				}
			}
		}
		if r, ok := have[store.Mutants]; ok {
			if err := d.loadMutants(ctx, s, r, cur); err != nil {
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
	sort.Strings(d.projects)
	d.coverage = d.union()
	d.mutants = unionMutants(d.mutants)
	return d, nil
}

// unionMutants is one row per site (store.SiteKey) over the suites'
// mutants runs (design-monorepo §9.2): killed when any suite killed it, by
// the union of their killers; else survived when any suite ran it; else
// uncovered. The row stands where the snapshot's tree has it when a run of
// the tree mutated its file.
func unionMutants(ms []mutant) []mutant {
	rank := map[store.Outcome]int{store.Killed: 2, store.Survived: 1}
	at := map[string]int{}
	var out []mutant
	for _, m := range ms {
		i, seen := at[m.key]
		if !seen {
			at[m.key] = len(out)
			out = append(out, m)
			continue
		}
		u := &out[i]
		if m.own && !u.own { // the tree's row stands for the site
			*u, m = m, *u
		}
		if rank[m.Outcome] > rank[u.Outcome] {
			u.Outcome, u.Sentinel = m.Outcome, m.Sentinel
		}
		for _, t := range m.KilledBy {
			if !slices.Contains(u.KilledBy, t) {
				u.KilledBy = append(u.KilledBy, t)
			}
		}
		sort.Strings(u.KilledBy)
	}
	return out
}

// union is each file's coverage over the runs that are not e2e: lines and
// taken units OR'ed, reported units merged (unit ordinals are per file
// version, and only current versions are loaded), in path order.
func (d *data) union() []fileCov {
	byPath := map[string]*fileCov{}
	var paths []string
	for _, rc := range d.covRuns {
		if rc.e2e() {
			continue
		}
		for _, p := range sortedKeys(rc.files) {
			c := rc.files[p]
			u := byPath[p]
			if u == nil {
				cp := c
				cp.units = append([]store.Unit(nil), c.units...)
				byPath[p], paths = &cp, append(paths, p)
				continue
			}
			if len(u.units) == 0 && len(c.units) > 0 {
				u.gran = c.gran
			}
			if u.lang == measure.CommandLang { // an opaque command's runs name no language: a runner's does
				u.lang = c.lang
			}
			u.exec, u.hit, u.taken = store.Or(u.exec, c.exec), store.Or(u.hit, c.hit), store.Or(u.taken, c.taken)
			have := map[int]bool{}
			for _, x := range u.units {
				have[x.Ord] = true
			}
			for _, x := range c.units {
				if !have[x.Ord] {
					u.units = append(u.units, x)
				}
			}
			sort.Slice(u.units, func(a, b int) bool { return u.units[a].Ord < u.units[b].Ord })
		}
	}
	sort.Strings(paths)
	out := make([]fileCov, len(paths))
	for i, p := range paths {
		out[i] = *byPath[p]
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// loadMutants reads a mutants run's sites of the snapshot's tree (cur: a
// carried run's sites of a form that changed since are left out) and its
// left-out tests.
func (d *data) loadMutants(ctx context.Context, s *store.Store, r store.Run, cur *store.Current) error {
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
		if !cur.Mutant(f) {
			continue
		}
		for k, t := range m.KilledBy {
			m.KilledBy[k] = d.ids.ID(r, t)
		}
		d.mutants = append(d.mutants, mutant{Mutant: m, Path: f.Path, Namespace: f.Namespace, Name: f.Name, Form: f.Form,
			key: store.SiteKey(f, m), own: cur.Own(f)})
	}
	tests, err := s.Tests(ctx, r.ID)
	if err != nil {
		return err
	}
	for _, t := range tests {
		for _, class := range []string{unstableWhy, flakyWhy} {
			if why, ok := strings.CutPrefix(t.Failure, class+": "); ok {
				t.Failure, t.Key = why, d.ids.ID(r, t.Key)
				d.apart[t.Key] = apartTest{t, class}
				break
			}
		}
	}
	return nil
}

// loadLogs reads what a results run's passing tests logged, their test ids
// as the snapshot reads them; a run measured before log capture is noted.
func (d *data) loadLogs(ctx context.Context, s *store.Store, mod string, r store.Run) error {
	if !store.LogsCaptured(r) {
		d.uncaptured = append(d.uncaptured, mod)
		return nil
	}
	if d.logSuites == nil {
		d.logSuites = map[string][]string{}
	}
	d.logSuites[r.Module.Dir] = append(d.logSuites[r.Module.Dir], r.Suite.Name)
	logs, err := s.Logs(ctx, r.ID)
	if err != nil {
		return err
	}
	for _, l := range logs {
		test := l.Test
		if test != logged.SuiteTest {
			test = d.ids.ID(r, test)
		}
		d.logs = append(d.logs, logRow{Log: l, project: r.Module.Dir, suite: r.Suite.Name, test: test})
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
	rc := runCov{run: r, files: map[string]fileCov{}}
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
		fc := fileCov{path: f.Path, lang: r.Module.Lang, gran: f.Granularity, exec: d.tool.Exec(f), hit: f.Hit, taken: f.Taken}
		for _, u := range units {
			if f.Units.Has(u.Ord) {
				fc.units = append(fc.units, u)
			}
		}
		out[f.FileVersion] = fc
		rc.files[f.Path] = fc
	}
	d.covRuns = append(d.covRuns, rc)
	return out, nil
}

// loadFootprints rebuilds the module's footprint doc: the universe of each
// file (its units of the kinds the footprints use: the unit table of a
// file version also holds the coverage layer's units, JaCoCo line counts
// beside the footprint's probes; and the executable lines of the coverage
// layer), each test's lines, units and setup-only parts, and its direct
// targets. The doc's granularity follows its unit kinds.
func (d *data) loadFootprints(ctx context.Context, s *store.Store, r store.Run, cov map[int64]fileCov, blobs map[string]string) error {
	fps, err := s.Footprints(ctx, r.ID)
	if err != nil {
		return err
	}
	targets, err := s.Targets(ctx, r.ID)
	if err != nil {
		return err
	}
	units := map[int64]map[int]store.Unit{} // current file versions only
	paths := map[int64]string{}
	visit := func(fv int64, path string) error {
		if _, done := paths[fv]; done {
			return nil
		}
		paths[fv] = path
		cur, err := current(ctx, s, blobs, path, fv)
		if err != nil || !cur {
			if err == nil {
				d.stale[path] = true
			}
			return err
		}
		us, err := s.Units(ctx, fv)
		if err != nil {
			return err
		}
		units[fv] = map[int]store.Unit{}
		for _, u := range us {
			units[fv][u.Ord] = u
		}
		return nil
	}
	kinds := map[string]bool{}
	for _, fp := range fps {
		if err := visit(fp.FileVersion, fp.Path); err != nil {
			return err
		}
		for _, o := range fp.Units.Ints() {
			if u, ok := units[fp.FileVersion][o]; ok {
				kinds[u.Kind] = true
			}
		}
	}
	for _, g := range targets {
		if err := visit(g.FileVersion, g.Path); err != nil {
			return err
		}
	}
	doc := &footprint.Doc{Format: footprint.Format, Language: r.Module.Lang, Module: r.Module.Dir, Files: map[string]*footprint.File{},
		Tests: map[string]*footprint.Test{}, Targets: footprint.TargetFunction, Granularity: granularityOf(kinds)}
	for fv, byOrd := range units {
		f := &footprint.File{Lines: []int{}, Units: []footprint.Unit{}}
		ords := make([]int, 0, len(byOrd))
		for o := range byOrd {
			ords = append(ords, o)
		}
		sort.Ints(ords)
		for _, o := range ords {
			if u := byOrd[o]; kinds[u.Kind] {
				f.Units = append(f.Units, footprint.Unit{ID: u.UID, Kind: u.Kind, Line: u.Line, Column: u.Column, EndLine: u.EndLine,
					EndColumn: u.EndColumn, To: u.To, Arm: u.Arm, Of: u.Of, Type: u.Type})
			}
		}
		if c, ok := cov[fv]; ok {
			f.Lines = c.exec.Ints()
		}
		doc.Files[paths[fv]] = f
	}
	uids := func(fv int64, b store.Bits) []string {
		out := []string{}
		for _, o := range b.Ints() {
			if u, ok := units[fv][o]; ok && kinds[u.Kind] {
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
		t := test(d.ids.ID(r, fp.Test))
		if units[fp.FileVersion] == nil {
			continue // changed since measure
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
		t := test(d.ids.ID(r, g.Test))
		if units[g.FileVersion] != nil {
			t.Targets = append(t.Targets, footprint.Target{File: g.Path, Line: g.Line, Name: g.Name})
		}
	}
	if len(doc.Tests) == 0 {
		d.notes = append(d.notes, fmt.Sprintf("%s %s: the footprints run holds no test", r.Module.Lang, r.Module.Dir))
		return nil
	}
	d.docs = append(d.docs, doc)
	return nil
}

// granularityOf is a footprint's granularity from its unit kinds: llvm
// regions (Rust; its branch records ride along), JaCoCo probes, Go blocks,
// branch arms (coverage.py arcs, Istanbul arms), else lines.
func granularityOf(kinds map[string]bool) string {
	switch {
	case kinds[footprint.KindRegion]:
		return footprint.GranRegion
	case kinds[footprint.KindProbe]:
		return footprint.GranProbe
	case kinds[footprint.KindBlock], kinds[footprint.KindElse]:
		return footprint.GranBlock
	case len(kinds) > 0:
		return footprint.GranBranch
	}
	return footprint.GranLine
}
