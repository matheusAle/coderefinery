package e2e

// End to end: the store-backed mutants engine (internal/mutate Measure, the
// engine of `measure --mutants`) on the footprints fixtures, per language.
// a `measure --per-test` call stores level 0/1 (results, coverage,
// footprints);
// the engine then runs once narrowed to covering tests and once with the
// full suite, and both must store the same outcomes and killers.

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/mutate"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// TestMain lets this test binary stand in for coderefinery when the
// footprint wrappers call it back (`<exe> __go-exec ...`, `<exe> __peak
// ...`), as cmd/coderefinery's tests do.
func TestMain(m *testing.M) {
	if code, ok := footprint.Hidden(os.Args[1:], os.Stdout, os.Stderr); ok {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

// copyFixture copies fixtures/<name> to a temp dir; top-level entries named
// in linked (node_modules) are symlinked; .metrics, caches and target skipped.
func copyFixture(t *testing.T, name string, linked ...string) string {
	t.Helper()
	src, err := filepath.Abs(filepath.Join("..", "..", "..", "fixtures", name))
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(discover.Resolve(t.TempDir()), name)
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		for _, l := range linked {
			if rel == l {
				if err := os.Symlink(p, target); err != nil {
					return err
				}
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case d.IsDir():
			if d.Name() == ".metrics" || d.Name() == "__pycache__" || d.Name() == ".pytest_cache" || d.Name() == "target" {
				return filepath.SkipDir
			}
			return os.MkdirAll(target, 0o777)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode().Perm())
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

// pinAsdfNode: outside the repo asdf's node shim has no .tool-versions.
func pinAsdfNode(t *testing.T) {
	probe := exec.Command("node", "--version")
	probe.Dir = t.TempDir()
	if probe.Run() == nil || os.Getenv("ASDF_NODEJS_VERSION") != "" {
		return
	}
	shim, err := exec.LookPath("node")
	if err != nil {
		return
	}
	versions, _ := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(shim)), "installs", "nodejs", "*"))
	sort.Strings(versions)
	if len(versions) > 0 {
		t.Setenv("ASDF_NODEJS_VERSION", filepath.Base(versions[len(versions)-1]))
	}
}

func mavenAvailable(t *testing.T) bool {
	for _, argv := range [][]string{{"mvn", "-v"}, {"javac", "-version"}} {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir = t.TempDir()
		if cmd.Run() != nil {
			return false
		}
	}
	return true
}

func rustToolchainMissing() string {
	for _, tool := range []string{"cargo", "cargo-nextest", "cargo-llvm-cov"} {
		if _, err := exec.LookPath(tool); err != nil {
			return tool
		}
	}
	if _, _, err := footprint.FindRustTools("."); err != nil {
		return "llvm-tools-preview (" + err.Error() + ")"
	}
	return ""
}

func needPython(t *testing.T, root string) {
	t.Helper()
	if err := exec.Command(filepath.Join(root, ".venv", "bin", "python"), "-c", "import pytest, coverage, pytest_cov").Run(); err != nil {
		t.Skipf("the fixture venv lacks pytest/coverage/pytest-cov (run fixtures/setup-tests.sh): %v", err)
	}
}

type mutantsFixture struct {
	s   *store.Store
	req mutate.Request
}

// fixtureCalls is the measure call of each footprints fixture: the
// command its tests run (harness/suites.txt), the suite test.
var fixtureCalls = map[string][]string{
	"python-footprints": {".venv/bin/python", "-m", "pytest"}, "go-footprints": {"go", "test", "./..."},
	"ts-footprints": {"npx", "vitest", "run"}, "js-footprints": {"npx", "jest"},
	"rust-footprints": {"cargo", "nextest", "run", "--workspace"}, "java-footprints": {"mvn", "-q", "test"},
}

// storeLayers runs the fixture's call at --per-test on root (results,
// coverage and footprints of the suite, stored as measure stores them;
// passed tests must pass) and returns the mutants request measure would
// give the engine: the call's own command, narrowed per mutant.
func storeLayers(t *testing.T, root string, passed int) mutantsFixture {
	t.Helper()
	return storeCall(t, root, &measure.Call{Project: ".", Suite: "test", Command: fixtureCalls[filepath.Base(root)]}, passed)
}

// storeCall is storeLayers for any call (a project and suite of a
// monorepo), under mutants.scope covered: the engines are compared on every
// site the suite covers, other projects' included (a dependent's call
// mutating an internal package, design-monorepo §13.12).
func storeCall(t *testing.T, root string, call *measure.Call, passed int) mutantsFixture {
	t.Helper()
	ctx := context.Background()
	root = discover.Resolve(root)
	var errb strings.Builder
	var got *measure.MutantsRequest
	capture := func(_ context.Context, _ *store.Store, r measure.MutantsRequest) (measure.MutantsResult, error) {
		got = &r
		return measure.MutantsResult{Status: store.RunOK}, nil
	}
	rep, err := measure.Run(ctx, measure.Options{Root: root, Config: config.Default(), Call: call, PerTest: true, Repeat: 1,
		MutantsScope: config.ScopeCovered, Mutants: measure.MutantsAll, Mutator: capture, TimeoutFactor: 10, MinTimeout: 2, Tool: "e2e", Stderr: &errb})
	if err != nil || rep.Exit != 0 || len(rep.Modules) != 1 || rep.Modules[0].Tests.Pass != passed || got == nil {
		t.Fatalf("measure --per-test: %v, want %d passed:\n%s", err, passed, errb.String())
	}
	s, err := store.Open(ctx, root, store.Options{Tool: "e2e"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	r := *got
	req := mutate.Request{Root: root, Snapshot: r.Snapshot, Lang: r.Module.Lang, ModuleDir: r.ModuleDir,
		Key:  store.RunKey{Module: r.Module.ID, Suite: r.Suite, Layer: store.Mutants, InputHash: r.InputHash, Producer: mutate.Producer},
		Mode: mutate.ModeAll, MinTimeout: 300, MaxWorkers: 4, Stderr: &strings.Builder{},
		Results: r.Results, Coverage: r.Coverage, Footprints: r.Footprints,
		Command: &mutate.TestCommand{Tool: r.Command.Tool, Command: r.Command.Command, GoJSON: r.Command.GoJSON,
			ReportFile: r.Command.ReportFile, ReportDir: r.Command.ReportDir, Selects: r.Command.Selects,
			Call: r.Command.Call}}
	if req.Results == 0 || req.Coverage == 0 || req.Footprints == 0 {
		t.Fatalf("layers %+v", rep.Modules[0].Layers)
	}
	for _, f := range r.Files {
		req.Files = append(req.Files, mutate.File{Path: f.Path, Blob: f.Blob})
	}
	return mutantsFixture{s: s, req: req}
}

// measureBoth runs the engine narrowed (footprints) and with the full
// suite (no footprints), as two runs of different options.
func (f mutantsFixture) measureBoth(t *testing.T) (narrowed, full mutate.Report) {
	t.Helper()
	ctx := context.Background()
	req := f.req
	req.Key.Options = `{"narrow":true}`
	narrowed, err := mutate.Measure(ctx, f.s, req)
	if err != nil {
		t.Fatal(err)
	}
	req.Key.Options, req.Footprints = `{"narrow":false}`, 0
	full, err = mutate.Measure(ctx, f.s, req)
	if err != nil {
		t.Fatal(err)
	}
	return narrowed, full
}

// verdicts is "<path>:<line> <original> -> <replacement>" -> "<outcome>[ sentinel][ killers]".
func verdicts(rep mutate.Report) map[string]string {
	out := map[string]string{}
	for _, m := range rep.Mutants {
		k := fmt.Sprintf("%s:%d %s -> %s @%d", m.Path, m.Line, m.Original, m.Replacement, m.StartByte)
		v := string(m.Outcome)
		if m.Sentinel != "" {
			v += " " + m.Sentinel
		}
		if len(m.KilledBy) > 0 {
			v += " " + strings.Join(m.KilledBy, ",")
		}
		out[k] = v
	}
	return out
}

func narrowedCount(rep mutate.Report) int {
	n := 0
	for _, m := range rep.Mutants {
		if m.Narrowed {
			n++
		}
	}
	return n
}

// expectEquivalent: same verdicts narrowed and full, some kills narrowed,
// every named verdict as given, and nothing left in the project.
func expectEquivalent(t *testing.T, root string, narrowed, full mutate.Report, named map[string]string) {
	t.Helper()
	nv, fv := verdicts(narrowed), verdicts(full)
	if !reflect.DeepEqual(nv, fv) {
		for k := range fv {
			if nv[k] != fv[k] {
				t.Errorf("%s: narrowed %q full %q", k, nv[k], fv[k])
			}
		}
		t.Fatalf("narrowed and full verdicts differ (%d vs %d sites)", len(nv), len(fv))
	}
	if narrowed.Killed == 0 || narrowed.Survived == 0 || narrowedCount(narrowed) == 0 || narrowedCount(full) != 0 {
		t.Fatalf("killed %d survived %d narrowed %d (full %d)", narrowed.Killed, narrowed.Survived, narrowedCount(narrowed), narrowedCount(full))
	}
	if os.Getenv("CR_DUMP_VERDICTS") != "" {
		for k, v := range nv {
			t.Logf("%s => %s", k, v)
		}
	}
	for k, want := range named {
		if nv[k] != want {
			t.Errorf("%s: got %q want %q", k, nv[k], want)
		}
	}
	if narrowed.Status != store.RunOK || len(narrowed.Unstable) != 0 {
		t.Errorf("status %s unstable %v note %q", narrowed.Status, narrowed.Unstable, narrowed.Note)
	}
	if _, err := os.Stat(filepath.Join(root, ".coderefinery", "work", "workers")); !os.IsNotExist(err) {
		t.Error("workers are removed")
	}
}

func TestMutantsEngineNarrowsLikeTheFullSuiteOnPython(t *testing.T) {
	if testing.Short() {
		t.Skip("runs pytest and mutants")
	}
	t.Parallel()
	root := copyFixture(t, "python-footprints")
	needPython(t, root)
	narrowed, full := storeLayers(t, root, 8).measureBoth(t)
	expectEquivalent(t, root, narrowed, full, map[string]string{
		"src/shop/pricing.py:16 >= -> > @405": "killed tests/test_quote.py::test_shipping_is_free_from_100",
		"src/shop/pricing.py:12 * -> / @315":  "killed tests/test_quote.py::test_vip_quote_total,tests/unit/test_pricing.py::test_vip_customers_get_their_rate",
		"src/shop/quote.py:12 + -> - @302":    "survived",
	})
}

func TestMutantsEngineNarrowsLikeTheFullSuiteOnGo(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test and mutants")
	}
	t.Parallel()
	root := copyFixture(t, "go-footprints")
	narrowed, full := storeLayers(t, root, 8).measureBoth(t)
	// the call's command (go test ./...) runs every package: quote's tests kill pricing's mutants too
	expectEquivalent(t, root, narrowed, full, map[string]string{
		"pricing/pricing.go:29 0 -> 1 @672": "killed example.com/shop/pricing::TestBigOrdersShipFree," +
			"example.com/shop/quote::TestShippingIsFreeFrom100,example.com/shop/quote::TestVIPQuoteTotal",
		"pricing/pricing.go:28 >= -> > @654":   "killed example.com/shop/quote::TestShippingIsFreeFrom100",
		"quote/quote.go:21 false -> true @577": "uncovered",
	})
}

// The schemata engine (mutants.engine "schemata",
// docs/design-mutants-engine.md) stores what the mirrors store: every
// site's outcome, sentinel, killers and narrowing, from one build of the
// test binaries and no mirror; a mutant's full-suite runs leave out the
// binaries that do not link its package; nothing is left in the project
// or the temp dir. On go-footprints and on each monorepo-go call (lib's
// mutants run by svc's tests across the go.work modules too).
func TestSchemataEngineJudgesLikeTheMirrorsOnGo(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test and mutants twice per call")
	}
	for _, c := range []struct {
		name, fixture string
		call          *measure.Call
		passed        int
		named         map[string]string // site -> verdict, under both engines
		switched      int
		narrowed      int // mutants run narrowed under both engines (0: some)
		// skips: "none" (one binary: nothing to leave out), "some" (a
		// survivor's full suite leaves a binary out), "any" (whether a
		// mutant runs narrowed or full is the run's choice)
		skips string
	}{
		{name: "go-footprints", fixture: "go-footprints", call: &measure.Call{Project: ".", Suite: "test", Command: fixtureCalls["go-footprints"]},
			passed: 8, switched: 12, skips: "some", named: map[string]string{
				"pricing/pricing.go:28 >= -> > @654":   "killed example.com/shop/quote::TestShippingIsFreeFrom100",
				"quote/quote.go:31 + -> - @791":        "survived",
				"quote/quote.go:21 false -> true @577": "uncovered",
			}},
		{name: "monorepo-go lib unit", fixture: "monorepo-go", call: &measure.Call{Project: "lib", Suite: "unit", Command: []string{"go", "test", "./..."}},
			passed: 3, switched: 3, skips: "none", named: map[string]string{"lib/lib.go:20 * -> / @260": "uncovered", "lib/lib.go:6 < -> <= @74": "survived"}},
		{name: "monorepo-go svc unit", fixture: "monorepo-go", call: &measure.Call{Project: "svc", Suite: "unit", Command: []string{"go", "test", "./..."}},
			passed: 3, switched: 9, skips: "none", named: map[string]string{"lib/lib.go:20 * -> / @260": "killed example.com/mono/svc::TestPriceInCentsConvertsThePrice"}},
		{name: "monorepo-go svc integration", fixture: "monorepo-go", call: &measure.Call{Project: "svc", Suite: "integration", Kind: store.KindIntegration,
			Command: []string{"go", "test", "-tags", "integration", "-run", "TestCheckout", "./..."}}, passed: 1, switched: 8, skips: "none",
			named: map[string]string{"lib/lib.go:16 * -> / @190": "killed example.com/mono/svc::TestCheckoutAddsTheLines"}},
		{name: "monorepo-go lib with svc's tests", fixture: "monorepo-go", call: &measure.Call{Project: "lib", Suite: "deps",
			Command: []string{"go", "test", "./...", "../svc/..."}}, passed: 6, switched: 9, skips: "any",
			// every kill narrowed: svc's tests have footprints in lib's call too (their .prof is not lib's)
			narrowed: 7,
			named:    map[string]string{"lib/lib.go:20 * -> / @260": "killed example.com/mono/svc::TestPriceInCentsConvertsThePrice"}},
	} {
		t.Run(c.name, func(t *testing.T) { // one at a time: each owns TMPDIR
			root := copyFixture(t, c.fixture)
			f := storeCall(t, root, c.call, c.passed)
			ctx := context.Background()
			req := f.req
			req.Key.Options = `{"engine":"mirrors"}`
			mirrors, err := mutate.Measure(ctx, f.s, req)
			if err != nil {
				t.Fatal(err)
			}
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			req.Engine, req.Key.Options = mutate.EngineSchemata, `{"engine":"schemata"}`
			schemata, err := mutate.Measure(ctx, f.s, req)
			if err != nil {
				t.Fatal(err)
			}
			mv, sv := verdicts(mirrors), verdicts(schemata)
			if os.Getenv("CR_DUMP_VERDICTS") != "" {
				for k, v := range sv {
					t.Logf("%s => %s", k, v)
				}
				t.Logf("note %s", schemata.Note)
			}
			if !reflect.DeepEqual(mv, sv) {
				for k := range mv {
					if mv[k] != sv[k] {
						t.Errorf("%s: mirrors %q schemata %q", k, mv[k], sv[k])
					}
				}
				t.Fatalf("the engines judge differently (%d vs %d sites)", len(mv), len(sv))
			}
			if len(sv) == 0 || schemata.Killed == 0 || schemata.Killed != mirrors.Killed || schemata.Survived != mirrors.Survived {
				t.Fatalf("killed %d/%d survived %d/%d of %d sites", schemata.Killed, mirrors.Killed, schemata.Survived, mirrors.Survived, len(sv))
			}
			for k, want := range c.named {
				if sv[k] != want {
					t.Errorf("%s: got %q want %q", k, sv[k], want)
				}
			}
			if narrowedCount(schemata) != narrowedCount(mirrors) || narrowedCount(schemata) == 0 || c.narrowed != 0 && narrowedCount(schemata) != c.narrowed {
				t.Errorf("narrowed: schemata %d mirrors %d, want %d (0: some)", narrowedCount(schemata), narrowedCount(mirrors), c.narrowed)
			}
			engine := fmt.Sprintf("schemata: %d site(s) switched, 0 by fallback; 1 build(s) of test binaries, 0 fallback run(s), ", c.switched)
			if !strings.Contains(schemata.Note, engine) || schemata.Status != store.RunOK || strings.Contains(mirrors.Note, "schemata") {
				t.Errorf("status %s note %q, want %q", schemata.Status, schemata.Note, engine)
			}
			m := regexp.MustCompile(`, (\d+) binary run\(s\) skipped`).FindStringSubmatch(schemata.Note)
			if m == nil || c.skips == "none" && m[1] != "0" || c.skips == "some" && m[1] == "0" {
				t.Errorf("skips %s, note %q", c.skips, schemata.Note)
			}
			for _, dir := range []string{filepath.Join(root, ".coderefinery", "work", "mutants"), filepath.Join(root, ".coderefinery", "work", "workers")} {
				if _, err := os.Stat(dir); !os.IsNotExist(err) {
					t.Errorf("%s is left behind", dir)
				}
			}
			if left, _ := os.ReadDir(tmp); len(left) != 0 {
				t.Errorf("the temp dir keeps %d entries, first %s", len(left), left[0].Name())
			}
		})
	}
}

// The schemata engine on cargo nextest calls stores what the mirrors
// store: every site's outcome, sentinel, killers and narrowing, from one
// instrumented build in one target dir and no mirror; nothing is left in
// the project or the temp dir. On rust-footprints and on each
// monorepo-rust README call (app's unit suite kills core_lib's to_cents
// mutant, which core_lib's own suite does not cover).
func TestSchemataEngineJudgesLikeTheMirrorsOnRust(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the fixture crates and runs mutants twice per call")
	}
	if missing := rustToolchainMissing(); missing != "" {
		t.Skip("the Rust footprint collector needs " + missing)
	}
	if shared, ok := os.LookupEnv("CARGO_TARGET_DIR"); ok {
		_ = os.Unsetenv("CARGO_TARGET_DIR")
		t.Cleanup(func() { _ = os.Setenv("CARGO_TARGET_DIR", shared) })
	}
	nextest := func(args ...string) []string { return append([]string{"cargo", "nextest", "run"}, args...) }
	for _, c := range []struct {
		name, fixture string
		call          *measure.Call
		passed        int
		named         map[string]string // site -> verdict, under both engines
		switched      int
		killsNarrowed bool // every kill comes from a run narrowed to the site's covering tests
	}{
		{name: "rust-footprints", fixture: "rust-footprints", call: &measure.Call{Project: ".", Suite: "test", Command: fixtureCalls["rust-footprints"]},
			passed: 8, switched: 6, named: map[string]string{
				"src/pricing.rs:23 >= -> > @544": "killed tests/quote.rs::shipping_is_free_from_100",
				"src/pricing.rs:13 < -> <= @297": "killed shop::pricing::tests::price_of_nothing_is_zero",
				"src/quote.rs:25 + -> - @621":    "survived",
			}},
		{name: "monorepo-rust core_lib unit", fixture: "monorepo-rust", call: &measure.Call{Project: "core_lib", Suite: "unit",
			Command: nextest("-p", "core_lib")}, passed: 3, switched: 4, named: map[string]string{
			"core_lib/src/lib.rs:12 * -> / @177": "killed core_lib/tests/core.rs::round2_keeps_two_decimals",
			"core_lib/src/lib.rs:16 * -> / @245": "uncovered", // to_cents: no core_lib test runs it
		}},
		{name: "monorepo-rust app unit", fixture: "monorepo-rust", call: &measure.Call{Project: "app", Suite: "unit",
			Command: nextest("-p", "app", "-E", "binary(price)")}, passed: 3, switched: 9, named: map[string]string{
			"core_lib/src/lib.rs:16 * -> / @245": "killed app/tests/price.rs::price_in_cents_converts_the_price",
			"core_lib/src/lib.rs:5 > -> >= @98":  "survived",
		}},
		{name: "monorepo-rust app integration", fixture: "monorepo-rust", call: &measure.Call{Project: "app", Suite: "integration",
			Kind: store.KindIntegration, Command: nextest("-p", "app", "-E", "binary(checkout)")}, passed: 1, switched: 8,
			named: map[string]string{
				"app/src/lib.rs:5 - -> + @179":       "killed app/tests/checkout.rs::checkout_adds_the_lines",
				"core_lib/src/lib.rs:16 * -> / @245": "uncovered",
			}},
		// the binary's sites run only in the child process greets_by_name
		// spawns (CARGO_BIN_EXE_greet): its footprint narrows them to it (a
		// survivor is confirmed with the full suite)
		{name: "rust-spawn greet integration", fixture: "rust-spawn", call: &measure.Call{Project: "greet", Suite: "integration",
			Kind: store.KindIntegration, Command: nextest("-p", "greet")}, passed: 2, switched: 2, killsNarrowed: true,
			named: map[string]string{
				"greet/src/main.rs:9 1 -> 0 @235": "killed greet/tests/cli.rs::greets_by_name",
				"greet/src/main.rs:2 > -> >= @51": "survived", // "ada" is far from the 12-letter boundary
			}},
	} {
		t.Run(c.name, func(t *testing.T) { // one at a time: each owns TMPDIR
			root := copyFixture(t, c.fixture)
			f := storeCall(t, root, c.call, c.passed)
			ctx := context.Background()
			req := f.req
			req.Key.Options = `{"engine":"mirrors"}`
			mirrors, err := mutate.Measure(ctx, f.s, req)
			if err != nil {
				t.Fatal(err)
			}
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			req.Engine, req.Key.Options = mutate.EngineSchemata, `{"engine":"schemata"}`
			schemata, err := mutate.Measure(ctx, f.s, req)
			if err != nil {
				t.Fatal(err)
			}
			mv, sv := verdicts(mirrors), verdicts(schemata)
			if os.Getenv("CR_DUMP_VERDICTS") != "" {
				for k, v := range sv {
					t.Logf("%s => %s", k, v)
				}
				t.Logf("note %s", schemata.Note)
				t.Logf("mirrors note %s", mirrors.Note)
			}
			if !reflect.DeepEqual(mv, sv) {
				for k := range mv {
					if mv[k] != sv[k] {
						t.Errorf("%s: mirrors %q schemata %q", k, mv[k], sv[k])
					}
				}
				t.Fatalf("the engines judge differently (%d vs %d sites)", len(mv), len(sv))
			}
			if len(sv) == 0 || schemata.Killed == 0 || schemata.Killed != mirrors.Killed || schemata.Survived != mirrors.Survived {
				t.Fatalf("killed %d/%d survived %d/%d of %d sites", schemata.Killed, mirrors.Killed, schemata.Survived, mirrors.Survived, len(sv))
			}
			for k, want := range c.named {
				if sv[k] != want {
					t.Errorf("%s: got %q want %q", k, sv[k], want)
				}
			}
			if narrowedCount(schemata) != narrowedCount(mirrors) || narrowedCount(schemata) == 0 {
				t.Errorf("narrowed: schemata %d mirrors %d", narrowedCount(schemata), narrowedCount(mirrors))
			}
			if c.killsNarrowed && narrowedCount(schemata) != schemata.Killed {
				t.Errorf("narrowed %d sites, want each of the %d kills", narrowedCount(schemata), schemata.Killed)
			}
			engine := fmt.Sprintf("schemata: %d site(s) switched, 0 by fallback; 1 build(s) of test binaries, 0 fallback run(s), 1 fallback slot(s)", c.switched)
			if !strings.Contains(schemata.Note, engine) || schemata.Status != store.RunOK || strings.Contains(mirrors.Note, "schemata") {
				t.Errorf("status %s note %q, want %q", schemata.Status, schemata.Note, engine)
			}
			for _, dir := range []string{filepath.Join(root, ".coderefinery", "work", "mutants"), filepath.Join(root, ".coderefinery", "work", "workers")} {
				if _, err := os.Stat(dir); !os.IsNotExist(err) {
					t.Errorf("%s is left behind", dir)
				}
			}
			if left, _ := os.ReadDir(tmp); len(left) != 0 {
				t.Errorf("the temp dir keeps %d entries, first %s", len(left), left[0].Name())
			}
		})
	}
}

// oddRust has sites the Rust switch leaves to the fallback (a const item,
// a pattern, a tuple field, a macro's arguments) and switches rustc
// rejects (k / 0: its unconditional_panic lint; String - &str), whose
// textual mutants do not build either; and tests that the instrumented
// crate still names its original file and lines (file!(),
// #[track_caller]) and finds what it includes.
const oddRust = `//! Sites the schemata engine cannot switch.

pub fn odd(n: u32, pair: (u32, u32), s: String) -> (u32, String) {
    const STEP: u32 = 1;
    let k = match n {
        0 => 10,
        _ => pair.0 + STEP,
    };
    let per = k / 1;
    let t = s + "!";
    (per + n, t)
}

pub fn here() -> &'static str {
    file!()
}

#[track_caller]
pub fn line() -> u32 {
    std::panic::Location::caller().line()
}

pub fn caller_line() -> u32 {
    line() * 1
}

#[cfg(test)]
mod tests {
    #[test]
    fn odd_adds() {
        assert_eq!(super::odd(0, (1, 2), "a".into()), (10, "a!".into()));
        assert_eq!(super::odd(5, (1, 2), "b".into()), (7, "b!".into()));
    }

    #[test]
    fn here_is_the_original_file() {
        assert_eq!(super::here(), "src/odd.rs");
        assert!(include_str!("../Cargo.toml").contains("shop"));
    }

    #[test]
    fn the_caller_is_on_its_line() {
        assert_eq!(super::caller_line(), 24);
    }
}
`

// The schemata engine's fallback on Rust: a site the switch cannot hold,
// and a switch rustc rejects (demoted after the build's diagnostics), runs
// as its textual mutant in a fallback slot (its own sparse copy and target
// dir, no mirror), and every verdict is the mirrors' (the switches rustc
// rejects are <build> kills under both).
func TestSchemataEngineFallsBackLikeTheMirrorsOnRust(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a crate and runs mutants twice")
	}
	if missing := rustToolchainMissing(); missing != "" {
		t.Skip("the Rust footprint collector needs " + missing)
	}
	if shared, ok := os.LookupEnv("CARGO_TARGET_DIR"); ok {
		_ = os.Unsetenv("CARGO_TARGET_DIR")
		t.Cleanup(func() { _ = os.Setenv("CARGO_TARGET_DIR", shared) })
	}
	root := copyFixture(t, "rust-footprints")
	writeTestFile(t, filepath.Join(root, "src", "lib.rs"), "//! A shop.\n\npub mod odd;\npub mod pricing;\npub mod quote;\n")
	writeTestFile(t, filepath.Join(root, "src", "odd.rs"), oddRust)
	f := storeCall(t, root, &measure.Call{Project: ".", Suite: "test", Command: fixtureCalls["rust-footprints"]}, 11)
	f.req.Lines = nil
	var files []mutate.File
	for _, file := range f.req.Files {
		if file.Path == "src/odd.rs" {
			files = append(files, file)
		}
	}
	f.req.Files = files
	ctx := context.Background()
	req := f.req
	req.Key.Options = `{"engine":"mirrors"}`
	mirrors, err := mutate.Measure(ctx, f.s, req)
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	req.Engine, req.Key.Options = mutate.EngineSchemata, `{"engine":"schemata"}`
	schemata, err := mutate.Measure(ctx, f.s, req)
	if err != nil {
		t.Fatal(err)
	}
	mv, sv := verdicts(mirrors), verdicts(schemata)
	if os.Getenv("CR_DUMP_VERDICTS") != "" {
		for k, v := range sv {
			t.Logf("%s => %s", k, v)
		}
		t.Logf("note %s", schemata.Note)
	}
	if !reflect.DeepEqual(mv, sv) {
		for k := range mv {
			if mv[k] != sv[k] {
				t.Errorf("%s: mirrors %q schemata %q", k, mv[k], sv[k])
			}
		}
		t.Fatalf("the engines judge differently (%d vs %d sites)", len(mv), len(sv))
	}
	for k, want := range map[string]string{
		"src/odd.rs:4 1 -> 0 @135":  "uncovered",                         // a const item: never run
		"src/odd.rs:6 0 -> 1 @168":  "killed shop::odd::tests::odd_adds", // a pattern
		"src/odd.rs:7 0 -> 1 @195":  "killed shop::odd::tests::odd_adds", // a tuple field
		"src/odd.rs:9 1 -> 0 @230":  "killed <build>",                    // k / 0
		"src/odd.rs:10 + -> - @247": "killed <build>",                    // String - &str
		"src/odd.rs:11 + -> - @263": "killed shop::odd::tests::odd_adds", // switched
		"src/odd.rs:24 * -> / @446": "survived",                          // the caller's line is kept
		"src/odd.rs:24 1 -> 0 @448": "killed shop::odd::tests::the_caller_is_on_its_line",
	} {
		if sv[k] != want {
			t.Errorf("%s: got %q want %q", k, sv[k], want)
		}
	}
	// two compile rounds demote a switch each (rustc's type errors stop it
	// before its lints), the third builds
	for _, part := range []string{"; schemata: 5 site(s) switched, 4 by fallback; 3 build(s) of test binaries, ", " 1 fallback slot(s)",
		"(fallback: 1 pattern, 1 tuple field index, 2 the switch does not compile)"} {
		if !strings.Contains(schemata.Note, part) {
			t.Errorf("note %q lacks %q", schemata.Note, part)
		}
	}
	if m := regexp.MustCompile(`(\d+) fallback run\(s\)`).FindStringSubmatch(schemata.Note); m == nil || m[1] == "0" {
		t.Errorf("no fallback run: %q", schemata.Note)
	}
	if schemata.Status != store.RunOK || len(schemata.Unstable) != 0 {
		t.Errorf("status %s unstable %v: the instrumented crate's own tests fail", schemata.Status, schemata.Unstable)
	}
	if _, err := os.Stat(filepath.Join(root, ".coderefinery", "work", "mutants")); !os.IsNotExist(err) {
		t.Error("the run dir is left behind")
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Errorf("the temp dir keeps %d entries, first %s", len(left), left[0].Name())
	}
	if src, _ := os.ReadFile(filepath.Join(root, "src", "odd.rs")); string(src) != oddRust {
		t.Error("the project's file changed")
	}
}

// countingBuildScript is a build script with no rerun-if-changed (as
// ripgrep's outside Windows): cargo reruns it, and rebuilds the package,
// whenever a file git lists in the package dir changes. It appends a line
// to $CR_BUILD_SCRIPT_LOG each time it runs.
const countingBuildScript = `use std::io::Write;

fn main() {
    if let Ok(log) = std::env::var("CR_BUILD_SCRIPT_LOG") {
        let mut f = std::fs::OpenOptions::new().create(true).append(true).open(log).unwrap();
        writeln!(f, "{}", std::env::var("OUT_DIR").unwrap()).unwrap();
    }
}
`

// Benchmark v0.2.0, finding 3: the schemata engine kept its run's files
// (sparse copy, target dir, results, sessions) under .coderefinery/work,
// inside the package dir; git lists those untracked files as the
// package's, so a crate whose build script prints no rerun-if-changed was
// rebuilt for every mutant run (ripgrep: 208 cargo builds instead of 2).
// The run's files now live in the system temp: the build script runs once,
// for the one instrumented build (there is no fallback here), and the
// verdicts are the mirrors'.
func TestSchemataEngineBuildsACrateWithoutRerunIfChangedOnce(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the fixture crate and runs its mutants twice")
	}
	if missing := rustToolchainMissing(); missing != "" {
		t.Skip("the Rust footprint collector needs " + missing)
	}
	if shared, ok := os.LookupEnv("CARGO_TARGET_DIR"); ok {
		_ = os.Unsetenv("CARGO_TARGET_DIR")
		t.Cleanup(func() { _ = os.Setenv("CARGO_TARGET_DIR", shared) })
	}
	root := copyFixture(t, "rust-footprints")
	writeTestFile(t, filepath.Join(root, "build.rs"), countingBuildScript)
	for _, argv := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@localhost", "commit", "-qm", "shop"}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, argv...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", argv, err, out)
		}
	}
	f := storeCall(t, root, &measure.Call{Project: ".", Suite: "test", Command: fixtureCalls["rust-footprints"]}, 8)
	ctx := context.Background()
	req := f.req
	req.Key.Options = `{"engine":"mirrors"}`
	mirrors, err := mutate.Measure(ctx, f.s, req)
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "build-script.log")
	t.Setenv("CR_BUILD_SCRIPT_LOG", log)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	req.Engine, req.Key.Options = mutate.EngineSchemata, `{"engine":"schemata"}`
	schemata, err := mutate.Measure(ctx, f.s, req)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(log)
	runs := strings.Count(string(data), "\n")
	if !strings.Contains(schemata.Note, "schemata: 6 site(s) switched, 0 by fallback; 1 build(s) of test binaries, 0 fallback run(s)") {
		t.Fatalf("note %q", schemata.Note)
	}
	if runs != 1 {
		t.Errorf("the build script ran %d times, want once (1 instrumented build, no fallback):\n%s", runs, data)
	}
	if mv, sv := verdicts(mirrors), verdicts(schemata); !reflect.DeepEqual(mv, sv) || schemata.Killed == 0 || schemata.Ran != mirrors.Ran {
		t.Errorf("verdicts: schemata %v, mirrors %v", sv, mv)
	}
	if out, err := exec.Command("git", "-C", root, "status", "--porcelain", "--untracked-files=no").CombinedOutput(); err != nil || len(out) != 0 {
		t.Errorf("the project changed: %v %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(root, ".coderefinery", "work", "mutants")); !os.IsNotExist(err) {
		t.Errorf("the run dir is left behind: %v", err)
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Errorf("the temp dir keeps %d entries, first %s", len(left), left[0].Name())
	}
}

func TestMutantsEngineNarrowsLikeTheFullSuiteOnJS(t *testing.T) {
	if testing.Short() {
		t.Skip("runs vitest/jest and mutants")
	}
	for _, c := range []struct {
		fixture, runner string
		named           map[string]string
	}{
		{"ts-footprints", "vitest", map[string]string{
			"src/pricing.ts:16 >= -> > @409": "killed test/quote.test.ts::shipping is free from 100",
			"src/quote.ts:17 + -> - @467":    "survived",
		}},
		{"js-footprints", "jest", map[string]string{
			"lib/pricing.js:18 >= -> > @375": "killed __tests__/quote.test.js::shipping is free from 100",
			"lib/quote.js:12 + -> - @326":    "survived",
		}},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			if _, err := os.Stat(filepath.Join("..", "..", "..", "fixtures", c.fixture, "node_modules")); err != nil {
				t.Skip("node_modules missing: run fixtures/setup-tests.sh")
			}
			pinAsdfNode(t)
			root := copyFixture(t, c.fixture, "node_modules")
			narrowed, full := storeLayers(t, root, 8).measureBoth(t)
			expectEquivalent(t, root, narrowed, full, c.named)
		})
	}
}

func TestMutantsEngineNarrowsLikeTheFullSuiteOnRust(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the fixture crate and runs mutants")
	}
	if missing := rustToolchainMissing(); missing != "" {
		t.Skip("the Rust footprint collector needs " + missing)
	}
	if shared, ok := os.LookupEnv("CARGO_TARGET_DIR"); ok {
		_ = os.Unsetenv("CARGO_TARGET_DIR")
		t.Cleanup(func() { _ = os.Setenv("CARGO_TARGET_DIR", shared) })
	}
	root := copyFixture(t, "rust-footprints")
	narrowed, full := storeLayers(t, root, 8).measureBoth(t)
	expectEquivalent(t, root, narrowed, full, map[string]string{
		"src/pricing.rs:23 >= -> > @544": "killed tests/quote.rs::shipping_is_free_from_100",
		"src/pricing.rs:13 < -> <= @297": "killed shop::pricing::tests::price_of_nothing_is_zero",
		"src/quote.rs:25 + -> - @621":    "survived",
	})
}

func TestMutantsEngineNarrowsLikeTheFullSuiteOnJava(t *testing.T) {
	if testing.Short() {
		t.Skip("runs Maven and mutants")
	}
	t.Parallel()
	if !mavenAvailable(t) {
		t.Skip("needs mvn and a JDK on PATH (with asdf: ASDF_JAVA_VERSION)")
	}
	root := copyFixture(t, "java-footprints")
	f := storeLayers(t, root, 8)
	// each Maven run costs seconds: two lines, a cross-class kill and a survivor
	f.req.Lines = map[int]bool{24: true, 28: true}
	narrowed, full := f.measureBoth(t)
	expectEquivalent(t, root, narrowed, full, map[string]string{
		"src/main/java/shop/pricing/PricingService.java:28 >= -> > @723": "killed src/test/java/shop/quote/QuoteServiceTest.java::QuoteServiceTest::shippingIsFreeFrom100",
		"src/main/java/shop/quote/QuoteService.java:24 + -> - @637":      "survived",
	})
}

// Bug 5 (benchmarks 2026-11-07): flask's test_run_cert_path failed in every
// mutate worker, unmutated, so every mutant counted as killed. Here
// test_runs_from_the_checkout stands in for it (it compares its own location
// with the checkout's, which no copy of the project can pass), and
// test_real_path fails under the old symlink overlay but passes in a copy.
func TestMutantsEngineCanaryKeepsAWorkerOnlyFailureFromKilling(t *testing.T) {
	if testing.Short() {
		t.Skip("runs pytest and mutants")
	}
	root := copyFixture(t, "python-footprints")
	needPython(t, root)
	t.Setenv("CR_E2E_CHECKOUT", root)
	writeTestFile(t, filepath.Join(root, "tests", "test_where.py"), `import os


def test_runs_from_the_checkout():
    assert os.path.dirname(os.path.dirname(os.path.abspath(__file__))) == os.environ["CR_E2E_CHECKOUT"]


def test_real_path():
    assert os.path.realpath(__file__) == os.path.abspath(__file__)
`)
	f := storeLayers(t, root, 10)
	rep, err := mutate.Measure(context.Background(), f.s, f.req)
	if err != nil {
		t.Fatal(err)
	}
	unstable := "tests/test_where.py::test_runs_from_the_checkout"
	if !reflect.DeepEqual(rep.Unstable, []string{unstable}) || rep.Failing != nil || rep.Status != store.RunOK ||
		!strings.Contains(rep.Note, "1 worker-unstable test(s) not credited: "+unstable) {
		t.Fatalf("unstable %v failing %v status %s note %q", rep.Unstable, rep.Failing, rep.Status, rep.Note)
	}
	v := verdicts(rep)
	for k, want := range map[string]string{
		"src/shop/pricing.py:16 >= -> > @405": "killed tests/test_quote.py::test_shipping_is_free_from_100",
		"src/shop/quote.py:12 + -> - @302":    "survived",
	} {
		if v[k] != want {
			t.Errorf("%s: got %q want %q", k, v[k], want)
		}
	}
	for k, verdict := range v {
		if strings.Contains(verdict, "test_where.py") {
			t.Errorf("%s credited to a test_where test: %s", k, verdict)
		}
	}
	if rep.Survived == 0 {
		t.Fatal("a worker-only failure turned every mutant into a kill")
	}
	stored, err := f.s.Tests(context.Background(), rep.Run)
	if err != nil || len(stored) != 1 || stored[0].Key != unstable || !strings.HasPrefix(stored[0].Failure, "worker-unstable: ") {
		t.Fatalf("worker-unstable rows %v %+v", err, stored)
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
		t.Fatal(err)
	}
}

// Per-test limits (mutants.limits per-test, internal/mutate limits.go)
// store what the suite's limits store: every site's outcome, sentinel,
// killers and narrowing, with the default --min-timeout (2 s) so the
// narrowed runs' timeouts are their own, on two workers. The footprints
// runs of the collectors that run a process per test (go test -exec,
// cargo nextest) store each test's peak, which sizes the runs' memory
// limits; pytest's runs one process, so its runs keep the suite's.
func TestPerTestLimitsJudgeLikeTheSuitesOnTheFixtures(t *testing.T) {
	if testing.Short() {
		t.Skip("runs each fixture's suite and its mutants twice")
	}
	for _, c := range []struct {
		fixture string
		passed  int
		peaks   bool // the footprints run stores a peak per test
		skip    func(t *testing.T, root string)
	}{
		{fixture: "go-footprints", passed: 8, peaks: true},
		{fixture: "python-footprints", passed: 8, skip: needPython},
		{fixture: "rust-footprints", passed: 8, peaks: true, skip: func(t *testing.T, _ string) {
			if missing := rustToolchainMissing(); missing != "" {
				t.Skip("the Rust footprint collector needs " + missing)
			}
			if shared, ok := os.LookupEnv("CARGO_TARGET_DIR"); ok {
				_ = os.Unsetenv("CARGO_TARGET_DIR")
				t.Cleanup(func() { _ = os.Setenv("CARGO_TARGET_DIR", shared) })
			}
		}},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			root := copyFixture(t, c.fixture)
			if c.skip != nil {
				c.skip(t, root)
			}
			f := storeLayers(t, root, c.passed)
			ctx := context.Background()
			tests, err := f.s.Tests(ctx, f.req.Footprints)
			if err != nil {
				t.Fatal(err)
			}
			peaked := 0
			for _, tc := range tests {
				if tc.Peak > 0 {
					peaked++
				}
			}
			if c.peaks && peaked != len(tests) || !c.peaks && peaked != 0 || len(tests) == 0 {
				t.Fatalf("%d of %d footprints test rows have a peak, want all: %v", peaked, len(tests), c.peaks)
			}
			req := f.req
			req.MinTimeout, req.MaxWorkers = 0, 2
			reports := map[string]mutate.Report{}
			for _, limits := range []string{mutate.LimitsSuite, mutate.LimitsPerTest} {
				req.Limits, req.Key.Options = limits, `{"limits":"`+limits+`"}`
				rep, err := mutate.Measure(ctx, f.s, req)
				if err != nil {
					t.Fatal(err)
				}
				reports[limits] = rep
				t.Logf("%s: %.1f s; %s", limits, rep.Seconds, rep.Note)
			}
			pv, sv := verdicts(reports[mutate.LimitsPerTest]), verdicts(reports[mutate.LimitsSuite])
			if !reflect.DeepEqual(pv, sv) {
				for k := range sv {
					if pv[k] != sv[k] {
						t.Errorf("%s: per-test %q suite %q", k, pv[k], sv[k])
					}
				}
				t.Fatalf("the limits judge differently (%d vs %d sites)", len(pv), len(sv))
			}
			pt := reports[mutate.LimitsPerTest]
			if len(pv) == 0 || pt.Killed == 0 || narrowedCount(pt) != narrowedCount(reports[mutate.LimitsSuite]) || narrowedCount(pt) == 0 {
				t.Fatalf("killed %d, narrowed %d/%d of %d sites", pt.Killed, narrowedCount(pt), narrowedCount(reports[mutate.LimitsSuite]), len(pv))
			}
			head := regexp.MustCompile(`limits: per-test for (\d+) narrowed run\(s\) \(median [^,)]+(, \d+ MB)?\)`).FindStringSubmatch(pt.Note)
			if head == nil || head[1] == "0" || c.peaks != (head[2] != "") || strings.Contains(reports[mutate.LimitsSuite].Note, "limits:") {
				t.Errorf("notes: per-test %q, suite %q", pt.Note, reports[mutate.LimitsSuite].Note)
			}
		})
	}
}
