package testrun

// The JS/TS footprint collector's plan (docs/design-footprints.md §8): the
// generated hooks and config live under .metrics/tests/typescript[/<slug>]/,
// the user's project is never edited.

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/react"
	"github.com/matheusAle/coderefinery/internal/testresult"
)

// jsCollector is one module's JS footprint run.
type jsCollector struct {
	p       *plan
	root    string
	runner  string
	files   footprint.JSFiles
	tool    string
	v8      bool     // Vitest with coverage-v8: hooks in a second run, converted after
	rerun   []string // argv of a footprint run (Jest/Vitest istanbul: the main run's coverage flags)
	env     []string
	final   string // coverage-final.json the safety net compares with
	convert []string
}

// nodeFootprints adds the collector to a Jest or Vitest plan.
func nodeFootprints(p *plan, root, runner string) {
	c := &jsCollector{p: p, root: root, runner: runner, files: footprint.NewJSFiles(p.out)}
	p.cleanup = append(p.cleanup, c.files.Stale()...)
	var err error
	switch runner {
	case "jest":
		err = c.jest()
	case "vitest":
		err = c.vitest()
	default: // mocha: the run goes on, the module just has no footprints
		p.footprints = func() (*footprint.Doc, error) {
			return nil, fmt.Errorf("%s has no per-test collector yet (Jest and Vitest have one)", runner)
		}
		return
	}
	if err != nil {
		p.hint = "cannot set up per-test footprints: " + err.Error()
		return
	}
	p.footprints = c.build
}

// jest: the hook diffs `__coverage__` (babel-plugin-istanbul) per test in
// the normal run. Jest's CLI list replaces setupFilesAfterEnv, so the
// user's entries are passed back first.
func (c *jsCollector) jest() error {
	show, err := react.JestShowConfig(c.p.dir, c.root)
	if err != nil {
		return err
	}
	_, after, err := react.JestSetupLists(show)
	if err != nil {
		return err
	}
	setup := filepath.Join(c.files.Dir, "setup.jest.cjs")
	c.p.setup(func() error { return c.files.Install(map[string]string{setup: c.files.JestSetup()}) })
	hook := []string{"--coverageProvider=babel"}
	for _, f := range append(after, setup) {
		hook = append(hook, "--setupFilesAfterEnv", f)
	}
	run := &c.p.steps[0]
	run.argv = append(run.argv, hook...)
	c.tool = "jest " + packageVersion(nodeModule(c.p.dir, c.root, "jest")) + " (babel-plugin-istanbul, per-test hook)"
	c.final = c.p.coverageRep
	c.rerun = append(append(react.NodeBin(c.p.dir, c.root, "jest"), "--ci", "--coverage", "--coverageReporters=json"), hook...)
	return nil
}

// vitest: with @vitest/coverage-istanbul the hook diffs
// `__VITEST_COVERAGE__` in the run itself (Vitest started on the generated
// config); with coverage-v8 only, the normal run stays as is and a second
// run takes V8 precise coverage per test (it would starve Vitest's own
// report), converted by the project's ast-v8-to-istanbul.
func (c *jsCollector) vitest() error {
	vitest := nodeModule(c.p.dir, c.root, "vitest")
	version := packageVersion(vitest)
	c.v8 = nodeModule(c.p.dir, c.root, "@vitest/coverage-istanbul") == ""
	if v8 := nodeModule(c.p.dir, c.root, "@vitest/coverage-v8"); c.v8 && (v8 == "" || !atLeast(version, 3, 2) || nodeModule(v8, c.root, "ast-v8-to-istanbul") == "") {
		return fmt.Errorf("Vitest %s has no ast-v8-to-istanbul: npm i -D @vitest/coverage-istanbul@%s", version, version)
	}
	setup, config := filepath.Join(c.files.Dir, "setup.vitest.mjs"), filepath.Join(c.files.Dir, "vitest.config.mjs")
	c.p.setup(func() error {
		return c.files.Install(map[string]string{setup: c.files.VitestSetup(c.p.dir, c.v8),
			config: react.ExtendVitestConfig("test --footprints", react.VitestUserConfig(c.p.dir), setup)})
	})
	bin := append(react.NodeBin(c.p.dir, c.root, "vitest"), "run", "--config", config, "--root", c.p.dir)
	if c.v8 {
		c.tool = "vitest " + version + " (v8 + ast-v8-to-istanbul, per-test hook)"
		c.final = c.p.coverageRep
		c.rerun = append(bin, "--coverage.enabled=false")
		c.convert = []string{"node", c.files.Converter(), c.p.dir}
		c.p.steps = append(c.p.steps,
			step{argv: append(append([]string(nil), c.rerun...), "--reporter=dot"), env: []string{"CI=true"}, optional: true},
			step{argv: append(append([]string(nil), c.convert...), c.files.Raw, c.files.Converted), optional: true})
		return nil
	}
	c.tool = "vitest " + version + " (istanbul, per-test hook)"
	c.final = c.p.coverageRep
	coverage := []string{"--coverage.enabled=true", "--coverage.provider=istanbul"}
	c.rerun = append(append([]string(nil), bin...), append(coverage, "--coverage.reporter=json")...)
	run := &c.p.steps[0]
	reporter, _ := NodeReporter("vitest", c.p.results)
	run.argv = append(append(append([]string(nil), bin...), reporter...), append(coverage, "--coverage.reporter=json",
		"--coverage.reporter=lcov", "--coverage.reportsDirectory="+c.p.covDir(), "--coverage.reportOnFailure=true")...)
	return nil
}

// build reads the hooks' files, reruns alone each test the hooks could not
// attribute (concurrent: Vitest flags it, Jest runs it without the hooks,
// so it is missing), and merges everything.
func (c *jsCollector) build() (*footprint.Doc, error) {
	dir := c.files.Raw
	if c.v8 {
		dir = c.files.Converted
	}
	main, err := footprint.ReadJSRaw(dir)
	if err != nil {
		return nil, err
	}
	var fallback []*footprint.JSRaw
	for i, t := range c.unattributed(main) {
		raw, err := c.alone(i, t)
		if err != nil {
			return nil, err
		}
		fallback = append(fallback, raw...)
	}
	final := ""
	if c.final != "" && fileExists(c.final) {
		final = c.final
	}
	return footprint.BuildJS(footprint.JSInput{Root: c.root, Module: ModuleRel(c.root, c.p.dir), Tool: c.tool,
		Main: main, Fallback: fallback, CoverageFinal: final})
}

func fileExists(path string) bool { _, err := os.Stat(path); return err == nil }

// unattributed is the concurrent tests the hooks flagged plus the results'
// tests (not skipped) the hooks never saw.
func (c *jsCollector) unattributed(main []*footprint.JSRaw) []footprint.JSTest {
	out := footprint.Concurrent(main)
	seen := map[string]bool{}
	for _, list := range footprint.JSTestIDs(main, discover.Resolve(c.root)) {
		for _, id := range list {
			seen[id] = true
		}
	}
	run, err := loadResults(c.root, c.p)
	if err != nil {
		return out
	}
	for _, k := range run.Cases {
		if k.Parent || k.Status == testresult.Skip || k.File == "" || seen[k.ID] {
			continue
		}
		out = append(out, footprint.JSTest{File: filepath.Join(discover.Resolve(c.root), filepath.FromSlash(k.File)),
			Names: append(append([]string(nil), k.Suite...), k.Name)})
	}
	return out
}

// alone reruns one test by itself (its file, a name pattern) into its own
// fallback dir: Vitest through the hook; Jest, which runs concurrent tests
// without hooks, as the coverage of the test alone minus that of its file
// with no test selected.
func (c *jsCollector) alone(i int, t footprint.JSTest) ([]*footprint.JSRaw, error) {
	out := filepath.Join(c.files.Fallback, strconv.Itoa(i))
	if err := os.MkdirAll(out, 0o777); err != nil {
		return nil, err
	}
	name := t.Full
	if t.Names != nil {
		name = strings.Join(t.Names, " ")
	}
	run := func(pattern, cov string) {
		argv := append(append([]string(nil), c.rerun...), "-t", pattern)
		if c.runner == "jest" {
			argv = append(argv, "--coverageDirectory="+cov, "--runTestsByPath", t.File)
		} else {
			if !c.v8 {
				argv = append(argv, "--coverage.reportsDirectory="+cov)
			}
			argv = append(argv, t.File)
		}
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir = c.p.dir
		cmd.Env = append(os.Environ(), "CI=true", footprint.JSOutEnv+"="+out)
		cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
		_ = cmd.Run() // a failing test still leaves its footprint
	}
	run("(^| )"+regexp.QuoteMeta(name)+"$", filepath.Join(out, "coverage"))
	if c.runner == "jest" {
		run("a^", filepath.Join(out, "baseline")) // matches no test: module load time only
		raw, err := footprint.JSRawFromReports(t, filepath.Join(out, "coverage", "coverage-final.json"),
			filepath.Join(out, "baseline", "coverage-final.json"))
		if err != nil {
			return nil, fmt.Errorf("the rerun of %s: %v", name, err)
		}
		return []*footprint.JSRaw{raw}, nil
	}
	if c.v8 {
		conv := exec.Command(c.convert[0], append(c.convert[1:], out, filepath.Join(out, "converted"))...)
		conv.Dir = c.p.dir
		if msg, err := conv.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("converting the rerun of %s: %v %s", name, err, strings.TrimSpace(string(msg)))
		}
		out = filepath.Join(out, "converted")
	}
	raws, err := footprint.ReadJSRaw(out)
	if err != nil {
		return nil, err
	}
	n := 0
	for _, r := range raws {
		n += len(r.Tests)
	}
	if n != 1 {
		return nil, fmt.Errorf("the rerun of %s ran %d tests, want 1", name, n)
	}
	return raws, nil
}
