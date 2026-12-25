package measure

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// runCallIn measures one call on root in process.
func runCallIn(t *testing.T, root string, c *Call, level Level) *Report {
	t.Helper()
	rep, err := Run(context.Background(), Options{Root: root, Config: config.Default(), Call: c, NoCoverage: !level.Coverage,
		PerTest: level.PerTest, Repeat: 1, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// cannotOf is the call's exit, action and note, and the note of its stored
// results run.
func cannotOf(t *testing.T, root string, rep *Report) []string {
	t.Helper()
	if len(rep.Modules) != 1 {
		t.Fatalf("modules %+v", rep.Modules)
	}
	m := rep.Modules[0]
	s, err := store.Open(context.Background(), root, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	runs, err := s.Runs(context.Background(), rep.Snapshot.ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs %+v %v", runs, err)
	}
	r := runs[0]
	return []string{strconv.Itoa(rep.Exit), m.Action, m.Note, string(r.Key.Layer) + " " + string(r.Status) + " " + r.Suite.Name + ": " + r.Note}
}

// A missing tool or plugin exits 2 with its one-line install hint, the
// suite stored as an error run carrying it (design-monorepo §5.2, the
// Check of a family plan); nothing runs.
func TestEachFamilyNamesWhatToInstall(t *testing.T) {
	fakes := t.TempDir()
	testutilWrite(t, filepath.Join(fakes, "py-nopytest", "python"), "#!/bin/sh\necho '{\"python\": \"3.12.3\"}'\n")
	testutilWrite(t, filepath.Join(fakes, "py-nocov", "python"), "#!/bin/sh\necho '{\"python\": \"3.12.3\", \"pytest\": \"9.2.0\"}'\n")
	testutilWrite(t, filepath.Join(fakes, "cargo-only", "cargo"), "#!/bin/sh\nexit 0\n")
	jsRoot := func(t *testing.T, packages map[string]string) string {
		root, _ := jsProject(t, ".", packages, nil)
		return root
	}
	cases := []struct {
		name    string
		root    func(t *testing.T) string
		path    string // prepended to PATH ("" keeps it); "only:" + dir replaces it but for the system dirs; "alone:" + dir replaces it
		command string
		level   Level
		hint    string
	}{
		{"jest without jest-junit", func(t *testing.T) string { return jsRoot(t, map[string]string{"jest": "30.2.0"}) }, "", "npx jest",
			Level{}, "install jest-junit: npm i -D jest-junit"},
		{"mocha without its JUnit reporter", func(t *testing.T) string { return jsRoot(t, map[string]string{"mocha": "11.0.0"}) }, "",
			"npx mocha", Level{}, "install mocha-junit-reporter: npm i -D mocha-junit-reporter"},
		{"mocha coverage without c8", func(t *testing.T) string {
			return jsRoot(t, map[string]string{"mocha": "11.0.0", "mocha-junit-reporter": "2.2.1"})
		}, "", "npx mocha", Level{Coverage: true}, "install c8: npm i -D c8"},
		{"vitest coverage without a provider", func(t *testing.T) string { return jsRoot(t, map[string]string{"vitest": "3.2.7"}) }, "",
			"npx vitest run", Level{Coverage: true}, "install the Vitest coverage provider: npm i -D @vitest/coverage-v8@3.2.7"},
		{"pytest not installed for the interpreter", func(t *testing.T) string { return t.TempDir() }, filepath.Join(fakes, "py-nopytest"),
			"python -m pytest", Level{}, "pytest is not installed for python: install it into the interpreter the command runs"},
		{"coverage not installed for the interpreter", func(t *testing.T) string { return t.TempDir() }, filepath.Join(fakes, "py-nocov"),
			"python -m pytest", Level{Coverage: true}, "coverage is not installed for python: install coverage and pytest-cov into the interpreter the command runs, or pass --no-coverage"},
		{"kaocha without kaocha-junit-xml", func(t *testing.T) string {
			root := t.TempDir()
			testutilWrite(t, filepath.Join(root, "deps.edn"), `{:aliases {:test {:extra-deps {lambdaisland/kaocha {}}}}}`)
			testutilWrite(t, filepath.Join(root, "bin", "kaocha"), "#!/bin/sh\n")
			return root
		}, "", "bin/kaocha", Level{}, "add lambdaisland/kaocha-junit-xml to the test alias (the JUnit reporter)"},
		{"kaocha coverage without kaocha-cloverage", func(t *testing.T) string {
			root := t.TempDir()
			testutilWrite(t, filepath.Join(root, "deps.edn"), `{:aliases {:test {:extra-deps {lambdaisland/kaocha-junit-xml {}}}}}`)
			testutilWrite(t, filepath.Join(root, "bin", "kaocha"), "#!/bin/sh\n")
			return root
		}, "", "bin/kaocha", Level{Coverage: true}, "add lambdaisland/kaocha-cloverage to the test alias (coverage), or pass --no-coverage"},
		{"cargo without cargo-nextest", func(t *testing.T) string { return t.TempDir() }, "only:" + filepath.Join(fakes, "cargo-only"),
			"cargo nextest run", Level{}, "install cargo-nextest: cargo install cargo-nextest --locked"},
		// no system dirs: a runner image may have go in /usr/bin
		{"a runner that is not installed", func(t *testing.T) string { return t.TempDir() }, "alone:" + filepath.Join(fakes, "cargo-only"),
			"go test ./...", Level{}, "go is not installed or not on PATH: install it, or check the command after --"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := discover.Resolve(c.root(t))
			switch {
			case strings.HasPrefix(c.path, "only:"):
				t.Setenv("PATH", strings.TrimPrefix(c.path, "only:")+string(os.PathListSeparator)+"/usr/bin:/bin")
			case strings.HasPrefix(c.path, "alone:"):
				t.Setenv("PATH", strings.TrimPrefix(c.path, "alone:"))
			case c.path != "":
				t.Setenv("PATH", c.path+string(os.PathListSeparator)+os.Getenv("PATH"))
			}
			rep := runCallIn(t, root, &Call{Project: ".", Suite: "unit", Command: strings.Fields(c.command)}, c.level)
			eq(t, "exit 2, cannot measure, the hint stored on the suite's error run", cannotOf(t, root, rep),
				[]string{"2", ActionCannot, c.hint, "results error unit: " + c.hint})
		})
	}
}

// The pytest family without pytest-cov falls back to pytest under `coverage run --branch`, then `coverage json`, no
// per-test contexts (footprints Missing with what to install).
func TestPytestWithoutPytestCovRunsUnderCoverageRun(t *testing.T) {
	fakePythons(t, `{"python": "3.12.3", "pytest": "9.2.0", "coverage": "7.17.1"}`)
	root := discover.Resolve(t.TempDir())
	testutilWrite(t, filepath.Join(root, "api", "src", "mapi", "pricing.py"), "def price():\n    return 1\n")
	inv := pytestInvocation(t, root, "api", "unit", "python", "-m", "pytest", "-m", "not integration")
	p := built(t, inv, Level{Coverage: true, PerTest: true}, runner.Selection{})
	cov := inv.CoverageDir
	eq(t, "coverage run around pytest, the user's arguments then the reporter", p.Steps[0].Argv, append([]string{"python", "-m", "coverage", "run",
		"--branch", "--data-file=" + filepath.Join(cov, ".coverage"), "--source=" + filepath.Join(root, "api", "src", "mapi"), "-m", "pytest", "-m", "not integration"}, pytestReporter(inv.Results, root)...))
	eq(t, "then the JSON report, optional", []any{p.Steps[1].Argv, p.Steps[1].Optional}, []any{[]string{"python", "-m", "coverage", "json",
		"--show-contexts", "--data-file=" + filepath.Join(cov, ".coverage"), "-o", filepath.Join(cov, "coverage.json")}, true})
	eq(t, "no footprints: the reason", strings.HasPrefix(p.Missing[store.Footprints], "no footprints: "), true)
	eq(t, "smoke: the coverage reader is set, no footprint reader", []bool{p.Coverage != nil, p.Footprints == nil}, []bool{true, true})
}

// Measure discovers no module and guesses no command (design-monorepo
// §4.4): without a call, a repo whose markers the module path grouped (a
// go.mod, a package.json, a pyproject.toml) is not measured; nothing runs
// and nothing is written. A call measures only its own project.
func TestMeasureWithoutASuiteNeverDiscoversModules(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	for name, text := range map[string]string{"go.mod": "module example.com/m\n", "calc.go": "package m\n",
		"web/package.json": "{}", "web/a.js": "export const a = 1\n", "py/pyproject.toml": "", "py/b.py": "B = 1\n"} {
		testutilWrite(t, filepath.Join(root, filepath.FromSlash(name)), text)
	}
	for _, opts := range []Options{{}, {PerTest: true}, {Mutants: MutantsAll}, {PlanOnly: true}} {
		opts.Root, opts.Config, opts.Repeat = root, config.Default(), 1
		rep, err := Run(context.Background(), opts)
		var ue *UsageError
		if rep != nil || !errors.As(err, &ue) || ue.Msg != NeedsCall {
			t.Fatalf("%+v: report %+v, error %v; want the call guidance", opts, rep, err)
		}
	}
	if _, err := os.Stat(store.Dir(root)); !os.IsNotExist(err) {
		t.Fatalf("a measure without a call wrote %s: %v", store.Dir(root), err)
	}
	// smoke: a call of the web project measures it alone, with its command
	rep := runCallIn(t, root, &Call{Project: "web", Suite: "unit", Command: []string{"sh", "-c",
		`printf '<testsuite><testcase classname="t" name="ok" file="a.test.js"/></testsuite>' > "$CODEREFINERY_RESULTS"`}}, Level{})
	if len(rep.Modules) != 1 || rep.Modules[0].Dir != "web" || rep.Modules[0].Suite != "unit" || rep.Modules[0].Tests != (Counts{Pass: 1}) {
		t.Fatalf("the call: %+v", rep.Modules)
	}
}
