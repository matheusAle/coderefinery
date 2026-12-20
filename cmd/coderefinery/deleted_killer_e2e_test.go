package main

// End to end: a pull request that deletes the one test killing a mutant
// (design-cli §4.5). Another test still runs the line and asserts nothing,
// so the mutant survives on the head: a new survivor on a line the change
// did not touch, in a function the base judged. Both gate paths fail on it:
// the per-call `measure --base main --gate` and `store merge --gate` over
// the job's store.

import (
	"path/filepath"
	"testing"

	"github.com/matheusAle/coderefinery/internal/findings"
	"github.com/matheusAle/coderefinery/internal/testutil"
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
