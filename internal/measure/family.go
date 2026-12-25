package measure

// The runner families of a measure call (docs/design-monorepo.md §5,
// §13.6): one plan per family, built from the call's invocation. A family
// plan is a Plan (plan.go), in four parts:
//
//   - Check: building the plan probes the tools and plugins the run needs; a
//     missing one is Plan.Hint, the one-line install hint (exit 2, nothing
//     runs), or a Plan.Missing layer when only that layer cannot be had.
//   - Prepare: Plan.Prepare writes the generated files (configs, wrappers,
//     init scripts, plugins) and clears the stale outputs of an earlier run.
//     Building a plan never writes a file.
//   - Steps: one or more argv, each with its env and stdout sink: the user's
//     command wrapped (its words first and kept, measure's after them or
//     through a generated config wrapping the user's), then any run the
//     level needs (Vitest's footprint run and its converter).
//   - Collect: Plan.Collect copies the reports a tool writes elsewhere
//     (Maven and Gradle build dirs) and aggregates per-test profiles (Rust);
//     Plan.LoadResults, or the default reader, rebases ids onto the root.
//
// The readers (Plan.Coverage, Plan.Footprints) and the input-hash parts
// (Plan.Toolchain, Plan.Inputs) complete it, built with the readers and
// flag builders of plan_*.go and internal/testrun.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/mutate"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testplan"
)

// CommandLang is the language of an opaque command's module
// (design-monorepo §11.1).
const CommandLang = runner.Opaque

// Family builds one runner family's plan for a call. inv.Argv reaches it
// without its leading K=V assignments, which familyPlan puts in front of
// every step's env.
type Family func(inv runner.Invocation, level Level, sel runner.Selection) *Plan

// families are the wrapped runners, by runner.Runner.Name; an unrecognised
// command gets the env contract (opaquePlan).
var families = map[string]Family{
	"vitest": vitestPlan, "jest": jestPlan, "mocha": mochaPlan, "node --test": nodeTestFamily,
	"pytest":  pytestPlan,
	"go test": goTestPlan, "kaocha": kaochaPlan,
	"mvn": javaWrapPlan, "gradle": javaWrapPlan,
	"cargo test": rustWrapPlan, "cargo nextest": rustWrapPlan,
}

// invocationPlan is the plan of inv at level with the mutant command of
// its family (callMutate): what a job runs.
func invocationPlan(inv runner.Invocation, level Level) *Plan {
	p := familyPlan(inv, level, runner.Selection{})
	if p.Hint == "" {
		p.Mutate = callMutate(inv)
		if level.PerTest && p.Footprints == nil && p.Missing[store.Footprints] == "" && p.Note == "" {
			p.Note = "no per-test footprints for " + inv.Runner.Name + " yet: level 0 data only"
		}
	}
	return p
}

// familyPlan is the plan of inv's runner family at level, narrowed to sel.
// The generic Check comes first: a command whose program is not found
// cannot run (exit 2).
func familyPlan(inv runner.Invocation, level Level, sel runner.Selection) *Plan {
	_, rest := runner.SplitAssignments(inv.Argv)
	if len(rest) == 0 {
		return &Plan{Results: inv.Results, Hint: "the command after -- is only assignments: name the test command"}
	}
	if hint := programHint(rest[0], inv.Dir); hint != "" {
		return &Plan{Results: inv.Results, Hint: hint}
	}
	return buildFamily(inv, level, sel)
}

// buildFamily is the family's plan without the generic Check: the leading
// assignments go in front of every step's env, the inputs are the family's.
func buildFamily(inv runner.Invocation, level Level, sel runner.Selection) *Plan {
	assigns, rest := runner.SplitAssignments(inv.Argv)
	inv.Argv = append([]string(nil), rest...)
	build, ok := families[inv.Runner.Name]
	if !ok {
		build = opaquePlan
	}
	p := build(inv, level, sel)
	if p.Results == "" {
		p.Results = inv.Results
	}
	p.Inputs = familyInputs(inv.Runner.Name, inv.Root, inv.Dir) // the carry of other suites recomputes the same
	if len(assigns) > 0 {
		for i := range p.Steps {
			p.Steps[i].Env = append(append([]string(nil), assigns...), p.Steps[i].Env...)
		}
	}
	return p
}

// programHint is the Check every command gets: its program is found on
// PATH, or (a path) relative to the project dir.
func programHint(prog, dir string) string {
	if strings.ContainsRune(prog, filepath.Separator) {
		path := prog
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return ""
		}
		return prog + " is not found in the project dir: check the command after --"
	}
	if _, err := exec.LookPath(prog); err != nil {
		return prog + " is not installed or not on PATH: install it, or check the command after --"
	}
	return ""
}

// familyInputs are the files outside the project dir a family's runs
// depend on (Plan.Inputs, folded into the input hash): lockfiles and
// workspace manifests above a JS project, go.work above a Go one, parent
// POMs, Cargo path dependencies. The carry of other suites recomputes them
// from the suite's runner (callhash.go).
func familyInputs(runnerName, root, dir string) []string {
	switch runnerName {
	case "vitest", "jest", "mocha", "node --test":
		return lockfiles(root, dir)
	case "go test":
		return goWorkInputs(root, dir)
	case "mvn", "gradle":
		return parentPOMs(root, dir)
	case "cargo test", "cargo nextest":
		return rustPathDeps(dir)
	}
	return nil
}

// projectRel is the invocation's project dir relative to the root ("."
// at the root).
func projectRel(inv runner.Invocation) string {
	rel, ok := discover.RelativeTo(discover.Resolve(inv.Dir), discover.Resolve(inv.Root))
	if !ok || rel == "" {
		return "."
	}
	return rel
}

// callEnv is the Env the readers take for a call's invocation
// (loadResults: ids rebased from the project dir).
func callEnv(inv runner.Invocation, level Level) Env {
	return Env{Root: inv.Root, Module: Module{Lang: inv.Runner.Lang, Dir: inv.Dir, Rel: projectRel(inv)},
		Out: filepath.Dir(inv.Results), Level: level}
}

// opaquePlan runs a command no family wraps as given, with the env
// contract (design-monorepo §5.4): its variables added to the command's
// env, the coverage it wrote to the coverage dir read back
// (LoadCoverageDir); no footprints, no trimming.
func opaquePlan(inv runner.Invocation, level Level, sel runner.Selection) *Plan {
	contractDir := ""
	if level.Coverage {
		contractDir = inv.CoverageDir
	}
	run := Step{Argv: inv.Argv, Env: runner.Contract(inv.Results, contractDir, sel.Tests)}
	p := &Plan{Steps: []Step{run}, Results: inv.Results, Prepare: func() error { return os.MkdirAll(inv.CoverageDir, 0o777) }}
	if level.Coverage {
		root, rel, dir := inv.Root, projectRel(inv), inv.CoverageDir
		p.Coverage = func() (*Coverage, error) { return LoadCoverageDir(root, rel, dir) }
	}
	if level.PerTest {
		p.Note = "an opaque command has no per-test footprints: level 0 data only"
	}
	return p
}

// callRaw is a call's raw-output dir (design-monorepo §13.6, frozen in P2):
// .coderefinery/work/raw/<lang>/<project slug>/<suite>/.
func callRaw(root, lang, project, suite string) string {
	return filepath.Join(store.Dir(root), store.WorkDirName, "raw", filepath.FromSlash(Slug(lang, project)), suite)
}

// callInvocation is the call's command recognised, run from the project
// dir, writing under its raw dir.
func callInvocation(root string, c *Call) runner.Invocation {
	r, _ := runner.Recognise(c.Command)
	raw := callRaw(root, r.Lang, c.Project, c.Suite)
	return runner.Invocation{Runner: r, Argv: append([]string(nil), c.Command...), Root: root,
		Dir: filepath.Join(root, filepath.FromSlash(c.Project)), Results: filepath.Join(raw, "results"),
		CoverageDir: filepath.Join(raw, "coverage")}
}

// selects are the families whose plan narrows a run to the selected
// tests; Mocha adds files to its spec and an opaque command may ignore
// $CODEREFINERY_TESTS, so their mutants run the whole suite.
var selects = map[string]bool{"vitest": true, "jest": true, "node --test": true, "pytest": true, "go test": true,
	"kaocha": true, "mvn": true, "gradle": true, "cargo test": true, "cargo nextest": true}

// schemataRunners are the runners the mutants schemata engine builds
// (internal/mutate schemata.go): their mutate command carries the call.
var schemataRunners = map[string]bool{"go test": true, "cargo test": true, "cargo nextest": true}

// callMutate is how a mutation worker runs the call (design-monorepo
// §5.5): the call's own command wrapped by its family at level 0 and
// narrowed to the covering tests, from the worker's mirror of the project
// dir. The command lives only in this process; nothing is persisted.
func callMutate(inv runner.Invocation) *MutateCommand {
	rel := projectRel(inv)
	real := familyPlan(inv, Level{}, runner.Selection{})
	var pyRoots []string // P3: the worker's import roots shadow editable installs
	if inv.Runner.Lang == "python" {
		pyRoots = mutate.PythonImportRoots(inv.Root)
	}
	goJSON := len(real.Steps) > 0 && real.Steps[0].Stdout != ""
	var call *testplan.Call
	if schemataRunners[inv.Runner.Name] {
		env, argv := runner.SplitAssignments(inv.Argv)
		call = &testplan.Call{Runner: inv.Runner.Name, Argv: argv, Env: env}
	}
	return &MutateCommand{Tool: real.Tool, GoJSON: goJSON, Selects: selects[inv.Runner.Name], Call: call,
		Command: func(dir, results string, tests []string) testplan.Command {
			w := inv
			w.Dir, w.Root = dir, workerRoot(dir, rel)
			if results == "" { // go test -json on stdout
				results = filepath.Join(w.Root, store.DirName, "results")
			}
			w.Results, w.CoverageDir = results, filepath.Join(filepath.Dir(results), "call")
			p := familyPlan(w, Level{}, runner.Selection{Tests: tests})
			if p.Hint != "" || len(p.Steps) == 0 {
				return testplan.Command{Argv: []string{"sh", "-c", "echo " + testplan.ShellQuote("coderefinery: "+p.Hint) + " >&2; exit 2"}}
			}
			run := p.Steps[0] // level 0 is one step in every family
			argv := run.Argv
			if inv.Runner.Name == "mvn" {
				argv = mavenFailsTheRun(argv)
			}
			env := append([]string(nil), run.Env...)
			if pyRoots != nil {
				env = mutate.PythonWorkerEnv(env, w.Root, pyRoots, pytestPythonPath(inv.Runner))
			}
			if inv.Runner.Lang == "rust" {
				// each worker builds into its own target dir: a shared one would
				// let parallel workers run each other's mutant
				env = append(env, "CARGO_TARGET_DIR="+filepath.Join(dir, "target"))
			}
			return testplan.Command{Argv: argv, Env: env, Prepare: p.Prepare, Collect: p.Collect}
		}}
}

// mavenFailsTheRun drops the plan's -Dmaven.test.failure.ignore=true: a
// mutant's verdict reads the run's exit (0 survives), and the flag, which
// keeps a measured run going to its report and its integration tests, makes
// every mutant exit 0.
func mavenFailsTheRun(argv []string) []string {
	out := make([]string, 0, len(argv))
	for _, a := range argv {
		if a != "-Dmaven.test.failure.ignore=true" {
			out = append(out, a)
		}
	}
	return out
}

// workerRoot is the worker's root of a worker dir that mirrors the project
// dir rel.
func workerRoot(dir, rel string) string {
	if rel == "." {
		return dir
	}
	return strings.TrimSuffix(filepath.Clean(dir), string(filepath.Separator)+filepath.FromSlash(rel))
}
