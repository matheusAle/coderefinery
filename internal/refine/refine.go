// Package refine is `coderefinery refine` (docs/design-cli.md §2.4): test
// relevance over the store. It reads one snapshot's results, coverage,
// per-test footprints and mutants (it never runs a test) and judges:
//
//   - gaps: surviving and uncovered mutants, lost guards (a site the
//     baseline killed that no test runs now: Options.Baseline, --base;
//     lostguard.go), untested branch arms;
//   - kills: zero-kill and shadowed tests over the kill matrix (unique
//     kills, the greedy covering set; internal/testreport);
//   - footprints: re-tested dependency, only guard, same path, same
//     assertion (internal/footprint; advice);
//   - dups: duplicated test functions (the dry engine over test files);
//   - levels: the same function killed at several test levels (advice);
//   - logs: what passing tests logged (logged errors, warnings and
//     swallowed failures; logs.go).
//
// Findings get stable keys (internal/findings), are written to the
// working tree's snapshot in one transaction, and render through
// internal/report. A section whose layer was not measured is "not judged".
package refine

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/assay"
	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/decisions"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/stats"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testreport"
	"github.com/coderefinery-dev/coderefinery/internal/testresult"
)

// Sections, in print order (the --only names).
const (
	Gaps       = "gaps"
	Kills      = "kills"
	Footprints = "footprints"
	Dups       = "dups"
	Levels     = "levels"
	Logs       = "logs"
)

// SectionNames is every section in print order.
var SectionNames = []string{Gaps, Kills, Footprints, Dups, Levels, Logs}

// needs is the store layers each section reads (dups reads none).
var needs = map[string][]store.Layer{
	Gaps:       {store.Coverage, store.Mutants},
	Kills:      {store.Results, store.Mutants},
	Footprints: {store.Footprints, store.Mutants},
	Levels:     {store.Results, store.Mutants},
	Logs:       {store.Results},
}

// Options is a parsed `coderefinery refine`.
type Options struct {
	Root        string // absolute
	Config      config.Config
	Positionals []string        // path or substring filters on what is listed
	Only        map[string]bool // nil = every section; named sections are required (report.Exit)
	Group       bool            // one row per parametrized test (cases fold onto their base)
	Changed     bool            // list only findings in changed files (math over everything)
	Base        string          // --base REF: list only findings in files changed since merge-base(HEAD, REF), and lost guards against its baseline
	// Baseline is the snapshot whose kills make lost guards (the gates'
	// baseline); 0: with Base, the store's snapshot of the merge base or of
	// an ancestor (impact.Baseline), else none.
	Baseline   int64
	ReportOnly bool
	Tool       string
	Store      string // the store's file (--store resolved); "" = <root>/.coderefinery/coderefinery.db
	Stderr     io.Writer
	Now        func() time.Time
}

func (o Options) wants(section string) bool { return o.Only == nil || o.Only[section] }

// Result is what refine judged.
type Result struct {
	Snapshot  *report.Snapshot
	Findings  []findings.Finding // every finding (written to the store), worst first
	Shown     []findings.Finding // the ones listed (--changed, filters)
	NotJudged []report.NotJudged
	Sections  map[string]any // JSON section data
	Text      []report.Section
	Notes     []string // stderr lines
	// NotRun is the test files no stored suite's results name (advice,
	// design-monorepo §13.3 G1): never gating, never changing Exit.
	NotRun []string
	Exit   int
}

// Run judges the snapshot of the working tree and stores the findings.
func Run(ctx context.Context, opts Options) (*Result, error) {
	if opts.Stderr == nil {
		opts.Stderr = io.Discard
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	tree, err := measure.ReadTree(opts.Root)
	if err != nil {
		return nil, err
	}
	res := &Result{Sections: map[string]any{}}
	var s *store.Store
	var d *data
	if dbPath := store.PathFor(opts.Root, opts.Store); discover.IsFile(dbPath) {
		if s, err = store.Open(ctx, opts.Root, store.Options{Tool: opts.Tool, Path: dbPath}); err != nil {
			return nil, err
		}
		defer s.Close()
		if d, err = readSnapshot(ctx, s, tree, res); err != nil {
			return nil, err
		}
	}
	j := &judge{opts: opts, root: opts.Root, d: d, res: res, byKey: map[findings.Key]bool{}, extraFiles: map[findings.Key][]string{},
		tableRows: map[*report.Table][]rowRef{}}
	if d != nil && opts.wants(Gaps) && d.has[store.Mutants] {
		if j.lost, j.lostJudged, err = baseKills(ctx, s, opts, d.snap); err != nil {
			return nil, err
		}
	}
	if err := j.all(); err != nil {
		return nil, err
	}
	if s != nil && d != nil {
		if res.NotRun, err = assay.NotRunBySuite(ctx, s, opts.Root, d.snap.ID, opts.Config.Paths.Exclude); err != nil {
			return nil, err
		}
		if len(res.NotRun) > 0 {
			res.Sections[assay.NotRunSection] = res.NotRun
			res.Text = append(res.Text, assay.NotRunText(res.NotRun))
		}
	}
	if s != nil {
		if err := j.decide(ctx, s); err != nil {
			return nil, err
		}
		if err := s.Update(ctx, func(tx *store.Tx) error {
			snap, err := tx.Snapshot(tree.Commit, tree.Hash, tree.Dirty)
			if err != nil {
				return err
			}
			if res.Snapshot == nil {
				res.Snapshot = report.SnapshotOf(snap)
			}
			njs := report.ToStore(res.NotJudged)
			if !j.lostJudged {
				njs = append(njs, lostNotJudged())
			}
			return tx.WriteFindings(snap.ID, findings.Refine, res.Findings, njs)
		}); err != nil {
			return nil, err
		}
	}
	findings.Sort(res.Findings)
	if res.Shown, err = j.shown(); err != nil {
		return nil, err
	}
	require := append([]string(nil), opts.Config.Gates.Require...)
	for name := range opts.Only {
		for _, l := range needs[name] {
			require = append(require, string(l))
		}
	}
	res.Exit = report.Exit(exitFindings(res.Findings, opts.Config.Gates.Findings), res.NotJudged, require, opts.ReportOnly)
	return res, nil
}

// exitFindings is the findings refine's exit judges: a kind whose own rule
// is "warn" (gates.findings.logged-warning by default) is listed, never
// exit 3.
func exitFindings(fs []findings.Finding, rules config.FindingsGate) []findings.Finding {
	var out []findings.Finding
	for _, f := range fs {
		if rules.Kind(string(f.Kind)) != config.Warn {
			out = append(out, f)
		}
	}
	return out
}

// readSnapshot is the working tree's snapshot, else the newest complete one
// (its files that changed since are left out, each section notes it).
func readSnapshot(ctx context.Context, s *store.Store, tree *measure.Tree, res *Result) (*data, error) {
	snap, ok, err := s.FindSnapshot(ctx, tree.Commit, tree.Hash)
	if err != nil {
		return nil, err
	}
	if !ok || !snap.Complete {
		snaps, err := s.Snapshots(ctx)
		if err != nil {
			return nil, err
		}
		found := false
		for _, c := range snaps {
			if c.Complete {
				res.Notes = append(res.Notes, fmt.Sprintf("refine: reading snapshot %d (tree %s): the working tree was not measured; files changed since are left out",
					c.ID, report.ShortHash(c.Tree)))
				snap, found = c, true
				break
			}
		}
		if !found {
			return nil, nil
		}
	}
	res.Snapshot = report.SnapshotOf(snap)
	d, err := load(ctx, s, snap, tree.Blobs)
	if err != nil {
		return nil, err
	}
	if n := len(d.stale); n > 0 {
		res.Notes = append(res.Notes, fmt.Sprintf("refine: %d %s changed since measure: their arms and footprints are left out", n, plural(n, "file", "files")))
	}
	// a suite without a mutants run is listed by the kills section, not warned about here
	if l := store.Footprints; d.has[l] && len(d.partial[l]) > 0 {
		mods := make([]string, len(d.partial[l]))
		for i, mod := range d.partial[l] {
			mods[i] = mod
			if note := d.failed[l][mod]; note != "" {
				mods[i] += " (" + note + ")"
			}
		}
		res.Notes = append(res.Notes, fmt.Sprintf("refine: no %s layer for %s: their tests and functions are judged without it",
			l, strings.Join(mods, ", ")))
	}
	res.Notes = append(res.Notes, d.notes...)
	return d, nil
}

// judge computes every wanted section.
type judge struct {
	opts Options
	root string
	d    *data
	res  *Result

	m       *testreport.Matrix // per case: footprints and the math
	view    *testreport.Matrix // the rows: fuzz seeds (or every case with --group) folded
	rows    []testreport.Row
	fp      *footprint.Report
	leftOut map[string][]string // why -> test ids left out of the math
	byKey   map[findings.Key]bool
	// extraFiles is the other files a finding names (the second side of a
	// pair, the tests of a footprint finding), for --changed and filters.
	extraFiles map[findings.Key][]string
	// rows is each table row's subject, so --changed and filters list the
	// same rows as findings.
	tableRows map[*report.Table][]rowRef
	testFile  map[string]string // row/case id -> its file
	rowKills  map[string][]int
	// lost is the sites the baseline killed (store.SiteKey on the working
	// tree); lostJudged: refine computed them (a baseline, the gaps judged
	// with mutants).
	lost       map[string]*stats.Kill
	lostJudged bool
}

// rowRef is what a table row is about: a finding, or files (a kept test).
// finding is the finding the row shows ("" for a kept test), whose
// acceptance the row notes.
type rowRef struct {
	key     findings.Key
	files   []string
	finding findings.Key
}

// row adds a table row about the finding key (or, without one, the files).
func (j *judge) row(tb *report.Table, key findings.Key, files []string, cells ...string) {
	tb.Add(cells...)
	j.tableRows[tb] = append(j.tableRows[tb], rowRef{key: key, files: files, finding: key})
}

// narrow drops the rows whose subject keep refuses.
func (j *judge) narrow(keep func(files []string, kind findings.Kind) bool) {
	index := findings.Index(j.res.Findings)
	for tb, refs := range j.tableRows {
		var rows, notes [][]string
		for i, r := range refs {
			files := r.files
			if r.key != "" {
				files = j.filesOf(index[r.key])
			}
			if keep(files, r.key.Kind()) {
				rows, notes = append(rows, tb.Rows[i]), append(notes, tb.NotesOf(i))
			}
		}
		tb.Rows, tb.Notes = rows, notes
	}
}

func (j *judge) missing(section string, layers ...store.Layer) {
	var call report.Call
	if j.d != nil {
		call = j.d.call
	}
	j.res.NotJudged = append(j.res.NotJudged, report.MissingWhy(findings.Refine, section, call, j.d.why(layers), layers...))
}

// lacks is the layers of section the snapshot has no run of.
func (j *judge) lacks(section string) []store.Layer {
	var out []store.Layer
	for _, l := range needs[section] {
		if j.d == nil || !j.d.has[l] {
			out = append(out, l)
		}
	}
	return out
}

func (j *judge) add(f findings.Finding) error {
	if err := f.Fill(); err != nil {
		return err
	}
	if _, dup := j.byKey[f.Key]; dup { // the same subject twice: keep the first
		return nil
	}
	j.byKey[f.Key] = true
	j.res.Findings = append(j.res.Findings, f)
	return nil
}

func (j *judge) all() error {
	if j.d != nil && j.d.has[store.Results] && j.d.has[store.Mutants] {
		j.matrix()
	}
	for _, name := range SectionNames {
		if !j.opts.wants(name) {
			continue
		}
		var err error
		switch name {
		case Gaps:
			err = j.gaps()
		case Kills:
			err = j.kills()
		case Footprints:
			err = j.footprints()
		case Dups:
			err = j.dups()
		case Levels:
			err = j.levels()
		case Logs:
			err = j.logs()
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// isFuzzSeed is a Go fuzz corpus entry (FuzzX/seed#N, a testdata/fuzz file
// name): a subtest of a Fuzz target. Refine folds seeds onto their target
// by default (docs/design-cli.md §6): measure keeps one row per seed so
// kills stay per seed, but a seed is data of its target, not a test to
// keep or delete on its own.
func isFuzzSeed(c testresult.Case) bool {
	if c.Base == "" || c.Base == c.ID {
		return false
	}
	leaf := c.Base
	if i := strings.LastIndex(leaf, "::"); i >= 0 {
		leaf = leaf[i+2:]
	}
	return strings.HasPrefix(leaf, "Fuzz")
}

// matrix builds the kill matrix of the snapshot: every passing case of the
// results (skipped, failing, worker-unstable and flaky-in-mutation ones are left out of the
// math and listed apart, flaky ones stay flagged as testreport has them),
// every mutant with its real killers.
func (j *judge) matrix() {
	d := j.d
	m := &testreport.Matrix{Kills: map[string][]int{}, Unattributed: map[string]int{}, Flaky: map[string]bool{}, Kinds: map[string]testreport.Level{},
		Copies: map[string]string{}}
	j.leftOut = map[string][]string{}
	j.testFile = map[string]string{}
	known := map[string]bool{}
	typeOnly := j.typeOnly()
	ownFirst := j.opts.Config.Mutants.Attribution == config.AttributionOwnProjectFirst
	crossOnly := map[string]bool{}
	if ownFirst {
		crossOnly = j.crossOnly()
	}
	for _, t := range d.tests {
		c := testresult.Case{ID: t.Key, Locator: t.Locator, File: t.File, Suite: t.Suite, Name: t.Name, Base: t.Base,
			Status: testresult.Status(t.Status), Duration: t.Duration, Failure: t.Failure}
		switch {
		case d.apart[t.Key].Key != "":
			class := d.apart[t.Key].class
			j.leftOut[class] = append(j.leftOut[class], t.Key)
			continue
		case d.kinds[t.Key] == store.KindE2E: // an e2e suite is never mutated (design-monorepo §13.1)
			j.leftOut[e2eWhy] = append(j.leftOut[e2eWhy], t.Key)
			continue
		case d.has[store.Mutants] && d.noMutants[t.Key] != (suiteRef{}): // its suite ran no mutants: nothing to judge it by
			j.leftOut[notMutatedWhy] = append(j.leftOut[notMutatedWhy], t.Key)
			continue
		case t.Flaky:
			m.Flaky[t.Key] = true
		case t.Status == store.TestSkip:
			j.leftOut["skipped"] = append(j.leftOut["skipped"], t.Key)
			continue
		case t.Status != store.TestPass:
			j.leftOut["failing"] = append(j.leftOut["failing"], t.Key)
			continue
		case typeOnly[t.Key]:
			j.leftOut[typeOnlyWhy] = append(j.leftOut[typeOnlyWhy], t.Key)
			continue
		case crossOnly[t.Key]:
			j.leftOut[crossOnlyWhy] = append(j.leftOut[crossOnlyWhy], t.Key)
			continue
		}
		known[t.Key] = true
		if cp := d.copyOf[t.Key]; cp != "" { // one test file in several suites: one test to the math (design-monorepo §7)
			m.Copies[t.Key] = cp
		}
		if kind := d.kinds[t.Key]; kind != "" {
			m.Kinds[t.Key] = testreport.Level(kind)
		}
		m.Tests = append(m.Tests, c)
		j.testFile[t.Key] = t.File
		if t.File == "" {
			j.testFile[t.Key] = t.Locator
		}
	}
	for id, t := range d.apart {
		if !known[id] && !contains(j.leftOut[t.class], id) {
			j.leftOut[t.class] = append(j.leftOut[t.class], t.Key)
		}
	}
	for k := range j.leftOut {
		sort.Strings(j.leftOut[k])
	}
	sort.Slice(m.Tests, func(a, b int) bool { return m.Tests[a].ID < m.Tests[b].ID })
	sort.SliceStable(d.mutants, func(a, b int) bool {
		x, y := d.mutants[a], d.mutants[b]
		if x.Path != y.Path {
			return x.Path < y.Path
		}
		if x.StartByte != y.StartByte {
			return x.StartByte < y.StartByte
		}
		return x.Site < y.Site
	})
	stale := map[string]bool{}
	for i, mu := range d.mutants {
		tm := testreport.Mutant{ID: mu.Site, File: mu.Path, Namespace: mu.Namespace, Form: mu.Form, Original: mu.Original,
			Mutant: mu.Replacement, Start: mu.StartByte, End: mu.EndByte, Killed: mu.Outcome == store.Killed, Sentinel: mu.Sentinel}
		for _, id := range mu.KilledBy {
			switch {
			case known[id] && ownFirst && !inProject(mu.Path, d.projectOf[id]):
				// own-project-first: a kill across projects is judged only under complete
			case known[id]:
				tm.KilledBy = append(tm.KilledBy, id)
				m.Kills[id] = append(m.Kills[id], i)
			case d.apart[id].Key != "" || contains(j.leftOut["failing"], id) || contains(j.leftOut["skipped"], id) || typeOnly[id] ||
				d.kinds[id] == store.KindE2E || d.noMutants[id] != (suiteRef{}):
			default:
				stale[id] = true
			}
		}
		if len(mu.KilledBy) > 0 {
			m.Attributed = true
		}
		if tm.Killed && len(tm.KilledBy) == 0 && tm.Sentinel != "" {
			m.Unattributed[tm.Sentinel]++
		}
		m.Mutants = append(m.Mutants, tm)
	}
	for id := range stale {
		m.Stale = append(m.Stale, id)
	}
	sort.Strings(m.Stale)
	for _, id := range m.Stale {
		j.res.Notes = append(j.res.Notes, "refine: stale test id "+id+" (it kills a mutant but is not in the results): dropped")
	}
	j.m = m
	j.footprintReport()
	j.leaveOutScoped(m)
	if j.fp != nil {
		m.Runs = map[string]map[string]bool{}
		for id, fns := range j.fp.Runs {
			m.Runs[id] = map[string]bool{}
			for _, f := range fns {
				m.Runs[id][f] = true
			}
		}
	}
	j.view = m.Fold(func(c testresult.Case) string {
		if j.opts.Group || isFuzzSeed(c) {
			return c.Base
		}
		return c.ID
	})
	durations := map[string]float64{}
	for _, c := range j.view.Tests {
		if c.Duration >= 0 {
			durations[c.ID] = c.Duration
		}
	}
	j.rows = testreport.Analyze(j.view, durations)
	j.rowKills = map[string][]int{}
	for _, c := range j.view.Tests {
		if _, ok := j.testFile[c.ID]; !ok {
			j.testFile[c.ID] = c.File
		}
	}
	for _, r := range j.rows {
		j.rowKills[r.ID] = r.KillIndices()
	}
}

// crossOnlyWhy is the left-out reason, under mutants.attribution
// own-project-first, of the tests whose only kills are of other projects'
// mutants (design-monorepo §9.2): a dependent's suite skips the sites the
// owner already kills, so its tests are judged on their own project only.
const crossOnlyWhy = "own-project-first"

// crossOnly is the tests whose every kill is of a mutant outside their
// project.
func (j *judge) crossOnly() map[string]bool {
	own, cross := map[string]bool{}, map[string]bool{}
	for _, mu := range j.d.mutants {
		for _, id := range mu.KilledBy {
			if inProject(mu.Path, j.d.projectOf[id]) {
				own[id] = true
			} else {
				cross[id] = true
			}
		}
	}
	out := map[string]bool{}
	for id := range cross {
		if !own[id] {
			out[id] = true
		}
	}
	return out
}

// inProject reports whether the repo-relative path lies in the project
// dir ("." and "" hold every path).
func inProject(path, project string) bool {
	return project == "." || project == "" || path == project || strings.HasPrefix(path, project+"/")
}

// typeOnlyWhy is the left-out reason of the tests that assert types only.
const typeOnlyWhy = "type-only"

// e2eWhy is the left-out reason of the tests of e2e suites: never mutated,
// so the kill matrix cannot judge them.
const e2eWhy = "e2e"

// notMutatedWhy is the left-out reason of the tests of a suite with no
// mutants run in the snapshot: not judged, never zero-kill or shadowed.
const notMutatedWhy = "no-mutants"

// typeOnly is the passing tests that assert types and nothing at run time
// (footprint.TypeOnly): mutation cannot judge them, so they are left out
// of the math and listed apart.
func (j *judge) typeOnly() map[string]bool {
	var cases []footprint.Case
	for _, t := range j.d.tests {
		if t.Status == store.TestPass {
			cases = append(cases, footprint.Case{ID: t.Key, Base: t.Base, File: t.File, Suite: t.Suite, Name: t.Name})
		}
	}
	return footprint.TypeOnly(j.root, cases)
}

// footprintReport runs the footprint analysis over the case matrix (per
// case, never folded; docs/design-footprints.md §2).
func (j *judge) footprintReport() {
	if len(j.d.docs) == 0 {
		return
	}
	in := footprint.Input{Root: j.root, Docs: j.d.docs, Cases: []footprint.Case{}, Kills: j.m.Kills,
		Thresholds: footprint.Thresholds{OwnCoverage: j.opts.Config.Refine.OwnCoverage, OwnScore: j.opts.Config.Refine.OwnScore,
			SamePath: j.opts.Config.Refine.SamePath}}
	for _, c := range j.m.Tests {
		if !j.m.Flaky[c.ID] {
			in.Cases = append(in.Cases, footprint.Case{ID: c.ID, Base: c.Base, File: c.File, Suite: c.Suite, Name: c.Name})
		}
	}
	for _, mu := range j.m.Mutants {
		in.Mutants = append(in.Mutants, footprint.Mutant{ID: mu.ID, File: mu.File, Namespace: mu.Namespace, Form: mu.Form,
			Original: mu.Original, Mutant: mu.Mutant, Start: mu.Start})
	}
	j.fp = footprint.Analyze(in)
}

// sectionKinds is the finding kinds each section reports.
var sectionKinds = map[string][]findings.Kind{
	Gaps:                    {findings.Survivor, findings.LostGuard, findings.Uncovered, findings.Arm, findings.E2EOnly, findings.DependentsOnly, findings.CoverageIgnore},
	Kills:                   {findings.ZeroKill, findings.Shadowed},
	Footprints:              {findings.Retested, findings.OnlyGuard, findings.SamePath, findings.SameAssertion},
	Dups:                    {findings.DupTest},
	Levels:                  {findings.Level},
	Logs:                    {findings.LoggedError, findings.LoggedWarning, findings.Swallowed},
	stats.LostGuardsSection: {findings.LostGuard}, // no section: its not-judged row says refine computed no baseline
}

// SectionKinds is the finding kinds each refine section writes, by
// section name, and the lost guards' not-judged name
// (stats.LostGuardsSection).
func SectionKinds() map[string][]findings.Kind {
	out := make(map[string][]findings.Kind, len(sectionKinds))
	for name, kinds := range sectionKinds {
		out[name] = append([]findings.Kind(nil), kinds...)
	}
	return out
}

// decide marks findings an active decision accepts (§4.2).
func (j *judge) decide(ctx context.Context, s *store.Store) error {
	set, err := decisions.Load(ctx, s, j.opts.Now())
	if err != nil {
		return err
	}
	set.Apply(j.res.Findings)
	j.noteAccepted(set)
	return nil
}

// noteAccepted ends the last cell of every row an accepted finding shows
// with "accepted (who: why)".
func (j *judge) noteAccepted(set *decisions.Set) {
	for tb, refs := range j.tableRows {
		for i, r := range refs {
			note := set.Lookup(r.finding).Note()
			if r.finding == "" || note == "" {
				continue
			}
			last := len(tb.Rows[i]) - 1
			if tb.Rows[i][last] != "" {
				note = tb.Rows[i][last] + " · " + note
			}
			tb.Rows[i][last] = note
		}
	}
}

// shown is the findings listed: --changed keeps those in changed files (a
// test row also when it kills a mutant in a changed source file), and path
// or substring filters keep those whose file matches.
func (j *judge) shown() ([]findings.Finding, error) {
	var changed map[string]bool
	if j.opts.Changed || j.opts.Base != "" {
		files, err := discover.ChangedFiles(j.root)
		if j.opts.Base != "" {
			files, err = discover.ChangedSince(j.root, j.opts.Base)
		}
		if err != nil {
			return nil, err
		}
		changed = map[string]bool{}
		for _, p := range files {
			if rel, ok := discover.RelativeTo(p, j.root); ok {
				changed[rel] = true
			}
		}
	}
	// a lost guard is the change's in whatever file it is: the tests it
	// lost are elsewhere, often in a deleted file
	keep := func(files []string, kind findings.Kind) bool {
		if changed != nil && kind != findings.LostGuard && !anyIn(files, func(p string) bool { return changed[p] }) {
			return false
		}
		return len(j.opts.Positionals) == 0 || anyIn(files, j.matches)
	}
	var out []findings.Finding
	for _, f := range j.res.Findings {
		if keep(j.filesOf(f), f.Kind) {
			out = append(out, f)
		}
	}
	if changed != nil || len(j.opts.Positionals) > 0 {
		j.narrow(keep)
	}
	return out, nil
}

// filesOf is every file a finding concerns: its own, and for a test row
// the files of the mutants it kills.
func (j *judge) filesOf(f findings.Finding) []string {
	files := []string{f.File}
	if f.Kind == findings.ZeroKill || f.Kind == findings.Shadowed {
		for _, k := range j.rowKills[f.Key.Subject()] {
			files = append(files, j.view.Mutants[k].File)
		}
	}
	return append(files, j.extraFiles[f.Key]...)
}

func (j *judge) matches(file string) bool {
	for _, p := range j.opts.Positionals {
		abs := p
		if !filepath.IsAbs(abs) {
			if wd, err := os.Getwd(); err == nil {
				abs = filepath.Join(wd, p)
			}
		}
		if rel, ok := discover.RelativeTo(discover.Resolve(abs), j.root); ok && (rel == "." || file == rel || strings.HasPrefix(file, rel+"/")) {
			return true
		}
		if strings.Contains(file, p) {
			return true
		}
	}
	return false
}

func anyIn(list []string, keep func(string) bool) bool {
	for _, s := range list {
		if s != "" && keep(s) {
			return true
		}
	}
	return false
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
