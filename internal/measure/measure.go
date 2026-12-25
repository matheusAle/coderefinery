package measure

// The measure command: a call's plan, reuse or run, store.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/history"
	"github.com/coderefinery-dev/coderefinery/internal/impact"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/store"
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
	// Call is the (project, suite) call (call.go): Run needs one (a bare
	// measure exits 1).
	Call             *Call
	Positionals      []string
	PerTest          bool
	Mutants          string // "", MutantsChanged, MutantsAll
	Renders          bool   // profile React renders (Vitest/Jest modules depending on react)
	Lines            []int
	IncludeUncovered bool
	Repeat           int
	Fresh            bool
	PlanOnly         bool
	NoCoverage       bool
	MaxWorkers       int
	TimeoutFactor    float64
	MinTimeout       float64
	// MemoryFactor and MinMemoryMB bound a mutant run's memory (config
	// mutants.memory-factor and mutants.min-memory-mb, --memory-factor and
	// --min-memory-mb; 0 = the mutate engine's defaults).
	MemoryFactor float64
	MinMemoryMB  int
	// Limits is how a narrowed mutant run is bounded (config
	// mutants.limits, --limits): config.LimitsPerTest or config.LimitsSuite;
	// "" = per-test.
	Limits string
	// MutantsScope is --mutants-scope (config.ScopeProject or
	// config.ScopeCovered); "" = the project's mutants.scope.
	MutantsScope   string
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
	// Scope is the call's mutants scope (config.ScopeProject or
	// config.ScopeCovered), Project its project dir, Named whether
	// positionals narrow the sites, and Skipped the covered sites of other
	// projects the project scope leaves out.
	Scope   string `json:"scope"`
	Project string `json:"project"`
	Named   bool   `json:"named,omitempty"`
	Skipped int    `json:"skipped,omitempty"`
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
	// false (NoConfirmSurvivors), mutants.confirm-kills false (NoConfirmKills),
	// mutants.canary-repeats (CanaryRepeats).
	NoReact, NoConfirmSurvivors, NoConfirmKills bool
	CanaryRepeats                               int
	// Suite is the call's suite id (store.Tx.Suite), SuiteName and
	// CommandSHA what its run options hold.
	Suite                 int64
	SuiteName, CommandSHA string
	// Run ids of this snapshot's layers for the module (0 = not measured).
	Results, Coverage, Footprints int64
	MaxWorkers                    int
	TimeoutFactor, MinTimeout     float64
	MemoryFactor                  float64
	MinMemoryMB                   int
	// Limits, TimeoutOverhead and MemoryOverheadMB are mutants.limits
	// (--limits), mutants.timeout-overhead-s and mutants.memory-overhead-mb
	// (nil = measured): mutate.Request's.
	Limits           string
	TimeoutOverhead  *float64
	MemoryOverheadMB *int
	WorkMaxMB        int
	Command          *MutateCommand
	Stderr           io.Writer
	Verbose          bool // --verbose: print each command and mutant
	// Impact mode (--base, --mutants=changed): only functions Changed
	// (head lines lo..hi of a file changed since the base) are mutated;
	// every other site carries its outcome from the baseline's mutants run
	// of the suite (BaseMutants, in the call's store, 0 = none; Renames maps
	// base paths onto the head) unless a ChangedTests test (new, or in a new or
	// changed test file) kills or covers it.
	Changed      func(path string, lo, hi int) bool
	BaseMutants  int64
	Renames      map[string]string
	ChangedTests map[string]bool
	// Owners is mutants.attribution own-project-first's (design-monorepo
	// §9.2): the baseline's mutants runs of the other projects' own suites;
	// a site of such a project's unchanged function its owner killed keeps
	// that outcome instead of running. Attribution is the config value,
	// part of the run's key ("" for complete).
	Owners      []MutantsOwner
	Attribution string
	// Engine is the call's project's mutants.engine (config.EngineMirrors
	// or config.EngineSchemata). It is not part of the run's key: both
	// engines store the same verdicts; the run's note says which ran.
	Engine string
	// Scope is config.ScopeProject when the call mutated its project's
	// files only (mutants.scope project), "" under covered: part of the
	// run's key, and runs stored before the scope existed mutated every
	// covered file. refine reads it to know a run left other projects out.
	Scope string
}

// MutantsOwner is a project's own suite's mutants run in the baseline.
type MutantsOwner struct {
	Run     int64
	Project string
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
	Snapshot report.Snapshot `json:"snapshot"`
	Plan     bool            `json:"plan"`
	Verbose  bool            `json:"-"` // --plan lists each mutation site
	Modules  []ModuleReport  `json:"modules"`
	// Carried are the other (project, suite) pairs a call's head snapshot
	// carries ("project suite", design-monorepo §6.1).
	Carried []string `json:"carried,omitempty"`
	// Notes are run-wide notes (impact mode off, levels raised to the base's).
	Notes []string `json:"notes,omitempty"`
	// Baseline is a call's baseline of --base (nil without --base).
	Baseline *Baseline `json:"-"`
	Exit     int       `json:"-"`
}

// Module actions.
const (
	ActionRan      = "ran"
	ActionReused   = "reused"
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
	// Logged is what the passing tests logged, from the results run (nil:
	// the run captured no logs, stored before log capture or errored).
	Logged *LoggedCounts `json:"logged"`
	// Ignored is the lines the suite's coverage tool dropped because of
	// coverage-ignore pragmas, in total and per file (design-monorepo
	// §13.4); nil when none.
	Ignored *Ignored `json:"ignored,omitempty"`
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
	case o.Mutants != "" && o.NoCoverage && !o.IncludeUncovered:
		return &UsageError{"--mutants with --no-coverage needs --include-uncovered"}
	case o.Mutants != "" && o.Mutants != MutantsChanged && o.Mutants != MutantsAll:
		return &UsageError{fmt.Sprintf("--mutants=%s: want changed or all", o.Mutants)}
	case o.Repeat < 1:
		return &UsageError{"--repeat needs a positive integer"}
	case !filepath.IsAbs(o.Root):
		return &UsageError{"--root must be absolute"}
	}
	return nil
}

// runOptions are the canonical options of each layer's run key.
type runOptions struct{ results, coverage, footprints string }

// job is a call with its plan.
type job struct {
	env  Env
	inv  runner.Invocation // the command, recognised: its family builds the plan
	plan *Plan
	hash string
	opts runOptions
	call *callJob
}

// Run measures a call. The returned error is an internal, git or usage
// failure (exit 1); test failures and missing tools are Report.Exit 2.
// Without a call nothing is measured: no module is discovered and no
// command is guessed (design-monorepo §4.3, §4.4).
func Run(ctx context.Context, opts Options) (*Report, error) {
	if opts.Call == nil {
		return nil, &UsageError{NeedsCall}
	}
	s, tree, rep, stderr, err := open(ctx, &opts)
	if err != nil {
		return nil, err
	}
	if s != nil {
		defer s.Close()
	}
	return runCall(ctx, s, tree, opts, rep, stderr)
}

// open validates opts, resolves the root (opts.Root becomes it), reads the
// tree and opens the store (nil for a --plan with no store yet).
func open(ctx context.Context, opts *Options) (*store.Store, *Tree, *Report, io.Writer, error) {
	if err := opts.validate(); err != nil {
		return nil, nil, nil, nil, err
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = io.Discard
	}
	root := discover.Resolve(opts.Root)
	if !discover.IsDir(root) {
		return nil, nil, nil, nil, &UsageError{"--root " + opts.Root + " is not a directory"}
	}
	if opts.Call != nil {
		if err := opts.Call.validate(root, *opts); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	opts.Root = root
	tree, err := ReadTree(root)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	rep := &Report{Plan: opts.PlanOnly, Verbose: opts.Verbose, Snapshot: report.Snapshot{Commit: tree.Commit, Tree: tree.Hash, Dirty: tree.Dirty}}
	var s *store.Store
	if !opts.PlanOnly || discover.IsFile(store.PathFor(root, opts.Store)) {
		if s, err = store.Open(ctx, root, store.Options{Tool: opts.Tool, Path: opts.Store}); err != nil {
			return nil, nil, nil, nil, err
		}
		if moved := s.Rebuilt(); moved != "" {
			fmt.Fprintf(stderr, "coderefinery: the store was unreadable, moved to %s and rebuilt\n", moved)
		}
	}
	return s, tree, rep, stderr, nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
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
	mr.Suite, mr.Runner, mr.Kind = j.call.call.Suite, j.inv.Runner.String(), j.call.call.Kind
	for _, st := range p.Steps {
		mr.Commands = append(mr.Commands, st.Display())
	}
	var reuse []store.Run
	if !opts.Fresh {
		var err error
		if reuse, err = reusable(ctx, s, j); err != nil {
			return mr, err
		}
	}
	if reuse != nil && im != nil {
		stale, err := im.staleReuse(ctx, opts, j)
		if err != nil {
			return mr, err
		}
		if stale != "" {
			reuse = nil
		}
	}
	var sel *impact.Selection
	var in impact.Input
	if im != nil && opts.Fresh && p.Hint == "" {
		mr.Note = joinNotes(mr.Note, wholeNote("--fresh measures it whole"))
	}
	if im != nil && reuse == nil && p.Hint == "" && !opts.Fresh {
		var ok bool
		var err error
		if sel, in, ok, err = im.selection(ctx, opts, j); err != nil {
			return mr, err
		}
		if ok {
			mr.Impact = im.report(sel)
		} else {
			mr.Note = joinNotes(mr.Note, wholeNote(""))
		}
		if sel != nil && sel.Whole != "" {
			mr.Note = joinNotes(mr.Note, wholeNote(sel.Whole))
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
	case opts.PlanOnly:
		mr.Action = ActionWouldRun
	case reuse != nil:
		mr.Action = ActionReused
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
		if opts.Mutants != "" {
			sites, err := planSites(ctx, s, opts, j)
			if err != nil {
				return mr, err
			}
			mr.Mutants = sites
		}
		return mr, nil
	}
	if !opts.Quiet {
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
	if err := describe(ctx, s, tree, j, &mr); err != nil {
		return mr, err
	}
	if !opts.Quiet {
		fmt.Fprintln(stderr, summary(mr))
	}
	return mr, nil
}

// planSites is the module's mutation sites, restricted to --lines,
// grouped by file and function in source order.
func planSites(ctx context.Context, s *store.Store, opts Options, j *job) (*SitesPlan, error) {
	if opts.Sites == nil {
		return nil, errors.New("--mutants --plan: the mutation engine is not wired into measure")
	}
	files, skipped, err := plannedSiteFiles(ctx, s, opts, j)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, f := range files {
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
	project := j.call.call.Project
	sp := &SitesPlan{Files: []FileSites{}, Scope: opts.mutantsScope(project), Project: project, Named: len(opts.Positionals) > 0}
	if len(skipped) > 0 {
		if _, outside, _, ok := sitesOutside(opts, project, skipped); ok {
			sp.Skipped = outside
		}
	}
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
	if err := prepareRun(j); err != nil {
		return err
	}
	out := stderr
	if opts.Quiet {
		out = io.Discard
	}
	o := execute(j.env, j.plan, opts.Repeat, out, stderr, opts.Verbose)
	callOutcome(tree, opts, j, mr, o)
	return store1(ctx, s, tree, j, layerWrites(j.env, j.plan, o, newFiles(tree), j.opts), o.seconds)
}

// callOutcome completes a call's outcome before it is stored: the source
// files its coverage tool left out at 0% and the lines pragmas ignore
// (design-monorepo §13.4), and the input hash over the repo files the
// outcome names (§6.3).
func callOutcome(tree *Tree, opts Options, j *job, mr *ModuleReport, o outcome) {
	if o.coverage != nil {
		FillUnloaded(opts.Root, o.coverage, SourceFilesOf(opts.Root, j.env.Module.Lang, opts.Config.Paths.Exclude))
		mr.Ignored = ignoredOf(opts.Root, o.coverage)
	}
	j.hash = j.callHash(tree, opts, outcomeFiles(o))
	mr.InputHash = j.hash
}

// prepareRun runs the plan's setup writes.
func prepareRun(j *job) error {
	if j.plan.Prepare == nil {
		return nil
	}
	if err := j.plan.Prepare(); err != nil {
		return fmt.Errorf("%s: preparing the run: %v", j.label(), err)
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
		if len(runs) > 0 {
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
		if store.LogsCaptured(r) && r.Status != store.RunError {
			logs, err := s.Logs(ctx, r.ID)
			if err != nil {
				return err
			}
			c := countLogs(logs)
			mr.Logged = &c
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
		carried, notes, err := carryOtherSuites(ctx, s, tree, opts, jobs[0], snap.ID, rep.Baseline)
		if err != nil {
			return err
		}
		rep.Carried, rep.Notes = carried, append(rep.Notes, notes...)
	}
	if err := s.Update(ctx, func(tx *store.Tx) error { return tx.CompleteSnapshot(snap.ID) }); err != nil {
		return err
	}
	rep.Snapshot.Complete = true
	if opts.Call != nil && opts.Call.Record { // history is written only on an explicit --record (§11.4)
		if err := history.Recorded(ctx, s, history.Recording{Snapshot: snap, Project: opts.Call.Project, Suite: opts.Call.Suite,
			Kind: opts.Call.Kind, Tool: opts.Tool}); err != nil {
			return err
		}
	}
	protect := []int64{snap.ID}
	if b := rep.Baseline; b != nil && b.Base != nil {
		protect = append(protect, b.Base.Snap.ID) // --affected's baseline; the call's gates judge against it after measure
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
		if mr.Action == ActionCannot {
			continue
		}
		mod, _, err := j.findSuite(ctx, s)
		if err != nil {
			return err
		}
		req := MutantsRequest{Root: opts.Root, Snapshot: snap, Module: mod, Suite: j.suiteID(),
			InputHash: j.hash, ModuleDir: j.env.Module.Dir, Mode: opts.Mutants, Lines: opts.Lines, IncludeUncovered: opts.IncludeUncovered,
			NoReact: !opts.Config.Mutants.React, NoConfirmSurvivors: !opts.Config.Mutants.ConfirmSurvivors,
			NoConfirmKills: !opts.Config.Mutants.ConfirmKills, CanaryRepeats: opts.Config.Mutants.CanaryRepeats, MaxWorkers: opts.MaxWorkers, TimeoutFactor: opts.TimeoutFactor, MinTimeout: opts.MinTimeout,
			MemoryFactor: opts.MemoryFactor, MinMemoryMB: opts.MinMemoryMB, Limits: opts.Limits, TimeoutOverhead: opts.Config.Mutants.TimeoutOverheadS,
			MemoryOverheadMB: opts.Config.Mutants.MemoryOverheadMB, WorkMaxMB: opts.Config.Work.MaxMB, Command: j.plan.Mutate, Stderr: stderr, Verbose: opts.Verbose}
		req.SuiteName, req.CommandSHA = j.call.call.Suite, j.call.sha
		req.Engine = opts.Config.MutantsEngine(j.call.call.Project)
		if opts.mutantsScope(j.call.call.Project) == config.ScopeProject {
			req.Scope = config.ScopeProject
		}
		if im != nil && opts.Mutants != MutantsAll {
			if err := im.mutants(ctx, s, j, mr, &req); err != nil {
				return err
			}
		}
		if opts.Config.Mutants.Attribution == config.AttributionOwnProjectFirst && j.call != nil {
			req.Attribution = config.AttributionOwnProjectFirst
			if req.Owners, err = owners(ctx, s, rep.Baseline, j.call.call.Project); err != nil {
				return err
			}
			if rep.Baseline == nil || rep.Baseline.Base == nil {
				note := "own-project-first: no baseline snapshot (--base REF with a stored snapshot): every site runs"
				rep.Notes = append(rep.Notes, note)
				if !opts.Quiet {
					fmt.Fprintln(stderr, note)
				}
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
		files, skipped, err := siteFiles(ctx, s, opts, j, req.Coverage)
		if err != nil {
			return err
		}
		if note := scopeNote(opts, j.env.Module.Rel, files, skipped); note != "" {
			rep.Notes = append(rep.Notes, note)
			if !opts.Quiet {
				fmt.Fprintln(stderr, note)
			}
		}
		fs := newFiles(tree)
		for _, f := range files {
			p := rel(opts.Root, f)
			if fi := fs.info(p); fi.err == nil {
				req.Files = append(req.Files, SourceFile{Path: p, Blob: fi.blob})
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
// Missing layer is not a failure).
func exitOf(rep *Report, opts Options) int {
	if opts.PlanOnly {
		return 0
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
