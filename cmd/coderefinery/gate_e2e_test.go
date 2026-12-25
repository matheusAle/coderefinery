package main

// End to end: `measure --base REF --gate` (design-monorepo §11.3, §11.4;
// design-cli §4.5) on scripted git repositories of a small Go module and on
// fixtures/monorepo-go and monorepo-js: the finding ratchet (the cases of
// the old diff, ported), metric gates (no-drop with tolerance, changed
// lines), first-judged survivors, deferral to another suite, the no-cache
// fallback to history, coverage-ignore pragmas and the require layers.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// branchy is a Go function whose CC is cases+1 and that no test covers:
// CRAP = CC² + CC (cases 9: CC 10, CRAP 110; cases 1: CC 2, CRAP 6).
func branchy(name string, cases int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "func %s(n int) int {\n\tswitch n {\n", name)
	for i := 1; i <= cases; i++ {
		fmt.Fprintf(&b, "\tcase %d:\n\t\treturn %d\n", i, i*10)
	}
	b.WriteString("\t}\n\treturn 0\n}\n")
	return b.String()
}

// goRepo is a git repository on branch main holding a Go module whose
// calc.go is header + the given functions, with one passing test of Add.
func goRepo(t *testing.T, funcs ...string) string {
	t.Helper()
	dir := filepath.Join(discover.Resolve(t.TempDir()), "proj")
	if err := os.MkdirAll(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	testutil.InitRepo(t, dir)
	testutil.WriteFile(t, filepath.Join(dir, "go.mod"), "module example.com/proj\n\ngo 1.21\n")
	testutil.WriteFile(t, filepath.Join(dir, ".gitignore"),
		"/.coderefinery/*\n!/.coderefinery/config.json\n!/.coderefinery/history/\n!/.coderefinery/decisions/\n")
	writeCalc(t, dir, "calc.go", funcs...)
	testutil.WriteFile(t, filepath.Join(dir, "calc_test.go"), "package calc\n\nimport \"testing\"\n\n"+
		"func TestAdd(t *testing.T) {\n\tif Add(2, 3) != 5 {\n\t\tt.Fatal(\"add\")\n\t}\n}\n")
	commitAll(t, dir, "base")
	testutil.Git(t, dir, "branch", "-M", "main")
	return dir
}

func writeCalc(t *testing.T, dir, file string, funcs ...string) {
	t.Helper()
	src := "package calc\n\n// Add adds.\nfunc Add(a, b int) int { return a + b }\n"
	for _, f := range funcs {
		src += "\n" + f
	}
	testutil.WriteFile(t, filepath.Join(dir, file), src)
}

func commitAll(t *testing.T, dir, msg string) {
	t.Helper()
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", msg)
}

// goCall is the measure call of goRepo's module.
var goCall = []string{"--suite", "test", "--", "go", "test", "./..."}

// judgeBase measures, assays and refines the checked-out commit.
func judgeBase(t *testing.T, dir string) {
	t.Helper()
	measureOK(t, dir, goCall...)
	for _, cmd := range []string{"assay", "refine"} {
		if code, _, stderr := runCapture([]string{cmd, "--root", dir, "--report-only"}, "v0.0.0-test"); code != 0 {
			t.Fatalf("%s: exit %d\n%s", cmd, code, stderr)
		}
	}
}

const crapGrade = "crap:calc.go#example.com/proj/Grade"

// versionCalc is calc.go of the never-judged scenario: Valid on line 4
// (the only line the base mutates), Version's condition on line 8, its
// early return on line 9, its sum on line 11, then Grade.
func versionCalc(cond, early string, gradeCases int) string {
	return "package calc\n\n// Valid reports whether v is a version number.\nfunc Valid(v int) bool { return v > 0 }\n\n" +
		"// Version is major.minor as one number, -1 when either is negative.\nfunc Version(major, minor int) int {\n" +
		"\t" + cond + " {\n\t\t" + early + "\n\t}\n\treturn major*100 + minor\n}\n\n" + branchy("Grade", gradeCases)
}

// versionTests checks Version with a negative pair and, when sum, the
// exact sum (weak: only that it is not 0).
func versionTests(sum bool) string {
	check := "Version(1, 2) != 102"
	if !sum {
		check = "Version(1, 2) == 0"
	}
	return "package calc\n\nimport \"testing\"\n\nfunc TestValid(t *testing.T) {\n\tif !Valid(1) || Valid(0) {\n\t\tt.Fatal(\"valid\")\n\t}\n}\n\n" +
		"func TestVersion(t *testing.T) {\n\tif Version(-1, -1) != -1 || " + check + " {\n\t\tt.Fatal(\"version\")\n\t}\n}\n"
}

const (
	versionCond  = "if major < 0 || minor < 0"
	versionEarly = "return -1"
	versionFn    = "survivor:calc.go#example.com/proj/defn/Version#"
	versionOr    = versionFn + "logical:||→&&#0" // Version(-1, -1) and Version(1, 2) cannot tell || from &&
)

// gated is one `measure --json … --gate` run with its gates section.
type gated struct {
	code           int
	stdout, stderr string
	v              struct {
		Baseline struct {
			From, Ref, Commit, Branch string
			MergeBase                 string `json:"merge_base"`
			Snapshot                  int64
		}
		Metrics []struct {
			Gate, Rule, Status, Reason string
			Before, After              *float64
			Limit                      float64
			Hit, Of                    int
		}
		Ratchet struct {
			Entries []struct {
				Class    findings.Status `json:"class"`
				Key      findings.Key    `json:"key"`
				From     findings.Key    `json:"from"`
				Line     int             `json:"line"`
				Note     string          `json:"note"`
				Before   *float64        `json:"before"`
				After    *float64        `json:"after"`
				Gates    bool            `json:"gates"`
				Accepted *struct {
					Who string `json:"who"`
					Why string `json:"why"`
				} `json:"accepted"`
			} `json:"entries"`
			Totals []struct {
				Name          string
				Before, After *float64
			} `json:"totals"`
			Regressions int `json:"regressions"`
		}
		Pragmas []struct {
			File  string
			Line  int
			Gates bool
		} `json:"coverage_ignore"`
		Deferred []struct {
			File   string
			Line   int
			Reason string
		} `json:"deferred_lines"`
		Missing []string `json:"missing_layers"`
		Exit    int
	}
	gates bool // the document has a gates section
}

// gateRun runs `measure --root dir --json` with args (flags, then -- and
// the command) and decodes sections.gates.
func gateRun(t *testing.T, dir string, args ...string) gated {
	t.Helper()
	code, stdout, stderr := runCapture(append([]string{"measure", "--root", dir, "--json"}, args...), "v0.0.0-test")
	g := gated{code: code, stdout: stdout, stderr: stderr}
	var doc struct {
		Command  string                     `json:"command"`
		Sections map[string]json.RawMessage `json:"sections"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil || doc.Command != "measure" {
		t.Fatalf("measure exit %d: stdout is not the measure document: %v\n%s\nstderr:\n%s", code, err, stdout, stderr)
	}
	raw, ok := doc.Sections["gates"]
	if !ok {
		return g
	}
	g.gates = true
	if err := json.Unmarshal(raw, &g.v); err != nil {
		t.Fatal(err)
	}
	return g
}

// gate is gateRun of goRepo's call against main with the --gate KEY=VALUE
// pairs of extra (its other arguments are measure flags and values).
func gate(t *testing.T, dir string, extra ...string) gated {
	t.Helper()
	args := []string{"--base", "main", "--gate"}
	for _, a := range extra {
		if strings.Contains(a, "=") && !strings.HasPrefix(a, "-") {
			args = append(args, "--gate", a)
		} else {
			args = append(args, a)
		}
	}
	return gateRun(t, dir, append(args, goCall...)...)
}

// classes is "<class> <key>" per ratchet entry, sorted.
func (g gated) classes() []string {
	var out []string
	for _, e := range g.v.Ratchet.Entries {
		out = append(out, string(e.Class)+" "+string(e.Key))
	}
	slices.Sort(out)
	return out
}

// total is "<before> → <after>" of a ratchet totals line.
func (g gated) total(name string) string {
	for _, t := range g.v.Ratchet.Totals {
		if t.Name == name {
			return fmt.Sprintf("%s → %s", opt(t.Before), opt(t.After))
		}
	}
	return "absent"
}

// metric is "<before> → <after> <hit>/<of> <status>" of a metric rule.
func (g gated) metric(gate, rule string) string {
	for _, m := range g.v.Metrics {
		if m.Gate == gate && m.Rule == rule {
			return fmt.Sprintf("%s → %s %d/%d %s", opt(m.Before), opt(m.After), m.Hit, m.Of, m.Status)
		}
	}
	return "absent"
}

func opt(v *float64) string {
	if v == nil {
		return "n/a"
	}
	return fmt.Sprintf("%g", *v)
}

func wantGateClasses(t *testing.T, g gated, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := g.classes(); !slices.Equal(got, want) {
		t.Fatalf("entries %q, want %q\nstderr:\n%s", got, want, g.stderr)
	}
}

func wantGateExit(t *testing.T, g gated, want int) {
	t.Helper()
	if g.code != want {
		t.Fatalf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s", g.code, want, g.stdout, g.stderr)
	}
}

// gateText runs the text form of gate.
func gateText(t *testing.T, dir string, extra ...string) (int, string) {
	t.Helper()
	args := []string{"measure", "--root", dir, "--base", "main", "--gate"}
	for _, a := range extra {
		args = append(args, "--gate", a)
	}
	code, stdout, _ := runCapture(append(args, goCall...), "v0.0.0-test")
	return code, stdout
}

func wantText(t *testing.T, stdout string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(stdout, w) {
			t.Errorf("text lacks %q:\n%s", w, stdout)
		}
	}
}

// --- the finding ratchet: the old diff's cases, through measure --gate ---

func TestGateNewOffenderFails(t *testing.T) {
	dir := goRepo(t, branchy("Small", 1))
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	writeCalc(t, dir, "calc.go", branchy("Small", 1), branchy("Grade", 13))

	g := gate(t, dir)
	wantGateExit(t, g, 3)
	wantGateClasses(t, g, "new "+crapGrade)
	e := g.v.Ratchet.Entries[0]
	if !e.Gates || e.Before != nil || e.After == nil || *e.After != 210 { // CC 14: 14² + 14
		t.Fatalf("new entry %+v", e)
	}
	eqCall(t, "crap total", g.total("crap"), "0 → 1")
	eqCall(t, "a clean base in the store", []string{g.v.Baseline.From, g.v.Baseline.Ref}, []string{"store", "main"})
	eqCall(t, "the verdict's exit", g.v.Exit, 3)

	// The text: the gates block, then the ratchet's tables.
	code, stdout := gateText(t, dir)
	wantText(t, stdout, "gates: FAIL · . test · baseline: store (main ", "findings", "1 new", "FAIL (new)",
		"CRAP ≥ 10 functions", "0 → 1", "(+1)", "New: fails the ratchet (1)", string(findings.Key(crapGrade).Short()), "210.0")
	eqCall(t, "text exit", code, 3)
}

func TestGateImprovementPassesAndTheFloorMoves(t *testing.T) {
	dir := goRepo(t, branchy("Grade", 9), branchy("Other", 10))
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	writeCalc(t, dir, "calc.go", branchy("Grade", 1), branchy("Other", 10)) // CRAP 110 → 6

	g := gate(t, dir)
	wantGateExit(t, g, 0)
	wantGateClasses(t, g, "fixed "+crapGrade, "unchanged crap:calc.go#example.com/proj/Other")
	eqCall(t, "crap total", g.total("crap"), "2 → 1")

	// Merged: the next change is held to the new floor (1), and putting
	// Grade back is a new offender again.
	commitAll(t, dir, "split Grade")
	testutil.Git(t, dir, "checkout", "-q", "main")
	testutil.Git(t, dir, "merge", "-q", "--ff-only", "feature")
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "next")
	writeCalc(t, dir, "calc.go", branchy("Grade", 9), branchy("Other", 10))
	g = gate(t, dir)
	wantGateExit(t, g, 3)
	wantGateClasses(t, g, "new "+crapGrade, "unchanged crap:calc.go#example.com/proj/Other")
	eqCall(t, "crap total after the merge", g.total("crap"), "1 → 2")
}

func TestGateUnchangedDebtPasses(t *testing.T) {
	dir := goRepo(t, branchy("Grade", 9))
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	testutil.WriteFile(t, filepath.Join(dir, "more.go"), "package calc\n\n// Twice doubles.\nfunc Twice(n int) int { return 2 * n }\n")

	g := gate(t, dir)
	wantGateExit(t, g, 0)
	wantGateClasses(t, g, "unchanged "+crapGrade)
	eqCall(t, "crap total", g.total("crap"), "1 → 1")
	_, stdout := gateText(t, dir)
	wantText(t, stdout, "gates: PASS · . test", "1 unchanged", "Unchanged: old debt, not this change's (1)")
}

func TestGateWorsenedWarnsAndFailsWhenConfigured(t *testing.T) {
	dir := goRepo(t, branchy("Grade", 9))
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	writeCalc(t, dir, "calc.go", branchy("Grade", 11)) // CRAP 110 → 156

	g := gate(t, dir)
	wantGateExit(t, g, 0)
	wantGateClasses(t, g, "worsened "+crapGrade)
	if e := g.v.Ratchet.Entries[0]; e.Gates || *e.Before != 110 || *e.After != 156 {
		t.Fatalf("worsened entry %+v", e)
	}
	_, stdout := gateText(t, dir)
	wantText(t, stdout, "Worsened: reported, passes (gates.findings.worsened=warn) (1)")

	g = gate(t, dir, "findings.worsened=fail")
	wantGateExit(t, g, 3)
	wantGateClasses(t, g, "worsened "+crapGrade)
	if !g.v.Ratchet.Entries[0].Gates || g.v.Ratchet.Regressions != 1 {
		t.Fatalf("worsened with fail: %+v", g.v.Ratchet)
	}
	// The same rule from the config file.
	testutil.WriteFile(t, filepath.Join(dir, ".coderefinery", "config.json"), `{"gates": {"findings": {"worsened": "fail"}}}`)
	wantGateExit(t, gate(t, dir), 3)
}

func TestGateRenamedFileKeepsItsFindings(t *testing.T) {
	dir := goRepo(t, branchy("Grade", 9))
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	testutil.Git(t, dir, "mv", "calc.go", "grade.go")

	g := gate(t, dir)
	wantGateExit(t, g, 0)
	wantGateClasses(t, g, "unchanged crap:grade.go#example.com/proj/Grade")
	eqCall(t, "the base key", g.v.Ratchet.Entries[0].From, findings.Key(crapGrade))
}

func TestGateMovedFunctionKeepsItsFinding(t *testing.T) {
	dir := goRepo(t, branchy("Grade", 9))
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	// Moved down within the file (new code above it): the same key.
	writeCalc(t, dir, "calc.go", branchy("Small", 1), branchy("Grade", 9))
	g := gate(t, dir)
	wantGateExit(t, g, 0)
	wantGateClasses(t, g, "unchanged "+crapGrade)

	// Moved to another file of the package: paired with its old key.
	writeCalc(t, dir, "calc.go", branchy("Small", 1))
	testutil.WriteFile(t, filepath.Join(dir, "grading.go"), "package calc\n\n"+branchy("Grade", 9))
	g = gate(t, dir)
	wantGateExit(t, g, 0)
	wantGateClasses(t, g, "unchanged crap:grading.go#example.com/proj/Grade")
	eqCall(t, "the base key", g.v.Ratchet.Entries[0].From, findings.Key(crapGrade))
}

func TestGateAcceptedFindingDoesNotFailAndIsListed(t *testing.T) {
	dir := goRepo(t)
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	writeCalc(t, dir, "calc.go", branchy("Grade", 9))
	decisionsFile := filepath.Join(dir, ".coderefinery", "decisions", "decisions.jsonl")
	testutil.WriteFile(t, decisionsFile,
		`{"schema":1,"key":"`+crapGrade+`","verdict":"accept","who":"dev@example.com","why":"grading table","at":"2026-01-01T00:00:00Z","expires":null,"commit":""}`+"\n")

	g := gate(t, dir)
	wantGateExit(t, g, 0)
	wantGateClasses(t, g, "new "+crapGrade)
	e := g.v.Ratchet.Entries[0]
	if e.Gates || e.Accepted == nil || e.Accepted.Who != "dev@example.com" || e.Accepted.Why != "grading table" {
		t.Fatalf("accepted entry %+v", e)
	}
	_, stdout := gateText(t, dir)
	wantText(t, stdout, "gates: PASS", "1 accepted", "Accepted: never fail (1)", "accepted (dev@example.com: grading table)")

	// Expired: it gates again.
	testutil.WriteFile(t, decisionsFile,
		`{"schema":1,"key":"`+crapGrade+`","verdict":"accept","who":"dev@example.com","why":"grading table","at":"2026-01-01T00:00:00Z","expires":"2026-01-31","commit":""}`+"\n")
	g = gate(t, dir)
	wantGateExit(t, g, 3)
	if e := g.v.Ratchet.Entries[0]; !e.Gates || e.Accepted != nil {
		t.Fatalf("expired decision: entry %+v", e)
	}
}

// A gates.require layer this call did not measure is not judged (exit 4);
// a failed gate wins over it (3), and --base alone only reports.
func TestGateRequiredLayerNotMeasuredIsNotJudged(t *testing.T) {
	dir := goRepo(t, branchy("Grade", 9))
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	writeCalc(t, dir, "calc.go", branchy("Grade", 9), branchy("Small", 1))

	g := gate(t, dir, "require=mutants")
	wantGateExit(t, g, 4)
	eqCall(t, "missing layers", g.v.Missing, []string{"mutants"})
	_, stdout := gateText(t, dir, "require=mutants")
	wantText(t, stdout, "gates: NOT JUDGED", "require", "mutants not measured by this call", "NOT JUDGED")

	writeCalc(t, dir, "calc.go", branchy("Grade", 9), branchy("Late", 12))
	g = gate(t, dir, "require=mutants")
	wantGateExit(t, g, 3)
	eqCall(t, "missing layers beside the failure", g.v.Missing, []string{"mutants"})

	// Without --gate, --base only reports: no gates section, exit 0.
	plain := gateRun(t, dir, append([]string{"--base", "main"}, goCall...)...)
	if plain.code != 0 || plain.gates {
		t.Fatalf("--base without --gate: exit %d, gates section %v\n%s", plain.code, plain.gates, plain.stderr)
	}
	// --gate without --base is a usage error.
	if code, _, stderr := runCapture(append([]string{"measure", "--root", dir, "--gate"}, goCall...), "v0.0.0-test"); code != 1 ||
		!strings.Contains(stderr, "--gate needs --base REF") {
		t.Fatalf("--gate without --base: exit %d %q", code, stderr)
	}
}

// The old ratchet keys exit 1 naming the new one, from the config file and
// from --set (design-monorepo §14 P5).
func TestOldRatchetKeyExitsNamingTheNewKeyInTheBinary(t *testing.T) {
	dir := goRepo(t)
	code, _, stderr := runCapture(append([]string{"measure", "--root", dir, "--set", "ratchet.worsened=fail"}, goCall...), "v0.0.0-test")
	if code != 1 || !strings.Contains(stderr, "ratchet.worsened was removed: use gates.findings.worsened") {
		t.Fatalf("--set ratchet.worsened: exit %d %q", code, stderr)
	}
	testutil.WriteFile(t, filepath.Join(dir, ".coderefinery", "config.json"), `{"gate": {"require": ["coverage"]}}`)
	code, _, stderr = runCapture([]string{"assay", "--root", dir}, "v0.0.0-test")
	if code != 1 || !strings.Contains(stderr, "gate.require was removed: use gates.require") {
		t.Fatalf("gate.require in the config: exit %d %q", code, stderr)
	}
}

// --- metric gates ---

// calc.go's Add is covered (100 %); Twice, added uncovered, halves it.
func TestCoverageNoDropFailsBeyondTolerance(t *testing.T) {
	dir := goRepo(t)
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	writeCalc(t, dir, "calc.go", "// Twice doubles.\nfunc Twice(n int) int { return 2 * n }\n")

	g := gate(t, dir, "coverage.no-drop=true", "coverage.tolerance=49.9")
	wantGateExit(t, g, 3)
	eqCall(t, "100 % → 50 %, beyond 49.9 points", g.metric("coverage", "no-drop"), "100 → 50 0/0 fail")
	g = gate(t, dir, "coverage.no-drop=true", "coverage.tolerance=50")
	wantGateExit(t, g, 0)
	eqCall(t, "within 50 points", g.metric("coverage", "no-drop"), "100 → 50 0/0 pass")
	_, stdout := gateText(t, dir, "coverage.no-drop=true", "coverage.min=60")
	wantText(t, stdout, "gates: FAIL", "coverage  100.0 % → 50.0 %", "no-drop (tolerance 0)", "min 60 %", "FAIL")

	// The project level of the config, then --gate beating it.
	testutil.WriteFile(t, filepath.Join(dir, ".coderefinery", "config.json"),
		`{"gates": {"coverage": {"no-drop": true}, "projects": {".": {"coverage": {"tolerance": 50}}}}}`)
	wantGateExit(t, gate(t, dir), 0)
	wantGateExit(t, gate(t, dir, "coverage.tolerance=10"), 3)
}

// The changed-lines denominator is the changed lines ∩ the tool's
// executable lines: an edited comment and Add's unchanged line do not count.
func TestChangedLinesCoverageCountsOnlyAddedAndEditedLines(t *testing.T) {
	dir := goRepo(t)
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	testutil.WriteFile(t, filepath.Join(dir, "calc.go"), "package calc\n\n// Add adds two ints.\nfunc Add(a, b int) int { return a + b }\n\n"+
		"// Twice doubles.\nfunc Twice(n int) int { return 2 * n }\n\n// Thrice triples.\nfunc Thrice(n int) int { return 3 * n }\n")
	testutil.WriteFile(t, filepath.Join(dir, "thrice_test.go"), "package calc\n\nimport \"testing\"\n\n"+
		"func TestThrice(t *testing.T) {\n\tif Thrice(2) != 6 {\n\t\tt.Fatal(\"thrice\")\n\t}\n}\n")

	g := gate(t, dir, "coverage.changed-lines=60")
	wantGateExit(t, g, 3)
	eqCall(t, "Thrice ran, Twice did not: 1 of 2", g.metric("coverage", "changed-lines"), "n/a → 50 1/2 fail")
	wantGateExit(t, gate(t, dir, "coverage.changed-lines=50"), 0)
	_, stdout := gateText(t, dir, "coverage.changed-lines=60")
	wantText(t, stdout, "1/2 50.0 %", "changed-lines 60 %", "FAIL")
}

// --- first-judged survivors (the old diff's never-mutation-tested case) ---

// versionSurvivors is "<class> line <n> gates=<bool>" of each Version
// survivor entry, and whether one is the || → && site.
func (g gated) versionSurvivors() (classes map[string]int, or bool) {
	classes = map[string]int{}
	for _, e := range g.v.Ratchet.Entries {
		if strings.HasPrefix(string(e.Key), versionFn) {
			classes[fmt.Sprintf("%s line %d gates=%v", e.Class, e.Line, e.Gates)]++
			or = or || e.Key == versionOr
		}
	}
	return classes, or
}

// otherClasses is classes() without Version's survivors.
func (g gated) otherClasses() []string {
	var out []string
	for _, c := range g.classes() {
		if !strings.Contains(c, versionFn) {
			out = append(out, c)
		}
	}
	return out
}

func TestFirstJudgedSurvivorFailsOnlyOnAChangedLine(t *testing.T) {
	if testing.Short() {
		t.Skip("runs mutants on the base and each change")
	}
	dir := filepath.Join(discover.Resolve(t.TempDir()), "proj")
	if err := os.MkdirAll(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	testutil.InitRepo(t, dir)
	testutil.WriteFile(t, filepath.Join(dir, "go.mod"), "module example.com/proj\n\ngo 1.21\n")
	testutil.WriteFile(t, filepath.Join(dir, ".gitignore"), "/.coderefinery/*\n!/.coderefinery/history/\n")
	testutil.WriteFile(t, filepath.Join(dir, "calc.go"), versionCalc(versionCond, versionEarly, 9))
	testutil.WriteFile(t, filepath.Join(dir, "calc_test.go"), versionTests(true))
	commitAll(t, dir, "base")
	testutil.Git(t, dir, "branch", "-M", "main")
	// The base mutates Valid only (line 4): Version was never mutation-tested there.
	measureOK(t, dir, append([]string{"--mutants=all", "--lines", "4", "--min-timeout", "120"}, goCall...)...)
	assayAndRefine(t, dir)
	setCalc := func(cond, early string, gradeCases int) {
		testutil.WriteFile(t, filepath.Join(dir, "calc.go"), versionCalc(cond, early, gradeCases))
	}
	mutants := []string{"--mutants", "--min-timeout", "120"}

	// (a) The change rewrites the condition line: its survivors are new.
	testutil.Git(t, dir, "checkout", "-q", "-b", "swap")
	setCalc("if minor < 0 || major < 0", versionEarly, 9)
	g := gate(t, dir, mutants...)
	wantGateExit(t, g, 3)
	got, or := g.versionSurvivors()
	if n := got["new line 8 gates=true"]; n == 0 || len(got) != 1 || !or {
		t.Fatalf("Version survivors %v (|| → && among them: %v), want every one new on line 8 and gating\nstderr:\n%s", got, or, g.stderr)
	}
	for _, e := range g.v.Ratchet.Entries {
		if e.Key == versionOr && e.Note != "not mutation-tested on the base; on a changed line" {
			t.Fatalf("new survivor note %q", e.Note)
		}
	}
	eqCall(t, "other entries", g.otherClasses(), []string{"fixed zero-kill:example.com/proj::TestVersion", "unchanged " + crapGrade})

	// (b) The change edits another line of Version (and makes Grade worse):
	// Version's survivors are newly judged and pass; Grade is worsened.
	testutil.Git(t, dir, "checkout", "-q", "-f", "main")
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	setCalc(versionCond, versionEarly+" // either is negative", 11)
	g = gate(t, dir, mutants...)
	wantGateExit(t, g, 0)
	got, or = g.versionSurvivors()
	newly := got["newly-judged line 8 gates=false"]
	if newly == 0 || len(got) != 1 || !or {
		t.Fatalf("Version survivors %v (|| → && among them: %v), want every one newly judged on line 8, not gating\nstderr:\n%s", got, or, g.stderr)
	}
	eqCall(t, "other entries", g.otherClasses(), []string{"fixed zero-kill:example.com/proj::TestVersion", "worsened " + crapGrade})
	if g.v.Ratchet.Regressions != 0 || g.total("survivor") != fmt.Sprintf("0 → %d", newly) {
		t.Fatalf("regressions %d, survivors %s", g.v.Ratchet.Regressions, g.total("survivor"))
	}
	code, stdout, _ := runCapture(append([]string{"measure", "--root", dir, "--base", "main", "--gate", "--mutants", "--min-timeout", "120"},
		goCall...), "v0.0.0-test")
	wantText(t, stdout, fmt.Sprintf("%d newly judged · 1 worsened · 1 fixed", newly),
		fmt.Sprintf("Newly judged: never judged on the base, on lines this change did not touch; reported, passes (gates.findings.newly-judged=warn) (%d)", newly),
		string(findings.Key(versionOr).Short()), "not mutation-tested on the base")
	eqCall(t, "text exit", code, 0)
	// worsened=fail fails on Grade only: newly judged keeps its own rule (warn).
	g = gate(t, dir, append([]string{"findings.worsened=fail"}, mutants...)...)
	wantGateExit(t, g, 3)
	var gating []string
	for _, e := range g.v.Ratchet.Entries {
		if e.Gates {
			gating = append(gating, string(e.Class)+" "+string(e.Key))
		}
	}
	eqCall(t, "gating with worsened=fail", gating, []string{"worsened " + crapGrade})
	// ... and newly-judged=fail fails them too.
	g = gate(t, dir, append([]string{"findings.newly-judged=fail"}, mutants...)...)
	wantGateExit(t, g, 3)
	eqCall(t, "regressions with newly-judged=fail", g.v.Ratchet.Regressions, newly)

	// (c) Merged, and main mutation-tested in full: the next change that
	// edits Version finds its survivors unchanged.
	commitAll(t, dir, "comment, Grade")
	testutil.Git(t, dir, "checkout", "-q", "main")
	testutil.Git(t, dir, "merge", "-q", "--ff-only", "feature")
	measureOK(t, dir, append([]string{"--mutants=all", "--min-timeout", "120"}, goCall...)...) // a timed-out mutant counts as killed: not under load
	assayAndRefine(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "next")
	setCalc(versionCond, versionEarly+" // a negative part", 11)
	g = gate(t, dir, mutants...)
	wantGateExit(t, g, 0)
	if got, or = g.versionSurvivors(); got["unchanged line 8 gates=false"] != newly || len(got) != 1 || !or {
		t.Fatalf("Version survivors %v, want the %d of (b) unchanged\nstderr:\n%s", got, newly, g.stderr)
	}
	eqCall(t, "other entries", g.otherClasses(), []string{"unchanged " + crapGrade})

	// (d) A weaker test: Version's sum line, untouched by the change, now
	// has survivors. The base judged Version, so they are new (not newly
	// judged) and its mutation score is worsened. --mutants=all: a call
	// without --affected carries the kills of an unchanged function even
	// when its killing test changed (re-running them is P6's impact mode).
	testutil.WriteFile(t, filepath.Join(dir, "calc_test.go"), versionTests(false))
	g = gate(t, dir, "--mutants=all", "--min-timeout", "120")
	wantGateExit(t, g, 3)
	got, _ = g.versionSurvivors()
	if got["new line 11 gates=true"] == 0 || got["unchanged line 8 gates=false"] != newly || len(got) != 2 {
		t.Fatalf("Version survivors %v, want the sum line's new and the condition's %d unchanged\nstderr:\n%s", got, newly, g.stderr)
	}
	worse := false
	for _, e := range g.v.Ratchet.Entries {
		if e.Key == "survivor:calc.go#example.com/proj/defn/Version" {
			worse = e.Class == findings.Worsened && *e.After < *e.Before && !e.Gates
		}
	}
	if !worse {
		t.Fatalf("no worsened Version mutation score: %q", g.classes())
	}
}

// assayAndRefine assays and refines the checked-out commit's snapshot.
func assayAndRefine(t *testing.T, dir string) {
	t.Helper()
	for _, cmd := range []string{"assay", "refine"} {
		if code, _, stderr := runCapture([]string{cmd, "--root", dir, "--report-only"}, "v0.0.0-test"); code != 0 {
			t.Fatalf("%s: exit %d\n%s", cmd, code, stderr)
		}
	}
}

// --- deferral to another suite (design-monorepo §9.2, §13.3 G3) ---

// monorepoGoBase is fixtures/monorepo-go on main with lib/unit and
// svc/unit measured, assayed and refined, checked out on a feature branch;
// config, unless "", is its committed .coderefinery/config.json.
func monorepoGoBase(t *testing.T, config string) string {
	t.Helper()
	needTools(t, "go")
	root := copyFixture(t, "monorepo-go")
	if config != "" {
		testutil.WriteFile(t, filepath.Join(root, ".coderefinery", "config.json"), config)
	}
	gitRoot(t, root)
	testutil.Git(t, root, "branch", "-M", "main")
	callOK(t, root, "--project", "lib", "--suite", "unit", "--", "go", "test", "./...")
	callOK(t, root, "--project", "svc", "--suite", "unit", "--", "go", "test", "./...")
	assayAndRefine(t, root)
	testutil.Git(t, root, "checkout", "-q", "-b", "feature")
	return root
}

// editLine replaces line n (1-based) of the file at root/rel.
func editLine(t *testing.T, root, rel string, n int, line string) {
	t.Helper()
	path := filepath.Join(root, rel)
	lines := strings.Split(testutil.ReadFile(t, path), "\n")
	lines[n-1] = line
	testutil.WriteFile(t, path, strings.Join(lines, "\n"))
}

var libCall = []string{"--project", "lib", "--suite", "unit", "--base", "main", "--gate"}

// lib.go line 10 is Clamp's `return hi`: lib's own tests never take that
// arm, svc's "caps the discount" test does. Edited, it is an uncovered
// changed line of lib/unit, deferred to svc unit; PercentOf's line, which
// no suite covers, fails.
func TestUncoveredChangedLineCoveredByAnotherSuiteIsDeferred(t *testing.T) {
	root := monorepoGoBase(t, "")
	editLine(t, root, "lib/lib.go", 10, "\t\treturn hi // the ceiling")

	args := append(append([]string{}, libCall...), "--gate", "coverage.changed-lines=100", "--", "go", "test", "./...")
	g := gateRun(t, root, args...)
	wantGateExit(t, g, 0)
	eqCall(t, "deferred lines", g.v.Deferred, []struct {
		File   string
		Line   int
		Reason string
	}{{"lib/lib.go", 10, "covered by svc unit in the baseline"}})
	eqCall(t, "nothing left to judge", g.metric("coverage", "changed-lines"), "n/a → n/a 0/0 pass")
	code, stdout, _ := runCapture(append([]string{"measure", "--root", root}, args...), "v0.0.0-test")
	wantText(t, stdout, "gates: PASS · lib unit · baseline: store (main ", "pass (every uncovered changed line deferred)",
		"deferred", "uncovered line lib/lib.go:10",
		"(covered by svc unit in the baseline)", "judged by store merge")
	eqCall(t, "text exit", code, 0)

	editLine(t, root, "lib/lib.go", 27, "\treturn part / total * 100 // a percentage")
	g = gateRun(t, root, args...)
	wantGateExit(t, g, 3)
	eqCall(t, "PercentOf's line: covered by nobody", g.metric("coverage", "changed-lines"), "n/a → 0 0/1 fail")
	eqCall(t, "still deferred", len(g.v.Deferred), 1)
}

// lib.go line 9 is Clamp's `if n > hi`: lib/unit covers it and leaves its
// boundary mutant alive; the baseline shows svc unit covering Clamp, and
// svc's suite mutates lib's covered sites (projects.svc.mutants.scope
// covered, design-monorepo §13.12), so the survivors are deferred. Half,
// new and covered by lib's test only, has survivors that are new and fail.
// Under svc's default scope, project, svc never runs Clamp's sites, so the
// survivor is not deferred to it.
func TestSurvivorCoveredByAnotherSuiteIsDeferred(t *testing.T) {
	if testing.Short() {
		t.Skip("runs mutants")
	}
	root := monorepoGoBase(t, `{"projects": {"svc": {"mutants": {"scope": "covered"}}}}`)
	editLine(t, root, "lib/lib.go", 9, "\tif n > hi { // above the range")
	testutil.WriteFile(t, filepath.Join(root, "lib", "half.go"), "package lib\n\nfunc Half(n float64) float64 {\n\tif n > 0 {\n\t\treturn n / 2\n\t}\n\treturn 0\n}\n")
	testutil.WriteFile(t, filepath.Join(root, "lib", "half_test.go"), "package lib\n\nimport \"testing\"\n\n"+
		"func TestHalf(t *testing.T) {\n\tif Half(4) != 2 {\n\t\tt.Fatal(\"half\")\n\t}\n}\n")

	g := gateRun(t, root, append(append([]string{}, libCall...), "--mutants", "--lines", "4,9", "--min-timeout", "120",
		"--", "go", "test", "./...")...)
	wantGateExit(t, g, 3)
	classes := map[string]int{}
	for _, e := range g.v.Ratchet.Entries {
		if e.Key.Kind() != findings.Survivor || !strings.Contains(string(e.Key), "#") {
			continue
		}
		file, _, _ := strings.Cut(e.Key.Subject(), "#")
		classes[fmt.Sprintf("%s %s:%d gates=%v %s", e.Class, file, e.Line, e.Gates, e.Note)]++
	}
	deferred := classes["deferred lib/lib.go:9 gates=false covered by svc unit in the baseline"]
	fresh := classes["new lib/half.go:4 gates=true base not judged (gaps); in changed code"]
	if deferred == 0 || fresh == 0 || len(classes) != 2 {
		t.Fatalf("survivors %v: want Clamp's deferred, Half's new\nstderr:\n%s", classes, g.stderr)
	}
	var gating []string
	for _, e := range g.v.Ratchet.Entries {
		if e.Gates && e.Key.Kind() != findings.Survivor {
			gating = append(gating, string(e.Class)+" "+string(e.Key))
		}
	}
	// TestHalf kills none of Half's mutants: a new zero-kill test.
	eqCall(t, "the other gating entries", gating, []string{"new zero-kill:example.com/mono/lib::TestHalf"})
	eqCall(t, "regressions: Half's survivors and TestHalf, never the deferred", g.v.Ratchet.Regressions, fresh+1)
	code, stdout, _ := runCapture(append([]string{"measure", "--root", root}, append(append([]string{}, libCall...), "--mutants", "--lines",
		"4,9", "--min-timeout", "120", "--", "go", "test", "./...")...), "v0.0.0-test")
	wantText(t, stdout, fmt.Sprintf("%d deferred", deferred), "deferred  survivor", "lib/lib.go:9",
		"(covered by svc unit in the baseline)", "judged by store merge", "Deferred: another suite covers the function in the baseline")
	eqCall(t, "text exit", code, 3)

	projectScope := gateRun(t, root, append(append([]string{"--set", "projects.svc.mutants.scope=project"}, libCall...), "--mutants", "--lines",
		"4,9", "--min-timeout", "120", "--", "go", "test", "./...")...)
	var clamp []string
	for _, e := range projectScope.v.Ratchet.Entries {
		if e.Key.Kind() == findings.Survivor && strings.HasPrefix(e.Key.Subject(), "lib/lib.go#") {
			clamp = append(clamp, string(e.Class))
		}
	}
	eqCall(t, "svc mutating its own files only: Clamp's survivors are new, none deferred", len(clamp) > 0 && !slices.Contains(clamp, "deferred"), true)
}

// --- no cache: history (design-monorepo §11.4, §13.3 G7) ---

func TestNoCacheFallsBackToHistoryForNoDrop(t *testing.T) {
	dir := goRepo(t, branchy("Grade", 9))
	// main records its line and commits it; the CI store is never saved.
	measureOK(t, dir, append([]string{"--record"}, goCall...)...)
	commitAll(t, dir, "record")
	baseCommit := strings.TrimSpace(testutil.Git(t, dir, "rev-parse", "HEAD~1"))
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	writeCalc(t, dir, "calc.go", branchy("Grade", 9), "// Twice doubles.\nfunc Twice(n int) int { return 2 * n }\n", branchy("Late", 12))

	empty := filepath.Join(discover.Resolve(t.TempDir()), "pr.db") // a pull request's job: no cache
	g := gate(t, dir, "--store", empty, "coverage.no-drop=true")
	wantGateExit(t, g, 3)
	eqCall(t, "the baseline", []string{g.v.Baseline.From, g.v.Baseline.Branch, g.v.Baseline.Commit}, []string{"history", "main", baseCommit})
	m := g.metric("coverage", "no-drop")
	if !strings.HasSuffix(m, " fail") || strings.HasPrefix(m, "n/a") {
		t.Fatalf("coverage no-drop from the history line: %s", m)
	}
	// No base findings: Late, on changed lines, is new; Grade is newly judged.
	wantGateClasses(t, g, "new crap:calc.go#example.com/proj/Late", "newly-judged "+crapGrade)
	code, stdout, _ := runCapture(append([]string{"measure", "--root", dir, "--store", empty, "--base", "main", "--gate",
		"--gate", "coverage.no-drop=true"}, goCall...), "v0.0.0-test")
	wantText(t, stdout, "gates: FAIL · . test · baseline: history (store cache missing) · main ", "coverage", "no-drop (tolerance 0)",
		"1 new · 1 newly judged", "FAIL (new)")
	eqCall(t, "text exit", code, 3)

	// No history line either: no-drop is not judged, listed, and blocks
	// only when its layer is required.
	other := goRepo(t)
	testutil.Git(t, other, "checkout", "-q", "-b", "feature")
	writeCalc(t, other, "calc.go", "// Twice doubles.\nfunc Twice(n int) int { return 2 * n }\n")
	g = gate(t, other, "coverage.no-drop=true")
	wantGateExit(t, g, 0)
	if m := g.metric("coverage", "no-drop"); !strings.HasPrefix(m, "n/a → 50 0/0 not judged") {
		t.Fatalf("coverage no-drop without history: %s", m)
	}
	eqCall(t, "no history line", g.v.Baseline.Commit, "")
	wantGateExit(t, gate(t, other, "coverage.no-drop=true", "require=coverage"), 4)
}

// --- coverage-ignore pragmas (design-monorepo §13.4) ---

// fixtures/monorepo-js: a pragma already on main is advice; one the change
// adds warns, and fails with gates.findings.coverage-ignore=fail.
func TestCoverageIgnoreOnAChangedLineWarns(t *testing.T) {
	pinAsdfNode(t)
	root := copyFixture(t, "monorepo-js", "node_modules")
	index := filepath.Join(root, "packages", "core", "src", "index.js")
	testutil.WriteFile(t, index, testutil.ReadFile(t, index)+"\nexport function legacy(n) {\n  /* v8 ignore next */\n  return n;\n}\n")
	gitRoot(t, root)
	testutil.Git(t, root, "branch", "-M", "main")
	coreCall := []string{"--project", "packages/core", "--suite", "unit", "--", "npx", "vitest", "run"}
	callOK(t, root, coreCall...)
	assayAndRefine(t, root)
	testutil.Git(t, root, "checkout", "-q", "-b", "feature")
	testutil.WriteFile(t, index, testutil.ReadFile(t, index)+"\nexport function debugOnly(n) {\n  /* v8 ignore next */\n  return n * 2;\n}\n")
	added := strings.Count(testutil.ReadFile(t, index), "\n") - 2 // the new pragma's line

	call := append([]string{"--project", "packages/core", "--suite", "unit", "--base", "main", "--gate"}, coreCall[4:]...)
	g := gateRun(t, root, call...)
	wantGateExit(t, g, 0)
	eqCall(t, "only the pragma on a changed line", g.v.Pragmas, []struct {
		File  string
		Line  int
		Gates bool
	}{{"packages/core/src/index.js", added, false}})
	code, stdout, _ := runCapture(append([]string{"measure", "--root", root}, call...), "v0.0.0-test")
	wantText(t, stdout, "gates: PASS", "coverage-ignore", "1 pragma on changed lines", fmt.Sprintf("packages/core/src/index.js:%d", added), "warn")
	eqCall(t, "text exit", code, 0)

	g = gateRun(t, root, append([]string{"--project", "packages/core", "--suite", "unit", "--base", "main", "--gate",
		"--gate", "findings.coverage-ignore=fail"}, coreCall[4:]...)...)
	wantGateExit(t, g, 3)
	eqCall(t, "the pragma gates", g.v.Pragmas[0].Gates, true)
}

// --affected and --gate together (design-monorepo §10.1, §10.2, §11.3): the
// store holds main's snapshot of an older commit only, so the call's
// baseline is that ancestor of the merge base. web's unit suite selects
// its test of core's changed toCents by the footprint in that snapshot,
// carries the other suites from it, and the gates judge against the same
// snapshot, not the history fallback of a missing merge-base snapshot.
func TestAffectedGateJudgesAgainstTheBaselineItCarriedFrom(t *testing.T) {
	if testing.Short() {
		t.Skip("runs vitest")
	}
	pinAsdfNode(t)
	root := copyWorkspace(t, "monorepo-js")
	gitRoot(t, root)
	testutil.Git(t, root, "branch", "-M", "main")
	core := affectedCall{"packages/core", "unit", []string{"npx", "vitest", "run"}}
	unit := affectedCall{"apps/web", "unit", []string{"npx", "vitest", "run", "--project", "unit"}}
	dom := affectedCall{"apps/web", "dom", []string{"npx", "vitest", "run", "--project", "dom"}}
	for _, c := range []affectedCall{core, unit, dom} {
		callOK(t, root, c.args("--per-test")...)
	}
	assayAndRefine(t, root)
	measured := strings.TrimSpace(testutil.Git(t, root, "rev-parse", "HEAD"))
	testutil.WriteFile(t, filepath.Join(root, "docs", "notes.md"), "main moved on without a measure\n")
	commitAll(t, root, "notes")
	mergeBase := strings.TrimSpace(testutil.Git(t, root, "rev-parse", "HEAD"))
	testutil.Git(t, root, "checkout", "-q", "-b", "feature")
	edit("packages/core/src/index.js", "return Math.round(n * 100);", "return Math.round(n * 10);")(t, root)
	commitAll(t, root, "toCents breaks web's test")

	g := gateRun(t, root, unit.args("--base", "main", "--affected", "--gate", "coverage.no-drop=true")...)
	wantGateExit(t, g, 2) // the dependent's test fails: cannot measure wins over the gates
	web := impactOf(t, g.stdout)
	eqCall(t, "web unit picks the dependent's test of toCents by the ancestor's footprint", picksOf(web),
		[]string{"apps/web/test/price.test.js::priceInCents converts the price: changes index/toCents (packages/core/src/index.js:15)"})
	wantText(t, g.stderr, fmt.Sprintf("affected: baseline %s (ancestor of the merge base %s)", measured[:10], mergeBase[:10]))
	eqCall(t, "the gates judge against the snapshot the call carried from", []any{g.gates, g.v.Baseline.From,
		g.v.Baseline.Commit, g.v.Baseline.MergeBase, g.v.Baseline.Snapshot != 0}, []any{true, "store", measured, mergeBase, true})
	eqCall(t, "web's coverage of its own files (vitest.config.js is no source) holds", g.metric("coverage", "no-drop"), "75 → 75 0/0 pass")
	status := map[string]string{}
	for _, r := range exportResults(t, root) {
		status[r.Key] = r.Status
	}
	eqCall(t, "the dependent's test fails in the head; the carried suites keep the baseline's", []string{
		status["apps/web/test/price.test.js::priceInCents converts the price @unit"],
		status["apps/web/test/price.test.js::priceInCents converts the price @dom"],
		status["packages/core/test/core.test.js::round2 keeps two decimals"]}, []string{"fail", "pass", "pass"})

	// smoke: the text form (a reuse of the same inputs) names the failing
	// test and the ancestor in the gates block
	code, stdout, _ := runCapture(append([]string{"measure", "--root", root}, unit.args("--base", "main", "--affected", "--gate")...), "v0.0.0-test")
	wantText(t, stdout, "apps/web unit: results: 1 failing: apps/web/test/price.test.js::priceInCents converts the price",
		"gates: PASS · apps/web unit",
		fmt.Sprintf("baseline: store (main %s, ancestor of the merge base %s)", measured[:12], mergeBase[:12]))
	eqCall(t, "text exit", code, 2)
}
