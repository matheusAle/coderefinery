package main

// End to end: the copies of one test (design-monorepo §7) on
// fixtures/monorepo-js. apps/web/test/price.test.js runs in web's unit and
// dom suites, so each of its tests reads as "... @unit" and "... @dom" and
// both copies kill the same mutants. They are one test to the kill matrix:
// neither copy is ever shadowed by the other, so a pull request that
// touches only packages/core passes web's gated call and the merge's gate,
// and the judgement does not move from one refine to the next.

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	gatepkg "github.com/coderefinery-dev/coderefinery/internal/gate"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// refinedStore is refine's judgement of a store (--report-only: exit 0).
func refinedStore(t *testing.T, root, storePath string) refineDoc {
	t.Helper()
	r := refineRun(t, root, "--store", storePath, "--report-only")
	if r.code != 0 {
		t.Fatalf("refine: exit %d\n%s", r.code, r.stderr)
	}
	return r.doc
}

// killsJudgement is refine's kills rows as "id cover=<bool> shadowed_by=[...]
// copies=[...]", sorted, and the ids a row is shadowed by among its own copies.
func killsJudgement(t *testing.T, root, storePath string) (rows, byOwnCopy []string) {
	t.Helper()
	for _, r := range refinedStore(t, root, storePath).Sections.Kills.Tests {
		rows = append(rows, fmt.Sprintf("%s cover=%v shadowed_by=%v copies=%v", r.ID, r.InCover, r.ShadowedBy, r.Copies))
		for _, by := range r.ShadowedBy {
			if bareID(by) == bareID(r.ID) {
				byOwnCopy = append(byOwnCopy, r.ID+" by "+by)
			}
		}
	}
	slices.Sort(rows)
	return rows, byOwnCopy
}

// gapCounts is refine's gaps section as "<survived> survived, <uncovered>
// uncovered".
func gapCounts(t *testing.T, root, storePath string) string {
	t.Helper()
	g := refinedStore(t, root, storePath).Sections.Gaps
	return fmt.Sprintf("%d survived, %d uncovered", g.Survived, g.Uncovered)
}

// bareID is a test id without the " @unit" or " @dom" of web's suites.
func bareID(id string) string {
	return strings.TrimSuffix(strings.TrimSuffix(id, " @unit"), " @dom")
}

// wantStableKills runs refine's kills judgement n times and fails unless
// every run says the same, with no row shadowed by its own copy and every
// price.test.js row having its copy in the other suite.
func wantStableKills(t *testing.T, what, root, storePath string, n int) []string {
	t.Helper()
	first, byOwn := killsJudgement(t, root, storePath)
	eqCall(t, what+": no test is shadowed by its own copy", byOwn, []string(nil))
	for _, r := range first {
		if strings.HasPrefix(r, "apps/web/test/price.test.js::") && strings.Contains(r, "copies=[]") {
			t.Fatalf("%s: a price.test.js row without its copy: %s", what, r)
		}
	}
	for i := 1; i < n; i++ {
		again, _ := killsJudgement(t, root, storePath)
		eqCall(t, fmt.Sprintf("%s: refine %d judges as refine 1", what, i+1), again, first)
	}
	return first
}

// mutationScore is a call's Totals mutation score as "before → after".
func mutationScore(g gated) string {
	for _, tot := range g.v.Ratchet.Totals {
		if tot.Name == "mutation_score" && tot.Before != nil && tot.After != nil {
			return fmt.Sprintf("%.1f → %.1f", *tot.Before, *tot.After)
		}
	}
	return "no mutation score"
}

// The documented example (skills/coderefinery SKILL.md "Example: a
// JavaScript workspace"): main measures the three suites with --per-test
// --mutants and is assayed and refined; a pull request changes only
// packages/core; core's and web unit's calls gate with --base main
// --affected --gate --mutants, each into its own store, and `store merge
// --gate` judges the union. Nothing is wrong, so all three exit 0, and no
// shadowed finding of a price.test.js copy is new. web dom's runs reach
// the union carried from main as they were, on index.js before the
// change: the union reads them on the changed tree, so its mutation score
// is main's (17 sites, 9 killed), not counted twice where the change moved
// sites. Under the default mutants.scope, project (design-monorepo
// §13.12), web's calls mutate web's files only, so toCents' mutant, which
// only web's tests kill, stays uncovered.
func TestCopiesOfOneTestNeverFailACoreChangesGates(t *testing.T) {
	if testing.Short() {
		t.Skip("runs vitest and mutants")
	}
	pinAsdfNode(t)
	root := copyWorkspace(t, "monorepo-js")
	gitRoot(t, root)
	testutil.Git(t, root, "branch", "-M", "main")
	core := []string{"--project", "packages/core", "--suite", "unit"}
	webUnit := []string{"--project", "apps/web", "--suite", "unit"}
	webDom := []string{"--project", "apps/web", "--suite", "dom"}
	vitest := []string{"--", "npx", "vitest", "run"}
	call := func(store string, who, flags []string, project ...string) []string {
		args := append(append(append([]string{}, who...), flags...), vitest...)
		if len(project) > 0 {
			args = append(args, "--project", project[0])
		}
		return withStore(store, args...)
	}
	onMain := []string{"--per-test", "--mutants", "--min-timeout", "60"}
	baseline := jobStore(t, "main.db")
	callOK(t, root, call(baseline, core, onMain)...)
	callOK(t, root, call(baseline, webUnit, onMain, "unit")...)
	callOK(t, root, call(baseline, webDom, onMain, "dom")...)
	for _, cmd := range []string{"assay", "refine"} {
		if code, _, stderr := runCapture([]string{cmd, "--root", root, "--store", baseline, "--report-only"}, "v0.0.0-test"); code != 0 {
			t.Fatalf("%s: exit %d\n%s", cmd, code, stderr)
		}
	}
	base := wantStableKills(t, "main", root, baseline, 3)
	mainGaps := gapCounts(t, root, baseline)
	eqCall(t, "main's gaps: clamp's two survivors, percentOf's five and toCents' one uncovered", mainGaps, "2 survived, 6 uncovered")
	eqCall(t, "main: both copies of price.test.js's tests are rows", len(slices.DeleteFunc(slices.Clone(base), func(r string) bool {
		return !strings.HasPrefix(r, "apps/web/test/price.test.js::")
	})), 6)

	testutil.Git(t, root, "checkout", "-q", "-b", "feature")
	editLine(t, root, "packages/core/src/index.js", 16, "  return Math.round(n * 100); // whole cents")
	commitAll(t, root, "toCents comment")
	a, b := jobStore(t, "core.db"), jobStore(t, "web.db")
	copyFile(t, baseline, a)
	copyFile(t, baseline, b)
	pr := []string{"--base", "main", "--affected", "--gate", "--mutants", "--min-timeout", "60"}
	newOf := func(g gated) []string {
		var out []string
		for _, e := range g.v.Ratchet.Entries {
			if e.Gates || strings.HasPrefix(string(e.Key), "shadowed:") && e.Class == "new" {
				out = append(out, string(e.Class)+" "+string(e.Key))
			}
		}
		return out
	}

	gc := gateRun(t, root, call(a, core, pr)...)
	eqCall(t, "core's call: nothing gates", newOf(gc), []string(nil))
	wantGateExit(t, gc, 0)
	// core's call holds web unit's and web dom's runs carried from main (one
	// of them on index.js before the change): its Totals mutation score is
	// the sites of core's files (10) once each, as the union reads them, not
	// the rows of the runs added up; web's runs hold none of core's sites
	// (mutants.scope project), so only core's own kills count
	eqCall(t, "core's call: Totals mutation score over the sites of its files, each once", mutationScore(gc), "20.0 → 20.0")
	for _, m := range gc.v.Metrics {
		if m.Gate == "mutation" {
			t.Errorf("core's call: a %q gate row: the kill rate's rules are rows of gate %q", m.Gate, gatepkg.KillRateGate)
		}
	}
	gw := gateRun(t, root, call(b, webUnit, pr, "unit")...)
	eqCall(t, "web unit's call: no new shadowed test, nothing gates", newOf(gw), []string(nil))
	wantGateExit(t, gw, 0)
	wantStableKills(t, "web unit's head", root, b, 3)

	head := jobStore(t, "head.db")
	m := mergeRun(t, root, a, b, "--into", head, "--base", "main", "--gate")
	var gating []string
	for _, e := range m.doc.Sections.Gates.Ratchet.Entries {
		if e.Gates || strings.HasPrefix(e.Key, "shadowed:") && e.Class == "new" {
			gating = append(gating, e.Class+" "+e.Key)
		}
	}
	eqCall(t, "the union: no new shadowed test, nothing gates", gating, []string(nil))
	eqCall(t, "the union passes", m.code, 0)
	wantStableKills(t, "the union's head", root, head, 3)
	var score []string
	for _, tot := range m.doc.Sections.Gates.Ratchet.Totals {
		if tot.Name == "mutation_score" && tot.Before != nil && tot.After != nil {
			score = append(score, fmt.Sprintf("%.1f → %.1f", *tot.Before, *tot.After))
		}
	}
	eqCall(t, "the union's mutation score: a change to toCents moves no other site", score, []string{"52.9 → 52.9"})
	eqCall(t, "the union's gaps: each site once", gapCounts(t, root, head), mainGaps)

	// smoke: the text form of the union's verdict passes, and a second merge judges the same
	code, stdout, _ := runCapture([]string{"store", "merge", "--root", root, a, b, "--into", jobStore(t, "text.db"), "--base", "main",
		"--gate"}, "v0.0.0-test")
	wantText(t, stdout, "gates: PASS · store merge · baseline: store (main ", "mutation score % (killed / all sites)  52.9 → 52.9\n")
	eqCall(t, "text exit", code, 0)
}
