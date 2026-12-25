package stats

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/change"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

func eq(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %#v\nwant %#v", what, got, want)
	}
}

// A metric whose layer did not measure the scope is absent, never 0; a
// layer that measured it and found nothing is 0.
func TestNumbersLeaveOutWhatNoLayerMeasured(t *testing.T) {
	eq(t, "nothing measured", Tally{}.Numbers(), map[string]float64{})
	eq(t, "coverage stored but no line of the scope", Tally{Covered: true}.Numbers(), map[string]float64{})
	eq(t, "assayed, clean, before scored rows", Tally{Assayed: true}.Numbers(), map[string]float64{CrapOver: 0, DupPairs: 0})
	eq(t, "scored, no coverage: functions but no CRAP", Tally{Assayed: true, Scored: true, Functions: 3}.Numbers(),
		map[string]float64{CrapOver: 0, DupPairs: 0, Functions: 3})
	eq(t, "refine judged the kills", Tally{KillsJudged: true, Shadowed: 1}.Numbers(), map[string]float64{ZeroKill: 0, Shadowed: 1})
	eq(t, "lines and arms", Tally{Covered: true, Exec: 3, Hit: 2, Armed: true, Arms: 4, Took: 1}.Numbers(),
		map[string]float64{Coverage: 66.7, ArmCoverage: 25})
	eq(t, "tests", Tally{Ran: true, Tests: 4, Failed: 1, Flaky: 1, Seconds: 1.234}.Numbers(),
		map[string]float64{Tests: 4, Failed: 1, Flaky: 1, Seconds: 1.23})
}

// Killed counts every kill, a sentinel's too, and the sentinels are told
// apart; the mutation score is killed ÷ all, the kill rate killed ÷
// (killed + survived), absent when no site ran.
func TestMutantOutcomesScoreAndKillRate(t *testing.T) {
	var tl Tally
	for _, m := range []struct {
		o store.Outcome
		s string
	}{{store.Killed, ""}, {store.Killed, store.SentinelTimeout}, {store.Killed, store.SentinelMemory}, {store.Killed, store.SentinelBuild},
		{store.Survived, ""}, {store.Uncovered, ""}, {store.Uncovered, ""}, {store.Uncovered, ""}} {
		tl.mutant(m.o, m.s)
	}
	eq(t, "numbers", tl.Numbers(), map[string]float64{Mutants: 8, Killed: 4, Survived: 1, Uncovered: 3, Timeout: 1, Memory: 1, Build: 1,
		MutationScore: 50, KillRate: 80})
	var none Tally
	none.mutant(store.Uncovered, "")
	got := none.Numbers()
	if _, ok := got[KillRate]; ok || got[MutationScore] != 0 || got[Mutants] != 1 {
		t.Errorf("every site uncovered: %v", got)
	}
}

// Every metric is defined once, with a title and a direction; DefOf finds
// it and nothing else.
func TestEveryMetricHasOneDefinition(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range Defs {
		if seen[d.Key] || d.Title == "" || d.Layer == "" {
			t.Errorf("def %+v: duplicate or incomplete", d)
		}
		seen[d.Key] = true
	}
	d, ok := DefOf(KillRate)
	eq(t, "kill rate", []any{d.Title, d.Unit, d.Better, ok}, []any{"Kill%", "%", "up", true})
	_, ok = DefOf("score")
	eq(t, "no such metric", ok, false)
	eq(t, "file rows have no tests", len(Applies(ByFile)) < len(Applies(ByProject)), true)
}

func TestValueDeltaAndAge(t *testing.T) {
	eq(t, "values", []string{Value(Coverage, 81), Value(Seconds, 1.5), Value(CrapMax, 12), Value(Tests, 41)},
		[]string{"81.0", "1.50", "12.0", "41"})
	eq(t, "deltas", []string{Delta(Coverage, 1.25), Delta(Survived, -3), Delta(Tests, 0)}, []string{"▲1.2", "▼3", "="})
	eq(t, "ages", []string{Age(42), Age(300), Age(3 * 3600), Age(5 * 86400)}, []string{"42s", "5m", "3h", "5d"})
}

func TestProjectOfAndSplitSuite(t *testing.T) {
	eq(t, "deepest project", ProjectOf("apps/web/src/a.js", []string{".", "apps", "apps/web"}), "apps/web")
	eq(t, "the root", ProjectOf("lib/a.py", []string{"apps/web"}), ".")
	p, s := SplitSuite("apps/web/dom")
	eq(t, "spec", []string{p, s}, []string{"apps/web", "dom"})
	p, s = SplitSuite("unit")
	eq(t, "a root project's suite", []string{p, s}, []string{".", "unit"})
}

// Compare puts the baseline's numbers and the change on each row, follows
// a rename, and keeps a row only the baseline has (a removed function).
func TestCompareAddsBaseDeltaAndTheBaselineOnlyRows(t *testing.T) {
	head := []Row{{Key: "new.go", File: "new.go", Metrics: map[string]float64{Coverage: 80, Tests: 3}}}
	base := []Row{{Key: "old.go", File: "old.go", Metrics: map[string]float64{Coverage: 75.5}},
		{Key: "gone.go", File: "gone.go", Metrics: map[string]float64{Coverage: 10}}}
	rows := Compare(head, base, map[string]string{"old.go": "new.go"})
	eq(t, "rows", len(rows), 2)
	eq(t, "the renamed file", []any{rows[0].Base, rows[0].Delta, rows[0].BaseOnly},
		[]any{map[string]float64{Coverage: 75.5}, map[string]float64{Coverage: 4.5}, false})
	eq(t, "the removed file", []any{rows[1].Key, rows[1].BaseOnly, rows[1].Metrics, rows[1].Base},
		[]any{"gone.go", true, map[string]float64{}, map[string]float64{Coverage: 10}})
}

// --changed keeps files the change touched, functions with a changed line,
// and the projects holding a changed file.
func TestTouchedKeepsWhatTheChangeTouched(t *testing.T) {
	ch := &change.Changes{Files: map[string]*change.File{"a/x.go": {Path: "a/x.go", OldPath: "a/x.go",
		Hunks: []change.Hunk{{OldStart: 10, OldLines: 1, NewStart: 10, NewLines: 1}}}}, Deleted: map[string]bool{"a/y.go": true}}
	files := []Row{{Key: "a/x.go", File: "a/x.go"}, {Key: "a/y.go", File: "a/y.go"}, {Key: "b/z.go", File: "b/z.go"}}
	eq(t, "files", keys(Touched(files, ch, ByFile)), []string{"a/x.go", "a/y.go"})
	fns := []Row{{Key: "f", File: "a/x.go", Line: 8, EndLine: 12}, {Key: "g", File: "a/x.go", Line: 14, EndLine: 20}}
	eq(t, "functions", keys(Touched(fns, ch, ByFunction)), []string{"f"})
	projects := []Row{{Key: "a", Project: "a"}, {Key: "b", Project: "b"}}
	eq(t, "projects", keys(Touched(projects, ch, ByProject)), []string{"a"})
}

func keys(rows []Row) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.Key)
	}
	return out
}

// --sort puts the worst first: the lowest coverage, the highest CRAP; rows
// without the metric last.
func TestSortPutsTheWorstFirst(t *testing.T) {
	rows := []Row{{Key: "a", Metrics: map[string]float64{Coverage: 90, CrapMax: 3}}, {Key: "b", Metrics: map[string]float64{}},
		{Key: "c", Metrics: map[string]float64{Coverage: 40, CrapMax: 30}}}
	Sort(rows, Coverage)
	eq(t, "coverage", keys(rows), []string{"c", "a", "b"})
	Sort(rows, CrapMax)
	eq(t, "crap", keys(rows), []string{"c", "a", "b"})
}

// The text marks a missing number – with a footnote naming what adds it,
// one footnote per reason; a single row prints one metric per line.
func TestTextMarksAMissingNumberWithItsFootnote(t *testing.T) {
	why := "no mutants layer: run coderefinery measure --project apps/web --suite NAME --mutants -- <command>"
	rows := []Row{
		{Key: "apps/web", Project: "apps/web", Metrics: map[string]float64{Coverage: 81.2, Tests: 4},
			NotJudged: map[string]string{Mutants: why, MutationScore: why}, Measured: &Measured{Commit: "1a2b3c4d5e6f7a8b", AgeS: 7200}},
		{Key: "packages/core", Project: "packages/core", Metrics: map[string]float64{Coverage: 60, Tests: 2, Mutants: 4, MutationScore: 50},
			NotJudged: map[string]string{}, Measured: &Measured{Commit: "1a2b3c4d5e6f7a8b", AgeS: 60}},
	}
	rep := &Report{By: ByProject, Numbers: "union", Suites: []string{"apps/web unit", "packages/core unit"}, E2E: []string{},
		Metrics: []Def{mustDef(Coverage), mustDef(Mutants), mustDef(MutationScore), mustDef(Tests)}, Rows: rows, Shown: 2,
		Summary: Row{Metrics: map[string]float64{Coverage: 70.6, Tests: 6}}}
	var b bytes.Buffer
	WriteText(&b, rep, "1a2b3c4d5e (2h)")
	eq(t, "text", b.String(), `stats: 2 projects · snapshot 1a2b3c4d5e (2h) · coverage 70.6% · tests 6
numbers: union over suites: coverage and mutants of 2 suites (apps/web unit, packages/core unit)

Project        Cov%  Mutants  Score%  Tests  Measured
apps/web       81.2       –¹      –¹      4  1a2b3c4d5e6f 2h
packages/core  60.0        4    50.0      2  1a2b3c4d5e6f 1m

–¹ `+why+`
`)
	b.Reset()
	rep.Rows, rep.Shown = rows[:1], 1
	rep.Baseline = &Baseline{Text: "baseline: store (main 0f0f0f0f0f)"}
	rep.Rows[0].Base, rep.Rows[0].Delta = map[string]float64{Coverage: 80}, map[string]float64{Coverage: 1.2}
	WriteText(&b, rep, "1a2b3c4d5e (2h)")
	eq(t, "one row, with its base", b.String(), `stats: 1 project · snapshot 1a2b3c4d5e (2h) · coverage 70.6% · tests 6
numbers: union over suites: coverage and mutants of 2 suites (apps/web unit, packages/core unit)
baseline: store (main 0f0f0f0f0f)

apps/web
Metric                Value  Base     Δ
  Cov%                 81.2  80.0  ▲1.2
  Mutants                –¹     –     –
  Score%                 –¹     –     –
  Tests                   4     –     –
  Measured  1a2b3c4d5e6f 2h

–¹ `+why+`
`)
}

func mustDef(key string) Def {
	d, ok := DefOf(key)
	if !ok {
		panic(key)
	}
	return d
}

// What passing tests logged counts signatures per kind, a signature two
// suites of a project logged once (refine's grouping), and is absent when
// a results run counted captured none (measured before log capture).
func TestLoggedSignaturesPerKind(t *testing.T) {
	run := func(project, suite string, producer int) store.Run {
		return store.Run{Key: store.RunKey{Layer: store.Results, Producer: producer}, Module: store.Module{Dir: project},
			Suite: store.Suite{Name: suite}}
	}
	var tl Tally
	tl.logs(run("web", "unit", store.LogsProducer), []store.Log{
		{Test: "a", Kind: "error", Signature: "db down", Count: 3}, {Test: "b", Kind: "error", Signature: "db down", Count: 1},
		{Test: "a", Kind: "warning", Signature: "old api", Count: 1}, {Test: "(suite)", Kind: "swallowed", Signature: "open handle: Timeout", Count: 1},
	})
	tl.logs(run("web", "dom", store.LogsProducer), []store.Log{{Test: "c", Kind: "error", Signature: "db down", Count: 2}})
	tl.logs(run("api", "unit", store.LogsProducer), []store.Log{{Test: "d", Kind: "error", Signature: "db down", Count: 1}})
	eq(t, "signatures per kind (per project)", tl.Numbers(), map[string]float64{LoggedErrors: 2, LoggedWarnings: 1, Swallowed: 1})

	var clean Tally
	clean.logs(run("web", "unit", store.LogsProducer), nil)
	eq(t, "captured, nothing logged: zeros", clean.Numbers(), map[string]float64{LoggedErrors: 0, LoggedWarnings: 0, Swallowed: 0})

	var old Tally
	old.logs(run("web", "unit", store.LogsProducer), []store.Log{{Test: "a", Kind: "error", Signature: "x", Count: 1}})
	old.logs(run("web", "e2e", 1), nil)
	eq(t, "a run that captured none: absent", old.Numbers(), map[string]float64{})
	d, ok := DefOf(Swallowed)
	eq(t, "the metric's definition", []any{d.Title, d.Layer, d.Better, ok}, []any{"Swallowed", "results", "down", true})
	eq(t, "a suite number, not a file's", []bool{applies(LoggedErrors, BySuite), applies(LoggedErrors, ByFile)}, []bool{true, false})
}
