package main

import (
	"reflect"
	"testing"
)

func f(v float64) *float64 { return &v }

func crapValues(rows ...CrapRow) Values { return Values{Tool: "crap", Crap: rows} }

func expectDiffs(t *testing.T, got []Diff, want ...Diff) {
	t.Helper()
	if len(want) == 0 {
		want = nil
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("diffs:\n  got  %v\n  want %v", got, want)
	}
}

func TestCrapIsExactAtUpstreamsFourPlaces(t *testing.T) {
	want := crapValues(CrapRow{NS: "shop.reports", Name: "_grade", CC: 6, Coverage: f(10.0), Crap: f(32.244)})
	sameAfterRounding := crapValues(CrapRow{NS: "shop.reports", Name: "_grade", CC: 6, Coverage: f(10.00004), Crap: f(32.24404)})
	expectDiffs(t, Compare(want, sameAfterRounding, Tolerance{}))

	seeded := crapValues(CrapRow{NS: "shop.reports", Name: "_grade", CC: 7, Coverage: f(10.0), Crap: f(32.2441)})
	expectDiffs(t, Compare(want, seeded, Tolerance{}),
		Diff{Kind: "value", Key: "shop.reports _grade", Field: "cc", Want: "6", Got: "7"},
		Diff{Kind: "value", Key: "shop.reports _grade", Field: "crap", Want: "32.244", Got: "32.2441"})
}

func TestFloatTolReplacesRoundingButNeverExcusesComplexity(t *testing.T) {
	want := crapValues(CrapRow{NS: "n", Name: "f", CC: 6, Coverage: f(10.0), Crap: f(32.244)})
	got := crapValues(CrapRow{NS: "n", Name: "f", CC: 7, Coverage: f(10.0009), Crap: f(32.2449)})
	expectDiffs(t, Compare(want, got, Tolerance{FloatTol: 1e-3}),
		Diff{Kind: "value", Key: "n f", Field: "cc", Want: "6", Got: "7"})
	expectDiffs(t, Compare(want, got, Tolerance{FloatTol: 1e-4}),
		Diff{Kind: "value", Key: "n f", Field: "cc", Want: "6", Got: "7"},
		Diff{Kind: "value", Key: "n f", Field: "coverage", Want: "10", Got: "10.0009"},
		Diff{Kind: "value", Key: "n f", Field: "crap", Want: "32.244", Got: "32.2449"})
}

func TestNoCoverageIsNilAndDiffersFromZero(t *testing.T) {
	want := crapValues(CrapRow{NS: "n", Name: "f", CC: 2})
	expectDiffs(t, Compare(want, crapValues(CrapRow{NS: "n", Name: "f", CC: 2}), Tolerance{}))
	expectDiffs(t, Compare(want, crapValues(CrapRow{NS: "n", Name: "f", CC: 2, Coverage: f(0), Crap: f(6)}), Tolerance{FloatTol: 100}),
		Diff{Kind: "value", Key: "n f", Field: "coverage", Want: "nil", Got: "0"},
		Diff{Kind: "value", Key: "n f", Field: "crap", Want: "nil", Got: "6"})
}

func TestMissingAndExtraRowsAreNamed(t *testing.T) {
	want := crapValues(CrapRow{NS: "a", Name: "kept", CC: 1, Coverage: f(100), Crap: f(1)}, CrapRow{NS: "a", Name: "lost", CC: 2, Coverage: f(50), Crap: f(2.5)})
	got := crapValues(CrapRow{NS: "a", Name: "kept", CC: 1, Coverage: f(100), Crap: f(1)}, CrapRow{NS: "a", Name: "new", CC: 1, Coverage: f(0), Crap: f(2)})
	expectDiffs(t, Compare(want, got, Tolerance{}),
		Diff{Kind: "missing", Key: "a lost", Want: "cc=2 coverage=50 crap=2.5"},
		Diff{Kind: "extra", Key: "a new", Got: "cc=1 coverage=0 crap=2"})
}

func TestRepeatedKeysCompareAsAMultisetInAnyOrder(t *testing.T) {
	a := CrapRow{NS: "routes", Name: "GET /users", CC: 2, Coverage: f(50), Crap: f(2.5)}
	b := CrapRow{NS: "routes", Name: "GET /users", CC: 3, Coverage: f(100), Crap: f(3)}
	expectDiffs(t, Compare(crapValues(a, b), crapValues(b, a), Tolerance{}))
	c := b
	c.Coverage, c.Crap = f(0), f(12)
	expectDiffs(t, Compare(crapValues(a, b), crapValues(c, a), Tolerance{}),
		Diff{Kind: "value", Key: "routes GET /users (#2)", Field: "coverage", Want: "100", Got: "0"},
		Diff{Kind: "value", Key: "routes GET /users (#2)", Field: "crap", Want: "3", Got: "12"})
}

func TestDryPairsIgnoreSideOrderAndCompareScoresAtTwelvePlaces(t *testing.T) {
	l, r := Span{"src/stats.ts", 1, 11}, Span{"src/stats.ts", 13, 23}
	want := Values{Tool: "dry", Dry: []DryPair{NewDryPair(l, r, 0.821428571429)}}
	expectDiffs(t, Compare(want, Values{Tool: "dry", Dry: []DryPair{NewDryPair(r, l, 23.0/28.0)}}, Tolerance{}))
	expectDiffs(t, Compare(want, Values{Tool: "dry", Dry: []DryPair{NewDryPair(r, l, 0.821428571428)}}, Tolerance{}),
		Diff{Kind: "value", Key: "src/stats.ts:1-11 | src/stats.ts:13-23", Field: "score", Want: "0.821428571429", Got: "0.821428571428"})
	other := NewDryPair(l, Span{"src/stats.ts", 25, 35}, 1)
	expectDiffs(t, Compare(want, Values{Tool: "dry", Dry: []DryPair{want.Dry[0], other}}, Tolerance{}),
		Diff{Kind: "extra", Key: "src/stats.ts:1-11 | src/stats.ts:25-35", Got: "score=1"})
}

func mutant(start int, outcome string, timeout bool) Mutant {
	return Mutant{File: "calc.go", NS: "example.com/ubfix", Form: "defn/Clamp", Start: start, End: start + 1, Original: "<", Replacement: "<=", Outcome: outcome, Timeout: timeout}
}

func TestMutantOutcomesAreComparedPerSite(t *testing.T) {
	want := Values{Tool: "mutate", Mutants: []Mutant{mutant(10, Killed, false), mutant(20, Survived, false), mutant(30, Uncovered, false)}}
	expectDiffs(t, Compare(want, Values{Tool: "mutate", Mutants: []Mutant{mutant(30, Uncovered, false), mutant(20, Survived, false), mutant(10, Killed, false)}}, Tolerance{}))
	got := Values{Tool: "mutate", Mutants: []Mutant{mutant(10, Survived, false), mutant(20, Survived, false), mutant(31, Uncovered, false)}}
	expectDiffs(t, Compare(want, got, Tolerance{}),
		Diff{Kind: "value", Key: `calc.go example.com/ubfix defn/Clamp [10,11) "<"->"<="`, Field: "outcome", Want: "killed", Got: "survived"},
		Diff{Kind: "missing", Key: `calc.go example.com/ubfix defn/Clamp [30,31) "<"->"<="`, Want: "outcome=uncovered"},
		Diff{Kind: "extra", Key: `calc.go example.com/ubfix defn/Clamp [31,32) "<"->"<="`, Got: "outcome=uncovered"})
}

func TestTimeoutFlakesAreExcusedOnlyWhenAskedAndOnlyForTimeouts(t *testing.T) {
	want := Values{Tool: "mutate", Mutants: []Mutant{mutant(10, Survived, false), mutant(20, Survived, false)}}
	got := Values{Tool: "mutate", Mutants: []Mutant{mutant(10, Killed, true), mutant(20, Killed, false)}}
	key := func(s int) string {
		return Compare(Values{Tool: "mutate", Mutants: []Mutant{mutant(s, Killed, false)}}, Values{Tool: "mutate"}, Tolerance{})[0].Key
	}

	strict := Compare(want, got, Tolerance{})
	expectDiffs(t, strict,
		Diff{Kind: "value", Key: key(10), Field: "outcome", Want: "survived", Got: "killed"},
		Diff{Kind: "value", Key: key(20), Field: "outcome", Want: "survived", Got: "killed"})

	lenient := Compare(want, got, Tolerance{TimeoutFlakes: true})
	expectDiffs(t, lenient,
		Diff{Kind: "flake", Key: key(10), Field: "outcome", Want: "survived", Got: "killed"},
		Diff{Kind: "value", Key: key(20), Field: "outcome", Want: "survived", Got: "killed"})
	if !Failing(lenient) || Failing(lenient[:1]) {
		t.Fatalf("Failing: a flake alone must pass, a real kill must fail")
	}
}
