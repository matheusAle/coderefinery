package assay

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/model"
	"github.com/coderefinery-dev/coderefinery/internal/react"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

func fn(ns, name string, start, end int) model.Function {
	return model.Function{Namespace: ns, Name: name, StartLine: start, EndLine: end}
}

func TestSpanRefsNamesSpansByTheirFunctionWithoutLines(t *testing.T) {
	fns := []model.Function{fn("shop", "outer", 1, 20), fn("shop", "inner", 5, 9), fn("shop", "init", 30, 32), fn("shop", "init", 40, 42)}
	got := SpanRefs("a.py", fns, []Span{
		{1, 20},  // outer itself
		{5, 9},   // inner itself
		{11, 13}, // a lambda in outer
		{6, 7},   // a lambda in inner
		{15, 18}, // a second lambda in outer
		{1, 3},   // an arrow on outer's first line: nested, not outer
		{30, 32}, // the first init
		{40, 42}, // the second init: a nested span of itself, not the first's ref
		{50, 52}, // module level
		{50, 52}, // a duplicate span is named once
	})
	want := map[Span]string{
		{1, 20}: "a.py#shop/outer", {5, 9}: "a.py#shop/inner",
		{1, 3}: "a.py#shop/outer#1", {11, 13}: "a.py#shop/outer#2", {15, 18}: "a.py#shop/outer#3",
		{6, 7}:   "a.py#shop/inner#1",
		{30, 32}: "a.py#shop/init", {40, 42}: "a.py#shop/init#1",
		{50, 52}: "a.py#/<top>#1",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("refs:\n got %v\nwant %v", got, want)
	}
	// the same spans in another order name alike
	again := SpanRefs("a.py", fns, []Span{{50, 52}, {40, 42}, {30, 32}, {15, 18}, {6, 7}, {11, 13}, {1, 3}, {5, 9}, {1, 20}})
	if !reflect.DeepEqual(again, want) {
		t.Fatalf("order changed the refs: %v", again)
	}
}

func TestRowsOfReplacesReactUnitsByTheirEntriesWhenSplit(t *testing.T) {
	fns := []model.Function{fn("Cart", "Cart", 10, 40), fn("Cart", "helper", 12, 14), fn("Cart", "format", 50, 55)}
	entries := []react.Entry{
		{Name: "Cart", Namespace: "Cart", Kind: react.KindComponent, StartLine: 10, EndLine: 40, Complexity: 2},
		{Name: "Cart#useEffect#1", Namespace: "Cart", Kind: react.KindCallback, StartLine: 20, EndLine: 25, Complexity: 3},
	}
	names := func(rows []crapRow) []string {
		var out []string
		for _, r := range rows {
			out = append(out, r.fn.Name+"/"+r.kind)
		}
		return out
	}
	if got, want := names(rowsOf(fns, entries, true)), []string{"Cart/component", "Cart#useEffect#1/callback", "format/"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("split rows = %v, want %v", got, want)
	}
	if got, want := names(rowsOf(fns, entries, false)), []string{"Cart/", "helper/", "format/"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("unsplit rows = %v, want %v", got, want)
	}
	split := rowsOf(fns, entries, true)
	if f := split[1].fn; f.Complexity != 3 || f.Language != "typescript" || f.StartLine != 20 || f.EndLine != 25 {
		t.Fatalf("callback row = %+v", f)
	}
}

func TestScopeAndRequired(t *testing.T) {
	if got, err := scope(nil); err != nil || !reflect.DeepEqual(got, Sections) {
		t.Fatalf("scope(nil) = %v, %v", got, err)
	}
	if got, err := scope([]string{"react", "crap"}); err != nil || !reflect.DeepEqual(got, []string{"crap", "react"}) {
		t.Fatalf("scope keeps report order: %v, %v", got, err)
	}
	var ue *UsageError
	if _, err := scope([]string{"crap", "gaps"}); !errors.As(err, &ue) || ue.Msg != `--only: unknown section "gaps" (one of crap,dry,jsx,react)` {
		t.Fatalf("unknown section: %v", err)
	}
	nj := []report.NotJudged{report.Missing(findings.Assay, SectionCrap, report.Call{}, store.Results, store.Coverage)}
	cfg := config.Default()
	cfg.Gates.Require = []string{"mutants"}
	if got := required(Options{Config: cfg}, nj); !reflect.DeepEqual(got, []string{"mutants"}) {
		t.Fatalf("plain run requires gates.require only: %v", got)
	}
	if got := required(Options{Config: cfg, Only: []string{"crap"}}, nj); !reflect.DeepEqual(got, []string{"mutants", "results", "coverage"}) {
		t.Fatalf("--only crap requires its layers: %v", got)
	}
}

// project is a scratch Go module with one complex and two copied functions.
func project(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	testutil.WriteFile(t, filepath.Join(root, "go.mod"), "module example.com/p\n\ngo 1.22\n")
	body := func(name string) string {
		return "func " + name + "(xs []int) int {\n\tt := 0\n\tfor _, x := range xs {\n\t\tif x > 0 {\n\t\t\tt += x\n\t\t}\n\t}\n\treturn t\n}\n\n"
	}
	testutil.WriteFile(t, filepath.Join(root, "p.go"), "package p\n\n"+body("Sum")+body("Total")+
		"func Grade(n int) string {\n\tswitch {\n\tcase n > 90:\n\t\treturn \"a\"\n\tcase n > 80:\n\t\treturn \"b\"\n\tcase n > 70:\n\t\treturn \"c\"\n\t}\n\treturn \"f\"\n}\n")
	return root
}

func run(t *testing.T, root string, opts Options) *Result {
	t.Helper()
	opts.Root = root
	if opts.Config.Thresholds.Crap == 0 {
		opts.Config = config.Default()
	}
	opts.Now = func() time.Time { return time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC) }
	res, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func keys(fs []findings.Finding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, string(f.Key))
	}
	return out
}

func TestRunWithoutAStoreJudgesComplexityAndStoresTheFindings(t *testing.T) {
	root := project(t)
	cfg := config.Default()
	cfg.Thresholds.Crap = 4
	res := run(t, root, Options{Config: cfg})
	want := []string{ // worst first: CC 4 before a score of 1
		"crap:p.go#example.com/p/Grade",
		"dup:p.go#example.com/p/Sum|p.go#example.com/p/Total",
	}
	if got := keys(res.Findings); !reflect.DeepEqual(got, want) {
		t.Fatalf("findings = %v, want %v", got, want)
	}
	var d CrapDetail
	if err := json.Unmarshal(res.Findings[0].Detail, &d); err != nil {
		t.Fatal(err)
	}
	if d != (CrapDetail{NS: "example.com/p", Name: "Grade", CC: 4, Language: "go", StartLine: 23, EndLine: 33}) {
		t.Fatalf("crap detail = %+v", d)
	}
	if f := res.Findings[0]; f.Value != 4 || f.Threshold != 4 || !f.Over || f.Short != findings.Key(want[0]).Short() {
		t.Fatalf("crap finding = %+v", f)
	}
	if !reflect.DeepEqual(res.Crap, CrapSummary{Functions: 3, Over: 1, Threshold: 4, Split: true}) {
		t.Fatalf("crap summary = %+v", res.Crap)
	}
	if len(res.NotJudged) != 1 || res.NotJudged[0].Reason != "missing results+coverage: run coderefinery measure --project DIR --suite NAME -- <command>" {
		t.Fatalf("not judged = %+v", res.NotJudged)
	}
	if res.Exit != report.ExitGate {
		t.Fatalf("exit = %d, want 3", res.Exit)
	}

	s, err := store.Open(context.Background(), root, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	stored, err := s.Findings(context.Background(), res.Snapshot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := keys(stored); !reflect.DeepEqual(got, want) {
		t.Fatalf("stored = %v", got)
	}
	nj, _ := s.NotJudged(context.Background(), res.Snapshot.ID)
	if len(nj) != 1 || nj[0].Section != "crap" || nj[0].Layer != findings.Assay {
		t.Fatalf("stored not judged = %+v", nj)
	}
}

func TestRunOnlyKeepsTheOtherSectionsFindingsAndExitsFourForANamedSection(t *testing.T) {
	root := project(t)
	first := run(t, root, Options{})
	if got := keys(first.Findings); !reflect.DeepEqual(got, []string{"dup:p.go#example.com/p/Sum|p.go#example.com/p/Total"}) {
		t.Fatalf("first = %v", got)
	}
	only := run(t, root, Options{Only: []string{"crap"}})
	if len(only.Findings) != 0 || only.Exit != report.ExitNotJudged || !reflect.DeepEqual(only.Sections, []string{"crap"}) {
		t.Fatalf("--only crap: findings %v exit %d sections %v", keys(only.Findings), only.Exit, only.Sections)
	}
	if res := run(t, root, Options{Only: []string{"crap"}, ReportOnly: true}); res.Exit != report.ExitOK {
		t.Fatalf("--report-only exit = %d", res.Exit)
	}
	s, err := store.Open(context.Background(), root, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	stored, _ := s.Findings(context.Background(), only.Snapshot.ID)
	if got := keys(stored); !reflect.DeepEqual(got, keys(first.Findings)) {
		t.Fatalf("the dry finding was not kept: %v", got)
	}
	again := run(t, root, Options{})
	if !reflect.DeepEqual(keys(again.Findings), keys(first.Findings)) || again.Snapshot.ID != first.Snapshot.ID {
		t.Fatalf("a re-run changed keys or snapshot: %v %d", keys(again.Findings), again.Snapshot.ID)
	}
}

func TestRunHonoursAcceptedDecisionsAndGateRequire(t *testing.T) {
	root := project(t)
	s, err := store.Open(context.Background(), root, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	key := findings.Key("dup:p.go#example.com/p/Sum|p.go#example.com/p/Total")
	if err := s.AppendDecision(context.Background(), store.Decision{Key: key, Verdict: store.Accept, Who: "a@b", Why: "on purpose",
		At: "2026-11-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	res := run(t, root, Options{})
	if len(res.Findings) != 1 || res.Findings[0].Status != findings.Accepted || res.Exit != report.ExitOK {
		t.Fatalf("accepted: %+v exit %d", res.Findings, res.Exit)
	}
	var text strings.Builder
	res.WriteText(&text, 0, false)
	if !strings.Contains(text.String(), "accepted") || !strings.Contains(text.String(), "not judged: missing results+coverage") {
		t.Fatalf("text:\n%s", text.String())
	}
	cfg := config.Default()
	cfg.Gates.Require = []string{"coverage"}
	if res := run(t, root, Options{Config: cfg}); res.Exit != report.ExitNotJudged {
		t.Fatalf("gates.require coverage: exit %d", res.Exit)
	}
}

// The text report carries what --json has: an open props count is a
// lower bound ("9+" and the open units listed), and the units the
// profiled tests never rendered follow the renders table.
func TestReactTextMarksOpenPropsAndListsUnitsNotRendered(t *testing.T) {
	detail := func(d ReactDetail) json.RawMessage { raw, _ := json.Marshal(d); return raw }
	r := &Result{Sections: []string{SectionReact}, React: ReactSummary{
		Units: []ReactUnit{
			{Name: "Toolbar", Kind: "component", Path: "src/Toolbar.tsx", Line: 3, OpenProps: true},
			{Name: "Badge", Kind: "component", Path: "src/Badge.tsx", Line: 1},
			{Name: "useCart", Kind: "hook", Path: "src/cart.ts", Line: 5},
		},
		Profiled:    true,
		Renders:     []RenderRow{{Name: "Badge", Namespace: "Badge", Path: "src/Badge.tsx", Renders: 2, Mounts: 2}},
		NotRendered: []string{"IconButton", "Toolbar"},
	}}
	r.Findings = []findings.Finding{
		{Short: "aaaa1111", File: "src/Toolbar.tsx", Line: 3, Value: 9, Detail: detail(ReactDetail{Unit: "Toolbar", Metric: "props", Value: 9, Limit: 7, StartLine: 3})},
		{Short: "bbbb2222", File: "src/Toolbar.tsx", Line: 3, Value: 4, Detail: detail(ReactDetail{Unit: "Toolbar", Metric: "jsx-depth", Value: 4, Limit: 3, StartLine: 3})},
		{Short: "cccc3333", File: "src/Badge.tsx", Line: 1, Value: 8, Detail: detail(ReactDetail{Unit: "Badge", Metric: "props", Value: 8, Limit: 7, StartLine: 1})},
	}
	for i := range r.Findings {
		r.Findings[i].Kind = findings.React
	}
	var out strings.Builder
	r.WriteText(&out, 0, false)
	text := out.String()
	want := map[string]string{"aaaa1111": "props 9+", "bbbb2222": "jsx-depth 4", "cccc3333": "props 8"}
	rows := map[string]string{} // ID -> metric and value cells
	for _, line := range strings.Split(text, "\n") {
		if f := strings.Fields(line); len(f) > 3 && want[f[0]] != "" {
			rows[f[0]] = f[1] + " " + f[2]
		}
	}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("rows %v, want %v:\n%s", rows, want, text)
	}
	for _, line := range []string{
		"  + open props (counts are lower bounds) in 1 unit: Toolbar (src/Toolbar.tsx:3)\n",
		"  Not rendered by the tests (2): IconButton, Toolbar\n",
	} {
		if !strings.Contains(text, line) {
			t.Errorf("text lacks %q:\n%s", line, text)
		}
	}
	// smoke: no open unit, no profile: neither line
	r.React.Units[0].OpenProps, r.React.Profiled, r.React.NotRendered = false, false, nil
	out.Reset()
	r.WriteText(&out, 0, false)
	if strings.Contains(out.String(), "open props") || strings.Contains(out.String(), "Not rendered") || strings.Contains(out.String(), "9+") {
		t.Errorf("text:\n%s", out.String())
	}
}

// A file no stored suite covers is listed by name with the call that
// measures it: three files, then how many more; none, no reason.
func TestNotMeasuredNamesTheFilesNoSuiteCoversAndTheCall(t *testing.T) {
	got := notMeasured([]string{"site/a.js", "site/b.js", "site/c.js", "site/d.js", "site/e.js"})
	want := []string{"not measured (no suite covers it): site/a.js, site/b.js, site/c.js, and 2 more; " +
		"add a measure call for it: coderefinery measure --project DIR --suite NAME -- <command>"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if got := notMeasured(nil); got != nil {
		t.Errorf("no file: %q", got)
	}
	// smoke: joined with another module's reason, both stay
	if got := joinWhy(append([]string{"go .: coverage failed"}, notMeasured([]string{"x.js"})...)); !strings.HasPrefix(got, "go .: coverage failed; not measured (no suite covers it): x.js; ") {
		t.Errorf("joined %q", got)
	}
}
