package measure

// The wrapping of cargo test and cargo nextest run (docs/design-monorepo.md
// §5.2): the exact argv and env per level, then the rustWrapped argv run
// natively on fixtures/monorepo-rust and fixtures/rust-footprints, read with
// the loaders measure uses.

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/testresult"
	"github.com/coderefinery-dev/coderefinery/internal/testrun"
)

// invocation is the call of argv at dir under a scratch raw dir.
func rustInvocation(t *testing.T, root, dir string, argv []string) runner.Invocation {
	t.Helper()
	r, ok := runner.Recognise(argv)
	if !ok {
		t.Fatalf("not recognised: %v", argv)
	}
	raw := filepath.Join(root, ".coderefinery", "work", "raw", "suite")
	return runner.Invocation{Runner: r, Argv: argv, Root: root, Dir: dir,
		Results: filepath.Join(raw, "results.xml"), CoverageDir: filepath.Join(raw, "coverage")}
}

func TestWrapRustAppendsWhatTheLevelNeedsAfterTheUsersArguments(t *testing.T) {
	// only the argv is checked, nothing runs: stand-ins satisfy the plan's tool check on a machine without them
	fakeTools(t, map[string]string{"cargo-nextest": "exit 0", "cargo-llvm-cov": "exit 0"})
	root := discover.Resolve(t.TempDir())
	dir := filepath.Join(root, "app")
	tool := func(inv runner.Invocation) string {
		return "coderefinery:" + filepath.Join(inv.CoverageDir, "nextest.toml")
	}
	for _, c := range []struct {
		name  string
		argv  []string
		level runner.Level
		sel   runner.Selection
		// want builds the rustWrapped argv from the invocation (paths are the scratch ones)
		want func(inv runner.Invocation) []string
		env  []string
	}{
		{"nextest results only", []string{"cargo", "nextest", "run", "-p", "app"}, runner.Level{},
			runner.Selection{}, func(inv runner.Invocation) []string {
				return []string{"cargo", "nextest", "run", "-p", "app", "--no-tests=pass", "--tool-config-file", tool(inv), "--profile", "coderefinery"}
			}, nil},
		{"nextest coverage", []string{"cargo", "nextest", "run", "-p", "app", "-E", "binary(price)"}, runner.Level{Coverage: true},
			runner.Selection{}, func(inv runner.Invocation) []string {
				return []string{"cargo", "llvm-cov", "nextest", "-p", "app", "-E", "binary(price)", "--no-tests=pass", "--tool-config-file", tool(inv),
					"--profile", "coderefinery", "--ignore-run-fail", "--no-report"}
			}, nil},
		{"cargo test is run as nextest", []string{"cargo", "test", "-p", "app", "price", "--", "--nocapture"}, runner.Level{},
			runner.Selection{}, func(inv runner.Invocation) []string {
				return []string{"cargo", "nextest", "run", "-p", "app", "price", "--no-tests=pass", "--tool-config-file", tool(inv), "--profile", "coderefinery", "--", "--nocapture"}
			}, nil},
		{"cargo test coverage is cargo llvm-cov nextest", []string{"cargo", "test", "--features", "x"}, runner.Level{Coverage: true},
			runner.Selection{}, func(inv runner.Invocation) []string {
				return []string{"cargo", "llvm-cov", "nextest", "--features", "x", "--no-tests=pass", "--tool-config-file", tool(inv), "--profile", "coderefinery",
					"--ignore-run-fail", "--no-report"}
			}, nil},
		{"selection is an -E filterset", []string{"cargo", "nextest", "run", "-p", "app"}, runner.Level{},
			runner.Selection{Tests: []string{"app/tests/price.rs::price_caps", "app/tests/checkout.rs::total"}}, func(inv runner.Invocation) []string {
				return []string{"cargo", "nextest", "run", "-p", "app", "--no-tests=pass", "--tool-config-file", tool(inv), "--profile", "coderefinery",
					"-E", "test(=price_caps) | test(=total)"}
			}, nil},
		{"selection narrows the user's -E with name filters (several -E are ORed)", []string{"cargo", "nextest", "run", "-E", "binary(price)", "--", "--nocapture"}, runner.Level{},
			runner.Selection{Tests: []string{"tests/price.rs::price_caps"}}, func(inv runner.Invocation) []string {
				return []string{"cargo", "nextest", "run", "-E", "binary(price)", "--no-tests=pass", "--tool-config-file", tool(inv), "--profile", "coderefinery",
					"price_caps", "--", "--nocapture"}
			}, nil},
		{"the user's profile, no-tests and fail-fast are kept", []string{"CI=1", "cargo", "nextest", "run", "--profile", "ci", "--no-tests=fail", "--fail-fast"}, runner.Level{Coverage: true},
			runner.Selection{}, func(inv runner.Invocation) []string {
				return []string{"cargo", "llvm-cov", "nextest", "--profile", "ci", "--no-tests=fail", "--fail-fast", "--tool-config-file", tool(inv),
					"--no-report"}
			}, []string{"CI=1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			inv := rustInvocation(t, root, dir, c.argv)
			p := prepared(t, inv, c.level, c.sel)
			argv, env := p.Steps[0].Argv, p.Steps[0].Env
			if want := c.want(inv); !reflect.DeepEqual(argv, want) {
				t.Errorf("argv\n got %q\nwant %q", argv, want)
			}
			if !reflect.DeepEqual(env, c.env) {
				t.Errorf("env %q, want %q", env, c.env)
			}
			// coverage adds the report step, over every workspace crate the run built
			if c.level.Coverage {
				report := []string{"cargo", "llvm-cov", "report", "--json", "--output-path", filepath.Join(inv.CoverageDir, "llvm-cov.json")}
				if len(p.Steps) != 2 || !reflect.DeepEqual(p.Steps[1].Argv, report) || !p.Steps[1].Optional || !reflect.DeepEqual(p.Steps[1].Env, c.env) {
					t.Errorf("steps %+v, want a second optional step %q", p.Steps, report)
				}
			} else if len(p.Steps) != 1 {
				t.Errorf("a run without coverage is one step: %+v", p.Steps)
			}
			cfg, err := os.ReadFile(filepath.Join(inv.CoverageDir, "nextest.toml"))
			profile := "coderefinery"
			if strings.Contains(c.name, "profile") {
				profile = "ci"
			}
			if want := testrun.NextestJUnitConfig(profile, inv.Results, c.level.Logs); err != nil || string(cfg) != want {
				t.Errorf("tool config %q (%v), want %q", cfg, err, want)
			}
		})
	}
	// smoke: the families hold both runners, and a command no family wraps keeps the env contract
	eq(t, "families", []bool{families["cargo test"] != nil, families["cargo nextest"] != nil}, []bool{true, true})
	r, _ := runner.Recognise([]string{"make", "test"})
	inv := runner.Invocation{Runner: r, Argv: []string{"make", "test"}, Root: root, Dir: dir, Results: filepath.Join(root, "r.xml")}
	if argv, env := wrapStep(t, inv, runner.Level{}, runner.Selection{}); !reflect.DeepEqual(argv, []string{"make", "test"}) || len(env) != 1 || !strings.HasPrefix(env[0], runner.EnvResults+"=") {
		t.Errorf("opaque: %q %q", argv, env)
	}
}

func TestWrapRustNamesTheDoctestLossOfCargoTest(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	for _, c := range []struct {
		argv []string
		note string
	}{
		{[]string{"cargo", "test"}, testrun.DoctestNote},
		{[]string{"cargo", "nextest", "run"}, ""},
	} {
		w, err := testrun.WrapRust(rustInvocation(t, root, root, c.argv), runner.Level{}, runner.Selection{})
		if err != nil || w.Note != c.note {
			t.Errorf("%v: note %q (%v), want %q", c.argv, w.Note, err, c.note)
		}
	}
}

// rustWrapped is a rustWrapped command run natively.
type rustWrapped struct {
	inv    runner.Invocation
	wrap   *testrun.RustWrap
	argv   []string
	env    []string // the steps' extra environment
	failed bool
	out    string
}

// runWrapped copies fixture to a scratch root, wraps argv (run from
// project) and runs the rustWrapped argv with its env.
func runRustWrapped(t *testing.T, fixture, project string, argv []string, level runner.Level, sel runner.Selection) rustWrapped {
	t.Helper()
	requireTools(t, "cargo", "cargo-nextest", "cargo-llvm-cov")
	root := discover.Resolve(t.TempDir())
	copyProject(t, fixturePath(t, fixture), root)
	return runRustWrappedAt(t, root, project, argv, level, sel)
}

// runRustWrappedAt is runRustWrapped on a copy already at root: suites run
// one after the other share its target dir, as measure calls do.
func runRustWrappedAt(t *testing.T, root, project string, argv []string, level runner.Level, sel runner.Selection) rustWrapped {
	t.Helper()
	inv := rustInvocation(t, root, filepath.Join(root, project), argv)
	argv, env := wrapStep(t, inv, level, sel)
	w := rustWrapped{inv: inv, argv: argv, env: env}
	var err error
	if w.wrap, err = testrun.WrapRust(inv, level, sel); err != nil { // the handle for what comes after the run
		t.Fatal(err)
	}
	if !reflect.DeepEqual(w.wrap.Argv, argv) {
		t.Fatalf("the family plan and WrapRust differ: %q %q", argv, w.wrap.Argv)
	}
	if err := w.wrap.Prepare(); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	steps := []Step{{Argv: argv, Env: env}}
	if w.wrap.ReportArgv != nil {
		steps = append(steps, Step{Argv: w.wrap.ReportArgv, Env: env})
	}
	for _, st := range steps {
		cmd := exec.Command(st.Argv[0], st.Argv[1:]...)
		cmd.Dir = inv.Dir
		cmd.Env = append(os.Environ(), st.Env...)
		cmd.Stdout, cmd.Stderr = &log, &log
		w.failed = w.failed || cmd.Run() != nil
	}
	w.out = log.String()
	return w
}

// results are the run's cases by id, ids rebased on the project as measure stores them.
func (w rustWrapped) results(t *testing.T, project string) *testresult.Run {
	t.Helper()
	run, err := testresult.Load(w.inv.Results, w.inv.Dir, "nextest")
	if err != nil {
		t.Fatalf("results: %v\n%s", err, w.out)
	}
	run.Rebase(project)
	return run
}

// missing is the lines of file the run left unexecuted, read the way the Rust plan reads coverage.
func (w rustWrapped) missing(t *testing.T, file string) []int {
	t.Helper()
	files, ran, err := footprint.RustCoverage(w.inv.Root, w.inv.Dir, w.wrap.Report)
	if err != nil {
		t.Fatalf("coverage: %v\n%s", err, w.out)
	}
	f := files[file]
	if f == nil {
		t.Fatalf("no coverage of %s: %v", file, w.fileNames(files))
	}
	hit := map[int]bool{}
	if c := ran[file]; c != nil {
		for _, l := range c.Lines {
			hit[l] = true
		}
	}
	var miss []int
	for _, l := range f.Lines {
		if !hit[l] {
			miss = append(miss, l)
		}
	}
	sort.Ints(miss)
	return miss
}

func (rustWrapped) fileNames(files map[string]*footprint.File) []string {
	var out []string
	for k := range files {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func rustIDs(r *testresult.Run) []string {
	out := caseIDs(r)
	sort.Strings(out)
	return out
}

func TestWrapRustRunsEachSuiteOfTheMonorepoFixtureNatively(t *testing.T) {
	core := []string{"core_lib/tests/core.rs::clamp_keeps_a_value_inside_the_range", "core_lib/tests/core.rs::clamp_lifts_a_value_below_the_range", "core_lib/tests/core.rs::round2_keeps_two_decimals"}
	price := []string{"app/tests/price.rs::price_applies_a_discount", "app/tests/price.rs::price_caps_the_discount_at_50_percent", "app/tests/price.rs::price_in_cents_converts_the_price"}
	for _, c := range []struct {
		name, project string
		argv          []string
		level         runner.Level
		sel           runner.Selection
		cases         []string
		missing       map[string][]int // file -> lines the suite leaves unexecuted; nil: no coverage asked
	}{
		// README facts: core_lib/unit takes clamp's low arm and middle, never to_cents (15-17) or percent_of (19-24)
		{"core_lib/unit", "core_lib", []string{"cargo", "nextest", "run", "-p", "core_lib"}, runner.Level{Coverage: true}, runner.Selection{},
			core, map[string][]int{"core_lib/src/lib.rs": {6, 15, 16, 17, 19, 20, 21, 22, 23, 24}}},
		// app/unit: price and price_in_cents run, checkout_total (12-14) only app/integration reaches;
		// app/integration runs price (3-6) through checkout_total but never price_in_cents (8-10)
		{"app/unit", "app", []string{"cargo", "nextest", "run", "-p", "app", "-E", "binary(price)"}, runner.Level{Coverage: true}, runner.Selection{},
			price, map[string][]int{"app/src/lib.rs": {12, 13, 14}, "core_lib/src/lib.rs": {3, 19, 20, 21, 22, 23, 24}}},
		{"app/integration", "app", []string{"cargo", "nextest", "run", "-p", "app", "-E", "binary(checkout)"}, runner.Level{Coverage: true}, runner.Selection{},
			[]string{"app/tests/checkout.rs::checkout_adds_the_lines"},
			map[string][]int{"app/src/lib.rs": {8, 9, 10}, "core_lib/src/lib.rs": {3, 6, 15, 16, 17, 19, 20, 21, 22, 23, 24}}},
		// cargo test is the same suite, run as nextest
		{"core_lib/unit as cargo test", "core_lib", []string{"cargo", "test", "-p", "core_lib"}, runner.Level{Coverage: true}, runner.Selection{},
			core, map[string][]int{"core_lib/src/lib.rs": {6, 15, 16, 17, 19, 20, 21, 22, 23, 24}}},
		// results only: no coverage asked, no report
		{"results only", "core_lib", []string{"cargo", "nextest", "run", "-p", "core_lib"}, runner.Level{}, runner.Selection{}, core, nil},
		// a selection narrows the user's -E to the covering tests
		{"selection inside the user's -E", "app", []string{"cargo", "nextest", "run", "-p", "app", "-E", "binary(price)"}, runner.Level{}, runner.Selection{Tests: []string{"tests/price.rs::price_in_cents_converts_the_price"}},
			[]string{"app/tests/price.rs::price_in_cents_converts_the_price"}, nil},
		{"selection by -E", "core_lib", []string{"cargo", "nextest", "run", "-p", "core_lib"}, runner.Level{}, runner.Selection{Tests: []string{"tests/core.rs::round2_keeps_two_decimals"}},
			[]string{"core_lib/tests/core.rs::round2_keeps_two_decimals"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := runRustWrapped(t, "monorepo-rust", c.project, c.argv, c.level, c.sel)
			if w.failed {
				t.Fatalf("the rustWrapped command failed:\n%s", w.out)
			}
			run := w.results(t, c.project)
			if got := rustIDs(run); !reflect.DeepEqual(got, c.cases) {
				t.Errorf("cases\n got %q\nwant %q\n%s", got, c.cases, w.out)
			}
			if f := run.Failing(); len(f) != 0 {
				t.Errorf("failing %q", f)
			}
			if c.missing == nil {
				if w.wrap.Report != "" || discover.Exists(filepath.Join(w.inv.CoverageDir, "llvm-cov.json")) {
					t.Errorf("results only left a coverage report: %q", w.wrap.Report)
				}
				return
			}
			for file, want := range c.missing {
				if got := w.missing(t, file); !reflect.DeepEqual(got, want) {
					t.Errorf("%s unexecuted lines %v, want %v", file, got, want)
				}
			}
		})
	}
}

func TestWrapRustPerTestFootprintsOfTheMonorepoFixture(t *testing.T) {
	w := runRustWrapped(t, "monorepo-rust", "app", []string{"cargo", "nextest", "run", "-p", "app", "-E", "binary(price)"},
		runner.Level{Coverage: true, PerTest: true}, runner.Selection{})
	if w.failed {
		t.Fatalf("the rustWrapped command failed:\n%s", w.out)
	}
	if got := w.argv[:3]; !reflect.DeepEqual(got, []string{"cargo", "nextest", "run"}) {
		t.Errorf("per-test runs nextest under the collector's env, not llvm-cov: %q", w.argv)
	}
	if err := w.wrap.Aggregate(); err != nil {
		t.Fatalf("aggregate: %v\n%s", err, w.out)
	}
	if got := rustIDs(w.results(t, "app")); len(got) != 3 {
		t.Errorf("cases %q", got)
	}
	doc, err := w.wrap.Footprints(w.inv.Root)
	if err != nil {
		t.Fatalf("footprints: %v\n%s", err, w.out)
	}
	targets := map[string][]footprint.Target{}
	for id, test := range doc.Tests {
		targets[id] = test.Targets
		// each test ran in its own process, through this test binary as `coderefinery __peak` (TestMain)
		if test.Peak < 256<<10 || test.Peak > 1<<30 {
			t.Errorf("%s: peak %d, want its test process's resident peak", id, test.Peak)
		}
	}
	want := map[string][]footprint.Target{
		"app/tests/price.rs::price_applies_a_discount":              {{File: "app/src/lib.rs", Line: 3, Name: "price"}},
		"app/tests/price.rs::price_caps_the_discount_at_50_percent": {{File: "app/src/lib.rs", Line: 3, Name: "price"}},
		"app/tests/price.rs::price_in_cents_converts_the_price":     {{File: "app/src/lib.rs", Line: 8, Name: "price_in_cents"}},
	}
	if !reflect.DeepEqual(targets, want) {
		t.Errorf("targets %v, want %v", targets, want)
	}
	if got := w.missing(t, "app/src/lib.rs"); !reflect.DeepEqual(got, []int{12, 13, 14}) {
		t.Errorf("the merged per-test profiles leave checkout_total (12-14) unexecuted, got %v", got)
	}
	if cov := doc.Tests["app/tests/price.rs::price_in_cents_converts_the_price"].Covered["app/src/lib.rs"]; cov == nil || !containsInt(cov.Lines, 9) || containsInt(cov.Lines, 13) {
		t.Errorf("the test covers price_in_cents's body: %+v", cov)
	}
	// repo-wide coverage: core_lib's high arm (6) and to_cents (15-17) run through app's tests
	if got := w.missing(t, "core_lib/src/lib.rs"); !reflect.DeepEqual(got, []int{3, 19, 20, 21, 22, 23, 24}) {
		t.Errorf("core_lib's lines the per-test profiles of app leave unexecuted: %v", got)
	}
	if cov := doc.Tests["app/tests/price.rs::price_in_cents_converts_the_price"].Covered["core_lib/src/lib.rs"]; cov == nil || !containsInt(cov.Lines, 16) || containsInt(cov.Lines, 20) {
		t.Errorf("the test covers to_cents in core_lib: %+v", cov)
	}
}

// fixtures/rust-spawn: greet's integration test greets_by_name runs the
// built binary (CARGO_BIN_EXE_greet), which calls the lib's initial;
// initial_of_an_empty_name calls initial in its own process.
func TestWrapRustPerTestFootprintsCreditAChildProcessToTheTestThatSpawnedIt(t *testing.T) {
	w := runRustWrapped(t, "rust-spawn", "greet", []string{"cargo", "nextest", "run", "-p", "greet"},
		runner.Level{Coverage: true, PerTest: true}, runner.Selection{})
	if w.failed {
		t.Fatalf("the rustWrapped command failed:\n%s", w.out)
	}
	if err := w.wrap.Aggregate(); err != nil {
		t.Fatalf("aggregate: %v\n%s", err, w.out)
	}
	if got := w.missing(t, "greet/src/main.rs"); !reflect.DeepEqual(got, []int{3}) {
		t.Errorf("the merged report maps the binary's main.rs, its child-run lines executed: unexecuted %v, want [3] (the too-long arm)", got)
	}
	doc, err := w.wrap.Footprints(w.inv.Root)
	if err != nil {
		t.Fatalf("footprints: %v\n%s", err, w.out)
	}
	lines := map[string]map[string][]int{}
	for id, test := range doc.Tests {
		lines[id] = map[string][]int{}
		for file, c := range test.Covered {
			lines[id][file] = c.Lines
		}
	}
	want := map[string]map[string][]int{
		"greet/tests/cli.rs::greets_by_name": {
			"greet/src/main.rs": {1, 2, 4, 5, 6, 8, 9, 10, 11},
			"greet/src/lib.rs":  {1, 2, 3},
		},
		"greet/tests/cli.rs::initial_of_an_empty_name": {
			"greet/src/lib.rs": {1, 2, 3},
		},
	}
	if !reflect.DeepEqual(lines, want) {
		t.Errorf("covered lines per test %v, want %v", lines, want)
	}
	// smoke: the spawning test covers the binary's main, the other test does not
	if !containsInt(lines["greet/tests/cli.rs::greets_by_name"]["greet/src/main.rs"], 9) {
		t.Errorf("greets_by_name misses main's body (line 9)")
	}
	if _, ok := lines["greet/tests/cli.rs::initial_of_an_empty_name"]["greet/src/main.rs"]; ok {
		t.Errorf("a test that spawns nothing is credited with the binary's lines")
	}
}

func TestWrapRustFailingTestsKeepTheirCoverageReport(t *testing.T) {
	requireTools(t, "cargo", "cargo-nextest", "cargo-llvm-cov")
	root := discover.Resolve(t.TempDir())
	copyProject(t, fixturePath(t, "monorepo-rust"), root)
	test := filepath.Join(root, "core_lib", "tests", "core.rs")
	src, err := os.ReadFile(test)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(test, []byte(strings.Replace(string(src), "round2(2.345678)", "round2(9.0)", 1)), 0o666); err != nil {
		t.Fatal(err)
	}
	inv := rustInvocation(t, root, filepath.Join(root, "core_lib"), []string{"cargo", "nextest", "run", "-p", "core_lib"})
	p := prepared(t, inv, runner.Level{Coverage: true}, runner.Selection{})
	var out []byte
	for _, st := range p.Steps {
		cmd := exec.Command(st.Argv[0], st.Argv[1:]...)
		cmd.Dir = inv.Dir
		cmd.Env = append(os.Environ(), st.Env...)
		o, _ := cmd.CombinedOutput()
		out = append(out, o...)
	}
	run, err := testresult.Load(inv.Results, inv.Dir, "nextest")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := run.Failing(); !reflect.DeepEqual(got, []string{"tests/core.rs::round2_keeps_two_decimals"}) {
		t.Errorf("failing %q\n%s", got, out)
	}
	if !discover.Exists(filepath.Join(inv.CoverageDir, "llvm-cov.json")) {
		t.Errorf("a failing test lost the coverage report\n%s", out)
	}
}

func TestWrapRustCargoTestOnTheFootprintsFixture(t *testing.T) {
	w := runRustWrapped(t, "rust-footprints", ".", []string{"cargo", "test"}, runner.Level{Coverage: true}, runner.Selection{})
	if w.failed {
		t.Fatalf("the rustWrapped command failed:\n%s", w.out)
	}
	run := w.results(t, ".")
	if len(caseIDs(run)) != 8 || len(run.Failing()) != 0 {
		t.Errorf("cases %q failing %q\n%s", caseIDs(run), run.Failing(), w.out)
	}
	if got := w.missing(t, "src/pricing.rs"); len(got) != 0 {
		t.Errorf("the unit tests of pricing.rs leave %v unexecuted", got)
	}
	if w.wrap.Note != testrun.DoctestNote {
		t.Errorf("note %q", w.wrap.Note)
	}
}
