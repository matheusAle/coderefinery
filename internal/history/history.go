// Package history is the run history of docs/design-monorepo.md §11.4:
// `measure --record` appends one line per (commit, project, suite) to
// .coderefinery/history/<YYYY-MM>.jsonl (text first, through
// internal/store, which indexes it), and `coderefinery history` folds the
// lines into one row per snapshot (commit, tree), newest first. measure
// without --record, assay and refine write nothing; the diff still
// appends its own line (R3 removes that).
//
// A line carries the suite's own numbers as metrics and the repository's
// as totals. Lines of schema 1 (totals only) still fold.
package history

import (
	"context"
	"maps"
	"math"
	"os/exec"
	"slices"
	"sort"
	"strings"

	"github.com/matheusAle/coderefinery/internal/findings"
	"github.com/matheusAle/coderefinery/internal/store"
)

// Events.
const (
	Record = "record" // `measure --record`: schema 2, one line per (commit, project, suite)
	Assay  = "assay"
	Refine = "refine"
	Diff   = "diff"
)

// Totals beyond store's indexed keys: the finding kinds without a §4.1 name.
const (
	TotalUncovered     = "uncovered"
	TotalDupTestPairs  = "dup_test_pairs"
	TotalUntestedArms  = "untested_arms"
	TotalRetested      = "retested"
	TotalOnlyGuard     = "only_guard"
	TotalSamePath      = "same_path"
	TotalSameAssertion = "same_assertion"
	TotalLevels        = "levels"

	TotalE2EOnly        = "e2e_only"
	TotalDependentsOnly = "dependents_only"
	TotalCoverageIgnore = "coverage_ignore"
)

// totalKeys is the total each finding kind is counted under.
var totalKeys = map[findings.Kind]string{
	findings.Crap:          store.TotalCrapOver,
	findings.Dup:           store.TotalDupPairs,
	findings.JSX:           store.TotalJSXPairs,
	findings.React:         store.TotalReactViolations,
	findings.Survivor:      store.TotalSurvived,
	findings.ZeroKill:      store.TotalZeroKill,
	findings.Shadowed:      store.TotalShadowed,
	findings.Uncovered:     TotalUncovered,
	findings.DupTest:       TotalDupTestPairs,
	findings.Arm:           TotalUntestedArms,
	findings.Retested:      TotalRetested,
	findings.OnlyGuard:     TotalOnlyGuard,
	findings.SamePath:      TotalSamePath,
	findings.SameAssertion: TotalSameAssertion,
	findings.Level:         TotalLevels,

	findings.E2EOnly:        TotalE2EOnly,
	findings.DependentsOnly: TotalDependentsOnly,
	findings.CoverageIgnore: TotalCoverageIgnore,
}

// TotalKey is the totals key a finding kind is counted under.
func TotalKey(k findings.Kind) string { return totalKeys[k] }

// Counts is the totals of a judging run: for every judged kind, how many
// of fs are over their threshold, accepted ones included (0: judged and
// clean).
func Counts(fs []findings.Finding, judged map[findings.Kind]bool) map[string]float64 {
	out := map[string]float64{}
	for k, ok := range judged {
		if ok {
			out[TotalKey(k)] = 0
		}
	}
	for _, f := range fs {
		if !f.Over || !judged[f.Kind] {
			continue
		}
		out[TotalKey(f.Kind)]++
	}
	return out
}

// Entry is one run to record.
type Entry struct {
	Event    string
	Commit   string // "" outside git
	Tree     string
	Snapshot int64 // its measured layers become the line's layers (0: none)
	Totals   map[string]float64
	Tool     string // coderefinery version
}

// Append writes e's line: layers from the snapshot's runs, the current
// branch from git (none when detached or outside git).
func Append(ctx context.Context, s *store.Store, e Entry) error {
	layers, err := layersOf(ctx, s, e.Snapshot)
	if err != nil {
		return err
	}
	return s.AppendHistory(ctx, store.HistoryLine{Commit: e.Commit, Tree: e.Tree, Branch: branch(s.Root()), Event: e.Event,
		Tool: e.Tool, Layers: layers, Totals: e.Totals})
}

func layersOf(ctx context.Context, s *store.Store, snap int64) ([]string, error) {
	if snap == 0 {
		return nil, nil
	}
	runs, err := s.Runs(ctx, snap)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range runs {
		if !slices.Contains(out, string(r.Key.Layer)) {
			out = append(out, string(r.Key.Layer))
		}
	}
	sort.Strings(out)
	return out, nil
}

func branch(root string) string {
	out, err := exec.Command("git", "-C", root, "symbolic-ref", "--short", "-q", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// Recording is the one suite a `measure --record` call stores a line for.
type Recording struct {
	Snapshot store.Snapshot
	Project  string // the project dir, relative to the root
	Suite    string
	Kind     string // the suite's kind ("" when not inferred)
	Tool     string // coderefinery version
}

// Recorded appends the schema 2 line of rec (§11.4): the suite's own
// numbers as metrics (Own) and the repository's as totals, both from the
// snapshot's view. A number its layer did not measure is left out.
func Recorded(ctx context.Context, s *store.Store, rec Recording) error {
	runs, err := s.Runs(ctx, rec.Snapshot.ID)
	if err != nil {
		return err
	}
	fs, err := s.Findings(ctx, rec.Snapshot.ID)
	if err != nil {
		return err
	}
	judged, err := s.JudgedLayers(ctx, rec.Snapshot.ID)
	if err != nil {
		return err
	}
	metrics, layers, err := Own(ctx, s, runs, fs, judged[findings.Assay], rec.Project, rec.Suite)
	if err != nil {
		return err
	}
	var all acc
	for _, r := range runs {
		if err := all.add(ctx, s, r, ""); err != nil {
			return err
		}
	}
	totals := all.numbers(false)
	if v, ok := totals[MetricSeconds]; ok { // the table's and --metric's name for it
		totals[store.TotalSuiteSeconds] = v
		delete(totals, MetricSeconds)
	}
	delete(totals, MetricCoverage) // coverage of a repository is the union's: assay's, not a sum of suites
	for _, f := range fs {
		if f.Over && (f.Kind == findings.Crap || f.Kind == findings.Dup) {
			totals[TotalKey(f.Kind)]++
		}
	}
	return s.AppendHistory(ctx, store.HistoryLine{Commit: rec.Snapshot.Commit, Tree: rec.Snapshot.Tree, Branch: branch(s.Root()),
		Event: Record, Tool: rec.Tool, Project: rec.Project, Suite: rec.Suite, Kind: rec.Kind, Layers: layers,
		Metrics: metrics, Totals: totals})
}

// Own is the numbers of (project, suite) in a snapshot's runs and
// findings: the per-call gates' metrics and a record line's
// (design-monorepo §11.3, §11.4), and the layers its own runs hold.
//   - coverage: line coverage % of the project's files by the suite's
//     coverage run (executable lines as the tool reports them);
//   - score: killed / (killed + survived) % of the suite's mutants run (every
//     project's sites it ran), with the counts of each outcome;
//   - crap_over, dup_pairs: CRAP and duplicate findings over their
//     threshold in the project's files (absent unless assayed: assay
//     judged the snapshot);
//   - tests, failed, seconds: its results run.
func Own(ctx context.Context, s *store.Store, runs []store.Run, fs []findings.Finding, assayed bool, project, suite string) (map[string]float64, []string, error) {
	var mine acc
	var layers []string
	for _, r := range runs {
		if !OwnRun(r, project, suite) {
			continue
		}
		if !slices.Contains(layers, string(r.Key.Layer)) {
			layers = append(layers, string(r.Key.Layer))
		}
		if err := mine.add(ctx, s, r, project); err != nil {
			return nil, nil, err
		}
	}
	sort.Strings(layers)
	metrics := mine.numbers(true)
	if assayed {
		metrics[store.TotalCrapOver], metrics[store.TotalDupPairs] = 0, 0
	}
	for _, f := range fs {
		if f.Over && (f.Kind == findings.Crap || f.Kind == findings.Dup) && InProject(f.File, project) {
			metrics[TotalKey(f.Kind)]++
		}
	}
	return metrics, layers, nil
}

// OwnRun reports whether r is a run of (project, suite).
func OwnRun(r store.Run, project, suite string) bool {
	return r.Key.Suite != 0 && r.Suite.Name == suite && r.Module.Dir == project
}

// InProject reports whether the repo-relative path lies in the project dir
// ("." holds every path).
func InProject(path, project string) bool {
	return project == "." || project == "" || path == project || strings.HasPrefix(path, project+"/")
}

// acc sums the numbers of runs.
type acc struct {
	tests, failed, mutants, killed, survived, uncovered int
	seconds                                             float64
	exec, hit                                           int
	ranTests, ranMutants, ranCov                        bool
}

// add adds run r; project ("" for every file) narrows the coverage to the
// project's files.
func (a *acc) add(ctx context.Context, s *store.Store, r store.Run, project string) error {
	switch r.Key.Layer {
	case store.Results:
		a.ranTests = true
		tests, err := s.Tests(ctx, r.ID)
		if err != nil {
			return err
		}
		for _, c := range tests {
			if c.Parent {
				continue
			}
			a.tests++
			if c.Status == store.TestFail || c.Status == store.TestError {
				a.failed++
			}
		}
		a.seconds += r.Seconds
	case store.Coverage:
		a.ranCov = true
		cov, err := s.Coverage(ctx, r.ID)
		if err != nil {
			return err
		}
		for _, c := range cov {
			if project != "" && !InProject(c.Path, project) {
				continue
			}
			a.exec += c.Exec.Count()
			a.hit += c.Hit.Count()
		}
	case store.Mutants:
		a.ranMutants = true
		ms, err := s.Mutants(ctx, r.ID)
		if err != nil {
			return err
		}
		for _, m := range ms {
			a.mutants++
			switch m.Outcome {
			case store.Killed:
				a.killed++
			case store.Survived:
				a.survived++
			case store.Uncovered:
				a.uncovered++
			}
		}
	}
	return nil
}

// Metric names of a record line beyond store's indexed keys.
const (
	MetricCoverage = "coverage"
	MetricSeconds  = "seconds"
	MetricFailed   = "failed"
)

func round1(v float64) float64 { return math.Round(10*v) / 10 }

// numbers is a's numbers; own scores the mutants as the per-call gate
// does (killed / (killed + survived)), else as the repository's totals
// (killed / every mutant).
func (a *acc) numbers(own bool) map[string]float64 {
	out := map[string]float64{}
	if a.ranTests {
		out[store.TotalTests] = float64(a.tests)
		out[MetricFailed] = float64(a.failed)
		out[MetricSeconds] = math.Round(100*a.seconds) / 100
	}
	if a.ranCov && a.exec > 0 {
		out[MetricCoverage] = round1(100 * float64(a.hit) / float64(a.exec))
	}
	if judged := a.killed + a.survived; a.ranMutants && a.mutants > 0 && (!own || judged > 0) {
		if own {
			out[store.TotalScore] = round1(100 * float64(a.killed) / float64(judged))
		} else {
			out[store.TotalScore] = round1(100 * float64(a.killed) / float64(a.mutants))
		}
		out[store.TotalMutants] = float64(a.mutants)
		out[store.TotalKilled] = float64(a.killed)
		out[store.TotalSurvived] = float64(a.survived)
		out[TotalUncovered] = float64(a.uncovered)
	}
	return out
}

// OfSuite is lines narrowed to the (project, suite) a record line is for:
// project/suite, e.g. "apps/web/dom" (a project dir is a path, so the last
// slash splits). Lines of schema 1 and other suites drop out. Each kept
// line's metrics stand in for its totals, so Fold shows the suite's numbers.
func OfSuite(lines []store.HistoryLine, spec string) []store.HistoryLine {
	project, suite := ".", spec
	if i := strings.LastIndex(spec, "/"); i >= 0 {
		project, suite = spec[:i], spec[i+1:]
	}
	var out []store.HistoryLine
	for _, l := range lines {
		if l.Suite != suite || (l.Project != project && !(project == "." && l.Project == "")) {
			continue
		}
		l.Totals = maps.Clone(l.Metrics)
		if v, ok := l.Totals[MetricSeconds]; ok {
			l.Totals[store.TotalSuiteSeconds] = v
		}
		out = append(out, l)
	}
	return out
}

// Row is one snapshot's state: every total from the latest line that
// carries it, the layers any line saw, the latest line's time, branch and
// tool.
type Row struct {
	At     string             `json:"at"`
	Commit string             `json:"commit"`
	Tree   string             `json:"tree"`
	Branch string             `json:"branch,omitempty"`
	Tool   string             `json:"tool,omitempty"`
	Events []string           `json:"events"`
	Layers []string           `json:"layers"`
	Totals map[string]float64 `json:"totals"`
	last   int                // index of its latest line: orders rows within one second
}

// Fold folds lines (oldest first, as store.History returns them) into one
// row per (commit, tree), newest first.
func Fold(lines []store.HistoryLine) []Row {
	type key struct{ commit, tree string }
	idx := map[key]int{}
	var rows []Row
	for n, l := range lines {
		k := key{l.Commit, l.Tree}
		i, ok := idx[k]
		if !ok {
			i = len(rows)
			idx[k] = i
			rows = append(rows, Row{Commit: l.Commit, Tree: l.Tree, Totals: map[string]float64{}, Layers: []string{}, Events: []string{}})
		}
		r := &rows[i]
		r.At, r.Branch, r.Tool, r.last = l.At, l.Branch, l.Tool, n
		for name, v := range l.Totals {
			r.Totals[name] = v
		}
		for _, layer := range l.Layers {
			if !slices.Contains(r.Layers, layer) {
				r.Layers = append(r.Layers, layer)
			}
		}
		if !slices.Contains(r.Events, l.Event) {
			r.Events = append(r.Events, l.Event)
		}
	}
	for i := range rows {
		sort.Strings(rows[i].Layers)
		sort.Strings(rows[i].Events)
	}
	sort.Slice(rows, func(a, b int) bool {
		if rows[a].At != rows[b].At {
			return rows[a].At > rows[b].At
		}
		return rows[a].last > rows[b].last
	})
	return rows
}
