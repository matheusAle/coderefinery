package footprint

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/testutil"
)

const (
	shopRoot  = "testdata/shop"
	pricingPy = "src/shop/pricing.py"
	quotePy   = "src/shop/quote.py"
	unitTests = "tests/unit/test_pricing.py::"
	quoteTest = "tests/test_quote.py::"
	priceFn   = "shop.pricing.PricingService/price"
	shipFn    = "shop.pricing.PricingService/shipping"
	quoteFn   = "shop.quote.QuoteService/quote"
)

func arcs(ids ...string) []Unit {
	out := make([]Unit, len(ids))
	for i, id := range ids {
		var from, to int
		for j, part := range strings.Split(id, ">") {
			n := 0
			for _, r := range part {
				n = n*10 + int(r-'0')
			}
			if j == 0 {
				from = n
			} else {
				to = n
			}
		}
		out[i] = Unit{ID: id, Kind: "arc", Line: from, To: to}
	}
	return out
}

func covered(lines []int, units ...string) *Covered { return &Covered{Lines: lines, Units: units} }

// shopDoc is the python-footprints fixture's footprint, as the collector
// writes it (testdata/shop holds its sources).
func shopDoc() *Doc {
	pricingTargets := func(fn int) []Target {
		return []Target{{File: pricingPy, Line: 5, Name: "__init__"}, {File: pricingPy, Line: fn}}
	}
	quoteTargets := []Target{{File: pricingPy, Line: 5, Name: "__init__"}, {File: quotePy, Line: 5, Name: "__init__"}, {File: quotePy, Line: 8, Name: "quote"}}
	quoteCov := covered([]int{6, 9, 11, 12, 13}, "9>11")
	return &Doc{Format: Format, Language: "python", Module: ".", Granularity: GranBranch, Targets: TargetFunction,
		Files: map[string]*File{
			pricingPy: {Lines: []int{4, 5, 6, 8, 9, 10, 11, 12, 13, 15, 16, 17, 18}, Units: arcs("9>10", "9>11", "11>12", "11>13", "16>17", "16>18")},
			quotePy:   {Lines: []int{4, 5, 6, 8, 9, 10, 11, 12, 13}, Units: arcs("9>10", "9>11")},
		},
		Tests: map[string]*Test{
			unitTests + "test_price_of_nothing_is_zero":     {Covered: map[string]*Covered{pricingPy: covered([]int{6, 9, 11, 13}, "9>11", "11>13")}, Targets: pricingTargets(8)},
			unitTests + "test_vip_customers_get_their_rate": {Covered: map[string]*Covered{pricingPy: covered([]int{6, 9, 11, 12}, "9>11", "11>12")}, Targets: pricingTargets(8)},
			unitTests + "test_negative_totals_are_rejected": {Covered: map[string]*Covered{pricingPy: covered([]int{6, 9, 10}, "9>10")}, Targets: pricingTargets(8)},
			unitTests + "test_big_orders_ship_free":         {Covered: map[string]*Covered{pricingPy: covered([]int{6, 16, 17}, "16>17")}, Targets: pricingTargets(15)},
			quoteTest + "test_vip_quote_total": {Covered: map[string]*Covered{pricingPy: covered([]int{6, 9, 11, 12, 16, 17}, "9>11", "11>12", "16>17"),
				quotePy: quoteCov}, Targets: quoteTargets},
			quoteTest + "test_shipping_is_free_from_100": {Covered: map[string]*Covered{pricingPy: covered([]int{6, 9, 11, 13, 16, 17}, "9>11", "11>13", "16>17"),
				quotePy: quoteCov}, Targets: quoteTargets},
			quoteTest + "test_two_items_are_counted": {Covered: map[string]*Covered{pricingPy: covered([]int{6, 9, 11, 13, 16, 18}, "9>11", "11>13", "16>18"),
				quotePy: quoteCov}, Targets: quoteTargets},
			quoteTest + "test_three_items_are_counted": {Covered: map[string]*Covered{pricingPy: covered([]int{6, 9, 11, 13, 16, 18}, "9>11", "11>13", "16>18"),
				quotePy: quoteCov}, Targets: quoteTargets},
		}}
}

// offset is the byte offset of the n-th occurrence of needle in a shop file.
func offset(t *testing.T, file, needle string, nth int) int {
	t.Helper()
	text := testutil.ReadFile(t, filepath.Join(shopRoot, file))
	at := -1
	for i := 0; i <= nth; i++ {
		next := strings.Index(text[at+1:], needle)
		if next < 0 {
			t.Fatalf("%q #%d not in %s", needle, nth, file)
		}
		at += 1 + next
	}
	return at
}

// shopInput is the fixture's kill matrix: what mutate --attribute records.
func shopInput(t *testing.T) Input {
	pricing := func(id, form, original, mutant, needle string, nth int) Mutant {
		return Mutant{ID: id, File: pricingPy, Namespace: "shop.pricing.PricingService", Form: form, Original: original, Mutant: mutant,
			Start: offset(t, pricingPy, needle, nth)}
	}
	mutants := []Mutant{
		pricing("price <", "defn/price", "<", "<=", "<", 0),
		pricing("price 0", "defn/price", "0", "1", "0", 0),
		pricing("price *", "defn/price", "*", "/", "*", 0),
		pricing("shipping >=", "defn/shipping", ">=", ">", ">=", 0),
		pricing("shipping 0", "defn/shipping", "0", "1", "return 0", 0),
		{ID: "quote not", File: quotePy, Namespace: "shop.quote.QuoteService", Form: "defn/quote", Original: "not", Start: offset(t, quotePy, "not", 0)},
		{ID: "quote +", File: quotePy, Namespace: "shop.quote.QuoteService", Form: "defn/quote", Original: "+", Mutant: "-", Start: offset(t, quotePy, " + ", 0)},
	}
	kills := map[string][]int{
		unitTests + "test_price_of_nothing_is_zero":     {0, 1},
		unitTests + "test_vip_customers_get_their_rate": {2},
		unitTests + "test_big_orders_ship_free":         {4},
		quoteTest + "test_vip_quote_total":              {2, 4, 5},
		quoteTest + "test_shipping_is_free_from_100":    {3, 4, 5},
		quoteTest + "test_two_items_are_counted":        {5},
		quoteTest + "test_three_items_are_counted":      {5},
	}
	doc := shopDoc()
	var cases []Case
	for id := range doc.Tests {
		file, name, _ := strings.Cut(id, "::")
		cases = append(cases, Case{ID: id, Base: id, File: file, Name: name})
	}
	return Input{Root: shopRoot, Docs: []*Doc{doc}, Cases: cases, Mutants: mutants, Kills: kills, Thresholds: Defaults}
}

func TestReTestedDependencyIsAFullyGuardedDependencyTheTestOnlyReKills(t *testing.T) {
	rep := Analyze(shopInput(t))
	want := []Retested{{Test: quoteTest + "test_vip_quote_total", Function: priceFn, File: pricingPy, Kills: 1,
		Own:         []string{unitTests + "test_negative_totals_are_rejected", unitTests + "test_price_of_nothing_is_zero", unitTests + "test_vip_customers_get_their_rate"},
		OwnCoverage: 1, OwnKilled: 3, Mutants: 3}}
	if !reflect.DeepEqual(rep.Retested, want) {
		t.Errorf("retested:\n got %+v\nwant %+v", rep.Retested, want)
	}
}

func TestAPoorlyGuardedDependencyIsNotReTested(t *testing.T) {
	in := shopInput(t)
	// without the error-path test, price's own tests cover 3 of its 4 arms
	delete(in.Docs[0].Tests, unitTests+"test_negative_totals_are_rejected")
	if rep := Analyze(in); len(rep.Retested) != 0 {
		t.Errorf("75%% own coverage is below 80%%: %+v", rep.Retested)
	}
	in.Thresholds.OwnCoverage = 0.75
	if rep := Analyze(in); len(rep.Retested) != 1 || rep.Retested[0].OwnCoverage != 0.75 {
		t.Errorf("a 0.75 threshold accepts it: %+v", rep.Retested)
	}
}

func TestOnlyGuardListsTheMutantsTheDependencysOwnTestsMiss(t *testing.T) {
	rep := Analyze(shopInput(t))
	want := []OnlyGuard{{Test: quoteTest + "test_shipping_is_free_from_100", Function: shipFn, File: pricingPy,
		Mutants: []string{"shipping >="}, Labels: []string{"src/shop/pricing.py:16 >= -> >"}, Own: []string{unitTests + "test_big_orders_ship_free"}}}
	if !reflect.DeepEqual(rep.OnlyGuard, want) {
		t.Errorf("only guard:\n got %+v\nwant %+v", rep.OnlyGuard, want)
	}
}

func TestOnlyGuardWithoutOwnTestsSaysSo(t *testing.T) {
	in := shopInput(t)
	delete(in.Docs[0].Tests, unitTests+"test_big_orders_ship_free")
	rep := Analyze(in)
	if len(rep.OnlyGuard) != 2 || rep.OnlyGuard[0].Own != nil {
		t.Fatalf("both quote tests now guard shipping alone: %+v", rep.OnlyGuard)
	}
	if !strings.Contains(rep.Section(), "· no test targets it\n") {
		t.Errorf("section:\n%s", rep.Section())
	}
}

func TestSamePathNeedsEqualKillsAndASharedWeightyTarget(t *testing.T) {
	rep := Analyze(shopInput(t))
	want := []SamePath{{A: quoteTest + "test_three_items_are_counted", B: quoteTest + "test_two_items_are_counted",
		Targets: []string{quoteFn}, Jaccard: 1, Kills: 1}}
	if !reflect.DeepEqual(rep.SamePath, want) {
		t.Errorf("same path:\n got %+v\nwant %+v", rep.SamePath, want)
	}
	// same path, different kills is fine
	in := shopInput(t)
	in.Kills[quoteTest+"test_two_items_are_counted"] = []int{5, 6}
	if rep := Analyze(in); len(rep.SamePath) != 0 {
		t.Errorf("different kills: %+v", rep.SamePath)
	}
	// cases of one parametrized test are already one test
	in = shopInput(t)
	for i := range in.Cases {
		if strings.HasSuffix(in.Cases[i].ID, "_items_are_counted") {
			in.Cases[i].Base = quoteTest + "test_items_are_counted"
		}
	}
	if rep := Analyze(in); len(rep.SamePath) != 0 {
		t.Errorf("same base: %+v", rep.SamePath)
	}
}

func TestSameAssertionFingerprintsAcrossTestsSharingATarget(t *testing.T) {
	rep := Analyze(shopInput(t))
	if len(rep.SameAssertion) != 1 {
		t.Fatalf("same assertion: %+v", rep.SameAssertion)
	}
	got := rep.SameAssertion[0]
	wantSites := []Site{{Test: quoteTest + "test_vip_quote_total", File: "tests/test_quote.py", Line: 6},
		{Test: quoteTest + "test_shipping_is_free_from_100", File: "tests/test_quote.py", Line: 10}}
	if !reflect.DeepEqual(got.Sites, wantSites) || !reflect.DeepEqual(got.Targets, []string{quoteFn}) ||
		got.Text != `assert QuoteService(PricingService()).quote([100, 100], True…` {
		t.Errorf("finding: %+v", got)
	}
	if !strings.Contains(got.Fingerprint, `[:symbol "quote"]`) || strings.Contains(got.Fingerprint, "180") {
		t.Errorf("fingerprint keeps called names and drops literals: %s", got.Fingerprint)
	}
}

func TestPythonAssertionsNeedACallAndStayInTheTestBody(t *testing.T) {
	texts := func(c Case) []string {
		var out []string
		for _, a := range assertions(shopRoot, c) {
			out = append(out, a.text)
		}
		return out
	}
	file := "tests/test_shapes.py"
	if got := texts(Case{File: file, Name: "test_plain"}); !reflect.DeepEqual(got, []string{"assert PricingService().price(7, False) == 7"}) {
		t.Errorf("module test: %q", got)
	}
	if got := texts(Case{File: file, Suite: []string{"TestService"}, Name: "test_plain"}); !reflect.DeepEqual(got,
		[]string{"self.assertEqual(PricingService().shipping(150), 0)"}) {
		t.Errorf("unittest method: %q", got)
	}
	if got := texts(Case{File: file, Name: "test_param[2]"}); len(got) != 1 {
		t.Errorf("parametrized case: %q", got)
	}
	if got := texts(Case{File: file, Name: "test_missing"}); got != nil {
		t.Errorf("unknown test: %q", got)
	}
}

func TestSectionAndEDN(t *testing.T) {
	rep := Analyze(shopInput(t))
	rep.Granularity = map[string]string{"python": GranBranch}
	section := rep.Section()
	for _, want := range []string{
		"\nTest footprints (python branch): 8 tests, 4 findings\n",
		"\nRe-tested dependencies: assert the test's own behaviour, or stub the dependency\n" + quoteTest +
			"test_vip_quote_total re-tests " + priceFn + " · 1 kill there, all also made by its own tests (test_negative_totals_are_rejected, test_price_of_nothing_is_zero +1; 100% covered, 3/3 mutants killed)\n",
		"\nOnly guard of a dependency: move the check down into the dependency's unit tests\n" + quoteTest +
			"test_shipping_is_free_from_100 is the only guard of " + shipFn + " for 1 mutant: src/shop/pricing.py:16 >= -> > · its own tests: test_big_orders_ship_free\n",
		"\nSame path, same checks: merge or parametrize\n" + quoteTest + "test_three_items_are_counted ~ " + quoteTest +
			"test_two_items_are_counted · footprint 1.00 · same 1 kill · target " + quoteFn + "\n",
		"\nSame assertion in tests sharing a target: parametrize, or keep one\nassert QuoteService(PricingService()).quote([100, 100], True… · tests/test_quote.py:6 test_vip_quote_total, tests/test_quote.py:10 test_shipping_is_free_from_100 · target " + quoteFn + "\n",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("section lacks %q:\n%s", want, section)
		}
	}
	e := rep.EDN()
	for _, want := range []string{
		`{:granularity {"python" "branch"} :tests 8 :thresholds {:own-coverage 0.8 :own-score 0.8 :same-path 0.9} :retested [`,
		"\n  {:test \"" + quoteTest + "test_vip_quote_total\" :function \"" + priceFn + "\" :file \"src/shop/pricing.py\" :kills 1 :own [",
		`:own-coverage 1.0 :own-killed 3 :mutants 3}`,
		`:mutants ["shipping >="] :own ["` + unitTests + `test_big_orders_ship_free"]}`,
		`{:tests ["` + quoteTest + `test_three_items_are_counted" "` + quoteTest + `test_two_items_are_counted"] :targets ["` + quoteFn + `"] :jaccard 1.0 :kills 1}`,
		`:sites [{:test "` + quoteTest + `test_vip_quote_total" :file "tests/test_quote.py" :line 6} {:test "`,
	} {
		if !strings.Contains(e, want) {
			t.Errorf("EDN lacks %q:\n%s", want, e)
		}
	}
	if !strings.HasSuffix(e, "\n]}") {
		t.Errorf("EDN ends the map: %q", e[len(e)-10:])
	}
}

func TestKeepNarrowsToTheShownTests(t *testing.T) {
	rep := Analyze(shopInput(t))
	rep.Keep(func(id string) bool { return id == quoteTest+"test_two_items_are_counted" })
	if len(rep.Retested)+len(rep.OnlyGuard)+len(rep.SameAssertion) != 0 || len(rep.SamePath) != 1 {
		t.Errorf("kept: %+v", rep)
	}
}

func TestStaleTestsAreLeftOut(t *testing.T) {
	in := shopInput(t)
	in.Cases = in.Cases[:0]
	if rep := Analyze(in); rep.Tests != 0 || rep.Findings() != 0 {
		t.Errorf("no test is in the results: %+v", rep)
	}
}

func TestArmsIndexMapsEveryUnitOntoItsDecisionAndTests(t *testing.T) {
	GeneratedAt = func() string { return "T" }
	arms := Arms(shopRoot, []*Doc{shopDoc()})
	if len(arms) != 8 {
		t.Fatalf("8 arms in the universe, got %d", len(arms))
	}
	want := Arm{File: pricingPy, Unit: "16>18", Granularity: GranBranch, Line: 16, Function: shipFn, Decision: "if total >= 100", Arm: "false",
		Tests: []string{quoteTest + "test_three_items_are_counted", quoteTest + "test_two_items_are_counted"}}
	if !reflect.DeepEqual(arms[5], want) {
		t.Errorf("arm 16>18:\n got %+v\nwant %+v", arms[5], want)
	}
	text := RenderArms(arms)
	if !strings.HasPrefix(text, "{:version 1 :generated-at \"T\" :arms [\n") ||
		!strings.Contains(text, "\n  {:file \"src/shop/quote.py\" :unit \"9>10\" :line 9 :granularity \"branch\" :function \""+quoteFn+"\" :decision \"if not items\" :arm \"true\" :tests []}\n") {
		t.Errorf("arms.edn:\n%s", text)
	}
}

func TestWriteReadRoundTripsWithEmptyListsAsArrays(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	doc := &Doc{Language: "python", Files: map[string]*File{"a.py": {}}, Tests: map[string]*Test{"t": {}}}
	if err := Write(path, doc); err != nil {
		t.Fatal(err)
	}
	raw := testutil.ReadFile(t, path)
	if !strings.Contains(raw, `"a.py":{"lines":[],"units":[]}`) || !strings.Contains(raw, `"t":{"covered":{},"targets":[]}`) {
		t.Errorf("written: %s", raw)
	}
	back, err := Read(path)
	if err != nil || back.Format != Format || back.Files["a.py"] == nil {
		t.Fatalf("read: %+v %v", back, err)
	}
	testutil.WriteFile(t, path, `{"format":2}`)
	if _, err := Read(path); err == nil || !strings.Contains(err.Error(), "format 2, want 1") {
		t.Errorf("a newer format is refused: %v", err)
	}
}

func TestBuildPythonKeepsOnlyUniverseArcsAndModuleTargets(t *testing.T) {
	root := t.TempDir()
	module := filepath.Join(root, "svc")
	f := NewPythonFiles(filepath.Join(root, ".metrics", "tests", "python", "svc"))
	cov := testutil.WriteFile(t, filepath.Join(root, "coverage.json"), `{"meta":{"version":"7.17.1","branch_coverage":true},"files":{
"app/a.py":{"executed_lines":[2,3],"missing_lines":[5],"executed_branches":[[2,3]],"missing_branches":[[2,5]]},
"tests/test_a.py":{"executed_lines":[1],"missing_lines":[],"executed_branches":[],"missing_branches":[]}}}`)
	testutil.WriteFile(t, f.Contexts, `{"helper":1,"reader":"sqlite","schema":7,"tests":{"tests/test_a.py::test_x":{
"app/a.py":{"lines":[1,2,3],"arcs":[[-1,2],[2,3],[3,-1],[3,3]]},"tests/test_a.py":{"lines":[1],"arcs":[]}}}}`)
	testutil.WriteFile(t, filepath.Join(f.Targets, "targets-1.json"), `{"tests/test_a.py::test_x":[["`+filepath.Join(module, "app", "a.py")+
		`",1,"f"],["/usr/lib/python3/json/__init__.py",3,"dumps"],["`+filepath.Join(module, "app", "a.py")+`",9,"<lambda>"]]}`)
	testutil.WriteFile(t, filepath.Join(f.Targets, "targets-2.json"), `{}`)
	doc, err := BuildPython(root, module, cov, f)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Module != "svc" || doc.Tool != "coverage.py 7.17.1 (pytest-cov contexts)" || doc.Granularity != GranBranch || len(doc.Files) != 1 {
		t.Fatalf("doc: %+v", doc)
	}
	if got := doc.Files["svc/app/a.py"]; !reflect.DeepEqual(got.Units, []Unit{{ID: "2>3", Kind: "arc", Line: 2, To: 3}, {ID: "2>5", Kind: "arc", Line: 2, To: 5}}) {
		t.Errorf("universe: %+v", got)
	}
	test := doc.Tests["svc/tests/test_a.py::test_x"]
	if test == nil || !reflect.DeepEqual(test.Covered["svc/app/a.py"], &Covered{Lines: []int{2, 3}, Units: []string{"2>3"}}) || len(test.Covered) != 1 {
		t.Fatalf("test: %+v", test)
	}
	if !reflect.DeepEqual(test.Targets, []Target{{File: "svc/app/a.py", Line: 1, Name: "f"}}) {
		t.Errorf("targets: %+v", test.Targets)
	}
}

func TestPythonFilesInstallTheEmbeddedCollector(t *testing.T) {
	f := NewPythonFiles(t.TempDir())
	if err := f.Install(); err != nil {
		t.Fatal(err)
	}
	plugin := testutil.ReadFile(t, filepath.Join(f.Dir, PythonPlugin+".py"))
	helper := testutil.ReadFile(t, f.Helper)
	if !strings.Contains(plugin, "sys.setprofile(profile)") || !strings.Contains(helper, "SCHEMA = 7") {
		t.Error("embedded files")
	}
	env := strings.Join(f.Env(), "\n")
	if !strings.Contains(env, "COVERAGE_CORE=ctrace\n") || !strings.Contains(env, "PYTHONPATH="+f.Dir) {
		t.Errorf("env: %s", env)
	}
	if _, err := os.Stat(f.Targets); !os.IsNotExist(err) {
		t.Errorf("the plugin creates its output dir itself: %v", err)
	}
}
