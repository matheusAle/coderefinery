package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestStemDropsExtensionAndTestAffixes(t *testing.T) {
	for in, want := range map[string]string{
		"tests/test_json_tag.py":                     "json_tag",
		"src/algo/algo_test.go":                      "algo",
		"src/test/java/org/x/DefaultParserTest.java": "DefaultParser",
		"src/test/java/org/x/CommandLineTests.java":  "CommandLine",
		"tests/test_buf.rs":                          "buf",
		"src/main/java/org/x/DefaultParser.java":     "DefaultParser",
		"src/algo/algo.go":                           "algo",
		"src/fastpath_equiv_test.go":                 "fastpath_equiv",
	} {
		if got := stem(in); got != want {
			t.Errorf("stem(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTheCorpusTestsLinesGiveSampleAndScope(t *testing.T) {
	repos, err := readTestsRepos("../../repos.txt")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]testsRepo{
		"flask": {Name: "flask", Lang: "python", Sample: []string{"src"}},
		"commons-cli": {Name: "commons-cli", Lang: "java",
			Sample: []string{"src/main/java/org/apache/commons/cli/CommandLine.java", "src/main/java/org/apache/commons/cli/DefaultParser.java"},
			Scope:  []string{"CommandLine", "DefaultParser"}},
		"fzf": {Name: "fzf", Lang: "go",
			Sample: []string{"src/algo/algo.go", "src/pattern.go", "src/tokenizer.go", "src/merger.go", "src/history.go", "src/cache.go"},
			Scope:  []string{"algo", "runeprefilter", "fastpath_equiv", "pattern", "tokenizer", "merger", "history", "cache"}},
		"bytes": {Name: "bytes", Lang: "rust", Sample: []string{"src/buf/buf_impl.rs", "src/bytes.rs"},
			Scope: []string{"buf", "bytes", "bytes_odd_alloc", "bytes_vec_alloc"}},
		"ts-pattern": {Name: "ts-pattern", Lang: "typescript", Sample: []string{"src"}},
	}
	if !reflect.DeepEqual(repos, want) {
		t.Fatalf("repos\n%+v\nwant\n%+v", repos, want)
	}
}

// A refine --json document of three tests: one zero-kill, one shadowed,
// one kept; one out of scope; footprint findings over two tests.
const refineFixture = `{"schema":1,"command":"refine",
 "sections":{
  "kills":{"rows":"case","killed":5,"attributed":4,"zero_kill":2,"shadowed":1,
   "unattributed":{"timeout":1,"build":0},"left_out":{"failing":["t/test_x.py::test_broken"]},
   "tests":[
    {"id":"tests/test_tag.py::test_a","file":"tests/test_tag.py","kills":3,"unique":3,"in_cover":true,"flaky":false,"duration":0.5},
    {"id":"tests/test_tag.py::test_b","file":"tests/test_tag.py","kills":1,"unique":0,"in_cover":false,"flaky":false,"duration":0.25},
    {"id":"tests/test_tag.py::test_c","file":"tests/test_tag.py","kills":0,"unique":0,"in_cover":false,"flaky":false,"duration":0.125},
    {"id":"tests/test_other.py::test_d","file":"tests/test_other.py","kills":0,"unique":0,"in_cover":false,"flaky":false,"duration":1},
    {"id":"tests/test_tag.py::test_e","file":"tests/test_tag.py","kills":0,"unique":0,"in_cover":false,"flaky":true,"duration":2}]},
  "gaps":{"survived":2,"uncovered":7,"arms":4,"granularity":{"python":"branch"}},
  "footprints":{"granularity":{"python":"branch"},"tests":5,"retested":2,"only_guard":1,"same_path":1,"same_assertion":1},
  "dups":{"pairs":9,"stubs":1,"test_files":2,"threshold":0.8},
  "levels":{"functions":2,"groups":[{"recommendation":"keep-lower"},{"recommendation":"push-down"}]}},
 "findings":[
  {"kind":"retested","detail":{"Test":"tests/test_tag.py::test_b","Function":"f","File":"src/tag.py"}},
  {"kind":"retested","detail":{"Test":"tests/test_tag.py::test_b","Function":"g","File":"src/tag.py"}},
  {"kind":"only-guard","detail":{"Test":"tests/test_tag.py::test_a","Function":"g","File":"src/tag.py","Own":null}},
  {"kind":"same-path","detail":{"A":"tests/test_tag.py::test_a","B":"tests/test_tag.py::test_b"}},
  {"kind":"same-assertion","detail":{"Fingerprint":"eq(x)","Sites":[{"Test":"tests/test_tag.py::test_a"},{"Test":"tests/test_tag.py::test_c"}]}},
  {"kind":"survivor","detail":{"function":"f"}}],
 "not_judged":[]}`

const refineGroupFixture = `{"sections":{"kills":{"rows":"test","tests":[
 {"id":"tests/test_tag.py::test_a","file":"tests/test_tag.py","kills":3,"in_cover":true},
 {"id":"tests/test_tag.py::test_c","file":"tests/test_tag.py","kills":0,"in_cover":false},
 {"id":"tests/test_other.py::test_d","file":"tests/test_other.py","kills":0,"in_cover":false}]}}}`

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func resultLine(workload string, run int, wall float64, exit int) string {
	b, _ := json.Marshal(Result{Workload: workload, Repo: "flask", Impl: "coderefinery", Batch: workload, Run: run,
		Warmup: run == 0, WallSec: wall, Exit: exit, Load1: 2.5})
	return string(b)
}

func TestBenchTestsSummarisesRefineJSONOverTheScope(t *testing.T) {
	dir := t.TempDir()
	repos := filepath.Join(dir, "repos.txt")
	writeFile(t, repos, "#tests flask https://x 49943b5 python medium . src\n")
	tests := filepath.Join(dir, "tests")
	writeFile(t, filepath.Join(tests, "flask", "refine.json"), refineFixture)
	writeFile(t, filepath.Join(tests, "flask", "refine-group.json"), refineGroupFixture)
	writeFile(t, filepath.Join(tests, "flask", "refine-dups.json"), `{"sections":{"dups":{"pairs":11,"stubs":2}}}`)
	writeFile(t, filepath.Join(tests, "flask", "sample.txt"), "src/flask/json/tag.py\n") // TESTS_SAMPLE: scope = tag
	results := filepath.Join(dir, "results.jsonl")
	writeFile(t, results, strings.Join([]string{
		resultLine(wlMeasure, 0, 99, 0), resultLine(wlMeasure, 1, 10, 0), resultLine(wlMeasure, 2, 12, 0), resultLine(wlMeasure, 3, 11, 0),
		resultLine(wlPerTest, 1, 13, 0), resultLine(wlPerTest, 2, 14, 0), resultLine(wlPerTest, 3, 15, 0),
		resultLine(wlMutants, 1, 600, 0), resultLine(wlRefine, 1, 0.5, 3),
	}, "\n")+"\n")
	jsonOut, md := filepath.Join(dir, "sum.json"), filepath.Join(dir, "sum.md")
	if err := testsMain([]string{"-dir", tests, "-repos", repos, "-results", results, "-json", jsonOut, "-md", md}); err != nil {
		t.Fatal(err)
	}
	var sums []TestsSummary
	b, err := os.ReadFile(jsonOut)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &sums); err != nil {
		t.Fatal(err)
	}
	if len(sums) != 1 {
		t.Fatalf("%d summaries, want 1", len(sums))
	}
	s := sums[0]
	// scope "tag" (from sample.txt): test_a kept, test_b shadowed, test_c zero-kill; test_d out of scope, test_e flaky
	expectEq(t, "scope", s.Scope, []string{"tag"})
	expectEq(t, "sample", s.Sample, []string{"src/flask/json/tag.py"})
	expectEq(t, "tests/flaky/left out", [3]int{s.Tests, s.Flaky, s.LeftOut}, [3]int{5, 1, 1})
	expectEq(t, "mutants", s.Mutants, Mutants{Run: 7, Killed: 5, Attributed: 4, Survived: 2, Uncovered: 7, Timeout: 1})
	expectEq(t, "in scope / zero / shadowed / cover", [4]int{s.InScope, s.ZeroKill, s.Shadowed, s.CoverSize}, [4]int{3, 1, 1, 1})
	expectEq(t, "percentages", [3]float64{s.ZeroPct, s.ShadPct, s.Offenders}, [3]float64{33.3, 33.3, 66.7})
	expectEq(t, "unique", s.Unique, map[string]int{"0": 2, "1": 0, "2-5": 1, "6+": 0})
	expectEq(t, "whole suite", s.WholeSuite.ZeroKill*100+s.WholeSuite.Shadowed*10+s.WholeSuite.CoverSize, 2*100+1*10+1)
	expectEq(t, "grouped", *s.Grouped, Grouped{InScope: 2, ZeroKill: 1, Offenders: 50})
	expectEq(t, "footprints", *s.Footprints, Footprints{Granularity: map[string]string{"python": "branch"}, Tests: 5,
		Retested: 2, RetestedTests: 1, RetestedFunctions: 2, OnlyGuard: 1, OnlyGuardTests: 1, OnlyGuardFunctions: 1, OnlyGuardNoOwnTests: 1,
		SamePath: 1, SamePathTests: 2, SameAssertion: 1, SameAssertionPrints: 1, SameAssertionTests: 2})
	expectEq(t, "arms / levels / keep-lower", [3]int{s.Arms, s.Levels, s.LevelsKeepLower}, [3]int{4, 2, 1})
	expectEq(t, "dups (refine --only dups wins)", [2]int{*s.DupPairs, s.DupStubs}, [2]int{11, 2})
	expectEq(t, "suite / offender seconds", [2]float64{s.SuiteSeconds, s.OffenderSeconds}, [2]float64{1.875, 0.375})
	expectEq(t, "timing", [4]float64{*s.Timing.Measure, *s.Timing.PerTest, *s.Timing.OverheadPct, *s.Timing.Mutants}, [4]float64{11, 14, 27.3, 600})
	expectEq(t, "refine exit", s.Timing.Exits, map[string]int{wlRefine: 3})
	if s.Timing.RefineGroup != nil {
		t.Errorf("refine --group timing %v, want none (not in results)", *s.Timing.RefineGroup)
	}
	text, _ := os.ReadFile(md)
	for _, want := range []string{
		"| flask | 5 (case) | 7 (5 / 2; 7) | 3 | 1 (33.3%) | 1 (33.3%) | 66.7% | 50.0% (1/2) | 1 | 2/0/1/0 | 2 / 1 / 1 / 1 | 11 | 11.00 s | 14.00 s (+27.3%) | 600 s | 500 ms |",
		"* flask: tests-refine exited 3",
	} {
		if !strings.Contains(string(text), want) {
			t.Errorf("markdown lacks %q\n%s", want, text)
		}
	}
}

func TestBenchTestsSkipsARepoWithoutRefineJSON(t *testing.T) {
	dir := t.TempDir()
	repos := filepath.Join(dir, "repos.txt")
	writeFile(t, repos, "#tests fzf https://x 99bfd5a go medium . src/algo/algo.go\n")
	if err := os.MkdirAll(filepath.Join(dir, "tests", "fzf"), 0o755); err != nil {
		t.Fatal(err)
	}
	jsonOut := filepath.Join(dir, "sum.json")
	if err := testsMain([]string{"-dir", filepath.Join(dir, "tests"), "-repos", repos, "-json", jsonOut, "-md", filepath.Join(dir, "sum.md")}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(jsonOut)
	if strings.TrimSpace(string(b)) != "null" {
		t.Fatalf("summary %s, want null (no repo summarised)", b)
	}
}

func TestReportShowsTheOraclesValueVerdicts(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "results.jsonl")
	line := func(impl string, wall float64) string {
		b, _ := json.Marshal(Result{Workload: "assay-crap", Repo: "flask", Impl: impl, Batch: impl, Run: 1, WallSec: wall, CPUSec: wall, MaxRSS: 1 << 20})
		return string(b)
	}
	dry := func(impl string, wall float64) string {
		b, _ := json.Marshal(Result{Workload: "assay-dry", Repo: "flask", Impl: impl, Batch: impl, Run: 1, WallSec: wall, CPUSec: wall, MaxRSS: 1 << 20})
		return string(b)
	}
	writeFile(t, in, strings.Join([]string{line("upstream", 2), line("coderefinery", 0.5), dry("upstream", 3), dry("coderefinery", 1)}, "\n")+"\n")
	parity := filepath.Join(dir, "parity.jsonl")
	writeFile(t, parity, `{"case":"assay-crap/flask","tool":"crap","verdict":"FAIL","want_rows":10,"got_rows":10,"diffs":3}
{"case":"assay-crap/flask","tool":"crap","verdict":"PASS","want_rows":10,"got_rows":10}
{"case":"assay-dry/flask","tool":"dry","verdict":"FAIL","want_rows":4,"got_rows":5,"diffs":1,"flakes":0}
`)
	md := filepath.Join(dir, "summary.md")
	if err := reportMain([]string{"-in", in, "-parity", parity, "-md", md}); err != nil {
		t.Fatal(err)
	}
	text, _ := os.ReadFile(md)
	for _, want := range []string{
		"| assay-crap | flask | 2.00 s | 500 ms | 4.00× | 2.00 s | 500 ms | 4.00× | 1 MiB | 1 MiB | 1.00× | 1/1 | 0.0–0.0 | values equal (10 crap rows) |",
		"| assay-dry | flask | 3.00 s | 1.00 s | 3.00× |",
		"| 1 of 4/5 dry rows differ |",
	} {
		if !strings.Contains(string(text), want) {
			t.Errorf("summary lacks %q\n%s", want, text)
		}
	}
}

func expectEq[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %+v, want %+v", what, got, want)
	}
}
