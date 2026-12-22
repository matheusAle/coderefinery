package coverage

import (
	"bytes"
	"encoding/json"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The samples under testdata/llvm are real `cargo llvm-cov report --json`
// and `--lcov` output of fixtures/rust-exec-lines (cargo-llvm-cov 0.9.1,
// rust 1.99.1), paths rewritten to /build/rust-exec-lines:
//   - shapes: the shapes suite (cargo nextest run -p shapes);
//   - other: the other suite after it, in the same target dir: the report
//     maps shapes' binaries too, which other never ran (every count 0);
//   - stale: shapes run again after a feature build and an edit that moved
//     classify and everything below it down 7 lines: the report maps the
//     feature build's binary, compiled from the old lines;
//   - branch: the shapes suite with --branch.

const fixtureLib = "/build/rust-exec-lines/shapes/src/lib.rs"

// daRecords is a report's DA records: file -> line -> count.
func daRecords(t *testing.T, name string) map[string]map[int]int {
	t.Helper()
	out := map[string]map[int]int{}
	var file string
	for _, line := range strings.Split(string(llvmSample(t, name)), "\n") {
		if f, ok := strings.CutPrefix(line, "SF:"); ok {
			file = f
			out[file] = map[int]int{}
		}
		if da, ok := strings.CutPrefix(line, "DA:"); ok {
			n, c, _ := strings.Cut(da, ",")
			ln, _ := strconv.Atoi(n)
			count, _ := strconv.Atoi(c)
			out[file][ln] = count
		}
	}
	return out
}

func llvmSample(t *testing.T, name string) []byte {
	t.Helper()
	return sample(t, "../llvm/"+name)
}

// exportSegments is the file-level segments llvm-cov wrote, and the
// regions of every record mapping each file.
func exportSegments(t *testing.T, name string) (map[string][]llvmSegment, map[string][]llvmRegion) {
	t.Helper()
	var doc struct {
		Data []struct {
			Files []struct {
				Filename string  `json:"filename"`
				Segments [][]any `json:"segments"`
			} `json:"files"`
			Functions []llvmFunction `json:"functions"`
		} `json:"data"`
	}
	if err := json.Unmarshal(llvmSample(t, name), &doc); err != nil {
		t.Fatal(err)
	}
	segs, regions := map[string][]llvmSegment{}, map[string][]llvmRegion{}
	for _, f := range doc.Data[0].Files {
		for _, s := range f.Segments {
			segs[f.Filename] = append(segs[f.Filename], llvmSegment{at: [2]int{int(s[0].(float64)), int(s[1].(float64))},
				count: int(s[2].(float64)), hasCount: s[3].(bool), entry: s[4].(bool), gapRgn: s[5].(bool)})
		}
	}
	for _, fn := range doc.Data[0].Functions {
		for _, r := range fn.Regions {
			name := fn.Filenames[r[5]]
			regions[name] = append(regions[name], llvmRegion{start: [2]int{r[0], r[1]}, end: [2]int{r[2], r[3]}, count: r[4], kind: r[7]})
		}
	}
	return segs, regions
}

func TestSegmentsAreTheOnesLlvmCovBuildsFromTheSameRegions(t *testing.T) {
	for _, name := range []string{"shapes.json", "other.json", "stale.json", "branch.json"} {
		segs, regions := exportSegments(t, name)
		if len(segs) < 2 {
			t.Fatalf("%s: %d files", name, len(segs))
		}
		for file, want := range segs {
			if got := llvmSegments(regions[file]); !reflect.DeepEqual(got, want) {
				t.Errorf("%s %s segments\n got %v\nwant %v", name, file, got, want)
			}
		}
	}
}

func TestLinesAreLcovsDARecordsNotEveryLineOfARegion(t *testing.T) {
	for _, name := range []string{"shapes", "other", "stale", "branch"} {
		segs, _ := exportSegments(t, name+".json")
		da := daRecords(t, name+".lcov")
		for file, s := range segs {
			if got := llvmLines(s); !reflect.DeepEqual(got, da[file]) {
				t.Errorf("%s %s lines\n got %v\nwant %v", name, file, got, da[file])
			}
		}
	}
}

// sortedKeys is the lines of a line -> count map, ascending.
func sortedKeys(m map[int]int) []int {
	out := make([]int, 0, len(m))
	for l := range m {
		out = append(out, l)
	}
	sort.Ints(out)
	return out
}

func TestReadLlvmUnitsReportsLlvmCovsOwnLinesWithTheirCounts(t *testing.T) {
	files, err := ReadLlvmUnits(bytes.NewReader(llvmSample(t, "shapes.json")), nil)
	if err != nil {
		t.Fatal(err)
	}
	lib := files[fixtureLib]
	if lib == nil {
		t.Fatalf("no %s in %v", fixtureLib, files)
	}
	if want := daRecords(t, "shapes.lcov")[fixtureLib]; !reflect.DeepEqual(lib.Lines, want) {
		t.Fatalf("lines\n got %v\nwant %v", lib.Lines, want)
	}
	// the derived struct Mark and enum Stray (lines 5-19) hold no line
	for _, l := range sortedKeys(lib.Lines) {
		if l >= 5 && l <= 19 {
			t.Errorf("line %d of a #[derive] type is executable", l)
		}
	}
	// smoke: classify's else arm (26-29, one multi-line expression) ran once, unused (60-68) never
	if lib.Lines[27] != 1 || lib.Lines[61] != 0 || len(lib.Lines) != 52 {
		t.Errorf("counts: line 27 %d, line 61 %d, %d lines", lib.Lines[27], lib.Lines[61], len(lib.Lines))
	}
}

// entriesOf is a report's function entries per file, as LlvmStarts: where
// the source each record was built from holds a function.
func entriesOf(t *testing.T, name string, shift int) LlvmStarts {
	t.Helper()
	var doc llvmExport
	if err := json.Unmarshal(llvmSample(t, name), &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string]map[[2]int]bool{}
	for _, fn := range doc.Data[0].Functions {
		for file, at := range llvmEntries(fn) {
			if out[file] == nil {
				out[file] = map[[2]int]bool{}
			}
			if at[0] >= 21 {
				at[0] += shift
			}
			out[file][at] = true
		}
	}
	return func(file string) map[[2]int]bool { return out[file] }
}

// withoutInstance is a report without the records of one crate instance.
func withoutInstance(t *testing.T, name, instance string) []byte {
	t.Helper()
	var doc llvmExport
	if err := json.Unmarshal(llvmSample(t, name), &doc); err != nil {
		t.Fatal(err)
	}
	var kept []llvmFunction
	for _, fn := range doc.Data[0].Functions {
		if llvmInstance(fn.Name) != instance {
			kept = append(kept, fn)
		}
	}
	doc.Data[0].Functions = kept
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// The stale binary's classify sits 7 lines up, at a line the new file holds
// a doc comment on: a record of a crate instance the run did not execute
// whose entry is no run instance's and no function start of the current
// source is another version's, and is not read.
func TestReadLlvmUnitsLeavesOutAStaleBinarysRecords(t *testing.T) {
	stale, err := ReadLlvmUnits(bytes.NewReader(llvmSample(t, "stale.json")), nil)
	if err != nil {
		t.Fatal(err)
	}
	fresh, _ := ReadLlvmUnits(bytes.NewReader(llvmSample(t, "shapes.json")), nil)
	want := map[int]int{}
	for l, n := range fresh[fixtureLib].Lines {
		if l >= 21 {
			l += 7
		}
		want[l] = n
	}
	if got := stale[fixtureLib].Lines; !reflect.DeepEqual(got, want) {
		t.Fatalf("stale report, lines\n got %v\nwant %v", got, want)
	}
	// llvm-cov's own LCOV of that report counts both versions
	if da := daRecords(t, "stale.lcov")[fixtureLib]; len(da) <= len(want) || da[21] != 0 {
		t.Errorf("the stale LCOV should hold the old classify at line 21: %d lines", len(da))
	}
	// no instance of the report ran: the current source's starts tell the
	// stale binary apart; without them its records are kept (nothing to
	// tell them by)
	only := withoutInstance(t, "stale.json", "Csm0r5uWCKZJ_6shapes")
	told, err := ReadLlvmUnits(bytes.NewReader(only), entriesOf(t, "shapes.json", 7))
	if err != nil {
		t.Fatal(err)
	}
	if u := told[fixtureLib]; u != nil {
		t.Errorf("the stale binary alone, told by the source: %v", u.Lines)
	}
	kept, _ := ReadLlvmUnits(bytes.NewReader(only), nil)
	if u := kept[fixtureLib]; u == nil || u.Lines[21] != 0 {
		t.Errorf("smoke: without the source the stale records stay: %+v", u)
	}
}

// other's report maps shapes through the binaries the shapes suite left,
// which other never ran: current code, every count 0. They are read: the
// same entries as the source's, so the file's units and lines are the ones
// a run of shapes reports (an affected run that executes one binary keeps
// the universe of a full run).
func TestReadLlvmUnitsKeepsTheCurrentCodeOfBinariesTheRunDidNotRun(t *testing.T) {
	for _, starts := range []LlvmStarts{nil, entriesOf(t, "shapes.json", 0)} {
		files, err := ReadLlvmUnits(bytes.NewReader(llvmSample(t, "other.json")), starts)
		if err != nil {
			t.Fatal(err)
		}
		shapes, _ := ReadLlvmUnits(bytes.NewReader(llvmSample(t, "shapes.json")), nil)
		lib := files[fixtureLib]
		if lib == nil || !reflect.DeepEqual(sortedKeys(lib.Lines), sortedKeys(shapes[fixtureLib].Lines)) || len(lib.Regions) != len(shapes[fixtureLib].Regions) {
			t.Fatalf("other's shapes lines %v", lib)
		}
		for l, n := range lib.Lines {
			if n != 0 {
				t.Errorf("line %d ran %d times in other", l, n)
			}
		}
	}
}

func TestLlvmInstanceIsTheCrateRootWithItsDisambiguator(t *testing.T) {
	for name, want := range map[string]string{
		"_RNvCsm0r5uWCKZJ_6shapes8classify":               "Csm0r5uWCKZJ_6shapes",
		"_RNvNtCsgefNqTuQKDr_6shapes5testss_10classifies": "CsgefNqTuQKDr_6shapes",
		"_RNvMs_Cs1_7ub_demoNtB4_6Sample3run":             "Cs1_7ub_demo",
		"_ZN6shapes8classify17h0123456789abcdefE":         "",
		"main": "",
	} {
		if got := llvmInstance(name); got != want {
			t.Errorf("llvmInstance(%q) = %q, want %q", name, got, want)
		}
	}
	if !regexp.MustCompile(`^C`).MatchString(llvmInstance("_RNvCs1_7ub_demo6choose")) {
		t.Error("smoke: a v0 name has an instance")
	}
}

func TestReadLlvmUnitsReadsTheBranchesOfTheRunsRecords(t *testing.T) {
	files, err := ReadLlvmUnits(bytes.NewReader(llvmSample(t, "branch.json")), nil)
	if err != nil {
		t.Fatal(err)
	}
	lib := files[fixtureLib]
	if len(lib.Branches) != 2 {
		t.Fatalf("branches %v", lib.Branches)
	}
	for span, n := range lib.Branches {
		if span[0] != 22 && span[0] != 43 || n[0]+n[1] == 0 {
			t.Errorf("branch %v %v", span, n)
		}
	}
	if want := daRecords(t, "branch.lcov")[fixtureLib]; !reflect.DeepEqual(lib.Lines, want) {
		t.Errorf("lines with --branch\n got %v\nwant %v", lib.Lines, want)
	}
}
