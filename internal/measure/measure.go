package measure

// The measure command: select, group, plan, reuse or run, store.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/matheusAle/coderefinery/internal/config"
	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/history"
	"github.com/matheusAle/coderefinery/internal/impact"
	"github.com/matheusAle/coderefinery/internal/report"
	"github.com/matheusAle/coderefinery/internal/store"
)

// Mutants modes.
const (
	MutantsChanged = "changed"
	MutantsAll     = "all"
)

// Options is a parsed `coderefinery measure`.
type Options struct {
	Root   string // absolute
	Config config.Config
	// Call is the (project, suite) call (call.go). nil runs every module as
	// before suites: the CLI always passes a call (a bare measure exits 1),
	// diff still runs the module path until R1 and R3.
	Call             *Call
	Positionals      []string
	PerTest          bool
	Mutants          string // "", MutantsChanged, MutantsAll
	Renders          bool   // profile React renders (Vitest/Jest modules depending on react)
	Lines            []int
	IncludeUncovered bool
	Repeat           int
	Changed          bool
	// Base is --base REF: impact mode against merge-base(HEAD, REF)
	// (impact.go). BaseBundle names --base-bundle in messages; FetchBundle
	// unpacks it (the CLI wires export.ReadBundle). BaseFrom is a base the
	// caller located already (diff); it wins over Base.
	Base           string
	BaseBundle     string
	FetchBundle    impact.Fetch
	BaseFrom       *impact.Base
	Fresh          bool
	PlanOnly       bool
	TestCommand    string
	NoCoverage     bool
	MaxWorkers     int
	TimeoutFactor  float64
	MinTimeout     float64
	KeepRaw        bool
	Verbose, Quiet bool
	Tool           string // the coderefinery version recorded in the store
	Store          string // the store's file (--store resolved); "" = <root>/.coderefinery/coderefinery.db
	Stderr         io.Writer
	// Mutator is the mutate engine (wired by cmd/coderefinery); nil means
	// --mutants cannot run.
	Mutator Mutator
	// Sites lists mutation sites for --mutants --plan (wired by
	// cmd/coderefinery); nil means --plan cannot list them.
	Sites SiteLister
}

// SiteLister is the seam to internal/mutate's site discovery for --mutants
// --plan: every site of the files (repo-relative), nothing run.
type SiteLister func(root string, paths []string, noReact bool) ([]PlannedSite, error)

// PlannedSite is one mutation site.
type PlannedSite struct {
	File        string `json:"file"`
	Function    string `json:"function"` // namespace/name
	Line        int    `json:"line"`
	Start       int    `json:"start"` // UTF-8 byte offsets of the mutated text, end exclusive
	End         int    `json:"end"`
	Op          string `json:"op"` // the operator category
	Original    string `json:"original"`
	Replacement string `json:"replacement"` // "" deletes
	Mutation    string `json:"mutation"`    // as printed: "> -> >=", "delete x", a React operator's label
}

// SitesPlan is a module's mutation sites by file and function, in source
// order (--mutants --plan).
type SitesPlan struct {
	Sites int         `json:"sites"`
	Files []FileSites `json:"files"`
}

// FileSites is one file's sites.
type FileSites struct {
	File      string          `json:"file"`
	Sites     int             `json:"sites"`
	Functions []FunctionSites `json:"functions"`
}

// FunctionSites is one function's sites.
type FunctionSites struct {
	Function string        `json:"function"`
	Sites    []PlannedSite `json:"sites"`
}

// Mutator is the seam to internal/mutate (docs/design-cli.md §2.2 level 2):
// measure calls it per module once the module's real-tree runs are stored
// and nothing is open. It writes the mutants run itself.
type Mutator func(ctx context.Context, s *store.Store, req MutantsRequest) (MutantsResult, error)

// MutantsRequest is one module's mutation request.
type MutantsRequest struct {
	Root      string // absolute
	Snapshot  int64
	Module    store.Module
	InputHash string // the module's input hash (the mutants run adds its own options)
	ModuleDir string // absolute
	Files     []SourceFile
	Mode      string // MutantsChanged | MutantsAll
	Lines     []int
	// IncludeUncovered runs sites on lines no test covers.
	IncludeUncovered bool
	// From config: mutants.react false (NoReact), mutants.confirm-survivors
	// false (NoConfirmSurvivors), mutants.confirm-kills false (NoConfirmKills).
	NoReact, NoConfirmSurvivors, NoConfirmKills bool
	// TestCommand is the module path's config measure.test-command (a shell
	// command; until R1).
	TestCommand string
	// Suite is a call's suite id (store.Tx.Suite), SuiteName and CommandSHA
	// what its run options hold; 0 and "" on the module path.
	Suite                 int64
	SuiteName, CommandSHA string
	// Run ids of this snapshot's layers for the module (0 = not measured).
	Results, Coverage, Footprints int64
	MaxWorkers                    int
	TimeoutFactor, MinTimeout     float64
	WorkMaxMB                     int
	Command                       *MutateCommand
	Stderr                        io.Writer
	Verbose                       bool // --verbose: print each command and mutant
	// Impact mode (--base, --mutants=changed): only functions Changed
	// (head lines lo..hi of a file changed since the base) are mutated;
	// every other site carries its outcome from the base's mutants run of
	// the module (BaseMutants in BaseStore, 0 = none; Renames maps base
	// paths onto the head) unless a ChangedTests test (new, or in a new or
	// changed test file) kills or covers it.
	Changed      func(path string, lo, hi int) bool
	BaseStore    *store.Store
	BaseMutants  int64
	Renames      map[string]string
	ChangedTests map[string]bool
}

// SourceFile is a source file and the blob its file version is stored under.
type SourceFile struct {
	Path string // repo-relative
	Blob string
}

// MutantsResult is the stored mutants run.
type MutantsResult struct {
	RunID   int64
	Status  store.RunStatus
	Note    string // e.g. "12 killed, 3 survived, 1 uncovered" or how it degraded
	Carried bool
}

// Report is what measure did (or, with --plan, would do).
type Report struct {
	Snapshot   report.Snapshot `json:"snapshot"`
	Plan       bool            `json:"plan"`
	Verbose    bool            `json:"-"` // --plan lists each mutation site
	Modules    []ModuleReport  `json:"modules"`
	Unmeasured []Unmeasured    `json:"unmeasured"`
	// Carried are the other (project, suite) pairs a call's head snapshot
	// carries ("project suite", design-monorepo §6.1).
	Carried []string `json:"carried,omitempty"`
	// Cannot is why nothing could be measured (exit 2): every selected
	// source file is unmeasured, "" otherwise.
	Cannot string `json:"cannot,omitempty"`
	// Notes are run-wide notes (impact mode off, levels raised to the base's).
	Notes []string `json:"notes,omitempty"`
	Exit  int      `json:"-"`
}

// Module actions.
const (
	ActionRan      = "ran"
	ActionReused   = "reused"
	ActionSkipped  = "skipped"        // --changed: unchanged and nothing stored to carry
	ActionCannot   = "cannot measure" // a missing tool (Plan.Hint)
	ActionWouldRun = "would run"
	ActionWouldUse = "would reuse"
)

// ModuleReport is one module's line, or a call's.
type ModuleReport struct {
	Dir  string `json:"dir"`
	Lang string `json:"lang"`
	// Suite, Runner and Kind are a call's: its suite, the runner recognised
	// in its command as --plan prints it ("vitest (behind npx)"), its kind.
	Suite     string        `json:"suite,omitempty"`
	Runner    string        `json:"runner,omitempty"`
	Kind      string        `json:"kind,omitempty"`
	Tool      string        `json:"tool"`
	Action    string        `json:"action"`
	InputHash string        `json:"input_hash"`
	Commands  []string      `json:"commands"`
	Layers    []LayerReport `json:"layers"`
	Tests     Counts        `json:"tests"`
	Note      string        `json:"note,omitempty"`
	Mutants   *SitesPlan    `json:"mutants,omitempty"` // --mutants --plan: the sites
	Impact    *ImpactReport `json:"impact,omitempty"`  // --base: the selection
	// Lost are the layers the base snapshot held for the module that the
	// impact-mode head lacks (guardLayers): exit 2.
	Lost []store.Layer `json:"lost,omitempty"`
}

// LayerReport is one stored run of the module.
type LayerReport struct {
	Layer   store.Layer     `json:"layer"`
	Run     int64           `json:"run"`
	Status  store.RunStatus `json:"status"`
	Carried bool            `json:"carried"`
	Seconds float64         `json:"seconds"`
	Note    string          `json:"note,omitempty"`
	// Missing: the module cannot have this layer (Plan.Missing); its error
	// run carries the reason and does not fail the module.
	Missing bool `json:"missing,omitempty"`
}

// Counts are the module's test outcomes.
type Counts struct {
	Pass  int `json:"pass"`
	Fail  int `json:"fail"`
	Skip  int `json:"skip"`
	Error int `json:"error"`
	Flaky int `json:"flaky"`
}

// UsageError is a bad flag combination (exit 1).
type UsageError struct{ Msg string }

func (e *UsageError) Error() string { return e.Msg }

func (o Options) validate() error {
	switch {
	case o.PerTest && o.NoCoverage:
		return &UsageError{"--per-test needs coverage: drop --no-coverage"}
	case o.PerTest && o.TestCommand != "":
		return &UsageError{"--test-command runs level 0 and --mutants only: drop --per-test"}
	case o.Mutants != "" && o.NoCoverage && !o.IncludeUncovered:
		return &UsageError{"--mutants with --no-coverage needs --include-uncovered"}
	case o.Mutants != "" && o.Mutants != MutantsChanged && o.Mutants != MutantsAll:
		return &UsageError{fmt.Sprintf("--mutants=%s: want changed or all", o.Mutants)}
	case o.Changed && (o.Base != "" || o.BaseFrom != nil):
		return &UsageError{"--changed and --base exclude each other"}
	case o.BaseBundle != "" && o.Base == "":
		return &UsageError{"--base-bundle needs --base REF"}
	case o.Repeat < 1:
		return &UsageError{"--repeat needs a positive integer"}
	case !filepath.IsAbs(o.Root):
		return &UsageError{"--root must be absolute"}
	}
	return nil
}

// runOptions are the canonical options of each layer's run key.
type runOptions struct{ results, coverage, footprints string }

func (o Options) runOptions(command string) (runOptions, error) {
	res := map[string]any{}
	if o.Repeat > 1 {
		res["repeat"] = o.Repeat
	}
	cov := map[string]any{}
	if command != "" { // config measure.test-command
		res["test-command"], cov["test-command"] = command, command
	}
	var r runOptions
	var err error
	if r.results, err = store.CanonicalJSON(res); err != nil {
		return r, err
	}
	if r.coverage, err = store.CanonicalJSON(cov); err != nil {
		return r, err
	}
	r.footprints, err = store.CanonicalJSON(nil)
	return r, err
}

// job is one module with its plan, or a call's.
type job struct {
	env     Env
	plan    *Plan
	command string // config measure.test-command: the shell command replacing the plan's steps ("" = the language plan)
	hash    string
	opts    runOptions
	changed bool     // --changed: the module holds a changed file
	call    *callJob // a call's; nil on the module path
}

// Run measures. The returned error is an internal, git or usage failure
// (exit 1); test failures and missing tools are Report.Exit 2.
func Run(ctx context.Context, opts Options) (*Report, error) {
	if err := opts.validate(); err != nil {
		return nil, err
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = io.Discard
	}
	root := discover.Resolve(opts.Root)
	if !discover.IsDir(root) {
		return nil, &UsageError{"--root " + opts.Root + " is not a directory"}
	}
	if opts.Call != nil {
		if err := opts.Call.validate(root, opts); err != nil {
			return nil, err
		}
		if err := opts.Call.notYet(); err != nil {
			return nil, err
		}
	}
	opts.Root = root
	tree, err := ReadTree(root)
	if err != nil {
		return nil, err
	}
	rep := &Report{Plan: opts.PlanOnly, Verbose: opts.Verbose, Snapshot: report.Snapshot{Commit: tree.Commit, Tree: tree.Hash, Dirty: tree.Dirty}}
	var s *store.Store
	if !opts.PlanOnly || discover.IsFile(store.PathFor(root, opts.Store)) {
		if s, err = store.Open(ctx, root, store.Options{Tool: opts.Tool, Path: opts.Store}); err != nil {
			return nil, err
		}
		defer s.Close()
		if moved := s.Rebuilt(); moved != "" {
			fmt.Fprintf(stderr, "coderefinery: the store was unreadable, moved to %s and rebuilt\n", moved)
		}
	}
	if opts.Call != nil {
		return runCall(ctx, s, tree, opts, rep, stderr)
	}
	var im *impactMode
	if opts.Base != "" || opts.BaseFrom != nil {
		if im, err = openImpact(ctx, s, opts, rep, stderr); err != nil {
			return nil, err
		}
		if im != nil {
			if im.base != opts.BaseFrom {
				defer im.base.Close()
			}
			if layers := im.base.Layers(); layers[store.Footprints] && !opts.PerTest && opts.TestCommand == "" {
				opts.PerTest = true
				rep.Notes = append(rep.Notes, "impact: the base has per-test footprints: measuring at --per-test")
			}
		}
	}
	jobs, err := planJobs(opts, rep)
	if err != nil {
		return nil, err
	}
	if im != nil {
		for _, j := range jobs {
			im.modules = append(im.modules, j.env.Module)
		}
	}
	if !opts.PlanOnly {
		if err := store.ClearWork(root, store.Raw); err != nil {
			return nil, err
		}
	}
	for _, j := range jobs {
		j.hash = tree.InputHash(j.env.Module, j.plan, opts.Config.Measure.Inputs)
		mr, err := measureModule(ctx, s, tree, opts, j, stderr, im)
		if err != nil {
			return nil, err
		}
		rep.Modules = append(rep.Modules, mr)
	}
	if !opts.PlanOnly {
		if err := finish(ctx, s, tree, opts, rep, jobs, stderr, im); err != nil {
			return nil, err
		}
	}
	if len(rep.Modules) == 0 && len(rep.Unmeasured) > 0 {
		rep.Cannot = fmt.Sprintf("none of the %d selected source %s belongs to a module measure can run", len(rep.Unmeasured),
			plural(len(rep.Unmeasured), "file", "files"))
	}
	rep.Exit = exitOf(rep, opts)
	return rep, nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// planJobs selects files, groups modules and builds their plans.
func planJobs(opts Options, rep *Report) ([]*job, error) {
	root := opts.Root
	level := Level{Coverage: !opts.NoCoverage, PerTest: opts.PerTest}
	files, err := SelectFiles(root, opts.Positionals, opts.Config.Paths.Include, opts.Config.Paths.Exclude)
	if err != nil {
		return nil, err
	}
	var modules []Module
	if opts.TestCommand != "" {
		modules = []Module{{Lang: CommandLang, Dir: root, Rel: ".", Files: files}}
	} else {
		modules, rep.Unmeasured = group(root, files)
		if len(opts.Positionals) > 0 {
			if err := addSources(root, opts.Config.Paths.Include, opts.Config.Paths.Exclude, modules); err != nil {
				return nil, err
			}
		}
	}
	if rep.Unmeasured == nil {
		rep.Unmeasured = []Unmeasured{}
	}
	var changed map[string]bool
	if opts.Changed {
		if changed, err = changedModules(root, modules); err != nil {
			return nil, err
		}
	}
	var jobs []*job
	for _, m := range modules {
		env := Env{Root: root, Module: m, Out: filepath.Join(store.Dir(root), store.WorkDirName, "raw", filepath.FromSlash(Slug(m.Lang, m.Rel))),
			Level: level, Verbose: opts.Verbose}
		j := &job{env: env, changed: !opts.Changed || changed[moduleKey(m)]}
		switch {
		case opts.TestCommand != "":
			j.command = opts.TestCommand
		default:
			j.command = opts.Config.Measure.TestCommand[m.Rel]
		}
		if j.command != "" {
			j.plan = commandPlan(env, j.command)
			if l, ok := Lookup(m.Lang); ok {
				if lp, err := l.Plan(env); err == nil && lp.Hint == "" {
					j.plan.Tool, j.plan.Mutate = lp.Tool, lp.Mutate
				}
			}
		} else {
			l, _ := Lookup(m.Lang)
			if j.plan, j.env, err = planModule(l, env); err != nil {
				return nil, fmt.Errorf("%s %s: %v", m.Lang, m.Rel, err)
			}
		}
		if j.opts, err = opts.runOptions(j.command); err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

// planModule is the module's plan at env's level. A per-test collector
// that cannot be set up (a Hint only the --per-test plan has) falls back
// to the plain run with footprints Missing; the returned env is the
// level the plan runs at.
func planModule(l Language, env Env) (*Plan, Env, error) {
	p, err := l.Plan(env)
	if err != nil || p.Hint == "" || !env.Level.PerTest {
		return p, env, err
	}
	plain, plainEnv, ok, err := withoutPerTest(l, env, p.Hint)
	if err != nil || !ok {
		return p, env, err
	}
	return plain, plainEnv, nil
}

// withoutPerTest is the level-0 plan of a module whose per-test collector
// cannot be set up (why): the plain run, footprints Missing with why.
// ok is false when the plain plan cannot run either.
func withoutPerTest(l Language, env Env, why string) (*Plan, Env, bool, error) {
	env.Level.PerTest = false
	p, err := l.Plan(env)
	if err != nil || p.Hint != "" {
		return nil, env, false, err
	}
	p.missing(store.Footprints, strings.Join(strings.Fields(why), " ")+" (level 0 data only)") // one line
	return p, env, true, nil
}

// needed is the layers a module must have for the asked level (a Missing
// layer's error run included: it is reused like the others).
func needed(j *job) []store.Layer {
	layers := []store.Layer{store.Results}
	if j.plan.Coverage != nil {
		layers = append(layers, store.Coverage)
	}
	if j.env.Level.PerTest && j.plan.Footprints != nil {
		layers = append(layers, store.Footprints)
	}
	return append(layers, j.plan.missingLayers()...)
}

// of is the options of a layer's run key.
func (r runOptions) of(l store.Layer) string {
	switch l {
	case store.Coverage:
		return r.coverage
	case store.Footprints:
		return r.footprints
	}
	return r.results
}

func (j *job) key(module int64, l store.Layer) store.RunKey {
	return store.RunKey{Module: module, Suite: j.suiteID(), Layer: l, InputHash: j.hash, Producer: producer(l), Options: j.opts.of(l)}
}

// reusable is the stored runs that cover every needed layer (nil when one
// is missing, or when results or coverage could not be measured: a missing
// tool must be retried; a Missing layer's error run is what the plan
// expects, its reason is in the input hash).
func reusable(ctx context.Context, s *store.Store, j *job) ([]store.Run, error) {
	mod, ok, err := j.findSuite(ctx, s)
	if err != nil || !ok {
		return nil, err
	}
	var runs []store.Run
	for _, l := range needed(j) {
		r, ok, err := s.FindRun(ctx, j.key(mod.ID, l))
		if err != nil {
			return nil, err
		}
		if !ok || r.Status == store.RunError && l != store.Footprints && j.plan.Missing[l] == "" {
			return nil, nil
		}
		runs = append(runs, r)
	}
	return runs, nil
}

func measureModule(ctx context.Context, s *store.Store, tree *Tree, opts Options, j *job, stderr io.Writer, im *impactMode) (ModuleReport, error) {
	m, p := j.env.Module, j.plan
	mr := ModuleReport{Dir: m.Rel, Lang: m.Lang, Tool: p.Tool, InputHash: j.hash, Commands: []string{}, Layers: []LayerReport{}}
	if j.call != nil {
		mr.Suite, mr.Runner, mr.Kind = j.call.call.Suite, j.call.inv.Runner.String(), j.call.call.Kind
	}
	for _, st := range p.Steps {
		mr.Commands = append(mr.Commands, st.Display())
	}
	var reuse []store.Run
	if !opts.Fresh || !j.changed {
		var err error
		if reuse, err = reusable(ctx, s, j); err != nil {
			return mr, err
		}
	}
	var sel *impact.Selection
	var in impact.Input
	if im != nil && reuse == nil && p.Hint == "" && !opts.Fresh {
		var ok bool
		var err error
		if sel, in, ok, err = im.selection(ctx, opts, j); err != nil {
			return mr, err
		}
		if ok {
			mr.Impact = im.report(sel)
		} else {
			mr.Note = joinNotes(mr.Note, "impact: the base snapshot never measured this module: it runs whole")
		}
		if sel != nil && sel.Whole != "" {
			mr.Note = joinNotes(mr.Note, "impact: whole module: "+sel.Whole)
			sel = nil
		}
	}
	switch {
	case p.Hint != "":
		mr.Action, mr.Note = ActionCannot, p.Hint
	case sel != nil && opts.PlanOnly && sel.Runs():
		mr.Action = ActionWouldImpact
	case sel != nil && opts.PlanOnly:
		mr.Action = ActionWouldCarry
	case sel != nil && sel.Runs():
		mr.Action = ActionImpact
	case sel != nil:
		mr.Action = ActionCarried
	case reuse != nil && opts.PlanOnly:
		mr.Action = ActionWouldUse
	case opts.PlanOnly && !j.changed:
		mr.Action = ActionSkipped
	case opts.PlanOnly:
		mr.Action = ActionWouldRun
	case reuse != nil:
		mr.Action = ActionReused
	case !j.changed:
		mr.Action, mr.Note = ActionSkipped, "unchanged (--changed) and never measured at this input"
	default:
		mr.Action = ActionRan
	}
	if mr.Action == ActionImpact || mr.Action == ActionWouldImpact {
		j.plan.Select(sel.Keys(), sel.Files)
		mr.Commands = mr.Commands[:0]
		for _, st := range j.plan.Steps {
			mr.Commands = append(mr.Commands, st.Display())
		}
	}
	if opts.PlanOnly {
		if opts.Mutants != "" && mr.Action != ActionSkipped {
			sites, err := planSites(opts, j)
			if err != nil {
				return mr, err
			}
			mr.Mutants = sites
		}
		return mr, nil
	}
	if !opts.Quiet && mr.Action != ActionSkipped {
		fmt.Fprintf(stderr, "%s: %s\n", j.label(), progressWord(mr.Action, j.hash))
	}
	var err error
	switch mr.Action {
	case ActionReused:
		err = carry(ctx, s, tree, j, reuse)
	case ActionCannot:
		err = store1(ctx, s, tree, j, []layerWrite{{layer: store.Results, status: store.RunError, options: j.opts.results, note: p.Hint, write: noWrite}}, 0)
	case ActionRan:
		err = run(ctx, s, tree, opts, j, &mr, stderr)
	case ActionImpact, ActionCarried:
		err = runImpact(ctx, s, tree, opts, j, &mr, stderr, sel, in)
	}
	if err != nil {
		return mr, err
	}
	if mr.Action != ActionSkipped {
		if err := describe(ctx, s, tree, j, &mr); err != nil {
			return mr, err
		}
		if !opts.Quiet {
			fmt.Fprintln(stderr, summary(mr))
		}
	}
	return mr, nil
}

// planSites is the module's mutation sites, restricted to --lines,
// grouped by file and function in source order.
func planSites(opts Options, j *job) (*SitesPlan, error) {
	if opts.Sites == nil {
		return nil, errors.New("--mutants --plan: the mutation engine is not wired into measure")
	}
	var paths []string
	for _, f := range j.env.Module.Files {
		paths = append(paths, rel(opts.Root, f))
	}
	sites, err := opts.Sites(opts.Root, paths, !opts.Config.Mutants.React)
	if err != nil {
		return nil, fmt.Errorf("%s %s: mutant sites: %w", j.env.Module.Lang, j.env.Module.Rel, err)
	}
	lines := map[int]bool{}
	for _, l := range opts.Lines {
		lines[l] = true
	}
	sp := &SitesPlan{Files: []FileSites{}}
	for _, s := range sites {
		if len(lines) > 0 && !lines[s.Line] {
			continue
		}
		sp.Sites++
		if n := len(sp.Files); n == 0 || sp.Files[n-1].File != s.File {
			sp.Files = append(sp.Files, FileSites{File: s.File})
		}
		f := &sp.Files[len(sp.Files)-1]
		f.Sites++
		if n := len(f.Functions); n == 0 || f.Functions[n-1].Function != s.Function {
			f.Functions = append(f.Functions, FunctionSites{Function: s.Function})
		}
		fn := &f.Functions[len(f.Functions)-1]
		fn.Sites = append(fn.Sites, s)
	}
	return sp, nil
}

func progressWord(action, hash string) string {
	switch action {
	case ActionReused:
		return "reused " + hash[:8] + " (inputs unchanged)"
	case ActionCannot:
		return "cannot measure"
	case ActionImpact:
		return "running the selected tests"
	case ActionCarried:
		return "carrying the base (nothing to run)"
	}
	return "running"
}

// run executes the plan and stores its layers.
func run(ctx context.Context, s *store.Store, tree *Tree, opts Options, j *job, mr *ModuleReport, stderr io.Writer) error {
	if err := os.MkdirAll(j.env.Out, 0o777); err != nil {
		return err
	}
	if err := prepareRun(tree, opts, j, mr); err != nil {
		return err
	}
	out := stderr
	if opts.Quiet {
		out = io.Discard
	}
	o := execute(j.env, j.plan, opts.Repeat, out, stderr, opts.Verbose)
	if j.env.Level.PerTest && j.plan.Footprints == nil && j.plan.Missing[store.Footprints] == "" && j.call == nil {
		mr.Note = joinNotes(mr.Note, "no per-test footprints for "+j.env.Module.Lang+" yet: level 0 data only")
	}
	if j.call != nil { // the input hash folds the repo files the run named (design-monorepo §6.3)
		j.hash = j.callHash(tree, opts, outcomeFiles(o))
		mr.InputHash = j.hash
	}
	return store1(ctx, s, tree, j, layerWrites(j.env, j.plan, o, newFiles(tree), j.opts), o.seconds)
}

// prepareRun runs the plan's setup writes. A per-test collector that cannot
// be set up falls back to the plain run (withoutPerTest): the module is
// still measured at level 0, its footprints stored as Missing.
func prepareRun(tree *Tree, opts Options, j *job, mr *ModuleReport) error {
	if j.plan.Prepare == nil {
		return nil
	}
	err := j.plan.Prepare()
	if err == nil {
		return nil
	}
	m := j.env.Module
	failed := fmt.Errorf("%s: preparing the run: %v", j.label(), err)
	l, known := Lookup(m.Lang)
	if !known || j.command != "" || j.call != nil || !j.env.Level.PerTest || j.plan.Footprints == nil {
		return failed
	}
	p, env, ok, perr := withoutPerTest(l, j.env, err.Error())
	if perr != nil || !ok {
		return failed
	}
	j.plan, j.env = p, env
	j.hash = tree.InputHash(m, p, opts.Config.Measure.Inputs)
	mr.InputHash, mr.Commands = j.hash, []string{}
	for _, st := range p.Steps {
		mr.Commands = append(mr.Commands, st.Display())
	}
	if p.Prepare != nil {
		if err := p.Prepare(); err != nil {
			return fmt.Errorf("%s %s: preparing the run: %v", m.Lang, m.Rel, err)
		}
	}
	return nil
}

// store1 writes a module's runs in one transaction.
func store1(ctx context.Context, s *store.Store, tree *Tree, j *job, writes []layerWrite, seconds float64) error {
	return s.Update(ctx, func(tx *store.Tx) error {
		snap, err := tx.Snapshot(tree.Commit, tree.Hash, tree.Dirty)
		if err != nil {
			return err
		}
		mod, err := tx.Module(j.env.Module.Rel, j.env.Module.Lang, j.plan.Tool)
		if err != nil {
			return err
		}
		layers := make([]store.Layer, len(writes))
		for i, w := range writes {
			layers[i] = w.layer
		}
		if err := j.storeSuite(tx, snap.ID, mod.ID, layers); err != nil {
			return err
		}
		for _, w := range writes {
			rw, err := tx.NewRun(snap.ID, j.key(mod.ID, w.layer))
			if err != nil {
				return err
			}
			extra, err := w.write(tx, rw)
			if err != nil {
				return fmt.Errorf("%s: storing %s: %w", j.label(), w.layer, err)
			}
			if err := rw.Finish(w.status, joinNotes(w.note, extra), seconds); err != nil {
				return err
			}
		}
		return nil
	})
}

// carry links stored runs to this snapshot (a call's suite keeps only
// them: storeSuite).
func carry(ctx context.Context, s *store.Store, tree *Tree, j *job, runs []store.Run) error {
	return s.Update(ctx, func(tx *store.Tx) error {
		snap, err := tx.Snapshot(tree.Commit, tree.Hash, tree.Dirty)
		if err != nil {
			return err
		}
		if j.call != nil && len(runs) > 0 {
			layers := make([]store.Layer, len(runs))
			for i, r := range runs {
				layers[i] = r.Key.Layer
			}
			if err := j.storeSuite(tx, snap.ID, runs[0].Key.Module, layers); err != nil {
				return err
			}
		}
		for _, r := range runs {
			if err := tx.CarryRun(snap.ID, r.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

// describe fills the module's layers and counts from the snapshot's runs.
func describe(ctx context.Context, s *store.Store, tree *Tree, j *job, mr *ModuleReport) error {
	snap, ok, err := s.FindSnapshot(ctx, tree.Commit, tree.Hash)
	if err != nil || !ok {
		return err
	}
	runs, err := s.Runs(ctx, snap.ID)
	if err != nil {
		return err
	}
	for _, r := range runs {
		if r.Module.Dir != j.env.Module.Rel || r.Module.Lang != j.env.Module.Lang || r.Key != j.key(r.Key.Module, r.Key.Layer) {
			continue
		}
		mr.Layers = append(mr.Layers, LayerReport{Layer: r.Key.Layer, Run: r.ID, Status: r.Status, Carried: r.Carried,
			Seconds: r.Seconds, Note: r.Note, Missing: j.plan.Missing[r.Key.Layer] != ""})
		if r.Key.Layer != store.Results {
			continue
		}
		tests, err := s.Tests(ctx, r.ID)
		if err != nil {
			return err
		}
		for _, t := range tests {
			if t.Parent {
				continue
			}
			switch t.Status {
			case store.TestPass:
				mr.Tests.Pass++
			case store.TestFail:
				mr.Tests.Fail++
			case store.TestSkip:
				mr.Tests.Skip++
			case store.TestError:
				mr.Tests.Error++
			}
			if t.Flaky {
				mr.Tests.Flaky++
			}
		}
	}
	sort.SliceStable(mr.Layers, func(a, b int) bool { return layerRank[mr.Layers[a].Layer] < layerRank[mr.Layers[b].Layer] })
	return nil
}

var layerRank = map[store.Layer]int{store.Results: 0, store.Coverage: 1, store.Footprints: 2, store.Mutants: 3, store.Renders: 4}

// finish runs the mutants seam, completes the snapshot, appends the history
// line, collects garbage and clears the raw reports.
func finish(ctx context.Context, s *store.Store, tree *Tree, opts Options, rep *Report, jobs []*job, stderr io.Writer, im *impactMode) error {
	snap, ok, err := s.FindSnapshot(ctx, tree.Commit, tree.Hash)
	if err != nil {
		return err
	}
	if !ok {
		if err := s.Update(ctx, func(tx *store.Tx) error {
			snap, err = tx.Snapshot(tree.Commit, tree.Hash, tree.Dirty)
			return err
		}); err != nil {
			return err
		}
	}
	rep.Snapshot.ID = snap.ID
	if opts.Renders { // a real-tree run: before any mutation worker exists (§3.7)
		if err := renders(ctx, s, tree, opts, rep, jobs, stderr); err != nil {
			return err
		}
	}
	if opts.Mutants != "" {
		if err := mutants(ctx, s, tree, opts, rep, jobs, snap.ID, stderr, im); err != nil {
			return err
		}
	}
	if im != nil {
		im.guardLayers(opts, rep, jobs)
	}
	if opts.Call != nil && len(jobs) == 1 && jobs[0].call.suite != 0 {
		carried, notes, err := carryOtherSuites(ctx, s, tree, opts, jobs[0], snap.ID)
		if err != nil {
			return err
		}
		rep.Carried, rep.Notes = carried, append(rep.Notes, notes...)
	}
	if err := s.Update(ctx, func(tx *store.Tx) error { return tx.CompleteSnapshot(snap.ID) }); err != nil {
		return err
	}
	rep.Snapshot.Complete = true
	if opts.Call == nil || opts.Call.Record { // a call writes history only with --record (R2 finishes it)
		if err := history.Measured(ctx, s, snap, opts.Tool); err != nil {
			return err
		}
	}
	protect := []int64{snap.ID}
	if im != nil && im.base.Store == s {
		protect = append(protect, im.base.Snap.ID) // the next impact run's base
	}
	if _, err := s.GC(ctx, store.GCOptions{Keep: opts.Config.Store.Keep, Protect: protect,
		MaxBytes: int64(opts.Config.Store.MaxMB) << 20}); err != nil {
		return err
	}
	switch {
	case opts.KeepRaw:
		return nil
	case opts.Call != nil:
		return removeCallRaw(opts.Root, jobs[0].env.Out)
	}
	return store.ClearWork(opts.Root, store.Raw)
}

// ErrNoMutator is --mutants before the mutate engine is wired.
var ErrNoMutator = errors.New("--mutants: the mutation engine is not wired into measure yet")

// mutants calls the Mutator per measured module.
func mutants(ctx context.Context, s *store.Store, tree *Tree, opts Options, rep *Report, jobs []*job, snap int64, stderr io.Writer, im *impactMode) error {
	if opts.Mutator == nil {
		return ErrNoMutator
	}
	for i, j := range jobs {
		mr := &rep.Modules[i]
		if mr.Action == ActionSkipped || mr.Action == ActionCannot {
			continue
		}
		mod, _, err := j.findSuite(ctx, s)
		if err != nil {
			return err
		}
		req := MutantsRequest{Root: opts.Root, Snapshot: snap, Module: mod, Suite: j.suiteID(),
			InputHash: j.hash, ModuleDir: j.env.Module.Dir, Mode: opts.Mutants, Lines: opts.Lines, IncludeUncovered: opts.IncludeUncovered,
			NoReact: !opts.Config.Mutants.React, NoConfirmSurvivors: !opts.Config.Mutants.ConfirmSurvivors,
			NoConfirmKills: !opts.Config.Mutants.ConfirmKills, TestCommand: j.command, MaxWorkers: opts.MaxWorkers, TimeoutFactor: opts.TimeoutFactor, MinTimeout: opts.MinTimeout,
			WorkMaxMB: opts.Config.Work.MaxMB, Command: j.plan.Mutate, Stderr: stderr, Verbose: opts.Verbose}
		if j.call != nil {
			req.SuiteName, req.CommandSHA = j.call.call.Suite, j.call.sha
		}
		if im != nil && opts.Mutants != MutantsAll {
			if err := im.mutants(ctx, s, j, mr, &req); err != nil {
				return err
			}
		}
		fs := newFiles(tree)
		for _, f := range j.env.Module.Files {
			p := rel(opts.Root, f)
			if fi := fs.info(p); fi.err == nil {
				req.Files = append(req.Files, SourceFile{Path: p, Blob: fi.blob})
			}
		}
		for _, l := range mr.Layers {
			switch l.Layer {
			case store.Results:
				req.Results = l.Run
			case store.Coverage:
				req.Coverage = l.Run
			case store.Footprints:
				req.Footprints = l.Run
			}
		}
		res, err := opts.Mutator(ctx, s, req)
		if err != nil {
			return fmt.Errorf("%s: mutants: %w", j.label(), err)
		}
		layer := LayerReport{Layer: store.Mutants, Run: res.RunID, Status: res.Status, Carried: res.Carried, Note: res.Note}
		replaced := false
		for k := range mr.Layers { // a reused module already lists the snapshot's mutants run
			if mr.Layers[k].Layer == store.Mutants {
				mr.Layers[k], replaced = layer, true
			}
		}
		if !replaced {
			mr.Layers = append(mr.Layers, layer)
		}
	}
	return nil
}

// exitOf is 2 when a module could not be measured or its tests failed (a
// Missing layer is not a failure), or when no selected file could be.
func exitOf(rep *Report, opts Options) int {
	if opts.PlanOnly {
		return 0
	}
	if rep.Cannot != "" {
		return 2
	}
	for _, m := range rep.Modules {
		if m.Action == ActionCannot || len(m.Lost) > 0 {
			return 2
		}
		for _, l := range m.Layers {
			if l.Layer != store.Footprints && !l.Missing && l.Status != store.RunOK {
				return 2
			}
		}
	}
	return 0
}
