package main

// End to end: the measure call of design-monorepo §4 and §6 (P2). Every
// measure names its suite and its command; one call per (project, suite);
// the head snapshot carries the other suites; a test id two suites of one
// project share reads with its suite.

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

func eqCall[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s\n got %#v\nwant %#v", what, got, want)
	}
}

// callOK runs one call and fails the test unless it exits 0.
func callOK(t *testing.T, root string, args ...string) measured {
	t.Helper()
	m := measureRun(t, root, args...)
	if m.code != 0 {
		t.Fatalf("measure %v: exit %d\n%s\n%s", args, m.code, m.stdout, m.stderr)
	}
	return m
}

// snapshotSuites is "project suite: layers" per (project, suite) of the
// store's snapshot of the working tree, carried runs marked.
func snapshotSuites(t *testing.T, root string) []string {
	t.Helper()
	s := openStore(t, root)
	tree, err := measure.ReadTree(root)
	if err != nil {
		t.Fatal(err)
	}
	snap, ok, err := s.FindSnapshot(context.Background(), tree.Commit, tree.Hash)
	if err != nil || !ok {
		t.Fatalf("no snapshot of the working tree: %v", err)
	}
	runs, err := s.Runs(context.Background(), snap.ID)
	if err != nil {
		t.Fatal(err)
	}
	layers := map[string][]string{}
	for _, r := range runs {
		l := string(r.Key.Layer)
		if r.Carried {
			l += " (carried)"
		}
		key := r.Module.Dir + " " + r.Suite.Name
		layers[key] = append(layers[key], l)
	}
	var out []string
	for k, ls := range layers {
		sort.Strings(ls)
		out = append(out, k+": "+strings.Join(ls, ", "))
	}
	sort.Strings(out)
	return out
}

// exportDoc is the export document's runs and results rows.
type exportedRuns struct {
	Sections struct {
		Runs []struct {
			ID     int64  `json:"id"`
			Module string `json:"module"`
			Suite  string `json:"suite"`
			Kind   string `json:"kind"`
			Layer  string `json:"layer"`
		} `json:"runs"`
		Layers struct {
			Results []struct {
				Run    int64  `json:"run"`
				Key    string `json:"key"`
				Parent bool   `json:"parent"`
			} `json:"results"`
			Coverage []struct {
				Run  int64  `json:"run"`
				File string `json:"file"`
				Hit  []int  `json:"hit"`
				Exec []int  `json:"lines"`
			} `json:"coverage"`
		} `json:"layers"`
	} `json:"sections"`
}

func exportRuns(t *testing.T, root string) exportedRuns {
	t.Helper()
	code, stdout, stderr := runCapture([]string{"export", "--root", root, "--json", "-"}, "v0.0.0-test")
	if code != 0 {
		t.Fatalf("export: %d %s", code, stderr)
	}
	var doc exportedRuns
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// testsOf is the leaf test ids (as the snapshot reads them) of the results
// run of (project, suite), sorted.
func (d exportedRuns) testsOf(project, suite string) []string {
	runs := map[int64]bool{}
	for _, r := range d.Sections.Runs {
		if r.Module == project && r.Suite == suite && r.Layer == "results" {
			runs[r.ID] = true
		}
	}
	var out []string
	for _, row := range d.Sections.Layers.Results {
		if runs[row.Run] && !row.Parent {
			out = append(out, row.Key)
		}
	}
	sort.Strings(out)
	return out
}

// hitOf says, per line, whether (project, suite)'s coverage hit it in file.
func (d exportedRuns) hitOf(t *testing.T, project, suite, file string, lines ...int) []bool {
	t.Helper()
	runs := map[int64]bool{}
	for _, r := range d.Sections.Runs {
		if r.Module == project && r.Suite == suite && r.Layer == "coverage" {
			runs[r.ID] = true
		}
	}
	for _, c := range d.Sections.Layers.Coverage {
		if !runs[c.Run] || c.File != file {
			continue
		}
		hit := map[int]bool{}
		for _, l := range c.Hit {
			hit[l] = true
		}
		var out []bool
		for _, l := range lines {
			out = append(out, hit[l])
		}
		return out
	}
	t.Fatalf("%s %s has no coverage of %s", project, suite, file)
	return nil
}

// TestBareMeasureExitsOneWithGuidance: design-monorepo §4.3. Without
// --suite and a command, measure runs nothing and says what a call is.
func TestBareMeasureExitsOneWithGuidance(t *testing.T) {
	root := copyFixture(t, "go")
	want := "coderefinery: " + measure.NeedsCall + "\nRun \"coderefinery measure --help\" for its flags.\n"
	for _, args := range [][]string{{"measure"}, {"measure", "--per-test", "--mutants"}, {"measure", "--suite", "test"},
		{"measure", "--suite", "test", "--"}} {
		code, stdout, stderr := runCapture(append([]string{"--root", root}, args...), "v0.0.0-test")
		eqCall(t, strings.Join(args, " "), []any{code, stdout, stderr}, []any{1, "", want})
	}
	code, _, stderr := runCapture([]string{"--root", root, "measure", "--test-command", "go test ./..."}, "v0.0.0-test")
	eqCall(t, "--test-command is gone", []any{code, strings.HasPrefix(stderr, "coderefinery: unknown flag --test-command")}, []any{1, true})
	if _, err := os.Stat(store.DBPath(root)); !os.IsNotExist(err) {
		t.Fatalf("a bare measure wrote a store: %v", err)
	}
	// smoke: the binary itself
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "measure")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 || !strings.Contains(string(out), measure.NeedsCall) {
		t.Fatalf("binary: %v %s", err, out)
	}
}

// The README's calls of fixtures/monorepo-js, one per suite, in sequence on
// one tree: each call stores its (project, suite), the snapshot gathers
// all three. After a change to web, a call of web/dom carries core/unit
// (its files unchanged) and not web/unit (its project changed). The
// project's own facts of the README; cross-project coverage is P3.
func TestOneSuitePerCallOnMonorepoJS(t *testing.T) {
	pinAsdfNode(t)
	root := copyFixture(t, "monorepo-js", "node_modules")
	gitRoot(t, root)
	core := callOK(t, root, "--project", "packages/core", "--suite", "unit", "--", "npx", "vitest", "run")
	eqCall(t, "core/unit: the call's line", []string{core.doc.Sections.Modules[0].Dir, core.doc.Sections.Modules[0].Suite,
		core.doc.Sections.Modules[0].Runner, core.doc.Sections.Modules[0].Action}, []string{"packages/core", "unit", "vitest (behind npx)", "ran"})
	eqCall(t, "core/unit: 3 tests", core.doc.Sections.Modules[0].Tests.Pass, 3)
	eqCall(t, "after core/unit", snapshotSuites(t, root), []string{"packages/core unit: coverage, results"})

	callOK(t, root, "--project", "apps/web", "--suite", "unit", "--", "npx", "vitest", "run", "--project", "unit")
	dom := callOK(t, root, "--project", "apps/web", "--suite", "dom", "--", "npx", "vitest", "run", "--project", "dom")
	eqCall(t, "web/dom: 4 tests", dom.doc.Sections.Modules[0].Tests.Pass, 4)
	eqCall(t, "one tree, three calls: one snapshot holds every suite", snapshotSuites(t, root), []string{
		"apps/web dom: coverage, results", "apps/web unit: coverage, results", "packages/core unit: coverage, results"})
	eqCall(t, "the same tree: nothing to carry", dom.doc.Sections.Carried, []string(nil))

	doc := exportRuns(t, root)
	eqCall(t, "core/unit's own facts: the low arm and round2 run; the high arm, toCents and percentOf do not",
		doc.hitOf(t, "packages/core", "unit", "packages/core/src/index.js", 3, 12, 6, 16, 20), []bool{true, true, false, false, false})
	eqCall(t, "renderPrice: web/unit leaves it at 0%", doc.hitOf(t, "apps/web", "unit", "apps/web/src/render.js", 4), []bool{false})
	eqCall(t, "renderPrice: web/dom runs it", doc.hitOf(t, "apps/web", "dom", "apps/web/src/render.js", 4), []bool{true})

	testutil.WriteFile(t, filepath.Join(root, "apps", "web", "src", "render.js"),
		testutil.ReadFile(t, filepath.Join(root, "apps", "web", "src", "render.js"))+"// edited\n")
	again := callOK(t, root, "--project", "apps/web", "--suite", "dom", "--", "npx", "vitest", "run", "--project", "dom")
	eqCall(t, "a new tree: web/dom runs", again.doc.Sections.Modules[0].Action, "ran")
	eqCall(t, "core/unit carried (its files unchanged); web/unit not (its project changed)", again.doc.Sections.Carried,
		[]string{"packages/core unit"})
	eqCall(t, "the new snapshot", snapshotSuites(t, root), []string{
		"apps/web dom: coverage, results", "packages/core unit: coverage (carried), results (carried)"})
}

// design-monorepo §7: apps/web/test/price.test.js runs in web's unit and
// dom suites, so its ids read with their suite; every other id stays as
// stored, and the stored keys never change.
func TestSharedTestFileGetsOneIdPerSuite(t *testing.T) {
	pinAsdfNode(t)
	root := copyFixture(t, "monorepo-js", "node_modules")
	gitRoot(t, root)
	callOK(t, root, "--project", "packages/core", "--suite", "unit", "--", "npx", "vitest", "run")
	callOK(t, root, "--project", "apps/web", "--suite", "unit", "--", "npx", "vitest", "run", "--project", "unit")
	before := exportRuns(t, root)
	price := "apps/web/test/price.test.js::"
	eqCall(t, "one suite of web: plain ids", before.testsOf("apps/web", "unit"), []string{price + "price applies a discount",
		price + "price caps the discount at 50 percent", price + "priceInCents converts the price"})

	callOK(t, root, "--project", "apps/web", "--suite", "dom", "--", "npx", "vitest", "run", "--project", "dom")
	doc := exportRuns(t, root)
	eqCall(t, "web/unit: the shared file's ids with @unit", doc.testsOf("apps/web", "unit"), []string{
		price + "price applies a discount @unit", price + "price caps the discount at 50 percent @unit",
		price + "priceInCents converts the price @unit"})
	eqCall(t, "web/dom: the shared file's ids with @dom, the dom-only test plain", doc.testsOf("apps/web", "dom"), []string{
		price + "price applies a discount @dom", price + "price caps the discount at 50 percent @dom",
		price + "priceInCents converts the price @dom", "apps/web/test/render.dom.test.js::renderPrice writes the price into the element"})
	eqCall(t, "core's ids never collide with another project's", doc.testsOf("packages/core", "unit"), []string{
		"packages/core/test/core.test.js::clamp keeps a value inside the range", "packages/core/test/core.test.js::clamp lifts a value below the range",
		"packages/core/test/core.test.js::round2 keeps two decimals"})
	// smoke: the store keeps the plain keys; @suite is decided when read
	s := openStore(t, root)
	var raw int
	snap := latestSnapshot(t, s)
	runs, _ := s.Runs(context.Background(), snap)
	for _, r := range runs {
		if r.Key.Layer != store.Results {
			continue
		}
		tests, _ := s.Tests(context.Background(), r.ID)
		for _, tc := range tests {
			if strings.Contains(tc.Key, " @") {
				raw++
			}
		}
	}
	eqCall(t, "stored keys with @suite", raw, 0)
}

func latestSnapshot(t *testing.T, s *store.Store) int64 {
	t.Helper()
	snaps, err := s.Snapshots(context.Background())
	if err != nil || len(snaps) == 0 {
		t.Fatalf("snapshots: %v %v", snaps, err)
	}
	return snaps[0].ID
}

// design-monorepo §6.3: an unchanged call is reused; a changed command is
// a new run of the suite (its sha256 is in the run's options); a change to
// a file the stored run named outside the project re-runs it (A2).
func TestUnchangedCallIsReusedAndAChangedCommandIsANewRun(t *testing.T) {
	root := copyFixture(t, "monorepo-go")
	gitRoot(t, root)
	first := callOK(t, root, "--project", "lib", "--suite", "unit", "--", "go", "test", "./...")
	again := callOK(t, root, "--project", "lib", "--suite", "unit", "--", "go", "test", "./...")
	eqCall(t, "unchanged: reused, the same runs", []any{again.doc.Sections.Modules[0].Action, again.doc.Sections.Modules[0].Layers[0].Run},
		[]any{"reused", first.doc.Sections.Modules[0].Layers[0].Run})
	narrowed := callOK(t, root, "--project", "lib", "--suite", "unit", "--", "go", "test", "-run", "TestRound2", "./...")
	eqCall(t, "a changed command: a new run", narrowed.doc.Sections.Modules[0].Action, "ran")
	eqCall(t, "one test now", narrowed.doc.Sections.Modules[0].Tests.Pass, 1)
	if narrowed.doc.Sections.Modules[0].Layers[0].Run == first.doc.Sections.Modules[0].Layers[0].Run {
		t.Fatal("the changed command reused the run")
	}
	s := openStore(t, root)
	runs, _ := s.Runs(context.Background(), latestSnapshot(t, s))
	var opts []string
	for _, r := range runs {
		if r.Key.Layer == store.Results {
			opts = append(opts, r.Key.Options)
		}
	}
	if len(opts) != 1 || !strings.Contains(opts[0], `"suite":"unit"`) || !strings.Contains(opts[0], `"command":"`) ||
		strings.Contains(opts[0], "TestRound2") {
		t.Fatalf("the snapshot holds the suite once, its options name the suite and the command's sha256 only: %q", opts)
	}
	back := callOK(t, root, "--project", "lib", "--suite", "unit", "--", "go", "test", "./...")
	eqCall(t, "the first command again: the suite's run in the snapshot was replaced (and collected), so it runs", back.doc.Sections.Modules[0].Action, "ran")
}

// A2 (design-monorepo §6.3): the input hash folds the repo files a run
// named outside its project, so a change to one re-runs the suite. An
// opaque command whose coverage names core's file stands in for P3's
// repo-wide coverage.
func TestADependentSuiteReRunsWhenAFileItCoveredChanged(t *testing.T) {
	root := discoverTempRoot(t)
	testutil.WriteFile(t, filepath.Join(root, "core", "index.js"), "export const clamp = (n) => n\n")
	testutil.WriteFile(t, filepath.Join(root, "web", "price.js"), "export const price = (n) => n\n")
	testutil.WriteFile(t, filepath.Join(root, "other", "note.js"), "export const x = 1\n")
	gitRoot(t, root)
	script := `printf '<testsuite><testcase classname="t" name="prices" file="price.test.js"/></testsuite>' > "$CODEREFINERY_RESULTS"
printf 'SF:%s\nDA:1,1\nend_of_record\nSF:%s\nDA:1,1\nend_of_record\n' "$PWD/price.js" "$PWD/../core/index.js" > "$CODEREFINERY_COVERAGE_DIR/lcov.info"`
	call := []string{"--project", "web", "--suite", "unit", "--", "sh", "-c", script}
	first := callOK(t, root, call...)
	eqCall(t, "first", first.doc.Sections.Modules[0].Action, "ran")
	testutil.WriteFile(t, filepath.Join(root, "other", "note.js"), "export const x = 2\n")
	eqCall(t, "a file the run never named changed: reused", callOK(t, root, call...).doc.Sections.Modules[0].Action, "reused")
	testutil.WriteFile(t, filepath.Join(root, "core", "index.js"), "export const clamp = (n) => Math.max(0, n)\n")
	eqCall(t, "core/index.js, which web's coverage named, changed: re-run", callOK(t, root, call...).doc.Sections.Modules[0].Action, "ran")
}

func discoverTempRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// design-monorepo §5.5: a mutant runs the call's own wrapped command,
// narrowed. Round2's `* -> /` mutant (line 16) is killed by the whole suite
// (TestRound2KeepsTwoDecimals) and survives the clamp suite, whose command
// runs TestClamp* only: its workers ran that command, not a default one.
func TestMutantsRunTheCallsWrappedCommand(t *testing.T) {
	root := copyFixture(t, "monorepo-go")
	gitRoot(t, root)
	outcomes := func(m measured) map[string]string {
		t.Helper()
		if m.code != 0 && m.code != 3 {
			t.Fatalf("exit %d\n%s", m.code, m.stderr)
		}
		out := map[string]string{}
		for _, mu := range exportMutants(t, root) {
			if mu.File == "lib/lib.go" {
				out[mu.Original+"->"+mu.Replacement+"@"+strconv.Itoa(mu.Line)] = mu.Outcome
			}
		}
		return out
	}
	whole := outcomes(measureRun(t, root, "--project", "lib", "--suite", "unit", "--mutants=all", "--include-uncovered",
		"--min-timeout", "120", "--", "go", "test", "./..."))
	clamp := outcomes(measureRun(t, root, "--project", "lib", "--suite", "clamp", "--mutants=all", "--include-uncovered",
		"--min-timeout", "120", "--", "go", "test", "-run", "TestClamp", "./..."))
	eqCall(t, "Round2's mutant: killed by the whole suite, alive under the clamp suite's own command",
		[]string{whole["*->/@16"], clamp["*->/@16"]}, []string{"killed", "survived"})
	eqCall(t, "the same sites in both", len(clamp), len(whole))
	// the mutants run is the suite's
	s := openStore(t, root)
	runs, _ := s.Runs(context.Background(), latestSnapshot(t, s))
	var suites []string
	for _, r := range runs {
		if r.Key.Layer == store.Mutants {
			suites = append(suites, r.Module.Dir+" "+r.Suite.Name)
		}
	}
	sort.Strings(suites)
	eqCall(t, "a mutants run per suite in the snapshot", suites, []string{"lib clamp", "lib unit"})
}

type exportedMutant struct {
	File        string `json:"file"`
	NS          string `json:"ns"`
	Line        int    `json:"line"`
	Original    string `json:"original"`
	Replacement string `json:"replacement"`
	Outcome     string `json:"outcome"`
}

// exportMutants is the snapshot's mutants rows of the latest call's suite
// (the export lists every mutants run; the last one written wins per site).
func exportMutants(t *testing.T, root string) []exportedMutant {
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
			} `json:"runs"`
			Layers struct {
				Mutants []struct {
					exportedMutant
					Run int64 `json:"run"`
				} `json:"mutants"`
			} `json:"layers"`
		} `json:"sections"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	var last int64
	for _, r := range doc.Sections.Runs {
		if r.Layer == "mutants" && r.ID > last {
			last = r.ID
		}
	}
	var out []exportedMutant
	for _, m := range doc.Sections.Layers.Mutants {
		if m.Run == last {
			out = append(out, m.exportedMutant)
		}
	}
	return out
}

// mutantsAt is the latest mutants run's outcomes at file:line, by
// "original->replacement".
func mutantsAt(t *testing.T, root, file string, line int) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, m := range exportMutants(t, root) {
		if m.File == file && m.Line == line {
			out[m.Original+"->"+m.Replacement] = m.Outcome
		}
	}
	return out
}

// design-monorepo §5.4: an unrecognised command runs as given from the
// project dir, told where to write through its environment; what it writes
// is stored as the suite's runs, language and runner "command".
func TestOpaqueCommandUsesTheEnvContract(t *testing.T) {
	root := discoverTempRoot(t)
	testutil.WriteFile(t, filepath.Join(root, "apps", "web", "price.js"), "export const price = (n) => {\n  return n\n}\n")
	gitRoot(t, root)
	script := `pwd > "$CODEREFINERY_RESULTS.pwd"
env | grep '^CODEREFINERY_' | sort > "$CODEREFINERY_RESULTS.env"
printf '<testsuite><testcase classname="e2e" name="buys" file="e2e/buy.spec.js"/></testsuite>' > "$CODEREFINERY_RESULTS"
printf 'SF:price.js\nDA:1,1\nDA:2,0\nend_of_record\n' > "$CODEREFINERY_COVERAGE_DIR/lcov.info"`
	m := callOK(t, root, "--project", "apps/web", "--suite", "e2e", "--keep-raw", "--", "sh", "-c", script)
	mod := m.doc.Sections.Modules[0]
	eqCall(t, "the call's line", []string{mod.Dir, mod.Suite, mod.Lang, mod.Runner, mod.Action}, []string{"apps/web", "e2e", "command", "command", "ran"})
	eqCall(t, "stored layers", m.layers("apps/web"), []string{"results:ok", "coverage:ok"})
	raw := filepath.Join(root, ".coderefinery", "work", "raw", "command", "apps__web", "e2e")
	eqCall(t, "run from the project dir", strings.TrimSpace(testutil.ReadFile(t, filepath.Join(raw, "results.pwd"))), filepath.Join(root, "apps", "web"))
	eqCall(t, "the env contract", strings.Split(strings.TrimSpace(testutil.ReadFile(t, filepath.Join(raw, "results.env"))), "\n"), []string{
		"CODEREFINERY_COVERAGE_DIR=" + filepath.Join(raw, "coverage"), "CODEREFINERY_RESULTS=" + filepath.Join(raw, "results")})
	doc := exportRuns(t, root)
	eqCall(t, "results, ids from the project dir", doc.testsOf("apps/web", "e2e"), []string{"apps/web/e2e/buy.spec.js::e2e::buys"})
	eqCall(t, "coverage, paths from the project dir", doc.hitOf(t, "apps/web", "e2e", "apps/web/price.js", 1, 2), []bool{true, false})
	// smoke: --per-test on an opaque command is level 0 data, said once
	pt := callOK(t, root, "--project", "apps/web", "--suite", "e2e", "--per-test", "--fresh", "--", "sh", "-c", script)
	if !strings.Contains(pt.stderr, "an opaque command has no per-test footprints: level 0 data only") {
		t.Errorf("per-test note:\n%s", pt.stderr)
	}
}

// --plan (design-monorepo §5.1): the recognised runner, then every wrapped
// step in full; nothing runs, no store is made.
func TestMeasurePlanPrintsTheRunnerAndTheWrappedSteps(t *testing.T) {
	root := copyFixture(t, "monorepo-go")
	code, stdout, stderr := runCapture([]string{"measure", "--root", root, "--plan", "--project", "svc", "--suite", "integration",
		"--kind", "integration", "--", "go", "test", "-tags", "integration", "-run", "TestCheckout", "./..."}, "v0.0.0-test")
	if code != 0 {
		t.Fatalf("exit %d %s", code, stderr)
	}
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	profile := filepath.Join(root, ".coderefinery", "work", "raw", "go", "svc", "integration", "coverage", "coverage.out")
	eqCall(t, "the runner line", strings.HasPrefix(lines[2], "svc integration: go test: would run, inputs "), true)
	eqCall(t, "the wrapped step", lines[3], "  $ go test -tags integration -run TestCheckout ./... -json -count=1 -covermode=count -coverpkg=./...,example.com/mono/lib/... -coverprofile="+profile)
	if _, err := os.Stat(store.DBPath(root)); !os.IsNotExist(err) {
		t.Fatalf("--plan made a store: %v", err)
	}
	m := measureRun(t, root, "--plan", "--project", "web", "--suite", "dom", "--", "pnpm", "exec", "vitest", "run", "--project", "dom")
	eqCall(t, "an unknown dir is a usage error", m.code, 1)
}

// --plan on a JS workspace: the runner behind npx, and the wrapped vitest
// command in the JSON (its coverage provider is read from node_modules).
func TestMeasurePlanPrintsTheWrappedVitestCommand(t *testing.T) {
	js := copyFixture(t, "monorepo-js", "node_modules")
	m := measureRun(t, js, "--plan", "--project", "apps/web", "--suite", "dom", "--", "npx", "vitest", "run", "--project", "dom")
	mod := m.doc.Sections.Modules[0]
	eqCall(t, "JSON: the call", []string{mod.Dir, mod.Suite, mod.Runner, mod.Action}, []string{"apps/web", "dom", "vitest (behind npx)", "would run"})
	if len(mod.Commands) != 1 || !strings.HasPrefix(mod.Commands[0], "CI=true npx vitest run --project dom --reporter=default --reporter=junit --outputFile.junit=") {
		t.Fatalf("JSON: the wrapped command %q", mod.Commands)
	}
}

// design-monorepo §6.1 step 5: a call's head snapshot holds the other
// suites too. With --base, the baseline snapshot's runs of every other
// (project, suite) are carried whatever changed since; without it, a suite
// is carried only while the files its input hash folds are unchanged.
func TestHeadSnapshotCarriesTheOtherSuites(t *testing.T) {
	needTools(t, "go")
	root := copyFixture(t, "monorepo-go")
	gitRoot(t, root)
	testutil.Git(t, root, "branch", "-M", "main")
	callOK(t, root, "--project", "lib", "--suite", "unit", "--", "go", "test", "./...")
	callOK(t, root, "--project", "svc", "--suite", "unit", "--", "go", "test", "./...")
	testutil.Git(t, root, "checkout", "-q", "-b", "feature")
	testutil.WriteFile(t, filepath.Join(root, "lib", "doc.go"), "// Package lib rounds and clamps.\npackage lib\n")
	testutil.Git(t, root, "add", "-A")
	testutil.Git(t, root, "commit", "-qm", "lib: doc")

	plain := callOK(t, root, "--project", "svc", "--suite", "integration", "--", "go", "test", "-tags", "integration", "-run", "TestCheckout", "./...")
	eqCall(t, "no --base: svc/unit carried (svc unchanged), lib/unit not (lib changed)", plain.doc.Sections.Carried, []string{"svc unit"})
	eqCall(t, "the head without --base", snapshotSuites(t, root), []string{
		"svc integration: coverage, results", "svc unit: coverage (carried), results (carried)"})

	based := callOK(t, root, "--project", "svc", "--suite", "integration", "--base", "main", "--fresh", "--", "go", "test", "-tags", "integration",
		"-run", "TestCheckout", "./...")
	eqCall(t, "--base main: the baseline's other suites, lib/unit included", based.doc.Sections.Carried, []string{"lib unit"})
	eqCall(t, "the head with --base", snapshotSuites(t, root), []string{
		"lib unit: coverage (carried), results (carried)", "svc integration: coverage, results", "svc unit: coverage (carried), results (carried)"})
}
