package mutate

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/testplan"
)

// rustSchemataSource has a site of every Rust kind, and sites the switch
// must leave to the fallback.
const rustSchemataSource = `pub struct P(pub u32, pub u32);

pub fn price(n: u32, vip: bool, p: P, v: &[u32]) -> u32 {
    const LIMIT: u32 = 1 + 1;
    let total = n * 2;
    if n < 1 || total > 100 && vip {
        return 0;
    }
    match n {
        1 => return 7,
        _ => {}
    }
    let arr: [u32; 1] = [0; 1];
    let ok = !vip && p.0 == 1;
    assert!(n > 0, "n is {}", n + 1);
    let first = v[0] + arr[0];
    let t = total / 1 + (-1i64 + 3) as u32;
    let s = "a
b";
    let q = s.len() as u32 + n
        // the other side
        - first;
    let Some(w) = (if v.len() > 1 { Some(v[1]) } else { None }) else { return t + LIMIT };
    if ok || true { q + w } else { q - 1 + p.1 }
}

pub const fn twice(n: u32) -> u32 {
    n * 2
}

pub fn chain(a: bool, b: bool, c: bool, d: bool) -> bool {
    a && b && c || d
}

mod inner {
    pub fn neg(x: i64) -> i64 {
        -x + 1
    }
}
`

// instrumentRustSource switches every site of src (ids 1..n in site
// order), leaving out the ids in off, and returns the sites, the
// instrumented source, its switch spans and each site's fate ("switched"
// or why it falls back) by "<id>: <line> <description>".
func instrumentRustSource(t *testing.T, src string, off map[int]bool) ([]Site, []byte, []rustSpan, map[string]string) {
	t.Helper()
	sites := sitesOf(t, tempRoot(t), "p.rs", src)
	var sw []rustSwitch
	for i, s := range sites {
		if !off[i+1] {
			sw = append(sw, rustSwitch{ref: siteRef{0, i}, id: i + 1, site: s})
		}
	}
	parsed := parseRust([]byte(src))
	if parsed == nil {
		t.Fatal("the source does not parse")
	}
	out, spans, skipped := instrumentRust(parsed, sw)
	fate := map[string]string{}
	for i, s := range sites {
		key := fmt.Sprintf("%d: %d %s", i+1, s.Line, s.Description())
		switch why, ok := skipped[siteRef{0, i}]; {
		case off[i+1]:
		case ok:
			fate[key] = why
		default:
			fate[key] = "switched"
		}
	}
	return sites, out, spans, fate
}

func TestRustSchemataSwitchesRunTimeExpressionsAndKeepsTheLines(t *testing.T) {
	_, out, spans, fate := instrumentRustSource(t, rustSchemataSource, nil)
	want := map[string]string{
		"1: 4 1 -> 0": "const or static item", "2: 4 + -> -": "const or static item", "3: 4 1 -> 0": "const or static item",
		"4: 5 * -> /": "switched", "5: 6 < -> <=": "switched", "6: 6 1 -> 0": "switched", "7: 6 || -> &&": "switched",
		"8: 6 > -> >=": "switched", "9: 6 && -> ||": "switched", "10: 7 0 -> 1": "switched",
		"11: 10 1 -> 0":   "pattern",
		"12: 13 1 -> 0":   "array length in a type",
		"13: 13 0 -> 1":   "switched",
		"14: 13 1 -> 0":   "array repeat length",
		"15: 14 delete !": "switched", "16: 14 && -> ||": "switched",
		"17: 14 0 -> 1":   "tuple field index",
		"18: 14 == -> !=": "switched", "19: 14 1 -> 0": "switched",
		"20: 15 0 -> 1": "macro argument", "21: 15 1 -> 0": "macro argument",
		"22: 16 0 -> 1": "switched", "23: 16 + -> -": "switched", "24: 16 0 -> 1": "switched",
		"25: 17 / -> *": "switched", "26: 17 1 -> 0": "switched", "27: 17 + -> -": "switched",
		"28: 17 delete -": "switched", "29: 17 + -> -": "switched",
		"30: 20 + -> -": "switched", "31: 22 - -> +": "switched",
		"32: 23 > -> >=": "switched", "33: 23 1 -> 0": "switched", "34: 23 1 -> 0": "switched", "35: 23 + -> -": "switched",
		"36: 24 || -> &&": "switched", "37: 24 true -> false": "switched", "38: 24 + -> -": "switched",
		"39: 24 - -> +": "switched", "40: 24 1 -> 0": "switched", "41: 24 + -> -": "switched",
		"42: 24 1 -> 0":   "tuple field index",
		"43: 28 * -> /":   "const fn",
		"44: 32 && -> ||": "switched", "45: 32 && -> ||": "switched", "46: 32 || -> &&": "switched",
		"47: 37 delete -": "switched", "48: 37 + -> -": "switched", "49: 37 1 -> 0": "switched",
	}
	if !reflect.DeepEqual(fate, want) {
		for k, v := range want {
			if fate[k] != v {
				t.Errorf("%s: got %q, want %q", k, fate[k], v)
			}
		}
		for k, v := range fate {
			if _, ok := want[k]; !ok {
				t.Errorf("unexpected site %s: %q", k, v)
			}
		}
	}
	if len(spans) != 38 {
		t.Errorf("%d switch spans, want one per switched site (38)", len(spans))
	}
	text := string(out)
	helperAt := strings.Index(text, "\n#[doc(hidden)]\n#[allow(dead_code, unused, non_snake_case, clippy::all)]\nmod __coderefinery_mutants {")
	if helperAt < 0 || !strings.HasSuffix(text, rustHelper) {
		t.Fatalf("no helper module at the end:\n%s", text)
	}
	if got, orig := strings.Count(text[:helperAt], "\n"), strings.Count(rustSchemataSource, "\n"); got != orig {
		t.Fatalf("the instrumented file has %d lines before the helper, the original %d:\n%s", got, orig, out)
	}
	for _, line := range []string{
		// one branch runs: the operands appear in both, evaluated once
		"    let total = if __coderefinery_mutants::on(4) { n / 2 } else { n * 2 };",
		// the && / || chain is switched whole: the textual mutant regroups it
		"pub fn chain(a: bool, b: bool, c: bool, d: bool) -> bool {\n    if __coderefinery_mutants::on(44) { a || b && c || d } else { " +
			"if __coderefinery_mutants::on(45) { a && b || c || d } else { if __coderefinery_mutants::on(46) { a && b && c && d } else { a && b && c || d } } }",
		// a literal is switched with the operator around it, where rustc's lints see it; an operand gets parentheses
		"(if __coderefinery_mutants::on(25) { total * 1 } else { if __coderefinery_mutants::on(26) { total / 0 } else { total / 1 } })",
		// a let-else initializer keeps its parentheses; an index read as a value is switched whole
		"let Some(w) = (if if __coderefinery_mutants::on(32) { v.len() >= 1 } else {",
		"{ Some(if __coderefinery_mutants::on(34) { v[0] } else { v[1] }) } else { None }) else {",
		// the mutant branch is one line, the comment dropped; the original keeps its lines
		"    let q = if __coderefinery_mutants::on(31) { s.len() as u32 + n                   + first } else { " +
			"(if __coderefinery_mutants::on(30) { s.len() as u32 - n } else { s.len() as u32 + n })\n        // the other side\n        - first };",
		// an inline module reaches the helper through super
		"        if super::__coderefinery_mutants::on(48) { -x - 1 } else {",
	} {
		if !strings.Contains(text, line) {
			t.Errorf("missing %q in:\n%s", line, out)
		}
	}
}

// An index literal is switched with its index expression where the
// element is read, alone where the element is a place (assigned, borrowed):
// a switched place would stand for a copy.
func TestRustSchemataSwitchesAnIndexWholeOnlyWhereItIsRead(t *testing.T) {
	src := "pub fn f(v: &mut Vec<u32>, a: [u32; 2]) -> u32 {\n    v[0] += 1;\n    let r = &v[1];\n    a[0] + *r\n}\n"
	_, out, _, fate := instrumentRustSource(t, src, nil)
	if len(fate) != 5 {
		t.Fatalf("fates %v", fate)
	}
	for _, line := range []string{
		"    v[if __coderefinery_mutants::on(1) { 1 } else { 0 }] += if __coderefinery_mutants::on(2) { 0 } else { 1 };\n",
		"    let r = &v[if __coderefinery_mutants::on(3) { 0 } else { 1 }];\n",
		"    if __coderefinery_mutants::on(5) { a[0] - *r } else { (if __coderefinery_mutants::on(4) { a[1] } else { a[0] }) + *r }\n",
	} {
		if !strings.Contains(string(out), line) {
			t.Errorf("missing %q in:\n%s", line, out)
		}
	}
}

// rustSmokeMain prints what price, chain and neg return over inputs that
// tell most mutants apart; a panic prints as None.
const rustSmokeMain = `
fn main() {
    std::panic::set_hook(Box::new(|_| {}));
    for n in [0u32, 1, 2, 3, 60] {
        for vip in [false, true] {
            for v in [&[1u32][..], &[1, 2], &[5, 0, 7]] {
                print!("{:?} ", std::panic::catch_unwind(|| price(n, vip, P(n % 2, 3), v)).ok());
            }
        }
    }
    for i in 0..16 {
        print!("{} ", chain(i & 1 != 0, i & 2 != 0, i & 4 != 0, i & 8 != 0));
    }
    println!("{}", inner::neg(3));
}
`

func rustcOrSkip(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("compiles Rust programs")
	}
	if err := exec.Command("rustc", "--version").Run(); err != nil {
		t.Skip("no rustc")
	}
}

// rustc compiles src (with rustSmokeMain) into bin; it returns the ids of
// the switches rustc's errors fall in (innermost span, as the engine maps
// them), or fails the test on an error no switch holds.
func rustc(t *testing.T, dir, bin string, src []byte, spans []rustSpan, ids map[siteRef]int) map[int]bool {
	t.Helper()
	file := filepath.Join(dir, bin+".rs")
	writeFile(t, file, string(src)+rustSmokeMain)
	cmd := exec.Command("rustc", "--edition", "2021", "--error-format=json", "-o", filepath.Join(dir, bin), file)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	bad := map[int]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		var d struct {
			Level string `json:"level"`
			Spans []struct {
				ByteStart int  `json:"byte_start"`
				IsPrimary bool `json:"is_primary"`
			} `json:"spans"`
		}
		if json.Unmarshal([]byte(line), &d) != nil || d.Level != "error" || len(d.Spans) == 0 {
			continue
		}
		ref, ok := innermost(spans, d.Spans[0].ByteStart)
		if !ok {
			t.Fatalf("%s: an error outside every switch:\n%s", bin, line)
		}
		bad[ids[ref]] = true
	}
	if len(bad) == 0 {
		t.Fatalf("%s does not compile:\n%s", bin, out)
	}
	return bad
}

// Smoke: for every switched site, the instrumented program with the
// site's id active prints what the textual mutant prints, and with no id
// what the original prints. The switches rustc rejects are demoted as the
// engine demotes them: by the span of each error.
func TestRustSchemataSwitchedMutantsBehaveLikeTheTextualMutants(t *testing.T) {
	rustcOrSkip(t)
	dir := tempRoot(t)
	off := map[int]bool{}
	var sites []Site
	var fate map[string]string
	for round := 0; ; round++ {
		var out []byte
		var spans []rustSpan
		sites, out, spans, fate = instrumentRustSource(t, rustSchemataSource, off)
		ids := map[siteRef]int{}
		for i := range sites {
			ids[siteRef{0, i}] = i + 1
		}
		bad := rustc(t, dir, "schemata", out, spans, ids)
		if bad == nil {
			break
		}
		if round == 5 {
			t.Fatalf("still failing after %d rounds: %v", round, bad)
		}
		for id := range bad {
			off[id] = true
		}
	}
	// rustc's unconditional_panic rejects these mutant branches as it rejects
	// the textual mutants: total / 0, and arr[1] of a one-element array
	if !reflect.DeepEqual(off, map[int]bool{24: true, 26: true}) {
		t.Fatalf("demoted %v, want 24 and 26", off)
	}
	if rustc(t, dir, "plain", []byte(rustSchemataSource), nil, nil) != nil {
		t.Fatal("the original does not compile")
	}
	run := func(bin string, mutant int) string {
		t.Helper()
		cmd := exec.Command(filepath.Join(dir, bin))
		cmd.Env = append(os.Environ(), MutantEnv+"="+strconv.Itoa(mutant))
		b, err := cmd.Output()
		if err != nil {
			return "exit: " + err.Error()
		}
		return string(b)
	}
	original := run("plain", 0)
	if got := run("schemata", 0); got != original {
		t.Fatalf("no active mutant: got\n%s\nwant\n%s", got, original)
	}
	switched, differ := 0, 0
	for i, s := range sites {
		if fate[fmt.Sprintf("%d: %d %s", i+1, s.Line, s.Description())] != "switched" {
			continue
		}
		switched++
		bin := fmt.Sprintf("mutant%d", i+1)
		if bad := rustc(t, dir, bin, applySite([]byte(rustSchemataSource), s.Start, s.End, s.Mutant), nil, nil); bad != nil {
			t.Fatalf("%s: the textual mutant does not compile", bin)
		}
		got, want := run("schemata", i+1), run(bin, 0)
		if got != want {
			t.Errorf("%d %s: switched prints\n%s\ntextual prints\n%s", s.Line, s.Description(), got, want)
		}
		if got != original {
			differ++
		} else {
			t.Logf("same output as the original: %d %s", s.Line, s.Description())
		}
	}
	if switched != 36 || differ != 26 { // ok || true hides line 14 and the else of line 24
		t.Fatalf("%d switched sites, %d tell apart from the original", switched, differ)
	}
}

func TestACargoCallRunsOnMirrorsWhenItInstrumentsCoverageOrReusesABuild(t *testing.T) {
	for _, k := range append(rustCoverageVars, "CARGO_LLVM_COV") {
		t.Setenv(k, "")
	}
	got := map[string]string{}
	for name, c := range map[string]*testplan.Call{
		"nextest":         {Runner: "cargo nextest", Argv: strings.Fields("cargo nextest run --workspace")},
		"cargo test":      {Runner: "cargo test", Argv: strings.Fields("cargo test -p app -- --test-threads 1")},
		"rustflags":       {Runner: "cargo nextest", Argv: strings.Fields("cargo nextest run"), Env: []string{"RUSTFLAGS=-C instrument-coverage"}},
		"config":          {Runner: "cargo test", Argv: []string{"cargo", "test", "--config", "build.rustflags=['-Cinstrument-coverage']"}},
		"archive":         {Runner: "cargo nextest", Argv: strings.Fields("cargo nextest run --archive-file a.tar.zst")},
		"archive in args": {Runner: "cargo nextest", Argv: strings.Fields("cargo nextest run -- --archive-file")},
	} {
		ok, why := schemataFor(EngineSchemata, &TestCommand{Call: c})
		got[name] = fmt.Sprint(ok, " ", why)
	}
	cover := "false the call instruments coverage (-C instrument-coverage): its test processes would write their profiles into the project"
	want := map[string]string{
		"nextest": "true ", "cargo test": "true ", "archive in args": "true ", "rustflags": cover, "config": cover,
		"archive": "false the call runs a build made elsewhere (--archive-file), which the schemata engine cannot instrument",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("engines\n got %v\nwant %v", got, want)
	}
	t.Setenv("CARGO_LLVM_COV", "1") // under cargo llvm-cov
	if ok, why := schemataFor(EngineSchemata, &TestCommand{Call: &testplan.Call{Runner: "cargo test", Argv: []string{"cargo", "test"}}}); ok || why != cover[6:] {
		t.Fatalf("under cargo llvm-cov: %v %q", ok, why)
	}
}

func TestTheBuildArgvBuildsOnlyAndNeverInTheUsersTargetDir(t *testing.T) {
	argv := []string{"cargo", "nextest", "run", "-p", "app", "--target-dir", "mine", "-E", "binary(price)", "--", "--target-dir=x"}
	got := buildArgv(withTargetDir(argv, "/run/target"))
	want := []string{"cargo", "nextest", "run", "--no-run", "--cargo-message-format", "json", "-p", "app", "--target-dir", "/run/target",
		"-E", "binary(price)", "--", "--target-dir=x"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	if got := withTargetDir([]string{"cargo", "nextest", "run", "--target-dir=t"}, "/r"); got[3] != "--target-dir=/r" {
		t.Fatalf("the = form: %q", got)
	}
}

// fakeCargo stands in for the instrumented build: it reads the copy's
// src/lib.rs and fails with rustc's JSON when switch 2 is in it (an error
// in that switch's span) or switch 4 is (an error at the file's first
// byte: no switch holds it).
const fakeCargo = `f=$CODEREFINERY_RUSTC_TREE/src/lib.rs
rc=0
if grep -q 'on(2) {' "$f"; then
	at=$(grep -bo 'on(2)' "$f" | head -1 | cut -d: -f1)
	echo '{"reason":"compiler-message","message":{"level":"error","message":"mismatched types","spans":[{"file_name":"src/lib.rs","byte_start":'$at',"expansion":null}]}}'
	rc=1
fi
if grep -q 'on(4) {' "$f"; then
	echo '{"reason":"compiler-message","message":{"level":"error","message":"type annotations needed","spans":[{"file_name":"src/lib.rs","byte_start":0,"expansion":null}]}}'
	rc=1
fi
echo '{"reason":"compiler-message","message":{"level":"error","message":"aborting due to 1 previous error","spans":[]}}'
exit $rc
`

// A switch rustc's error falls in is demoted at once; an error no switch
// holds is bisected over the file's switches until the one it comes with
// is found. Every other site stays switched, and the copy holds them.
func TestRustSchemataDemotesWhatRustcRejectsAndBisectsTheRest(t *testing.T) {
	root := tempRoot(t)
	// cargo metadata runs for real: a cargo that is on PATH but cannot run
	// (a rustup proxy with no toolchain for this HOME) is as good as none
	probe := exec.Command("cargo", "--version")
	probe.Dir = root
	if out, err := probe.CombinedOutput(); err != nil {
		t.Skipf("no usable cargo (cargo metadata): %v %s", err, out)
	}
	writeFile(t, filepath.Join(root, "Cargo.toml"), "[package]\nname = \"fake\"\nversion = \"0.1.0\"\nedition = \"2021\"\n")
	src := "pub fn f(a: u32, b: u32) -> u32 {\n    let x = a + b;\n    let y = a * b;\n    let z = a - b;\n    x + y + z\n}\n"
	lib := writeFile(t, filepath.Join(root, "src", "lib.rs"), src)
	fake := writeFile(t, filepath.Join(root, "fake-cargo.sh"), fakeCargo)
	run, err := openRunDir(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = run.close() })
	sites := sitesOf(t, root, "src/lib.rs", src)
	tc := &TestCommand{Tool: "nextest", Call: &testplan.Call{Runner: "cargo nextest", Argv: []string{"cargo", "nextest", "run"}},
		Command: func(string, string, []string) Command { return Command{Argv: []string{"sh", fake}} }}
	e := &engine{root: root, run: run, req: Request{ModuleDir: root, TimeoutFactor: 10, MaxWorkers: 2, Command: tc},
		files: []*fileSites{{File: File{Path: "src/lib.rs"}, abs: lib, data: []byte(src), sites: sites}}}
	for i := range sites {
		e.toRun = append(e.toRun, siteRef{0, i})
	}
	s, err := newRustSchemata(e)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.prepare(context.Background(), e, &groupPlan{tc: *tc}, e.toRun); err != nil {
		t.Fatal(err)
	}
	ids := map[int]int{}
	for ref, id := range s.ids {
		ids[ref.site] = id
	}
	fell := map[int]string{}
	for ref, why := range s.fell {
		fell[ref.site] = why
	}
	if !reflect.DeepEqual(ids, map[int]int{0: 1, 2: 3, 4: 5}) || !reflect.DeepEqual(fell, map[int]string{
		1: "the switch does not compile", 3: "the switch does not compile (found by bisection)"}) {
		t.Fatalf("switched %v, fell back %v; notes %q", ids, fell, e.notes)
	}
	// 1: switch 2 demoted; 2: switch 4's error outside; bisection: 1 and 3
	// build, then 4 alone fails; 5: the build with 1, 3 and 5
	if s.builds != 5 || s.nslots != 1 {
		t.Fatalf("%d builds, %d slots", s.builds, s.nslots)
	}
	copied, err := os.ReadFile(filepath.Join(s.tree, "src", "lib.rs"))
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int]bool{1: true, 2: false, 3: true, 4: false, 5: true} {
		if got := strings.Contains(string(copied), "on("+strconv.Itoa(id)+") {"); got != want {
			t.Errorf("switch %d in the copy: %v, want %v\n%s", id, got, want, copied)
		}
	}
	if info, err := os.Lstat(filepath.Join(s.tree, "Cargo.toml")); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the copy links the project's other files: %v %v", info, err)
	}
	if !strings.Contains(s.stats(), "schemata: 3 site(s) switched, 2 by fallback; 5 build(s) of test binaries, 0 fallback run(s), 1 fallback slot(s)") {
		t.Errorf("stats %q", s.stats())
	}
	if after, _ := os.ReadFile(lib); string(after) != src {
		t.Error("the project's file changed")
	}
}
