package testrun

// The JS/TS footprint collector's plan (docs/design-footprints.md §8): the
// generated hooks and config live under the module's .coderefinery/work/raw/<slug>/,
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

// JSCollector reads the per-test footprints of a Jest or Vitest run: the
// hooks' files, with each test the hooks could not attribute rerun alone.
// The default plan (nodeFootprints) and a wrapped user command
// (internal/measure) build one each.
type JSCollector struct {
	Root, Dir string // the repo root and the run's dir (absolute)
	Runner    string // jest or vitest
	Files     footprint.JSFiles
	Tool      string // what measured the footprints, e.g. "vitest 3.2.7 (istanbul, per-test hook)"
	// V8 is Vitest with coverage-v8: the hooks' takes are converted after
	// the run (Converter) before they are read.
	V8 bool
	// Rerun is the argv of a footprint run: a test's name pattern, its
	// file and (Istanbul) a reports dir are appended to rerun it alone.
	Rerun []string
	// Final is the run's coverage-final.json the safety net compares with
	// ("" without one).
	Final string
	// Results reads the run's results: a test the hooks never saw is rerun
	// alone.
	Results func() (*testresult.Run, error)
}

// Converter is the V8 converter's argv for the dirs appended (in, out).
func (c *JSCollector) Converter() []string { return []string{"node", c.Files.Converter(), c.Dir} }

// nodeFootprints adds the collector to a Jest or Vitest plan.
func nodeFootprints(p *plan, root, runner string) {
	c := &JSCollector{Root: root, Dir: p.dir, Runner: runner, Files: footprint.NewJSFiles(p.out), Final: p.coverageRep,
		Results: func() (*testresult.Run, error) { return loadResults(root, p) }}
	p.cleanup = append(p.cleanup, c.Files.Stale()...)
	var err error
	switch runner {
	case "jest":
		err = jestCollector(c, p)
	case "vitest":
		err = vitestCollector(c, p)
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
	p.footprints = c.Build
}

// jestCollector: the hook diffs `__coverage__` (babel-plugin-istanbul) per
// test in the normal run, which jestConfig already pointed at the setup
// file (a generated config wrapping the user's, or CLI flags).
func jestCollector(c *JSCollector, p *plan) error {
	setup := JestSetupFile(c.Files)
	p.setup(func() error { return c.Files.Install(map[string]string{setup: c.Files.JestSetup()}) })
	c.Tool = JestFootprintTool(p.dir, c.Root)
	c.Rerun = append(append(react.NodeBin(p.dir, c.Root, "jest"), JestRerunArgs...), p.jest.hookArgs()...)
	return nil
}

// JestFootprintTool names the Jest per-test collector of dir.
func JestFootprintTool(dir, root string) string {
	return "jest " + packageVersion(nodeModule(dir, root, "jest")) + " (babel-plugin-istanbul, per-test hook)"
}

// JestRerunArgs are what a Jest footprint rerun adds to the command: the
// babel counters reported as Istanbul JSON.
var JestRerunArgs = []string{"--ci", "--coverage", "--coverageReporters=json"}

// VitestFootprintTool names the Vitest per-test collector.
func VitestFootprintTool(version string, v8 bool) string {
	if v8 {
		return "vitest " + version + " (v8 + ast-v8-to-istanbul, per-test hook)"
	}
	return "vitest " + version + " (istanbul, per-test hook)"
}

// VitestRerunArgs are what a Vitest footprint rerun adds to the command
// started on the hook's config: without Vitest's coverage (V8, whose report
// the takes would starve), or with Istanbul reported as JSON.
func VitestRerunArgs(v8 bool) []string {
	if v8 {
		return []string{"--coverage.enabled=false"}
	}
	return append(append([]string(nil), vitestIstanbul...), "--coverage.reporter=json")
}

// vitestCollector: with @vitest/coverage-istanbul the hook diffs
// `__VITEST_COVERAGE__` in the run itself (Vitest started on the generated
// config); with coverage-v8 only, the normal run stays as is and a second
// run takes V8 precise coverage per test (it would starve Vitest's own
// report), converted by the project's ast-v8-to-istanbul (VitestPerTest).
func vitestCollector(c *JSCollector, p *plan) error {
	v8, version, err := VitestPerTest(p.dir, c.Root)
	if err != nil {
		return err
	}
	c.V8, c.Tool = v8, VitestFootprintTool(version, v8)
	config, write := VitestHookFiles(c.Files, p.dir, react.VitestUserConfig(p.dir), v8)
	p.setup(func() error { return c.Files.Install(write) })
	bin := append(react.NodeBin(p.dir, c.Root, "vitest"), "run", "--config", config, "--root", p.dir)
	c.Rerun = append(append([]string(nil), bin...), VitestRerunArgs(v8)...)
	if v8 {
		p.steps = append(p.steps,
			step{argv: append(append([]string(nil), c.Rerun...), "--reporter=dot"), env: []string{"CI=true"}, optional: true},
			step{argv: append(c.Converter(), c.Files.Raw, c.Files.Converted), optional: true})
		return nil
	}
	run := &p.steps[0]
	reporter, _ := NodeReporter("vitest", p.results)
	run.argv = append(append(append([]string(nil), bin...), reporter...), VitestIstanbulArgs(p.covDir())...)
	return nil
}

// Build reads the hooks' files, reruns alone each test the hooks could not
// attribute (concurrent: Vitest flags it, Jest runs it without the hooks,
// so it is missing), and merges everything.
func (c *JSCollector) Build() (*footprint.Doc, error) {
	dir := c.Files.Raw
	if c.V8 {
		dir = c.Files.Converted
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
	if c.Final != "" && fileExists(c.Final) {
		final = c.Final
	}
	return footprint.BuildJS(footprint.JSInput{Root: c.Root, Module: ModuleRel(c.Root, c.Dir), Tool: c.Tool,
		Main: main, Fallback: fallback, CoverageFinal: final})
}

func fileExists(path string) bool { _, err := os.Stat(path); return err == nil }

// unattributed is the concurrent tests the hooks flagged plus the results'
// tests (not skipped) the hooks never saw.
func (c *JSCollector) unattributed(main []*footprint.JSRaw) []footprint.JSTest {
	out := footprint.Concurrent(main)
	seen := map[string]bool{}
	for _, list := range footprint.JSTestIDs(main, discover.Resolve(c.Root)) {
		for _, id := range list {
			seen[id] = true
		}
	}
	if c.Results == nil {
		return out
	}
	run, err := c.Results()
	if err != nil {
		return out
	}
	for _, k := range run.Cases {
		if k.Parent || k.Status == testresult.Skip || k.File == "" || seen[k.ID] {
			continue
		}
		out = append(out, footprint.JSTest{File: filepath.Join(discover.Resolve(c.Root), filepath.FromSlash(k.File)),
			Names: append(append([]string(nil), k.Suite...), k.Name)})
	}
	return out
}

// alone reruns one test by itself (its file, a name pattern) into its own
// fallback dir: Vitest through the hook; Jest, which runs concurrent tests
// without hooks, as the coverage of the test alone minus that of its file
// with no test selected.
func (c *JSCollector) alone(i int, t footprint.JSTest) ([]*footprint.JSRaw, error) {
	out := filepath.Join(c.Files.Fallback, strconv.Itoa(i))
	if err := os.MkdirAll(out, 0o777); err != nil {
		return nil, err
	}
	name := t.Full
	if t.Names != nil {
		name = strings.Join(t.Names, " ")
	}
	run := func(pattern, cov string) {
		argv := append(append([]string(nil), c.Rerun...), "-t", pattern)
		if c.Runner == "jest" {
			argv = append(argv, "--coverageDirectory="+cov, "--runTestsByPath", t.File)
		} else {
			if !c.V8 {
				argv = append(argv, "--coverage.reportsDirectory="+cov)
			}
			argv = append(argv, t.File)
		}
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir = c.Dir
		cmd.Env = append(os.Environ(), "CI=true", footprint.JSOutEnv+"="+out)
		cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
		_ = cmd.Run() // a failing test still leaves its footprint
	}
	run("(^| )"+regexp.QuoteMeta(name)+"$", filepath.Join(out, "coverage"))
	if c.Runner == "jest" {
		run("a^", filepath.Join(out, "baseline")) // matches no test: module load time only
		raw, err := footprint.JSRawFromReports(t, filepath.Join(out, "coverage", "coverage-final.json"),
			filepath.Join(out, "baseline", "coverage-final.json"))
		if err != nil {
			return nil, fmt.Errorf("the rerun of %s: %v", name, err)
		}
		return []*footprint.JSRaw{raw}, nil
	}
	if c.V8 {
		convert := c.Converter()
		conv := exec.Command(convert[0], append(convert[1:], out, filepath.Join(out, "converted"))...)
		conv.Dir = c.Dir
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
