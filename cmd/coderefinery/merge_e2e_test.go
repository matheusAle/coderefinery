package main

// End to end: `coderefinery store merge` (design-monorepo §9.2, §11.3,
// §13.3 G1, G5; design-cli §2.6, §4.5) on fixtures/monorepo-go and
// monorepo-js: parallel jobs' stores of one commit merged into one head,
// main's baseline built from a matrix, the union judged (a mutant one
// suite leaves alive and another kills is killed; deferred items get
// their verdicts), one store judged with no input, stores of different
// commits refused, and the advisory "Not run by any suite" list.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// merged is one `store merge --json` run.
type merged struct {
	code           int
	stdout, stderr string
	doc            struct {
		Snapshot struct {
			Commit string `json:"commit"`
			Tree   string `json:"tree"`
		} `json:"snapshot"`
		Sections struct {
			Merge struct {
				Inputs []string `json:"inputs"`
				Suites []struct {
					Project, Suite, From, Status string
					Layers                       []string
					Carried                      bool
				} `json:"suites"`
				Notes []string `json:"notes"`
			} `json:"merge"`
			Gates *struct {
				Baseline struct {
					From, Commit string
				}
				Scopes []struct {
					Project string
					Suites  []string
					Metrics []struct {
						Gate, Rule, Status, Reason string
						Before, After              *float64
						Hit, Of                    int
					}
				}
				Ratchet struct {
					Entries []struct {
						Class string `json:"class"`
						Key   string `json:"key"`
						Gates bool   `json:"gates"`
					} `json:"entries"`
					Regressions int `json:"regressions"`
					Totals      []struct {
						Name   string   `json:"name"`
						Before *float64 `json:"before"`
						After  *float64 `json:"after"`
					} `json:"totals"`
				}
				Deferred []struct {
					Kind, Project, Suite, File, Mutant, Reason string
					Line                                       int
					By                                         []string
					Resolved                                   bool
				}
				Exit int
			} `json:"gates"`
			NotRun []string `json:"not_run"`
		} `json:"sections"`
	}
}

// mergeRun runs `store merge --root root --json` with args.
func mergeRun(t *testing.T, root string, args ...string) merged {
	t.Helper()
	code, stdout, stderr := runCapture(append([]string{"store", "merge", "--root", root, "--json"}, args...), "v0.0.0-test")
	m := merged{code: code, stdout: stdout, stderr: stderr}
	if strings.HasPrefix(stdout, "{") {
		if err := json.Unmarshal([]byte(stdout), &m.doc); err != nil {
			t.Fatalf("stdout is not the merge document: %v\n%s", err, stdout)
		}
	}
	return m
}

// suites is "project suite from=<store> carried=<bool> layers" per merged suite.
func (m merged) suites() []string {
	var out []string
	for _, s := range m.doc.Sections.Merge.Suites {
		out = append(out, fmt.Sprintf("%s %s from=%s carried=%v %s", s.Project, s.Suite, filepath.Base(s.From), s.Carried,
			strings.Join(s.Layers, ",")))
	}
	return out
}

// metric is "<hit>/<of> <status>" (changed-lines) or "<before> → <after> <status>" of a scope's rule.
func (m merged) metric(scope, gate, rule string) string {
	for _, sc := range m.doc.Sections.Gates.Scopes {
		if sc.Project != scope {
			continue
		}
		for _, r := range sc.Metrics {
			if r.Gate == gate && r.Rule == rule {
				if rule == "changed-lines" {
					return fmt.Sprintf("%d/%d %s", r.Hit, r.Of, r.Status)
				}
				return fmt.Sprintf("%s → %s %s", opt(r.Before), opt(r.After), r.Status)
			}
		}
	}
	return "absent"
}

// headRuns is "project suite layer carried=<bool>" per run of the store's
// snapshot of the working tree.
func headRuns(t *testing.T, root, storePath string) []string {
	t.Helper()
	code, stdout, stderr := runCapture([]string{"export", "--root", root, "--store", storePath, "--json", "-"}, "v0.0.0-test")
	if code != 0 {
		t.Fatalf("export: %s", stderr)
	}
	var doc struct {
		Sections struct {
			Runs []struct {
				Module, Suite, Layer string
				Carried              bool
			} `json:"runs"`
		} `json:"sections"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range doc.Sections.Runs {
		out = append(out, fmt.Sprintf("%s %s %s carried=%v", r.Module, r.Suite, r.Layer, r.Carried))
	}
	slices.Sort(out)
	return out
}

// jobStore is a CI job's store path outside the checkout ($RUNNER_TEMP).
func jobStore(t *testing.T, name string) string {
	t.Helper()
	return filepath.Join(discover.Resolve(t.TempDir()), name)
}

// copyFile copies a store file (a job restoring the baseline cache).
func copyFile(t *testing.T, from, to string) {
	t.Helper()
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, data, 0o666); err != nil {
		t.Fatal(err)
	}
}

var (
	libUnit = []string{"--project", "lib", "--suite", "unit", "--", "go", "test", "./..."}
	svcUnit = []string{"--project", "svc", "--suite", "unit", "--", "go", "test", "./..."}
)

// withStore is a call's args with --store first.
func withStore(path string, call ...string) []string {
	return append([]string{"--store", path}, call...)
}

// main's matrix: each suite's job measures into its own store, the merge
// builds one baseline from them (no --gate), and a pull request's call
// restored from it selects and carries against it. Two stores that both
// measured lib unit: the newest run wins, with a note.
func TestMergeOfMainJobsIsOneBaseline(t *testing.T) {
	needTools(t, "go")
	root := copyFixture(t, "monorepo-go")
	gitRoot(t, root)
	testutil.Git(t, root, "branch", "-M", "main")
	a, b := jobStore(t, "lib.db"), jobStore(t, "svc.db")
	callOK(t, root, withStore(a, libUnit...)...)
	callOK(t, root, withStore(b, svcUnit...)...)
	baseline := jobStore(t, "baseline.db")

	m := mergeRun(t, root, a, b, "--into", baseline)
	eqCall(t, "exit", m.code, 0)
	eqCall(t, "each suite from the job that measured it", m.suites(), []string{
		"lib unit from=lib.db carried=false coverage,results", "svc unit from=svc.db carried=false coverage,results"})
	head := strings.TrimSpace(testutil.Git(t, root, "rev-parse", "HEAD"))
	eqCall(t, "the merged snapshot is the checkout's commit", m.doc.Snapshot.Commit, head)
	eqCall(t, "one head snapshot holds both suites, measured", headRuns(t, root, baseline), []string{
		"lib unit coverage carried=false", "lib unit results carried=false", "svc unit coverage carried=false", "svc unit results carried=false"})
	eqCall(t, "no conflict, no gates without --gate", []any{len(m.doc.Sections.Merge.Notes), m.doc.Sections.Gates == nil}, []any{0, true})

	// a pull request restores main's merged store: the call's baseline is
	// it, lib unit is carried from it
	testutil.Git(t, root, "checkout", "-q", "-b", "feature")
	editLine(t, root, "svc/price.go", 1, "package svc // prices")
	commitAll(t, root, "touch svc")
	pr := jobStore(t, "pr.db")
	copyFile(t, baseline, pr)
	got := measureRun(t, root, withStore(pr, "--project", "svc", "--suite", "unit", "--base", "main", "--affected", "--", "go", "test", "./...")...)
	eqCall(t, "pr exit", got.code, 0)
	wantText(t, got.stderr, "affected: baseline "+head[:10])
	eqCall(t, "the pull request's head carries lib unit from the merged baseline", headRuns(t, root, pr), []string{
		"lib unit coverage carried=true", "lib unit results carried=true", "svc unit coverage carried=false", "svc unit results carried=false"})

	// two stores measured lib unit (at different levels): the newest wins, with a note
	testutil.Git(t, root, "checkout", "-q", "main")
	again := jobStore(t, "lib-again.db")
	callOK(t, root, withStore(again, append([]string{"--per-test"}, libUnit...)...)...)
	m = mergeRun(t, root, a, b, again, "--into", jobStore(t, "twice.db"))
	eqCall(t, "exit", m.code, 0)
	eqCall(t, "the newest lib unit wins", m.suites()[0], "lib unit from=lib-again.db carried=false coverage,footprints,results")
	if len(m.doc.Sections.Merge.Notes) != 1 || !strings.HasPrefix(m.doc.Sections.Merge.Notes[0], "lib unit: measured in "+a+" and "+again+"; the newest run ("+again) {
		t.Fatalf("conflict note: %q", m.doc.Sections.Merge.Notes)
	}

	// smoke: the text form names the merged suites and where they came from
	code, stdout, _ := runCapture([]string{"store", "merge", "--root", root, a, b, "--into", jobStore(t, "text.db")}, "v0.0.0-test")
	wantText(t, stdout, "store merge · snapshot", "Merged: 2 suites of 2 projects from 2 stores", "lib      unit", a, b)
	eqCall(t, "text exit", code, 0)
}

// Stores of different commits are refused, and so are stores of a commit
// the checkout is not at (assay and refine read the checkout's source).
func TestMergeRefusesStoresOfDifferentCommits(t *testing.T) {
	needTools(t, "go")
	root := copyFixture(t, "monorepo-go")
	gitRoot(t, root)
	first := strings.TrimSpace(testutil.Git(t, root, "rev-parse", "HEAD"))
	a := jobStore(t, "a.db")
	callOK(t, root, withStore(a, libUnit...)...)
	editLine(t, root, "svc/price.go", 1, "package svc // prices")
	commitAll(t, root, "second")
	second := strings.TrimSpace(testutil.Git(t, root, "rev-parse", "HEAD"))
	b := jobStore(t, "b.db")
	callOK(t, root, withStore(b, svcUnit...)...)

	into := jobStore(t, "into.db")
	m := mergeRun(t, root, a, b, "--into", into)
	eqCall(t, "exit", m.code, 1)
	wantText(t, m.stderr, "coderefinery: store merge: the stores measured different commits: "+first[:12]+" ("+a+") and "+
		second[:12]+" ("+b+"); merge the jobs of one commit")
	if _, err := os.Stat(into); !os.IsNotExist(err) {
		t.Fatalf("a refused merge created --into: %v", err)
	}

	m = mergeRun(t, root, a, "--into", jobStore(t, "behind.db"))
	eqCall(t, "a store of another commit than the checkout's", m.code, 1)
	wantText(t, m.stderr, "the stores measured "+first[:12]+", the checkout is at "+second[:12]+": check out the commit the jobs measured")

	m = mergeRun(t, root, "--into", jobStore(t, "absent.db"))
	eqCall(t, "no input and no --into store", m.code, 1)
	wantText(t, m.stderr, "does not exist: name the jobs' stores to merge into it")
}

// G5: a pipeline that runs its calls one after another into one store
// judges what they deferred with `store merge --into <it> --gate` and no
// input. lib.go line 10 is Clamp's `return hi`: lib's tests never run it,
// svc's do. lib's call defers it; the merge finds svc's suite covering it.
// PercentOf's line 27, which no suite runs, fails the union's
// changed-lines.
func TestMergeWithNoInputsJudgesOneStore(t *testing.T) {
	root := monorepoGoBase(t, "")
	single := store.DBPath(root)
	editLine(t, root, "lib/lib.go", 10, "\t\treturn hi // the ceiling")
	commitAll(t, root, "edit Clamp")
	changed := []string{"--gate", "coverage.changed-lines=100"}
	g := gateRun(t, root, append(append([]string{"--project", "lib", "--suite", "unit", "--base", "main", "--gate"}, changed...),
		"--", "go", "test", "./...")...)
	wantGateExit(t, g, 0)
	eqCall(t, "lib's call defers its uncovered changed line", len(g.v.Deferred), 1)
	callOK(t, root, "--project", "svc", "--suite", "unit", "--base", "main", "--", "go", "test", "./...")

	m := mergeRun(t, root, append([]string{"--into", single, "--base", "main", "--gate"}, changed...)...)
	eqCall(t, "exit", m.code, 0)
	eqCall(t, "--into's own head is the only source", m.suites(), []string{
		"lib unit from=--into carried=false coverage,results", "svc unit from=--into carried=false coverage,results"})
	d := m.doc.Sections.Gates.Deferred
	eqCall(t, "the deferred line's verdict", d, []struct {
		Kind, Project, Suite, File, Mutant, Reason string
		Line                                       int
		By                                         []string
		Resolved                                   bool
	}{{Kind: "line", Project: "lib", Suite: "unit", File: "lib/lib.go", Reason: "covered by svc unit in the baseline", Line: 10,
		By: []string{"svc unit"}, Resolved: true}})
	eqCall(t, "lib's changed lines over the union", m.metric("lib", "coverage", "changed-lines"), "1/1 pass")
	eqCall(t, "the repository's", m.metric("repo", "coverage", "changed-lines"), "1/1 pass")
	eqCall(t, "the baseline is main's snapshot", m.doc.Sections.Gates.Baseline.From, "store")

	// smoke: the text form
	code, stdout, _ := runCapture(append([]string{"store", "merge", "--root", root, "--into", single, "--base", "main", "--gate"}, changed...),
		"v0.0.0-test")
	wantText(t, stdout, "gates: PASS · store merge · baseline: store (main ", "deferred", "lib unit", "uncovered line lib/lib.go:10",
		"(covered by svc unit in the baseline)", "covered by svc unit")
	eqCall(t, "text exit", code, 0)

	editLine(t, root, "lib/lib.go", 27, "\treturn part / total * 100 // a percentage")
	commitAll(t, root, "edit PercentOf")
	callOK(t, root, "--project", "lib", "--suite", "unit", "--base", "main", "--", "go", "test", "./...")
	callOK(t, root, "--project", "svc", "--suite", "unit", "--base", "main", "--", "go", "test", "./...")
	m = mergeRun(t, root, append([]string{"--into", single, "--base", "main", "--gate"}, changed...)...)
	eqCall(t, "PercentOf's line: covered by no suite", []any{m.code, m.metric("lib", "coverage", "changed-lines")}, []any{3, "1/2 fail"})
}

// G1: the test files no stored suite's results name are listed by assay,
// refine and store merge, as advice: the integration-tagged test of svc
// until a call runs `go test -tags integration`. It never changes an exit
// code.
func TestNotRunByAnySuiteIsListedAndNeverGates(t *testing.T) {
	needTools(t, "go")
	root := copyFixture(t, "monorepo-go")
	gitRoot(t, root)
	callOK(t, root, libUnit...)
	callOK(t, root, svcUnit...)
	notRun := func(cmd string) ([]string, int) {
		t.Helper()
		code, stdout, stderr := runCapture([]string{cmd, "--root", root, "--json"}, "v0.0.0-test")
		var doc struct {
			Sections map[string]json.RawMessage `json:"sections"`
		}
		if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
			t.Fatalf("%s: %v\n%s", cmd, err, stderr)
		}
		var files []string
		if raw, ok := doc.Sections["not_run"]; ok {
			if err := json.Unmarshal(raw, &files); err != nil {
				t.Fatal(err)
			}
		}
		return files, code
	}
	assayFiles, assayCode := notRun("assay")
	refineFiles, refineCode := notRun("refine")
	want := []string{"svc/checkout_integration_test.go"}
	eqCall(t, "assay lists the integration test", assayFiles, want)
	eqCall(t, "refine lists it", refineFiles, want)
	m := mergeRun(t, root, "--into", store.DBPath(root))
	eqCall(t, "store merge lists it, exit 0", []any{m.doc.Sections.NotRun, m.code}, []any{want, 0})
	code, stdout, _ := runCapture([]string{"assay", "--root", root}, "v0.0.0-test")
	wantText(t, stdout, "Not run by any suite: 1 test file no stored suite's results name (advice: never gates)",
		"  svc/checkout_integration_test.go", "coderefinery measure --project DIR --suite NAME -- <command>")
	eqCall(t, "text exit as --json's", code, assayCode)

	callOK(t, root, "--project", "svc", "--suite", "integration", "--", "go", "test", "-tags", "integration", "./...")
	assayAfter, assayCodeAfter := notRun("assay")
	refineAfter, refineCodeAfter := notRun("refine")
	eqCall(t, "a call runs it: listed nowhere", [][]string{assayAfter, refineAfter}, [][]string{nil, nil})
	eqCall(t, "the list never changed an exit code", []int{assayCode, refineCode}, []int{assayCodeAfter, refineCodeAfter})
}

// A survivor on a CHANGED body line is deferred as well (§13.3 G3): the
// baseline has no counterpart for line 16, but web covered toCents there,
// and web's suite mutates core's covered sites (webCovered), so the
// function is covered elsewhere.
func TestCoreDefersASurvivorOnAnEditedBodyLine(t *testing.T) {
	if testing.Short() {
		t.Skip("runs vitest and mutants")
	}
	pinAsdfNode(t)
	root := copyWorkspace(t, "monorepo-js")
	webCovered(t, root)
	gitRoot(t, root)
	testutil.Git(t, root, "branch", "-M", "main")
	core := []string{"--project", "packages/core", "--suite", "unit"}
	web := []string{"--project", "apps/web", "--suite", "unit"}
	vitest := []string{"--", "npx", "vitest", "run"}
	baseline := jobStore(t, "main.db")
	callOK(t, root, withStore(baseline, append(append(append([]string{}, core...), "--mutants", "--min-timeout", "60"), vitest...)...)...)
	callOK(t, root, withStore(baseline, append(append(append([]string{}, web...), vitest...), "--project", "unit")...)...)
	for _, cmd := range []string{"assay", "refine"} {
		if code, _, stderr := runCapture([]string{cmd, "--root", root, "--store", baseline, "--report-only"}, "v0.0.0-test"); code != 0 {
			t.Fatalf("%s: exit %d\n%s", cmd, code, stderr)
		}
	}
	testutil.Git(t, root, "checkout", "-q", "-b", "feature")
	editLine(t, root, "packages/core/src/index.js", 16, "  return Math.round(n * 100); // whole cents")
	commitAll(t, root, "toCents body comment")
	a := jobStore(t, "core.db")
	copyFile(t, baseline, a)
	lines := []string{"--base", "main", "--mutants", "--lines", "16", "--min-timeout", "60"}

	g := gateRun(t, root, withStore(a, append(append(append(append([]string{}, core...), "--gate", "--include-uncovered"), lines...), vitest...)...)...)
	wantGateExit(t, g, 0)
	var deferred []string
	for _, e := range g.v.Ratchet.Entries {
		if string(e.Class) == "deferred" {
			deferred = append(deferred, string(e.Key)+" "+e.Note)
		}
	}
	eqCall(t, "core's call defers the survivor on the edited line", deferred,
		[]string{"survivor:packages/core/src/index.js#index/defn/toCents#arithmetic:*→/#0 covered by apps/web unit in the baseline"})
	// smoke: the verdict says so in text and nothing failed
	eqCall(t, "nothing fails", g.v.Ratchet.Regressions, 0)
}

// webCovered commits a config under which apps/web's suite mutates the
// covered files of other projects (projects.apps/web.mutants.scope
// covered, design-monorepo §13.12): only such a suite can kill core's
// mutants, so only to it is a core survivor deferred.
func webCovered(t *testing.T, root string) {
	t.Helper()
	testutil.WriteFile(t, filepath.Join(root, ".coderefinery", "config.json"), `{"projects": {"apps/web": {"mutants": {"scope": "covered"}}}}`)
}

// §9.2: core's (lib's) unit suite on main leaves toCents' `n * 100 -> n /
// 100` alive only because it never runs it (--include-uncovered makes it
// run and survive); web's unit suite, which mutates core's covered sites
// (webCovered), kills it. The pull request changes
// toCents' signature line: core's call defers its survivor (the baseline
// shows web covering toCents), web's call kills it, and the merge of the
// two jobs' stores counts it killed and passes. Without web's store the
// same survivor fails the merge.
func TestMergeJudgesACoreSurvivorKilledByWeb(t *testing.T) {
	if testing.Short() {
		t.Skip("runs vitest and mutants")
	}
	pinAsdfNode(t)
	root := copyWorkspace(t, "monorepo-js")
	webCovered(t, root)
	gitRoot(t, root)
	testutil.Git(t, root, "branch", "-M", "main")
	core := []string{"--project", "packages/core", "--suite", "unit"}
	web := []string{"--project", "apps/web", "--suite", "unit"}
	vitest := []string{"--", "npx", "vitest", "run"}
	baseline := jobStore(t, "main.db")
	callOK(t, root, withStore(baseline, append(append(append([]string{}, core...), "--mutants", "--min-timeout", "60"), vitest...)...)...)
	callOK(t, root, withStore(baseline, append(append(append([]string{}, web...), vitest...), "--project", "unit")...)...)
	for _, cmd := range []string{"assay", "refine"} {
		if code, _, stderr := runCapture([]string{cmd, "--root", root, "--store", baseline, "--report-only"}, "v0.0.0-test"); code != 0 {
			t.Fatalf("%s: exit %d\n%s", cmd, code, stderr)
		}
	}
	testutil.Git(t, root, "checkout", "-q", "-b", "feature")
	editLine(t, root, "packages/core/src/index.js", 15, "export function toCents(n) { // whole cents")
	commitAll(t, root, "toCents comment")
	a, b := jobStore(t, "core.db"), jobStore(t, "web.db")
	copyFile(t, baseline, a)
	copyFile(t, baseline, b)
	lines := []string{"--base", "main", "--mutants", "--lines", "16", "--min-timeout", "60"}

	g := gateRun(t, root, withStore(a, append(append(append(append([]string{}, core...), "--gate", "--include-uncovered"), lines...), vitest...)...)...)
	wantGateExit(t, g, 0)
	var deferred []string
	for _, e := range g.v.Ratchet.Entries {
		if string(e.Class) == "deferred" {
			deferred = append(deferred, string(e.Key)+" "+e.Note)
		}
	}
	survivor := "survivor:packages/core/src/index.js#index/defn/toCents#arithmetic:*→/#0"
	eqCall(t, "core's call defers toCents' survivor", deferred, []string{survivor + " covered by apps/web unit in the baseline"})
	if m := measureRun(t, root, withStore(b, append(append(append([]string{}, web...), lines...), append(vitest, "--project", "unit")...)...)...); m.code != 0 {
		t.Fatalf("web's call: exit %d\n%s", m.code, m.stderr)
	}

	m := mergeRun(t, root, a, b, "--into", jobStore(t, "head.db"), "--base", "main", "--gate")
	eqCall(t, "the union passes", m.code, 0)
	eqCall(t, "the survivor's verdict: killed by web's suite", m.doc.Sections.Gates.Deferred, []struct {
		Kind, Project, Suite, File, Mutant, Reason string
		Line                                       int
		By                                         []string
		Resolved                                   bool
	}{{Kind: "survivor", Project: "packages/core", Suite: "unit", File: "packages/core/src/index.js", Mutant: "* → /",
		Reason: "covered by apps/web unit in the baseline", Line: 16, By: []string{"apps/web unit"}, Resolved: true}})
	for _, e := range m.doc.Sections.Gates.Ratchet.Entries {
		if e.Key == survivor {
			t.Fatalf("toCents' survivor is a finding of the union: %+v", e)
		}
	}
	eqCall(t, "nothing fails", m.doc.Sections.Gates.Ratchet.Regressions, 0)

	alone := mergeRun(t, root, a, "--into", jobStore(t, "core-only.db"), "--base", "main", "--gate")
	eqCall(t, "core's store alone: the survivor survives every suite", alone.code, 3)
	var gating []string
	for _, e := range alone.doc.Sections.Gates.Ratchet.Entries {
		if e.Gates {
			gating = append(gating, e.Class+" "+e.Key)
		}
	}
	eqCall(t, "it fails as new", gating, []string{"new " + survivor})

	// smoke: the text form of the union's verdict
	code, stdout, _ := runCapture([]string{"store", "merge", "--root", root, a, b, "--into", jobStore(t, "text.db"), "--base", "main",
		"--gate"}, "v0.0.0-test")
	wantText(t, stdout, "gates: PASS · store merge · baseline: store (main ", "deferred", "packages/core unit",
		"survivor * → / in packages/core/src/index.js:16", "killed by apps/web unit")
	eqCall(t, "text exit", code, 0)
}
