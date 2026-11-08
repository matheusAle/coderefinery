package main

// End to end: `coderefinery measure --per-test --mutants=all` then
// `coderefinery refine` on scratch copies of the fixtures the old `tests`
// e2e tests used (tests_e2e_test.go, *footprints*_e2e_test.go): the same
// rows and the same footprint findings, now read from the store.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

type refineDoc struct {
	Command  string `json:"command"`
	Sections struct {
		Kills struct {
			Rows  string `json:"rows"`
			Tests []struct {
				ID            string   `json:"id"`
				File          string   `json:"file"`
				Level         string   `json:"level"`
				LevelInferred bool     `json:"level_inferred"`
				Kills         int      `json:"kills"`
				Unique        int      `json:"unique"`
				Fns           int      `json:"fns"`
				Runs          int      `json:"runs"`
				Cases         int      `json:"cases"`
				InCover       bool     `json:"in_cover"`
				ShadowedBy    []string `json:"shadowed_by"`
			} `json:"tests"`
			ZeroKill   int `json:"zero_kill"`
			Shadowed   int `json:"shadowed"`
			Killed     int `json:"killed"`
			Attributed int `json:"attributed"`
		} `json:"kills"`
		Footprints struct {
			Granularity map[string]string `json:"granularity"`
			Tests       int               `json:"tests"`
		} `json:"footprints"`
	} `json:"sections"`
	Findings []struct {
		Kind   string          `json:"kind"`
		Key    string          `json:"key"`
		Short  string          `json:"short"`
		File   string          `json:"file"`
		Status string          `json:"status"`
		Detail json.RawMessage `json:"detail"`
	} `json:"findings"`
	NotJudged []struct{ Section, Reason string } `json:"not_judged"`
}

type refined struct {
	code         int
	text, stderr string
	doc          refineDoc
}

// refineRun runs refine twice (text, then --json) with the same args.
func refineRun(t *testing.T, root string, args ...string) refined {
	t.Helper()
	code, text, stderr := runCapture(append([]string{"refine", "--root", root}, args...), "v0.0.0-test")
	jcode, raw, _ := runCapture(append([]string{"refine", "--root", root, "--json"}, args...), "v0.0.0-test")
	r := refined{code: code, text: text, stderr: stderr}
	if err := json.Unmarshal([]byte(raw), &r.doc); err != nil {
		t.Fatalf("refine --json: %v\n%s\n%s", err, raw, stderr)
	}
	if jcode != code || r.doc.Command != "refine" {
		t.Fatalf("text exit %d, json exit %d, command %q", code, jcode, r.doc.Command)
	}
	return r
}

// measureForRefine stores every layer refine reads: --per-test and every
// mutant (--min-timeout: a mutant cold in its worker under load must not be
// "killed by <timeout>").
func measureForRefine(t *testing.T, root string, extra ...string) {
	t.Helper()
	m := measureRun(t, root, append([]string{"--per-test", "--mutants=all", "--min-timeout", "300"}, extra...)...)
	if m.code != 0 {
		t.Fatalf("measure exit %d:\n%s\n%s", m.code, m.stdout, m.stderr)
	}
}

// row is the kills row id (fails when absent).
func (r refined) row(t *testing.T, id string) (kills, unique int, level string, inCover bool, shadowedBy []string) {
	t.Helper()
	var ids []string
	for _, row := range r.doc.Sections.Kills.Tests {
		if row.ID == id {
			sb := append([]string(nil), row.ShadowedBy...)
			sort.Strings(sb)
			return row.Kills, row.Unique, row.Level, row.InCover, sb
		}
		ids = append(ids, row.ID)
	}
	t.Fatalf("no row %s in %v", id, ids)
	return
}

// expectKillRow is tests_e2e_test.go's expectRow over refine's JSON.
func expectKillRow(t *testing.T, r refined, id string, kills, unique int, level string, inCover bool, shadowedBy ...string) {
	t.Helper()
	k, u, l, c, sb := r.row(t, id)
	sort.Strings(shadowedBy)
	if k != kills || u != unique || l != level || c != inCover || strings.Join(sb, " ") != strings.Join(shadowedBy, " ") {
		t.Errorf("%s: kills=%d unique=%d level=%s cover=%v shadowed=%v; want kills=%d unique=%d level=%s cover=%v shadowed=%v",
			id, k, u, l, c, sb, kills, unique, level, inCover, shadowedBy)
	}
}

// squeeze makes table padding one two-space gap, so a row is asserted
// whatever the other rows' widths are.
func squeeze(s string) string { return wideGap.ReplaceAllString(s, "  ") }

var wideGap = regexp.MustCompile(`  +`)

func (r refined) keys(kind string) []string {
	var out []string
	for _, f := range r.doc.Findings {
		if f.Kind == kind {
			out = append(out, strings.TrimPrefix(f.Key, kind+":"))
		}
	}
	sort.Strings(out)
	return out
}

func TestRefineOnThePythonTestsFixture(t *testing.T) {
	if testing.Short() {
		t.Skip("runs pytest and mutants")
	}
	root := copyFixture(t, "python-tests")
	needPython(t, root)
	gitRoot(t, root)
	measureForRefine(t, root)
	res := refineRun(t, root)
	const unit = "tests/unit/test_pricing.py::"
	const irrelevant = "tests/test_smoke.py::test_price_returns_a_number"
	const shadowed = "tests/integration/test_checkout.py::test_checkout_gold_member"
	if res.code != 3 {
		t.Fatalf("refine exit %d, want 3:\n%s\n%s", res.code, res.text, res.stderr)
	}
	expectKillRow(t, res, irrelevant, 0, 0, "unit", false)
	expectKillRow(t, res, shadowed, 2, 0, "integration", false, unit+"test_tier_rate[gold]", unit+"test_price_applies_the_rate")
	expectKillRow(t, res, unit+"test_tier_rate[silver]", 1, 1, "unit", true)
	expectKillRow(t, res, unit+"test_tier_rate[gold]", 1, 0, "unit", true)
	expectKillRow(t, res, unit+"test_price_applies_the_rate", 2, 1, "unit", true)
	expectKillRow(t, res, unit+"test_coupon_subtracts", 2, 1, "unit", true)
	for _, row := range res.doc.Sections.Kills.Tests {
		switch row.ID {
		case irrelevant:
			if !row.LevelInferred || row.Runs != 1 {
				t.Errorf("irrelevant test: inferred=%v runs=%d (its footprint runs price)", row.LevelInferred, row.Runs)
			}
		case shadowed:
			if row.Runs != 4 || row.Fns != 2 {
				t.Errorf("integration test runs %d fns, kills in %d forms", row.Runs, row.Fns)
			}
		}
	}
	if got := res.keys("zero-kill"); !reflect.DeepEqual(got, []string{irrelevant}) {
		t.Errorf("zero-kill %v", got)
	}
	if got := res.keys("shadowed"); !reflect.DeepEqual(got, []string{shadowed}) {
		t.Errorf("shadowed %v", got)
	}
	// smoke: the text says the same as the old report
	for _, want := range []string{
		"Kills: 8 tests, 8 killed mutants (8 attributed) · 1 kills nothing, 1 shadowed\n",
		irrelevant + "                   0       0    0  unit~        (no kills; runs 1 fn)\n",
		"billing.pricing defn/price      unit 3 (test_price_applies_the_rate, test_price_of_nothing_is_zero) · integration 1 (test_checkout_gold_member)  keep unit; integration adds no kills here\n",
	} {
		if !strings.Contains(squeeze(res.text), squeeze(want)) {
			t.Errorf("text lacks %q:\n%s", want, res.text)
		}
	}

	// --group: the parametrized cases collapse onto test_tier_rate
	grouped := refineRun(t, root, "--group", "--only", "kills")
	expectKillRow(t, grouped, unit+"test_tier_rate", 2, 1, "unit", true)
	if grouped.code != 3 || grouped.doc.Sections.Kills.Rows != "test" || strings.Contains(grouped.text, "[gold]") {
		t.Errorf("--group exit %d:\n%s", grouped.code, grouped.text)
	}
}

func TestRefineOnTheGoTestsFixture(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test and mutants")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go on PATH")
	}
	root := copyFixture(t, "go-tests")
	gitRoot(t, root)
	measureForRefine(t, root)
	res := refineRun(t, root)
	const p = "example.com/gotests/pricing::"
	if res.code != 3 {
		t.Fatalf("refine exit %d, want 3:\n%s\n%s", res.code, res.text, res.stderr)
	}
	expectKillRow(t, res, p+"TestPriceReturnsANumber", 0, 0, "unit", false)
	expectKillRow(t, res, p+"TestCheckoutGoldMember", 2, 0, "integration", false, p+"TestTierRate/gold", p+"TestPriceAppliesTheRate")
	expectKillRow(t, res, p+"TestTierRate/silver", 1, 1, "unit", true)
	expectKillRow(t, res, p+"TestCouponNeverGoesNegative", 2, 1, "unit", true)
	for _, row := range res.doc.Sections.Kills.Tests {
		if row.ID == p+"TestTierRate" {
			t.Error("a parent test is never a row")
		}
		if row.ID == p+"TestPriceReturnsANumber" && (!row.LevelInferred || row.File != "pricing/pricing_test.go") {
			t.Errorf("irrelevant go test: %+v", row)
		}
	}
	for _, want := range []string{
		"Kills: 8 tests, 8 killed mutants (8 attributed) · 1 kills nothing, 1 shadowed\n",
		// the store names Go functions by import path (the old mutate EDN said "pricing")
		"example.com/gotests/pricing defn/TierRate  unit 2 (TestTierRate/gold, TestTierRate/silver) · integration 1 (TestCheckoutGoldMember)  keep unit; integration adds no kills here\n",
	} {
		if !strings.Contains(squeeze(res.text), squeeze(want)) {
			t.Errorf("text lacks %q:\n%s", want, res.text)
		}
	}
}

func TestRefineOnTheNodeTestsFixtures(t *testing.T) {
	if testing.Short() {
		t.Skip("runs vitest/jest and mutants")
	}
	for _, c := range []struct{ fixture, dir, unit, ns, form string }{
		{"ts-tests", "test", "test/unit/pricing.test.ts::", "pricing", "tierRate"},
		{"js-jest-tests", "__tests__", "__tests__/unit/pricing.test.js::", "lib.pricing", "tierRate"},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			if _, err := os.Stat(filepath.Join("..", "..", "fixtures", c.fixture, "node_modules")); err != nil {
				t.Skip("node_modules missing: run fixtures/setup-tests.sh")
			}
			pinAsdfNode(t)
			root := copyFixture(t, c.fixture, "node_modules")
			gitRoot(t, root)
			measureForRefine(t, root)
			res := refineRun(t, root)
			ext := filepath.Ext(strings.TrimSuffix(c.unit, "::"))
			irrelevant := c.dir + "/smoke.test" + ext + "::price returns a number"
			shadowed := c.dir + "/integration/checkout.test" + ext + "::checks out a gold member"
			if res.code != 3 {
				t.Fatalf("refine exit %d, want 3:\n%s\n%s", res.code, res.text, res.stderr)
			}
			expectKillRow(t, res, irrelevant, 0, 0, "unit", false)
			expectKillRow(t, res, shadowed, 2, 0, "integration", false, c.unit+"tierRate::rate for gold", c.unit+"price::applies the rate")
			expectKillRow(t, res, c.unit+"tierRate::rate for silver", 1, 1, "unit", true)
			expectKillRow(t, res, c.unit+"applyCoupon::subtracts", 2, 1, "unit", true)
			for _, want := range []string{
				"Kills: 8 tests, 8 killed mutants (8 attributed) · 1 kills nothing, 1 shadowed\n",
				c.ns + " defn/" + c.form + "  unit 2 (rate for gold, rate for silver) · integration 1 (checks out a gold member)  keep unit; integration adds no kills here\n",
			} {
				if !strings.Contains(squeeze(res.text), squeeze(want)) {
					t.Errorf("text lacks %q:\n%s", want, res.text)
				}
			}
		})
	}
}

// footprintParity: the old `tests` footprint sections (the *_e2e_test.go
// constants) as refine findings: each line is one finding's detail, in a
// section headed "Footprints: <granularity>: 8 tests, 4 findings", and the
// offender counts are the old footer's.
func footprintParity(t *testing.T, res refined, old string) {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(old), "\n")
	header := strings.TrimPrefix(lines[0], "Test footprints (")
	gran, counts, _ := strings.Cut(header, "): ")
	if want := "Footprints: " + gran + ": " + counts + "\n"; !strings.Contains(res.text, want) {
		t.Errorf("text lacks %q:\n%s", want, res.text)
	}
	n := 0
	for _, l := range lines[1:] {
		if l == "" || strings.HasSuffix(l, "the dependency") || strings.HasSuffix(l, "unit tests") || strings.HasSuffix(l, "or parametrize") ||
			strings.HasSuffix(l, "or keep one") {
			continue
		}
		if strings.HasPrefix(l, "Offenders: ") {
			var zero, shadowed int
			fields := strings.Fields(l)
			zero, shadowed = atoi(t, fields[1]), atoi(t, fields[len(fields)-4])
			if res.doc.Sections.Kills.ZeroKill != zero || res.doc.Sections.Kills.Shadowed != shadowed {
				t.Errorf("offenders: %d zero-kill, %d shadowed; old report: %s", res.doc.Sections.Kills.ZeroKill, res.doc.Sections.Kills.Shadowed, l)
			}
			continue
		}
		n++
		if !strings.Contains(res.text, "  "+l+"\n") {
			t.Errorf("no footprint finding prints %q:\n%s", l, res.text)
		}
	}
	got := len(res.keys("retested")) + len(res.keys("only-guard")) + len(res.keys("same-path")) + len(res.keys("same-assertion"))
	if got != n || n != 4 {
		t.Errorf("%d footprint findings, the old report had %d", got, n)
	}
}

func atoi(t *testing.T, s string) int {
	t.Helper()
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			t.Fatalf("not a number: %q", s)
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func TestRefineFootprintsOnThePythonFixture(t *testing.T) {
	if testing.Short() {
		t.Skip("runs pytest and mutants")
	}
	root := copyFixture(t, "python-footprints")
	needPython(t, root)
	gitRoot(t, root)
	measureForRefine(t, root)
	res := refineRun(t, root)
	if res.code != 3 {
		t.Fatalf("refine exit %d:\n%s\n%s", res.code, res.text, res.stderr)
	}
	footprintParity(t, res, footprintSections)
	if g := res.doc.Sections.Footprints.Granularity; !reflect.DeepEqual(g, map[string]string{"python": "branch"}) || res.doc.Sections.Footprints.Tests != 8 {
		t.Errorf("footprints section %+v", res.doc.Sections.Footprints)
	}
	// keys are line-free and stable (§4.3)
	if got := res.keys("only-guard"); !reflect.DeepEqual(got, []string{"tests/test_quote.py::test_shipping_is_free_from_100|src/shop/pricing.py#shop.pricing.PricingService/shipping"}) {
		t.Errorf("only-guard keys %v", got)
	}
	// --only footprints judges that section alone; footprint findings are advice: exit 0
	if only := refineRun(t, root, "--only", "footprints"); only.code != 0 || len(only.doc.Findings) != 4 {
		t.Errorf("--only footprints exit %d, %d findings", only.code, len(only.doc.Findings))
	}
}

func TestRefineFootprintsOnTheGoFixture(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test and mutants")
	}
	root := copyFixture(t, "go-footprints")
	gitRoot(t, root)
	measureForRefine(t, root)
	res := refineRun(t, root)
	if res.code != 3 {
		t.Fatalf("refine exit %d:\n%s\n%s", res.code, res.text, res.stderr)
	}
	footprintParity(t, res, goFootprintSections)
}

func TestRefineFootprintsOnTheJSFixtures(t *testing.T) {
	if testing.Short() {
		t.Skip("runs vitest/jest and mutants")
	}
	for _, c := range []struct {
		fixture, quote, lib, pricing string
		line, vipLine, shipLine      int
	}{
		{"ts-footprints", "test/quote.test.ts::", "", "src/pricing.ts", 16, 6, 10},
		{"js-footprints", "__tests__/quote.test.js::", "lib.", "lib/pricing.js", 18, 5, 9},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			if _, err := os.Stat(filepath.Join("..", "..", "fixtures", c.fixture, "node_modules")); err != nil {
				t.Skip("node_modules missing: run fixtures/setup-tests.sh")
			}
			pinAsdfNode(t)
			root := copyFixture(t, c.fixture, "node_modules")
			gitRoot(t, root)
			measureForRefine(t, root)
			res := refineRun(t, root)
			if res.code != 3 {
				t.Fatalf("refine exit %d:\n%s\n%s", res.code, res.text, res.stderr)
			}
			footprintParity(t, res, jsFootprintSections(c.quote, c.lib, c.pricing, c.line, c.vipLine, c.shipLine))
		})
	}
}

func TestRefineFootprintsOnTheJavaFixture(t *testing.T) {
	if testing.Short() {
		t.Skip("runs maven and mutants")
	}
	if !mavenAvailable(t) {
		t.Skip("Java footprints need mvn and a JDK on PATH (with asdf: ASDF_JAVA_VERSION)")
	}
	root := copyFixture(t, "java-footprints")
	gitRoot(t, root)
	measureForRefine(t, root)
	res := refineRun(t, root)
	if res.code != 3 {
		t.Fatalf("refine exit %d:\n%s\n%s", res.code, res.text, res.stderr)
	}
	footprintParity(t, res, javaFootprintSections)
}

func TestRefineFootprintsOnTheRustFixture(t *testing.T) {
	if testing.Short() {
		t.Skip("runs cargo and mutants")
	}
	if missing := rustToolchainMissing(); missing != "" {
		t.Skip("Rust footprints need " + missing)
	}
	root := copyFixture(t, "rust-footprints")
	gitRoot(t, root)
	measureForRefine(t, root, "--max-workers", "2")
	res := refineRun(t, root)
	if res.code != 3 {
		t.Fatalf("refine exit %d:\n%s\n%s", res.code, res.text, res.stderr)
	}
	footprintParity(t, res, rustFootprintSections)
}

// The flask noise class (docs/benchmarks.md 2026-11-07, design-cli §6):
// code an app fixture runs in setup is not what the request tests re-test.
// fixtures/python-setup: both request tests kill App.route's mutant only
// through their fixture; route's own test guards it fully. measure stores
// the setup-only lines, and refine reports no re-tested dependency (the
// footprint analysis with the setup bitsets cleared reports two:
// TestFixtureOnlyCodeIsNotADependencyOfTheTest).
func TestRefineLeavesFixtureSetupOutOfReTests(t *testing.T) {
	if testing.Short() {
		t.Skip("runs pytest and mutants")
	}
	root := copyFixture(t, "python-setup")
	needPython(t, root)
	gitRoot(t, root)
	measureForRefine(t, root)
	s := openStore(t, root)
	snaps, err := s.Snapshots(t.Context())
	if err != nil || len(snaps) == 0 {
		t.Fatal(snaps, err)
	}
	fps, err := s.Footprints(t.Context(), runOf(t, s, snaps[0].ID, ".", "footprints").ID)
	if err != nil {
		t.Fatal(err)
	}
	setup := map[string][]int{}
	for _, fp := range fps {
		setup[fp.Test] = fp.SetupLines.Ints()
	}
	want := []int{2, 3, 9, 10, 13, 15} // debug_flag, App.__init__ and App.route, run by the app fixture
	if !reflect.DeepEqual(setup["tests/test_requests.py::test_index_is_served"], want) || setup["tests/unit/test_app.py::test_an_empty_path_is_refused"] != nil {
		t.Fatalf("setup-only lines: %v", setup)
	}
	res := refineRun(t, root)
	if got := append(res.keys("retested"), res.keys("only-guard")...); len(got) != 0 {
		t.Errorf("fixture-reached code is no dependency of the request tests: %v\n%s", got, res.text)
	}
	// smoke: the request tests do kill route's mutant (through the fixture), and same assertion still fires
	if k, _, _, _, _ := res.row(t, "tests/test_requests.py::test_index_is_served"); k != 1 {
		t.Errorf("test_index_is_served kills %d", k)
	}
	if got := res.keys("same-assertion"); len(got) != 1 {
		t.Errorf("same assertion %v", got)
	}
}
