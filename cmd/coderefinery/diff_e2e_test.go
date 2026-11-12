package main

// End to end: `coderefinery diff` on scripted git repositories of a small
// Go module (docs/design-cli.md §7, diff cases): the base measured in the
// store, from a bundle or in a temporary checkout; new, worsened, fixed,
// improved, unchanged, renamed, moved and accepted findings; survivors of
// a function the base never mutation-tested (new or newly judged); a
// missing layer.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/findings"
	"github.com/matheusAle/coderefinery/internal/testutil"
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

type diffed struct {
	code           int
	stdout, stderr string
	r              struct {
		BaseFrom string `json:"base_from"`
		Hint     string `json:"hint"`
		Ratchet  struct {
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
				Name   string   `json:"name"`
				Label  string   `json:"label"`
				Before *float64 `json:"before"`
				After  *float64 `json:"after"`
			} `json:"totals"`
			NotJudged []struct {
				Section, Side, Reason string
				Blocks                bool
			} `json:"not_judged"`
			Regressions int `json:"regressions"`
		} `json:"ratchet"`
	}
}

// diffRun runs diff --json and decodes sections.ratchet.
func diffRun(t *testing.T, dir string, args ...string) diffed {
	t.Helper()
	code, stdout, stderr := runCapture(append([]string{"diff", "--root", dir, "--json"}, args...), "v0.0.0-test")
	d := diffed{code: code, stdout: stdout, stderr: stderr}
	var doc struct {
		Command  string          `json:"command"`
		Sections json.RawMessage `json:"sections"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil || doc.Command != "diff" {
		t.Fatalf("diff exit %d: stdout is not the diff document: %v\n%s\nstderr:\n%s", code, err, stdout, stderr)
	}
	var sections struct {
		Ratchet json.RawMessage `json:"ratchet"`
	}
	if err := json.Unmarshal(doc.Sections, &sections); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(sections.Ratchet, &d.r); err != nil {
		t.Fatal(err)
	}
	return d
}

// classes is "<class> <key>" per entry, sorted.
func (d diffed) classes() []string {
	var out []string
	for _, e := range d.r.Ratchet.Entries {
		out = append(out, string(e.Class)+" "+string(e.Key))
	}
	slices.Sort(out)
	return out
}

// total is "<before> → <after>" of a totals line.
func (d diffed) total(name string) string {
	for _, t := range d.r.Ratchet.Totals {
		if t.Name == name {
			return fmt.Sprintf("%s → %s", opt(t.Before), opt(t.After))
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

func wantClasses(t *testing.T, d diffed, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := d.classes(); !slices.Equal(got, want) {
		t.Fatalf("entries %q, want %q\nstderr:\n%s", got, want, d.stderr)
	}
}

func wantExit(t *testing.T, d diffed, want int) {
	t.Helper()
	if d.code != want {
		t.Fatalf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s", d.code, want, d.stdout, d.stderr)
	}
}

const crapGrade = "crap:calc.go#example.com/proj/Grade"

func TestDiffNewOffenderFails(t *testing.T) {
	dir := goRepo(t, branchy("Small", 1))
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	writeCalc(t, dir, "calc.go", branchy("Small", 1), branchy("Grade", 13))

	d := diffRun(t, dir, "--base", "main")
	wantExit(t, d, 3)
	wantClasses(t, d, "new "+crapGrade)
	e := d.r.Ratchet.Entries[0]
	if !e.Gates || e.Before != nil || e.After == nil || *e.After != 210 { // CC 14: 14² + 14
		t.Fatalf("new entry %+v", e)
	}
	if got := d.total("crap"); got != "0 → 1" {
		t.Fatalf("crap total %s, want 0 → 1", got)
	}
	if d.r.BaseFrom != "store" { // a clean base: the store says assay and refine judged it
		t.Fatalf("base from %q, want store", d.r.BaseFrom)
	}

	// The text report, the PR comment: verdict, totals, the new row.
	code, stdout, _ := runCapture([]string{"diff", "--root", dir, "--base", "main", "--no-measure"}, "v0.0.0-test")
	for _, want := range []string{"ratchet: FAIL · 1 new", "CRAP ≥ 10 functions", "0 → 1", "(+1)", "New: fails the ratchet (1)",
		string(findings.Key(crapGrade).Short()), "210.0"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("text report lacks %q:\n%s", want, stdout)
		}
	}
	if code != 3 {
		t.Fatalf("text diff exit %d, want 3", code)
	}
}

func TestDiffImprovementPassesAndTheFloorMoves(t *testing.T) {
	dir := goRepo(t, branchy("Grade", 9), branchy("Other", 10))
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	writeCalc(t, dir, "calc.go", branchy("Grade", 1), branchy("Other", 10)) // CRAP 110 → 6

	d := diffRun(t, dir, "--base", "main")
	wantExit(t, d, 0)
	wantClasses(t, d, "fixed "+crapGrade, "unchanged crap:calc.go#example.com/proj/Other")
	if got := d.total("crap"); got != "2 → 1" {
		t.Fatalf("crap total %s, want 2 → 1", got)
	}

	// Merged: the next change is held to the new floor (1), and putting
	// Grade back is a new offender again.
	commitAll(t, dir, "split Grade")
	testutil.Git(t, dir, "checkout", "-q", "main")
	testutil.Git(t, dir, "merge", "-q", "--ff-only", "feature")
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "next")
	writeCalc(t, dir, "calc.go", branchy("Grade", 9), branchy("Other", 10))
	d = diffRun(t, dir, "--base", "main")
	wantExit(t, d, 3)
	wantClasses(t, d, "new "+crapGrade, "unchanged crap:calc.go#example.com/proj/Other")
	if got := d.total("crap"); got != "1 → 2" {
		t.Fatalf("crap total after the merge %s, want 1 → 2", got)
	}
}

func TestDiffUnchangedDebtPasses(t *testing.T) {
	dir := goRepo(t, branchy("Grade", 9))
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	testutil.WriteFile(t, filepath.Join(dir, "more.go"), "package calc\n\n// Twice doubles.\nfunc Twice(n int) int { return 2 * n }\n")

	d := diffRun(t, dir, "--base", "main")
	wantExit(t, d, 0)
	wantClasses(t, d, "unchanged "+crapGrade)
	if d.r.BaseFrom != "store" { // judged on main: no checkout
		t.Fatalf("base from %q, want store", d.r.BaseFrom)
	}
	if got := d.total("crap"); got != "1 → 1" {
		t.Fatalf("crap total %s, want 1 → 1", got)
	}
	_, stdout, _ := runCapture([]string{"diff", "--root", dir, "--base", "main", "--no-measure"}, "v0.0.0-test")
	if !strings.Contains(stdout, "ratchet: PASS · 1 unchanged") || !strings.Contains(stdout, "Unchanged: old debt, not this change's (1)") {
		t.Fatalf("text report:\n%s", stdout)
	}
}

func TestDiffWorsenedWarnsAndFailsWhenConfigured(t *testing.T) {
	dir := goRepo(t, branchy("Grade", 9))
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	writeCalc(t, dir, "calc.go", branchy("Grade", 11)) // CRAP 110 → 156

	d := diffRun(t, dir, "--base", "main")
	wantExit(t, d, 0)
	wantClasses(t, d, "worsened "+crapGrade)
	e := d.r.Ratchet.Entries[0]
	if e.Gates || *e.Before != 110 || *e.After != 156 {
		t.Fatalf("worsened entry %+v", e)
	}
	_, stdout, _ := runCapture([]string{"diff", "--root", dir, "--base", "main", "--no-measure"}, "v0.0.0-test")
	if !strings.Contains(stdout, "Worsened: reported, passes (gates.findings.worsened=warn) (1)") {
		t.Fatalf("text report:\n%s", stdout)
	}

	d = diffRun(t, dir, "--base", "main", "--no-measure", "--set", "gates.findings.worsened=fail")
	wantExit(t, d, 3)
	wantClasses(t, d, "worsened "+crapGrade)
	if !d.r.Ratchet.Entries[0].Gates || d.r.Ratchet.Regressions != 1 {
		t.Fatalf("worsened with fail: %+v", d.r.Ratchet)
	}
}

func TestDiffRenamedFileKeepsItsFindings(t *testing.T) {
	dir := goRepo(t, branchy("Grade", 9))
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	testutil.Git(t, dir, "mv", "calc.go", "grade.go")

	d := diffRun(t, dir, "--base", "main")
	wantExit(t, d, 0)
	wantClasses(t, d, "unchanged crap:grade.go#example.com/proj/Grade")
	if from := d.r.Ratchet.Entries[0].From; from != crapGrade {
		t.Fatalf("from %q, want the base key %q", from, crapGrade)
	}
}

func TestDiffMovedFunctionKeepsItsFinding(t *testing.T) {
	dir := goRepo(t, branchy("Grade", 9))
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	// Moved down within the file (new code above it): the same key.
	writeCalc(t, dir, "calc.go", branchy("Small", 1), branchy("Grade", 9))
	d := diffRun(t, dir, "--base", "main")
	wantExit(t, d, 0)
	wantClasses(t, d, "unchanged "+crapGrade)

	// Moved to another file of the package: paired with its old key.
	writeCalc(t, dir, "calc.go", branchy("Small", 1))
	testutil.WriteFile(t, filepath.Join(dir, "grading.go"), "package calc\n\n"+branchy("Grade", 9))
	d = diffRun(t, dir, "--base", "main")
	wantExit(t, d, 0)
	wantClasses(t, d, "unchanged crap:grading.go#example.com/proj/Grade")
	if from := d.r.Ratchet.Entries[0].From; from != crapGrade {
		t.Fatalf("from %q, want %q", from, crapGrade)
	}
}

func TestDiffAcceptedFindingDoesNotFailAndIsListed(t *testing.T) {
	dir := goRepo(t)
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	writeCalc(t, dir, "calc.go", branchy("Grade", 9))
	testutil.WriteFile(t, filepath.Join(dir, ".coderefinery", "decisions", "decisions.jsonl"),
		`{"schema":1,"key":"`+crapGrade+`","verdict":"accept","who":"dev@example.com","why":"grading table","at":"2026-01-01T00:00:00Z","expires":null,"commit":""}`+"\n")

	d := diffRun(t, dir, "--base", "main")
	wantExit(t, d, 0)
	wantClasses(t, d, "new "+crapGrade)
	e := d.r.Ratchet.Entries[0]
	if e.Gates || e.Accepted == nil || e.Accepted.Who != "dev@example.com" || e.Accepted.Why != "grading table" {
		t.Fatalf("accepted entry %+v", e)
	}
	_, stdout, _ := runCapture([]string{"diff", "--root", dir, "--base", "main", "--no-measure"}, "v0.0.0-test")
	if !strings.Contains(stdout, "Accepted: never fail (1)") || !strings.Contains(stdout, "accepted (dev@example.com: grading table)") {
		t.Fatalf("text report:\n%s", stdout)
	}

	// Expired: it gates again.
	testutil.WriteFile(t, filepath.Join(dir, ".coderefinery", "decisions", "decisions.jsonl"),
		`{"schema":1,"key":"`+crapGrade+`","verdict":"accept","who":"dev@example.com","why":"grading table","at":"2026-01-01T00:00:00Z","expires":"2026-01-31","commit":""}`+"\n")
	d = diffRun(t, dir, "--base", "main", "--no-measure")
	wantExit(t, d, 3)
	if e := d.r.Ratchet.Entries[0]; !e.Gates || e.Accepted != nil {
		t.Fatalf("expired decision: entry %+v", e)
	}
}

func TestDiffMissingLayerIsNotJudgedWithAHint(t *testing.T) {
	dir := goRepo(t, branchy("Grade", 9))
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	writeCalc(t, dir, "calc.go", branchy("Grade", 9), branchy("Small", 1))

	// --no-measure: the head was never measured, the base was.
	d := diffRun(t, dir, "--base", "main", "--no-measure")
	wantExit(t, d, 4)
	var crap *struct {
		Section, Side, Reason string
		Blocks                bool
	}
	for i, nj := range d.r.Ratchet.NotJudged {
		if nj.Section == "crap" {
			crap = &d.r.Ratchet.NotJudged[i]
		}
	}
	if crap == nil || crap.Side != "head" || !crap.Blocks || !strings.Contains(crap.Reason, "run coderefinery measure") {
		t.Fatalf("crap not judged: %+v", d.r.Ratchet.NotJudged)
	}
	if got := d.total("crap"); got != "1 → n/a" {
		t.Fatalf("crap total %s, want 1 → n/a", got)
	}
	_, stdout, _ := runCapture([]string{"diff", "--root", dir, "--base", "main", "--no-measure"}, "v0.0.0-test")
	if !strings.Contains(stdout, "ratchet: NOT JUDGED") || !strings.Contains(stdout, "crap (head): stale coverage") {
		t.Fatalf("text report:\n%s", stdout)
	}

	// No judged base in the store and --no-measure: not judged, with the way out.
	other := goRepo(t, branchy("Grade", 9))
	d = diffRun(t, other, "--base", "main", "--no-measure")
	wantExit(t, d, 4)
	if !strings.Contains(d.r.Hint, "without --no-measure") {
		t.Fatalf("hint %q", d.r.Hint)
	}
}

func TestDiffMeasuresTheBaseInATemporaryCheckoutAndRemovesIt(t *testing.T) {
	dir := goRepo(t, branchy("Grade", 9))
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	writeCalc(t, dir, "calc.go", branchy("Grade", 9), branchy("Late", 12))
	commitAll(t, dir, "late")

	d := diffRun(t, dir, "--base", "main")
	wantExit(t, d, 3)
	if d.r.BaseFrom != "checkout" {
		t.Fatalf("base from %q, want checkout\n%s", d.r.BaseFrom, d.stderr)
	}
	wantClasses(t, d, "new crap:calc.go#example.com/proj/Late", "unchanged "+crapGrade)
	if _, err := os.Lstat(filepath.Join(dir, ".coderefinery", "work", "base")); !os.IsNotExist(err) {
		t.Fatalf("the base checkout is still there: %v", err)
	}
	if list := testutil.Git(t, dir, "worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 1 {
		t.Fatalf("git still lists the base worktree:\n%s", list)
	}

	// The next diff of the same base reuses what the checkout measured.
	d = diffRun(t, dir, "--base", "main", "--no-measure")
	wantExit(t, d, 3)
	if d.r.BaseFrom != "cache" {
		t.Fatalf("second diff: base from %q, want cache", d.r.BaseFrom)
	}
	wantClasses(t, d, "new crap:calc.go#example.com/proj/Late", "unchanged "+crapGrade)
}

func TestDiffReadsTheBaseFromABundle(t *testing.T) {
	dir := goRepo(t, branchy("Grade", 9))
	judgeBase(t, dir)
	bundle := filepath.Join(discover.Resolve(t.TempDir()), "base.db.gz")
	if code, _, stderr := runCapture([]string{"export", "--root", dir, "--bundle", bundle}, "v0.0.0-test"); code != 0 {
		t.Fatalf("export --bundle: %d\n%s", code, stderr)
	}
	// A fresh clone: no store, the base only in the bundle.
	clone := filepath.Join(discover.Resolve(t.TempDir()), "clone")
	testutil.Git(t, filepath.Dir(clone), "clone", "-q", dir, clone)
	testutil.Git(t, clone, "checkout", "-q", "-b", "feature")
	writeCalc(t, clone, "calc.go", branchy("Grade", 11))

	d := diffRun(t, clone, "--base", "main", "--base-bundle", bundle)
	wantExit(t, d, 0)
	if d.r.BaseFrom != "bundle" {
		t.Fatalf("base from %q, want bundle", d.r.BaseFrom)
	}
	wantClasses(t, d, "worsened "+crapGrade)
}

func TestDiffAppendsAHistoryLine(t *testing.T) {
	dir := goRepo(t, branchy("Grade", 9))
	judgeBase(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	writeCalc(t, dir, "calc.go", branchy("Grade", 9), branchy("Late", 12))
	wantExit(t, diffRun(t, dir, "--base", "main"), 3)

	last := lastDiffLine(t, dir)
	totals, _ := last["totals"].(map[string]any)
	if totals["regressions"] != 1.0 || totals["crap_over"] != 2.0 || totals["new"] != 1.0 || last["branch"] != "feature" ||
		last["tool"] != "v0.0.0-test" {
		t.Fatalf("history line %v", last)
	}
}

// lastDiffLine is the last diff line of the history.
func lastDiffLine(t *testing.T, dir string) map[string]any {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, ".coderefinery", "history", "*.jsonl"))
	var last map[string]any
	for _, f := range files {
		for _, line := range strings.Split(strings.TrimSpace(testutil.ReadFile(t, f)), "\n") {
			var l map[string]any
			if json.Unmarshal([]byte(line), &l) == nil && l["event"] == "diff" {
				last = l
			}
		}
	}
	if last == nil {
		t.Fatalf("no diff line in %v", files)
	}
	return last
}

// lastDiffTotals is the totals of the history's last diff line.
func lastDiffTotals(t *testing.T, dir string) map[string]float64 {
	t.Helper()
	raw, _ := lastDiffLine(t, dir)["totals"].(map[string]any)
	out := map[string]float64{}
	for k, v := range raw {
		out[k], _ = v.(float64)
	}
	return out
}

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

// versionSurvivors is "<class> line <n>" of each Version survivor entry
// (its key's mutation sites), and whether one is the || → && site.
func (d diffed) versionSurvivors() (classes map[string]int, or bool) {
	classes = map[string]int{}
	for _, e := range d.r.Ratchet.Entries {
		if strings.HasPrefix(string(e.Key), versionFn) {
			classes[fmt.Sprintf("%s line %d gates=%v", e.Class, e.Line, e.Gates)]++
			or = or || e.Key == versionOr
		}
	}
	return classes, or
}

// otherClasses is classes() without Version's survivors.
func (d diffed) otherClasses() []string {
	var out []string
	for _, c := range d.classes() {
		if !strings.Contains(c, versionFn) {
			out = append(out, c)
		}
	}
	return out
}

func TestDiffSurvivorsOfAFunctionTheBaseNeverMutationTested(t *testing.T) {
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
	for _, cmd := range []string{"assay", "refine"} {
		if code, _, stderr := runCapture([]string{cmd, "--root", dir, "--report-only"}, "v0.0.0-test"); code != 0 {
			t.Fatalf("%s: exit %d\n%s", cmd, code, stderr)
		}
	}
	setCalc := func(cond, early string, gradeCases int) {
		testutil.WriteFile(t, filepath.Join(dir, "calc.go"), versionCalc(cond, early, gradeCases))
	}

	// (a) The change rewrites the condition line: its survivors are new.
	testutil.Git(t, dir, "checkout", "-q", "-b", "swap")
	setCalc("if minor < 0 || major < 0", versionEarly, 9)
	d := diffRun(t, dir, "--base", "main")
	wantExit(t, d, 3)
	got, or := d.versionSurvivors()
	if n := got["new line 8 gates=true"]; n == 0 || len(got) != 1 || !or {
		t.Fatalf("Version survivors %v (|| → && among them: %v), want every one new on line 8 and gating\nstderr:\n%s", got, or, d.stderr)
	}
	for _, e := range d.r.Ratchet.Entries {
		if e.Key == versionOr && e.Note != "not mutation-tested on the base; on a changed line" {
			t.Fatalf("new survivor note %q", e.Note)
		}
	}
	if others := d.otherClasses(); !slices.Equal(others, []string{"fixed zero-kill:example.com/proj::TestVersion", "unchanged " + crapGrade}) {
		t.Fatalf("other entries %q", others)
	}

	// (b) The change edits another line of Version (and makes Grade worse):
	// Version's survivors are newly judged and pass; Grade is worsened.
	testutil.Git(t, dir, "checkout", "-q", "-f", "main")
	testutil.Git(t, dir, "checkout", "-q", "-b", "feature")
	setCalc(versionCond, versionEarly+" // either is negative", 11)
	d = diffRun(t, dir, "--base", "main")
	wantExit(t, d, 0)
	got, or = d.versionSurvivors()
	judged := got["newly-judged line 8 gates=false"]
	if judged == 0 || len(got) != 1 || !or {
		t.Fatalf("Version survivors %v (|| → && among them: %v), want every one newly judged on line 8, not gating\nstderr:\n%s", got, or, d.stderr)
	}
	if others := d.otherClasses(); !slices.Equal(others, []string{"fixed zero-kill:example.com/proj::TestVersion", "worsened " + crapGrade}) {
		t.Fatalf("other entries %q", others)
	}
	if d.r.Ratchet.Regressions != 0 || d.total("survivor") != fmt.Sprintf("0 → %d", judged) {
		t.Fatalf("regressions %d, survivors %s", d.r.Ratchet.Regressions, d.total("survivor"))
	}
	code, stdout, _ := runCapture([]string{"diff", "--root", dir, "--base", "main", "--no-measure"}, "v0.0.0-test")
	for _, want := range []string{fmt.Sprintf("ratchet: PASS · %d newly judged · 1 worsened · 1 fixed", judged),
		fmt.Sprintf("Newly judged: never judged on the base, on lines this change did not touch; reported, passes (%d)", judged),
		string(findings.Key(versionOr).Short()), "not mutation-tested on the base"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("text report lacks %q:\n%s", want, stdout)
		}
	}
	if code != 0 {
		t.Fatalf("text diff exit %d, want 0", code)
	}
	if totals := lastDiffTotals(t, dir); totals["newly-judged"] != float64(judged) || totals["new"] != 0 || totals["regressions"] != 0 {
		t.Fatalf("history line totals %v, want %d newly judged, no new", totals, judged)
	}
	// gates.findings.worsened=fail fails on Grade only: newly judged never fails.
	d = diffRun(t, dir, "--base", "main", "--no-measure", "--set", "gates.findings.worsened=fail")
	wantExit(t, d, 3)
	var gating []string
	for _, e := range d.r.Ratchet.Entries {
		if e.Gates {
			gating = append(gating, string(e.Class)+" "+string(e.Key))
		}
	}
	if !slices.Equal(gating, []string{"worsened " + crapGrade}) || d.r.Ratchet.Regressions != 1 {
		t.Fatalf("with gates.findings.worsened=fail, gating %q (regressions %d)", gating, d.r.Ratchet.Regressions)
	}

	// (c) Merged, and main mutation-tested in full: the next change that
	// edits Version finds its survivors unchanged.
	commitAll(t, dir, "comment, Grade")
	testutil.Git(t, dir, "checkout", "-q", "main")
	testutil.Git(t, dir, "merge", "-q", "--ff-only", "feature")
	measureOK(t, dir, append([]string{"--mutants=all", "--min-timeout", "120"}, goCall...)...) // a timed-out mutant counts as killed: not under load
	for _, cmd := range []string{"assay", "refine"} {
		if code, _, stderr := runCapture([]string{cmd, "--root", dir, "--report-only"}, "v0.0.0-test"); code != 0 {
			t.Fatalf("%s: exit %d\n%s", cmd, code, stderr)
		}
	}
	testutil.Git(t, dir, "checkout", "-q", "-b", "next")
	setCalc(versionCond, versionEarly+" // a negative part", 11)
	d = diffRun(t, dir, "--base", "main")
	wantExit(t, d, 0)
	if got, or = d.versionSurvivors(); got["unchanged line 8 gates=false"] != judged || len(got) != 1 || !or {
		t.Fatalf("Version survivors %v, want the %d of (b) unchanged\nstderr:\n%s", got, judged, d.stderr)
	}
	if others := d.otherClasses(); !slices.Equal(others, []string{"unchanged " + crapGrade}) {
		t.Fatalf("other entries %q", others)
	}

	// (d) A weaker test: Version's sum line, untouched by the change, now
	// has survivors. The base judged Version, so they are new (not newly
	// judged) and its mutation score is worsened.
	testutil.WriteFile(t, filepath.Join(dir, "calc_test.go"), versionTests(false))
	d = diffRun(t, dir, "--base", "main")
	wantExit(t, d, 3)
	got, _ = d.versionSurvivors()
	if got["new line 11 gates=true"] == 0 || got["unchanged line 8 gates=false"] != judged || len(got) != 2 {
		t.Fatalf("Version survivors %v, want the sum line's new and the condition's %d unchanged\nstderr:\n%s", got, judged, d.stderr)
	}
	worse := false
	for _, e := range d.r.Ratchet.Entries {
		if e.Key == "survivor:calc.go#example.com/proj/defn/Version" {
			worse = e.Class == findings.Worsened && *e.After < *e.Before && !e.Gates
		}
	}
	if !worse {
		t.Fatalf("no worsened Version mutation score: %q", d.classes())
	}
}
