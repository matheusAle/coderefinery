package main

// End to end: `test --footprints`, `mutate --attribute`, `tests` on
// fixtures/ts-footprints (Vitest, coverage-v8: the V8 hook) and
// fixtures/js-footprints (Jest: the Istanbul hook), the JS twins of
// fixtures/python-footprints (docs/design-footprints.md §8).

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/footprint"
)

func jsFootprintSections(quote, lib, pricing string, line, vipLine, shipLine int) string {
	return `
Test footprints (typescript branch): 8 tests, 4 findings

Re-tested dependencies: assert the test's own behaviour, or stub the dependency
` + quote + `vip quote total re-tests ` + lib + `pricing.PricingService/price · 3 kills there, all also made by its own tests (negative totals are rejected, price of nothing is zero +1; 100% covered, 5/5 mutants killed)

Only guard of a dependency: move the check down into the dependency's unit tests
` + quote + `shipping is free from 100 is the only guard of ` + lib + `pricing.PricingService/shipping for 1 mutant: ` + pricing + `:` + strconv.Itoa(line) + ` >= -> > · its own tests: big orders ship free

Same path, same checks: merge or parametrize
` + quote + `three items are counted ~ ` + quote + `two items are counted · footprint 1.00 · same 2 kills · target ` + lib + `quote.QuoteService/quote

Same assertion in tests sharing a target: parametrize, or keep one
expect(new QuoteService(new PricingService(0.9)).quote([100,… · ` + strings.TrimSuffix(quote, "::") + `:` + strconv.Itoa(vipLine) + ` vip quote total, ` + strings.TrimSuffix(quote, "::") + `:` + strconv.Itoa(shipLine) + ` shipping is free from 100 · target ` + lib + `quote.QuoteService/quote
Offenders: 1 test kills nothing, 4 tests are shadowed
`
}

func TestFootprintsOnTheJSFixtures(t *testing.T) {
	if testing.Short() {
		t.Skip("runs vitest/jest and mutants")
	}
	for _, c := range []struct {
		fixture, runner, quote, lib, pricing, quoteFile, vipUnits string
		line, vipLine, shipLine                                   int
	}{
		{"ts-footprints", "vitest", "test/quote.test.ts::", "", "src/pricing.ts", "src/quote.ts", "if@16#0.0 if@6#0.1 if@9#0.0", 16, 6, 10},
		{"js-footprints", "jest", "__tests__/quote.test.js::", "lib.", "lib/pricing.js", "lib/quote.js", "if@11#0.0 if@18#0.0 if@8#0.1", 18, 5, 9},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			if _, err := os.Stat(filepath.Join("..", "..", "fixtures", c.fixture, "node_modules")); err != nil {
				t.Skip("node_modules missing: run fixtures/setup-tests.sh")
			}
			pinAsdfNode(t)
			root := copyFixture(t, c.fixture, "node_modules")
			code, _, stderr := runCapture([]string{"test", "--root", root, "--footprints"}, "v")
			if code != 0 || !strings.Contains(stderr, "typescript .: "+c.runner+" 8 passed, 0 failed, 0 skipped (branch coverage, footprints)\n") ||
				!strings.Contains(stderr, "Wrote "+filepath.Join(root, ".metrics", "tests", "arms.edn")+"\n") {
				t.Fatalf("test --footprints exit %d:\n%s", code, stderr)
			}
			doc, err := footprint.Read(filepath.Join(root, ".metrics", "tests", "typescript", "footprints.json"))
			if err != nil {
				t.Fatal(err)
			}
			vip := doc.Tests[c.quote+"vip quote total"]
			if doc.Granularity != "branch" || doc.Targets != "function" || len(doc.Tests) != 8 || vip == nil ||
				strings.Join(vip.Covered[c.pricing].Units, " ") != c.vipUnits || len(vip.Targets) != 3 {
				t.Fatalf("footprints.json: %+v", vip)
			}
			if names := []string{vip.Targets[0].Name, vip.Targets[1].Name, vip.Targets[2].Name}; strings.Join(names, " ") != "constructor constructor quote" ||
				vip.Targets[2].File != c.quoteFile {
				t.Errorf("targets %+v", vip.Targets)
			}
			arms, _ := os.ReadFile(filepath.Join(root, ".metrics", "tests", "arms.edn"))
			want := `{:file "` + c.pricing + `" :unit "if@` + strconv.Itoa(c.line) + `#0.1" :line ` + strconv.Itoa(c.line) + ` :granularity "branch" :function "` + c.lib + `pricing.PricingService/shipping" :decision "if (total >= 100)" :arm "false" :tests ["` + c.quote + `three items are counted" "` + c.quote + `two items are counted"]}`
			if !strings.Contains(string(arms), want) {
				t.Errorf("arms.edn lacks %s:\n%s", want, arms)
			}

			args := []string{"mutate", "--root", root, "--attribute", "--min-timeout", "300"}
			if code, stdout, stderr := runCapture(args, "v"); code != 3 {
				t.Fatalf("mutate --attribute exit %d (the >= -> > survivor is expected):\n%s\n%s", code, stdout, stderr)
			}
			code, stdout, stderr := runCapture([]string{"tests", "--root", root}, "v")
			if want := jsFootprintSections(c.quote, c.lib, c.pricing, c.line, c.vipLine, c.shipLine); code != 3 || !strings.HasSuffix(stdout, want) {
				t.Fatalf("tests exit %d, want 3 and the footprint sections:\n%s\nwant suffix:%s\n%s", code, stdout, want, stderr)
			}
			edn, _ := os.ReadFile(filepath.Join(root, ".metrics", "tests.edn"))
			if !strings.Contains(string(edn), ` :footprints {:granularity {"typescript" "branch"} :tests 8 :thresholds {:own-coverage 0.8 :own-score 0.8 :same-path 0.9} :retested [`) {
				t.Errorf("tests.edn:\n%s", edn)
			}
			// smoke: a plain `test` drops the footprints and the report is today's
			if code, _, stderr := runCapture([]string{"test", "--root", root}, "v"); code != 0 || strings.Contains(stderr, ", footprints)") {
				t.Fatalf("plain test exit %d:\n%s", code, stderr)
			}
			_, plain, _ := runCapture([]string{"tests", "--root", root}, "v")
			if strings.Contains(plain, "Test footprints") || !strings.HasSuffix(plain, "\nOffenders: 1 test kills nothing, 4 tests are shadowed\n") {
				t.Errorf("without footprints the report is unchanged:\n%s", plain)
			}
		})
	}
}
