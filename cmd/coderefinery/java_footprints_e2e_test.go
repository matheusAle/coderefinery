package main

// End to end: `test --footprints`, `mutate --attribute`, `tests` on
// fixtures/java-footprints (Maven, JUnit 5, JaCoCo; docs/design-footprints.md
// §6d), the Java twin of fixtures/python-footprints, on a scratch copy.

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/footprint"
)

const javaFootprintSections = `
Test footprints (java probe): 8 tests, 4 findings

Re-tested dependencies: assert the test's own behaviour, or stub the dependency
src/test/java/shop/quote/QuoteServiceTest.java::QuoteServiceTest::vipQuoteTotal re-tests shop.pricing.PricingService/price · 3 kills there, all also made by its own tests (negativeTotalsAreRejected, priceOfNothingIsZero +1; 100% covered, 5/5 mutants killed)

Only guard of a dependency: move the check down into the dependency's unit tests
src/test/java/shop/quote/QuoteServiceTest.java::QuoteServiceTest::shippingIsFreeFrom100 is the only guard of shop.pricing.PricingService/shipping for 1 mutant: src/main/java/shop/pricing/PricingService.java:28 >= -> > · its own tests: bigOrdersShipFree

Same path, same checks: merge or parametrize
src/test/java/shop/quote/QuoteServiceTest.java::QuoteServiceTest::threeItemsAreCounted ~ src/test/java/shop/quote/QuoteServiceTest.java::QuoteServiceTest::twoItemsAreCounted · footprint 1.00 · same 1 kill · target shop.quote.QuoteService/quote

Same assertion in tests sharing a target: parametrize, or keep one
assertEquals(180.0, new QuoteService(new PricingService()).q… · src/test/java/shop/quote/QuoteServiceTest.java:14 vipQuoteTotal, src/test/java/shop/quote/QuoteServiceTest.java:19 shippingIsFreeFrom100 · target shop.quote.QuoteService/quote
Offenders: 1 test kills nothing, 4 tests are shadowed
`

// classID is a JaCoCo class id (a CRC64 of the class bytes, which the
// compiler decides): only the probe index after it is asserted.
var classID = regexp.MustCompile(`"[0-9a-f]{16}:`)

// mavenAvailable: mvn and a JDK run outside the repo, as on the scratch copy.
func mavenAvailable(t *testing.T) bool {
	for _, argv := range [][]string{{"mvn", "-v"}, {"javac", "-version"}} {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir = t.TempDir()
		if cmd.Run() != nil {
			return false
		}
	}
	return true
}

func TestFootprintsOnTheJavaFixture(t *testing.T) {
	if testing.Short() {
		t.Skip("runs Maven and mutants")
	}
	if !mavenAvailable(t) {
		t.Skip("Java footprints need mvn and a JDK on PATH (with asdf: ASDF_JAVA_VERSION)")
	}
	root := copyFixture(t, "java-footprints")
	code, _, stderr := runCapture([]string{"test", "--root", root, "--footprints"}, "v")
	if code != 0 || !strings.Contains(stderr, "java .: surefire 8 passed, 0 failed, 0 skipped (branch-count coverage, footprints)\n") ||
		!strings.Contains(stderr, "Wrote "+filepath.Join(root, ".metrics", "tests", "arms.edn")+"\n") {
		t.Fatalf("test --footprints exit %d:\n%s", code, stderr)
	}
	doc, err := footprint.Read(filepath.Join(root, ".metrics", "tests", "java", "footprints.json"))
	if err != nil {
		t.Fatal(err)
	}
	ship := doc.Tests["src/test/java/shop/quote/QuoteServiceTest.java::QuoteServiceTest::shippingIsFreeFrom100"]
	pricing := "src/main/java/shop/pricing/PricingService.java"
	if doc.Granularity != "probe" || len(doc.Tests) != 8 || ship == nil ||
		!reflect.DeepEqual(ship.Covered[pricing].Lines, []int{8, 9, 11, 12, 13, 17, 20, 23, 28, 29}) ||
		classID.ReplaceAllString(`"`+strings.Join(ship.Covered[pricing].Units, `" "`)+`"`, `"`) != `"0" "1" "6" "7"` ||
		!reflect.DeepEqual(ship.Targets, []footprint.Target{{File: "src/main/java/shop/quote/QuoteService.java", Line: 16, Name: "quote"}}) {
		t.Fatalf("footprints.json: %+v", ship)
	}
	arms, _ := os.ReadFile(filepath.Join(root, ".metrics", "tests", "arms.edn"))
	for _, want := range []string{
		`{:file "src/main/java/shop/pricing/PricingService.java" :unit "8" :line 28 :granularity "probe" :function "shop.pricing.PricingService/shipping" :decision "if (total >= 100)" :arm "false" :tests ["src/test/java/shop/quote/QuoteServiceTest.java::QuoteServiceTest::threeItemsAreCounted" "src/test/java/shop/quote/QuoteServiceTest.java::QuoteServiceTest::twoItemsAreCounted"]}`,
		`{:file "src/main/java/shop/quote/QuoteService.java" :unit "4" :line 21 :granularity "probe" :function "shop.quote.QuoteService/quote" :decision "for (double item : items)" :arm "body" :tests [`,
	} {
		if !strings.Contains(classID.ReplaceAllString(string(arms), `"`), want) {
			t.Errorf("arms.edn lacks %s:\n%s", want, arms)
		}
	}
	if entries, _ := os.ReadDir(root); len(entries) != 4 { // pom.xml, src, target, .metrics
		t.Errorf("nothing else is written into the project: %v", entries)
	}

	args := []string{"mutate", "--root", root, "--attribute", "--min-timeout", "300"}
	if code, stdout, stderr := runCapture(args, "v"); code != 3 {
		t.Fatalf("mutate --attribute exit %d (survivors are expected):\n%s\n%s", code, stdout, stderr)
	}
	code, stdout, stderr := runCapture([]string{"tests", "--root", root}, "v")
	if code != 3 || !strings.HasSuffix(stdout, javaFootprintSections) {
		t.Fatalf("tests exit %d, want 3 and the footprint sections:\n%s\n%s", code, stdout, stderr)
	}
	edn, _ := os.ReadFile(filepath.Join(root, ".metrics", "tests.edn"))
	for _, want := range []string{
		` :footprints {:granularity {"java" "probe"} :tests 8 :thresholds {:own-coverage 0.8 :own-score 0.8 :same-path 0.9} :retested [`,
		`{:test "src/test/java/shop/quote/QuoteServiceTest.java::QuoteServiceTest::shippingIsFreeFrom100" :function "shop.pricing.PricingService/shipping" :file "src/main/java/shop/pricing/PricingService.java" :mutants ["[\"src/main/java/shop/pricing/PricingService.java\",\"shop.pricing.PricingService\",\"defn/shipping\",`,
	} {
		if !strings.Contains(string(edn), want) {
			t.Errorf("tests.edn lacks %q:\n%s", want, edn)
		}
	}
	// smoke: a plain `test` drops the footprints and the listener, and the report is today's
	if code, _, stderr := runCapture([]string{"test", "--root", root}, "v"); code != 0 || strings.Contains(stderr, ", footprints)") || strings.Contains(stderr, "coderefineryAgent") {
		t.Fatalf("plain test exit %d:\n%s", code, stderr)
	}
	_, plain, _ := runCapture([]string{"tests", "--root", root}, "v")
	if strings.Contains(plain, "Test footprints") || !strings.HasSuffix(plain, "\nOffenders: 1 test kills nothing, 4 tests are shadowed\n") {
		t.Errorf("without footprints the report is unchanged:\n%s", plain)
	}
}
