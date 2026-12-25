package gate

// The per-call gate (design-monorepo §11.3, §11.4; design-cli §4.5):
// `measure --base REF --gate` judges its own (project, suite) in the view
// measure left, the baseline snapshot with this suite's runs replaced by
// the call's. Metric gates use the suite's own numbers (stats.Own); the
// finding ratchet covers the project's files and the suite's tests. A
// survivor, or an uncovered changed line, in a function the baseline shows
// another suite covering is deferred: listed, never failing the call. So is
// a lost guard whose site another suite covers or kills in the baseline.
//
// With no baseline snapshot in the store (the cache is missing), no-drop
// compares with the newest history line of the (project, suite) recorded
// on the base branch at an ancestor of the merge base; with none it is not
// judged. Absolute and changed-lines gates need only git, and every finding
// is first-judged: it fails only on a line the change added or edited.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/assay"
	"github.com/coderefinery-dev/coderefinery/internal/change"
	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/crap"
	"github.com/coderefinery-dev/coderefinery/internal/decisions"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/history"
	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/refine"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/source"
	"github.com/coderefinery-dev/coderefinery/internal/stats"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// Options is one per-call judgement.
type Options struct {
	Root      string // absolute
	Config    config.Config
	Overrides []string // --gate KEY=VALUE, keys below gates
	Project   string   // the call's project dir
	Suite     string
	Base      string // --base REF
	// MergeBase and BaseSnapshot are the baseline measure located for the
	// call (measure.Baseline: the merge base's snapshot, else an ancestor's,
	// design-monorepo §10.1): the gates judge against the snapshot the call
	// selected its tests with and carried the other suites from. BaseSnapshot
	// 0: the store has none (no-drop falls back to history, §11.4).
	MergeBase    string
	BaseSnapshot int64
	Snapshot     int64 // the head snapshot measure completed
	Tool         string
	Store        string // the store's file (--store resolved); "" = <root>/.coderefinery/coderefinery.db
	Now          func() time.Time
	Stderr       io.Writer
}

// Baseline sources.
const (
	FromStore   = "store"
	FromHistory = "history"
)

// Baseline is what the call was judged against.
type Baseline struct {
	From      string `json:"from"` // FromStore or FromHistory
	Ref       string `json:"ref"`
	MergeBase string `json:"merge_base"`
	Commit    string `json:"commit,omitempty"` // the snapshot's or the history line's ("" when none)
	Branch    string `json:"branch,omitempty"` // the history line's
	Snapshot  int64  `json:"snapshot,omitempty"`
}

// KillRateGate is the name of the gate rows that judge the kill rate
// (killed / (killed + survived)), the rules config writes under
// gates.mutation. The mutation score (killed / every site) is another
// number: a total of the ratchet, never a rule.
const KillRateGate = "kill-rate"

// Metric statuses.
const (
	Pass      = "pass"
	Failed    = "fail"
	NotJudged = "not judged"
)

// Metric is one rule of a metric gate.
type Metric struct {
	Gate   string   `json:"gate"` // coverage, kill-rate, crap, duplication
	Rule   string   `json:"rule"` // no-drop, min, max, changed-lines
	Before *float64 `json:"before"`
	After  *float64 `json:"after"`
	Limit  float64  `json:"limit"` // no-drop: the tolerance; else the floor or ceiling
	Hit    int      `json:"hit,omitempty"`
	Of     int      `json:"of,omitempty"` // changed-lines: covered lines (killed mutants) of the changed executable lines (judged mutants)
	Status string   `json:"status"`
	Reason string   `json:"reason,omitempty"`
	layer  string   // what a not-judged rule lacks, for gates.require
}

// Pragma is a coverage-ignore pragma on a line the change added or edited
// (design-monorepo §13.4).
type Pragma struct {
	File  string `json:"file"`
	Line  int    `json:"line"`
	Token string `json:"token,omitempty"`
	Gates bool   `json:"gates"` // gates.findings.coverage-ignore is fail
}

// DeferredLine is an uncovered changed line another suite covers in the
// baseline.
type DeferredLine struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Reason string `json:"reason"` // "covered by apps/web unit in the baseline"
}

// Verdict is a judged call.
type Verdict struct {
	Project  string           `json:"project"`
	Suite    string           `json:"suite"`
	Baseline Baseline         `json:"baseline"`
	Rules    config.GateRules `json:"rules"`
	Metrics  []Metric         `json:"metrics"`
	Ratchet  *Outcome         `json:"ratchet"`
	Pragmas  []Pragma         `json:"coverage_ignore"`
	Deferred []DeferredLine   `json:"deferred_lines"`
	Missing  []string         `json:"missing_layers"` // gates.require layers the call did not measure
	Exit     int              `json:"exit"`
}

// Exit is a call's exit with its verdict (design-cli §2.7): 2 (cannot
// measure) wins over 3 (a gate failed), 3 over 4 (not judged).
func Exit(measured int, v *Verdict) int {
	if v == nil || measured == report.ExitCannot || measured == report.ExitError {
		return measured
	}
	return v.Exit
}

// Judge assays and refines the head snapshot, then judges the call.
func Judge(ctx context.Context, o Options) (*Verdict, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Stderr == nil {
		o.Stderr = io.Discard
	}
	rules, err := Resolve(o.Config.Gates, o.Project, o.Suite, o.Overrides)
	if err != nil {
		return nil, err
	}
	if _, err := assay.Run(ctx, assay.Options{Root: o.Root, Config: o.Config, Tool: o.Tool, Store: o.Store, Now: o.Now,
		Stderr: o.Stderr}); err != nil {
		return nil, fmt.Errorf("gates: assay: %w", err)
	}
	if _, err := refine.Run(ctx, refine.Options{Root: o.Root, Config: o.Config, Tool: o.Tool, Store: o.Store, Now: o.Now,
		Stderr: o.Stderr, Baseline: o.BaseSnapshot}); err != nil {
		return nil, fmt.Errorf("gates: refine: %w", err)
	}
	s, err := store.Open(ctx, o.Root, store.Options{Tool: o.Tool, Now: o.Now, Path: o.Store})
	if err != nil {
		return nil, err
	}
	defer s.Close()
	j := &judgement{o: o, s: s, rules: rules, cov: map[int64]map[string]store.FileCoverage{}, fns: map[string][]span{}}
	if err := j.read(ctx); err != nil {
		return nil, err
	}
	v := &Verdict{Project: o.Project, Suite: o.Suite, Baseline: j.baseline, Rules: rules, Pragmas: []Pragma{},
		Deferred: []DeferredLine{}, Missing: []string{}}
	if v.Ratchet, err = j.ratchet(ctx); err != nil {
		return nil, err
	}
	if v.Metrics, v.Deferred, err = j.metrics(ctx); err != nil {
		return nil, err
	}
	v.Pragmas = j.pragmas()
	v.Missing = j.missing()
	v.Exit = v.exit()
	return v, nil
}

// judgement is one Judge's state.
type judgement struct {
	o        Options
	s        *store.Store
	rules    config.GateRules
	baseline Baseline
	changes  *change.Changes
	head     store.Snapshot
	base     *store.Snapshot // nil: no baseline snapshot in the store
	headRuns []store.Run
	baseRuns []store.Run
	headFs   []findings.Finding
	baseFs   []findings.Finding
	assayed  bool // the baseline snapshot was assayed
	refined  bool
	line     *store.HistoryLine // the history line no-drop falls back to
	cov      map[int64]map[string]store.FileCoverage
	tool     store.ToolExec               // the tools' executable lines of both sides' coverage runs (read once)
	fns      map[string][]span            // a head file's functions (crap's readers)
	spans    map[string]span              // a mutated function's head span, by its Ref
	kills    map[findings.Key]*stats.Kill // the baseline's kills by their lost-guard key on the head (read once)
}

// read locates the baseline and reads both sides' runs and findings.
func (j *judgement) read(ctx context.Context) error {
	head, ok, err := j.s.SnapshotByID(ctx, j.o.Snapshot)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("gates: the head snapshot %d is not in the store", j.o.Snapshot)
	}
	j.head = head
	mergeBase := j.o.MergeBase
	j.baseline = Baseline{From: FromHistory, Ref: j.o.Base, MergeBase: mergeBase}
	since := mergeBase
	if j.o.BaseSnapshot != 0 {
		b, ok, err := j.s.SnapshotByID(ctx, j.o.BaseSnapshot)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("gates: the baseline snapshot %d is not in the store", j.o.BaseSnapshot)
		}
		j.base = &b
		since = b.Commit
		j.baseline.From, j.baseline.Commit, j.baseline.Snapshot = FromStore, b.Commit, b.ID
	}
	if j.changes, err = change.ReadChanges(j.o.Root, since); err != nil {
		return err
	}
	if j.headRuns, err = j.s.Runs(ctx, head.ID); err != nil {
		return err
	}
	if j.headFs, err = j.s.Findings(ctx, head.ID); err != nil {
		return err
	}
	if j.base == nil {
		return j.historyLine(ctx, mergeBase)
	}
	if j.baseRuns, err = j.s.Runs(ctx, j.base.ID); err != nil {
		return err
	}
	if j.baseFs, err = j.s.Findings(ctx, j.base.ID); err != nil {
		return err
	}
	judged, err := j.s.JudgedLayers(ctx, j.base.ID)
	if err != nil {
		return err
	}
	j.assayed, j.refined = judged[findings.Assay], judged[findings.Refine]
	return nil
}

// historyLine finds the newest record line of the call's (project, suite)
// on the base branch whose commit is an ancestor of the merge base.
func (j *judgement) historyLine(ctx context.Context, mergeBase string) error {
	lines, err := j.s.History(ctx)
	if err != nil {
		return err
	}
	branch := baseBranch(j.o.Root, j.o.Base)
	for i := len(lines) - 1; i >= 0; i-- {
		l := lines[i]
		if l.Event != history.Record || l.Suite != j.o.Suite || l.Project != j.o.Project || l.Branch != branch || l.Metrics == nil {
			continue
		}
		if l.Commit != mergeBase {
			if _, err := change.Git(j.o.Root, "merge-base", "--is-ancestor", l.Commit, mergeBase); err != nil {
				continue
			}
		}
		j.line = &lines[i]
		j.baseline.Commit, j.baseline.Branch = l.Commit, l.Branch
		return nil
	}
	j.baseline.Branch = branch
	return nil
}

// baseBranch is the branch --base names: a remote-tracking ref's branch
// (origin/main: main), else the ref itself.
func baseBranch(root, ref string) string {
	if out, err := change.Git(root, "rev-parse", "--abbrev-ref", "--symbolic-full-name", ref); err == nil {
		ref = strings.TrimSpace(out)
	}
	if out, err := change.Git(root, "remote"); err == nil {
		for _, remote := range strings.Fields(out) {
			if rest, ok := strings.CutPrefix(ref, remote+"/"); ok {
				return rest
			}
		}
	}
	return ref
}

// own reports whether r is a run of the call's suite.
func (j *judgement) own(r store.Run) bool { return stats.OwnRun(r, j.o.Project, j.o.Suite) }

func (j *judgement) inProject(path string) bool { return stats.InProject(path, j.o.Project) }

// call is the judged (project, suite), for the measure hints.
func (j *judgement) call() report.Call { return report.Call{Project: j.o.Project, Suite: j.o.Suite} }

// ratchet classifies the findings of the project's files and the suite's
// tests (Lenient: a section the baseline did not judge is first-judged).
func (j *judgement) ratchet(ctx context.Context) (*Outcome, error) {
	head, err := ReadSide(ctx, j.s, j.head, j.changes)
	if err != nil {
		return nil, err
	}
	base := Side{}
	switch {
	case j.base == nil:
		base.NotJudged = notJudged("no baseline snapshot in the store (store cache missing)", GateSections...)
	default:
		if base, err = ReadSide(ctx, j.s, *j.base, nil); err != nil {
			return nil, err
		}
		if !j.assayed {
			base.NotJudged = append(base.NotJudged, notJudged("the baseline snapshot was never assayed", "crap", "dry", "jsx", "react")...)
		}
		if !j.refined {
			base.NotJudged = append(base.NotJudged, notJudged("the baseline snapshot was never refined", "gaps", "kills", "dups", "logs")...)
		}
	}
	if err := j.readSpans(ctx); err != nil {
		return nil, err
	}
	headTests, err := j.tests(ctx, j.headRuns)
	if err != nil {
		return nil, err
	}
	baseTests, err := j.tests(ctx, j.baseRuns)
	if err != nil {
		return nil, err
	}
	j.scope(&head, headTests)
	j.scope(&base, baseTests)
	set, err := decisions.Load(ctx, j.s, j.o.Now())
	if err != nil {
		return nil, err
	}
	th := j.o.Config.Thresholds
	return Classify(Input{Base: base, Head: head, Changes: j.changes, Decisions: set, Rules: j.rules.Findings,
		Require: j.rules.Require, Lenient: true, Defer: j.deferEntry, Labels: DefaultLabels(th.Crap, th.Dry, th.JSX)}), nil
}

// notJudged is a not-judged row per section, for a side with no findings.
func notJudged(reason string, sections ...string) []report.NotJudged {
	var out []report.NotJudged
	for _, sec := range sections {
		out = append(out, report.NotJudged{Section: sec, Reason: reason})
	}
	return out
}

// tests is the canonical test ids of the call's suite's results runs.
func (j *judgement) tests(ctx context.Context, runs []store.Run) (map[string]bool, error) {
	out := map[string]bool{}
	for _, r := range runs {
		if r.Key.Layer != store.Results || !j.own(r) {
			continue
		}
		ts, err := j.s.Tests(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		for _, t := range ts {
			out[t.Key] = true
		}
	}
	return out, nil
}

// scope narrows a side to the call's findings: those in the project's
// files (a pair when either side is), and the test findings of the suite's
// tests; mutation scores of the project's functions.
func (j *judgement) scope(side *Side, tests map[string]bool) {
	var fs []findings.Finding
	for _, f := range side.Findings {
		if j.inScope(f, tests) {
			fs = append(fs, f)
		}
	}
	side.Findings = fs
	if side.Scores != nil {
		scores := map[string]Score{}
		for ref, sc := range side.Scores {
			if file, _, _ := strings.Cut(ref, "#"); j.inProject(file) {
				scores[ref] = sc
			}
		}
		side.Scores = scores
	}
}

func (j *judgement) inScope(f findings.Finding, tests map[string]bool) bool {
	switch f.Kind {
	case findings.ZeroKill, findings.Shadowed:
		return tests[store.BareTestID(f.Key.Subject(), j.o.Suite)]
	case findings.LoggedError, findings.LoggedWarning, findings.Swallowed:
		// what the project's tests logged, whichever suite logged it: a
		// signature another suite of the project logs on the base is not new
		project, _, _ := strings.Cut(f.Key.Subject(), "#")
		return project == j.o.Project
	}
	for _, sp := range spans(f) {
		if j.inProject(sp.file) {
			return true
		}
	}
	return false
}

// readSpans reads the head span of every mutated function of the view: a
// function of a run of the call's tree has its lines, and a carried run's
// has its lines where its file is not one the tree's own runs mutated (the
// forms that did not change are those runs' own functions), mapped through
// the change set when the file changed since (store.Current, the rule of
// the union's sites).
func (j *judgement) readSpans(ctx context.Context) error {
	j.spans = map[string]span{}
	cur, err := stats.CurrentTree(ctx, j.s, j.headRuns, j.changes)
	if err != nil {
		return err
	}
	for _, carried := range []bool{false, true} {
		for _, r := range j.headRuns {
			if r.Key.Layer != store.Mutants || r.Carried != carried {
				continue
			}
			funcs, err := j.s.MutantFuncs(ctx, r.ID)
			if err != nil {
				return err
			}
			for _, f := range funcs {
				sp, ok := j.headSpan(cur, carried, f)
				ref := findings.Ref(sp.file, f.Namespace, f.Form)
				if _, have := j.spans[ref]; ok && !have {
					j.spans[ref] = sp
				}
			}
		}
	}
	return nil
}

// headSpan is f's span in the tree; ok is false for a carried function
// the tree does not hold at those lines (its file deleted, mutated by the
// own runs at another version, or its lines deleted).
func (j *judgement) headSpan(cur *store.Current, carried bool, f store.Func) (span, bool) {
	sp := span{f.Path, f.StartLine, f.EndLine}
	if !carried {
		return sp, true
	}
	path, ok := cur.Head(f.Path)
	if !ok {
		return sp, false
	}
	sp.file = path
	if cur.MutatedFile(path) {
		return sp, cur.Own(store.Func{Path: path, FileVersion: f.FileVersion})
	}
	ch := j.changes.Changed(path)
	if ch == nil {
		return sp, true
	}
	lo, _, okLo := ch.MapSpan(f.StartLine)
	_, hi, okHi := ch.MapSpan(f.EndLine)
	sp.lo, sp.hi = lo, hi
	return sp, okLo && okHi
}

// deferEntry is Input.Defer: a new survivor whose function another suite
// that mutates it covers in the baseline, or a new lost guard whose site
// another suite kills or covers there (deferLostGuard).
func (j *judgement) deferEntry(e Entry) string {
	if e.Kind == findings.LostGuard {
		return j.deferLostGuard(e)
	}
	best := ""
	for ref := range j.spans {
		if len(ref) > len(best) && strings.HasPrefix(e.Key.Subject(), ref+"#") {
			best = ref
		}
	}
	if best == "" {
		return ""
	}
	sp := j.spans[best]
	return j.killableElsewhere(sp.file, sp.lo, sp.hi)
}

// deferLostGuard is why a new lost guard is deferred: another suite killed
// its site in the baseline ("killed by svc unit in the baseline"), or covers
// its line there and can kill it (killableElsewhere: its mutants scope
// reaches the file). "" when no other suite guards it, or the baseline
// cannot be read.
func (j *judgement) deferLostGuard(e Entry) string {
	if j.base == nil || e.Head == nil {
		return ""
	}
	if j.kills == nil {
		kills, err := stats.Kills(context.Background(), j.s, j.base.ID, j.changes)
		if err != nil {
			return ""
		}
		j.kills = map[findings.Key]*stats.Kill{}
		for _, k := range kills {
			j.kills[k.Key(findings.LostGuard)] = k
		}
	}
	if k := j.kills[e.Key]; k != nil {
		for _, label := range k.Suites {
			if label != j.o.Project+" "+j.o.Suite {
				return "killed by " + label + " in the baseline"
			}
		}
	}
	return j.killableElsewhere(e.Head.File, e.Head.Line, e.Head.Line)
}

// coveredElsewhere names the first other non-e2e suite whose baseline
// coverage hits a line of the head range [lo, hi] of path, mapped from the
// base through the change set (a covered line the change edited maps to its
// new lines, so a changed line of a function covered elsewhere defers; "covered by apps/web unit in the
// baseline"); "" when none does or there is no baseline snapshot.
func (j *judgement) coveredElsewhere(path string, lo, hi int) string {
	return j.coveredBy(path, lo, hi, nil)
}

// killableElsewhere is coveredElsewhere for a survivor: only a suite that
// mutates path can kill it, so a suite of another project counts only when
// it mutates the covered files of other projects (mutants.scope covered,
// docs/design-monorepo.md §13.12).
func (j *judgement) killableElsewhere(path string, lo, hi int) string {
	return j.coveredBy(path, lo, hi, func(cov store.Run) bool {
		return stats.InProject(path, cov.Module.Dir) || !j.projectScoped(cov)
	})
}

// projectScoped is whether the suite of a baseline run mutates its
// project's files only: its baseline mutants run says so, else (no such
// run) the config's scope for its project does.
func (j *judgement) projectScoped(cov store.Run) bool {
	for _, r := range j.baseRuns {
		if r.Key.Layer == store.Mutants && r.Key.Module == cov.Key.Module && r.Key.Suite == cov.Key.Suite {
			return measure.ProjectScoped(r)
		}
	}
	return cov.Module.Dir != "." && j.o.Config.MutantsScope(cov.Module.Dir) == config.ScopeProject
}

// coveredBy is coveredElsewhere over the suites keep accepts (nil: all).
func (j *judgement) coveredBy(path string, lo, hi int, keep func(store.Run) bool) string {
	if j.base == nil {
		return ""
	}
	f := j.changes.Changed(path)
	basePath := path
	if f != nil {
		if f.OldPath == "" {
			return "" // added: the baseline cannot cover it
		}
		basePath = f.OldPath
	}
	for _, r := range j.baseRuns {
		if r.Key.Layer != store.Coverage || j.own(r) || r.Suite.Kind == store.KindE2E || r.Status == store.RunError || keep != nil && !keep(r) {
			continue
		}
		rows, err := j.coverage(r.ID)
		if err != nil {
			continue
		}
		row, ok := rows[basePath]
		if !ok {
			continue
		}
		for _, l := range row.Hit.Ints() {
			hlo, hhi := l, l
			if f != nil {
				// A baseline line the change edited stands for the edited head lines:
				// the function stays covered elsewhere though its covered line changed.
				if hlo, hhi, ok = f.MapSpan(l); !ok {
					continue
				}
			}
			if hlo <= hi && hhi >= lo {
				return fmt.Sprintf("covered by %s %s in the baseline", r.Module.Dir, r.Suite.Name)
			}
		}
	}
	return ""
}

// coverage is a coverage run's rows by path (read once). A row of a file
// the suite's tool never loaded has the executable lines another suite's
// tool reported for its version (store.ToolExec), else our parser's.
func (j *judgement) coverage(run int64) (map[string]store.FileCoverage, error) {
	if rows, ok := j.cov[run]; ok {
		return rows, nil
	}
	list, err := j.s.Coverage(context.Background(), run)
	if err != nil {
		return nil, err
	}
	if j.tool == nil {
		var runs []int64
		for _, r := range append(append([]store.Run(nil), j.headRuns...), j.baseRuns...) {
			if r.Key.Layer == store.Coverage && r.Status != store.RunError {
				runs = append(runs, r.ID)
			}
		}
		if j.tool, err = j.s.ToolExecOf(context.Background(), runs); err != nil {
			return nil, err
		}
	}
	rows := map[string]store.FileCoverage{}
	for _, c := range list {
		c.Exec = j.tool.Exec(c)
		rows[c.Path] = c
	}
	j.cov[run] = rows
	return rows, nil
}

// functionAt is the head span of the innermost function of path holding
// line (crap's readers), ok = false outside every function.
func (j *judgement) functionAt(path string, line int) (span, bool) {
	fns, ok := j.fns[path]
	if !ok {
		if text, err := source.Read(filepath.Join(j.o.Root, filepath.FromSlash(path))); err == nil {
			if parsed, err := crap.FunctionsInFile(discover.LanguageOf(path), text, path, j.o.Root); err == nil {
				for _, fn := range parsed {
					fns = append(fns, span{path, fn.StartLine, fn.EndLine})
				}
			}
		}
		j.fns[path] = fns
	}
	best, found := span{}, false
	for _, fn := range fns {
		if fn.lo <= line && line <= fn.hi && (!found || fn.hi-fn.lo < best.hi-best.lo) {
			best, found = fn, true
		}
	}
	return best, found
}

// metrics judges every metric rule set for the call.
func (j *judgement) metrics(ctx context.Context) ([]Metric, []DeferredLine, error) {
	after, layers, err := stats.Own(ctx, j.s, &stats.Snap{Runs: j.headRuns, Findings: j.headFs, Assayed: true}, j.o.Project, j.o.Suite)
	if err != nil {
		return nil, nil, err
	}
	before, beforeWhy := map[string]float64{}, ""
	switch {
	case j.base != nil:
		if before, _, err = stats.Own(ctx, j.s, &stats.Snap{Runs: j.baseRuns, Findings: j.baseFs, Assayed: j.assayed}, j.o.Project, j.o.Suite); err != nil {
			return nil, nil, err
		}
		beforeWhy = "the baseline snapshot has no %s of " + j.o.Project + " " + j.o.Suite
	case j.line != nil:
		before = j.line.Metrics
		beforeWhy = "the history line has no %s of " + j.o.Project + " " + j.o.Suite
	default:
		beforeWhy = "no baseline: no history line of " + j.o.Project + " " + j.o.Suite + " on " + j.baseline.Branch + " (store cache missing)"
	}
	var out []Metric
	var deferred []DeferredLine
	g := j.rules
	pct := []struct {
		gate, key, layer string
		rule             config.MetricGate
	}{{"coverage", stats.Coverage, string(store.Coverage), g.Coverage}, {KillRateGate, store.TotalKillRate, string(store.Mutants), g.Mutation}}
	for _, m := range pct {
		a, hasA := after[m.key]
		b, hasB := before[m.key]
		if m.rule.NoDrop != nil && *m.rule.NoDrop {
			tol := opt(m.rule.Tolerance)
			r := Metric{Gate: m.gate, Rule: "no-drop", Limit: tol, layer: m.layer}
			r.judge(j.call(), hasA, hasB, a, b, layers, m.layer, beforeWhy, func() bool { return a >= round1(b-tol)-1e-9 })
			out = append(out, r)
		}
		if m.rule.Min != nil {
			r := Metric{Gate: m.gate, Rule: "min", Limit: *m.rule.Min, layer: m.layer}
			r.judge(j.call(), hasA, true, a, 0, layers, m.layer, "", func() bool { return a >= *m.rule.Min-1e-9 })
			out = append(out, r)
		}
		if m.rule.ChangedLines != nil {
			r := Metric{Gate: m.gate, Rule: "changed-lines", Limit: *m.rule.ChangedLines, layer: m.layer}
			var ds []DeferredLine
			if m.gate == "coverage" {
				r.Hit, r.Of, ds, err = j.changedCoverage(ctx)
			} else {
				r.Hit, r.Of, err = j.changedMutants(ctx)
			}
			if err != nil {
				return nil, nil, err
			}
			deferred = append(deferred, ds...)
			j.changedLines(&r, layers, m.layer, len(ds))
			out = append(out, r)
		}
	}
	counts := []struct {
		gate, key string
		rule      config.CountGate
	}{{"crap", store.TotalCrapOver, g.Crap}, {"duplication", store.TotalDupPairs, g.Duplication}}
	for _, m := range counts {
		a, hasA := after[m.key]
		b, hasB := before[m.key]
		if m.rule.NoDrop != nil && *m.rule.NoDrop {
			tol := opt(m.rule.Tolerance)
			r := Metric{Gate: m.gate, Rule: "no-drop", Limit: tol}
			r.judge(j.call(), hasA, hasB, a, b, nil, "", beforeWhy, func() bool { return a <= b+tol+1e-9 })
			if m.gate == "crap" {
				r.layer = string(store.Coverage)
			}
			out = append(out, r)
		}
		if m.rule.Max != nil {
			r := Metric{Gate: m.gate, Rule: "max", Limit: float64(*m.rule.Max)}
			r.judge(j.call(), hasA, true, a, 0, nil, "", "", func() bool { return a <= float64(*m.rule.Max) })
			out = append(out, r)
		}
	}
	return out, deferred, nil
}

func opt(v *float64) float64 {
	if v == nil {
		return 0
	}
	return *v
}

func round1(v float64) float64 { return math.Round(10*v) / 10 }

// judge sets r's numbers and status: not judged when the call lacks the
// layer (layer among layers; "" needs none) or the baseline lacks the
// number (beforeWhy, formatted with the gate's name), else pass or fail
// by ok.
func (r *Metric) judge(call report.Call, hasA, hasB bool, a, b float64, layers []string, layer, beforeWhy string, ok func() bool) {
	if hasA {
		r.After = &a
	}
	if hasB && beforeWhy != "" {
		r.Before = &b
	}
	switch {
	case !hasA && layer != "" && !contains(layers, layer):
		r.Status, r.Reason = NotJudged, notMeasured(call, layer)
	case !hasA:
		r.Status, r.Reason = NotJudged, "this call has no "+r.Gate+" number"
	case !hasB:
		r.Status, r.Reason = NotJudged, strings.Replace(beforeWhy, "%s", r.Gate, 1)
	case ok():
		r.Status = Pass
	default:
		r.Status = Failed
	}
}

// changedLines judges a changed-lines rule from its counts (deferred: the
// uncovered changed lines left out).
func (j *judgement) changedLines(r *Metric, layers []string, layer string, deferred int) {
	switch {
	case !contains(layers, layer):
		r.Status, r.Reason = NotJudged, notMeasured(j.call(), layer)
	case r.Of == 0 && deferred > 0:
		r.Status, r.Reason = Pass, "every uncovered changed line deferred"
	case r.Of == 0:
		r.Status, r.Reason = Pass, "no changed executable line"
		if layer == string(store.Mutants) {
			r.Reason = "no judged mutant on a changed line"
		}
	default:
		pct := 100 * float64(r.Hit) / float64(r.Of)
		r.After = &pct
		r.Status = Pass
		if pct < r.Limit-1e-9 {
			r.Status = Failed
		}
	}
}

// notMeasured is the reason of a rule whose layer the call did not
// measure, with the call that measures it.
func notMeasured(call report.Call, layer string) string {
	flag := map[string]string{string(store.Mutants): "--mutants", string(store.Footprints): "--per-test",
		string(store.Renders): "--renders"}[layer]
	if flag == "" {
		return "this call measured no " + layer + " (run it without --no-coverage)"
	}
	return "this call measured no " + layer + " (run " + call.Measure(flag) + ")"
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// changedCoverage counts the executable lines of the project's files the
// change added or edited (changed lines ∩ exec, design-monorepo §13.4)
// and those the suite ran; an uncovered one in a function another suite
// covers in the baseline is deferred and left out.
func (j *judgement) changedCoverage(ctx context.Context) (hit, of int, deferred []DeferredLine, err error) {
	for _, r := range j.headRuns {
		if r.Key.Layer != store.Coverage || !j.own(r) {
			continue
		}
		rows, err := j.coverage(r.ID)
		if err != nil {
			return 0, 0, nil, err
		}
		paths := make([]string, 0, len(rows))
		for p := range rows {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			f := j.changes.Changed(p)
			if f == nil || !j.inProject(p) {
				continue
			}
			row := rows[p]
			for _, l := range row.Exec.Ints() {
				if !f.Touches(l, l) {
					continue
				}
				if row.Hit.Has(l) {
					hit, of = hit+1, of+1
					continue
				}
				if fn, ok := j.functionAt(p, l); ok {
					if why := j.coveredElsewhere(p, fn.lo, fn.hi); why != "" {
						deferred = append(deferred, DeferredLine{File: p, Line: l, Reason: why})
						continue
					}
				}
				of++
			}
		}
	}
	return hit, of, deferred, nil
}

// changedMutants counts the suite's judged mutants (killed or survived) on
// lines of the project's files the change added or edited, and the killed
// ones; a survivor another suite may kill (deferred) is left out.
func (j *judgement) changedMutants(ctx context.Context) (hit, of int, err error) {
	for _, r := range j.headRuns {
		if r.Key.Layer != store.Mutants || !j.own(r) {
			continue
		}
		ms, err := j.s.Mutants(ctx, r.ID)
		if err != nil {
			return 0, 0, err
		}
		funcs, err := j.s.MutantFuncs(ctx, r.ID)
		if err != nil {
			return 0, 0, err
		}
		for _, m := range ms {
			fn, ok := funcs[m.Func]
			if !ok || !j.inProject(fn.Path) {
				continue
			}
			f := j.changes.Changed(fn.Path)
			if f == nil || !f.Touches(m.Line, m.Line) {
				continue
			}
			switch m.Outcome {
			case store.Killed:
				hit, of = hit+1, of+1
			case store.Survived:
				if j.killableElsewhere(fn.Path, fn.StartLine, fn.EndLine) == "" {
					of++
				}
			}
		}
	}
	return hit, of, nil
}

// pragmas is the coverage-ignore findings of the project's files on lines
// the change added or edited (refine reports every pragma as advice).
func (j *judgement) pragmas() []Pragma {
	out := []Pragma{}
	for _, f := range j.headFs {
		if f.Kind != findings.CoverageIgnore || !j.inProject(f.File) {
			continue
		}
		c := j.changes.Changed(f.File)
		if c == nil || !c.Touches(f.Line, f.Line) {
			continue
		}
		p := Pragma{File: f.File, Line: f.Line, Gates: j.rules.Findings.CoverageIgnore == config.Fail}
		var d struct {
			Pragma string `json:"pragma"`
		}
		if decodeDetail(f, &d) {
			p.Token = d.Pragma
		}
		out = append(out, p)
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].File != out[b].File {
			return out[a].File < out[b].File
		}
		return out[a].Line < out[b].Line
	})
	return out
}

// missing is the gates.require layers the call's own runs lack (an error
// run does not count).
func (j *judgement) missing() []string {
	out := []string{}
	for _, l := range j.rules.Require {
		found := false
		for _, r := range j.headRuns {
			if j.own(r) && string(r.Key.Layer) == l && r.Status != store.RunError {
				found = true
			}
		}
		if !found {
			out = append(out, l)
		}
	}
	return out
}

// exit is 3 when a rule fails, else 4 when a required layer was not
// judged, else 0.
func (v *Verdict) exit() int {
	fails := v.Ratchet.Regressions > 0
	blocked := len(v.Missing) > 0 || v.Ratchet.Exit == report.ExitNotJudged
	for _, m := range v.Metrics {
		fails = fails || m.Status == Failed
		blocked = blocked || m.Status == NotJudged && m.layer != "" && contains(v.Rules.Require, m.layer)
	}
	for _, p := range v.Pragmas {
		fails = fails || p.Gates
	}
	switch {
	case fails:
		return report.ExitGate
	case blocked:
		return report.ExitNotJudged
	}
	return report.ExitOK
}

// decodeDetail decodes f's detail into v (false when it has none).
func decodeDetail(f findings.Finding, v any) bool {
	return len(f.Detail) > 0 && json.Unmarshal(f.Detail, v) == nil
}
