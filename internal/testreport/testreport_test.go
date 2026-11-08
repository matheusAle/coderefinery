package testreport

import (
	"math"
	"reflect"
	"testing"

	"github.com/matheusAle/coderefinery/internal/testresult"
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
