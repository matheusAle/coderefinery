package footprint

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/lang"
)

// TestMain lets this test binary stand in for coderefinery when a
// collector's wrapper calls it back (`<exe> __go-exec ...`, `<exe> __peak ...`).
func TestMain(m *testing.M) {
	if code, ok := Hidden(os.Args[1:], os.Stdout, os.Stderr); ok {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

const (
	goshop    = "testdata/goshop"
	pricingGo = "pricing/pricing.go"
	quoteGo   = "quote/quote.go"
	pricingID = "example.com/shop/pricing::"
	quoteID   = "example.com/shop/quote::"
)

// goshopProfile is the merged coverprofile of a footprint run on goshop's
// pricing and quote tests (one section per test binary), trimmed to what
// the tests below read.
const goshopProfile = `mode: count
example.com/shop/pricing/pricing.go:13.20,13.52 1 3
example.com/shop/pricing/pricing.go:16.66,17.15 1 3
example.com/shop/pricing/pricing.go:17.15,19.3 1 1
example.com/shop/pricing/pricing.go:20.2,20.9 1 2
example.com/shop/pricing/pricing.go:20.9,22.3 1 1
example.com/shop/pricing/pricing.go:23.2,23.19 1 1
example.com/shop/pricing/pricing.go:27.50,28.18 1 1
example.com/shop/pricing/pricing.go:28.18,30.3 1 1
example.com/shop/pricing/pricing.go:31.2,31.10 1 0
example.com/shop/quote/quote.go:16.37,16.67 1 4
example.com/shop/quote/quote.go:19.70,20.21 1 4
example.com/shop/quote/quote.go:20.21,22.3 1 0
example.com/shop/quote/quote.go:23.2,24.29 2 4
example.com/shop/quote/quote.go:24.29,26.3 1 9
example.com/shop/quote/quote.go:27.2,28.16 2 4
example.com/shop/quote/quote.go:28.16,30.3 1 0
example.com/shop/quote/quote.go:31.2,31.84 1 4
example.com/shop/quote/quote.go:32.1,32.2 0 0
example.com/other/x.go:1.1,2.2 1 1
`

// goshopRun writes the profile and the wrapper's per-test files for two
// quote tests and one pricing test.
func goshopRun(t *testing.T) (string, GoFiles) {
	out := t.TempDir()
	files := goFilesIn(out)
	if err := os.MkdirAll(files.Tests, 0o777); err != nil {
		t.Fatal(err)
	}
	dir := discover.Resolve(goshop)
	quote := "dir " + filepath.Join(dir, "quote") + `
test TestShippingIsFreeFrom100
example.com/shop/pricing/pricing.go:13.20,13.52 1 1
example.com/shop/pricing/pricing.go:16.66,17.15 1 1
example.com/shop/pricing/pricing.go:20.2,20.9 1 1
example.com/shop/pricing/pricing.go:23.2,23.19 1 1
example.com/shop/pricing/pricing.go:27.50,28.18 1 1
example.com/shop/pricing/pricing.go:28.18,30.3 1 1
example.com/shop/quote/quote.go:16.37,16.67 1 1
example.com/shop/quote/quote.go:19.70,20.21 1 1
example.com/shop/quote/quote.go:23.2,24.29 2 1
example.com/shop/quote/quote.go:24.29,26.3 1 2
example.com/shop/quote/quote.go:27.2,28.16 2 1
example.com/shop/quote/quote.go:31.2,31.84 1 1
test TestItemsAreCounted/one_item
example.com/shop/quote/quote.go:19.70,20.21 1 1
example.com/shop/quote/quote.go:23.2,24.29 2 1
`
	pricing := "dir " + filepath.Join(dir, "pricing") + `
test TestBigOrdersShipFree
example.com/shop/pricing/pricing.go:13.20,13.52 1 1
example.com/shop/pricing/pricing.go:27.50,28.18 1 1
example.com/shop/pricing/pricing.go:28.18,30.3 1 1
`
	for name, text := range map[string]string{"quote.prof": quote, "pricing.prof": pricing} {
		if err := os.WriteFile(filepath.Join(files.Tests, name), []byte(text), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	profile := filepath.Join(out, "coverage.out")
	if err := os.WriteFile(profile, []byte(goshopProfile), 0o666); err != nil {
		t.Fatal(err)
	}
	return profile, files
}

func buildGoshop(t *testing.T) *Doc {
	t.Helper()
	profile, files := goshopRun(t)
	doc, err := BuildGo(goshop, goshop, profile, files)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func unitIDs(units []Unit) []string {
	sorted := append([]Unit(nil), units...)
	sort.Slice(sorted, func(i, j int) bool { return unitLess(sorted[i], sorted[j]) })
	ids := make([]string, len(sorted))
	for i, u := range sorted {
		ids[i] = u.ID
	}
	return ids
}

func TestBuildGoTakesTheUniverseFromTheMergedProfile(t *testing.T) {
	doc := buildGoshop(t)
	if doc.Language != "go" || doc.Module != "." || doc.Granularity != GranBlock || doc.Targets != TargetFunction {
		t.Fatalf("header: %+v", doc)
	}
	if got := len(doc.Files); got != 2 {
		t.Fatalf("files outside the module are left out, got %d: %v", got, doc.Files)
	}
	pricing := doc.Files[pricingGo]
	want := []string{"13.20-13.52", "16.66-17.15", "17.2!else", "17.15-19.3", "20.2!else", "20.2-20.9", "20.9-22.3",
		"23.2-23.19", "27.50-28.18", "28.2!else", "28.18-30.3", "31.2-31.10"}
	if got := unitIDs(pricing.Units); !reflect.DeepEqual(got, want) {
		t.Errorf("pricing units (blocks once, though both binaries list them, and the derived else arms):\n got %v\nwant %v", got, want)
	}
	// the lines statements start on, not every line a block spans (16's
	// signature, 19's and 22's closing braces are no statement)
	if !reflect.DeepEqual(pricing.Lines, []int{13, 17, 18, 20, 21, 23, 28, 29, 31}) {
		t.Errorf("pricing lines: %v", pricing.Lines)
	}
	for _, u := range doc.Files[quoteGo].Units {
		if u.ID == "32.1-32.2" {
			t.Error("a block without statements is unknown, not a unit")
		}
	}
	elseUnit := Unit{ID: "28.2!else", Kind: KindElse, Line: 28, Column: 2}
	if !containsUnit(pricing.Units, elseUnit) || !containsUnit(pricing.Units, Unit{ID: "28.18-30.3", Kind: KindBlock, Line: 28, Column: 18, EndLine: 30, EndColumn: 3}) {
		t.Errorf("pricing units: %+v", pricing.Units)
	}
}

func containsUnit(units []Unit, u Unit) bool {
	for _, x := range units {
		if x == u {
			return true
		}
	}
	return false
}

func TestBuildGoKeysTestsByGoTestJSONIDsWithTheirBlocksAndElses(t *testing.T) {
	doc := buildGoshop(t)
	var ids []string
	for id := range doc.Tests {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	want := []string{pricingID + "TestBigOrdersShipFree", quoteID + "TestItemsAreCounted/one_item", quoteID + "TestShippingIsFreeFrom100"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids: %v", ids)
	}
	ship := doc.Tests[quoteID+"TestShippingIsFreeFrom100"]
	if got := ship.Covered[pricingGo].Units; !reflect.DeepEqual(got, []string{"13.20-13.52", "16.66-17.15", "20.2-20.9", "23.2-23.19",
		"27.50-28.18", "28.18-30.3", "17.2!else", "20.2!else"}) {
		t.Errorf("pricing units of the 60+40 quote (not negative, not vip: both implicit elses; >= 100: no else at 28): %v", got)
	}
	if got := ship.Covered[quoteGo].Units; !reflect.DeepEqual(got, []string{"16.37-16.67", "19.70-20.21", "23.2-24.29", "24.29-26.3",
		"27.2-28.16", "31.2-31.84", "20.2!else", "28.2!else"}) {
		t.Errorf("quote units: %v", got)
	}
	if got := ship.Covered[quoteGo].Lines; !reflect.DeepEqual(got, []int{16, 20, 23, 24, 25, 27, 28, 31}) {
		t.Errorf("quote lines: %v", got)
	}
	big := doc.Tests[pricingID+"TestBigOrdersShipFree"]
	if _, ok := big.Covered[quoteGo]; ok || len(big.Covered[pricingGo].Units) != 3 {
		t.Errorf("a test covers only the files it ran: %+v", big.Covered)
	}
	// smoke: the then block ran as often as the condition block, so no else
	for _, u := range big.Covered[pricingGo].Units {
		if strings.HasSuffix(u, "!else") {
			t.Errorf("Shipping(150) never takes the else: %v", big.Covered[pricingGo].Units)
		}
	}
}

func TestBuildGoFindsTheDirectTargetsInTheTestBody(t *testing.T) {
	doc := buildGoshop(t)
	quoteTargets := []Target{{File: pricingGo, Line: 13, Name: "New"}, {File: quoteGo, Line: 16, Name: "New"}, {File: quoteGo, Line: 19, Name: "Quote"}}
	sortTargets := func(ts []Target) []Target {
		out := append([]Target(nil), ts...)
		sort.Slice(out, func(i, j int) bool { return out[i].File+itoa(out[i].Line) < out[j].File+itoa(out[j].Line) })
		return out
	}
	if got := sortTargets(doc.Tests[quoteID+"TestShippingIsFreeFrom100"].Targets); !reflect.DeepEqual(got, quoteTargets) {
		t.Errorf("internal test: %+v", got)
	}
	if got := sortTargets(doc.Tests[quoteID+"TestItemsAreCounted/one_item"].Targets); !reflect.DeepEqual(got, quoteTargets) {
		t.Errorf("external test package, aliased import, through the quoteOf helper: %+v", got)
	}
	if got := sortTargets(doc.Tests[pricingID+"TestBigOrdersShipFree"].Targets); !reflect.DeepEqual(got, []Target{{File: pricingGo, Line: 13, Name: "New"}, {File: pricingGo, Line: 27, Name: "Shipping"}}) {
		t.Errorf("pricing test: %+v", got)
	}
}

func TestBuildGoRefusesABrokenFootprintFile(t *testing.T) {
	profile, files := goshopRun(t)
	if err := os.WriteFile(filepath.Join(files.Tests, "bad.prof"), []byte("dir x\nexample.com/shop/quote/quote.go:1.1,2.2 1 1\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildGo(goshop, goshop, profile, files); err == nil || !strings.Contains(err.Error(), "bad.prof: line 2 is not a footprint line") {
		t.Errorf("err %v", err)
	}
	if _, err := BuildGo(goshop, t.TempDir(), profile, files); err == nil || !strings.Contains(err.Error(), "no module path") {
		t.Errorf("no go.mod: %v", err)
	}
}

func TestGoArmsNameTheBranchPointOfBlocksAndElses(t *testing.T) {
	arms := Arms(goshop, []*Doc{buildGoshop(t)})
	byUnit := map[string]Arm{}
	for _, a := range arms {
		if a.File == pricingGo {
			byUnit[a.Unit] = a
		}
	}
	want := map[string][3]string{
		"28.2!else":   {"example.com/shop/pricing.Service/Shipping", "if total >= 100", "false"},
		"28.18-30.3":  {"example.com/shop/pricing.Service/Shipping", "if total >= 100", "true"},
		"20.9-22.3":   {"example.com/shop/pricing.Service/Price", "if vip", "true"},
		"13.20-13.52": {"example.com/shop/pricing/New", "", ""},
	}
	for unit, w := range want {
		a := byUnit[unit]
		if [3]string{a.Function, a.BranchPoint, a.Arm} != w || a.Granularity != GranBlock {
			t.Errorf("%s: %+v", unit, a)
		}
	}
	if got := byUnit["28.18-30.3"].Tests; !reflect.DeepEqual(got, []string{pricingID + "TestBigOrdersShipFree", quoteID + "TestShippingIsFreeFrom100"}) {
		t.Errorf("tests of the then block: %v", got)
	}
}

func TestGoStraightLineConstructorsAreNotSharedTargets(t *testing.T) {
	doc := buildGoshop(t)
	doc.Tests[quoteID+"TestTwoItemsAreCounted"] = doc.Tests[quoteID+"TestShippingIsFreeFrom100"]
	rep := Analyze(Input{Root: goshop, Docs: []*Doc{doc}, Thresholds: Defaults,
		Kills:   map[string][]int{quoteID + "TestTwoItemsAreCounted": {0}, quoteID + "TestShippingIsFreeFrom100": {0}},
		Mutants: []Mutant{{ID: "m", File: quoteGo, Namespace: "example.com/shop/quote.Service", Form: "defn/Quote"}}})
	if len(rep.SamePath) != 1 || !reflect.DeepEqual(rep.SamePath[0].Targets, []string{"example.com/shop/quote.Service/Quote"}) {
		t.Fatalf("same path: %+v", rep.SamePath)
	}
}

func TestGoAssertions(t *testing.T) {
	src := `package q

func TestQ(t *testing.T) {
	if got := Quote(1); got != 2 {
		t.Errorf("got %v", got)
	}
	got := Quote(3)
	if got != 4 {
		t.Fatal("no call in the check")
	}
	if q, _ := New().Quote(nil); q.Items != 0 {
		log.Print("not a failure")
	}
	t.Run("sub", func(t *testing.T) {
		assert.Equal(t, 5, Quote(5))
		require.NoError(t, err)
	})
	assert.True(t, ok)
}

func TestOther(t *testing.T) {
	if Quote(9) != 9 {
		t.Fail()
	}
}
`
	tree, err := lang.ParseText("go", src)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, n := range assertionFinders["go"](tree.Root, tree.Source, Case{Name: "TestQ/sub"}) {
		first, _, _ := strings.Cut(n.Text(tree.Source), "\n")
		got = append(got, first)
	}
	want := []string{"if got := Quote(1); got != 2 {", "assert.Equal(t, 5, Quote(5))"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("assertions of TestQ:\n got %q\nwant %q", got, want)
	}
	if n := assertionFinders["go"](tree.Root, tree.Source, Case{Name: "TestOther"}); len(n) != 1 {
		t.Errorf("TestOther: %d", len(n))
	}
	if n := assertionFinders["go"](tree.Root, tree.Source, Case{Name: "TestMissing"}); n != nil {
		t.Errorf("a missing test has none: %v", n)
	}
}

func TestGoExecHelpers(t *testing.T) {
	if got := runPattern("TestA/one_item/x.y"); got != `^TestA$/^one_item$/^x\.y$` {
		t.Errorf("pattern: %s", got)
	}
	if got := leafNames([]string{"T/b", "T/a", "T/a/x", "T/a", "T/c"}); !reflect.DeepEqual(got, []string{"T/a/x", "T/b", "T/c"}) {
		t.Errorf("leaves: %v", got)
	}
	mod := t.TempDir()
	slugs := []string{profSlug(mod, filepath.Join(mod, "a", "b")), profSlug(mod, mod),
		profSlug(filepath.Join(mod, "lib"), filepath.Join(mod, "svc")), profSlug(filepath.Join(mod, "lib"), filepath.Join(mod, "lib"))}
	if want := []string{"a__b", "_", "..__svc", "_"}; !reflect.DeepEqual(slugs, want) {
		t.Errorf("slugs %q, want %q (a package of another module never shares its module root's file)", slugs, want)
	}
	var b strings.Builder
	var seen []string
	w := lineScanner(&b, func(l string) { seen = append(seen, l) })
	_, _ = w.Write([]byte("=== RUN   T\n=== RU"))
	_, _ = w.Write([]byte("N   T/a\nPASS"))
	w.Close()
	if b.String() != "=== RUN   T\n=== RUN   T/a\nPASS" || !reflect.DeepEqual(seen, []string{"=== RUN   T", "=== RUN   T/a", "PASS"}) {
		t.Errorf("passed %q, saw %q", b.String(), seen)
	}
	if code := GoExec([]string{"a", "b"}, &b, &b); code != 2 || !strings.Contains(b.String(), "usage: coderefinery __go-exec <tests dir>") {
		t.Errorf("usage: %d", code)
	}
}

func TestGoFilesInstallTheWrapperUnderTheOutputDir(t *testing.T) {
	out := t.TempDir()
	files := goFilesIn(out)
	if err := files.Install("/opt/it's/coderefinery", "/src/mod"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(files.Exec)
	if !strings.HasSuffix(string(raw), "exec '/opt/it'\\''s/coderefinery' __go-exec '"+files.Tests+"' '/src/mod' \"$@\"\n") {
		t.Errorf("script:\n%s", raw)
	}
	if info, err := os.Stat(files.Exec); err != nil || info.Mode()&0o100 == 0 {
		t.Error("the wrapper is executable")
	}
	if files.Dir != filepath.Join(out, "footprints") || !reflect.DeepEqual(files.Stale(), []string{filepath.Join(out, "coverage", "tests", "*.prof")}) {
		t.Errorf("layout: %+v", files)
	}
}

// TestGoExecRunsEachTestAloneUnderGoTest runs goshop's tests through the
// wrapper: the results stream is go test's, the merged profile is the
// universe and every leaf test gets its own footprint.
func TestGoExecRunsEachTestAloneUnderGoTest(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	mod := discover.Resolve(goshop)
	files := goFilesIn(t.TempDir())
	if err := files.Install(exe, mod); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(files.Dir, "coverage.out")
	cmd := exec.Command("go", "test", "-json", "-count=1", "-covermode=count", "-coverprofile="+profile, "-coverpkg=./...", "-exec", files.Exec, "./...")
	cmd.Dir = mod
	stream, err := cmd.Output()
	if err != nil {
		t.Fatalf("go test: %v\n%s", err, stream)
	}
	var passed []string
	for _, line := range strings.Split(string(stream), "\n") {
		var ev struct{ Action, Package, Test string }
		if json.Unmarshal([]byte(line), &ev) == nil && ev.Action == "pass" && ev.Test != "" {
			passed = append(passed, ev.Package+"::"+ev.Test)
		}
	}
	sort.Strings(passed)
	leaves := []string{pricingID + "TestBigOrdersShipFree", pricingID + "TestNegativeTotalsAreRejected", pricingID + "TestPriceOfNothingIsZero",
		pricingID + "TestVIPCustomersGetTheirRate", quoteID + "TestEmptyCartHasNoQuote", quoteID + "TestItemsAreCounted/one_item",
		quoteID + "TestItemsAreCounted/two_items", quoteID + "TestShippingIsFreeFrom100", quoteID + "TestThreeItemsAreCounted",
		quoteID + "TestTwoItemsAreCounted", quoteID + "TestVIPQuoteTotal"}
	wantPassed := append(append([]string{}, leaves...), quoteID+"TestItemsAreCounted")
	sort.Strings(wantPassed)
	if !reflect.DeepEqual(passed, wantPassed) {
		t.Fatalf("the stream reports each test once:\n got %v\nwant %v", passed, wantPassed)
	}
	doc, err := BuildGo(mod, mod, profile, files)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for id := range doc.Tests {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if !reflect.DeepEqual(ids, leaves) {
		t.Fatalf("footprints of the leaves, not of the parent:\n got %v", ids)
	}
	if got := doc.Tests[quoteID+"TestEmptyCartHasNoQuote"].Covered[quoteGo].Units; !reflect.DeepEqual(got, []string{"16.37-16.67", "19.70-20.21", "20.21-22.3"}) {
		t.Errorf("the empty cart takes the then arm only: %v", got)
	}
	one, two := doc.Tests[quoteID+"TestItemsAreCounted/one_item"], doc.Tests[quoteID+"TestItemsAreCounted/two_items"]
	if !reflect.DeepEqual(one.Covered, two.Covered) || len(one.Covered[pricingGo].Units) == 0 {
		t.Errorf("both subtests run quote and pricing the same way: %+v %+v", one.Covered, two.Covered)
	}
	for _, id := range leaves { // each leaf ran in a process of its own: a test binary of a few MB
		if p := doc.Tests[id].Peak; p < 256<<10 || p > 1<<30 {
			t.Errorf("%s: peak %d, want its process's resident peak", id, p)
		}
	}
	entries, _ := os.ReadDir(files.Tests)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !reflect.DeepEqual(names, []string{"pricing.prof", "quote.prof"}) {
		t.Errorf("the runs' scratch dirs are removed: %v", names)
	}
	merged, _ := os.ReadFile(profile)
	if !strings.Contains(string(merged), "example.com/shop/quote/quote.go:20.21,22.3 1 1\n") {
		t.Errorf("the merged profile sums the top-level runs:\n%s", merged)
	}
}

// spawnMain is a command whose test builds it with -cover and runs it: its
// code runs only in that child process.
const spawnMain = `package main

import (
	"fmt"
	"os"
)

func shout(name string) string {
	if len(name) > 12 {
		return "NAME TOO LONG"
	}
	return "HELLO, " + name + "!"
}

func main() {
	fmt.Println(shout(os.Args[1]))
}
`

const spawnTest = `package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

var bin string

func TestMain(m *testing.M) {
	dir, _ := os.MkdirTemp("", "hello")
	bin = filepath.Join(dir, "hello")
	if out, err := exec.Command("go", "build", "-cover", "-o", bin, ".").CombinedOutput(); err != nil {
		panic(string(out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestGreetsByName(t *testing.T) {
	out, err := exec.Command(bin, "ada").Output()
	if err != nil || string(out) != "HELLO, ada!\n" {
		t.Fatalf("%q %v", out, err)
	}
}

func TestSpawnsNothing(t *testing.T) {}
`

// TestGoExecCreditsAChildProcessToTheTestThatRanIt: a binary built with
// -cover writes its pod to the GOCOVERDIR each test process gets, and its
// blocks join the footprint of the test that ran it (and the merged
// profile), not of the test that ran nothing.
func TestGoExecCreditsAChildProcessToTheTestThatRanIt(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	mod := discover.Resolve(t.TempDir())
	for name, body := range map[string]string{"go.mod": "module example.com/spawn\n\ngo 1.22\n",
		"hello/main.go": spawnMain, "hello/main_test.go": spawnTest} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(mod, name)), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(mod, name), []byte(body), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	files := goFilesIn(t.TempDir())
	if err := files.Install(exe, mod); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(files.Dir, "coverage.out")
	cmd := exec.Command("go", "test", "-count=1", "-covermode=count", "-coverprofile="+profile, "-coverpkg=./...", "-exec", files.Exec, "./...")
	cmd.Dir = mod
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go test: %v\n%s", err, out)
	}
	doc, err := BuildGo(mod, mod, profile, files)
	if err != nil {
		t.Fatal(err)
	}
	covered := map[string][]int{}
	for id, test := range doc.Tests {
		if c := test.Covered["hello/main.go"]; c != nil {
			covered[id] = c.Lines
		}
	}
	want := map[string][]int{"example.com/spawn/hello::TestGreetsByName": {9, 12, 16}}
	if !reflect.DeepEqual(covered, want) {
		t.Errorf("main.go lines per test %v, want %v", covered, want)
	}
	// smoke: the merged profile counts the child's run, the too-long arm stays unexecuted
	merged, _ := os.ReadFile(profile)
	if !strings.Contains(string(merged), "example.com/spawn/hello/main.go:15.13,17.2 1 1\n") ||
		!strings.Contains(string(merged), "example.com/spawn/hello/main.go:9.20,11.3 1 0\n") {
		t.Errorf("the merged profile:\n%s", merged)
	}
}
