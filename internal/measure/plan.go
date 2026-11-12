// Package measure is `coderefinery measure` (docs/design-cli.md §2.2): run
// a suite's tests once per input state and store the results, coverage
// and per-test footprints in the store (.coderefinery/coderefinery.db).
//
// Every CLI measure is a call (docs/design-monorepo.md §4, call.go): one
// (project, suite) and the test command after --, wrapped by its runner's
// family (family.go), whose plan is the Plan below. The module path that
// groups files into modules and runs each language's default command is
// what diff still measures with, until R1 and R3 delete it.
//
// # The per-language plan contract
//
// One Language per language, in internal/measure/plan_<lang>.go, registered
// with Register from an init func. measure owns everything around it:
// selecting files, grouping them into modules (Markers), input hashing and
// reuse, running the steps with no transaction open, parsing, writing the
// store atomically per module, exit codes, --plan, --json. A plan only says
// what to run and how to read what ran:
//
//  1. Detection: Name (discover.LanguageOf's name) and Markers (the module of
//     a source file is the nearest dir, up to the root, holding a marker; the
//     root when none).
//  2. The test command with its reporter, coverage and footprint collection:
//     Plan.Steps run in Module.Dir; the JUnit XML (or go test -json captured
//     through Step.Stdout) lands at Plan.Results; Plan.Coverage reads the
//     coverage the steps wrote; with Level.PerTest, Plan.Footprints reads the
//     per-test footprints (the same run: "footprints instead of the plain run").
//  3. The mutant test command: Plan.Mutate (internal/mutate runs it in its
//     workers and attributes kills from the report).
//  4. Input-hash inputs: measure hashes every file under Module.Dir, the root
//     files of config measure.inputs, Plan.Inputs (files outside the module
//     dir the run depends on: a workspace root's lockfile, local path
//     dependencies) and Plan.Toolchain (the tool versions line). Equal hash,
//     layer, producer and options ⇒ the stored run is carried, nothing runs.
//  5. Raw output locations: everything a plan writes goes under Env.Out,
//     <root>/.coderefinery/work/raw/<lang>[/<slug>], which measure creates
//     before Prepare and clears (store.ClearWork) at the start of each measure
//     and, unless --keep-raw, at its end. Reports a tool insists on writing
//     elsewhere are copied into Out by Plan.Collect.
//
// Plan must not run tests or write files: it may probe tools (versions,
// installed plugins); setup writes (collector plugins, generated configs) go
// in Plan.Prepare, which --plan never calls. A missing tool or plugin is
// Plan.Hint (exit 2, one line naming what to install; other modules are still
// measured), never an error; an error from Plan is an internal failure.
//
// Paths in Coverage and footprint.Doc are repo-relative POSIX paths (relative
// to Env.Root); test ids are internal/testresult canonical ids, also
// repo-relative. measure drops files and tests under .coderefinery/.
//
// plan_python.go is the reference implementation.
package measure

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/store"
	"github.com/matheusAle/coderefinery/internal/testplan"
	"github.com/matheusAle/coderefinery/internal/testresult"
)

// Language is one language's measure plan (see the package comment).
type Language interface {
	// Name is the language as discover.LanguageOf names it (python, go,
	// typescript, java, rust, clojure).
	Name() string
	// Markers are the project marker file names, in lookup order.
	Markers() []string
	// Plan decides how one module is measured at env.Level.
	Plan(env Env) (*Plan, error)
}

// ModuleFinder is an optional Language hook deciding a source file's
// module. Without it the module is the nearest dir (up to the root) holding
// one of Markers, else the root. Return dir "" to leave the file
// unmeasured: note (one line, e.g. "no package.json above web/stray.js")
// is printed and recorded as not measured, never a module failure (bug 2 of
// design-cli §6). The Rust plan returns the cargo workspace root (bug 4).
type ModuleFinder interface {
	ModuleOf(root, file string) (dir, note string)
}

// Env is what a plan is built for.
type Env struct {
	Root    string // absolute project root
	Module  Module
	Out     string // absolute raw-output dir of this module (see the package comment, item 5)
	Level   Level
	Verbose bool
}

// Module is one project to measure: a directory and a language.
type Module struct {
	Lang  string
	Dir   string   // absolute
	Rel   string   // relative to the root, "." at the root (store.Module.Dir)
	Files []string // the selected source files inside it, absolute, sorted
	// Sources are the module's source files a whole-project measure selects
	// (Files' superset), absolute, sorted; nil means Files. What coverage
	// covers: the run key does not depend on the selection, so a
	// file-scoped measure stores the whole module's coverage.
	Sources []string
}

// sources is Sources, else Files.
func (m Module) sources() []string {
	if m.Sources != nil {
		return m.Sources
	}
	return m.Files
}

// Level is what measure asked for: line + branch coverage (false with
// --no-coverage) and, with --per-test, per-test footprints instead of the
// plain run. One type with the runner families' (runner.Level).
type Level = runner.Level

// Plan is how one module is measured.
type Plan struct {
	// Tool is the runner (pytest, go, vitest, jest, mocha, surefire, gradle,
	// nextest, kaocha), recorded on the module and its runs and passed to
	// testresult.Load as the format hint.
	Tool string
	// Hint, when set, means the module cannot be measured: one line naming
	// what to install or pass. Nothing runs; the module gets an error run.
	Hint string
	// Steps run in order in Module.Dir, once per --repeat. A non-optional
	// step's non-zero exit marks the module failed (exit 2) but its data is
	// still parsed and stored.
	Steps []Step
	// Results is where the reporter writes JUnit XML (a file, or a dir of
	// TEST-*.xml) or go test -json (through Step.Stdout), under Env.Out.
	Results string
	// LoadResults overrides how the results are read; nil means
	// testresult.Load(Results, Module.Dir, Tool) rebased to Module.Rel. It
	// returns repo-relative canonical ids (e.g. nextest results split per
	// workspace package). Optional.
	LoadResults func() (*testresult.Run, error)
	// Prepare writes setup files under Env.Out (collector plugins, generated
	// configs). Called once before the steps; never by --plan. Optional.
	Prepare func() error
	// Collect runs after each repetition's steps: it copies reports the tool
	// wrote elsewhere (target/surefire-reports, nextest's junit.xml) into
	// Env.Out. Optional.
	Collect func() error
	// Coverage reads the module's coverage after the last repetition; nil
	// when Level.Coverage is false. An error leaves the module without a
	// coverage run (note, exit 2).
	Coverage func() (*Coverage, error)
	// Footprints reads the per-test footprints (Level.PerTest). nil when the
	// language has no collector: measure stores level 0 data and a note.
	Footprints func() (*footprint.Doc, error)
	// Inputs are extra input-hash files outside Module.Dir (absolute).
	Inputs []string
	// Toolchain is the versions line folded into the input hash, e.g.
	// "python 3.12.3; coverage 7.6; pytest-cov 5.0".
	Toolchain string
	// Note is how the plan degraded (one line), stored on its runs.
	Note string
	// Missing are the layers of the asked level this module cannot have,
	// each with its one-line reason (what to install or upgrade): the rest
	// is measured, each missing layer is stored as an error run carrying
	// the reason (assay and refine print it where they cannot judge), and
	// a missing layer never fails the module. The reasons are folded into
	// the input hash, so fixing the cause re-measures the module.
	Missing map[store.Layer]string
	// Mutate is the mutant test command; nil when the language cannot run
	// attributed mutant tests.
	Mutate *MutateCommand
	// Select narrows the steps to some tests (impact mode, measure --base):
	// the canonical ids keys and every test of the head test files files
	// (repo-relative). A superset is fine (the run's tests are not carried).
	// nil when the plan cannot select: the whole module runs. Optional.
	Select func(keys, files []string)
}

// missing records a layer the module cannot have (Plan.Missing).
func (p *Plan) missing(l store.Layer, why string) {
	if p.Missing == nil {
		p.Missing = map[store.Layer]string{}
	}
	p.Missing[l] = why
}

// missingLayers is Plan.Missing's layers, shallowest first.
func (p *Plan) missingLayers() []store.Layer {
	out := make([]store.Layer, 0, len(p.Missing))
	for l := range p.Missing {
		out = append(out, l)
	}
	sort.Slice(out, func(a, b int) bool { return layerRank[out[a]] < layerRank[out[b]] })
	return out
}

// Step is one command of a plan.
type Step struct {
	Argv     []string // the argument vector; nil for Shell
	Shell    string   // a /bin/sh -c command (config measure.test-command)
	Env      []string // extra KEY=VALUE
	Stdout   string   // capture stdout into this file (go test -json); the test output is echoed to stderr
	Optional bool     // a report step: its failure does not fail the module
}

// Display is the step as printed by --plan and --verbose.
func (s Step) Display() string {
	if s.Argv == nil {
		return testplan.Command{Shell: s.Shell, Env: s.Env}.Display()
	}
	return testplan.Command{Argv: s.Argv, Env: s.Env}.Display()
}

// MutateCommand is how internal/mutate tests one mutant of the module in a
// worker (docs/design-cli.md §3.7): Command builds the test command for the
// worker's mirror of Module.Dir, with the reporter writing to results.
type MutateCommand struct {
	Tool string // the report's format hint for testresult.Load
	// Command is the command to run in dir (the worker's mirror of
	// Module.Dir); results is the absolute report path inside the worker,
	// ignored when GoJSON, ReportFile or ReportDir say where the report is.
	// tests narrows the run to those canonical test ids when Selects.
	Command    func(dir, results string, tests []string) testplan.Command
	GoJSON     bool   // the report is go test -json on stdout
	ReportFile string // the tool writes its JUnit file here, relative to dir (nextest)
	ReportDir  string // the tool writes TEST-*.xml here, relative to dir (Surefire)
	Selects    bool   // Command honours tests
}

// Coverage is one module's coverage as a plan reads it (the coverage layer).
type Coverage struct {
	Tool        string                   // what measured it, e.g. "coverage.py 7.6.1"
	Granularity string                   // footprint.Gran* of the files, unless a file overrides it
	Files       map[string]*CoverageFile // repo-relative POSIX path -> its coverage; test files left out
	Methods     []MethodCount            // JaCoCo / Cloverage method counters, when the tool has them
	Note        string                   // how the reader degraded (one line)
}

// CoverageFile is one source file's coverage. Units use the same ids as the
// language's footprint collector, so the coverage layer and the footprints
// share unit ordinals in the store.
type CoverageFile struct {
	Granularity string           // overrides Coverage.Granularity
	Lines       []int            // executable lines
	Hit         []int            // lines executed at least once
	Units       []footprint.Unit // every arm/block/region/probe the tool reported
	Taken       []string         // ids of the units executed
}

// MethodCount is one method's instruction counters (store.Method).
type MethodCount struct {
	File            string // repo-relative path
	Name            string
	Line            int
	Covered, Missed int
}

var (
	registryMu sync.RWMutex
	registry   = map[string]Language{}
)

// Register adds a language plan; registering a name twice panics.
func Register(l Language) {
	registryMu.Lock()
	defer registryMu.Unlock()
	name := l.Name()
	if _, dup := registry[name]; dup {
		panic(fmt.Sprintf("measure: language %q registered twice", name))
	}
	registry[name] = l
}

// Lookup is the registered plan of a language (ok = false when none).
func Lookup(name string) (Language, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	l, ok := registry[name]
	return l, ok
}

// Slug is a module's raw-output dir name below .coderefinery/work/raw: the
// language, then the module dir with / -> __, omitted at the root.
func Slug(lang, rel string) string {
	if rel == "." || rel == "" {
		return lang
	}
	return lang + "/" + strings.ReplaceAll(rel, "/", "__")
}
