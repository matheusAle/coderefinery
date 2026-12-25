package coverage

import (
	"reflect"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/model"
)

func fn(lang, path string, start, end int) model.Function {
	return model.Function{Name: "f", Namespace: "n", Language: lang, Path: path, StartLine: start, EndLine: end}
}

func pct(t *testing.T, b *Bundle, f model.Function) (float64, bool) {
	t.Helper()
	return b.PercentFor(f)
}

func lcovBundle(text string) *Bundle {
	b := NewBundle()
	b.Lcov = ParseLcov(text)
	return b
}

// Ported from upstream tests/test_coverage.py (LCOV / key matching parts)
// and spec-crapper §8.7.
func TestLcovLinePercentAndMissingFile(t *testing.T) {
	b := lcovBundle("SF:src/demo/core.py\nDA:3,1\nDA:4,0\nend_of_record\n")
	if got, ok := pct(t, b, fn("python", "src/demo/core.py", 3, 4)); !ok || got != 50.0 {
		t.Fatalf("got %v %v, want 50", got, ok)
	}
	if _, ok := pct(t, b, fn("python", "src/demo/other.py", 3, 4)); ok {
		t.Fatal("missing file must be nil")
	}
}

func TestLcovBranchesWinWhenTheSpanHasThem(t *testing.T) {
	rec := ParseLcov("SF:a.py\nDA:2,1\nDA:3,1\nBRDA:3,0,0,1\nBRDA:3,0,1,-\nend_of_record\n").Records["a.py"]
	if !reflect.DeepEqual(rec.Lines, map[int]Hits{2: {1, 1}, 3: {1, 1}}) || !reflect.DeepEqual(rec.Branches, map[int]Hits{3: {1, 2}}) {
		t.Fatalf("record %+v", rec)
	}
	b := lcovBundle("SF:a.py\nDA:2,1\nDA:3,1\nBRDA:3,0,0,1\nBRDA:3,0,1,-\nend_of_record\n")
	if got, _ := pct(t, b, fn("python", "a.py", 2, 3)); got != 50.0 {
		t.Fatalf("branch percent %v", got)
	}
	b = lcovBundle("SF:a.py\nDA:2,1\nDA:3,0\nBRDA:8,0,0,1\nBRDA:8,0,1,0\nend_of_record\n")
	if got, _ := pct(t, b, fn("python", "a.py", 2, 3)); got != 50.0 {
		t.Fatalf("branchless span keeps lines: %v", got)
	}
}

func TestLcovWithoutEndOfRecordAndRepeatedSF(t *testing.T) {
	o := ParseLcov("SF:a.clj\nDA:1,1\nSF:b.clj\nDA:2,0\n")
	if !reflect.DeepEqual(o.Keys, []string{"a.clj", "b.clj"}) || o.Records["a.clj"].Lines[1] != (Hits{1, 1}) || o.Records["b.clj"].Lines[2] != (Hits{0, 1}) {
		t.Fatalf("parsed %+v", o)
	}
	o = ParseLcov("SF:a\nDA:1,1\nend_of_record\nSF:b\nend_of_record\nSF:a\nDA:9,0\nend_of_record\n")
	if !reflect.DeepEqual(o.Keys, []string{"a", "b"}) || len(o.Records["a"].Lines) != 1 || o.Records["a"].Lines[9] != (Hits{0, 1}) {
		t.Fatalf("repeated SF must replace in place: %+v", o.Records["a"])
	}
}

func TestSelectKey(t *testing.T) {
	cases := []struct {
		keys  []string
		src   string
		bound [][]string
		want  string
	}{
		{[]string{"other.go", "board.go"}, "board.go", nil, "board.go"},
		{[]string{"other/proj/src/a.go", "proj/src/a.go"}, "src/a.go", nil, "proj/src/a.go"},
		{[]string{"proj/a.go", "other/a.go"}, "a.go", nil, ""},
		{[]string{"a/b/main.go", "b/main.go"}, "b/main.go", nil, "b/main.go"},
		{[]string{"a/b/main.go"}, "b/main.go", [][]string{{"b", "main.go"}, {"a", "b", "main.go"}}, ""},
		{[]string{"a/b/main.go"}, "a/b/main.go", [][]string{{"b", "main.go"}, {"a", "b", "main.go"}}, "a/b/main.go"},
		{[]string{"board.go"}, "cmd/board.go", [][]string{{"cmd", "board.go"}}, "board.go"},
		{[]string{"board.go"}, "cmd/board.go", [][]string{{"cmd", "board.go"}, {"other", "board.go"}}, ""},
		{[]string{"proj/src/demo/core.clj"}, "src/demo/core.clj", nil, "proj/src/demo/core.clj"},
	}
	for _, c := range cases {
		got, _ := SelectKey(c.keys, c.src, c.bound)
		if got != c.want {
			t.Errorf("SelectKey(%v, %q) = %q, want %q", c.keys, c.src, got, c.want)
		}
	}
}

func TestNormalizePath(t *testing.T) {
	if got := NormalizePath("file:./src//demo/core.clj"); got != "src/demo/core.clj" {
		t.Errorf("got %q", got)
	}
	if got := NormalizePath("%2E%2Fsrc%2Fcore.clj"); got != "src/core.clj" {
		t.Errorf("got %q", got)
	}
}

func TestSplitLinesMatchesPython(t *testing.T) {
	got := SplitLines("a\nb\r\nc\rd\x0be\x1cf g\n")
	want := []string{"a", "b", "c", "d", "e", "f", "g"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
}

func TestPercentHelpers(t *testing.T) {
	if Percent(0, 0) != 0.0 || PercentForRange(map[int]Hits{}, 1, 3) != 0.0 || PercentForRange(map[int]Hits{1: {1, 1}}, 4, 5) != 0.0 {
		t.Fatal("zero totals score 0.0")
	}
	if Percent(3, 4) != 75.0 {
		t.Fatal("3 of 4 is 75%")
	}
}

// A Go profile as measure stores it: covered statements per block.
func TestGoProfile(t *testing.T) {
	b := NewBundle()
	b.GoProfile = &GoProfile{Keys: []string{"github.com/acme/demo/board.go"}, Segments: map[string][]Segment{
		"github.com/acme/demo/board.go": {{Start: 4, End: 6, Statements: 2, Hits: 1}, {Start: 8, End: 9, Statements: 1, Hits: 0}}}}
	if got, _ := pct(t, b, fn("go", "board.go", 4, 6)); got != 100.0 {
		t.Errorf("4-6 = %v", got)
	}
	if got, _ := pct(t, b, fn("go", "board.go", 8, 9)); got != 0.0 {
		t.Errorf("8-9 = %v", got)
	}
	if got, ok := pct(t, b, fn("go", "board.go", 10, 12)); !ok || got != 0.0 {
		t.Errorf("no overlap = %v %v", got, ok)
	}
	if _, ok := pct(t, b, fn("go", "other.go", 1, 2)); ok {
		t.Error("other.go must be nil")
	}
}

// JaCoCo method counters as measure stores them (instruction counts).
func TestJacoco(t *testing.T) {
	b := NewBundle()
	b.Jacoco = Jacoco{"demo.pkg.Board#place": {{1, 3, 4}}, "demo.pkg.Board#bad": {{0, 2, 0}}, "demo.pkg.Board$Inner#tick": {{0, 5, 9}}}
	if got, _ := b.PercentFor(model.Function{Name: "place", Namespace: "demo.pkg.Board", Language: "java", StartLine: 4}); got != 75.0 {
		t.Errorf("place = %v", got)
	}
	if got, _ := b.PercentFor(model.Function{Name: "tick", Namespace: "demo.pkg.Board$Inner", Language: "java", StartLine: 9}); got != 100.0 {
		t.Errorf("tick = %v", got)
	}
}
