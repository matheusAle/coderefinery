package main

// Cross-project facts of fixtures/monorepo-js (design-monorepo §5.3, §8.1,
// §9.1, §9.3; the fixture's README): web's suites cover core through the
// @m/core workspace link, and web's call mutates core and kills what only
// web's tests check.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// copyWorkspace copies an npm-workspaces fixture whose node_modules holds
// workspace links: node_modules is recreated as links to the fixture's
// installed packages, the workspace links copied as written (relative), so
// @m/core names the copy's packages/core as `npm ci` would in a fresh
// checkout.
func copyWorkspace(t *testing.T, name string) string {
	t.Helper()
	src, err := filepath.Abs(filepath.Join("..", "..", "fixtures", name, "node_modules"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src); err != nil {
		t.Skip("fixtures/" + name + "/node_modules missing: run fixtures/setup-tests.sh")
	}
	root := copyFixture(t, name, "node_modules")
	dst := filepath.Join(root, "node_modules")
	if err := os.Remove(dst); err != nil {
		t.Fatal(err)
	}
	var mirror func(src, dst string)
	mirror = func(src, dst string) {
		if err := os.Mkdir(dst, 0o777); err != nil {
			t.Fatal(err)
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			from, to := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
			if strings.HasPrefix(e.Name(), "@") && e.IsDir() {
				mirror(from, to)
				continue
			}
			target, err := os.Readlink(from)
			if err != nil || filepath.IsAbs(target) {
				target = from // an installed package
			}
			if err := os.Symlink(target, to); err != nil {
				t.Fatal(err)
			}
		}
	}
	mirror(src, dst)
	return root
}

// A1 of design-monorepo: core's own suite leaves toCents and clamp's high
// arm (lines 6-7) unrun; web's unit and dom suites run both through
// @m/core, and no suite runs percentOf (line 20).
func TestDependentSuiteCoversTheInternalPackageOnMonorepoJS(t *testing.T) {
	if testing.Short() {
		t.Skip("runs vitest")
	}
	pinAsdfNode(t)
	root := copyWorkspace(t, "monorepo-js")
	gitRoot(t, root)
	callOK(t, root, "--project", "packages/core", "--suite", "unit", "--", "npx", "vitest", "run")
	callOK(t, root, "--project", "apps/web", "--suite", "unit", "--", "npx", "vitest", "run", "--project", "unit")
	callOK(t, root, "--project", "apps/web", "--suite", "dom", "--", "npx", "vitest", "run", "--project", "dom")
	doc := exportRuns(t, root)
	core := "packages/core/src/index.js"
	// lines: 3 low arm, 6 high arm, 12 round2, 16 toCents, 20 percentOf
	eqCall(t, "core/unit: the low arm and round2 only", doc.hitOf(t, "packages/core", "unit", core, 3, 6, 12, 16, 20),
		[]bool{true, false, true, false, false})
	eqCall(t, "web/unit: the high arm, round2 and toCents of core", doc.hitOf(t, "apps/web", "unit", core, 3, 6, 12, 16, 20),
		[]bool{false, true, true, true, false})
	eqCall(t, "web/dom: the same core lines", doc.hitOf(t, "apps/web", "dom", core, 3, 6, 12, 16, 20),
		[]bool{false, true, true, true, false})
	eqCall(t, "renderPrice: web/unit leaves it at 0%, web/dom runs it",
		[]bool{doc.hitOf(t, "apps/web", "unit", "apps/web/src/render.js", 4)[0], doc.hitOf(t, "apps/web", "dom", "apps/web/src/render.js", 4)[0]},
		[]bool{false, true})
	// smoke: percentOf is executable code no suite ran, not a gap in the report
	for _, c := range doc.Sections.Layers.Coverage {
		if c.File == core && !containsInt(c.Exec, 20) {
			t.Errorf("run %d: percentOf's line 20 is not an executable line: %v", c.Run, c.Exec)
		}
	}
}

func containsInt(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// §9.1 and §9.3: web's call under --mutants-scope covered (§13.12)
// mutates core's functions its suite runs, in
// workers whose @m/core link is the worker's own (mutated) core. toCents'
// `n * 100 -> n / 100` (line 16) is killed by web's priceInCents test;
// core's own call leaves it unrun; percentOf's mutants stay uncovered.
func TestCoreMutantIsKilledByTheDependentsTestOnMonorepoJS(t *testing.T) {
	if testing.Short() {
		t.Skip("runs vitest and mutants")
	}
	pinAsdfNode(t)
	root := copyWorkspace(t, "monorepo-js")
	gitRoot(t, root)
	outcomes := func(m measured) map[string]string {
		t.Helper()
		if m.code != 0 && m.code != 3 {
			t.Fatalf("exit %d\n%s", m.code, m.stderr)
		}
		out := map[string]string{}
		for _, mu := range exportMutants(t, root) {
			if mu.File == "packages/core/src/index.js" {
				out[mu.Original+"->"+mu.Replacement+"@"+strconv.Itoa(mu.Line)] = mu.Outcome
			}
		}
		return out
	}
	coreOwn := outcomes(measureRun(t, root, "--project", "packages/core", "--suite", "unit", "--mutants=all",
		"--min-timeout", "60", "--", "npx", "vitest", "run"))
	web := outcomes(measureRun(t, root, "--project", "apps/web", "--suite", "unit", "--mutants=all", "--mutants-scope", "covered",
		"--min-timeout", "60", "--", "npx", "vitest", "run", "--project", "unit"))
	eqCall(t, "toCents' mutant: unrun by core's suite, killed by web's", []string{coreOwn["*->/@16"], web["*->/@16"]},
		[]string{"uncovered", "killed"})
	eqCall(t, "percentOf's mutant: no suite runs it", []string{coreOwn["*->/@20"], web["*->/@20"]}, []string{"uncovered", "uncovered"})
	eqCall(t, "round2's mutant: both kill it", []string{coreOwn["*->/@12"], web["*->/@12"]}, []string{"killed", "killed"})
	// smoke: the kill is credited to web's test, and the run is web's suite
	eqCall(t, "toCents' mutant killed by", killersOf(t, root, "packages/core/src/index.js", 16, "*"),
		[]string{"apps/web/test/price.test.js::priceInCents converts the price"})
}

// killersOf is killed_by of the newest mutants run's row at file:line
// mutating original.
func killersOf(t *testing.T, root, file string, line int, original string) []string {
	t.Helper()
	code, stdout, stderr := runCapture([]string{"export", "--root", root, "--json", "-"}, "v0.0.0-test")
	if code != 0 {
		t.Fatalf("export: %s", stderr)
	}
	var doc struct {
		Sections struct {
			Layers struct {
				Mutants []struct {
					Run      int64    `json:"run"`
					File     string   `json:"file"`
					Line     int      `json:"line"`
					Original string   `json:"original"`
					KilledBy []string `json:"killed_by"`
				} `json:"mutants"`
			} `json:"layers"`
		} `json:"sections"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	var last int64
	var killers []string
	for _, m := range doc.Sections.Layers.Mutants {
		if m.File == file && m.Line == line && m.Original == original && m.Run >= last {
			last, killers = m.Run, m.KilledBy
		}
	}
	return killers
}

// Runner configs are not source (owner, 2026-11-12): apps/web/vitest.config.js
// is never filled at 0%, so no assay row names it, while the fixture's
// sources are still judged.
func TestAssayLeavesRunnerConfigsOutOnMonorepoJS(t *testing.T) {
	if testing.Short() {
		t.Skip("runs vitest")
	}
	pinAsdfNode(t)
	root := copyWorkspace(t, "monorepo-js")
	gitRoot(t, root)
	callOK(t, root, "--project", "packages/core", "--suite", "unit", "--", "npx", "vitest", "run")
	callOK(t, root, "--project", "apps/web", "--suite", "unit", "--", "npx", "vitest", "run", "--project", "unit")
	code, stdout, stderr := runCapture([]string{"assay", "--root", root, "--json", "--only", "crap", "--set", "thresholds.crap=0.5"}, "v0.0.0-test")
	if code != 0 && code != 3 {
		t.Fatalf("assay: exit %d %s", code, stderr)
	}
	var doc struct {
		Findings []struct {
			File string `json:"file"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	files := map[string]bool{}
	for _, f := range doc.Findings {
		files[f.File] = true
	}
	eqCall(t, "vitest.config.js is not source: no assay row", files["apps/web/vitest.config.js"], false)
	covered := map[string]bool{}
	for _, c := range exportRuns(t, root).Sections.Layers.Coverage {
		covered[c.File] = true
	}
	eqCall(t, "vitest.config.js is not filled at 0%: no coverage row", covered["apps/web/vitest.config.js"], false)
	eqCall(t, "web's sources are", covered["apps/web/src/price.js"], true)
	if strings.Contains(stdout, "vitest.config") {
		t.Errorf("smoke: the report names a runner config:\n%s", stdout)
	}
	if !strings.Contains(stdout, "packages/core/src/index.js") {
		t.Errorf("smoke: core's source is still judged:\n%s", stdout)
	}
}

// Only web's unit suite ran --mutants: the tests of core's unit and web's dom
// suites are not judged (listed apart with the call to run), never zero-kill
// or shadowed, and out of the set cover.
func TestTestsOfASuiteWithoutMutantsAreNotJudged(t *testing.T) {
	if testing.Short() {
		t.Skip("runs vitest and mutants")
	}
	pinAsdfNode(t)
	root := copyWorkspace(t, "monorepo-js")
	gitRoot(t, root)
	callOK(t, root, "--project", "packages/core", "--suite", "unit", "--", "npx", "vitest", "run")
	callOK(t, root, "--project", "apps/web", "--suite", "dom", "--", "npx", "vitest", "run", "--project", "dom")
	m := measureRun(t, root, "--project", "apps/web", "--suite", "unit", "--mutants=all", "--min-timeout", "60",
		"--", "npx", "vitest", "run", "--project", "unit")
	if m.code != 0 && m.code != 3 {
		t.Fatalf("exit %d\n%s", m.code, m.stderr)
	}
	code, stdout, stderr := runCapture([]string{"refine", "--root", root, "--json", "--only", "kills"}, "v0.0.0-test")
	if code != 0 && code != 3 {
		t.Fatalf("refine: exit %d %s", code, stderr)
	}
	var doc struct {
		Sections struct {
			Kills struct {
				Tests []struct {
					ID      string `json:"id"`
					InCover bool   `json:"in_cover"`
				} `json:"tests"`
				LeftOut map[string][]string `json:"left_out"`
			} `json:"kills"`
		} `json:"sections"`
		Findings []struct {
			Detail json.RawMessage `json:"detail"`
			Key    json.RawMessage `json:"key"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	notJudged := doc.Sections.Kills.LeftOut["no-mutants"]
	judged := map[string]bool{}
	for _, r := range doc.Sections.Kills.Tests {
		judged[r.ID] = true
	}
	eqCall(t, "core's and dom's tests are listed as not judged", len(notJudged) > 0, true)
	for _, id := range notJudged {
		if judged[id] {
			t.Errorf("%s is not judged but has a kills row", id)
		}
	}
	eqCall(t, "web unit's tests are judged", len(judged) > 0, true)
	_, text, _ := runCapture([]string{"refine", "--root", root, "--only", "kills"}, "v0.0.0-test")
	if strings.Contains(text, "judged without it") || strings.Contains(text, "no mutants layer") {
		t.Errorf("smoke: the misleading warning is back:\n%s", text)
	}
	for _, want := range []string{"coderefinery measure --project packages/core --suite unit --mutants -- <command>",
		"coderefinery measure --project apps/web --suite dom --mutants -- <command>"} {
		if !strings.Contains(text, want) {
			t.Errorf("smoke: the text lists no %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "apps/web unit ran no mutants") {
		t.Errorf("smoke: web unit ran mutants:\n%s", text)
	}
	for _, f := range doc.Findings {
		for _, id := range notJudged {
			if strings.Contains(string(f.Key), id) {
				t.Errorf("a not-judged test %s has a finding %s", id, f.Key)
			}
		}
	}
}

// --limits per-test (the default) and --limits suite store the same
// verdicts on web's unit call, core's sites included: every outcome,
// sentinel and killer; only the per-test call's run note counts narrowed
// runs with per-test limits (vitest runs its tests in one process: no
// peaks, so their memory limits are the suite's).
func TestPerTestLimitsJudgeLikeTheSuitesOnMonorepoJS(t *testing.T) {
	if testing.Short() {
		t.Skip("runs vitest and mutants twice")
	}
	pinAsdfNode(t)
	root := copyWorkspace(t, "monorepo-js")
	gitRoot(t, root)
	type mutant struct {
		Run                                            int64
		File, Original, Replacement, Outcome, Sentinel string
		Line                                           int
		KilledBy                                       []string `json:"killed_by"`
	}
	latest := func() (map[string]string, string) {
		t.Helper()
		code, stdout, stderr := runCapture([]string{"export", "--root", root, "--json", "-"}, "v0.0.0-test")
		if code != 0 {
			t.Fatalf("export: %s", stderr)
		}
		var doc struct {
			Sections struct {
				Runs []struct {
					ID    int64  `json:"id"`
					Layer string `json:"layer"`
					Note  string `json:"note"`
				} `json:"runs"`
				Layers struct {
					Mutants []mutant `json:"mutants"`
				} `json:"layers"`
			} `json:"sections"`
		}
		if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
			t.Fatal(err)
		}
		var last int64
		note := ""
		for _, r := range doc.Sections.Runs {
			if r.Layer == "mutants" && r.ID > last {
				last, note = r.ID, r.Note
			}
		}
		out := map[string]string{}
		for _, m := range doc.Sections.Layers.Mutants {
			if m.Run == last {
				v := m.Outcome
				for _, part := range []string{m.Sentinel, strings.Join(m.KilledBy, ",")} {
					if part != "" {
						v += " " + part
					}
				}
				out[fmt.Sprintf("%s:%d %s->%s", m.File, m.Line, m.Original, m.Replacement)] = v
			}
		}
		return out, note
	}
	call := func(limits string) (map[string]string, string) {
		m := measureRun(t, root, "--project", "apps/web", "--suite", "unit", "--per-test", "--mutants=all", "--mutants-scope", "covered",
			"--max-workers", "2", "--limits", limits, "--", "npx", "vitest", "run", "--project", "unit")
		if m.code != 0 && m.code != 3 {
			t.Fatalf("--limits %s: exit %d\n%s", limits, m.code, m.stderr)
		}
		return latest()
	}
	suite, suiteNote := call("suite")
	perTest, perTestNote := call("per-test")
	eqCall(t, "the same verdicts", perTest, suite)
	if len(suite) == 0 || suite["packages/core/src/index.js:16 *->/"] != "killed apps/web/test/price.test.js::priceInCents converts the price" {
		t.Errorf("smoke: core's toCents mutant is web's test's kill: %v", suite)
	}
	if !regexp.MustCompile(`limits: per-test for [1-9]\d* narrowed run\(s\) \(median [^,)]+\); memory: suite for [1-9]\d* \(no per-test peaks\)`).MatchString(perTestNote) ||
		strings.Contains(suiteNote, "limits:") {
		t.Errorf("notes: per-test %q, suite %q", perTestNote, suiteNote)
	}
}
