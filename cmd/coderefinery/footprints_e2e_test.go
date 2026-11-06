package main

// End to end: `test --footprints`, `mutate --attribute`, `tests` on
// fixtures/python-footprints (docs/design-footprints.md), on a scratch copy.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/footprint"
)

const footprintSections = `
Test footprints (python branch): 8 tests, 4 findings

Re-tested dependencies: assert the test's own behaviour, or stub the dependency
tests/test_quote.py::test_vip_quote_total re-tests shop.pricing.PricingService/price · 1 kill there, all also made by its own tests (test_negative_totals_are_rejected, test_price_of_nothing_is_zero +1; 100% covered, 3/3 mutants killed)

Only guard of a dependency: move the check down into the dependency's unit tests
tests/test_quote.py::test_shipping_is_free_from_100 is the only guard of shop.pricing.PricingService/shipping for 1 mutant: src/shop/pricing.py:16 >= -> > · its own tests: test_big_orders_ship_free

Same path, same checks: merge or parametrize
tests/test_quote.py::test_three_items_are_counted ~ tests/test_quote.py::test_two_items_are_counted · footprint 1.00 · same 1 kill · target shop.quote.QuoteService/quote

Same assertion in tests sharing a target: parametrize, or keep one
assert QuoteService(PricingService()).quote([100, 100], True… · tests/test_quote.py:6 test_vip_quote_total, tests/test_quote.py:10 test_shipping_is_free_from_100 · target shop.quote.QuoteService/quote
Offenders: 1 test kills nothing, 4 tests are shadowed
`

func TestFootprintsOnThePythonFixture(t *testing.T) {
	if testing.Short() {
		t.Skip("runs pytest and mutants")
	}
	py, _ := filepath.Abs("../../fixtures/python-footprints/.venv/bin/python")
	if err := exec.Command(py, "-c", "import pytest, coverage, pytest_cov").Run(); err != nil {
		t.Skip("fixtures/python-footprints/.venv missing: run fixtures/setup-tests.sh")
	}
	root := copyFixture(t, "python-footprints")
	code, _, stderr := runCapture([]string{"test", "--root", root, "--footprints"}, "v")
	if code != 0 || !strings.Contains(stderr, "python .: pytest 8 passed, 0 failed, 0 skipped (branch coverage, contexts, footprints)\n") ||
		!strings.Contains(stderr, "Wrote "+filepath.Join(root, ".metrics", "tests", "arms.edn")+"\n") {
		t.Fatalf("test --footprints exit %d:\n%s", code, stderr)
	}
	doc, err := footprint.Read(filepath.Join(root, ".metrics", "tests", "python", "footprints.json"))
	if err != nil {
		t.Fatal(err)
	}
	vip := doc.Tests["tests/test_quote.py::test_vip_quote_total"]
	if doc.Granularity != "branch" || len(doc.Tests) != 8 || vip == nil ||
		strings.Join(vip.Covered["src/shop/pricing.py"].Units, " ") != "11>12 16>17 9>11" || len(vip.Targets) != 3 {
		t.Fatalf("footprints.json: %+v", vip)
	}
	arms, _ := os.ReadFile(filepath.Join(root, ".metrics", "tests", "arms.edn"))
	if !strings.Contains(string(arms), `{:file "src/shop/pricing.py" :unit "16>18" :line 16 :granularity "branch" :function "shop.pricing.PricingService/shipping" :decision "if total >= 100" :arm "false" :tests ["tests/test_quote.py::test_three_items_are_counted" "tests/test_quote.py::test_two_items_are_counted"]}`) {
		t.Errorf("arms.edn:\n%s", arms)
	}

	args := []string{"mutate", "--root", root, "--attribute", "--min-timeout", "300"}
	if code, stdout, stderr := runCapture(args, "v"); code != 3 {
		t.Fatalf("mutate --attribute exit %d (the + survivor is expected):\n%s\n%s", code, stdout, stderr)
	}
	code, stdout, stderr := runCapture([]string{"tests", "--root", root}, "v")
	if code != 3 || !strings.HasSuffix(stdout, footprintSections) {
		t.Fatalf("tests exit %d, want 3 and the footprint sections:\n%s\n%s", code, stdout, stderr)
	}
	edn, _ := os.ReadFile(filepath.Join(root, ".metrics", "tests.edn"))
	for _, want := range []string{
		` :footprints {:granularity {"python" "branch"} :tests 8 :thresholds {:own-coverage 0.8 :own-score 0.8 :same-path 0.9} :retested [`,
		`{:test "tests/test_quote.py::test_shipping_is_free_from_100" :function "shop.pricing.PricingService/shipping" :file "src/shop/pricing.py" :mutants ["[\"src/shop/pricing.py\",\"shop.pricing.PricingService\",\"defn/shipping\",`,
	} {
		if !strings.Contains(string(edn), want) {
			t.Errorf("tests.edn lacks %q:\n%s", want, edn)
		}
	}
	// smoke: a plain `test` drops the footprints, and the report is today's
	if code, _, stderr := runCapture([]string{"test", "--root", root}, "v"); code != 0 || strings.Contains(stderr, ", footprints)") || strings.Contains(stderr, "arms.edn") {
		t.Fatalf("plain test exit %d:\n%s", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(root, ".metrics", "tests", "arms.edn")); !os.IsNotExist(err) {
		t.Error("arms.edn is removed with the footprints")
	}
	_, plain, _ := runCapture([]string{"tests", "--root", root}, "v")
	if strings.Contains(plain, "Test footprints") || !strings.HasSuffix(plain, "\nOffenders: 1 test kills nothing, 4 tests are shadowed\n") {
		t.Errorf("without footprints the report is unchanged:\n%s", plain)
	}
}
