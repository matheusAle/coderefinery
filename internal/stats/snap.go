package stats

import (
	"context"
	"slices"
	"sort"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// Snap is what stats reads of one snapshot: its runs, assay's and refine's
// findings, assay's scored functions and what judged it.
type Snap struct {
	Snapshot    store.Snapshot
	Runs        []store.Run
	Findings    []findings.Finding
	Crap        []store.CrapRow
	Assayed     bool // assay judged the snapshot
	Refined     bool // refine judged the snapshot
	KillsJudged bool // ... and its kills section (zero-kill, shadowed)
	LostJudged  bool // ... and the lost guards, against a baseline, over a mutants layer (LostGuardsSection)
	NotJudged   []store.NotJudged

	tests map[int64][]store.Test // results runs' tests, read once
	union *Union
	tool  store.ToolExec // the tools' executable lines of every usable coverage run, read once
}

// Load reads a snapshot.
func Load(ctx context.Context, s *store.Store, snap store.Snapshot) (*Snap, error) {
	sn := &Snap{Snapshot: snap}
	var err error
	if sn.Runs, err = s.Runs(ctx, snap.ID); err != nil {
		return nil, err
	}
	if sn.Findings, err = s.Findings(ctx, snap.ID); err != nil {
		return nil, err
	}
	if sn.Crap, err = s.CrapRows(ctx, snap.ID); err != nil {
		return nil, err
	}
	judged, err := s.JudgedLayers(ctx, snap.ID)
	if err != nil {
		return nil, err
	}
	if sn.NotJudged, err = s.NotJudged(ctx, snap.ID); err != nil {
		return nil, err
	}
	sn.Assayed, sn.Refined = judged[findings.Assay], judged[findings.Refine]
	sn.KillsJudged = sn.Refined && sn.notJudged(findings.Refine, "kills") == ""
	sn.LostJudged = sn.Refined && sn.mutated() && sn.notJudged(findings.Refine, "gaps") == "" &&
		sn.notJudged(findings.Refine, LostGuardsSection) == ""
	return sn, nil
}

// mutated is whether a usable mutants run is in the snapshot: refine judges
// lost guards only then.
func (sn *Snap) mutated() bool {
	return slices.ContainsFunc(sn.Runs, func(r store.Run) bool { return r.Key.Layer == store.Mutants && r.Status != store.RunError })
}

// notJudged is the stored reason a section was not judged ("" when it was).
func (sn *Snap) notJudged(layer findings.Layer, section string) string {
	for _, nj := range sn.NotJudged {
		if nj.Layer == layer && nj.Section == section {
			return nj.Reason
		}
	}
	return ""
}

// Union is the snapshot's union over its suites (read once).
func (sn *Snap) Union(ctx context.Context, s *store.Store) (*Union, error) {
	if sn.union == nil {
		u, err := ReadUnion(ctx, s, sn.Runs, nil)
		if err != nil {
			return nil, err
		}
		sn.union = &u
	}
	return sn.union, nil
}

// toolExec is the tools' executable lines of the snapshot's usable
// coverage runs, by file version (read once): a suite's row of a file its
// tool never loaded counts the lines another suite's tool reported.
func (sn *Snap) toolExec(ctx context.Context, s *store.Store) (store.ToolExec, error) {
	if sn.tool == nil {
		var runs []int64
		for _, r := range sn.Runs {
			if r.Key.Layer == store.Coverage && r.Status != store.RunError {
				runs = append(runs, r.ID)
			}
		}
		tool, err := s.ToolExecOf(ctx, runs)
		if err != nil {
			return nil, err
		}
		sn.tool = tool
	}
	return sn.tool, nil
}

// testsOf is a results run's tests (read once).
func (sn *Snap) testsOf(ctx context.Context, s *store.Store, r store.Run) ([]store.Test, error) {
	if sn.tests == nil {
		sn.tests = map[int64][]store.Test{}
	}
	if ts, ok := sn.tests[r.ID]; ok {
		return ts, nil
	}
	ts, err := s.Tests(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	sn.tests[r.ID] = ts
	return ts, nil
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

// ProjectOf is the project a file belongs to (design-monorepo §3 rule 4):
// the deepest project dir that holds it, else ".".
func ProjectOf(rel string, projects []string) string {
	best := "."
	for _, p := range projects {
		if p != "." && strings.HasPrefix(rel, p+"/") && len(p) > len(best) {
			best = p
		}
	}
	return best
}

// SplitSuite is a PROJECT/SUITE spec's project and suite: the last slash
// splits ("apps/web/dom" is apps/web's dom); a bare name is the root
// project's suite.
func SplitSuite(spec string) (project, suite string) {
	if i := strings.LastIndex(spec, "/"); i >= 0 {
		return spec[:i], spec[i+1:]
	}
	return ".", spec
}

// Own is the numbers of (project, suite) in a snapshot (design-monorepo
// §11.3, §11.4): the per-call gates' metrics and a record line's, and the
// layers its own runs hold.
//   - coverage, arm_coverage: of the project's files by the suite's
//     coverage run (executable lines and arms as the tool reports them; a
//     file the tool never loaded counts the lines another suite's tool
//     reported for its version, else our parser's);
//   - mutants and their outcomes, mutation_score, kill_rate: the suite's
//     mutants run (every project's sites it ran);
//   - functions, crap_max, crap_over, dup_pairs: assay's rows and
//     findings in the project's files (absent unless assayed);
//   - tests, failed, flaky, suite_s: its results run; zero_kill and
//     shadowed: refine's findings of its tests (absent unless refine
//     judged the kills).
func Own(ctx context.Context, s *store.Store, sn *Snap, project, suite string) (map[string]float64, []string, error) {
	t, layers, err := sn.own(ctx, s, project, suite)
	return t.Numbers(), layers, err
}

func (sn *Snap) own(ctx context.Context, s *store.Store, project, suite string) (Tally, []string, error) {
	var t Tally
	var layers []string
	tests := map[string]bool{}
	for _, r := range sn.Runs {
		if !OwnRun(r, project, suite) {
			continue
		}
		if !slices.Contains(layers, string(r.Key.Layer)) {
			layers = append(layers, string(r.Key.Layer))
		}
		switch r.Key.Layer {
		case store.Results:
			if err := sn.results(ctx, s, r, &t, tests); err != nil {
				return t, nil, err
			}
		case store.Coverage:
			t.Covered = true
			cov, err := s.Coverage(ctx, r.ID)
			if err != nil {
				return t, nil, err
			}
			tool, err := sn.toolExec(ctx, s)
			if err != nil {
				return t, nil, err
			}
			for _, c := range cov {
				if !InProject(c.Path, project) {
					continue
				}
				t.Exec += tool.Exec(c).Count()
				t.Hit += c.Hit.Count()
				if armed(c) {
					t.Armed = true
					t.Arms += c.Units.Count()
					t.Took += store.And(c.Units, c.Taken).Count()
				}
			}
		case store.Mutants:
			t.Mutated = true
			ms, err := s.Mutants(ctx, r.ID)
			if err != nil {
				return t, nil, err
			}
			for _, m := range ms {
				t.mutant(m.Outcome, m.Sentinel)
			}
		}
	}
	sort.Strings(layers)
	in := func(path string) bool { return InProject(path, project) }
	sn.assayed(&t, in, nil)
	sn.kills(&t, tests)
	sn.lostGuards(&t, in)
	return t, layers, nil
}

// results adds a results run's tests and seconds to t and its test ids to
// tests (each as stored and as read with its suite).
func (sn *Snap) results(ctx context.Context, s *store.Store, r store.Run, t *Tally, tests map[string]bool) error {
	t.Ran = true
	ts, err := sn.testsOf(ctx, s, r)
	if err != nil {
		return err
	}
	for _, c := range ts {
		tests[c.Key], tests[store.TestIDWithSuite(c.Key, r.Suite.Name)] = true, true
		if c.Parent {
			continue
		}
		t.Tests++
		if c.Status == store.TestFail || c.Status == store.TestError {
			t.Failed++
		}
		if c.Flaky {
			t.Flaky++
		}
	}
	t.Seconds += r.Seconds
	var logs []store.Log
	if store.LogsCaptured(r) {
		if logs, err = s.Logs(ctx, r.ID); err != nil {
			return err
		}
	}
	t.logs(r, logs)
	return nil
}

// assayed adds assay's numbers of the files in scope: scored functions,
// and the CRAP and duplicate findings over their threshold counted at
// their first file (fn nil), or at the one function fn names.
func (sn *Snap) assayed(t *Tally, in func(string) bool, fn *Span) {
	t.Assayed = sn.Assayed
	t.Scored = len(sn.Crap) > 0
	for _, r := range sn.Crap {
		if fn != nil && fn.is(r) || fn == nil && in(r.Path) {
			t.crap(r)
		}
	}
	if !sn.Assayed {
		return
	}
	for _, f := range sn.Findings {
		if !f.Over || f.Kind != findings.Crap && f.Kind != findings.Dup {
			continue
		}
		switch {
		case fn == nil && in(f.File):
		case fn != nil && f.Kind == findings.Crap && f.Key == findings.CrapKey(fn.Path, fn.NS, fn.Name):
		case fn != nil && f.Kind == findings.Dup && slices.Contains(PairRefs(f.Key), fn.Ref()):
		default:
			continue
		}
		if f.Kind == findings.Crap {
			t.CrapOver++
		} else {
			t.DupPairs++
		}
	}
}

// PairRefs is the two functions (findings.Ref) of a pair finding's key.
func PairRefs(k findings.Key) []string { return strings.SplitN(k.Subject(), "|", 2) }

// LostGuardsSection is the name of refine's not-judged row of the lost
// guards: stored when it computed no baseline (refine --base REF, a gate
// run), so their number is unknown, not 0.
const LostGuardsSection = "lost-guards"

// lostGuards adds refine's lost guards in the files in scope.
func (sn *Snap) lostGuards(t *Tally, in func(string) bool) {
	t.LostJudged = sn.LostJudged
	if !sn.LostJudged {
		return
	}
	for _, f := range sn.Findings {
		if f.Over && f.Kind == findings.LostGuard && in(f.File) {
			t.LostGuards++
		}
	}
}

// kills adds refine's zero-kill and shadowed tests among tests (nil:
// every test).
func (sn *Snap) kills(t *Tally, tests map[string]bool) {
	t.KillsJudged = sn.KillsJudged
	if !sn.KillsJudged {
		return
	}
	for _, f := range sn.Findings {
		if !f.Over || tests != nil && !tests[f.Key.Subject()] {
			continue
		}
		switch f.Kind {
		case findings.ZeroKill:
			t.ZeroKill++
		case findings.Shadowed:
			t.Shadowed++
		}
	}
}
