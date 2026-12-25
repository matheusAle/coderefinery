// Package history is the run history of docs/design-monorepo.md §11.4:
// `measure --record` appends one line per (commit, project, suite) to
// .coderefinery/history/<YYYY-MM>.jsonl (text first, through
// internal/store, which indexes it), and `coderefinery history` folds the
// lines into one row per snapshot (commit, tree), newest first. measure
// without --record, assay and refine write nothing.
//
// A line carries the suite's own numbers as metrics and the repository's
// as totals, every metric internal/stats defines (schema 4). Lines of
// schema 1 (totals only) to 3 still fold.
package history

import (
	"context"
	"maps"
	"os/exec"
	"slices"
	"sort"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/stats"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// Events.
const (
	Record = "record" // `measure --record`: schema 2 and later, one line per (commit, project, suite)
	Assay  = "assay"
	Refine = "refine"
)

// Totals beyond store's indexed keys: the finding kinds without a §4.1 name.
const (
	TotalUncovered     = "uncovered"
	TotalLostGuards    = stats.LostGuards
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
	findings.LostGuard:     TotalLostGuards,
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

	findings.LoggedError:   stats.LoggedErrors,
	findings.LoggedWarning: stats.LoggedWarnings,
	findings.Swallowed:     stats.Swallowed,
}

// TotalKey is the totals key a finding kind is counted under.
func TotalKey(k findings.Kind) string { return totalKeys[k] }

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

// Recorded appends the line of rec (§11.4, schema 4): the suite's own
// numbers as metrics (stats.Own) and the repository's as totals (the union
// over every suite, as `coderefinery stats --by repo` prints them), each
// every metric internal/stats defines that its layer measured.
func Recorded(ctx context.Context, s *store.Store, rec Recording) error {
	sn, err := stats.Load(ctx, s, rec.Snapshot)
	if err != nil {
		return err
	}
	metrics, layers, err := stats.Own(ctx, s, sn, rec.Project, rec.Suite)
	if err != nil {
		return err
	}
	repo, err := sn.Tally(ctx, s, stats.Repo())
	if err != nil {
		return err
	}
	return s.AppendHistory(ctx, store.HistoryLine{Commit: rec.Snapshot.Commit, Tree: rec.Snapshot.Tree, Branch: branch(s.Root()),
		Event: Record, Tool: rec.Tool, Project: rec.Project, Suite: rec.Suite, Kind: rec.Kind, Layers: layers,
		Metrics: metrics, Totals: repo.Numbers()})
}

// LegacySeconds is the name a suite's seconds had in the metrics of lines
// before schema 4 (stats.Seconds, suite_s, since).
const LegacySeconds = "seconds"

// OfSuite is lines narrowed to the (project, suite) a record line is for:
// project/suite, e.g. "apps/web/dom" (a project dir is a path, so the last
// slash splits). Lines of schema 1 and other suites drop out. Each kept
// line's metrics stand in for its totals, so Fold shows the suite's numbers.
func OfSuite(lines []store.HistoryLine, spec string) []store.HistoryLine {
	project, suite := stats.SplitSuite(spec)
	var out []store.HistoryLine
	for _, l := range lines {
		if l.Suite != suite || (l.Project != project && !(project == "." && l.Project == "")) {
			continue
		}
		l.Totals = maps.Clone(l.Metrics)
		if v, ok := l.Totals[LegacySeconds]; ok {
			delete(l.Totals, LegacySeconds)
			l.Totals[stats.Seconds] = v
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
