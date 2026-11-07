package main

// End to end: `test --footprints`, `mutate --attribute`, `tests` on
// fixtures/rust-footprints (docs/design-footprints.md §6d), on a scratch copy.

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/footprint"
)

const rustFootprintSections = `
Test footprints (rust region): 8 tests, 4 findings

Re-tested dependencies: assert the test's own behaviour, or stub the dependency
tests/quote.rs::vip_quote_total re-tests shop::pricing::PricingService/price · 1 kill there, all also made by its own tests (negative_totals_are_rejected, price_of_nothing_is_zero +1; 100% covered, 2/2 mutants killed)

Only guard of a dependency: move the check down into the dependency's unit tests
tests/quote.rs::shipping_is_free_from_100 is the only guard of shop::pricing::PricingService/shipping for 1 mutant: src/pricing.rs:23 >= -> > · its own tests: big_orders_ship_free

Same path, same checks: merge or parametrize
tests/quote.rs::three_items_are_counted ~ tests/quote.rs::two_items_are_counted · footprint 1.00 · same 1 kill · target shop::quote::QuoteService/quote

Same assertion in tests sharing a target: parametrize, or keep one
assert_eq!(QuoteService::new(PricingService::new()).quote(&[… · tests/quote.rs:6 vip_quote_total, tests/quote.rs:11 shipping_is_free_from_100 · target shop::quote::QuoteService/quote
Offenders: 2 tests kill nothing, 3 tests are shadowed
`

// rustToolchainMissing names the first tool the Rust collector needs that
// is not installed, "" when all are.
func rustToolchainMissing() string {
	for _, tool := range []string{"cargo", "cargo-nextest", "cargo-llvm-cov"} {
		if _, err := exec.LookPath(tool); err != nil {
			return tool
		}
	}
	if _, _, err := footprint.FindRustTools("."); err != nil {
		return "llvm-tools-preview (" + err.Error() + ")"
	}
	return ""
}

func TestFootprintsOnTheRustFixture(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the fixture crate and runs mutants")
	}
	if missing := rustToolchainMissing(); missing != "" {
		t.Skip("the Rust footprint collector needs " + missing)
	}
	root := copyFixture(t, "rust-footprints")
	if shared, ok := os.LookupEnv("CARGO_TARGET_DIR"); ok { // the builds go with the scratch copy
		_ = os.Unsetenv("CARGO_TARGET_DIR")
		t.Cleanup(func() { _ = os.Setenv("CARGO_TARGET_DIR", shared) })
	}
	code, _, stderr := runCapture([]string{"test", "--root", root, "--footprints"}, "v")
	if code != 0 || !strings.Contains(stderr, "rust .: nextest 8 passed, 0 failed, 0 skipped (region coverage, footprints)\n") ||
		!strings.Contains(stderr, "Wrote "+filepath.Join(root, ".metrics", "tests", "arms.edn")+"\n") {
		t.Fatalf("test --footprints exit %d:\n%s", code, stderr)
	}
	doc, err := footprint.Read(filepath.Join(root, ".metrics", "tests", "rust", "footprints.json"))
	if err != nil {
		t.Fatal(err)
	}
	ship := doc.Tests["tests/quote.rs::shipping_is_free_from_100"]
	if doc.Granularity != "region" || doc.Files["src/pricing.rs"].Granularity != "branch" || len(doc.Tests) != 8 || ship == nil ||
		strings.Join(ship.Covered["src/pricing.rs"].Units, " ") != "10:5-10:6 12:5-12:70 13:12-13:23 13:12-13:23#f 15:9-15:10 16:12-16:15 16:12-16:15#f 18:9-18:10 19:9-19:18 20:5-20:6 22:5-22:46 23:12-23:26 23:12-23:26#t 24:20-24:23 27:5-27:6 8:5-8:25 9:9-9:41" ||
		!reflect.DeepEqual(ship.Targets, []footprint.Target{{File: "src/pricing.rs", Line: 8, Name: "new"}, {File: "src/quote.rs", Line: 15, Name: "new"}, {File: "src/quote.rs", Line: 19, Name: "quote"}}) {
		t.Fatalf("footprints.json: %+v", ship)
	}
	if unit := doc.Tests["shop::pricing::tests::vip_customers_get_their_rate"]; unit == nil ||
		!reflect.DeepEqual(unit.Targets, []footprint.Target{{File: "src/pricing.rs", Line: 12, Name: "price"}}) {
		t.Errorf("unit test: %+v", unit)
	}
	arms, _ := os.ReadFile(filepath.Join(root, ".metrics", "tests", "arms.edn"))
	for _, want := range []string{
		`{:file "src/pricing.rs" :unit "23:12-23:26#f" :line 23 :granularity "branch" :function "shop::pricing::PricingService/shipping" :decision "if total >= 100.0" :arm "false" :tests ["tests/quote.rs::three_items_are_counted" "tests/quote.rs::two_items_are_counted"]}`,
		`{:file "src/pricing.rs" :unit "25:9-25:10" :line 25 :granularity "region" :function "shop::pricing::PricingService/shipping" :decision "if total >= 100.0" :arm "false" :tests ["tests/quote.rs::three_items_are_counted" "tests/quote.rs::two_items_are_counted"]}`,
	} {
		if !strings.Contains(string(arms), want) {
			t.Errorf("arms.edn lacks %s:\n%s", want, arms)
		}
	}
	for dir, n := range map[string]int{"src": 3, "tests": 1} {
		if entries, _ := os.ReadDir(filepath.Join(root, dir)); len(entries) != n {
			t.Errorf("nothing is written into the project's %s: %v", dir, entries)
		}
	}

	args := []string{"mutate", "--root", root, "--attribute", "--min-timeout", "300", "--max-workers", "2"}
	if code, stdout, stderr := runCapture(args, "v"); code != 3 {
		t.Fatalf("mutate --attribute exit %d (survivors are expected):\n%s\n%s", code, stdout, stderr)
	}
	code, stdout, stderr := runCapture([]string{"tests", "--root", root}, "v")
	if code != 3 || !strings.HasSuffix(stdout, rustFootprintSections) {
		t.Fatalf("tests exit %d, want 3 and the footprint sections:\n%s\n%s", code, stdout, stderr)
	}
	edn, _ := os.ReadFile(filepath.Join(root, ".metrics", "tests.edn"))
	if !strings.Contains(string(edn), ` :footprints {:granularity {"rust" "region"} :tests 8 :thresholds {:own-coverage 0.8 :own-score 0.8 :same-path 0.9} :retested [`) {
		t.Errorf("tests.edn:\n%s", edn)
	}

	// a cfg(...) runner may apply to the host: one profile per test binary
	config := filepath.Join(root, ".cargo", "config.toml")
	if err := os.MkdirAll(filepath.Dir(config), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte("[target.'cfg(all())']\nrunner = \"env\"\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runCapture([]string{"test", "--root", root, "--footprints"}, "v"); code != 0 {
		t.Fatalf("per binary exit %d:\n%s", code, stderr)
	}
	doc, _ = footprint.Read(filepath.Join(root, ".metrics", "tests", "rust", "footprints.json"))
	two, three := doc.Tests["tests/quote.rs::two_items_are_counted"], doc.Tests["tests/quote.rs::vip_quote_total"]
	if !strings.HasSuffix(doc.Tool, "(a profile per test binary: the cargo config sets a runner in [target.'cfg(all())'])") || len(doc.Tests) != 8 ||
		two == nil || three == nil || !reflect.DeepEqual(two.Covered, three.Covered) || len(two.Covered["src/quote.rs"].Units) == 0 {
		t.Errorf("per binary: %s %+v", doc.Tool, two)
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	// smoke: a plain `test` drops the footprints, and the report is today's
	if code, _, stderr := runCapture([]string{"test", "--root", root}, "v"); code != 0 || strings.Contains(stderr, ", footprints)") || !strings.Contains(stderr, "cargo llvm-cov nextest") {
		t.Fatalf("plain test exit %d:\n%s", code, stderr)
	}
	_, plain, _ := runCapture([]string{"tests", "--root", root}, "v")
	if strings.Contains(plain, "Test footprints") || !strings.HasSuffix(plain, "\nOffenders: 2 tests kill nothing, 3 tests are shadowed\n") {
		t.Errorf("without footprints the report is unchanged:\n%s", plain)
	}
}
