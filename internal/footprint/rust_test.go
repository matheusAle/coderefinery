package footprint

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/lang"
)

const (
	rustshop   = "testdata/rustshop"
	pricingRs  = "src/pricing.rs"
	quoteRs    = "src/quote.rs"
	quoteTests = "tests/quote.rs::"
	shopUnit   = "shop::pricing::tests::"
)

// llvmExport is an `llvm-cov export` document: per file, its code regions
// [l1 c1 l2 c2 count] and branch records [l1 c1 l2 c2 true false].
func llvmExport(t *testing.T, dir string, regions, branches map[string][][]int) string {
	t.Helper()
	type function struct {
		Filenames []string `json:"filenames"`
		Regions   [][]int  `json:"regions"`
	}
	type file struct {
		Filename string  `json:"filename"`
		Branches [][]int `json:"branches"`
	}
	var doc struct {
		Data [1]struct {
			Files     []file     `json:"files"`
			Functions []function `json:"functions"`
		} `json:"data"`
	}
	for rel, rows := range regions {
		fn := function{Filenames: []string{filepath.Join(dir, rel)}}
		for _, r := range rows {
			fn.Regions = append(fn.Regions, []int{r[0], r[1], r[2], r[3], r[4], 0, 0, 0})
		}
		doc.Data[0].Functions = append(doc.Data[0].Functions, fn)
	}
	for rel, rows := range branches {
		f := file{Filename: filepath.Join(dir, rel)}
		for _, b := range rows {
			f.Branches = append(f.Branches, []int{b[0], b[1], b[2], b[3], b[4], b[5], 0, 0, 4})
		}
		doc.Data[0].Files = append(doc.Data[0].Files, f)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// fakeLLVM is llvm-profdata and llvm-cov stand-ins: a test's "profraw"
// holds its export, merge copies the first listed profile, export prints
// the profile (the universe for all.profdata) and logs its arguments.
func fakeLLVM(t *testing.T, universe string) (RustTools, string) {
	t.Helper()
	bin := filepath.Join(discover.Resolve(t.TempDir()), "llvm")
	log := filepath.Join(bin, "calls.log")
	writeFile(t, filepath.Join(bin, "universe.json"), universe, 0o666)
	writeFile(t, filepath.Join(bin, "llvm-profdata"), `#!/bin/sh
while [ $# -gt 0 ]; do case "$1" in -f) list=$2; shift ;; -o) out=$2; shift ;; esac; shift; done
cat "$(head -n 1 "$list")" > "$out"
`, 0o755)
	writeFile(t, filepath.Join(bin, "llvm-cov"), `#!/bin/sh
echo "$*" >> '`+log+`'
for a in "$@"; do case "$a" in -instr-profile=*) profile=${a#-instr-profile=} ;; -format=lcov) echo 'TN:'; exit 0 ;; esac; done
case "$profile" in */all.profdata) cat '`+filepath.Join(bin, "universe.json")+`' ;; *) cat "$profile" ;; esac
`, 0o755)
	return RustTools{Profdata: filepath.Join(bin, "llvm-profdata"), Cov: filepath.Join(bin, "llvm-cov")}, log
}

// rustshopRun writes what the runner leaves for two tests (one unit test,
// one integration test) and a test without its .bin.
func rustshopRun(t *testing.T) (string, *RustRun, string) {
	t.Helper()
	root, _ := filepath.Abs(rustshop)
	universe := llvmExport(t, root, map[string][][]int{
		pricingRs: {{8, 5, 8, 25, 5}, {12, 5, 12, 70, 7}, {13, 12, 13, 23, 7}, {14, 20, 14, 65, 1}, {15, 9, 15, 10, 6},
			{22, 5, 22, 46, 5}, {23, 12, 23, 26, 5}, {24, 20, 24, 23, 3}, {25, 9, 25, 10, 2}, {36, 5, 36, 30, 1}},
		quoteRs:             {{19, 5, 19, 67, 4}, {20, 12, 20, 17, 4}, {21, 20, 21, 24, 0}, {24, 59, 24, 60, 0}},
		"tests/quote.rs":    {{5, 1, 7, 2, 1}},
		"../elsewhere/x.rs": {{1, 1, 2, 2, 1}},
	}, map[string][][]int{pricingRs: {{13, 12, 13, 23, 1, 6}, {23, 12, 23, 26, 3, 2}}})
	tools, log := fakeLLVM(t, universe)
	out := filepath.Join(discover.Resolve(t.TempDir()), ".coderefinery", "work", "raw", "rust")
	files := NewRustFiles(out)
	if err := files.Install("", nil); err != nil {
		t.Fatal(err)
	}
	unit := filepath.Join(files.Prof, "shop")
	writeFile(t, filepath.Join(unit, "pricing::tests::big_orders_ship_free-41.profraw"), llvmExport(t, root, map[string][][]int{
		pricingRs: {{8, 5, 8, 25, 1}, {22, 5, 22, 46, 1}, {23, 12, 23, 26, 1}, {24, 20, 24, 23, 1}, {25, 9, 25, 10, 0}, {36, 5, 36, 30, 1}},
	}, map[string][][]int{pricingRs: {{23, 12, 23, 26, 1, 0}}}), 0o666)
	writeFile(t, filepath.Join(unit, "pricing::tests::big_orders_ship_free.bin"), "/bin/shop-lib\n", 0o666)
	writeFile(t, filepath.Join(unit, "pricing::tests::big_orders_ship_free.peak"), "33554432\n", 0o666)
	writeFile(t, filepath.Join(unit, "pricing::tests::lost.peak"), "1024\n", 0o666)    // a peak alone: no footprint
	writeFile(t, filepath.Join(unit, "pricing::tests::lost-42.profraw"), "{}", 0o666)  // no .bin: no footprint
	writeFile(t, filepath.Join(unit, "pricing::tests::killed-44.profraw"), "{", 0o666) // a torn profile: no footprint
	writeFile(t, filepath.Join(unit, "pricing::tests::killed.bin"), "/bin/shop-lib\n", 0o666)
	it := filepath.Join(files.Prof, "shop::quote")
	writeFile(t, filepath.Join(it, "vip_quote_total-43.profraw"), llvmExport(t, root, map[string][][]int{
		pricingRs: {{8, 5, 8, 25, 1}, {12, 5, 12, 70, 1}, {13, 12, 13, 23, 1}, {14, 20, 14, 65, 0}},
		quoteRs:   {{19, 5, 19, 67, 1}, {20, 12, 20, 17, 1}, {24, 59, 24, 60, 0}},
	}, map[string][][]int{pricingRs: {{13, 12, 13, 23, 0, 1}}}), 0o666)
	writeFile(t, filepath.Join(it, "vip_quote_total.bin"), "/bin/quote-it\n", 0o666)
	return root, &RustRun{Files: files, Tools: tools, Dir: root}, log
}

func TestBuildRustTurnsEachTestsExportIntoTheStandardFile(t *testing.T) {
	root, run, log := rustshopRun(t)
	report := filepath.Join(filepath.Dir(run.Files.Prof), "llvm-cov.json")
	lcov := filepath.Join(filepath.Dir(run.Files.Prof), "lcov.info")
	if err := RustAggregate(run, report, lcov); err != nil {
		t.Fatal(err)
	}
	calls, _ := os.ReadFile(log)
	if !strings.Contains(string(calls), "-ignore-filename-regex="+rustIgnore+" /bin/quote-it -object /bin/shop-lib\n") {
		t.Errorf("the report covers every binary:\n%s", calls)
	}
	doc, err := BuildRust(root, run, report)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Language != "rust" || doc.Module != "." || doc.Granularity != GranRegion || doc.Targets != TargetFunction ||
		doc.Tool != "cargo nextest + llvm-cov (a profile per test)" {
		t.Errorf("header %+v", doc)
	}
	if len(doc.Files) != 2 || doc.Files[pricingRs].Granularity != GranBranch || doc.Files[quoteRs].Granularity != "" {
		t.Fatalf("files: test files, files outside the module and mod tests are not sources: %v", doc.Files)
	}
	if got := unitIDs(doc.Files[pricingRs].Units); strings.Join(got, " ") !=
		"8:5-8:25 12:5-12:70 13:12-13:23 13:12-13:23#f 13:12-13:23#t 14:20-14:65 15:9-15:10 22:5-22:46 23:12-23:26 23:12-23:26#f 23:12-23:26#t 24:20-24:23 25:9-25:10" {
		t.Errorf("pricing units %v", got)
	}
	if u := doc.Files[pricingRs].Units[4]; u != (Unit{ID: "13:12-13:23#t", Kind: "branch", Type: TypeCondition, Arm: 1, Of: 2, Line: 13, Column: 12, EndLine: 13, EndColumn: 23}) {
		t.Errorf("branch unit %+v", u)
	}
	if !reflect.DeepEqual(doc.Files[quoteRs].Lines, []int{19, 20, 21, 24}) {
		t.Errorf("quote lines %v", doc.Files[quoteRs].Lines)
	}
	if len(doc.Tests) != 2 {
		t.Fatalf("tests %v", doc.Tests)
	}
	big, vip := doc.Tests[shopUnit+"big_orders_ship_free"], doc.Tests[quoteTests+"vip_quote_total"]
	if !reflect.DeepEqual(big.Covered, map[string]*Covered{pricingRs: covered([]int{8, 22, 23, 24}, "22:5-22:46", "23:12-23:26", "23:12-23:26#t", "24:20-24:23", "8:5-8:25")}) {
		t.Errorf("big_orders_ship_free covered %+v", big.Covered[pricingRs])
	}
	if !reflect.DeepEqual(vip.Covered[pricingRs], covered([]int{8, 12, 13}, "12:5-12:70", "13:12-13:23", "13:12-13:23#f", "8:5-8:25")) ||
		!reflect.DeepEqual(vip.Covered[quoteRs], covered([]int{19, 20}, "19:5-19:67", "20:12-20:17")) {
		t.Errorf("vip_quote_total covered %+v %+v", vip.Covered[pricingRs], vip.Covered[quoteRs])
	}
	if big.Peak != 32<<20 || vip.Peak != 0 {
		t.Errorf("peaks: big_orders_ship_free %d (its .peak), vip_quote_total %d (none)", big.Peak, vip.Peak)
	}
	if !reflect.DeepEqual(big.Targets, []Target{{File: pricingRs, Line: 8, Name: "new"}, {File: pricingRs, Line: 22, Name: "shipping"}}) ||
		!reflect.DeepEqual(vip.Targets, []Target{{File: quoteRs, Line: 15, Name: "new"}, {File: pricingRs, Line: 8, Name: "new"}, {File: quoteRs, Line: 19, Name: "quote"}}) {
		t.Errorf("targets %v %v", big.Targets, vip.Targets)
	}
	if discover.Exists(run.Files.Prof) {
		t.Error("the profiles are deleted once read")
	}
	other, _ := filepath.Abs("testdata/goshop")
	if _, err := BuildRust(other, &RustRun{Files: run.Files, Tools: run.Tools, Dir: other}, report); err == nil ||
		!strings.HasPrefix(err.Error(), "the coverage report maps no source file under "+other) {
		t.Errorf("binaries built from another copy of the crate: %v", err)
	}
	// smoke: the standard file round-trips
	path := filepath.Join(t.TempDir(), FileName)
	if err := Write(path, doc); err != nil {
		t.Fatal(err)
	}
	if back, err := Read(path); err != nil || len(back.Tests) != 2 || back.Files[pricingRs].Granularity != GranBranch ||
		back.Tests[shopUnit+"big_orders_ship_free"].Peak != 32<<20 {
		t.Errorf("round trip %v %v", back, err)
	}
}

// The runner gives each test its profile and, through this test binary
// standing in for coderefinery (TestMain: footprint.Hidden), its peak.
func TestRustFilesInstallARunnerThatGivesEachTestItsProfile(t *testing.T) {
	out := filepath.Join(discover.Resolve(t.TempDir()), ".coderefinery", "work", "raw", "rust")
	f := NewRustFiles(out)
	writeFile(t, filepath.Join(f.Prof, "shop", "stale-1.profraw"), "x", 0o666)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Install(exe, []string{"env", "QEMU LD=/x y"}); err != nil {
		t.Fatal(err)
	}
	if discover.Exists(filepath.Join(f.Prof, "shop")) || !discover.IsDir(f.Prof) {
		t.Error("Install clears the previous profiles")
	}
	script, _ := os.ReadFile(f.Runner)
	if !strings.HasSuffix(string(script), "\nexec "+shellQuote(exe)+" __peak \"$d/$NEXTEST_TEST_NAME.peak\" 'env' 'QEMU LD=/x y' \"$@\"\n") ||
		!strings.Contains(string(script), "\n  exec 'env' 'QEMU LD=/x y' \"$@\"\nfi\n") {
		t.Errorf("the project's runner is chained, behind the peak in the test phase:\n%s", script)
	}
	run := func(env ...string) string {
		cmd := exec.Command(f.Runner, "/bin/sh", "-c", `printf %s "$LLVM_PROFILE_FILE $QEMU"`)
		cmd.Env = append(os.Environ(), env...)
		got, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(got)
	}
	if got := run("NEXTEST_BINARY_ID=shop::quote", "NEXTEST_TEST_NAME=mod_a::vip"); got != filepath.Join(f.Prof, "shop::quote", "mod_a::vip-%p.profraw")+" " {
		t.Errorf("test phase profile %q", got)
	}
	if bin, _ := os.ReadFile(filepath.Join(f.Prof, "shop::quote", "mod_a::vip.bin")); string(bin) != "/bin/sh\n" {
		t.Errorf(".bin names the binary: %q", bin)
	}
	if peak := readPeak(filepath.Join(f.Prof, "shop::quote", "mod_a::vip.peak")); peak < 64<<10 || peak > 1<<30 {
		t.Errorf(".peak holds the test process's peak, a few MB: %d", peak)
	}
	if got := run("NEXTEST_BINARY_ID=shop"); got != "/dev/null " || discover.Exists(filepath.Join(f.Prof, "shop")) {
		t.Errorf("the list phase writes no profile and no peak: %q", got)
	}
}

func TestRustRunnerReadsTheVariableThenTheCargoConfigs(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	dir := filepath.Join(root, "ws", "app")
	home := filepath.Join(root, "cargo-home")
	host := "aarch64-apple-darwin"
	env := map[string]string{"CARGO_HOME": home}
	get := func(k string) string { return env[k] }
	runner := func() ([]string, string) { return RustRunner(dir, host, get) }
	if chain, cfg := runner(); chain != nil || cfg != "" {
		t.Fatalf("no runner: %v %q", chain, cfg)
	}
	writeFile(t, filepath.Join(home, "config.toml"), "[target.'cfg(unix)']\nrunner = \"sudo -E\"\n", 0o666)
	if chain, cfg := runner(); chain != nil || cfg != "[target.'cfg(unix)']" {
		t.Errorf("a cfg runner is reported, not chained: %v %q", chain, cfg)
	}
	writeFile(t, filepath.Join(root, "ws", ".cargo", "config.toml"), "[build]\njobs = 2\n[target.aarch64-apple-darwin] # host\nrunner = \"qemu -L /sys\"\n", 0o666)
	if chain, cfg := runner(); !reflect.DeepEqual(chain, []string{"qemu", "-L", "/sys"}) || cfg != "" {
		t.Errorf("parent config: %v %q", chain, cfg)
	}
	writeFile(t, filepath.Join(dir, ".cargo", "config"), "[target.\"aarch64-apple-darwin\"]\nrunner = ['wine', \"a b\"]\n", 0o666)
	if chain, _ := runner(); !reflect.DeepEqual(chain, []string{"wine", "a b"}) {
		t.Errorf("the deepest config wins: %v", chain)
	}
	env[RustRunnerEnv(host)] = "valgrind --quiet"
	if chain, _ := runner(); !reflect.DeepEqual(chain, []string{"valgrind", "--quiet"}) || RustRunnerEnv(host) != "CARGO_TARGET_AARCH64_APPLE_DARWIN_RUNNER" {
		t.Errorf("the variable wins: %v", chain)
	}
}

// rustCrate is a crate exercising the path forms targets resolve.
func rustCrate(t *testing.T) string {
	t.Helper()
	root := discover.Resolve(t.TempDir())
	files := map[string]string{
		"Cargo.toml": "[package]\nname = \"my-shop\"\nversion = \"0.1.0\"\n",
		"src/lib.rs": "pub mod pricing;\npub mod util {\n    pub fn double(x: i32) -> i32 {\n        x * 2\n    }\n}\npub fn top() -> i32 {\n    1\n}\n",
		"src/pricing.rs": `pub struct Price(pub i32);

impl Price {
    pub fn new(v: i32) -> Self {
        Price(v)
    }
    pub fn value(&self) -> i32 {
        self.0
    }
}

pub fn discount(p: i32) -> i32 {
    if p > 1 && p < 9 { p - 1 } else { p }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::util::double as twice;

    fn helper() -> i32 {
        discount(3)
    }

    #[test]
    fn uses_glob_alias_and_helper() {
        assert_eq!(twice(Price::new(2).value()), helper(), "{}", Ok::<i32, ()>(1).unwrap());
        assert!(matches!(Some(discount(1)), Some(_)));
        assert_eq!(Some(1), Some(1));
        fn nested() {
            assert_eq!(discount(2), 1);
        }
    }

    mod nested;
}
`,
		"src/pricing/tests/nested.rs": "use crate::top;\n\n#[test]\nfn deep() {\n    debug_assert_ne!(super::super::discount(top()), 5);\n}\n",
		"tests/it.rs":                 "use my_shop::pricing::{self, Price};\n\n#[test]\nfn it() {\n    let p = Price::new(1);\n    assert_eq!(pricing::discount(p.value()), 1);\n    my_shop::top();\n    vec![1].len();\n}\n",
	}
	for rel, text := range files {
		writeFile(t, filepath.Join(root, rel), text, 0o666)
	}
	return root
}

func TestRustTargetsResolveUsePathsMethodsAndHelpers(t *testing.T) {
	root := rustCrate(t)
	targets := newRustTargets(newIndex(root), root, ".")
	price := func(line int, name string) Target { return Target{File: "src/pricing.rs", Line: line, Name: name} }
	lib := func(line int, name string) Target { return Target{File: "src/lib.rs", Line: line, Name: name} }
	for _, c := range []struct {
		binary, name string
		want         []Target
	}{
		{"my-shop", "pricing::tests::uses_glob_alias_and_helper", []Target{lib(3, "double"), price(4, "new"), price(7, "value"), price(12, "discount")}},
		{"my-shop", "pricing::tests::nested::deep", []Target{price(12, "discount"), lib(7, "top")}},
		{"my-shop::it", "it", []Target{price(4, "new"), price(12, "discount"), price(7, "value"), lib(7, "top")}},
		{"my-shop", "pricing::tests::missing", nil},
		{"my-shop::example/demo", "it", nil},
	} {
		if got := targets.of(c.binary, c.name); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s %s:\n got %v\nwant %v", c.binary, c.name, got, c.want)
		}
	}
	// smoke: a unit test's case file is its module's file
	for name, want := range map[string]string{"pricing::tests::uses_glob_alias_and_helper": "src/pricing.rs", "pricing::tests::nested::deep": "src/pricing/tests/nested.rs"} {
		if got := rustCaseFile(root, ".", Case{ID: "my-shop::" + name, Name: name}); got != want {
			t.Errorf("case file of %s: %q", name, got)
		}
	}
}

func TestRustAssertionsNeedACallAndStayInTheTestBody(t *testing.T) {
	root := rustCrate(t)
	texts := func(file, name string) []string {
		text, _ := os.ReadFile(filepath.Join(root, file))
		tree, err := lang.ParseText("rust", string(text))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, n := range rustAssertions(tree.Root, tree.Source, Case{File: file, Name: name}) {
			out = append(out, n.Text(tree.Source))
		}
		return out
	}
	if got := texts("src/pricing.rs", "pricing::tests::uses_glob_alias_and_helper"); !reflect.DeepEqual(got, []string{
		`assert_eq!(twice(Price::new(2).value()), helper(), "{}", Ok::<i32, ()>(1).unwrap())`,
		`assert!(matches!(Some(discount(1)), Some(_)))`,
	}) {
		t.Errorf("constructors are not calls, nested fns are not the body: %q", got)
	}
	if got := texts("src/pricing/tests/nested.rs", "pricing::tests::nested::deep"); len(got) != 1 || !strings.HasPrefix(got[0], "debug_assert_ne!(") {
		t.Errorf("deep: %q", got)
	}
	if got := texts("src/pricing.rs", "pricing::other::uses_glob_alias_and_helper"); got != nil {
		t.Errorf("the enclosing mods must end the module path: %q", got)
	}
	// smoke: the analysis finds the file of a unit test (its results name none) and fingerprints its assertions
	if got := assertions(root, Case{File: rustCaseFile(root, ".", Case{ID: "my-shop::pricing::tests::nested::deep", Name: "pricing::tests::nested::deep"}),
		Name: "pricing::tests::nested::deep"}); len(got) != 1 || got[0].line != 5 {
		t.Errorf("assertions %+v", got)
	}
}

func TestRustUnitsAreLocatedOnTheirBranchPointAndArm(t *testing.T) {
	root := rustCrate(t)
	sf := newIndex(root).file("src/pricing.rs")
	branchUnit := func(line, col, endCol, arm int) Unit {
		return Unit{Kind: "branch", Type: TypeCondition, Arm: arm, Of: 2, Line: line, Column: col, EndLine: line, EndColumn: endCol}
	}
	region := func(line, col, endCol int) Unit {
		return Unit{Kind: KindRegion, Line: line, Column: col, EndLine: line, EndColumn: endCol}
	}
	for _, c := range []struct {
		u                Unit
		branchPoint, arm string
	}{
		{branchUnit(13, 8, 13, 1), "p > 1 && p < 9", "operand 1 true"},
		{branchUnit(13, 17, 22, 2), "p > 1 && p < 9", "operand 2 false"},
		{region(13, 24, 29), "if p > 1 && p < 9", "true"},
		{region(13, 39, 40), "if p > 1 && p < 9", "false"},
		{region(12, 1, 30), "", ""},
	} {
		if d, a := sf.locate(c.u); d != c.branchPoint || a != c.arm {
			t.Errorf("%+v: %q %q", c.u, d, a)
		}
	}
	shop, _ := filepath.Abs(rustshop)
	pricing := newIndex(shop).file(pricingRs)
	if d, a := pricing.locate(region(15, 9, 10)); d != "if total < 0.0" || a != "false" {
		t.Errorf("the closing brace of an if without else is its false arm: %q %q", d, a)
	}
	if d, a := pricing.locate(region(14, 20, 65)); d != "if total < 0.0" || a != "true" {
		t.Errorf("then region: %q %q", d, a)
	}
	if d, a := pricing.locate(branchUnit(13, 12, 23, 2)); d != "if total < 0.0" || a != "false" {
		t.Errorf("condition: %q %q", d, a)
	}
}

func TestATestThatSpawnedAProcessIsExportedWithTheBins(t *testing.T) {
	bins := []string{"/t/debug/cli", "/t/debug/deps/cli-1"}
	alone := &rustProfile{name: "parses", object: "/t/debug/deps/cli-1", profraws: []string{"parses-10.profraw"}}
	spawner := &rustProfile{name: "runs_the_binary", object: "/t/debug/deps/cli-1", profraws: []string{"runs_the_binary-10.profraw", "runs_the_binary-11.profraw"}}
	perBinary := &rustProfile{object: "/t/debug/deps/cli-1", tests: []string{"a"}, profraws: []string{"a.profraw", "b.profraw"}}
	for _, c := range []struct {
		p    *rustProfile
		want []string
	}{
		{alone, []string{"/t/debug/deps/cli-1"}},
		{spawner, []string{"/t/debug/deps/cli-1", "/t/debug/cli"}},
		{perBinary, []string{"/t/debug/deps/cli-1"}}, // a binary's profiles, not a child's
	} {
		if got := c.p.objects(bins); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: objects %q, want %q", c.p.name, got, c.want)
		}
	}
	if !spawner.spawned() || alone.spawned() || perBinary.spawned() {
		t.Errorf("spawned: %v %v %v", spawner.spawned(), alone.spawned(), perBinary.spawned())
	}
}

func TestRustBinsAreTheInstrumentedExecutablesBesideTheTestBinaries(t *testing.T) {
	dir := t.TempDir()
	debug := filepath.Join(dir, "debug")
	self, err := os.Executable() // an executable without a coverage map
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []struct {
		name string
		mode os.FileMode
	}{{"cli.d", 0o755}, {"libcli.rlib", 0o644}, {"notes", 0o644}} {
		if err := os.MkdirAll(debug, 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(debug, f.name), []byte("x"), f.mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(self, filepath.Join(debug, "plain")); err != nil {
		t.Skipf("cannot link the test binary: %v", err)
	}
	if got := rustBins([]string{filepath.Join(debug, "deps", "cli-1"), filepath.Join(dir, "elsewhere")}); len(got) != 0 {
		t.Errorf("no instrumented executable beside the test binary, got %q", got)
	}
	if instrumented(filepath.Join(debug, "cli.d")) || instrumented(self) {
		t.Errorf("a text file or an uninstrumented binary holds no coverage map")
	}
}

func TestEachProfileFailsOnlyWhenEveryProfileFails(t *testing.T) {
	profiles := []*rustProfile{{name: "a"}, {name: "b"}}
	fail := func(p *rustProfile) error {
		if p.name == "a" {
			return os.ErrNotExist
		}
		return nil
	}
	if err := eachProfile(profiles, fail); err != nil {
		t.Errorf("one good profile is enough: %v", err)
	}
	if err := eachProfile(profiles[:1], fail); err != os.ErrNotExist {
		t.Errorf("all failed: %v", err)
	}
	if err := eachProfile(nil, fail); err != nil {
		t.Errorf("no profiles: %v", err)
	}
}

// Bug 7 of docs/design-cli.md §6 (bytes): targets resolved for 2 of 1057
// tests, because the integration tests `use bytes::Bytes`, which lib.rs
// re-exports from a private module (`pub use crate::bytes::Bytes;`), and
// the reader did not follow `pub use`. Chains (buf/mod.rs re-exporting
// buf_impl's trait, re-exported again by lib.rs) resolve too.
func TestRustTargetsFollowPubUseReExports(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	files := map[string]string{
		"Cargo.toml":          "[package]\nname = \"mybytes\"\nversion = \"0.1.0\"\n",
		"src/lib.rs":          "mod buf;\nmod bytes;\n\npub use crate::buf::{Buf, BufMut as Writer};\npub use crate::bytes::Bytes;\n",
		"src/buf/mod.rs":      "mod buf_impl;\npub use self::buf_impl::Buf;\npub use self::buf_impl::BufMut;\n",
		"src/buf/buf_impl.rs": "pub trait Buf {\n    fn remaining(&self) -> usize;\n    fn get_u8(&mut self) -> u8 {\n        0\n    }\n}\n\npub trait BufMut {\n    fn put_u8(&mut self, n: u8) {\n        let _ = n;\n    }\n}\n",
		"src/bytes.rs":        "pub struct Bytes(Vec<u8>);\n\nimpl Bytes {\n    pub fn new() -> Self {\n        Bytes(Vec::new())\n    }\n    pub fn slice(&self, n: usize) -> usize {\n        n\n    }\n}\n",
		"tests/test_bytes.rs": "use mybytes::{Buf, Bytes, Writer};\n\n#[test]\nfn slice() {\n    let b = Bytes::new();\n    assert_eq!(b.slice(1), 1);\n}\n\n#[test]\nfn reads() {\n    let mut b = mybytes::Bytes::new();\n    b.get_u8();\n    b.put_u8(1);\n}\n",
	}
	for rel, text := range files {
		writeFile(t, filepath.Join(root, rel), text, 0o666)
	}
	targets := newRustTargets(newIndex(root), root, ".")
	bytesRS := func(line int, name string) Target { return Target{File: "src/bytes.rs", Line: line, Name: name} }
	impl := func(line int, name string) Target { return Target{File: "src/buf/buf_impl.rs", Line: line, Name: name} }
	for _, c := range []struct {
		name string
		want []Target
	}{
		{"slice", []Target{bytesRS(4, "new"), bytesRS(7, "slice")}},
		{"reads", []Target{bytesRS(4, "new"), impl(3, "get_u8"), impl(9, "put_u8")}},
	} {
		if got := targets.of("mybytes::test_bytes", c.name); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %v\nwant %v", c.name, got, c.want)
		}
	}
}

// 2026-11-09 re-benchmark, bug 6 (ripgrep): an impact run selected only
// integration tests, which spawn the rg binary; their report named only the
// module's test files, and BuildRust's other-copy check ("maps no source
// file") lost the footprints. Files under the module, all of them tests, are
// an empty universe; only a report naming nothing under the module is
// another copy's.
func TestBuildRustAcceptsAReportOfTheModulesTestFilesOnly(t *testing.T) {
	root, _ := filepath.Abs(rustshop)
	out := filepath.Join(discover.Resolve(t.TempDir()), ".coderefinery", "work", "raw", "rust")
	files := NewRustFiles(out)
	if err := files.Install("", nil); err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(out, "llvm-cov.json")
	writeFile(t, report, llvmExport(t, root, map[string][][]int{"tests/quote.rs": {{5, 1, 7, 2, 1}}}, nil), 0o666)
	doc, err := BuildRust(root, &RustRun{Files: files, Dir: root}, report)
	if err != nil || len(doc.Files) != 0 || len(doc.Tests) != 0 || doc.Language != "rust" {
		t.Fatalf("doc %+v, err %v", doc, err)
	}
	other, _ := filepath.Abs("testdata/goshop")
	if _, err := BuildRust(other, &RustRun{Files: files, Dir: other}, report); err == nil ||
		!strings.HasPrefix(err.Error(), "the coverage report maps no source file under "+other) {
		t.Errorf("a report of another copy of the crate is still refused: %v", err)
	}
}

func TestRustAssertionFingerprintsKeepTheMethodsCalledInTheMacro(t *testing.T) {
	root := t.TempDir()
	// minimised from bytes tests/test_bytes.rs: len, box_slice_empty, vec_is_unique (2026-11-09 false positive)
	writeFile(t, filepath.Join(root, "tests/t.rs"), `use bytes::Bytes;

#[test]
fn len() {
    let a = Bytes::from(&b""[..]);
    assert!(a.is_empty());
}

#[test]
fn box_slice_empty() {
    let b = Bytes::from(empty);
    assert!(b.is_empty());
}

#[test]
fn vec_is_unique() {
    let b = Bytes::from(v);
    assert!(b.is_unique());
}

#[test]
fn eq_len() {
    assert_eq!(Bytes::from(x).len(), 7);
    assert_eq!(Bytes::from(y).len(), 8);
    assert_eq!(Bytes::from(z).capacity(), 7);
}
`, 0o666)
	print := func(name string) []string {
		var out []string
		for _, a := range assertions(root, Case{File: "tests/t.rs", Name: name}) {
			out = append(out, a.fingerprint)
		}
		return out
	}
	empty, boxed, unique, eq := print("len"), print("box_slice_empty"), print("vec_is_unique"), print("eq_len")
	if len(empty) != 1 || len(boxed) != 1 || len(unique) != 1 || len(eq) != 3 {
		t.Fatalf("assertions: %q %q %q %q", empty, boxed, unique, eq)
	}
	if empty[0] != boxed[0] {
		t.Errorf("the same method under another local name must fingerprint alike: %q vs %q", empty[0], boxed[0])
	}
	if empty[0] == unique[0] {
		t.Errorf("is_empty and is_unique must fingerprint apart: %q", empty[0])
	}
	if eq[0] != eq[1] || eq[0] == eq[2] {
		t.Errorf("literals and arguments are abstracted, called names kept: %q", eq)
	}
	// smoke: the kept names are in the printed form
	if !strings.Contains(empty[0], `"is_empty"`) || !strings.Contains(unique[0], `"is_unique"`) || !strings.Contains(eq[0], `"from"`) {
		t.Errorf("fingerprints %q %q %q", empty[0], unique[0], eq[0])
	}
}

func TestSameNamedTargetsAreNarrowedToTheOnesTheTestRan(t *testing.T) {
	root := t.TempDir()
	// minimised from bytes: three `impl From<_> for Bytes` share the label bytes::Bytes/from,
	// so every test calling Bytes::from targeted all three (2026-11-09 false positive)
	writeFile(t, filepath.Join(root, "src/lib.rs"), `pub struct Bytes;

impl From<&'static [u8]> for Bytes {
    fn from(s: &'static [u8]) -> Bytes {
        if s.is_empty() { Bytes } else { Bytes }
    }
}

impl From<Vec<u8>> for Bytes {
    fn from(v: Vec<u8>) -> Bytes {
        if v.is_empty() { Bytes } else { Bytes }
    }
}
`, 0o666)
	writeFile(t, filepath.Join(root, "tests/t.rs"), "use x::Bytes;\n\n#[test]\nfn slice() {\n    assert!(Bytes::from(s).is_empty());\n}\n\n#[test]\nfn vec() {\n    assert!(Bytes::from(v).is_empty());\n}\n", 0o666)
	both := []Target{{File: "src/lib.rs", Line: 4, Name: "from"}, {File: "src/lib.rs", Line: 10, Name: "from"}}
	region := func(line int) Unit { return Unit{ID: itoa(line), Kind: KindRegion, Line: line, Column: 26} } // in the if's true arm
	doc := &Doc{Format: Format, Language: "rust", Module: ".", Granularity: GranRegion, Targets: TargetFunction,
		Files: map[string]*File{"src/lib.rs": {Lines: []int{4, 5, 10, 11}, Units: []Unit{region(5), region(11)}}},
		Tests: map[string]*Test{
			"x::t::slice": {Covered: map[string]*Covered{"src/lib.rs": {Lines: []int{4, 5}, Units: []string{"5"}}}, Targets: both},
			"x::t::vec":   {Covered: map[string]*Covered{"src/lib.rs": {Lines: []int{10, 11}, Units: []string{"11"}}}, Targets: both},
		}}
	in := Input{Root: root, Docs: []*Doc{doc}, Thresholds: Defaults,
		Cases: []Case{{ID: "x::t::slice", Base: "x::t::slice", File: "tests/t.rs", Name: "slice"}, {ID: "x::t::vec", Base: "x::t::vec", File: "tests/t.rs", Name: "vec"}}}
	if rep := Analyze(in); len(rep.SameAssertion) != 0 {
		t.Errorf("each test runs another From impl: no shared target, no finding: %+v", rep.SameAssertion)
	}
	// both impls ran in both tests: one label, named once
	doc.Tests["x::t::slice"].Covered = map[string]*Covered{"src/lib.rs": {Lines: []int{4, 5, 10, 11}, Units: []string{"5", "11"}}}
	doc.Tests["x::t::vec"].Covered = doc.Tests["x::t::slice"].Covered
	if rep := Analyze(in); len(rep.SameAssertion) != 1 || !reflect.DeepEqual(rep.SameAssertion[0].Targets, []string{"crate::Bytes/from"}) {
		t.Errorf("both impls: %+v", rep.SameAssertion)
	}
	doc.Tests["x::t::slice"].Covered = map[string]*Covered{"src/lib.rs": {Lines: []int{4, 5}, Units: []string{"5"}}}
	// smoke: when both run the same impl, the assertion is shared
	doc.Tests["x::t::vec"].Covered = doc.Tests["x::t::slice"].Covered
	rep := Analyze(in)
	if len(rep.SameAssertion) != 1 || !reflect.DeepEqual(rep.SameAssertion[0].Targets, []string{"crate::Bytes/from"}) || len(rep.SameAssertion[0].Sites) != 2 {
		t.Errorf("same impl: %+v", rep.SameAssertion)
	}
}
