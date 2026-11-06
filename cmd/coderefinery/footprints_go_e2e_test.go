package main

// End to end: `test --footprints`, `mutate --attribute`, `tests` on
// fixtures/go-footprints (docs/design-footprints.md), on a scratch copy.

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/selfupdate"
)

// TestMain lets this test binary stand in for coderefinery when it is run
// as a command: the Go footprint wrapper calls os.Executable() back
// (`<exe> test --go-exec ...`). Test flags start with -test.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-") {
		os.Exit(run(os.Args[1:], selfupdate.Binary{Version: "(devel)", Build: selfupdate.Dev}, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

const goFootprintSections = `
Test footprints (go block): 8 tests, 4 findings

Re-tested dependencies: assert the test's own behaviour, or stub the dependency
example.com/shop/quote::TestVIPQuoteTotal re-tests example.com/shop/pricing.Service/Price · 2 kills there, all also made by its own tests (TestNegativeTotalsAreRejected, TestPriceOfNothingIsZero +1; 100% covered, 4/5 mutants killed)

Only guard of a dependency: move the check down into the dependency's unit tests
example.com/shop/quote::TestShippingIsFreeFrom100 is the only guard of example.com/shop/pricing.Service/Shipping for 1 mutant: pricing/pricing.go:28 >= -> > · its own tests: TestBigOrdersShipFree

Same path, same checks: merge or parametrize
example.com/shop/quote::TestThreeItemsAreCounted ~ example.com/shop/quote::TestTwoItemsAreCounted · footprint 1.00 · same 2 kills · target example.com/shop/quote.Service/Quote

Same assertion in tests sharing a target: parametrize, or keep one
if q, _ := New(pricing.New()).Quote([]float64{100, 100}, tru… · quote/quote_test.go:10 TestVIPQuoteTotal, quote/quote_test.go:16 TestShippingIsFreeFrom100 · target example.com/shop/quote.Service/Quote
Offenders: 1 test kills nothing, 4 tests are shadowed
`

// goModuleTests runs every package of the fixture by path: mutate's default
// Go plan runs the mutated package only, and ./... skips the worker's
// linked package dirs, so a quote test could not kill a pricing mutant.
const goModuleTests = `go test -json -count=1 ./pricing ./quote > "$CODEREFINERY_RESULTS"`

func TestFootprintsOnTheGoFixture(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test and mutants")
	}
	root := copyFixture(t, "go-footprints")
	code, _, stderr := runCapture([]string{"test", "--root", root, "--footprints"}, "v")
	if code != 0 || !strings.Contains(stderr, "go .: go 8 passed, 0 failed, 0 skipped (block coverage, footprints)\n") ||
		!strings.Contains(stderr, "Wrote "+filepath.Join(root, ".metrics", "tests", "arms.edn")+"\n") {
		t.Fatalf("test --footprints exit %d:\n%s", code, stderr)
	}
	doc, err := footprint.Read(filepath.Join(root, ".metrics", "tests", "go", "footprints.json"))
	if err != nil {
		t.Fatal(err)
	}
	ship := doc.Tests["example.com/shop/quote::TestShippingIsFreeFrom100"]
	if doc.Granularity != "block" || len(doc.Tests) != 8 || ship == nil ||
		strings.Join(ship.Covered["pricing/pricing.go"].Units, " ") != "13.20-13.52 16.66-17.15 17.2!else 20.2!else 20.2-20.9 23.2-23.19 27.50-28.18 28.18-30.3" ||
		!reflect.DeepEqual(ship.Targets, []footprint.Target{{File: "pricing/pricing.go", Line: 13, Name: "New"}, {File: "quote/quote.go", Line: 16, Name: "New"}, {File: "quote/quote.go", Line: 19, Name: "Quote"}}) {
		t.Fatalf("footprints.json: %+v", ship)
	}
	arms, _ := os.ReadFile(filepath.Join(root, ".metrics", "tests", "arms.edn"))
	if !strings.Contains(string(arms), `{:file "pricing/pricing.go" :unit "28.2!else" :line 28 :granularity "block" :function "example.com/shop/pricing.Service/Shipping" :decision "if total >= 100" :arm "false" :tests ["example.com/shop/quote::TestThreeItemsAreCounted" "example.com/shop/quote::TestTwoItemsAreCounted"]}`) {
		t.Errorf("arms.edn:\n%s", arms)
	}
	if entries, _ := os.ReadDir(filepath.Join(root, "quote")); len(entries) != 2 {
		t.Errorf("nothing is written into the project: %v", entries)
	}

	args := []string{"mutate", "--root", root, "--attribute", "--min-timeout", "300", "--fix-go-coverage", "--test-command", goModuleTests}
	if code, stdout, stderr := runCapture(args, "v"); code != 3 {
		t.Fatalf("mutate --attribute exit %d (survivors are expected):\n%s\n%s", code, stdout, stderr)
	}
	code, stdout, stderr := runCapture([]string{"tests", "--root", root}, "v")
	if code != 3 || !strings.HasSuffix(stdout, goFootprintSections) {
		t.Fatalf("tests exit %d, want 3 and the footprint sections:\n%s\n%s", code, stdout, stderr)
	}
	edn, _ := os.ReadFile(filepath.Join(root, ".metrics", "tests.edn"))
	for _, want := range []string{
		` :footprints {:granularity {"go" "block"} :tests 8 :thresholds {:own-coverage 0.8 :own-score 0.8 :same-path 0.9} :retested [`,
		`{:test "example.com/shop/quote::TestShippingIsFreeFrom100" :function "example.com/shop/pricing.Service/Shipping" :file "pricing/pricing.go" :mutants ["[\"pricing/pricing.go\",\"example.com/shop/pricing.Service\",\"defn/Shipping\",`,
	} {
		if !strings.Contains(string(edn), want) {
			t.Errorf("tests.edn lacks %q:\n%s", want, edn)
		}
	}
	// smoke: a plain `test` drops the footprints, and the report is today's
	if code, _, stderr := runCapture([]string{"test", "--root", root}, "v"); code != 0 || strings.Contains(stderr, ", footprints)") || strings.Contains(stderr, "-coverpkg") {
		t.Fatalf("plain test exit %d:\n%s", code, stderr)
	}
	_, plain, _ := runCapture([]string{"tests", "--root", root}, "v")
	if strings.Contains(plain, "Test footprints") || !strings.HasSuffix(plain, "\nOffenders: 1 test kills nothing, 4 tests are shadowed\n") {
		t.Errorf("without footprints the report is unchanged:\n%s", plain)
	}
}
