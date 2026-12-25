package main

// End to end: a pull request that deletes the one test killing a mutant
// (design-cli §4.5). Another test still runs the line and asserts nothing,
// so the mutant survives on the head: a new survivor on a line the change
// did not touch, in a function the base judged. Both gate paths fail on it:
// the per-call `measure --base main --gate` and `store merge --gate` over
// the job's store.
//
// When the deleted test was the only one running the line, the mutant is
// uncovered on the head, which alone is advice: the site the base killed
// is a lost guard (findings.LostGuard), a new gate finding on both paths,
// until a decision accepts it. A renamed file keeps its guards; a deleted
// one has none to lose; another suite covering the line in the baseline
// defers it to store merge.

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

const addPlus = "survivor:calc.go#example.com/proj/defn/Add#arithmetic:+→-#0"

// addTests is goRepo's TestAdd (it kills Add's `+ -> -`, when kills) and
// TestAddRuns, which runs Add and asserts nothing.
func addTests(kills bool) string {
	src := "package calc\n\nimport \"testing\"\n\n"
	if kills {
		src += "func TestAdd(t *testing.T) {\n\tif Add(2, 3) != 5 {\n\t\tt.Fatal(\"add\")\n\t}\n}\n\n"
	}
	return src + "func TestAddRuns(t *testing.T) {\n\t_ = Add(2, 3)\n}\n"
}

func TestDeletingTheOnlyKillerFailsBothGates(t *testing.T) {
	if testing.Short() {
		t.Skip("runs mutants on the base and the change")
	}
	dir := goRepo(t)
	testutil.WriteFile(t, filepath.Join(dir, "calc_test.go"), addTests(true))
	commitAll(t, dir, "a test that runs Add only")
	mutants := []string{"--mutants=all", "--min-timeout", "120"}
	measureOK(t, dir, append(mutants, goCall...)...)
	assayAndRefine(t, dir)
	job := jobStore(t, "job.db")
	copyFile(t, filepath.Join(dir, ".coderefinery", "coderefinery.db"), job)

	testutil.Git(t, dir, "checkout", "-q", "-b", "drop")
	testutil.WriteFile(t, filepath.Join(dir, "calc_test.go"), addTests(false))
	commitAll(t, dir, "delete TestAdd")

	// the per-call gate
	g := gate(t, dir, "--mutants", "--min-timeout", "120")
	wantGateExit(t, g, 3)
	var gating []string
	for _, e := range g.v.Ratchet.Entries {
		if e.Gates {
			gating = append(gating, string(e.Class)+" "+string(e.Key))
		}
	}
	eqCall(t, "the per-call gate fails on Add's mutant as a new survivor", gating, []string{"new " + addPlus})
	eqCall(t, "surviving mutants", g.total("survivor"), "0 → 1")
	eqCall(t, "regressions", g.v.Ratchet.Regressions, 1)

	// the job's store, merged and gated
	callOK(t, dir, withStore(job, append([]string{"--mutants", "--min-timeout", "120"}, goCall...)...)...)
	m := mergeRun(t, dir, job, "--into", jobStore(t, "head.db"), "--base", "main", "--gate")
	eqCall(t, "store merge --gate exit", m.code, 3)
	gating = nil
	for _, e := range m.doc.Sections.Gates.Ratchet.Entries {
		if e.Gates {
			gating = append(gating, e.Class+" "+e.Key)
		}
	}
	eqCall(t, "the merge gate fails on the same survivor", gating, []string{"new " + addPlus})
	eqCall(t, "merge regressions", m.doc.Sections.Gates.Ratchet.Regressions, 1)

	// smoke: the text verdict names the survivor
	code, stdout, _ := runCapture(append([]string{"measure", "--root", dir, "--base", "main", "--gate", "--mutants", "--min-timeout", "120"},
		goCall...), "v0.0.0-test")
	wantText(t, stdout, "gates: FAIL", "New: fails the ratchet (1)", string(findings.Key(addPlus).Short()), "calc.go:4")
	eqCall(t, "text exit", code, 3)
}

const (
	addLost   = "lost-guard:calc.go#example.com/proj/defn/Add#arithmetic:+→-#0"
	testAddID = "example.com/proj::TestAdd"
)

// lostTests is calc_test.go with TestAdd (Add's only test, when add) and
// TestTwice.
func lostTests(add bool) string {
	src := "package calc\n\nimport \"testing\"\n\n"
	if add {
		src += "func TestAdd(t *testing.T) {\n\tif Add(2, 3) != 5 {\n\t\tt.Fatal(\"add\")\n\t}\n}\n\n"
	}
	return src + "func TestTwice(t *testing.T) {\n\tif Twice(3) != 6 {\n\t\tt.Fatal(\"twice\")\n\t}\n}\n"
}

// lostGuardBase is goRepo with Twice in twice.go, every site of main
// mutated, assayed and refined, checked out on branch.
func lostGuardBase(t *testing.T, branch string) string {
	t.Helper()
	dir := goRepo(t)
	testutil.WriteFile(t, filepath.Join(dir, "twice.go"), "package calc\n\n// Twice doubles.\nfunc Twice(n int) int { return 2 * n }\n")
	testutil.WriteFile(t, filepath.Join(dir, "calc_test.go"), lostTests(true))
	commitAll(t, dir, "Twice")
	measureOK(t, dir, append([]string{"--mutants=all", "--min-timeout", "120"}, goCall...)...)
	assayAndRefine(t, dir)
	testutil.Git(t, dir, "checkout", "-q", "-b", branch)
	return dir
}

// gatingOf is "<class> <key>" per entry that gates.
func gatingOf(g gated) []string {
	var out []string
	for _, e := range g.v.Ratchet.Entries {
		if e.Gates {
			out = append(out, string(e.Class)+" "+string(e.Key))
		}
	}
	return out
}

// mergeGating is "<class> <key>" per merged entry that gates.
func mergeGating(m merged) []string {
	var out []string
	for _, e := range m.doc.Sections.Gates.Ratchet.Entries {
		if e.Gates {
			out = append(out, e.Class+" "+e.Key)
		}
	}
	return out
}

// lostGuardsOf is the lost-guard entries as "<class> <key> (<note>)".
func lostGuardsOf(g gated) []string {
	var out []string
	for _, e := range g.v.Ratchet.Entries {
		if e.Key.Kind() == findings.LostGuard {
			out = append(out, fmt.Sprintf("%s %s (%s)", e.Class, e.Key, e.Note))
		}
	}
	slices.Sort(out)
	return out
}

// lostGuardFindings is `refine --json` with args: its exit and its lost guards.
func lostGuardFindings(t *testing.T, dir string, args ...string) (int, []findings.Finding) {
	t.Helper()
	code, stdout, stderr := cr(t, dir, append([]string{"refine", "--json"}, args...)...)
	var doc struct {
		Findings []findings.Finding `json:"findings"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("refine --json: %v\n%s\n%s", err, stdout, stderr)
	}
	var out []findings.Finding
	for _, f := range doc.Findings {
		if f.Kind == findings.LostGuard {
			out = append(out, f)
		}
	}
	return code, out
}

func TestDeletingTheOnlyTestOfALineFailsBothGatesAsALostGuard(t *testing.T) {
	if testing.Short() {
		t.Skip("runs mutants on the base and the change")
	}
	dir := lostGuardBase(t, "drop")
	job := jobStore(t, "job.db")
	copyFile(t, filepath.Join(dir, ".coderefinery", "coderefinery.db"), job)
	testutil.WriteFile(t, filepath.Join(dir, "calc_test.go"), lostTests(false))
	commitAll(t, dir, "delete TestAdd, Add's only test")
	mutants := []string{"--mutants", "--min-timeout", "120"}

	// the per-call gate: Add's `+` was killed on the base and is uncovered now
	g := gate(t, dir, mutants...)
	wantGateExit(t, g, 3)
	eqCall(t, "the per-call gate fails on Add's mutant as a lost guard", gatingOf(g), []string{"new " + addLost})
	eqCall(t, "its note names the killer it lost", lostGuardsOf(g),
		[]string{"new " + addLost + " (killed on the base by " + testAddID + "; no test runs this line now)"})
	eqCall(t, "lost guards", g.total(string(findings.LostGuard)), "0 → 1")
	eqCall(t, "regressions", g.v.Ratchet.Regressions, 1)
	code, stdout, _ := runCapture(append([]string{"measure", "--root", dir, "--base", "main", "--gate"}, append(mutants, goCall...)...),
		"v0.0.0-test")
	wantText(t, stdout, "gates: FAIL", "New: fails the ratchet (1)", string(findings.Key(addLost).Short()), "calc.go:4", addLost,
		"killed on the base by "+testAddID+"; no test runs this line now", "lost guards (killed on the base, no test runs them now)")
	eqCall(t, "text exit", code, 3)

	// the job's store, merged and gated: the union has no test on the line
	callOK(t, dir, withStore(job, append(mutants, goCall...)...)...)
	m := mergeRun(t, dir, job, "--into", jobStore(t, "head.db"), "--base", "main", "--gate")
	eqCall(t, "store merge --gate exit", m.code, 3)
	eqCall(t, "the merge gate fails on the same lost guard", mergeGating(m), []string{"new " + addLost})

	// refine --base lists it in gaps with its killers, what runs it and the hint
	code, lost := lostGuardFindings(t, dir, "--base", "main")
	eqCall(t, "refine --base exit", code, 3)
	if len(lost) != 1 || lost[0].Key != addLost || lost[0].Line != 4 || lost[0].Severity != findings.Gate {
		t.Fatalf("refine --base lost guards %+v", lost)
	}
	var detail struct {
		KilledBy  []string `json:"killed_by"`
		CoveredBy []string `json:"covered_by"`
		Hint      string   `json:"hint"`
	}
	if err := json.Unmarshal(lost[0].Detail, &detail); err != nil {
		t.Fatal(err)
	}
	eqCall(t, "detail", detail, struct {
		KilledBy  []string `json:"killed_by"`
		CoveredBy []string `json:"covered_by"`
		Hint      string   `json:"hint"`
	}{[]string{testAddID}, nil, "assert the computed value, not only that it ran"})
	_, stdout, _ = cr(t, dir, "refine", "--base", "main")
	wantText(t, stdout, "1 lost guard", "lost guard: + -> - · killed on the base by "+testAddID+", no test runs this line now",
		"hint: assert the computed value, not only that it ran", "restore a test that runs the line and kills it")
	if strings.Contains(stdout, "uncovered: + -> -") {
		t.Errorf("the lost guard is also listed as uncovered:\n%s", stdout)
	}

	// accepted by its short id, which the gate and refine --base printed
	short := string(findings.Key(addLost).Short())
	code, stdout, stderr := cr(t, dir, "decide", "accept", short, "--why", "Add is checked by the e2e suite now", "--who", "dev@example.com")
	if code != 0 || !strings.Contains(stdout, "accepted "+short+" "+addLost) {
		t.Fatalf("decide accept %s: exit %d\n%s\n%s", short, code, stdout, stderr)
	}

	// a refine with no baseline judges no lost guard; prune keeps the decision
	code, lost = lostGuardFindings(t, dir)
	eqCall(t, "refine without --base: exit and lost guards", []any{code, len(lost)}, []any{0, 0})
	code, stdout, _ = cr(t, dir, "decide", "prune")
	eqCall(t, "prune", []any{code, stdout}, []any{0, "decide prune: no stale decisions\n"})
	_, stdout, _ = cr(t, dir, "decide", "list")
	wantText(t, stdout, short, "accepted", addLost)

	// both gates pass, the finding still listed
	g = gate(t, dir, mutants...)
	wantGateExit(t, g, 0)
	eqCall(t, "accepted, not gating", []any{gatingOf(g), g.v.Ratchet.Regressions, len(lostGuardsOf(g))}, []any{[]string(nil), 0, 1})
	for _, e := range g.v.Ratchet.Entries {
		if e.Key == addLost && (e.Accepted == nil || e.Accepted.Who != "dev@example.com") {
			t.Fatalf("lost guard entry %+v", e)
		}
	}
	m = mergeRun(t, dir, job, "--into", jobStore(t, "head2.db"), "--base", "main", "--gate")
	eqCall(t, "store merge --gate after the decision", []any{m.code, mergeGating(m)}, []any{0, []string(nil)})
	code, stdout, _ = runCapture(append([]string{"measure", "--root", dir, "--base", "main", "--gate"}, append(mutants, goCall...)...),
		"v0.0.0-test")
	wantText(t, stdout, "gates: PASS", "Accepted: never fail (1)", short, "accepted (dev@example.com: Add is checked by the e2e suite now)")
	eqCall(t, "text exit after the decision", code, 0)
}

// A file renamed in the change keeps its guards: the baseline's kills
// follow the rename, so deleting its only test still fires.
func TestARenamedFileStillLosesItsGuard(t *testing.T) {
	if testing.Short() {
		t.Skip("runs mutants on the base and the change")
	}
	dir := lostGuardBase(t, "rename")
	testutil.Git(t, dir, "mv", "calc.go", "adder.go")
	testutil.WriteFile(t, filepath.Join(dir, "calc_test.go"), lostTests(false))
	commitAll(t, dir, "rename calc.go, delete TestAdd")

	g := gate(t, dir, "--mutants", "--min-timeout", "120")
	wantGateExit(t, g, 3)
	moved := strings.Replace(addLost, "calc.go", "adder.go", 1)
	eqCall(t, "the lost guard under the new path", gatingOf(g), []string{"new " + moved})
}

// A file deleted in the change has no guard to lose: Twice and its only
// test both go.
func TestADeletedFileLosesNoGuard(t *testing.T) {
	if testing.Short() {
		t.Skip("runs mutants on the base and the change")
	}
	dir := lostGuardBase(t, "delete")
	testutil.Git(t, dir, "rm", "-q", "twice.go")
	src := strings.Replace(lostTests(true), "func TestTwice(t *testing.T) {\n\tif Twice(3) != 6 {\n\t\tt.Fatal(\"twice\")\n\t}\n}\n", "", 1)
	testutil.WriteFile(t, filepath.Join(dir, "calc_test.go"), strings.TrimSuffix(src, "\n"))
	commitAll(t, dir, "delete Twice and its test")

	g := gate(t, dir, "--mutants", "--min-timeout", "120")
	wantGateExit(t, g, 0)
	eqCall(t, "no lost guard, nothing gating", []any{lostGuardsOf(g), gatingOf(g)}, []any{[]string(nil), []string(nil)})
	eqCall(t, "lost guards total: none on either side", g.total(string(findings.LostGuard)), "absent")
}

// lib.go line 16 is Round2's body: lib's TestRound2KeepsTwoDecimals is the
// only lib test that runs it, and svc's price tests run it too. Deleting
// it leaves lib/unit's Round2 sites uncovered, lost guards of lib's call;
// svc unit covers the line in the baseline and may mutate lib's covered
// files (projects.svc.mutants.scope covered), so they are deferred to store
// merge, which fails on them while no suite of the union runs the line.
// Under svc's default scope (project) svc cannot kill them: they fail the
// call.
func TestALostGuardAnotherSuiteCoversIsDeferred(t *testing.T) {
	if testing.Short() {
		t.Skip("runs mutants")
	}
	needTools(t, "go")
	root := copyFixture(t, "monorepo-go")
	testutil.WriteFile(t, filepath.Join(root, ".coderefinery", "config.json"), `{"projects": {"svc": {"mutants": {"scope": "covered"}}}}`)
	gitRoot(t, root)
	testutil.Git(t, root, "branch", "-M", "main")
	lines := []string{"--lines", "16", "--min-timeout", "120"}
	callOK(t, root, append(append([]string{"--project", "lib", "--suite", "unit"}, lines...), "--", "go", "test", "./...")...)
	callOK(t, root, "--project", "svc", "--suite", "unit", "--", "go", "test", "./...")
	assayAndRefine(t, root)
	testutil.Git(t, root, "checkout", "-q", "-b", "feature")
	path := filepath.Join(root, "lib", "lib_test.go")
	src := testutil.ReadFile(t, path)
	i := strings.Index(src, "func TestRound2KeepsTwoDecimals")
	testutil.WriteFile(t, path, strings.TrimRight(src[:i], "\n")+"\n")
	commitAll(t, root, "delete lib's Round2 test")

	args := append(append(append([]string{}, libCall...), lines...), "--", "go", "test", "./...")
	g := gateRun(t, root, args...)
	wantGateExit(t, g, 0)
	got := lostGuardsOf(g)
	if len(got) == 0 {
		t.Fatalf("no lost guard of Round2: %q\nstderr:\n%s", g.classes(), g.stderr)
	}
	for _, e := range got {
		if !strings.HasPrefix(e, "deferred lost-guard:lib/lib.go#example.com/mono/lib/defn/Round2#") ||
			!strings.HasSuffix(e, " (covered by svc unit in the baseline)") {
			t.Fatalf("lost guards %q: want Round2's deferred to svc unit", got)
		}
	}
	eqCall(t, "nothing gates", gatingOf(g), []string(nil))
	code, stdout, _ := runCapture(append([]string{"measure", "--root", root}, args...), "v0.0.0-test")
	wantText(t, stdout, "gates: PASS", "deferred  lost guard ", "lib/lib.go:16", "(covered by svc unit in the baseline)", "judged by store merge")
	eqCall(t, "text exit", code, 0)

	// store merge judges them on the union: svc ran no mutant of Round2, so
	// no suite runs a test on the sites lib's deleted test killed
	m := mergeRun(t, root, "--into", store.DBPath(root), "--base", "main", "--gate")
	var merged []string
	for _, g := range mergeGating(m) {
		if !strings.HasPrefix(g, "new lost-guard:lib/lib.go#example.com/mono/lib/defn/Round2#") {
			t.Fatalf("merge gating %q: want Round2's lost guards only", mergeGating(m))
		}
		merged = append(merged, g)
	}
	eqCall(t, "store merge --gate: exit, as many lost guards as the call deferred", []any{m.code, len(merged)}, []any{3, len(got)})

	project := gateRun(t, root, append([]string{"--set", "projects.svc.mutants.scope=project"}, args...)...)
	wantGateExit(t, project, 3)
	var classes []string
	for _, e := range project.v.Ratchet.Entries {
		if e.Key.Kind() == findings.LostGuard && !slices.Contains(classes, fmt.Sprintf("%s gates=%v", e.Class, e.Gates)) {
			classes = append(classes, fmt.Sprintf("%s gates=%v", e.Class, e.Gates))
		}
	}
	eqCall(t, "svc mutating its own files only: Round2's lost guards are new and fail", classes, []string{"new gates=true"})
}
