package footprint

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
)

const jsRoot = "testdata/jsshop"

func TestSourceMapTakesTheGreatestLowerBoundOnTheGeneratedLine(t *testing.T) {
	m, err := decodeMappings("AAAA,EAAE;;AACA")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ line, col, wantLine, wantCol int }{
		{1, 0, 1, 0}, {1, 1, 1, 0}, {1, 2, 1, 2}, {1, 9, 1, 2}, {3, 0, 2, 2},
	} {
		if l, col, ok := m.original(c.line, c.col); !ok || l != c.wantLine || col != c.wantCol {
			t.Errorf("original(%d, %d) = %d:%d %v, want %d:%d", c.line, c.col, l, col, ok, c.wantLine, c.wantCol)
		}
	}
	if _, _, ok := m.original(2, 0); ok {
		t.Error("a line without segments has no original position")
	}
	if _, err := decodeMappings("A$"); err == nil || err.Error() != `source map: bad VLQ digit '$'` {
		t.Errorf("bad digit: %v", err)
	}
	if _, err := decodeMappings("g"); err == nil || err.Error() != `source map: truncated VLQ segment "g"` {
		t.Errorf("truncated: %v", err)
	}
	// smoke: a 2-digit value (16 = "gB") decodes
	if f, err := vlqFields("gB"); err != nil || !reflect.DeepEqual(f, []int{16}) {
		t.Errorf("gB = %v %v", f, err)
	}
}

func intp(n int) *int { return &n }

func loc(line, col int) jsLoc {
	return jsLoc{Start: jsPos{Line: intp(line), Column: intp(col)}, End: jsPos{Line: intp(line), Column: intp(col + 1)}}
}

// pricingStatics is src/pricing.ts as an Istanbul hook sees it (original
// coordinates): two statements and the `if (total < 0)` branch.
func pricingStatics(root string) *jsStatics {
	return &jsStatics{Path: filepath.Join(root, "src/pricing.ts"),
		StatementMap: map[string]jsLoc{"0": loc(6, 4), "1": loc(7, 6), "2": loc(12, 4)},
		BranchMap:    map[string]jsBranch{"0": {Type: "if", Loc: loc(6, 4), Locations: []jsLoc{loc(6, 19), {}}}}}
}

func jsInput(t *testing.T) (string, JSInput) {
	root := discover.Resolve(jsRoot)
	abs := filepath.Join(root, "src/pricing.ts")
	test := filepath.Join(root, "test/quote.test.ts")
	main := &JSRaw{Hook: "istanbul",
		Statics: map[string]*jsStatics{abs: pricingStatics(root),
			test: {Path: test, StatementMap: map[string]jsLoc{"0": loc(1, 0)}},
			filepath.Join(root, "node_modules/x/i.js"): {StatementMap: map[string]jsLoc{"0": loc(1, 0)}}},
		Tests: []JSTest{
			{File: test, Names: []string{"quotes", "vip", "pays less"},
				Cov: map[string]*jsCounters{abs: {S: map[string]int{"0": 1, "2": 1}, B: map[string][]int{"0": {0, 1}}}, test: {S: map[string]int{"0": 1}}}},
			{File: test, Names: []string{"top level"}, Concurrent: true,
				Cov: map[string]*jsCounters{abs: {S: map[string]int{"0": 2, "1": 1}, B: map[string][]int{"0": {1, 1}}}}},
		},
		Outside: map[string]*jsCounters{abs: {S: map[string]int{"0": 1}}}}
	fallback := &JSRaw{Hook: "istanbul", Statics: map[string]*jsStatics{abs: pricingStatics(root)},
		Tests: []JSTest{{File: test, Names: []string{"top level"}, Cov: map[string]*jsCounters{abs: {S: map[string]int{"0": 1, "1": 1}, B: map[string][]int{"0": {1, 0}}}}}}}
	return root, JSInput{Root: jsRoot, Module: ".", Tool: "jest 30.2.0", Main: []*JSRaw{main}, Fallback: []*JSRaw{fallback}}
}

func TestBuildJSTurnsHookCountersIntoTheStandardFile(t *testing.T) {
	_, in := jsInput(t)
	doc, err := BuildJS(in)
	if err != nil {
		t.Fatal(err)
	}
	units := []Unit{{ID: "if@6#0.0", Kind: "branch", Line: 6, Column: 5, Arm: 1, Of: 2, Type: "if"}, {ID: "if@6#0.1", Kind: "branch", Line: 6, Column: 5, Arm: 2, Of: 2, Type: "if"}}
	if len(doc.Files) != 1 || !reflect.DeepEqual(doc.Files["src/pricing.ts"].Units, units) {
		t.Fatalf("files: %+v", doc.Files)
	}
	vip, top := doc.Tests["test/quote.test.ts::quotes::vip::pays less"], doc.Tests["test/quote.test.ts::top level"]
	if len(doc.Tests) != 2 || vip == nil || top == nil {
		t.Fatalf("tests: %v", doc.Tests)
	}
	sortCovered(vip, top)
	if !reflect.DeepEqual(vip.Covered, map[string]*Covered{"src/pricing.ts": {Lines: []int{6, 12}, Units: []string{"if@6#0.1"}}}) {
		t.Errorf("vip covered %+v", vip.Covered["src/pricing.ts"])
	}
	// the concurrent test's interleaved counters are replaced by its rerun
	if !reflect.DeepEqual(top.Covered, map[string]*Covered{"src/pricing.ts": {Lines: []int{6, 7}, Units: []string{"if@6#0.0"}}}) {
		t.Errorf("top covered %+v", top.Covered["src/pricing.ts"])
	}
	wantTargets := []Target{{File: "src/quote.ts", Line: 12, Name: "quote"}, {File: "src/quote.ts", Line: 10, Name: "constructor"}, {File: "src/pricing.ts", Line: 3, Name: "constructor"}}
	if !reflect.DeepEqual(vip.Targets, wantTargets) || !reflect.DeepEqual(top.Targets, []Target{{File: "src/kitchen.ts", Line: 11, Name: "twice"}}) {
		t.Errorf("targets vip %+v top %+v", vip.Targets, top.Targets)
	}
	if doc.Language != "typescript" || doc.Granularity != GranBranch || doc.Targets != TargetFunction || doc.Tool != "jest 30.2.0" {
		t.Errorf("header %+v", doc)
	}
}

func sortCovered(ts ...*Test) {
	for _, t := range ts {
		for _, c := range t.Covered {
			sort.Ints(c.Lines)
		}
	}
}

func TestBuildJSRemapsTransformedCoordinatesThroughTheInputSourceMap(t *testing.T) {
	root := discover.Resolve(jsRoot)
	abs := filepath.Join(root, "src/pricing.ts")
	st := &jsStatics{Path: abs, StatementMap: map[string]jsLoc{"0": loc(1, 0), "1": loc(2, 0), "2": loc(3, 0), "3": loc(9, 0)},
		BranchMap: map[string]jsBranch{"0": {Type: "switch", Loc: loc(1, 0), Locations: []jsLoc{loc(2, 0), loc(3, 0)}}}}
	st.InputSourceMap = &struct {
		Mappings string `json:"mappings"`
	}{Mappings: "AAKI;AACA;AAEA"} // generated lines 1, 2, 3 -> original 6:4, 7:4, 9:4
	doc, err := BuildJS(JSInput{Root: jsRoot, Module: ".", Main: []*JSRaw{{Statics: map[string]*jsStatics{abs: st}}}})
	if err != nil {
		t.Fatal(err)
	}
	f := doc.Files["src/pricing.ts"]
	sort.Ints(f.Lines)
	want := []Unit{{ID: "switch@6#0.0", Kind: "branch", Line: 7, Column: 5, Arm: 1, Of: 2, Type: "switch"}, {ID: "switch@6#0.1", Kind: "branch", Line: 9, Column: 5, Arm: 2, Of: 2, Type: "switch"}}
	if !reflect.DeepEqual(f.Lines, []int{6, 7, 9}) || !reflect.DeepEqual(sortedUnits(f.Units), want) {
		t.Errorf("remapped: lines %v units %+v (an unmapped statement is dropped; a switch arm sits at its case)", f.Lines, f.Units)
	}
}

func sortedUnits(us []Unit) []Unit {
	out := append([]Unit(nil), us...)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func writeFinal(t *testing.T, root string, b0 []int) string {
	t.Helper()
	final := map[string]any{filepath.Join(root, "src/pricing.ts"): map[string]any{
		"path": filepath.Join(root, "src/pricing.ts"), "branchMap": pricingStatics(root).BranchMap, "b": map[string][]int{"0": b0}}}
	raw, _ := json.Marshal(final)
	path := filepath.Join(t.TempDir(), "coverage-final.json")
	if err := os.WriteFile(path, raw, 0o666); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBuildJSSafetyNetAddsTestsAndOutsideUpToTheReport(t *testing.T) {
	root, in := jsInput(t)
	// main run: pays less [0 1] + top level (concurrent, still counted) [1 1] + outside []
	in.CoverageFinal = writeFinal(t, root, []int{1, 2})
	if _, err := BuildJS(in); err != nil {
		t.Fatalf("matching report: %v", err)
	}
	in.CoverageFinal = writeFinal(t, root, []int{1, 3})
	_, err := BuildJS(in)
	if err == nil || err.Error() != "per-test counters do not add up to the coverage report (1 arms differ; first: src/pricing.ts if:6:1 report 3, tests 2)" {
		t.Errorf("mismatch: %v", err)
	}
}

func TestBuildJSLeavesOutArmsMissingFromTheUniverseAndRefusesEmptyRuns(t *testing.T) {
	root, in := jsInput(t)
	other := pricingStatics(root)
	other.StatementMap["9"] = loc(20, 0)
	other.BranchMap["5"] = jsBranch{Type: "cond-expr", Loc: loc(20, 2), Locations: []jsLoc{loc(20, 9), loc(20, 15)}}
	abs := filepath.Join(root, "src/pricing.ts")
	in.Fallback[0].Statics[abs] = other
	in.Fallback[0].Tests[0].Cov[abs].B["5"] = []int{1, 0}
	doc, err := BuildJS(in)
	if err != nil {
		t.Fatalf("a copy with an extra branch point: %v", err)
	}
	if doc.Note != "2 branch arms of a rerun matched no arm of the hook's instrumentation and were left out" {
		t.Errorf("note %q", doc.Note)
	}
	top := doc.Tests["test/quote.test.ts::top level"].Covered["src/pricing.ts"]
	if !reflect.DeepEqual(top.Units, []string{"if@6#0.0"}) {
		t.Errorf("the unknown arm is not credited: %+v", top)
	}
	if got := unitIDs(doc.Files["src/pricing.ts"].Units); !reflect.DeepEqual(got, []string{"if@6#0.0", "if@6#0.1"}) {
		t.Errorf("the universe stays the hook's: %v", got)
	}
	if _, err := BuildJS(JSInput{Root: jsRoot}); err == nil || err.Error() != "the per-test hook wrote nothing" {
		t.Errorf("nothing: %v", err)
	}
}

func TestJSTargetsResolveImportsRequiresHelpersAndTemplates(t *testing.T) {
	root := discover.Resolve(jsRoot)
	tg := newJSTargets(root)
	for _, c := range []struct {
		file  string
		names []string
		want  []Target
	}{
		{"test/quote.test.ts", []string{"quotes", "vip", "pays less"}, []Target{{"src/quote.ts", 12, "quote"}, {"src/quote.ts", 10, "constructor"}, {"src/pricing.ts", 3, "constructor"}}},
		{"test/quote.test.ts", []string{"quotes", "doubles 2"}, []Target{{"src/kitchen.ts", 11, "twice"}, {"src/kitchen.ts", 1, "size"}}},
		{"test/quote.test.ts", []string{"top level"}, []Target{{"src/kitchen.ts", 11, "twice"}}},
		{"test/legacy.test.js", []string{"counts"}, []Target{{"lib/legacy.js", 1, "total"}}},
		{"test/quote.test.ts", []string{"quotes", "pays less"}, []Target{}}, // not directly in "quotes"
		{"test/quote.test.ts", []string{"nope"}, []Target{}},
	} {
		got := tg.of(JSTest{File: filepath.Join(root, c.file), Names: c.names})
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s %v: %+v, want %+v", c.file, c.names, got, c.want)
		}
	}
	// smoke: without the suite chain (a runner that hides it) there is no target
	if got := tg.of(JSTest{File: filepath.Join(root, "test/legacy.test.js"), Full: "counts"}); len(got) != 0 {
		t.Errorf("no names: %+v", got)
	}
}

func TestJSAssertionsAreTheTestBodysAssertionsHoldingACall(t *testing.T) {
	texts := func(c Case) []string {
		var out []string
		for _, a := range assertions(jsRoot, c) {
			out = append(out, a.text)
		}
		return out
	}
	vip := texts(Case{File: "test/quote.test.ts", Suite: []string{"quotes", "vip"}, Name: "pays less"})
	if !reflect.DeepEqual(vip, []string{"expect(service().quote([100], true)!.total).toBe(90)", "expect(service().quote([100], true)!.total).toBe(90)"}) {
		t.Errorf("vip: %q", vip)
	}
	doubles := texts(Case{File: "test/quote.test.ts", Suite: []string{"quotes"}, Name: "doubles 1"})
	if !reflect.DeepEqual(doubles, []string{"expect(Promise.resolve(twice(n))).resolves.toBe(n * 2)", `assert.equal(kitchen.size(n, "x", true, true), "small")`, "t.assert.ok(twice(n) > 0)"}) {
		t.Errorf("doubles: %q", doubles)
	}
	as := assertions(jsRoot, Case{File: "test/quote.test.ts", Suite: []string{"quotes", "vip"}, Name: "pays less"})
	if len(as) != 2 || as[0].fingerprint != as[1].fingerprint || as[0].line != 14 || as[1].line != 15 || !strings.Contains(as[0].fingerprint, "toBe") {
		t.Errorf("fingerprints %+v", as)
	}
}

func TestIstanbulUnitsAreLocatedOnTheirBranchPointAndArm(t *testing.T) {
	sf := newIndex(jsRoot).file("src/kitchen.ts")
	for _, c := range []struct {
		u                 Unit
		branchPoint, wArm string
	}{
		{Unit{Line: 2, Column: 15, Arm: 2, Of: 2, Type: "cond-expr"}, `n > 10 ? "big" : "small"`, "false"},
		{Unit{Line: 4, Column: 5, Arm: 1, Of: 2, Type: "switch"}, `case "x"`, "case 1"},
		{Unit{Line: 6, Column: 5, Arm: 2, Of: 2, Type: "switch"}, "default", "default"},
		{Unit{Line: 7, Column: 14, Arm: 2, Of: 2, Type: "binary-expr"}, "a && b", "operand 2"},
		{Unit{Line: 7, Column: 14, Arm: 1, Of: 2, Type: "cond-expr"}, `a && b ? "both" : "one"`, "true"},
		{Unit{Line: 1, Column: 1, Arm: 1, Of: 1, Type: "default-arg"}, "", ""},
	} {
		c.u.Kind = "branch"
		if d, a := sf.locate(c.u); d != c.branchPoint || a != c.wArm {
			t.Errorf("%+v: %q %q, want %q %q", c.u, d, a, c.branchPoint, c.wArm)
		}
	}
}

func TestJSRawFromReportsSubtractsTheModuleLoad(t *testing.T) {
	root := discover.Resolve(jsRoot)
	abs := filepath.Join(root, "src/pricing.ts")
	write := func(s map[string]int, b []int) string {
		st := pricingStatics(root)
		raw, _ := json.Marshal(map[string]any{abs: map[string]any{"path": abs, "statementMap": st.StatementMap, "branchMap": st.BranchMap, "s": s, "b": map[string][]int{"0": b}}})
		path := filepath.Join(t.TempDir(), "coverage-final.json")
		_ = os.WriteFile(path, raw, 0o666)
		return path
	}
	test := JSTest{File: filepath.Join(root, "test/quote.test.ts"), Names: []string{"top level"}, Concurrent: true}
	raw, err := JSRawFromReports(test, write(map[string]int{"0": 3, "1": 1, "2": 0}, []int{1, 1}), write(map[string]int{"0": 2, "1": 0, "2": 0}, []int{0, 1}))
	if err != nil {
		t.Fatal(err)
	}
	got := raw.Tests[0]
	if len(raw.Tests) != 1 || got.Concurrent || !reflect.DeepEqual(got.Cov[abs].S, map[string]int{"0": 1, "1": 1}) || !reflect.DeepEqual(got.Cov[abs].B, map[string][]int{"0": {1, 0}}) {
		t.Errorf("delta %+v", got.Cov[abs])
	}
	if raw.Statics[abs] == nil || len(raw.Statics[abs].BranchMap) != 1 {
		t.Error("the report's maps are the statics")
	}
	if _, err := JSRawFromReports(test, filepath.Join(t.TempDir(), "missing.json"), ""); err == nil {
		t.Error("a missing report is an error")
	}
}

func TestJSSetupFilesWireTheHooksAndTheOutputDir(t *testing.T) {
	f := jsFilesUnder("/r/.coderefinery/work/raw/typescript")
	jest := f.JestSetup()
	for _, want := range []string{"// Generated by coderefinery measure --per-test", `var OUT = process.env.CODEREFINERY_FOOTPRINTS_OUT || "/r/.coderefinery/work/raw/typescript/coverage/pertest";`,
		`var KEY = "__coverage__";`, "JEST_STATE_SYMBOL", "afterEach(function () { __crEnd(__crCurrent()); });"} {
		if !strings.Contains(jest, want) {
			t.Errorf("jest setup lacks %q", want)
		}
	}
	v8, ist := f.VitestSetup("/r", true), f.VitestSetup("/r", false)
	if !strings.Contains(v8, `var ROOT = "/r";`) || !strings.Contains(v8, "Profiler.takePreciseCoverage") || strings.Contains(v8, "__VITEST_COVERAGE__") {
		t.Error("vitest v8 setup")
	}
	if !strings.Contains(ist, `var KEY = "__VITEST_COVERAGE__";`) || strings.Contains(ist, "inspector") || !strings.HasPrefix(ist, "// Generated") {
		t.Error("vitest istanbul setup")
	}
	if !strings.Contains(v8, "import { afterAll, afterEach, beforeEach } from \"vitest\";") || strings.Index(v8, "import __crInspector") > strings.Index(v8, "var OUT") {
		t.Error("imports come first")
	}
	dir := t.TempDir()
	g := jsFilesUnder(dir)
	if err := g.Install(map[string]string{filepath.Join(g.Dir, "setup.jest.cjs"): jest}); err != nil {
		t.Fatal(err)
	}
	if !discover.IsFile(g.Converter()) || !discover.IsFile(filepath.Join(g.Dir, "setup.jest.cjs")) {
		t.Error("installed under .coderefinery/work")
	}
}

// tsJestStatics is src/pricing.ts as ts-jest's hook sees it: transpiled
// coordinates and the input source map (generated lines 1, 2, 3 -> original
// 6:4, 7:4, 9:4), the `if` on generated line 1.
func tsJestStatics(abs string) *jsStatics {
	st := &jsStatics{Path: abs, StatementMap: map[string]jsLoc{"0": loc(1, 0), "1": loc(2, 0), "2": loc(3, 0)},
		BranchMap: map[string]jsBranch{"0": {Type: "if", Loc: loc(1, 0), Locations: []jsLoc{loc(2, 0), {}}}}}
	st.InputSourceMap = &struct {
		Mappings string `json:"mappings"`
	}{Mappings: "AAKI;AACA;AAEA"}
	return st
}

// Bug 6 of docs/design-cli.md §6 (ts-pattern): a test the hook could not
// attribute is rerun alone and read from that rerun's coverage-final.json,
// whose maps are already in original coordinates and renumbered by
// istanbul-lib-source-maps. Before the fix BuildJS compared those maps with
// the hook's transpiled ones byte for byte and failed the whole module
// ("two test files saw different instrumentation").
func TestBuildJSMapsTheHooksStaticsBeforeMergingAReportRerun(t *testing.T) {
	root := discover.Resolve(jsRoot)
	abs := filepath.Join(root, "src/pricing.ts")
	test := filepath.Join(root, "test/quote.test.ts")
	main := &JSRaw{Hook: "istanbul", Statics: map[string]*jsStatics{abs: tsJestStatics(abs)},
		Tests: []JSTest{{File: test, Names: []string{"quotes", "pays less"},
			Cov: map[string]*jsCounters{abs: {S: map[string]int{"0": 1, "1": 1}, B: map[string][]int{"0": {1, 0}}}}}}}
	report := &jsStatics{Path: abs, StatementMap: map[string]jsLoc{"0": loc(9, 4), "1": loc(6, 4), "2": loc(7, 4)},
		BranchMap: map[string]jsBranch{"3": {Type: "if", Loc: loc(6, 4), Locations: []jsLoc{loc(7, 4), {}}}}}
	rerun := &JSRaw{Hook: "reports", Statics: map[string]*jsStatics{abs: report},
		Tests: []JSTest{{File: test, Names: []string{"quotes", "regex('^[a-z]+$')"},
			Cov: map[string]*jsCounters{abs: {S: map[string]int{"1": 1, "0": 1}, B: map[string][]int{"3": {0, 1}}}}}}}
	doc, err := BuildJS(JSInput{Root: jsRoot, Module: ".", Main: []*JSRaw{main}, Fallback: []*JSRaw{rerun}})
	if err != nil {
		t.Fatalf("a report rerun beside ts-jest's hook: %v", err)
	}
	f := doc.Files["src/pricing.ts"]
	sort.Ints(f.Lines)
	if !reflect.DeepEqual(f.Lines, []int{6, 7, 9}) || !reflect.DeepEqual(unitIDs(f.Units), []string{"if@6#0.0", "if@6#0.1"}) {
		t.Fatalf("the universe is the hook's, mapped: lines %v units %+v", f.Lines, f.Units)
	}
	hooked, alone := doc.Tests["test/quote.test.ts::quotes::pays less"], doc.Tests["test/quote.test.ts::quotes::regex('^[a-z]+$')"]
	if hooked == nil || alone == nil {
		t.Fatalf("tests %v", doc.Tests)
	}
	sortCovered(hooked, alone)
	if want := (&Covered{Lines: []int{6, 7}, Units: []string{"if@6#0.0"}}); !reflect.DeepEqual(hooked.Covered["src/pricing.ts"], want) {
		t.Errorf("hooked test %+v, want %+v", hooked.Covered["src/pricing.ts"], want)
	}
	// the rerun's renumbered statement and branch ids land on the hook's lines and unit ids
	if want := (&Covered{Lines: []int{6, 9}, Units: []string{"if@6#0.1"}}); !reflect.DeepEqual(alone.Covered["src/pricing.ts"], want) {
		t.Errorf("rerun test %+v, want %+v", alone.Covered["src/pricing.ts"], want)
	}
	if doc.Note != "" {
		t.Errorf("no note when every arm maps: %q", doc.Note)
	}
}

// The hook numbers tests sharing a describe path and title in one file as
// internal/testresult numbers their JUnit cases, so footprints join results.
func TestBuildJSNumbersRepeatedTitlesLikeTheResults(t *testing.T) {
	root, in := jsInput(t)
	main := in.Main[0]
	again := main.Tests[0]
	main.Tests = append(main.Tests, again, again)
	doc, err := BuildJS(in)
	if err != nil {
		t.Fatal(err)
	}
	first := "test/quote.test.ts::quotes::vip::pays less"
	for _, id := range []string{first, first + " #2", first + " #3"} {
		if doc.Tests[id] == nil {
			t.Errorf("no test %q in %v", id, sortedKeys(doc.Tests))
		}
	}
	if got := JSTestIDs(in.Main, root)[0]; len(got) != 4 || got[3] != first+" #3" || got[1] != "test/quote.test.ts::top level" {
		t.Errorf("ids %q", got)
	}
}

// The coverage layer reads the run's report with the hook's arm ids, so a
// file's coverage units and its tests' footprint units are the same rows.
func TestReadIstanbulReportUsesTheHooksArmIDs(t *testing.T) {
	root := discover.Resolve(jsRoot)
	abs := filepath.Join(root, "src/pricing.ts")
	st := pricingStatics(root)
	raw, _ := json.Marshal(map[string]any{
		abs: map[string]any{"path": abs, "statementMap": st.StatementMap, "branchMap": st.BranchMap,
			"s": map[string]int{"0": 2, "1": 0, "2": 1}, "b": map[string][]int{"0": {0, 2}}},
		filepath.Join(root, "test/quote.test.ts"):  map[string]any{"statementMap": map[string]jsLoc{"0": loc(1, 0)}, "s": map[string]int{"0": 1}},
		filepath.Join(root, "node_modules/x/i.js"): map[string]any{"statementMap": map[string]jsLoc{"0": loc(1, 0)}, "s": map[string]int{"0": 1}},
	})
	path := filepath.Join(t.TempDir(), "coverage-final.json")
	if err := os.WriteFile(path, raw, 0o666); err != nil {
		t.Fatal(err)
	}
	files, hit, err := ReadIstanbulReport(path, jsRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || len(hit) != 1 {
		t.Fatalf("only the source file: %v", sortedKeys(files))
	}
	f, c := files["src/pricing.ts"], hit["src/pricing.ts"]
	if !reflect.DeepEqual(f.Lines, []int{6, 7, 12}) || !reflect.DeepEqual(unitIDs(f.Units), []string{"if@6#0.0", "if@6#0.1"}) {
		t.Errorf("universe %v %v", f.Lines, unitIDs(f.Units))
	}
	if !reflect.DeepEqual(c.Lines, []int{6, 12}) || !reflect.DeepEqual(c.Units, []string{"if@6#0.1"}) {
		t.Errorf("ran %+v", c)
	}
	// smoke: the hook names the same arms
	doc, err := BuildJS(JSInput{Root: jsRoot, Module: ".", Main: []*JSRaw{{Statics: map[string]*jsStatics{abs: st}}}})
	if err != nil || !reflect.DeepEqual(unitIDs(doc.Files["src/pricing.ts"].Units), unitIDs(f.Units)) {
		t.Errorf("hook units %v %v", doc, err)
	}
}

func TestJSSourceLeavesOutGeneratedFiles(t *testing.T) {
	for rel, want := range map[string]bool{"src/a.ts": true, ".coderefinery/work/raw/typescript/footprints/setup.vitest.mjs": false,
		".coderefinery/work/raw/typescript/footprints/setup.jest.cjs": false, "node_modules/x/i.js": false, "test/a.test.ts": false, "README.md": false} {
		if got := jsSource(rel); got != want {
			t.Errorf("jsSource(%q) = %v", rel, got)
		}
	}
}

// ts-pattern's tests import from the package's barrel (src/index.ts:
// `export { match } from './match'`, `export { Pattern as P }` of a
// namespace import, `export * from ...`): targets follow the re-exports to
// the defining file, as the Rust reader follows `pub use` (bug 7).
func TestJSTargetsFollowBarrelReExports(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	for rel, text := range map[string]string{
		"src/index.ts":    "import * as Pattern from './patterns';\nexport { match } from './match';\nexport * from './util';\nexport { Pattern as P };\n",
		"src/match.ts":    "export function match(x: number) {\n  return x > 1 ? 'big' : 'small';\n}\n",
		"src/patterns.ts": "export function string() {\n  return 's';\n}\n",
		"src/util.ts":     "export function twice(x: number) {\n  return x * 2;\n}\n",
		"test/m.test.ts":  "import { match, P, twice } from '../src';\nimport * as All from '../src';\n\nit('matches', () => {\n  expect(match(2)).toBe('big');\n  P.string();\n  twice(1);\n  All.match(1);\n});\n",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, rel), []byte(text), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	got := newJSTargets(root).of(JSTest{File: filepath.Join(root, "test/m.test.ts"), Names: []string{"matches"}})
	want := []Target{{File: "src/match.ts", Line: 1, Name: "match"}, {File: "src/patterns.ts", Line: 1, Name: "string"}, {File: "src/util.ts", Line: 1, Name: "twice"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("targets\n got %+v\nwant %+v", got, want)
	}
}

func TestTypeOnlyTestsAssertTypesAndNothingAtRunTime(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "test/a.test.ts"), `test('satisfies', () => {
  const x = f() satisfies number;
});
test('ts-expect-error', () => {
  // @ts-expect-error
  f('wrong');
});
test('tsd', () => {
  expectType<number>(f());
  expectError(f('x'));
});
test('runtime', () => {
  expect(f()).toBe(1);
});
test('nothing', () => {
  f();
});
describe('d', () => {
  it('assert and type', () => {
    assertType<number>(f());
    assert.equal(f(), 1);
  });
});
`, 0o666)
	c := func(suite []string, name string) Case {
		return Case{ID: name, File: "test/a.test.ts", Suite: suite, Name: name}
	}
	got := TypeOnly(root, []Case{c(nil, "satisfies"), c(nil, "ts-expect-error"), c(nil, "tsd"), c(nil, "runtime"), c(nil, "nothing"),
		c([]string{"d"}, "assert and type"), {ID: "py", File: "tests/test_a.py", Name: "test_a"}})
	if want := map[string]bool{"satisfies": true, "ts-expect-error": true, "tsd": true}; !reflect.DeepEqual(got, want) {
		t.Errorf("type-only %v, want %v", got, want)
	}
}

// ts-pattern tests/optional.test.ts (2026-11-09 re-benchmark): three tests
// share `expect(f({})).toBe(true)`, but each f is a different local match.
// A callee declared in the test is fingerprinted by its definition.
func TestJSAssertionsOnALocalFunctionFingerprintItsDefinition(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "tests/o.test.ts"), `import { match, P } from '../src';

describe('optional', () => {
  it('a', () => {
    const f = (input) => match(input).with({ a: P.optional('cool') }, () => true).exhaustive();
    expect(f({})).toBe(true);
  });
  it('b', () => {
    const f = (input) => match(input).with({ a: P.optional({ name: 'x' }) }, () => true).otherwise(() => false);
    expect(f({})).toBe(true);
  });
  it('c', () => {
    const f = (input) => match(input).with({ a: P.optional('nice') }, () => true).exhaustive();
    expect(f({})).toBe(true);
  });
});
`, 0o666)
	print := func(name string) string {
		got := assertions(root, Case{File: "tests/o.test.ts", Suite: []string{"optional"}, Name: name})
		if len(got) != 1 {
			t.Fatalf("%s: assertions %+v", name, got)
		}
		return got[0].fingerprint
	}
	a, b, c := print("a"), print("b"), print("c")
	if a == b {
		t.Errorf("different local functions must fingerprint apart: %s", a)
	}
	if a != c {
		t.Errorf("the same definition (literals aside) fingerprints alike:\n%s\n%s", a, c)
	}
	// smoke: the definition's called names are in the fingerprint, the local name is not
	if !strings.Contains(a, `"optional"`) || !strings.Contains(a, `"exhaustive"`) || strings.Contains(a, `[:symbol "f"]`) {
		t.Errorf("fingerprint %s", a)
	}
}
