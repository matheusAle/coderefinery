// Package history is the run history of docs/design-cli.md §4.1: every
// measure, assay, refine (and diff) run appends one summary line to
// .coderefinery/history/<YYYY-MM>.jsonl (text first, through
// internal/store, which indexes it), and `coderefinery history` folds the
// lines into one row per snapshot (commit, tree), newest first.
//
// Totals are counts the gates care about. assay and refine write a
// finding-kind total only for the kinds they judged (TotalKey; a section
// in scope and not "not judged"), so a line also says what was judged:
// Judged turns the lines of a snapshot back into those kinds, which
// `decide prune` and the diff use to tell "judged, nothing found" from
// "never judged".
package history

import (
	"context"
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
	Measure = "measure"
	Assay   = "assay"
	Refine  = "refine"
	Diff    = "diff"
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

// Measured appends measure's line for snap: tests (leaf cases of the
// results layers), suite_s (their seconds), and from the mutants layers
// mutants, killed, survived, uncovered and the score, the percentage of
// mutants killed (uncovered ones count as not killed), 1 decimal.
func Measured(ctx context.Context, s *store.Store, snap store.Snapshot, tool string) error {
	runs, err := s.Runs(ctx, snap.ID)
	if err != nil {
		return err
	}
	t := map[string]float64{}
	for _, r := range runs {
		switch r.Key.Layer {
		case store.Results:
			if err := addResults(ctx, s, r, t); err != nil {
				return err
			}
		case store.Mutants:
			if err := addMutants(ctx, s, r, t); err != nil {
				return err
			}
		}
	}
	if n := t[store.TotalMutants]; n > 0 {
		t[store.TotalScore] = math.Round(1000*t[store.TotalKilled]/n) / 10
	}
	return Append(ctx, s, Entry{Event: Measure, Commit: snap.Commit, Tree: snap.Tree, Snapshot: snap.ID, Totals: t, Tool: tool})
}

func addResults(ctx context.Context, s *store.Store, r store.Run, t map[string]float64) error {
	tests, err := s.Tests(ctx, r.ID)
	if err != nil {
		return err
	}
	for _, c := range tests {
		if !c.Parent {
			t[store.TotalTests]++
		}
	}
	t[store.TotalSuiteSeconds] = math.Round(100*(t[store.TotalSuiteSeconds]+r.Seconds)) / 100
	return nil
}

func addMutants(ctx context.Context, s *store.Store, r store.Run, t map[string]float64) error {
	ms, err := s.Mutants(ctx, r.ID)
	if err != nil {
		return err
	}
	for _, m := range ms {
		t[store.TotalMutants]++
		switch m.Outcome {
		case store.Killed:
			t[store.TotalKilled]++
		case store.Survived:
			t[store.TotalSurvived]++
		case store.Uncovered:
			t[TotalUncovered]++
		}
	}
	return nil
}

// Judged is the finding kinds judged on the snapshot (commit, tree): the
// kinds whose total the latest assay line and the latest refine line of
// that snapshot carry. A kind no such line names was never judged there.
func Judged(lines []store.HistoryLine, commit, tree string) map[findings.Kind]bool {
	latest := map[string]store.HistoryLine{}
	for _, l := range lines { // oldest first: the last one wins
		if l.Commit == commit && l.Tree == tree && (l.Event == Assay || l.Event == Refine) {
			latest[l.Event] = l
		}
	}
	out := map[findings.Kind]bool{}
	for k, key := range totalKeys {
		if l, ok := latest[string(k.Layer())]; ok {
			if _, has := l.Totals[key]; has {
				out[k] = true
			}
		}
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
