package testreport

import (
	"fmt"
	"math"
	"reflect"
	"sort"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/testresult"
)

func TestLevelOfPathsAndNames(t *testing.T) {
	cases := map[string]Level{
		"tests/e2e/test_checkout.py":              E2E,
		"cypress/checkout.cy.ts":                  E2E,
		"src/cart.e2e.test.ts":                    E2E,
		"tests/test_cart_e2e.py":                  E2E,
		"tests/api/test_users.py":                 API,
		"tests/test_api_users.py":                 API,
		"pkg/users_api_test.go":                   API,
		"src/users.api.spec.ts":                   API,
		"tests/integration/test_checkout.py":      Integration,
		"src/test/java/com/x/CheckoutIT.java":     Integration,
		"src/test/java/com/x/CheckoutITCase.java": Integration,
		"pricing/checkout_integration_test.go":    Integration,
		"tests/test_integration_db.py":            Integration,
		"crate/tests/checkout.rs":                 Integration,
		"test/unit/pricing.test.ts":               Unit,
		"src/pricing.unit.test.ts":                Unit,
		"Tests/Unit/PricingTest.php":              Unit,
	}
	for file, want := range cases {
		if got, ok := LevelOf(file); !ok || got != want {
			t.Errorf("%s: %q %v, want %q", file, got, ok, want)
		}
	}
	for _, file := range []string{"tests/test_pricing.py", "pricing/pricing_test.go", "src/test/java/com/x/SplitTest.java", "", "example.com/m/p"} {
		if got, ok := LevelOf(file); ok {
			t.Errorf("%s is inferred, got %q", file, got)
		}
	}
}

// matrix: mutants 0..n-1, kills per test id.
func matrix(n int, kills map[string][]int, levels map[string]string) *Matrix {
	m := &Matrix{Kills: map[string][]int{}, Unattributed: map[string]int{}, Flaky: map[string]bool{}, Attributed: true}
	for i := 0; i < n; i++ {
		m.Mutants = append(m.Mutants, Mutant{ID: string(rune('a' + i)), Namespace: "ns", Form: "defn/f", Killed: true})
	}
	for id, ks := range kills {
		m.Kills[id] = ks
		for _, k := range ks {
			m.Mutants[k].KilledBy = append(m.Mutants[k].KilledBy, id)
		}
		file := levels[id]
		m.Tests = append(m.Tests, testresult.Case{ID: id, Base: id, File: file, Locator: file, Name: id})
	}
	return m
}

func byID(rows []Row) map[string]Row {
	out := map[string]Row{}
	for _, r := range rows {
		out[r.ID] = r
	}
	return out
}

func TestCoverTieBreaksLevelThenDurationThenID(t *testing.T) {
	files := map[string]string{"u1": "tests/unit/a.py", "u2": "tests/unit/b.py", "i": "tests/integration/c.py", "e": "tests/e2e/d.py"}
	// u1, u2 and i kill the same {0,1}; e kills {0,1,2}: e has a unique kill
	m := matrix(3, map[string][]int{"u1": {0, 1}, "u2": {0, 1}, "i": {0, 1}, "e": {0, 1, 2}}, files)
	rows := byID(Analyze(m, map[string]float64{"u1": 0.5, "u2": 0.1, "i": 0.01}))
	if !rows["e"].InCover || rows["e"].Unique != 1 || rows["e"].Kills != 3 {
		t.Fatalf("e: %+v", rows["e"])
	}
	for _, id := range []string{"u1", "u2", "i"} {
		if rows[id].InCover || !reflect.DeepEqual(rows[id].ShadowedBy, []string{"e"}) || !rows[id].Offender() {
			t.Errorf("%s: %+v", id, rows[id])
		}
	}
	// without e the unit tests win over the faster integration test; then the shorter unit
	m = matrix(2, map[string][]int{"u1": {0, 1}, "u2": {0, 1}, "i": {0, 1}}, files)
	rows = byID(Analyze(m, map[string]float64{"u1": 0.5, "u2": 0.1, "i": 0.01}))
	if !rows["u2"].InCover || rows["u2"].Offender() || rows["u1"].InCover || rows["i"].InCover ||
		!reflect.DeepEqual(rows["i"].ShadowedBy, []string{"u2"}) {
		t.Fatalf("level then duration: %+v", rows)
	}
	// equal durations (and missing ones = +Inf) fall back to the ID
	rows = byID(Analyze(m, nil))
	if !rows["u1"].InCover || rows["u2"].InCover || !reflect.DeepEqual(rows["u2"].ShadowedBy, []string{"u1"}) || rows["u1"].Duration != math.Inf(1) {
		t.Fatalf("ID tie-break: %+v", rows)
	}
}

func TestShadowedRowsCanBeDeletedWithoutLosingKills(t *testing.T) {
	m := matrix(4, map[string][]int{"a": {0, 1}, "b": {2, 3}, "c": {1, 2}, "d": {}, "f": {3}}, nil)
	m.Flaky["f"] = true
	rows := byID(Analyze(m, nil))
	if !reflect.DeepEqual(rows["c"].ShadowedBy, []string{"a", "b"}) || rows["c"].Unique != 0 {
		t.Fatalf("c: %+v", rows["c"])
	}
	if rows["d"].Kills != 0 || !rows["d"].Offender() || rows["d"].LevelInferred != true || rows["d"].Level != Unit {
		t.Fatalf("d: %+v", rows["d"])
	}
	if r := rows["f"]; !r.Flaky || r.Offender() || r.InCover {
		t.Fatalf("flaky rows stay out of the math: %+v", r)
	}
	if rows["b"].Unique != 1 { // 2 is shared with c; 3 only with the flaky f, which does not count
		t.Fatalf("b unique %d", rows["b"].Unique)
	}
	kept := map[int]bool{}
	for _, r := range rows {
		if !r.Offender() && !r.Flaky {
			for _, k := range r.kills {
				kept[k] = true
			}
		}
	}
	if len(kept) != 4 {
		t.Fatalf("deleting the offenders lost kills: %v", kept)
	}
}

// Benchmark v0.2.0, finding 4: two equivalent tests (the same kills) were
// judged by their JUnit durations, which jitter between runs, so which one
// was shadowed flipped (commons-cli testBuilderGet / testBuilderBuild, bytes'
// allocator test copies). Close durations, swapped either way and in any
// row order, never flip the verdict: the id decides. A clearly shorter one
// (more than 2x and more than 50 ms) still wins, and a known duration beats
// an unknown one.
func TestCloseDurationsNeverDecideATie(t *testing.T) {
	files := map[string]string{"testBuilderBuild": "src/test/OptionTest.java", "testBuilderGet": "src/test/OptionTest.java", "other": "src/test/OtherTest.java"}
	kills := map[string][]int{"testBuilderBuild": {0, 1}, "testBuilderGet": {0, 1}, "other": {1}}
	want := []string{
		"other: shadowed by [testBuilderBuild], kills=1 unique=0 copies=[] offender=true",
		"testBuilderBuild: cover, kills=2 unique=0 copies=[] offender=false",
		"testBuilderGet: shadowed by [testBuilderBuild], kills=2 unique=0 copies=[] offender=true",
	}
	close := [][2]float64{{0.001, 0.002}, {0.010, 0.030}, {0.020, 0.069}, {0.100, 0.190}, {0.300, 0.500}, {1.0, 1.04}}
	for _, d := range close {
		for _, swap := range []bool{false, true} {
			a, b := d[0], d[1]
			if swap {
				a, b = b, a
			}
			durations := map[string]float64{"testBuilderBuild": a, "testBuilderGet": b, "other": 0.001}
			for range 8 { // matrix() adds the tests in map order: the scan order varies too
				if got := verdicts(Analyze(matrix(2, kills, files), durations)); !reflect.DeepEqual(got, want) {
					t.Fatalf("durations %v: got\n%q\nwant\n%q", durations, got, want)
				}
			}
		}
	}
	// smoke: a clearly shorter duration (> 2x and > 50 ms) decides the tie
	got := byID(Analyze(matrix(2, kills, files), map[string]float64{"testBuilderBuild": 0.2, "testBuilderGet": 0.01}))
	if !got["testBuilderGet"].InCover || got["testBuilderBuild"].InCover || !reflect.DeepEqual(got["testBuilderBuild"].ShadowedBy, []string{"testBuilderGet"}) {
		t.Fatalf("a clearly shorter test wins: %q", verdicts(Analyze(matrix(2, kills, files), map[string]float64{"testBuilderBuild": 0.2, "testBuilderGet": 0.01})))
	}
	// a known duration is clearly shorter than an unknown one
	got = byID(Analyze(matrix(2, kills, files), map[string]float64{"testBuilderGet": 0.5, "other": 0.001}))
	if !got["testBuilderGet"].InCover || !reflect.DeepEqual(got["testBuilderBuild"].ShadowedBy, []string{"testBuilderGet"}) {
		t.Fatalf("known beats unknown: %+v", got)
	}
}

// Chains of close durations are judged as a pool: a is clearly shorter than
// c, but b is close to both; the shortest sets the bar, so b and a tie (the
// id decides) whatever order the rows are scanned in.
func TestTiedUnitsArePooledByTheShortestDuration(t *testing.T) {
	kills := map[string][]int{"a": {0}, "b": {0}, "c": {0}}
	durations := map[string]float64{"a": 0.010, "b": 0.055, "c": 0.120}
	for range 16 {
		rows := byID(Analyze(matrix(1, kills, nil), durations))
		if !rows["a"].InCover || rows["b"].InCover || rows["c"].InCover {
			t.Fatalf("pool {a, b} (c is clearly longer than a), smallest id a: %q", verdicts(Analyze(matrix(1, kills, nil), durations)))
		}
	}
	durations = map[string]float64{"a": 0.120, "b": 0.055, "c": 0.010}
	for range 16 {
		rows := byID(Analyze(matrix(1, kills, nil), durations))
		if !rows["b"].InCover || rows["a"].InCover || rows["c"].InCover {
			t.Fatalf("pool {b, c} (a is clearly longer than c), smallest id b: %q", verdicts(Analyze(matrix(1, kills, nil), durations)))
		}
	}
}

// verdicts is each row as "id: cover|shadowed by X|zero-kill, unique=N
// copies=[...]", sorted by id: the whole judgement of a matrix.
func verdicts(rows []Row) []string {
	var out []string
	for _, r := range rows {
		v := "cover"
		switch {
		case r.ZeroKill():
			v = "zero-kill"
		case len(r.ShadowedBy) > 0:
			v = fmt.Sprintf("shadowed by %v", r.ShadowedBy)
		case !r.InCover:
			v = "kept, not in the cover"
		}
		out = append(out, fmt.Sprintf("%s: %s, kills=%d unique=%d copies=%v offender=%v", r.ID, v, r.Kills, r.Unique, r.Copies, r.Offender()))
	}
	sort.Strings(out)
	return out
}

// design-monorepo §7: one test file run by two suites of a project gives
// two ids (" @unit", " @dom") that kill the same mutants. Judged as two
// tests, the covering set's tie between them is broken by a clearly shorter
// duration, so which copy is shadowed flips with the timings of the run (a
// gate failed on it with nothing changed). Judged as one test (Matrix.Copies) neither
// copy shadows the other whatever the durations, the kill only they make
// is unique, and another test their union covers is shadowed by both.
func TestCopiesOfOneTestNeverShadowEachOther(t *testing.T) {
	kills := map[string][]int{"p @unit": {0, 1}, "p @dom": {0, 1}, "q": {1}}
	fast := map[string]float64{"p @unit": 0.01, "p @dom": 0.2, "q": 0.5}
	slow := map[string]float64{"p @unit": 0.2, "p @dom": 0.01, "q": 0.5}

	// the flip, as two tests
	two := matrix(2, kills, nil)
	if a, b := verdicts(Analyze(two, fast)), verdicts(Analyze(two, slow)); reflect.DeepEqual(a, b) {
		t.Fatalf("as two tests the tie should follow the durations: %q", a)
	}

	one := matrix(2, kills, nil)
	one.Copies = map[string]string{"p @unit": "web\x00p", "p @dom": "web\x00p"}
	want := []string{
		"p @dom: cover, kills=2 unique=1 copies=[p @unit] offender=false",
		"p @unit: cover, kills=2 unique=1 copies=[p @dom] offender=false",
		"q: shadowed by [p @dom p @unit], kills=1 unique=0 copies=[] offender=true",
	}
	for i, d := range []map[string]float64{fast, slow, nil, fast, slow} {
		if got := verdicts(Analyze(one, d)); !reflect.DeepEqual(got, want) {
			t.Fatalf("run %d: got\n%q\nwant\n%q", i, got, want)
		}
	}
	// smoke: the copies' rows are both in the cover, and nothing of theirs is an offender
	for _, r := range Analyze(one, slow) {
		if r.ID != "q" && (!r.InCover || r.Offender() || len(r.ShadowedBy) != 0) {
			t.Fatalf("%s: %+v", r.ID, r)
		}
	}
}

// A copy that kills nothing while another copy kills is no zero-kill; when
// every copy kills nothing, each copy is; a test shadowed by another test
// is shadowed in each of its copies.
func TestCopiesAreZeroKillAndShadowedOnlyAsOneTest(t *testing.T) {
	m := matrix(3, map[string][]int{"z @unit": {2}, "z @dom": {}, "n @unit": {}, "n @dom": {}, "s @unit": {0}, "s @dom": {0}, "big": {0, 1}}, nil)
	m.Copies = map[string]string{"z @unit": "web\x00z", "z @dom": "web\x00z", "n @unit": "web\x00n", "n @dom": "web\x00n",
		"s @unit": "web\x00s", "s @dom": "web\x00s"}
	want := []string{
		"big: cover, kills=2 unique=1 copies=[] offender=false",
		"n @dom: zero-kill, kills=0 unique=0 copies=[n @unit] offender=true",
		"n @unit: zero-kill, kills=0 unique=0 copies=[n @dom] offender=true",
		"s @dom: shadowed by [big], kills=1 unique=0 copies=[s @unit] offender=true",
		"s @unit: shadowed by [big], kills=1 unique=0 copies=[s @dom] offender=true",
		"z @dom: cover, kills=0 unique=0 copies=[z @unit] offender=false",
		"z @unit: cover, kills=1 unique=1 copies=[z @dom] offender=false",
	}
	got := verdicts(Analyze(m, nil))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}
	// smoke: deleting every offender keeps every kill
	kept := map[int]bool{}
	for _, r := range Analyze(m, nil) {
		if !r.Offender() {
			for _, k := range r.KillIndices() {
				kept[k] = true
			}
		}
	}
	if !reflect.DeepEqual(kept, map[int]bool{0: true, 1: true, 2: true}) {
		t.Fatalf("kept kills %v", kept)
	}
}
