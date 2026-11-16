package mutate

import (
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/matheusAle/coderefinery/internal/store"
)

// schemataSource has a site of every Go kind, and sites the switch must
// leave to the fallback.
const schemataSource = `package main

const limit = 1 + 1

type flag bool

type celsius float64

func price(n int, vip bool, f flag, t celsius) int {
	total := n * 2
	if n < 0 || total > 100 && vip {
		return -1
	}
	switch n {
	case 1:
		return 7
	}
	var u uint8 = 1
	ok := !vip && f == flag(true)
	if ok || t >= 0 {
		total = total + int(u)
	}
	if n != 3 && n != 4 {
		total = total - 1
	}
	return -total + limit
}

func chain(a, b, c, d, e, f bool) bool {
	return a && b && c || d || e || f
}
`

// typeCheck parses and type-checks one import-free file as package main.
func typeCheck(t *testing.T, path string, src []byte, extra ...string) (*goTyped, *ast.File, []types.Error) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, src)
	}
	files := []*ast.File{f}
	for i, x := range extra {
		g, err := parser.ParseFile(fset, fmt.Sprintf("extra%d.go", i), x, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse extra: %v", err)
		}
		files = append(files, g)
	}
	var errs []types.Error
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}}
	conf := types.Config{Importer: importer.Default(), Error: func(err error) { errs = append(errs, err.(types.Error)) }}
	pkg, _ := conf.Check("main", fset, files, info)
	return &goTyped{fset: fset, info: info, pkg: pkg, files: map[string]*ast.File{path: f}}, f, errs
}

// instrumentSource switches every site of src (ids 1..n in site order)
// and returns the sites, the instrumented source, each site's fate
// ("switched" or why it falls back, by "<line> <description>", numbered
// @n on line 30) and the switched sites' indexes.
func instrumentSource(t *testing.T, src string) ([]Site, []byte, map[string]string, map[int]bool) {
	t.Helper()
	root := tempRoot(t)
	sites := sitesOf(t, root, "p.go", src)
	c, file, errs := typeCheck(t, filepath.Join(root, "p.go"), []byte(src))
	if len(errs) > 0 {
		t.Fatalf("the original does not type-check: %v", errs)
	}
	var sw []goSwitch
	for i, s := range sites {
		sw = append(sw, goSwitch{ref: siteRef{0, i}, id: i + 1, site: s})
	}
	out, spans, skipped := c.instrument(file, []byte(src), sw)
	fate, switched := map[string]string{}, map[int]bool{}
	seen := map[string]int{}
	for i, s := range sites {
		key := fmt.Sprintf("%d %s", s.Line, s.Description())
		if s.Line == 30 { // several of one description: numbered
			seen[key]++
			key += "@" + strconv.Itoa(seen[key])
		}
		if why, ok := skipped[siteRef{0, i}]; ok {
			fate[key] = why
		} else {
			fate[key], switched[i] = "switched", true
		}
	}
	if len(spans)+len(skipped) != len(sites) {
		t.Fatalf("%d spans + %d skipped for %d sites", len(spans), len(skipped), len(sites))
	}
	return sites, out, fate, switched
}

func TestGoSchemataSwitchesWhatTheTypeCheckerAllowsAndKeepsTheLines(t *testing.T) {
	_, out, fate, _ := instrumentSource(t, schemataSource)
	want := map[string]string{
		"10 * -> /":        "switched",
		"11 < -> <=":       "switched",
		"11 0 -> 1":        "switched",
		"11 || -> &&":      "switched", // n<0 && total>100 && vip: the same value however grouped
		"11 > -> >=":       "switched",
		"11 && -> ||":      "switched",
		"12 delete -":      "constant expression",
		"12 1 -> 0":        "part of a constant expression",
		"15 1 -> 0":        "case value",
		"18 1 -> 0":        "switched",
		"19 delete !":      "switched",
		"19 && -> ||":      "switched",
		"19 == -> !=":      "switched",
		"19 true -> false": "part of a constant expression",
		"20 || -> &&":      "switched",
		"20 >= -> >":       "switched",
		"20 0 -> 1":        "switched",
		"21 + -> -":        "switched",
		"23 != -> ==":      "switched",
		"23 && -> ||":      "go vet's bools check may reject the mutant", // n != 3 || n != 4: suspect or
		"24 - -> +":        "switched",
		"24 1 -> 0":        "switched",
		"26 delete -":      "switched",
		"26 + -> -":        "switched",
		"30 && -> ||@1":    "the textual mutant regroups the chain", // a || b && c ...
		"30 && -> ||@2":    "switched",
		"30 || -> &&@1":    "switched",
		"30 || -> &&@2":    "the textual mutant regroups the chain", // ... || d && e || f
		"30 || -> &&@3":    "the textual mutant regroups the chain",
	}
	for k, v := range want {
		if fate[k] != v {
			t.Errorf("%s: got %q, want %q", k, fate[k], v)
		}
	}
	for k := range fate {
		if _, ok := want[k]; !ok {
			t.Errorf("unexpected site %s: %q", k, fate[k])
		}
	}
	if got, orig := strings.Count(string(out), "\n"), strings.Count(schemataSource, "\n"); got != orig {
		t.Fatalf("the instrumented file has %d lines, the original %d:\n%s", got, orig, out)
	}
	for _, line := range []string{
		"\ttotal := coderefineryMul[int](1, n , 2)",
		"\tvar u uint8 = coderefineryK[uint8](10, 1, 0)",
		"\treturn coderefineryAdd[int](25, coderefineryNeg[int](24, total) , limit)",
		"\tif coderefineryFlip[bool](19, n != 3) && coderefineryFlip[bool](21, n != 4) {",
	} {
		if !strings.Contains(string(out), line+"\n") {
			t.Errorf("missing line %q in:\n%s", line, out)
		}
	}
	// the instrumented file and the helper type-check together
	if _, _, errs := typeCheck(t, "p.go", out, string(goHelper("main"))); len(errs) > 0 {
		t.Fatalf("instrumented file does not type-check: %v\n%s", errs, out)
	}
}

// smokeMain prints price over inputs that tell most mutants apart.
const smokeMain = `package main

import "fmt"

func main() {
	for _, n := range []int{-1, 0, 1, 3, 4, 50, 55, 60} {
		for _, vip := range []bool{false, true} {
			fmt.Println(n, vip, price(n, vip, flag(n%2 == 0), celsius(n-55)))
		}
	}
	for i := range 64 {
		fmt.Print(chain(i&1 != 0, i&2 != 0, i&4 != 0, i&8 != 0, i&16 != 0, i&32 != 0), " ")
	}
}
`

// Smoke: for every switched site, the instrumented program with the
// site's id active prints what the textual mutant prints, and with no id
// what the original prints.
func TestGoSchemataSwitchedMutantsBehaveLikeTheTextualMutants(t *testing.T) {
	if testing.Short() {
		t.Skip("builds Go programs")
	}
	sites, out, _, switchedAt := instrumentSource(t, schemataSource)
	dir := tempRoot(t)
	writeFile(t, filepath.Join(dir, "go.mod"), "module smoke\n\ngo 1.22\n")
	writeFile(t, filepath.Join(dir, "main.go"), smokeMain)
	orig := writeFile(t, filepath.Join(dir, "p.go"), schemataSource)
	inst := writeFile(t, filepath.Join(dir, "inst", "p.go"), string(out))
	helper := writeFile(t, filepath.Join(dir, "inst", helperName), string(goHelper("main")))
	overlay := filepath.Join(dir, "inst", "overlay.json")
	if err := writeOverlay(overlay, map[string]string{orig: inst, filepath.Join(dir, helperName): helper}); err != nil {
		t.Fatal(err)
	}
	build := func(bin string, args ...string) {
		t.Helper()
		cmd := exec.Command("go", append([]string{"build", "-o", bin}, args...)...)
		cmd.Dir = dir
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go build %v: %v\n%s", args, err, b)
		}
	}
	run := func(bin string, mutant int) string {
		t.Helper()
		cmd := exec.Command(bin)
		cmd.Env = append(os.Environ(), MutantEnv+"="+strconv.Itoa(mutant))
		b, err := cmd.CombinedOutput()
		if err != nil {
			return "exit: " + err.Error()
		}
		return string(b)
	}
	schemata := filepath.Join(dir, "schemata")
	build(schemata, "-overlay="+overlay, ".")
	plain := filepath.Join(dir, "plain")
	build(plain, ".")
	if got, want := run(schemata, 0), run(plain, 0); got != want {
		t.Fatalf("no active mutant: got\n%s\nwant\n%s", got, want)
	}
	switched, differ := 0, 0
	for i, s := range sites {
		if !switchedAt[i] {
			continue
		}
		switched++
		writeFile(t, orig, string(applySite([]byte(schemataSource), s.Start, s.End, s.Mutant)))
		textual := filepath.Join(dir, fmt.Sprintf("mutant%d", i))
		build(textual, ".")
		got, want := run(schemata, i+1), run(textual, 0)
		if got != want {
			t.Errorf("%d %s: switched prints\n%s\ntextual prints\n%s", s.Line, s.Description(), got, want)
		}
		if got != run(plain, 0) {
			differ++
		} else {
			t.Logf("same output: %d %s", s.Line, s.Description())
		}
	}
	if switched != 22 || differ != 22 {
		t.Fatalf("%d switched sites, %d tell apart from the original", switched, differ)
	}
}

func TestParseGoCallSplitsFlagsAsGoTestDoes(t *testing.T) {
	c, why := parseGoCall([]string{"go", "test", "-tags", "integration", "-race", "-run", "TestCheckout", "-v", "-count=3",
		"./...", "-short", "-timeout=30s", "-args", "-update"})
	want := goCall{build: []string{"-tags=integration", "-race"}, patterns: []string{"./..."},
		test: []string{"-test.run=TestCheckout", "-test.short", "-test.timeout=30s"}, args: []string{"-update"}}
	if why != "" || !reflect.DeepEqual(c, want) {
		t.Fatalf("got %+v (%q), want %+v", c, why, want)
	}
	if c, why := parseGoCall([]string{"go", "test"}); why != "" || !reflect.DeepEqual(c.patterns, []string{"."}) {
		t.Fatalf("no pattern is the current package: %+v %q", c, why)
	}
	for argv, want := range map[string]string{
		"go test -exec sudo ./...":  "go test flag -exec is not supported by the schemata engine",
		"go test -overlay o.json .": "go test flag -overlay is not supported by the schemata engine",
		"go test -c ./...":          "go test flag -c is not supported by the schemata engine",
		"go vet ./...":              "not a plain go test command",
		"go test -tags":             "flag -tags has no value",
		"go test -cover ./...":      "go test flag -cover is not supported by the schemata engine",
	} {
		if _, why := parseGoCall(strings.Fields(argv)); why != want {
			t.Errorf("%s: got %q, want %q", argv, why, want)
		}
	}
}

func TestACallWithCoverageRunsOnMirrors(t *testing.T) {
	t.Setenv(EngineEnv, EngineSchemata)
	for argv, want := range map[string]bool{
		"go test ./...": true, "go test -cover ./...": false, "go test -coverpkg=./... ./...": false,
		"go test ./... -args -cover": true,
	} {
		if got := schemataWanted(&TestCommand{GoArgv: strings.Fields(argv)}); got != want {
			t.Errorf("%s: schemata %v, want %v", argv, got, want)
		}
	}
	if schemataWanted(&TestCommand{}) {
		t.Error("a call that is not go test runs on mirrors")
	}
}

func TestTestBinaryNameIsGoTestCs(t *testing.T) {
	for in, want := range map[string]string{"example.com/shop/quote": "quote.test", "example.com/m/v2": "m.test",
		"v2": "v2.test", "example.com/m/v2/pkg": "pkg.test"} {
		if got := testBinaryName(in); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}

func TestBinariesRunEachSelectedPackageThroughTest2json(t *testing.T) {
	s := &goSchemata{t2j: "/t2j", call: goCall{test: []string{"-test.short"}, args: []string{"-update"}},
		bins: []goBinary{
			{importPath: "m/a", dir: "/r/a", path: "/b/a.test", tests: map[string]bool{"TestA": true}},
			{importPath: "m/b", dir: "/r/b", path: "/b/b.test", tests: map[string]bool{"TestB": true}},
			{importPath: "m/c", dir: "/r/c", path: "/b/c.test"}, // could not list: always runs
		}}
	got := s.binaries([]string{"m/b::TestB/sub"}).Argv[2]
	want := "rc=0\n" +
		"cd /r/b && /t2j -p m/b /b/b.test -test.paniconexit0 -test.timeout=10m0s -test.v=test2json -test.short -test.count=1 '-test.run=^(TestB)$' -update || rc=1\n" +
		"cd /r/c && /t2j -p m/c /b/c.test -test.paniconexit0 -test.timeout=10m0s -test.v=test2json -test.short -test.count=1 '-test.run=^(TestB)$' -update || rc=1\n" +
		"exit $rc\n"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	if all := s.binaries(nil).Argv[2]; strings.Count(all, "|| rc=1") != 3 || strings.Contains(all, "-test.run") {
		t.Fatalf("the full suite runs every binary unselected:\n%s", all)
	}
}

func TestRunDirsAreRemovedAtCloseAndReapedWhenTheirOwnerDied(t *testing.T) {
	root := tempRoot(t)
	// a run that died: its lock is not held (kill -9 drops the flock)
	dead := filepath.Join(mutantsHome(root), "r1-1")
	writeFile(t, filepath.Join(dead, "lock"), "")
	writeFile(t, filepath.Join(dead, "bin", "0", "x.test"), "binary")
	deadTemp := schemataTemp(filepath.Join(dead, "w0"))
	writeFile(t, filepath.Join(dead, "w0", "overlay.json"), "{}")
	writeFile(t, filepath.Join(deadTemp, "leftover"), "x")
	// a live run of another process in the same root: its lock is held
	live := filepath.Join(mutantsHome(root), "r2-2")
	writeFile(t, filepath.Join(live, "lock"), "")
	held, err := os.OpenFile(filepath.Join(live, "lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	run, reaped, err := openRunDir(root)
	if err != nil || reaped != 1 {
		t.Fatalf("reaped %d: %v", reaped, err)
	}
	for path, exists := range map[string]bool{dead: false, deadTemp: false, live: true, run.path: true} {
		if _, err := os.Stat(path); (err == nil) != exists {
			t.Errorf("%s exists: %v, want %v", path, err == nil, exists)
		}
	}
	if !runName.MatchString(filepath.Base(run.path)) || filepath.Dir(run.path) != filepath.Join(root, store.DirName, "work", "mutants") {
		t.Fatalf("run dir %s", run.path)
	}
	if err := run.close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(run.path); !os.IsNotExist(err) {
		t.Fatalf("the run dir outlives its run: %v", err)
	}
	if _, err := os.Stat(mutantsHome(root)); err != nil {
		t.Fatalf("the home holds the live run: %v", err)
	}
	_ = held.Close()
	if n := reapRuns(root); n != 1 {
		t.Fatalf("the released run is reaped: %d", n)
	}
}
