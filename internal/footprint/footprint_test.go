package footprint

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/testutil"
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

func TestStaleTestsAreLeftOut(t *testing.T) {
	in := shopInput(t)
	in.Cases = in.Cases[:0]
	if rep := Analyze(in); rep.Tests != 0 || rep.Findings() != 0 {
		t.Errorf("no test is in the results: %+v", rep)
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
	f := pythonFilesIn(filepath.Join(root, ".coderefinery", "work", "raw", "python", "svc"))
	cov := testutil.WriteFile(t, filepath.Join(root, "coverage.json"), `{"meta":{"version":"7.17.1","branch_coverage":true},"files":{
"app/a.py":{"executed_lines":[2,3],"missing_lines":[5],"executed_branches":[[2,3]],"missing_branches":[[2,5]]},
"tests/test_a.py":{"executed_lines":[1],"missing_lines":[],"executed_branches":[],"missing_branches":[]}}}`)
	testutil.WriteFile(t, f.Contexts, `{"helper":1,"reader":"sqlite","schema":7,"tests":{"tests/test_a.py::test_x":{
"app/a.py":{"lines":[1,2,3],"arcs":[[-1,2],[2,3],[3,-1],[3,3]]},"tests/test_a.py":{"lines":[1],"arcs":[]}}}}`)
	testutil.WriteFile(t, filepath.Join(f.Targets, "targets-1.json"), `{"tests/test_a.py::test_x":[["`+filepath.Join(module, "app", "a.py")+
		`",1,"f"],["/usr/lib/python3/json/__init__.py",3,"dumps"],["`+filepath.Join(module, "app", "a.py")+`",9,"<lambda>"]]}`)
	testutil.WriteFile(t, filepath.Join(f.Targets, "targets-2.json"), `{}`)
	doc, err := BuildPython(root, module, cov, "py", f)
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

// pythonModuleFiles lays out a module "svc" with coverage.json holding
// report and the helper's contexts.json holding helper ("" = none written).
func pythonModuleFiles(t *testing.T, report, helper string) (root, module, cov string, f PythonFiles) {
	root = t.TempDir()
	module = filepath.Join(root, "svc")
	f = pythonFilesIn(filepath.Join(root, ".coderefinery", "work", "raw", "python", "svc"))
	cov = testutil.WriteFile(t, filepath.Join(root, "coverage.json"), report)
	if helper != "" {
		testutil.WriteFile(t, f.Contexts, helper)
	}
	return root, module, cov, f
}

const lineContextsReport = `{"meta":{"version":"7.17.1","branch_coverage":true,"show_contexts":true},"files":{
"app/a.py":{"executed_lines":[1,2,3],"missing_lines":[5],"executed_branches":[[2,3]],"missing_branches":[[2,5]],
 "contexts":{"0":[""],"1":[""],"2":["tests/test_a.py::test_x|setup","tests/test_a.py::test_x|run","tests/test_a.py::test_y[1]|run"],"3":["tests/test_a.py::test_x|run"]}}}}`

func TestBuildPythonFallsBackToTheReportsPerLineContexts(t *testing.T) {
	for helper, why := range map[string]string{
		`{"helper":1,"reader":"none","error":"sqlite reader: SchemaError: schema version 8, not 7; api reader: AttributeError: x","tests":{}}`: "sqlite reader: SchemaError: schema version 8, not 7; api reader: AttributeError: x",
		"": "the helper wrote no contexts.json",
	} {
		root, module, cov, f := pythonModuleFiles(t, lineContextsReport, helper)
		doc, err := BuildPython(root, module, cov, "/v/bin/python", f)
		if err != nil {
			t.Fatal(err)
		}
		if doc.Granularity != GranLine || doc.Note != "line footprints only, no branch arms: the per-test arcs are unreadable ("+why+"), the lines come from coverage json --show-contexts" {
			t.Errorf("granularity %q note %q", doc.Granularity, doc.Note)
		}
		if got := doc.Files["svc/app/a.py"]; !reflect.DeepEqual(got, &File{Lines: []int{1, 2, 3, 5}}) {
			t.Errorf("a line universe claims no arc: %+v", got)
		}
		x, y := doc.Tests["svc/tests/test_a.py::test_x"], doc.Tests["svc/tests/test_a.py::test_y[1]"]
		if len(doc.Tests) != 2 || x == nil || y == nil {
			t.Fatalf("phases merge per node id, the import context is dropped: %+v", doc.Tests)
		}
		if !reflect.DeepEqual(x.Covered["svc/app/a.py"], &Covered{Lines: []int{2, 3}, Units: []string{}}) ||
			!reflect.DeepEqual(y.Covered["svc/app/a.py"], &Covered{Lines: []int{2}, Units: []string{}}) {
			t.Errorf("lines: x %+v y %+v", x.Covered["svc/app/a.py"], y.Covered["svc/app/a.py"])
		}
	}
}

func TestBuildPythonWithoutBranchArcsInTheReportIsLineLevel(t *testing.T) {
	// coverage.py 5.x: per-test arcs exist, but the JSON report has no branch lists to keep them against
	report := `{"meta":{"version":"5.5","branch_coverage":true},"files":{"app/a.py":{"executed_lines":[2,3],"missing_lines":[5]}}}`
	root, module, cov, f := pythonModuleFiles(t, report, `{"helper":1,"reader":"sqlite","schema":7,"tests":{"tests/test_a.py::test_x":{
"app/a.py":{"lines":[2,3],"arcs":[[-1,2],[2,3],[3,-1]]}}}}`)
	doc, err := BuildPython(root, module, cov, "/v/bin/python", f)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Granularity != GranLine || doc.Note != "line footprints only, no branch arms: coverage.py 5.5's JSON report lists no branch arcs (6.5+ does): run /v/bin/python -m pip install -U coverage pytest-cov" {
		t.Errorf("granularity %q note %q", doc.Granularity, doc.Note)
	}
	got := doc.Tests["svc/tests/test_a.py::test_x"].Covered["svc/app/a.py"]
	if !reflect.DeepEqual(got, &Covered{Lines: []int{2, 3}, Units: []string{}}) || len(doc.Files["svc/app/a.py"].Units) != 0 {
		t.Errorf("covered %+v, universe %+v", got, doc.Files["svc/app/a.py"])
	}
	// smoke: the same helper output against a 6.5+ report keeps its arcs
	branchReport := `{"meta":{"version":"7.17.1","branch_coverage":true},"files":{"app/a.py":{"executed_lines":[2,3],"missing_lines":[5],"executed_branches":[[2,3]],"missing_branches":[[2,5]]}}}`
	testutil.WriteFile(t, cov, branchReport)
	if doc, _ := BuildPython(root, module, cov, "/v/bin/python", f); doc.Granularity != GranBranch || doc.Note != "" ||
		!reflect.DeepEqual(doc.Tests["svc/tests/test_a.py::test_x"].Covered["svc/app/a.py"].Units, []string{"2>3"}) {
		t.Errorf("branch doc: %+v", doc)
	}
}

func TestBuildPythonWithoutAnyTestContextNamesTheInstall(t *testing.T) {
	report := `{"meta":{"version":"7.17.1","branch_coverage":true},"files":{"app/a.py":{"executed_lines":[2],"missing_lines":[],"executed_branches":[],"missing_branches":[],"contexts":{"2":[""]}}}}`
	root, module, cov, f := pythonModuleFiles(t, report, `{"helper":1,"reader":"none","error":"x","tests":{}}`)
	doc, err := BuildPython(root, module, cov, "/v/bin/python", f)
	if doc != nil || err == nil || err.Error() != "no per-test contexts (they need coverage.py 5+ and pytest-cov 2.8+): run /v/bin/python -m pip install -U coverage pytest-cov" {
		t.Errorf("doc %v err %v", doc, err)
	}
}

// lineDoc is shopDoc as line footprints: no unit anywhere.
func lineDoc() *Doc {
	doc := shopDoc()
	doc.Granularity = GranLine
	for _, f := range doc.Files {
		f.Units = nil
	}
	for _, t := range doc.Tests {
		for _, c := range t.Covered {
			c.Units = nil
		}
	}
	return doc
}

func TestPythonFilesInstallTheEmbeddedCollector(t *testing.T) {
	f := pythonFilesIn(t.TempDir())
	if err := f.Install(); err != nil {
		t.Fatal(err)
	}
	plugin := testutil.ReadFile(t, filepath.Join(f.Dir, PythonPlugin+".py"))
	helper := testutil.ReadFile(t, f.Helper)
	if !strings.Contains(plugin, "sys.setprofile(profile)") || !strings.Contains(helper, "SCHEMA = 7") {
		t.Error("embedded files")
	}
	want := []string{"COVERAGE_CORE=ctrace", "CODEREFINERY_TARGETS_DIR=" + f.Targets, "PYTHONPATH=" + f.Dir + ":src"}
	if env := f.Env("src"); !reflect.DeepEqual(env, want) {
		t.Errorf("env: got %q\nwant %q", env, want)
	}
	if env := f.Env(""); env[2] != "PYTHONPATH="+f.Dir {
		t.Errorf("no PYTHONPATH to keep: %q", env[2])
	}
	if _, err := os.Stat(f.Targets); !os.IsNotExist(err) {
		t.Errorf("the plugin creates its output dir itself: %v", err)
	}
}

// docs/benchmarks.md 2026-11-07, flask: 797 of 803 re-tested rows were
// functions every app fixture runs. Code only a test's fixtures executed
// (pytest setup/teardown) is not the test's footprint: no dependency of
// it, so neither re-tested nor only guard, and not in its same-path
// Jaccard; the union stays in Lines/Units for mutant narrowing.
func TestFixtureOnlyCodeIsNotADependencyOfTheTest(t *testing.T) {
	in := shopInput(t)
	vip := in.Docs[0].Tests[quoteTest+"test_vip_quote_total"].Covered[pricingPy]
	ship := in.Docs[0].Tests[quoteTest+"test_shipping_is_free_from_100"].Covered[pricingPy]
	// smoke: as measured, vip re-tests price and ship guards shipping alone
	rep := Analyze(in)
	if len(rep.Retested) != 1 || rep.Retested[0].Function != priceFn || len(rep.OnlyGuard) != 1 || rep.OnlyGuard[0].Function != shipFn {
		t.Fatalf("baseline: retested %+v only guard %+v", rep.Retested, rep.OnlyGuard)
	}
	// a fixture ran price for vip and shipping for ship; their bodies did not
	vip.SetupLines, vip.SetupUnits = []int{6, 9, 11, 12}, []string{"9>11", "11>12"}
	ship.SetupLines, ship.SetupUnits = []int{16, 17}, []string{"16>17"}
	rep = Analyze(in)
	if len(rep.Retested) != 0 || len(rep.OnlyGuard) != 0 {
		t.Errorf("fixture-only functions are no dependency: retested %+v only guard %+v", rep.Retested, rep.OnlyGuard)
	}
	// shipping is still vip's dependency (its body reached it): kills there stay judged
	vip.SetupLines, vip.SetupUnits = []int{9, 11, 12}, []string{"9>11", "11>12"}
	ship.SetupLines, ship.SetupUnits = nil, nil
	rep = Analyze(in)
	if len(rep.Retested) != 0 || len(rep.OnlyGuard) != 1 || rep.OnlyGuard[0].Test != quoteTest+"test_shipping_is_free_from_100" {
		t.Errorf("a body-reached dependency is judged: retested %+v only guard %+v", rep.Retested, rep.OnlyGuard)
	}
}

// The helper lists what only a fixture phase ran (setup_lines/setup_arcs);
// BuildPython keeps the universe's part of it beside the union, and the
// report fallback derives it from the per-line context labels.
func TestBuildPythonKeepsWhatOnlyFixturesRan(t *testing.T) {
	root, module, cov, f := pythonModuleFiles(t, `{"meta":{"version":"7.17.1","branch_coverage":true},"files":{
"app/a.py":{"executed_lines":[2,3,5],"missing_lines":[],"executed_branches":[[2,3],[2,5]],"missing_branches":[]}}}`,
		`{"helper":1,"reader":"sqlite","schema":7,"tests":{"tests/test_a.py::test_x":{
"app/a.py":{"lines":[2,3,5],"arcs":[[2,3],[2,5],[5,-1]],"setup_lines":[2,5,9],"setup_arcs":[[2,5],[5,-1]]}}}}`)
	doc, err := BuildPython(root, module, cov, "py", f)
	if err != nil {
		t.Fatal(err)
	}
	want := &Covered{Lines: []int{2, 3, 5}, Units: []string{"2>3", "2>5"}, SetupLines: []int{2, 5}, SetupUnits: []string{"2>5"}}
	if got := doc.Tests["svc/tests/test_a.py::test_x"].Covered["svc/app/a.py"]; !reflect.DeepEqual(got, want) {
		t.Errorf("covered:\n got %+v\nwant %+v", got, want)
	}

	root, module, cov, f = pythonModuleFiles(t, lineContextsReport, "")
	doc, err = BuildPython(root, module, cov, "/v/bin/python", f)
	if err != nil {
		t.Fatal(err)
	}
	// line 2 ran in test_x's setup and run: its body ran it, nothing is setup-only
	if got := doc.Tests["svc/tests/test_a.py::test_x"].Covered["svc/app/a.py"]; len(got.SetupLines) != 0 {
		t.Errorf("a line the body also ran is not setup-only: %+v", got)
	}
	setupOnly := strings.Replace(lineContextsReport, `"3":["tests/test_a.py::test_x|run"]`, `"3":["tests/test_a.py::test_x|teardown"]`, 1)
	root, module, cov, f = pythonModuleFiles(t, setupOnly, "")
	doc, _ = BuildPython(root, module, cov, "/v/bin/python", f)
	if got := doc.Tests["svc/tests/test_a.py::test_x"].Covered["svc/app/a.py"]; !reflect.DeepEqual(got.SetupLines, []int{3}) {
		t.Errorf("a teardown-only line is setup-only: %+v", got)
	}
}

func TestOnlyGuardWithoutOwnTestsSaysSo(t *testing.T) {
	in := shopInput(t)
	delete(in.Docs[0].Tests, unitTests+"test_big_orders_ship_free")
	rep := Analyze(in)
	if len(rep.OnlyGuard) != 2 || rep.OnlyGuard[0].Own != nil || rep.OnlyGuard[1].Own != nil {
		t.Fatalf("both quote tests now guard shipping alone, with no own test: %+v", rep.OnlyGuard)
	}
}

func TestArmsIndexMapsEveryUnitOntoItsBranchPointAndTests(t *testing.T) {
	arms := Arms(shopRoot, []*Doc{shopDoc()})
	if len(arms) != 8 {
		t.Fatalf("8 arms in the universe, got %d", len(arms))
	}
	want := Arm{File: pricingPy, Unit: "16>18", Granularity: GranBranch, Line: 16, Function: shipFn, BranchPoint: "if total >= 100", Arm: "false",
		Tests: []string{quoteTest + "test_three_items_are_counted", quoteTest + "test_two_items_are_counted"}}
	if !reflect.DeepEqual(arms[5], want) {
		t.Errorf("arm 16>18:\n got %+v\nwant %+v", arms[5], want)
	}
	untested := Arm{File: "src/shop/quote.py", Unit: "9>10", Granularity: GranBranch, Line: 9, Function: quoteFn, BranchPoint: "if not items", Arm: "true"}
	found := false
	for _, a := range arms {
		if a.File == untested.File && a.Unit == untested.Unit {
			found = len(a.Tests) == 0 && a.BranchPoint == untested.BranchPoint && a.Arm == untested.Arm && a.Function == untested.Function
		}
	}
	if !found {
		t.Errorf("arm 9>10 (no test takes it) missing or wrong: %+v", arms)
	}
}

func TestLineFootprintsClaimNoArm(t *testing.T) {
	if arms := Arms(shopRoot, []*Doc{lineDoc()}); len(arms) != 0 {
		t.Errorf("a line footprint lists no arm: %+v", arms)
	}
	in := shopInput(t)
	in.Docs = []*Doc{lineDoc()}
	rep := Analyze(in)
	if !reflect.DeepEqual(rep.Granularity, map[string]string{"python": GranLine}) || rep.Tests != 8 {
		t.Errorf("granularity %v, %d tests", rep.Granularity, rep.Tests)
	}
	// own coverage and the same-path Jaccard fall back to lines: price's own tests run all its body lines
	if len(rep.Retested) != 1 || rep.Retested[0].OwnCoverage != 1 || len(rep.SamePath) != 1 || rep.SamePath[0].Jaccard != 1 {
		t.Errorf("retested %+v same path %+v", rep.Retested, rep.SamePath)
	}
	in.Docs = []*Doc{shopDoc(), lineDoc()}
	if rep := Analyze(in); rep.Granularity["python"] != "branch+line" {
		t.Errorf("a branch module next to a line module: %q", rep.Granularity["python"])
	}
}

// A JaCoCo branch count lands on its line's branch point; its arm is "counted"
// (the tool says how many branches of the line ran, never which).
func TestBranchCountUnitsLandOnTheirLinesBranchPoint(t *testing.T) {
	root := t.TempDir()
	src := "package a;\nclass A {\n  int f(int x) {\n    if (x > 0) {\n      return 1;\n    }\n    return 0;\n  }\n}\n"
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "A.java"), []byte(src), 0o666); err != nil {
		t.Fatal(err)
	}
	doc := &Doc{Language: "java", Granularity: GranBranchCount, Files: map[string]*File{"src/A.java": {Granularity: GranBranchCount,
		Lines: []int{4, 5, 7}, Units: []Unit{{ID: "4#1", Kind: GranBranchCount, Line: 4, Arm: 1, Of: 2}, {ID: "4#2", Kind: GranBranchCount, Line: 4, Arm: 2, Of: 2}}}},
		Tests: map[string]*Test{"T": {Covered: map[string]*Covered{"src/A.java": {Lines: []int{4, 5}, Units: []string{"4#1"}}}}}}
	arms := Arms(root, []*Doc{doc})
	if len(arms) != 2 || arms[0].BranchPoint != "if (x > 0)" || arms[0].Arm != ArmCounted || !reflect.DeepEqual(arms[0].Tests, []string{"T"}) ||
		arms[1].BranchPoint != "if (x > 0)" || len(arms[1].Tests) != 0 {
		t.Fatalf("arms %+v", arms)
	}
}

// flask (2026-11-09 re-benchmark): 103 of 109 re-tested rows were
// get_debug_flag in tests that build their own app (Flask(...) in the
// body), and same path paired two such tests through Flask.__init__ alone.
// Code the suite's fixtures run for most of the tests that run it is setup
// code: neither a re-tested dependency nor a shared target.
func TestSetupCodeIsNeitherReTestedNorASharedTarget(t *testing.T) {
	in := shopInput(t)
	fixture := &Covered{Lines: []int{6, 9, 11, 13}, Units: []string{"9>11", "11>13"}, SetupLines: []int{6, 9, 11, 13}, SetupUnits: []string{"9>11", "11>13"}}
	quoteFixture := &Covered{Lines: []int{6, 9, 11, 12, 13}, Units: []string{"9>11"}, SetupLines: []int{6, 9, 11, 12, 13}, SetupUnits: []string{"9>11"}}
	for i := range 7 {
		id := "tests/test_views.py::test_view_" + itoa(i)
		in.Docs[0].Tests[id] = &Test{Covered: map[string]*Covered{pricingPy: fixture, quotePy: quoteFixture}}
		in.Cases = append(in.Cases, Case{ID: id, Base: id, File: "tests/test_views.py", Name: "test_view_" + itoa(i)})
	}
	rep := Analyze(in)
	if len(rep.Retested) != 0 || len(rep.SamePath) != 0 {
		t.Errorf("setup code: retested %+v, same path %+v", rep.Retested, rep.SamePath)
	}
	if want := []string{pricingPy + "#" + priceFn, quotePy + "#shop.quote.QuoteService/__init__", quotePy + "#" + quoteFn}; !reflect.DeepEqual(rep.Setup, want) {
		t.Errorf("setup %v, want %v", rep.Setup, want)
	}
	// a same-path pair whose kills reach past the setup code is kept: here price is not setup code
	in2 := shopInput(t)
	for i := range 7 {
		id := "tests/test_views.py::test_view_" + itoa(i)
		in2.Docs[0].Tests[id] = &Test{Covered: map[string]*Covered{quotePy: quoteFixture}}
		in2.Cases = append(in2.Cases, Case{ID: id, Base: id, File: "tests/test_views.py", Name: "test_view_" + itoa(i)})
	}
	if rep := Analyze(in2); len(rep.SamePath) != 0 {
		t.Errorf("both kill only quote's mutant, quote is setup code: %+v", rep.SamePath)
	}
	in2.Kills[quoteTest+"test_two_items_are_counted"] = []int{2, 5}
	in2.Kills[quoteTest+"test_three_items_are_counted"] = []int{2, 5}
	if rep := Analyze(in2); len(rep.SamePath) != 1 || rep.SamePath[0].Kills != 2 {
		t.Errorf("a kill in price (not setup code): the pair stays: %+v", rep.SamePath)
	}
	// smoke: with 6 such tests, fixtures run price for 6 of its 13 tests and quote for 6 of 10
	delete(in.Docs[0].Tests, "tests/test_views.py::test_view_6")
	rep = Analyze(in)
	if len(rep.Retested) != 1 || rep.Retested[0].Function != priceFn || !reflect.DeepEqual(rep.Setup, []string{quotePy + "#shop.quote.QuoteService/__init__", quotePy + "#" + quoteFn}) {
		t.Errorf("price is not setup code: retested %+v, setup %v", rep.Retested, rep.Setup)
	}
}

// The collectors' layouts in a raw dir out: the collector's files under
// out/footprints, its outputs under out/coverage (a call's coverage dir).
func goFilesIn(out string) GoFiles {
	return GoFilesAt(filepath.Join(out, "coverage"), filepath.Join(out, "footprints"))
}

func javaFilesIn(out string) JavaFiles {
	return JavaFilesAt(filepath.Join(out, "footprints"), filepath.Join(out, "coverage"))
}

func jsFilesUnder(out string) JSFiles {
	return jsFilesIn(filepath.Join(out, "footprints"), filepath.Join(out, "coverage"))
}

func pythonFilesIn(out string) PythonFiles {
	return PythonFilesAt(filepath.Join(out, "footprints"), filepath.Join(out, "coverage"))
}
