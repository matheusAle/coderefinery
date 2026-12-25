package gate

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/change"
	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/decisions"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

func finding(t *testing.T, k findings.Key, value float64, file string, line int, detail string) findings.Finding {
	t.Helper()
	f := findings.Finding{Key: k, File: file, Line: line, Value: value, Over: true}
	if detail != "" {
		f.Detail = json.RawMessage(detail)
	}
	if err := f.Fill(); err != nil {
		t.Fatal(err)
	}
	return f
}

func crapAt(t *testing.T, file, name string, value float64, lo, hi int) findings.Finding {
	detail, _ := json.Marshal(map[string]int{"start_line": lo, "end_line": hi})
	return finding(t, findings.CrapKey(file, "pkg", name), value, file, lo, string(detail))
}

// lines is "<class> <key>" per entry, plus " gates" and " accepted".
func lines(o *Outcome) []string {
	var out []string
	for _, e := range o.Entries {
		s := string(e.Class) + " " + string(e.Key)
		if e.Gates {
			s += " gates"
		}
		if e.Accepted != nil {
			s += " accepted"
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

func want(t *testing.T, o *Outcome, exit int, entries ...string) {
	t.Helper()
	slices.Sort(entries)
	if got := lines(o); !slices.Equal(got, entries) {
		t.Fatalf("entries %q\nwant    %q", got, entries)
	}
	if o.Exit != exit {
		t.Fatalf("exit %d, want %d (not judged %+v)", o.Exit, exit, o.NotJudged)
	}
}

func TestClassifyEachClassByKey(t *testing.T) {
	base := Side{Findings: []findings.Finding{
		crapAt(t, "a.go", "Same", 12, 1, 5), crapAt(t, "a.go", "Worse", 12, 10, 20),
		crapAt(t, "a.go", "Better", 30, 30, 40), crapAt(t, "a.go", "Gone", 15, 50, 60),
	}}
	head := Side{Findings: []findings.Finding{
		crapAt(t, "a.go", "Same", 12, 3, 7), crapAt(t, "a.go", "Worse", 31, 12, 22),
		crapAt(t, "a.go", "Better", 14, 32, 40), crapAt(t, "a.go", "Fresh", 11, 70, 80),
	}}
	o := Classify(Input{Base: base, Head: head})
	want(t, o, report.ExitGate,
		"unchanged crap:a.go#pkg/Same", "worsened crap:a.go#pkg/Worse", "improved crap:a.go#pkg/Better",
		"fixed crap:a.go#pkg/Gone", "new crap:a.go#pkg/Fresh gates")
	if o.Regressions != 1 || o.Count(findings.Worsened) != 1 {
		t.Fatalf("regressions %d, worsened %d", o.Regressions, o.Count(findings.Worsened))
	}
	// Report order: new, worsened, fixed, improved, unchanged.
	var order []findings.Status
	for _, e := range o.Entries {
		order = append(order, e.Class)
	}
	if !slices.Equal(order, []findings.Status{findings.New, findings.Worsened, findings.Fixed, findings.Improved, findings.Unchanged}) {
		t.Fatalf("order %v", order)
	}
	if w := o.Entries[1]; *w.Before != 12 || *w.After != 31 {
		t.Fatalf("worsened values %v → %v", *w.Before, *w.After)
	}
	if got := o.Totals[0]; got.Name != "crap" || *got.Before != 4 || *got.After != 4 || got.Label != "CRAP ≥ 10 functions" {
		t.Fatalf("crap total %+v", got)
	}

	o = Classify(Input{Base: base, Head: head, Rules: config.FindingsGate{Worsened: "fail"}})
	want(t, o, report.ExitGate,
		"unchanged crap:a.go#pkg/Same", "worsened crap:a.go#pkg/Worse gates", "improved crap:a.go#pkg/Better",
		"fixed crap:a.go#pkg/Gone", "new crap:a.go#pkg/Fresh gates")
}

func TestClassifyRenamesAndMoves(t *testing.T) {
	dupDetail := `{"a":{"file":"old/x.go","start_line":1,"end_line":9},"b":{"file":"y.go","start_line":1,"end_line":9}}`
	base := Side{Findings: []findings.Finding{
		crapAt(t, "old/x.go", "Parse", 20, 1, 9),
		finding(t, findings.PairKey(findings.Dup, "old/x.go#pkg/Parse", "y.go#pkg/Load"), 0.9, "old/x.go", 1, dupDetail),
		crapAt(t, "old/x.gox", "Keep", 20, 1, 9), // a longer path that only starts like the renamed one
		crapAt(t, "m.go", "Moved", 20, 1, 9),
		crapAt(t, "p.go", "Twin", 20, 1, 9), crapAt(t, "q.go", "Twin", 20, 1, 9),
	}}
	head := Side{Findings: []findings.Finding{
		crapAt(t, "new/x.go", "Parse", 20, 1, 9),
		finding(t, findings.PairKey(findings.Dup, "new/x.go#pkg/Parse", "y.go#pkg/Load"), 0.9, "new/x.go", 1, ""),
		crapAt(t, "old/x.gox", "Keep", 20, 1, 9),
		crapAt(t, "n.go", "Moved", 20, 1, 9),
		crapAt(t, "r.go", "Twin", 20, 1, 9), // two base candidates: not a move
	}}
	changes := &change.Changes{Files: map[string]*change.File{"new/x.go": {Path: "new/x.go", OldPath: "old/x.go"}},
		Deleted: map[string]bool{}, Renames: map[string]string{"old/x.go": "new/x.go"}}
	o := Classify(Input{Base: base, Head: head, Changes: changes})
	want(t, o, report.ExitGate,
		"unchanged crap:new/x.go#pkg/Parse", "unchanged dup:new/x.go#pkg/Parse|y.go#pkg/Load",
		"unchanged crap:old/x.gox#pkg/Keep", "unchanged crap:n.go#pkg/Moved",
		"new crap:r.go#pkg/Twin gates", "fixed crap:p.go#pkg/Twin", "fixed crap:q.go#pkg/Twin")
	from := map[findings.Key]findings.Key{}
	for _, e := range o.Entries {
		from[e.Key] = e.From
	}
	if from["crap:new/x.go#pkg/Parse"] != "crap:old/x.go#pkg/Parse" || from["crap:n.go#pkg/Moved"] != "crap:m.go#pkg/Moved" ||
		from["crap:old/x.gox#pkg/Keep"] != "" {
		t.Fatalf("from %v", from)
	}
}

func TestRekeyReplacesWholePathsOnly(t *testing.T) {
	r := map[string]string{"a.go": "b.go", "tests/t.py": "tests/u.py"}
	for in, out := range map[findings.Key]findings.Key{
		"crap:a.go#p/F":                 "crap:b.go#p/F",
		"dup:a.go#p/F|c.go#p/G":         "dup:b.go#p/F|c.go#p/G",
		"dup:c.go#p/G|xa.go#p/F":        "dup:c.go#p/G|xa.go#p/F",
		"shadowed:tests/t.py::test_x":   "shadowed:tests/u.py::test_x",
		"survivor:a.go#p/F#cmp:<→<=#0":  "survivor:b.go#p/F#cmp:<→<=#0",
		"crap:a.gox#p/F":                "crap:a.gox#p/F",
		"zero-kill:tests/t.pyc::test_x": "zero-kill:tests/t.pyc::test_x",
		"react:a.go#Unit#props":         "react:b.go#Unit#props",
		"same-path:other":               "same-path:other",
	} {
		if got := Rekey(in, r); got != out {
			t.Errorf("Rekey(%s) = %s, want %s", in, got, out)
		}
	}
}

func TestClassifyTestsAndMutationScores(t *testing.T) {
	ref := findings.Ref("a.go", "pkg", "F")
	base := Side{
		Findings: []findings.Finding{finding(t, findings.MutantKey(findings.Survivor, "a.go", "pkg", "F", "cmp", "<", "<=", 0), 0, "a.go", 3, "")},
		Tests:    map[string]bool{"pkg.TestOld": true},
		Scores:   map[string]Score{ref: {Killed: 9, Total: 10}, findings.Ref("a.go", "pkg", "G"): {Killed: 1, Total: 4}},
	}
	head := Side{
		Findings: []findings.Finding{
			finding(t, findings.MutantKey(findings.Survivor, "a.go", "pkg", "F", "cmp", "<", "<=", 0), 0, "a.go", 3, ""),
			finding(t, findings.TestKey(findings.Shadowed, "pkg.TestOld"), 0, "a_test.go", 5, ""),
			finding(t, findings.TestKey(findings.Shadowed, "pkg.TestNew"), 0, "a_test.go", 9, ""),
			finding(t, findings.TestKey(findings.ZeroKill, "pkg.TestNew2"), 0, "a_test.go", 12, ""),
		},
		Tests:  map[string]bool{"pkg.TestOld": true, "pkg.TestNew": true, "pkg.TestNew2": true},
		Scores: map[string]Score{ref: {Killed: 6, Total: 10}, findings.Ref("a.go", "pkg", "G"): {Killed: 3, Total: 4}},
	}
	o := Classify(Input{Base: base, Head: head})
	want(t, o, report.ExitGate,
		"unchanged survivor:a.go#pkg/F#cmp:<→<=#0",
		"worsened shadowed:pkg.TestOld", // existed on the base: shadowed by a new test
		"new shadowed:pkg.TestNew gates", "new zero-kill:pkg.TestNew2 gates",
		"worsened survivor:a.go#pkg/F", "improved survivor:a.go#pkg/G")
	for _, e := range o.Entries {
		if e.Key == "survivor:a.go#pkg/F" && (e.Note != "mutation score 90.0% → 60.0% (9/10 → 6/10 killed)" || *e.After != 60) {
			t.Fatalf("score entry %+v", e)
		}
	}
	var score *Total
	for i := range o.Totals {
		if o.Totals[i].Name == store.TotalMutationScore {
			score = &o.Totals[i]
		}
	}
	if score == nil || *score.Before != 10.0/14*100 || *score.After != 9.0/14*100 {
		t.Fatalf("score total %+v", score)
	}
}

func TestClassifySurvivorsOfAFunctionTheBaseNeverMutated(t *testing.T) {
	survivor := func(file, fn string, line, n int) findings.Finding {
		return finding(t, findings.MutantKey(findings.Survivor, file, "pkg", fn, "logical", "||", "&&", n), 0, file, line, "")
	}
	// G was never mutation-tested on the base (no mutant of it); F and H
	// (H in a file the change renames) were.
	base := Side{Scores: map[string]Score{findings.Ref("a.go", "pkg", "F"): {Killed: 4, Total: 4},
		findings.Ref("old.go", "pkg", "H"): {Killed: 2, Total: 2}}}
	head := Side{
		Findings: []findings.Finding{
			survivor("a.go", "G", 3, 0),   // on the line the change modified
			survivor("a.go", "G", 8, 1),   // on a line it did not touch
			survivor("a.go", "F", 20, 0),  // a function the base judged: new wherever it is
			survivor("new.go", "H", 5, 0), // judged on the base under its old path
		},
		Scores: map[string]Score{findings.Ref("a.go", "pkg", "G"): {Killed: 1, Total: 3}, findings.Ref("a.go", "pkg", "F"): {Killed: 3, Total: 4},
			findings.Ref("new.go", "pkg", "H"): {Killed: 1, Total: 2}, findings.Ref("a.go", "pkg", "G2"): {Killed: 1, Total: 1}},
	}
	changes := &change.Changes{Files: map[string]*change.File{
		"a.go":   {Path: "a.go", OldPath: "a.go", Hunks: []change.Hunk{{OldStart: 3, OldLines: 1, NewStart: 3, NewLines: 1}}},
		"new.go": {Path: "new.go", OldPath: "old.go"},
	}, Deleted: map[string]bool{}, Renames: map[string]string{"old.go": "new.go"}}
	o := Classify(Input{Base: base, Head: head, Changes: changes})
	want(t, o, report.ExitGate,
		"new survivor:a.go#pkg/G#logical:||→&&#0 gates",
		"newly-judged survivor:a.go#pkg/G#logical:||→&&#1",
		"new survivor:a.go#pkg/F#logical:||→&&#0 gates",
		"new survivor:new.go#pkg/H#logical:||→&&#0 gates") // no score entry: every base mutant of F and H was killed
	notes := map[findings.Key]string{}
	for _, e := range o.Entries {
		notes[e.Key] = e.Note
	}
	if n := notes["survivor:a.go#pkg/G#logical:||→&&#1"]; n != "not mutation-tested on the base" {
		t.Fatalf("newly judged note %q", n)
	}
	if n := notes["survivor:a.go#pkg/G#logical:||→&&#0"]; n != "not mutation-tested on the base; on a changed line" {
		t.Fatalf("new note %q", n)
	}
	if n := notes["survivor:a.go#pkg/F#logical:||→&&#0"]; n != "" {
		t.Fatalf("a judged function's survivor has a note %q", n)
	}
	if o.Count(findings.NewlyJudged) != 1 || o.Count(findings.New) != 3 || o.Regressions != 3 {
		t.Fatalf("counts: newly judged %d new %d regressions %d", o.Count(findings.NewlyJudged), o.Count(findings.New), o.Regressions)
	}
	if o.Entries[3].Class != findings.NewlyJudged { // after the new ones, before worsened
		t.Fatalf("order: %q", lines(o))
	}

	// Only the untouched line's survivor: it never fails, not even with
	// gates.findings.worsened=fail.
	head.Findings = head.Findings[1:2]
	o = Classify(Input{Base: base, Head: head, Changes: changes, Rules: config.FindingsGate{Worsened: "fail"}})
	want(t, o, report.ExitOK, "newly-judged survivor:a.go#pkg/G#logical:||→&&#1")
	if o.Regressions != 0 || o.Entries[0].Gates {
		t.Fatalf("newly judged gates: %+v", o.Entries[0])
	}

	// Once the base judged G (a later diff), the same survivor is unchanged.
	base = Side{Findings: head.Findings, Scores: head.Scores}
	o = Classify(Input{Base: base, Head: head, Changes: changes})
	want(t, o, report.ExitOK, "unchanged survivor:a.go#pkg/G#logical:||→&&#1")
}

func TestClassifyDecisions(t *testing.T) {
	expires := "2026-01-31"
	set := decisions.New([]store.Decision{
		{Key: "crap:a.go#pkg/New", Verdict: store.Accept, Who: "ann", Why: "table"},
		{Key: "crap:old.go#pkg/Moved", Verdict: store.Accept, Who: "bob", Why: "parser"},
		{Key: "crap:a.go#pkg/Expired", Verdict: store.Accept, Who: "cy", Why: "later", Expires: &expires},
	}, time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	base := Side{Findings: []findings.Finding{crapAt(t, "old.go", "Moved", 12, 1, 9)}}
	head := Side{Findings: []findings.Finding{
		crapAt(t, "a.go", "New", 40, 1, 9), crapAt(t, "a.go", "Expired", 40, 10, 19), crapAt(t, "new.go", "Moved", 30, 1, 9),
	}}
	changes := &change.Changes{Files: map[string]*change.File{}, Deleted: map[string]bool{}, Renames: map[string]string{"old.go": "new.go"}}
	o := Classify(Input{Base: base, Head: head, Changes: changes, Decisions: set, Rules: config.FindingsGate{Worsened: "fail"}})
	want(t, o, report.ExitGate,
		"new crap:a.go#pkg/New accepted", "new crap:a.go#pkg/Expired gates",
		"worsened crap:new.go#pkg/Moved accepted") // accepted under its old-path key
	if o.Count(findings.Accepted) != 2 || o.Count(findings.New) != 1 || o.Regressions != 1 {
		t.Fatalf("counts: accepted %d new %d regressions %d", o.Count(findings.Accepted), o.Count(findings.New), o.Regressions)
	}
}

func gapsOf(t *testing.T, o *Outcome) SectionState {
	t.Helper()
	for _, s := range o.NotJudged {
		if s.Section == "gaps" {
			return s
		}
	}
	t.Fatalf("gaps is judged: %+v", o.NotJudged)
	return SectionState{}
}

func TestClassifySectionsNotJudged(t *testing.T) {
	missingMutants := report.Missing(findings.Refine, "gaps", report.Call{}, store.Mutants)
	survivor := func(file string, line int) findings.Finding {
		return finding(t, findings.MutantKey(findings.Survivor, file, "pkg", "F", "cmp", "<", "<=", 0), 0, file, line, "")
	}
	changes := &change.Changes{Files: map[string]*change.File{"a.go": {Path: "a.go", OldPath: "a.go", Hunks: []change.Hunk{{OldStart: 2, OldLines: 1, NewStart: 2, NewLines: 3}}}},
		Deleted: map[string]bool{}, Renames: map[string]string{}}

	// The base lacks mutants: head survivors in changed lines are new, the
	// rest is not judged (exit 4 when nothing regressed).
	base := Side{NotJudged: []report.NotJudged{missingMutants}}
	head := Side{Findings: []findings.Finding{survivor("a.go", 3), survivor("b.go", 3)}}
	o := Classify(Input{Base: base, Head: head, Changes: changes})
	want(t, o, report.ExitGate, "new survivor:a.go#pkg/F#cmp:<→<=#0 gates")
	if nj := gapsOf(t, o); nj.Section != "gaps" || nj.Side != "base" || !nj.Blocks || !strings.HasPrefix(nj.Reason, "missing mutants: run coderefinery measure --project DIR --suite NAME --mutants -- <command>") {
		t.Fatalf("gaps not judged %+v", nj)
	}
	o = Classify(Input{Base: base, Head: Side{Findings: []findings.Finding{survivor("b.go", 3)}}, Changes: changes})
	want(t, o, report.ExitNotJudged)

	// The head lacks them: not judged, nothing classified there, exit 4.
	o = Classify(Input{Base: Side{Findings: []findings.Finding{survivor("a.go", 3)}}, Head: Side{NotJudged: []report.NotJudged{missingMutants}}})
	want(t, o, report.ExitNotJudged)
	if nj := gapsOf(t, o); nj.Side != "head" || !nj.Blocks {
		t.Fatalf("gaps not judged %+v", nj)
	}

	// Neither side: reported, blocking only when gates.require names it.
	both := Side{NotJudged: []report.NotJudged{missingMutants}}
	if o = Classify(Input{Base: both, Head: both}); o.Exit != report.ExitOK || gapsOf(t, o).Side != "both" || gapsOf(t, o).Blocks {
		t.Fatalf("both sides: exit %d %+v", o.Exit, gapsOf(t, o))
	}
	if o = Classify(Input{Base: both, Head: both, Require: []string{"mutants"}}); o.Exit != report.ExitNotJudged {
		t.Fatalf("gates.require mutants: exit %d", o.Exit)
	}
}

func TestInChangedCodeUsesSpansAndPairSides(t *testing.T) {
	changes := &change.Changes{Files: map[string]*change.File{
		"a.go": {Path: "a.go", Hunks: []change.Hunk{{OldStart: 10, OldLines: 1, NewStart: 10, NewLines: 1}}},
		"n.go": {Path: "n.go", Whole: true},
	}}
	for _, c := range []struct {
		f    findings.Finding
		want bool
	}{
		{crapAt(t, "a.go", "Body", 20, 5, 15), true}, // the body changed, not the first line
		{crapAt(t, "a.go", "Above", 20, 1, 9), false},
		{crapAt(t, "n.go", "Added", 20, 1, 9), true},
		{crapAt(t, "z.go", "Untouched", 20, 1, 9), false},
		{finding(t, findings.PairKey(findings.Dup, "z.go#p/A", "a.go#p/B"), 0.9, "z.go", 1,
			`{"a":{"file":"z.go","start_line":1,"end_line":5},"b":{"file":"a.go","start_line":8,"end_line":12}}`), true},
		{finding(t, findings.TestKey(findings.ZeroKill, "p.TestX"), 0, "n.go", 0, ""), true},
	} {
		if got := inChangedCode(c.f, changes); got != c.want {
			t.Errorf("%s: %v, want %v", c.f.Key, got, c.want)
		}
	}
}

// A lost guard (a site the baseline killed that no test runs now) is new
// and fails like a new survivor, named with the tests that killed it on the
// base; it is judged against the baseline's kills, so a baseline that was
// never refined does not make it newly judged. Deferred when another suite
// guards it, accepted by a decision, unchanged when the base has it too.
func TestClassifyLostGuards(t *testing.T) {
	key := findings.MutantKey(findings.LostGuard, "a.go", "pkg", "Add", "arithmetic", "+", "-", 0)
	lost := finding(t, key, 0, "a.go", 4, `{"killed_by":["pkg::TestAdd"],"covered_by":[],"hint":"assert the computed value, not only that it ran"}`)
	uncovered := finding(t, findings.MutantKey(findings.Uncovered, "a.go", "pkg", "Old", "arithmetic", "+", "-", 0), 0, "a.go", 9, "")
	head := Side{Findings: []findings.Finding{lost, uncovered}}
	lostGuards := func(o *Outcome) string {
		for _, tot := range o.Totals {
			if tot.Name == string(findings.LostGuard) {
				return report.Opt(tot.Before, 0) + " → " + report.Opt(tot.After, 0) + " " + tot.Label
			}
		}
		return "absent"
	}

	o := Classify(Input{Base: Side{}, Head: head})
	want(t, o, report.ExitGate, "new "+string(key)+" gates") // the uncovered mutant is advice: no entry
	if e := o.Entries[0]; e.Note != "killed on the base by pkg::TestAdd; no test runs this line now" || e.File != "a.go" || e.Line != 4 {
		t.Fatalf("lost guard entry %+v", e)
	}
	if got := lostGuards(o); got != "0 → 1 lost guards (killed on the base, no test runs them now)" {
		t.Fatalf("totals line %q", got)
	}

	neverRefined := Side{NotJudged: []report.NotJudged{{Section: "gaps", Reason: "the baseline snapshot was never refined"}}}
	o = Classify(Input{Base: neverRefined, Head: head, Lenient: true})
	want(t, o, report.ExitGate, "new "+string(key)+" gates")

	var asked []findings.Kind
	o = Classify(Input{Base: Side{}, Head: head, Defer: func(e Entry) string {
		asked = append(asked, e.Kind)
		return "covered by svc unit in the baseline"
	}})
	want(t, o, report.ExitOK, "deferred "+string(key))
	if e := o.Entries[0]; e.Gates || e.Note != "covered by svc unit in the baseline" || !slices.Equal(asked, []findings.Kind{findings.LostGuard}) {
		t.Fatalf("deferred entry %+v, asked about %q", e, asked)
	}

	set := decisions.New([]store.Decision{{Key: key, Verdict: store.Accept, Who: "ann", Why: "the test moved to the e2e suite"}},
		time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	o = Classify(Input{Base: Side{}, Head: head, Decisions: set})
	want(t, o, report.ExitOK, "new "+string(key)+" accepted")

	o = Classify(Input{Base: head, Head: head})
	want(t, o, report.ExitOK, "unchanged "+string(key))
}

// What passing tests logged ratchets by signature (design-cli §2.4): a
// signature new against the base gates when new and its kind's rule both
// fail (errors and swallowed failures by default; warnings warn), one the
// base logged never does, whatever its count, and a decision accepts one.
func TestClassifyLoggedSignaturesByKind(t *testing.T) {
	logged := func(kind findings.Kind, sig string) findings.Finding {
		return finding(t, findings.LoggedKey(kind, ".", sig), 0, "", 0, `{"count": 1}`)
	}
	base := Side{Findings: []findings.Finding{logged(findings.LoggedError, "db down"), logged(findings.LoggedWarning, "old api")}}
	head := Side{Findings: []findings.Finding{logged(findings.LoggedError, "db down"), logged(findings.LoggedError, "cannot reserve <n>"),
		logged(findings.Swallowed, "panic: boom"), logged(findings.LoggedWarning, "slow <n>")}}
	o := Classify(Input{Base: base, Head: head})
	want(t, o, report.ExitGate,
		"unchanged logged-error:.#db down", "new logged-error:.#cannot reserve <n> gates", "new swallowed:.#panic: boom gates",
		"new logged-warning:.#slow <n>", "fixed logged-warning:.#old api")
	var totals []string
	for _, tl := range o.Totals {
		if tl.Name == "logged-error" || tl.Name == "logged-warning" || tl.Name == "swallowed" {
			totals = append(totals, tl.Name+" "+tl.Label)
		}
	}
	if !slices.Equal(totals, []string{"logged-error errors logged in passing tests (signatures)",
		"swallowed failures swallowed in passing tests (signatures)", "logged-warning warnings logged in passing tests (signatures)"}) {
		t.Errorf("totals: %q", totals)
	}

	warnAll := Classify(Input{Base: base, Head: head, Rules: config.FindingsGate{LoggedError: config.Warn, Swallowed: config.Warn}})
	want(t, warnAll, report.ExitOK,
		"unchanged logged-error:.#db down", "new logged-error:.#cannot reserve <n>", "new swallowed:.#panic: boom",
		"new logged-warning:.#slow <n>", "fixed logged-warning:.#old api")
	failWarnings := Classify(Input{Base: base, Head: head, Rules: config.FindingsGate{LoggedError: config.Warn, Swallowed: config.Warn,
		LoggedWarning: config.Fail}})
	if failWarnings.Exit != report.ExitGate || failWarnings.Regressions != 1 {
		t.Errorf("logged-warning: fail gates the new warning alone: exit %d, %d regressions", failWarnings.Exit, failWarnings.Regressions)
	}
	newWarns := Classify(Input{Base: base, Head: head, Rules: config.FindingsGate{New: config.Warn}})
	if newWarns.Exit != report.ExitOK {
		t.Errorf("findings.new: warn lets every new signature pass: exit %d", newWarns.Exit)
	}

	set := decisions.New([]store.Decision{
		{Key: findings.LoggedKey(findings.LoggedError, ".", "cannot reserve <n>"), Verdict: store.Accept, Who: "ann", Why: "logged on purpose"},
		{Key: findings.LoggedKey(findings.Swallowed, ".", "panic: boom"), Verdict: store.Accept, Who: "ann", Why: "the test checks the recovery"},
	}, time.Now())
	accepted := Classify(Input{Base: base, Head: head, Decisions: set})
	want(t, accepted, report.ExitOK,
		"unchanged logged-error:.#db down", "new logged-error:.#cannot reserve <n> accepted", "new swallowed:.#panic: boom accepted",
		"new logged-warning:.#slow <n>", "fixed logged-warning:.#old api")
}

// A baseline whose results captured no logs (measured before log capture)
// judges no logs: its stored findings of the section are dropped, and the
// head's signatures are first-judged (Lenient): new only where the change
// wrote the line they name, newly judged elsewhere; the section never
// blocks.
func TestClassifyLoggedAgainstABaselineThatCapturedNone(t *testing.T) {
	runs := []store.Run{{Key: store.RunKey{Layer: store.Results, Producer: 1}, Module: store.Module{Dir: "."}, Suite: store.Suite{Name: "unit"},
		Status: store.RunOK}}
	base := Side{Findings: []findings.Finding{finding(t, findings.LoggedKey(findings.LoggedError, ".", "stale"), 0, "", 0, "")}}
	logsJudged(&base, runs)
	if len(base.Findings) != 0 || base.judged("logs") || !strings.Contains(base.reason("logs"), "measured before log capture: . unit") {
		t.Fatalf("base: findings %v, not judged %+v", base.Findings, base.NotJudged)
	}
	head := Side{Findings: []findings.Finding{
		finding(t, findings.LoggedKey(findings.LoggedError, ".", "on a changed line"), 0, "svc/a.go", 3, ""),
		finding(t, findings.LoggedKey(findings.LoggedError, ".", "elsewhere"), 0, "svc/b.go", 9, ""),
	}}
	changes := &change.Changes{Files: map[string]*change.File{"svc/a.go": {Path: "svc/a.go", Hunks: []change.Hunk{{NewStart: 1, NewLines: 5}}}},
		Deleted: map[string]bool{}, Renames: map[string]string{}}
	o := Classify(Input{Base: base, Head: head, Changes: changes, Lenient: true})
	want(t, o, report.ExitGate, "new logged-error:.#on a changed line gates", "newly-judged logged-error:.#elsewhere")
	for _, s := range o.NotJudged {
		if s.Section == "logs" && s.Blocks {
			t.Errorf("the logs section blocks: %+v", s)
		}
	}
}
