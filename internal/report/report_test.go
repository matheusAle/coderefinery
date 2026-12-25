package report

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

func finding(t *testing.T, key findings.Key, value, threshold float64, over bool, detail string) findings.Finding {
	t.Helper()
	f := findings.Finding{Key: key, File: "src/a.py", Line: 3, Value: value, Threshold: threshold, Over: over}
	if detail != "" {
		f.Detail = json.RawMessage(detail)
	}
	if err := f.Fill(); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestExitMapsGatesNotJudgedAndReportOnly(t *testing.T) {
	gate := finding(t, findings.CrapKey("src/a.py", "a", "f"), 12, 10, true, "")
	under := finding(t, findings.CrapKey("src/a.py", "a", "g"), 4, 10, false, "")
	advice := finding(t, findings.AdviceKey(findings.Arm, "src/a.py#a/f#1"), 0, 0, true, "")
	accepted := gate
	accepted.Status = findings.Accepted
	noMutants := Missing(findings.Refine, "kills", Call{}, store.Mutants)
	cases := []struct {
		name       string
		fs         []findings.Finding
		nj         []NotJudged
		require    []string
		reportOnly bool
		want       int
	}{
		{"clean", []findings.Finding{under, advice}, nil, nil, false, ExitOK},
		{"gate over threshold", []findings.Finding{under, gate}, nil, nil, false, ExitGate},
		{"accepted never gates", []findings.Finding{accepted}, nil, nil, false, ExitOK},
		{"not judged without require", nil, []NotJudged{noMutants}, nil, false, ExitOK},
		{"not judged on a required layer", nil, []NotJudged{noMutants}, []string{"coverage", "mutants"}, false, ExitNotJudged},
		{"not judged on another layer", nil, []NotJudged{noMutants}, []string{"coverage"}, false, ExitOK},
		{"gate wins over not judged", []findings.Finding{gate}, []NotJudged{noMutants}, []string{"mutants"}, false, ExitGate},
		{"report only", []findings.Finding{gate}, []NotJudged{noMutants}, []string{"mutants"}, true, ExitOK},
	}
	for _, c := range cases {
		if got := Exit(c.fs, c.nj, c.require, c.reportOnly); got != c.want {
			t.Errorf("%s: Exit = %d, want %d", c.name, got, c.want)
		}
	}
}

func TestNotJudgedReasonsNameTheLayersAndTheDeepestMeasureCommand(t *testing.T) {
	cases := []struct {
		nj   NotJudged
		want NotJudged
	}{
		{Missing(findings.Refine, "kills", Call{}, store.Mutants),
			NotJudged{findings.Refine, "kills", []store.Layer{store.Mutants}, false, "missing mutants: run coderefinery measure --project DIR --suite NAME --mutants -- <command>"}},
		{Missing(findings.Refine, "gaps", Call{}, store.Mutants, store.Coverage, store.Mutants),
			NotJudged{findings.Refine, "gaps", []store.Layer{store.Coverage, store.Mutants}, false, "missing coverage+mutants: run coderefinery measure --project DIR --suite NAME --mutants -- <command>"}},
		{Missing(findings.Assay, "crap", Call{}, store.Coverage, store.Results),
			NotJudged{findings.Assay, "crap", []store.Layer{store.Results, store.Coverage}, false, "missing results+coverage: run coderefinery measure --project DIR --suite NAME -- <command>"}},
		{Missing(findings.Refine, "footprints", Call{}, store.Footprints),
			NotJudged{findings.Refine, "footprints", []store.Layer{store.Footprints}, false, "missing footprints: run coderefinery measure --project DIR --suite NAME --per-test -- <command>"}},
		{Missing(findings.Refine, "footprints", Call{}, store.Mutants, store.Footprints),
			NotJudged{findings.Refine, "footprints", []store.Layer{store.Footprints, store.Mutants}, false, "missing footprints+mutants: run coderefinery measure --project DIR --suite NAME --per-test --mutants -- <command>"}},
		{Missing(findings.Assay, "react", Call{}, store.Renders),
			NotJudged{findings.Assay, "react", []store.Layer{store.Renders}, false, "missing renders: run coderefinery measure --project DIR --suite NAME --renders -- <command>"}},
		{MissingWhy(findings.Assay, "crap", Call{}, map[store.Layer]string{store.Coverage: "python .: coverage.py 4.5.4 has no coverage json (5.0+ does): run py -m pip install -U coverage pytest-cov"}, store.Coverage),
			NotJudged{findings.Assay, "crap", []store.Layer{store.Coverage}, false,
				"missing coverage: python .: coverage.py 4.5.4 has no coverage json (5.0+ does): run py -m pip install -U coverage pytest-cov"}},
		{MissingWhy(findings.Refine, "footprints", Call{}, map[store.Layer]string{store.Footprints: "java .: per-test footprints need javac (level 0 data only)"}, store.Mutants, store.Footprints),
			NotJudged{findings.Refine, "footprints", []store.Layer{store.Footprints, store.Mutants}, false,
				"missing footprints+mutants: java .: per-test footprints need javac (level 0 data only); run coderefinery measure --project DIR --suite NAME --mutants -- <command>"}},
		{MissingWhy(findings.Refine, "footprints", Call{}, nil, store.Footprints),
			NotJudged{findings.Refine, "footprints", []store.Layer{store.Footprints}, false, "missing footprints: run coderefinery measure --project DIR --suite NAME --per-test -- <command>"}},
		{Stale(findings.Assay, "crap", "3 files changed since measure", Call{}, store.Coverage),
			NotJudged{findings.Assay, "crap", []store.Layer{store.Coverage}, true, "stale coverage (3 files changed since measure): run coderefinery measure --project DIR --suite NAME -- <command>"}},
	}
	for _, c := range cases {
		if !reflect.DeepEqual(c.nj, c.want) {
			t.Errorf("got %+v\nwant %+v", c.nj, c.want)
		}
		back := FromStore(c.nj.ToStore())
		if !reflect.DeepEqual(back, c.want) {
			t.Errorf("store round trip: got %+v, want %+v", back, c.want)
		}
	}
	if got := FromStore(store.NotJudged{Layer: findings.Refine, Section: "x", Reason: "hand written"}); !reflect.DeepEqual(got, NotJudged{findings.Refine, "x", []store.Layer{}, false, "hand written"}) {
		t.Errorf("foreign reason: %+v", got)
	}
	if got := Missing(findings.Refine, "kills", Call{}, store.Mutants).String(); got != "refine kills: missing mutants: run coderefinery measure --project DIR --suite NAME --mutants -- <command>" {
		t.Errorf("String = %q", got)
	}
}

func TestRequiredKeepsOnlySectionsMissingARequiredLayer(t *testing.T) {
	kills := Missing(findings.Refine, "kills", Call{}, store.Mutants)
	gaps := Missing(findings.Refine, "gaps", Call{}, store.Coverage, store.Mutants)
	fps := Missing(findings.Refine, "footprints", Call{}, store.Footprints)
	got := Required([]NotJudged{kills, gaps, fps}, []string{"coverage"})
	if !reflect.DeepEqual(got, []NotJudged{gaps}) {
		t.Fatalf("Required = %+v", got)
	}
	if got := Required([]NotJudged{kills, gaps, fps}, nil); got != nil {
		t.Fatalf("no require: %+v", got)
	}
}

func TestDocWritesTheEnvelopeDeterministically(t *testing.T) {
	low := finding(t, findings.CrapKey("src/a.py", "a", "low"), 11, 10, true, `{"cc":3}`)
	high := finding(t, findings.CrapKey("src/a.py", "a", "high"), 30, 10, true, "")
	created := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	doc := NewDoc("assay", SnapshotOf(store.Snapshot{ID: 7, Commit: "abc", Tree: "t1", Dirty: true, Tool: "v0.2.0", Created: created, Complete: true}))
	doc.Sections["crap"] = map[string]any{"functions": 2, "threshold": 10}
	doc.Findings = []findings.Finding{low, high}
	doc.NotJudged = []NotJudged{Missing(findings.Refine, "kills", Call{}, store.Mutants), Missing(findings.Assay, "react", Call{}, store.Renders)}
	var buf bytes.Buffer
	if err := doc.Write(&buf); err != nil {
		t.Fatal(err)
	}
	want := `{
  "schema": 1,
  "command": "assay",
  "snapshot": {
    "id": 7,
    "commit": "abc",
    "tree": "t1",
    "dirty": true,
    "tool": "v0.2.0",
    "created": "2026-11-08T12:00:00Z",
    "complete": true
  },
  "sections": {
    "crap": {
      "functions": 2,
      "threshold": 10
    }
  },
  "findings": [
    {
      "kind": "crap",
      "key": "crap:src/a.py#a/high",
      "short": "` + string(high.Short) + `",
      "layer": "assay",
      "severity": "gate",
      "file": "src/a.py",
      "line": 3,
      "value": 30,
      "threshold": 10,
      "over": true
    },
    {
      "kind": "crap",
      "key": "crap:src/a.py#a/low",
      "short": "` + string(low.Short) + `",
      "layer": "assay",
      "severity": "gate",
      "file": "src/a.py",
      "line": 3,
      "value": 11,
      "threshold": 10,
      "over": true,
      "detail": {
        "cc": 3
      }
    }
  ],
  "not_judged": [
    {
      "layer": "assay",
      "section": "react",
      "missing": [
        "renders"
      ],
      "stale": false,
      "reason": "missing renders: run coderefinery measure --project DIR --suite NAME --renders -- \u003ccommand\u003e"
    },
    {
      "layer": "refine",
      "section": "kills",
      "missing": [
        "mutants"
      ],
      "stale": false,
      "reason": "missing mutants: run coderefinery measure --project DIR --suite NAME --mutants -- \u003ccommand\u003e"
    }
  ]
}
`
	if buf.String() != want {
		t.Fatalf("doc:\n%s\nwant:\n%s", buf.String(), want)
	}
	if doc.Findings[0].Key != low.Key {
		t.Fatal("Write must not reorder the caller's findings")
	}
}

func TestEmptyDocHasEmptyListsAndNullSnapshot(t *testing.T) {
	var buf bytes.Buffer
	if err := (&Doc{Command: "refine"}).Write(&buf); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"schema": float64(1), "command": "refine", "snapshot": nil, "sections": map[string]any{},
		"findings": []any{}, "not_judged": []any{}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("empty doc = %v", got)
	}
}

func TestTableAlignsByRunesCapsWidthsAndLimitsRows(t *testing.T) {
	tb := NewTable("ID", "CRAP", "Function", "Location")
	tb.Columns[1].Right = true
	tb.Columns[2].Max = 12
	tb.Add("aaaa1111", Fixed(132, 1), "shop.reports/_grade_everything", Loc("src/shop/reports.py", 4))
	tb.Add("bbbb2222", Fixed(9.25, 1), "a→b", Loc("x.go", 0))
	tb.Add("cccc3333", NA, "line\nbreak")
	var buf bytes.Buffer
	tb.Write(&buf)
	want := "" +
		"ID         CRAP  Function      Location\n" +
		"aaaa1111  132.0  shop.…ything  src/shop/reports.py:4\n" +
		"bbbb2222    9.2  a→b           x.go\n" +
		"cccc3333    N/A  line break\n"
	if buf.String() != want {
		t.Fatalf("table:\n%q\nwant:\n%q", buf.String(), want)
	}
	tb.Top = 1
	buf.Reset()
	tb.Write(&buf)
	if lines := strings.Split(buf.String(), "\n"); len(lines) != 4 || lines[1] != "aaaa1111  132.0  shop.…ything  src/shop/reports.py:4" ||
		lines[2] != "… 2 more (--top 0 prints all)" {
		t.Fatalf("top 1:\n%s", buf.String())
	}
	buf.Reset()
	NewTable("A").Write(&buf)
	if buf.Len() != 0 {
		t.Fatalf("empty table printed %q", buf.String())
	}
}

// A row's notes print under it, indented to the second column, and leave
// with the row when Top cuts it.
func TestTableNotesPrintUnderTheirRow(t *testing.T) {
	tb := NewTable("ID", "Gap")
	tb.Add("aaaa1111", "survived: > -> >=")
	tb.Note("covered by: TestA", "hint: assert\tat the boundary")
	tb.Add("bb", "uncovered")
	tb.Add("cccc3333", "survived: + -> -")
	tb.Note("hint: assert the computed value")
	var buf bytes.Buffer
	tb.Write(&buf)
	want := "" +
		"ID        Gap\n" +
		"aaaa1111  survived: > -> >=\n" +
		"          covered by: TestA\n" +
		"          hint: assert at the boundary\n" +
		"bb        uncovered\n" +
		"cccc3333  survived: + -> -\n" +
		"          hint: assert the computed value\n"
	if buf.String() != want {
		t.Fatalf("table:\n%s\nwant:\n%s", buf.String(), want)
	}
	if got := [][]string{tb.NotesOf(0), tb.NotesOf(1), tb.NotesOf(2), tb.NotesOf(3)}; !reflect.DeepEqual(got,
		[][]string{{"covered by: TestA", "hint: assert\tat the boundary"}, nil, {"hint: assert the computed value"}, nil}) {
		t.Errorf("notes %q", got)
	}
	// smoke: the cut rows' notes are not printed
	tb.Top = 2
	buf.Reset()
	tb.Write(&buf)
	if strings.Contains(buf.String(), "computed") || !strings.HasSuffix(buf.String(), "bb        uncovered\n… 1 more (--top 0 prints all)\n") {
		t.Fatalf("top 2:\n%s", buf.String())
	}
}

func TestFormattersAndElide(t *testing.T) {
	one := 1.0 / 3
	cases := map[string]string{
		Fixed(32.2441, 2): "32.24", Fixed(one, 4): "0.3333", Opt(nil, 2): NA, Opt(&one, 1): "0.3",
		Pct(0.875): "87.5%", Pct(one * 0): "0.0%", Loc("a.go", 7): "a.go:7", Loc("", 7): "",
		Elide("abcdefghij", 5): "ab…ij", Elide("abc", 5): "abc", Elide("abcdef", 1): "…", Elide("abcdef", 0): "abcdef",
		ShortHash("0123456789abcdef"): "0123456789ab", ShortHash("abc"): "abc",
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestTextPrintsSectionsNotJudgedInlineAndTheRestAtTheEnd(t *testing.T) {
	crap := NewTable("ID", "CRAP")
	crap.Columns[1].Right = true
	crap.Add("aaaa1111", "30.0")
	txt := Text{
		Header: Header("assay", &Snapshot{ID: 3, Tree: "0123456789abcdef", Dirty: true}),
		Sections: []Section{
			{Name: "crap", Title: "CRAP", Summary: "1 of 4 functions at CRAP ≥ 10", Table: crap},
			{Name: "dry", Title: "Duplicates", Summary: "none at score ≥ 0.80"},
			{Name: "react", Title: "React", Summary: "2 units"},
		},
		NotJudged: []NotJudged{
			Missing(findings.Refine, "kills", Call{}, store.Mutants),
			Missing(findings.Assay, "react", Call{}, store.Renders),
			Missing(findings.Refine, "footprints", Call{}, store.Footprints),
		},
	}
	var buf bytes.Buffer
	txt.Write(&buf)
	want := `assay · snapshot 3 · tree 0123456789ab (dirty)

CRAP: 1 of 4 functions at CRAP ≥ 10
ID        CRAP
aaaa1111  30.0

Duplicates: none at score ≥ 0.80

React: 2 units
  not judged: missing renders: run coderefinery measure --project DIR --suite NAME --renders -- <command>

Not judged
  refine footprints: missing footprints: run coderefinery measure --project DIR --suite NAME --per-test -- <command>
  refine kills: missing mutants: run coderefinery measure --project DIR --suite NAME --mutants -- <command>
`
	if buf.String() != want {
		t.Fatalf("text:\n%s\nwant:\n%s", buf.String(), want)
	}
	txt.Quiet = true
	buf.Reset()
	txt.Write(&buf)
	quiet := `CRAP: 1 of 4 functions at CRAP ≥ 10
ID        CRAP
aaaa1111  30.0

React: 2 units
  not judged: missing renders: run coderefinery measure --project DIR --suite NAME --renders -- <command>

Not judged
  refine footprints: missing footprints: run coderefinery measure --project DIR --suite NAME --per-test -- <command>
  refine kills: missing mutants: run coderefinery measure --project DIR --suite NAME --mutants -- <command>
`
	if buf.String() != quiet {
		t.Fatalf("quiet:\n%s\nwant:\n%s", buf.String(), quiet)
	}
	if got := Header("refine", nil); got != "refine · no snapshot" {
		t.Fatalf("no snapshot header %q", got)
	}
}

// TestSmokeAssayShapedReport renders a whole command the way assay does:
// findings sorted worst first into a table, a JSON document of the same
// data and the exit code, and checks the three agree.
func TestSmokeAssayShapedReport(t *testing.T) {
	fs := []findings.Finding{
		finding(t, findings.CrapKey("src/b.py", "b", "ok"), 3, 10, false, ""),
		finding(t, findings.CrapKey("src/a.py", "a", "bad"), 42, 10, true, ""),
		finding(t, findings.PairKey(findings.Dup, "src/a.py#a/x", "src/b.py#b/y"), 0.91, 0.8, true, ""),
	}
	findings.Sort(fs)
	tb := NewTable("ID", "Value", "Key")
	tb.Columns[1].Right = true
	for _, f := range fs {
		if f.Over {
			tb.Add(string(f.Short), Fixed(f.Value, 2), string(f.Key))
		}
	}
	var text bytes.Buffer
	Text{Header: "assay · no snapshot", Sections: []Section{{Name: "crap", Title: "Findings", Table: tb}}}.Write(&text)
	lines := strings.Split(strings.TrimSpace(text.String()), "\n")
	if len(lines) != 6 || lines[2] != "Findings" || !strings.HasSuffix(lines[4], "  42.00  crap:src/a.py#a/bad") ||
		!strings.HasSuffix(lines[5], "   0.91  dup:src/a.py#a/x|src/b.py#b/y") {
		t.Fatalf("text:\n%s", text.String())
	}
	doc := NewDoc("assay", nil)
	doc.Findings = fs
	var js bytes.Buffer
	if err := doc.Write(&js); err != nil {
		t.Fatal(err)
	}
	var back Doc
	if err := json.Unmarshal(js.Bytes(), &back); err != nil {
		t.Fatal(err)
	}
	if len(back.Findings) != 3 || back.Findings[0].Key != fs[0].Key || back.Findings[0].Short != fs[0].Short || back.Snapshot != nil {
		t.Fatalf("json findings: %+v", back.Findings)
	}
	if code := Exit(back.Findings, back.NotJudged, nil, false); code != ExitGate {
		t.Fatalf("exit = %d", code)
	}
}

// The hint names the call that measures the layers: its (project, suite)
// when the snapshot holds one, else DIR and NAME; the command is the
// user's (commands are never stored).
func TestNotJudgedHintsNameTheCallsProjectAndSuite(t *testing.T) {
	web := Call{Project: "apps/web", Suite: "dom"}
	cases := []struct{ got, want string }{
		{Missing(findings.Refine, "kills", web, store.Mutants).String(),
			"refine kills: missing mutants: run coderefinery measure --project apps/web --suite dom --mutants -- <command>"},
		{Missing(findings.Assay, "crap", web, store.Coverage).Reason,
			"missing coverage: run coderefinery measure --project apps/web --suite dom -- <command>"},
		{MissingWhy(findings.Refine, "footprints", Call{Project: ".", Suite: "test"}, map[store.Layer]string{store.Footprints: "no javac"},
			store.Footprints, store.Mutants).Reason, "missing footprints+mutants: no javac; run coderefinery measure --project . --suite test --mutants -- <command>"},
		{Stale(findings.Assay, "crap", "1 file changed since measure", Call{}, store.Coverage).Reason,
			"stale coverage (1 file changed since measure): run coderefinery measure --project DIR --suite NAME -- <command>"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("got  %q\nwant %q", c.got, c.want)
		}
	}
	run := func(dir, suite string) store.Run {
		return store.Run{Module: store.Module{Dir: dir}, Suite: store.Suite{Name: suite}}
	}
	calls := []struct {
		runs []store.Run
		want Call
	}{
		{[]store.Run{run("apps/web", "dom"), run("apps/web", "dom")}, web},
		{[]store.Run{run("apps/web", "dom"), run("apps/web", "unit")}, Call{}},
		{nil, Call{}},
	}
	for _, c := range calls {
		if got := CallOf(c.runs); got != c.want {
			t.Errorf("CallOf(%v) = %+v, want %+v", c.runs, got, c.want)
		}
	}
	// smoke: a filled reason still parses back to its layers
	if back := FromStore(Missing(findings.Refine, "kills", web, store.Mutants).ToStore()); !reflect.DeepEqual(back.Missing, []store.Layer{store.Mutants}) {
		t.Errorf("round trip: %+v", back)
	}
}
