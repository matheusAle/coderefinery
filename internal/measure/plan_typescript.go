package measure

// The JS/TS plan: `npm test` with Vitest, Jest or Mocha and a JUnit
// reporter, Istanbul branch coverage (Vitest's provider, Jest's babel, c8),
// and with --per-test the footprint collector of docs/design-footprints.md
// §8 on the same run; node:test runs its own junit and lcov reporters.
// The module of a file is the nearest package.json; a file with none is
// left unmeasured (bug 2 of docs/design-cli.md §6). Runs never collect
// copies under .coderefinery (design-cli §3.7).

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/matheusAle/coderefinery/internal/coverage"
	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/react"
	"github.com/matheusAle/coderefinery/internal/testplan"
	"github.com/matheusAle/coderefinery/internal/testrun"
)

func init() { Register(typescript{}) }

type typescript struct{}

func (typescript) Name() string { return "typescript" }

func (typescript) Markers() []string { return testplan.Markers["typescript"] }

// ModuleOf is the nearest package.json up to the root; a source file with
// none (a stray script in a Java site dir) is not measured.
func (typescript) ModuleOf(root, file string) (string, string) {
	if dir := testplan.Nearest(file, "package.json", root); dir != "" {
		return dir, ""
	}
	return "", "no package.json above it"
}

// jsIgnore is the glob of coderefinery's own dir for the runners' discovery.
const jsIgnore = ".coderefinery/**"

func (typescript) Plan(env Env) (*Plan, error) {
	dir := env.Module.Dir
	if script, ok := npmTestScript(dir); ok && isNodeTest(script) {
		return nodeTestPlan(env, script), nil
	}
	mp := testrun.PlanModule(env.Root, "typescript", dir, env.Module.Files, env.Out, env.Level.Coverage, env.Level.PerTest)
	p := fromTestrun(env, mp)
	if p.Hint != "" {
		return p, nil
	}
	p.Toolchain = nodeToolchain(dir, env.Root, p.Tool)
	p.Inputs = lockfiles(env.Root, dir)
	run := &p.Steps[0]
	switch p.Tool {
	case "jest":
		wrapper := filepath.Join(env.Out, "jest-junit-reporter.cjs")
		junit := testrun.NodeModule(dir, env.Root, "jest-junit")
		run.Argv = jestReporterArgs(run.Argv, wrapper)
		ignore, projects, err := jestIgnorePatterns(dir, env.Root)
		if err != nil {
			p.Hint = err.Error()
			return p, nil
		}
		prepare := p.Prepare
		if user := jestUserConfig(dir); projects > 1 && user != "" {
			// C1: the CLI list would replace every project's own; a generated
			// config appends .coderefinery to each project's list instead.
			generated := filepath.Join(env.Out, "jest-projects.config.cjs")
			run.Argv = append(run.Argv, "--config="+generated)
			p.Prepare = func() error {
				if err := prepare(); err != nil {
					return err
				}
				if err := writeJestWrapper(wrapper, junit); err != nil {
					return err
				}
				return os.WriteFile(generated, []byte(testrun.JestProjectsConfig(user, dir)), 0o666)
			}
		} else {
			for _, pat := range ignore {
				run.Argv = append(run.Argv, "--testPathIgnorePatterns="+pat)
			}
			p.Prepare = func() error {
				if err := prepare(); err != nil {
					return err
				}
				return writeJestWrapper(wrapper, junit)
			}
		}
		p.Mutate = nodeMutate(p.Tool, env.Module.Rel, func(argv []string) []string {
			_ = writeJestWrapper(wrapper, junit) // a later measure may carry the results and skip Prepare
			return jestReporterArgs(argv, wrapper)
		})
	case "vitest":
		run.Argv = append(run.Argv, "--exclude="+jsIgnore)
		p.Mutate = nodeMutate(p.Tool, env.Module.Rel, nil)
	case "mocha":
		run.Argv = append(run.Argv, "--ignore="+jsIgnore)
		p.Mutate = nodeMutate(p.Tool, env.Module.Rel, nil)
	}
	if env.Level.Coverage && mp.Coverage != "" {
		report := mp.Coverage
		p.Coverage = func() (*Coverage, error) {
			files, ran, err := footprint.ReadIstanbulReport(report, env.Root)
			if err != nil {
				return nil, err
			}
			return coverageOf("istanbul ("+p.Tool+")", footprint.GranBranch, files, ran), nil
		}
	}
	if env.Level.PerTest && p.Footprints == nil {
		p.Note = p.Tool + " has no per-test collector (Jest and Vitest have one): level 0 data only"
	}
	if p.Footprints != nil {
		p.Select = func(keys, files []string) { nodeSelect(p, env, keys, files) }
	}
	return p, nil
}

// jestReporterArgs points --reporters=jest-junit at the wrapper.
func jestReporterArgs(argv []string, wrapper string) []string {
	out := append([]string(nil), argv...)
	for i, a := range out {
		if a == "--reporters=jest-junit" {
			out[i] = "--reporters=" + wrapper
		}
	}
	return out
}

func writeJestWrapper(path, junit string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(testrun.JestJUnitWrapper(junit)), 0o666)
}

// jestUserConfig is the config file Jest loads in dir (a script's --config
// is not looked for), "" when there is none or it is TypeScript.
func jestUserConfig(dir string) string {
	for _, name := range []string{"jest.config.js", "jest.config.cjs", "jest.config.mjs", "jest.config.json"} {
		if discover.IsFile(filepath.Join(dir, name)) {
			return filepath.Join(dir, name)
		}
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		var pkg struct {
			Jest json.RawMessage `json:"jest"`
		}
		if json.Unmarshal(raw, &pkg) == nil && len(pkg.Jest) > 0 {
			return filepath.Join(dir, "package.json")
		}
	}
	return ""
}

// jestIgnorePatterns is the first project's resolved testPathIgnorePatterns
// plus .coderefinery (Jest's CLI list replaces the config's), and how many
// projects the config has.
func jestIgnorePatterns(dir, root string) ([]string, int, error) {
	show, err := react.JestShowConfig(dir, root)
	if err != nil {
		return nil, 0, err
	}
	var sc struct {
		Configs []struct {
			TestPathIgnorePatterns []string `json:"testPathIgnorePatterns"`
		} `json:"configs"`
	}
	if err := json.Unmarshal(show, &sc); err != nil || len(sc.Configs) == 0 {
		return nil, 0, fmt.Errorf("cannot read jest --showConfig in %s", dir)
	}
	// anchored: Jest matches absolute paths, and a mutation worker lives under .coderefinery
	return append(sc.Configs[0].TestPathIgnorePatterns, `<rootDir>/\.coderefinery/`), len(sc.Configs), nil
}

// nodeMutate is `npm test` with the runner's JUnit reporter writing to the
// worker's results file, narrowed to the test files of the selected ids
// (module-relative; Jest takes regexps). The files go before the reporter
// options: Jest's array options would swallow later positionals. adjust
// rewrites the argv (Jest's wrapper).
func nodeMutate(runner, rel string, adjust func([]string) []string) *MutateCommand {
	prefix := modulePrefix(rel)
	// Mocha adds positional files to its configured spec (the script's globs or
	// .mocharc's spec) instead of replacing it: a file cannot narrow it, so
	// every Mocha mutant runs the whole suite.
	selects := runner != "mocha"
	return &MutateCommand{Tool: runner, Selects: selects, Command: func(_, results string, tests []string) testplan.Command {
		args, env := testrun.NodeReporter(runner, results)
		argv := []string{"npm", "test", "--"}
		seen := map[string]bool{}
		for _, id := range tests {
			if !selects {
				break
			}
			file, _, _ := strings.Cut(id, "::")
			file = strings.TrimPrefix(file, prefix)
			if file == "" || seen[file] {
				continue
			}
			seen[file] = true
			if runner == "jest" {
				file = regexp.QuoteMeta(file)
			}
			argv = append(argv, file)
		}
		argv = append(argv, args...)
		if adjust != nil {
			argv = adjust(argv)
		}
		return testplan.Command{Argv: argv, Env: env}
	}}
}

// nodeToolchain is node's version and the runner's.
func nodeToolchain(dir, root, runner string) string {
	parts := []string{}
	if out, err := exec.Command("node", "--version").Output(); err == nil {
		parts = append(parts, "node "+strings.TrimSpace(string(out)))
	}
	if pkg := testrun.NodeModule(dir, root, runner); pkg != "" {
		parts = append(parts, runner+" "+packageVersion(pkg))
	}
	return strings.Join(parts, "; ")
}

func packageVersion(pkgDir string) string {
	raw, err := os.ReadFile(filepath.Join(pkgDir, "package.json"))
	if err != nil {
		return ""
	}
	var pkg struct{ Version string }
	_ = json.Unmarshal(raw, &pkg)
	return pkg.Version
}

// lockfiles are the package-manager lockfiles and workspace manifests
// between the module dir and the root (a workspace root's lockfile pins the
// module's dependencies).
func lockfiles(root, dir string) []string {
	var out []string
	for cur := filepath.Dir(dir); len(cur) >= len(root); cur = filepath.Dir(cur) {
		for _, name := range []string{"package-lock.json", "pnpm-lock.yaml", "yarn.lock", "bun.lockb", "pnpm-workspace.yaml", "package.json"} {
			if p := filepath.Join(cur, name); fileExists(p) {
				out = append(out, p)
			}
		}
		if cur == root || filepath.Dir(cur) == cur {
			break
		}
	}
	return out
}

func npmTestScript(dir string) (string, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return "", false
	}
	var pkg struct{ Scripts map[string]string }
	if json.Unmarshal(raw, &pkg) != nil {
		return "", false
	}
	s, ok := pkg.Scripts["test"]
	return s, ok
}

// isNodeTest is a test script that is `node ... --test ...`.
func isNodeTest(script string) bool {
	f := strings.Fields(script)
	if len(f) == 0 || filepath.Base(f[0]) != "node" {
		return false
	}
	for _, a := range f[1:] {
		if a == "--test" {
			return true
		}
	}
	return false
}

// nodeTestPlan runs the script's `node --test` with the junit reporter and,
// with coverage, the lcov reporter (V8 line coverage: node reports V8
// ranges, not branch arms). No per-test collector.
func nodeTestPlan(env Env, script string) *Plan {
	p := &Plan{Tool: "node", Results: filepath.Join(env.Out, "results.xml")}
	if strings.ContainsAny(script, "&|;$`<>") {
		p.Hint = fmt.Sprintf("cannot add a JUnit reporter to npm test (%q): pass --test-command", script)
		return p
	}
	version, _ := exec.Command("node", "--version").Output()
	p.Toolchain = "node " + strings.TrimSpace(string(version))
	p.Inputs = lockfiles(env.Root, env.Module.Dir)
	fields := strings.Fields(script)
	reporters := []string{"--test-reporter=junit", "--test-reporter-destination=" + p.Results,
		"--test-reporter=spec", "--test-reporter-destination=stderr"}
	lcov := filepath.Join(env.Out, "coverage", "lcov.info")
	argv := append([]string{"node"}, reporters...)
	if env.Level.Coverage {
		argv = append(argv, "--experimental-test-coverage", "--test-reporter=lcov", "--test-reporter-destination="+lcov)
		prefix := modulePrefix(env.Module.Rel)
		p.Coverage = func() (*Coverage, error) { return loadNodeLcov(lcov, env.Module.Dir, prefix) }
	}
	p.Steps = []Step{{Argv: append(argv, fields[1:]...)}}
	p.Prepare = func() error { return os.MkdirAll(filepath.Dir(lcov), 0o777) }
	p.Mutate = &MutateCommand{Tool: "node", Command: func(_, results string, _ []string) testplan.Command {
		return testplan.Command{Argv: append([]string{"node", "--test-reporter=junit", "--test-reporter-destination=" + results}, fields[1:]...)}
	}}
	if env.Level.PerTest {
		p.Note = "node:test has no per-test collector: level 0 data only"
	}
	return p
}

// loadNodeLcov reads node's lcov report: lines and its BRDA branch counts
// per line (V8 ranges, not named arms; lcovFile), paths relative to the
// module dir, test files left out.
func loadNodeLcov(path, dir, prefix string) (*Coverage, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lcov := coverage.ParseLcov(string(raw))
	cov := &Coverage{Tool: "node --experimental-test-coverage", Granularity: footprint.GranLine, Files: map[string]*CoverageFile{},
		Note: "node:test reports V8 ranges, not branch arms: branch counts per line"}
	for _, key := range lcov.Keys {
		rel := filepath.ToSlash(key)
		if filepath.IsAbs(key) {
			r, ok := discover.RelativeTo(discover.Resolve(key), discover.Resolve(dir))
			if !ok {
				continue
			}
			rel = r
		}
		rel = prefix + rel
		if discover.IsTestFile(rel) || strings.Contains("/"+rel, "/node_modules/") {
			continue
		}
		cov.Files[rel] = lcovFile(lcov.Records[key])
	}
	return cov, nil
}
