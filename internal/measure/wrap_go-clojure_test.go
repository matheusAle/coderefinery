package measure

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/testresult"
)

// wrapInvocation recognises command and wraps it for a project at dir under
// root, results and coverage under out.
func wrapInvocation(t *testing.T, command, root, dir, out string, level runner.Level, sel runner.Selection) (runner.Invocation, []string, []string) {
	t.Helper()
	argv := strings.Fields(command)
	r, ok := runner.Recognise(argv)
	if !ok {
		t.Fatalf("%q is not recognised", command)
	}
	inv := runner.Invocation{Runner: r, Argv: argv, Root: root, Dir: dir,
		Results: filepath.Join(out, "results.json"), CoverageDir: filepath.Join(out, "coverage")}
	wrapped, env := inv.Wrap(level, sel)
	return inv, wrapped, env
}

func TestWrapGoTestAppendsAfterTheUsersArguments(t *testing.T) {
	out := t.TempDir()
	profile := filepath.Join(out, "coverage", "coverage.out")
	cover := runner.Level{Coverage: true}
	cases := []struct {
		name    string
		command string
		level   runner.Level
		sel     runner.Selection
		want    []string
		env     []string
	}{
		{"results only", "go test ./...", runner.Level{},
			runner.Selection{}, []string{"go", "test", "./...", "-json", "-count=1"}, nil},
		{"coverage", "go test ./...", cover, runner.Selection{},
			[]string{"go", "test", "./...", "-json", "-count=1", "-covermode=count", "-coverpkg=./...", "-coverprofile=" + profile}, nil},
		{"the integration tag suite keeps -tags and -run", "go test -tags integration -run TestCheckout ./svc/...", cover, runner.Selection{},
			[]string{"go", "test", "-tags", "integration", "-run", "TestCheckout", "./svc/...", "-json", "-count=1", "-covermode=count", "-coverpkg=./...", "-coverprofile=" + profile}, nil},
		{"a selection adds -run after the user's", "go test -tags integration ./svc/...", runner.Level{}, runner.Selection{Tests: []string{"example.com/mono/svc::TestPrice/vip", "example.com/mono/svc::TestCheckout"}},
			[]string{"go", "test", "-tags", "integration", "./svc/...", "-json", "-count=1", "-run", "^(TestCheckout|TestPrice)$"}, nil},
		{"flags go before -args", "go test ./... -args -v", runner.Level{},
			runner.Selection{}, []string{"go", "test", "./...", "-json", "-count=1", "-args", "-v"}, nil},
		{"assignments become environment", "CI=1 GOFLAGS=-mod=mod go test ./...", runner.Level{},
			runner.Selection{}, []string{"go", "test", "./...", "-json", "-count=1"}, []string{"CI=1", "GOFLAGS=-mod=mod"}},
		{"a go path", "/usr/local/go/bin/go test -race ./...", runner.Level{},
			runner.Selection{}, []string{"/usr/local/go/bin/go", "test", "-race", "./...", "-json", "-count=1"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// go in these commands is not at argv[0] for the path case: Recognise reads the base name
			inv, argv, env := wrapInvocation(t, c.command, "/repo", "/repo/svc", out, c.level, c.sel)
			eq(t, "runner", inv.Runner.Name, "go test")
			eq(t, "argv", argv, c.want)
			eq(t, "env", env, c.env)
		})
	}
}

func TestWrapGoTestPerTestInstallsTheExecWrapper(t *testing.T) {
	out := t.TempDir()
	inv, argv, _ := wrapInvocation(t, "go test -tags integration ./...", "/repo", t.TempDir(), out, runner.Level{Coverage: true, PerTest: true}, runner.Selection{})
	files := GoPerTestFiles(inv)
	profile := filepath.Join(out, "coverage", "coverage.out")
	eq(t, "argv", argv, []string{"go", "test", "-tags", "integration", "./...", "-json", "-count=1",
		"-covermode=count", "-coverpkg=./...", "-coverprofile=" + profile, "-exec", filepath.Join(out, "coverage", "footprints", "go-exec.sh")})
	eq(t, "the collector reads the profiles beside the coverage", files.Tests, filepath.Join(out, "coverage", "tests"))
	script, err := os.ReadFile(files.Exec)
	if err != nil || !strings.Contains(string(script), "__go-exec") || !strings.Contains(string(script), inv.Dir) {
		t.Errorf("wrapper %s: %v\n%s", files.Exec, err, script)
	}
	// smoke: without coverage the footprint hook has nothing to read, so no -exec
	_, noCov, _ := wrapInvocation(t, "go test ./...", "/repo", "/repo", out, runner.Level{PerTest: true}, runner.Selection{})
	eq(t, "per-test needs coverage, as the default plan", noCov, []string{"go", "test", "./...", "-json", "-count=1"})
}

func TestWrapKaochaAppendsThePluginsAfterTheUsersArguments(t *testing.T) {
	out := t.TempDir()
	results := filepath.Join(out, "results.json")
	junit := []string{"--plugin", "kaocha.plugin/junit-xml", "--junit-xml-file", results}
	cloverage := []string{"--plugin", "cloverage", "--cov-output", filepath.Join(out, "coverage"), "--lcov", "--no-cov-html", "--no-cov-summary"}
	join := func(parts ...[]string) []string {
		var all []string
		for _, p := range parts {
			all = append(all, p...)
		}
		return all
	}
	cases := []struct {
		name    string
		command string
		level   runner.Level
		sel     runner.Selection
		want    []string
		env     []string
	}{
		{"results only", "bin/kaocha unit", runner.Level{}, runner.Selection{},
			join([]string{"bin/kaocha", "unit"}, junit), nil},
		{"coverage", "kaocha --config-file tests.edn", runner.Level{Coverage: true}, runner.Selection{},
			join([]string{"kaocha", "--config-file", "tests.edn"}, junit, cloverage), nil},
		{"the users own plugins and focus are kept", "kaocha --plugin profiling --focus app.core-test", runner.Level{}, runner.Selection{},
			join([]string{"kaocha", "--plugin", "profiling", "--focus", "app.core-test"}, junit), nil},
		{"a selection focuses the tests' vars", "bin/kaocha", runner.Level{}, runner.Selection{Tests: []string{"test/app/core_test.clj::adds-up", "app.other::loose"}},
			join([]string{"bin/kaocha"}, junit, []string{"--focus", "app.core-test/adds-up", "--focus", "app.other/loose"}), nil},
		{"per-test has no collector", "bin/kaocha", runner.Level{Coverage: true, PerTest: true}, runner.Selection{},
			join([]string{"bin/kaocha"}, junit, cloverage), nil},
		{"assignments become environment", "CI=1 kaocha", runner.Level{}, runner.Selection{},
			join([]string{"kaocha"}, junit), []string{"CI=1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			inv, argv, env := wrapInvocation(t, c.command, "/repo", "/repo/api", out, c.level, c.sel)
			eq(t, "runner", inv.Runner.Name, "kaocha")
			eq(t, "argv", argv, c.want)
			eq(t, "env", env, c.env)
		})
	}
}

func TestWrapGivesAnOpaqueCommandTheEnvContractNotAFamily(t *testing.T) {
	r, ok := runner.Recognise([]string{"make", "test"})
	eq(t, "recognised", ok, false)
	inv := runner.Invocation{Runner: r, Argv: []string{"make", "test"}, Root: "/repo", Dir: "/repo", Results: "/out/results.json", CoverageDir: "/out/coverage"}
	argv, env := inv.Wrap(runner.Level{Coverage: true}, runner.Selection{})
	eq(t, "argv as given", argv, []string{"make", "test"})
	eq(t, "env", env, runner.Contract("/out/results.json", "/out/coverage", nil))
}

func eq[T any](t testing.TB, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s\n got %#v\nwant %#v", what, got, want)
	}
}

// runWrapped runs a wrapped go test natively in dir, go test -json going to
// the call's results file, and loads what it wrote.
type goCall struct {
	run      *testresult.Run
	files    map[string]*footprint.File
	ran      map[string]*footprint.Covered
	inv      runner.Invocation
	log      string
	root     string
	rel, dir string
}

func runGoCall(t *testing.T, root, project, command string, level runner.Level) goCall {
	t.Helper()
	dir := filepath.Join(root, filepath.FromSlash(project))
	out := filepath.Join(root, ".coderefinery", "work", "raw", strings.ReplaceAll(project, "/", "-"))
	if err := os.MkdirAll(filepath.Join(out, "coverage"), 0o777); err != nil {
		t.Fatal(err)
	}
	inv, argv, env := wrapInvocation(t, command, root, dir, out, level, runner.Selection{})
	sink, err := os.Create(inv.Results)
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = sink, &log
	if err := cmd.Run(); err != nil {
		t.Fatalf("%v: %v\n%s", argv, err, log.String())
	}
	sink.Close()
	c := goCall{inv: inv, log: log.String(), root: root, rel: project, dir: dir}
	if c.run, err = testresult.Load(inv.Results, dir, "go"); err != nil {
		t.Fatalf("results: %v", err)
	}
	c.run.Rebase(project)
	if level.Coverage {
		if c.files, c.ran, err = footprint.GoCoverage(root, dir, filepath.Join(inv.CoverageDir, "coverage.out")); err != nil {
			t.Fatalf("coverage: %v\n%s", err, c.log)
		}
	}
	return c
}

func (c goCall) testIDs() []string {
	var ids []string
	for _, cs := range c.run.Cases {
		if !cs.Parent {
			ids = append(ids, cs.ID)
		}
	}
	return ids
}

// hit reports whether the repo file's line holding text ran.
func (c goCall) hit(t *testing.T, file, text string) bool {
	t.Helper()
	src, err := os.ReadFile(filepath.Join(c.root, filepath.FromSlash(file)))
	if err != nil {
		t.Fatal(err)
	}
	line := 0
	for i, l := range strings.Split(string(src), "\n") {
		if strings.Contains(l, text) {
			line = i + 1
		}
	}
	if line == 0 {
		t.Fatalf("%s has no line %q", file, text)
	}
	f := c.files[file]
	if f == nil {
		t.Fatalf("%s is not in the coverage of %s", file, c.rel)
	}
	if r := c.ran[file]; r != nil {
		for _, l := range r.Lines {
			if l == line {
				return true
			}
		}
	}
	return false
}

func TestWrappedGoTestOnTheMonorepoFixtureSuites(t *testing.T) {
	requireTools(t, "go")
	root := discoverTemp(t)
	copyProject(t, fixturePath(t, "monorepo-go"), root)
	level := runner.Level{Coverage: true}

	lib := runGoCall(t, root, "lib", "go test ./...", level)
	eq(t, "lib/unit tests", len(lib.testIDs()), 3)
	t.Run("lib/unit takes Round2 but neither ToCents nor Clamp's high arm", func(t *testing.T) {
		eq(t, "Round2 covered by its own test", lib.hit(t, "lib/lib.go", "/ 100"), true)
		eq(t, "ToCents only by a dependent", lib.hit(t, "lib/lib.go", "* 100"), false)
		eq(t, "Clamp high arm only by a dependent", lib.hit(t, "lib/lib.go", "return hi"), false)
		eq(t, "PercentOf by nobody", lib.hit(t, "lib/lib.go", "PercentOf"), false)
	})

	unit := runGoCall(t, root, "svc", "go test ./...", level)
	eq(t, "svc/unit tests", len(unit.testIDs()), 3)
	for _, id := range unit.testIDs() {
		if !strings.HasPrefix(id, "svc/") && !strings.Contains(id, "example.com/mono/svc::") {
			t.Errorf("id %q", id)
		}
	}
	t.Run("svc/unit leaves CheckoutTotal to the integration suite", func(t *testing.T) {
		eq(t, "Price runs", unit.hit(t, "svc/price.go", "return"), true)
		eq(t, "CheckoutTotal is invisible without the tag", unit.hit(t, "svc/checkout.go", "return"), false)
	})

	integ := runGoCall(t, root, "svc", "go test -tags integration -run TestCheckout ./...", level)
	eq(t, "svc/integration is the one tagged test", integ.testIDs(), []string{"example.com/mono/svc::TestCheckoutAddsTheLines"})
	t.Run("svc/integration is the only suite covering CheckoutTotal", func(t *testing.T) {
		eq(t, "CheckoutTotal runs", integ.hit(t, "svc/checkout.go", "return"), true)
	})

	t.Run("lib covered by a dependent needs -coverpkg over every go.mod (P3)", func(t *testing.T) {
		t.Skip("P3: the wrap keeps today's -coverpkg=./..., so svc/unit does not yet credit lib.ToCents")
	})
}

func TestWrappedGoTestPerTestOnTheFootprintFixture(t *testing.T) {
	requireTools(t, "go")
	root := discoverTemp(t)
	copyProject(t, fixturePath(t, "go-footprints"), root)
	c := runGoCall(t, root, ".", "go test ./...", runner.Level{Coverage: true, PerTest: true})
	doc, err := footprint.BuildGo(root, root, filepath.Join(c.inv.CoverageDir, "coverage.out"), GoPerTestFiles(c.inv))
	if err != nil {
		t.Fatalf("footprints: %v\n%s", err, c.log)
	}
	if len(doc.Tests) == 0 {
		t.Fatalf("no footprints\n%s", c.log)
	}
	ids := map[string]bool{}
	for _, id := range c.testIDs() {
		ids[id] = true
	}
	for id, tst := range doc.Tests {
		if !ids[id] {
			t.Errorf("footprint %q has no result", id)
		}
		if len(tst.Covered) == 0 {
			t.Errorf("%s covers nothing", id)
		}
	}
	for path, f := range doc.Files {
		eq(t, path+" units shared with coverage", unitIDsOf(c.files[path].Units), unitIDsOf(f.Units))
	}
}

func TestWrappedGoTestSelectionRunsOnlyTheChosenTest(t *testing.T) {
	requireTools(t, "go")
	root := discoverTemp(t)
	copyProject(t, fixturePath(t, "go-tests"), root)
	all := runGoCall(t, root, ".", "go test ./...", runner.Level{})
	if len(all.testIDs()) < 2 {
		t.Fatalf("fixture has %v", all.testIDs())
	}
	chosen := all.testIDs()[0]
	dir := root
	out := t.TempDir()
	inv, argv, env := wrapInvocation(t, "go test ./...", root, dir, out, runner.Level{}, runner.Selection{Tests: []string{chosen}})
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = dir, append(os.Environ(), env...)
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %v", argv, err)
	}
	if err := os.WriteFile(inv.Results, raw, 0o666); err != nil {
		t.Fatal(err)
	}
	run, err := testresult.Load(inv.Results, dir, "go")
	if err != nil {
		t.Fatal(err)
	}
	var ran []string
	for _, c := range run.Cases {
		if !c.Parent && c.Status != "skipped" {
			ran = append(ran, c.ID)
		}
	}
	eq(t, "tests that ran", ran, []string{chosen})
}

func discoverTemp(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}
