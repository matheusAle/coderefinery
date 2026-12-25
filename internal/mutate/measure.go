package mutate

// The store-backed engine of `measure --mutants` (docs/design-cli.md §2.2,
// §3.5, §3.7): one module's mutants layer. Coverage, footprints and test ids
// are read from the store; every test runs in a worker under
// .coderefinery/work/workers/ (workdir.go) after a canary run (bug 5); the
// whole layer is written in one store transaction once every test has run,
// so an interrupted run leaves the previous state.

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coderefinery-dev/coderefinery/internal/coverage"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testplan"
	"github.com/coderefinery-dev/coderefinery/internal/testresult"
	"github.com/coderefinery-dev/coderefinery/internal/testrun"
)

// Mode is which sites run (§2.2 --mutants[=changed|all]).
type Mode string

// Modes. Changed carries the killed outcomes of functions whose digest is
// unchanged since the module's previous mutants run (their killers still
// exist); everything else runs. All runs every covered site.
const (
	ModeChanged Mode = "changed"
	ModeAll     Mode = "all"
)

// Producer is the mutants layer's producer version (store.RunKey.Producer):
// bumped when sites, outcomes or attribution change meaning. 2: site ids
// are encoding/json arrays (non-ASCII kept as UTF-8), no longer Python's
// json.dumps, so a stored site no longer matches its new id. 3: rows carry
// Nth (schema 4), numbered over every site of the file. 4: kills are
// confirmed (confirmKills): a test failing at random is credited with none
// and stored as a flaky row. 5: a <timeout> kill is confirmed
// (confirmLimits): a mutant that ends when run again is not one. 6: kills
// are confirmed where doubted, and a kill that does not happen again costs
// its killer that kill only (a flaky test is one that fails on unmutated
// code). 7: a run whose process tree outgrows its memory limit is a
// <memory> kill (memguard.go). Per-test limits (limits.go) store the
// verdicts the suite's limits store: no bump.
const Producer = 7

// File is one source file of the module.
type File struct {
	Path string // repo-relative POSIX path
	Blob string // the blob its file version is stored under; "" = the git blob sha1 of the content
}

// TestCommand is how one module's tests run in a worker with a per-test
// report: the shape of measure.MutateCommand (cmd/coderefinery copies one
// into the other; measure does not import mutate).
type TestCommand struct {
	Tool string // testresult.Load's format hint
	// Command runs in dir (the worker's mirror of the module dir); results is
	// the report path inside the worker, unused with GoJSON, ReportFile or
	// ReportDir. tests narrows the run to those canonical ids when Selects.
	Command    func(dir, results string, tests []string) Command
	GoJSON     bool   // the report is go test -json on stdout
	ReportFile string // the tool's JUnit file, relative to dir (nextest)
	ReportDir  string // the tool's TEST-*.xml dir, relative to dir (Surefire)
	Selects    bool   // Command honours tests
	// Call is the call's own command (measure.MutateCommand): what the
	// schemata engine builds from; nil when its runner has no schemata.
	Call *testplan.Call
}

// Request is one module's mutants run.
type Request struct {
	Root      string       // absolute project root
	Snapshot  int64        // snapshot the run is linked to
	Key       store.RunKey // Module, InputHash, Options; Layer and Producer are set here
	Lang      string       // discover language of the module
	ModuleDir string       // absolute module dir: where the tests run (mapped into each worker)
	Files     []File       // the module's source files; sites outside them are not judged
	Mode      Mode         // "" = ModeChanged
	Lines     map[int]bool // --lines; nil = every line
	// IncludeUncovered runs sites no test covers (measure --include-uncovered).
	IncludeUncovered bool
	// NoReact leaves the React operators out (config mutants.react false).
	NoReact bool
	// NoConfirmSurvivors keeps a narrowed run's survivor without re-running it
	// with the full suite (config mutants.confirm-survivors false): faster,
	// but a kill only a test outside the footprint makes is missed.
	NoConfirmSurvivors bool
	// NoConfirmKills credits a kill to every test that failed on the mutant,
	// without the checks of confirmKills (config mutants.confirm-kills
	// false): faster, but a test that fails at random is credited.
	NoConfirmKills bool
	// CanaryRepeats is how many more times the suite runs on unmutated code
	// after the canary, before any mutant (config mutants.canary-repeats,
	// default 1; 0 = none; with confirmKills only): a test whose status
	// differs between those runs fails at random and is never credited
	// (repeatCanary).
	CanaryRepeats int
	// Run ids of this snapshot's layers; 0 = not measured. Coverage gates
	// sites, Footprints narrows each mutant to its covering tests, Results
	// tells worker-only canary failures from tests failing anyway.
	Coverage, Footprints, Results int64
	Command                       *TestCommand // the call's command, wrapped by its family; nil = nothing can run
	MaxWorkers                    int          // 0 = cores
	TimeoutFactor, MinTimeout     float64      // 0 = 10 and 2: timeout = max(MinTimeout, factor x canary seconds); a <timeout> kill is confirmed (confirmLimits); per-test limits: limits.go
	// MemoryFactor and MinMemoryMB (config mutants.memory-factor and
	// mutants.min-memory-mb; 0 = 4 and 1024): a run's process tree may hold
	// max(MinMemoryMB, factor x the canary's peak), capped by 0.6 x RAM /
	// workers, or it is a <memory> kill (memoryLimits).
	MemoryFactor float64
	MinMemoryMB  int
	// Limits is mutants.limits (limits.go): LimitsPerTest ("" too) sizes a
	// narrowed run's timeout and memory limit from the tests it runs;
	// LimitsSuite gives every run the whole suite's. TimeoutOverhead and
	// MemoryOverheadMB (mutants.timeout-overhead-s and
	// mutants.memory-overhead-mb; nil = measured) replace the measured
	// per-run overheads per-test limits add. Not part of the run's key:
	// both store the same verdicts.
	Limits           string
	TimeoutOverhead  *float64
	MemoryOverheadMB *int
	WorkMaxMB        int       // work.max-mb: workers' copies cap; 0 = none
	Runner           Runner    // nil = CommandRunner
	Stderr           io.Writer // nil = io.Discard
	Verbose          bool      // print each command and mutant
	// Engine is mutants.engine: EngineMirrors ("" too) or EngineSchemata
	// (go test calls without coverage flags, cargo test and cargo nextest
	// calls without coverage instrumentation; any other call runs on
	// mirrors, schemataFor). Not part of the run's key: both store the same
	// verdicts.
	Engine string
	// Impact mode (measure --base; Changed is set): only functions the
	// change touches are mutated (Changed reports whether head lines lo..hi
	// of a file changed since the base). Every other site carries its
	// outcome from the baseline's mutants run of the suite (BaseMutants, in
	// the same store; Renames maps its base paths onto the head): a kill when every killer still exists and none is a
	// changed test (Changes: in a new or changed test file), a survivor
	// when no changed test covers it (§3.5). A site of an unchanged
	// function the base never judged is left out (not judged), so a base
	// without mutants mutates the changed functions only.
	Changed     func(path string, lo, hi int) bool
	BaseMutants int64
	Renames     map[string]string
	Changes     map[string]bool
	// Owners (mutants.attribution own-project-first, design-monorepo §9.2)
	// are the baseline's mutants runs of other projects' own suites, in
	// this store. A covered site in a function of an owner's project that
	// the owner's run killed, the function's form unchanged since (the same
	// digest), is not run: it keeps that outcome, killers included
	// (carried). Sites in changed functions run as usual.
	Owners []Owner
}

// Owner is a project's own suite's mutants run in the baseline.
type Owner struct {
	Run     int64  // its mutants run
	Project string // its project dir ("." the root)
}

// Mutant is one stored mutant with the names a report prints.
type Mutant struct {
	store.Mutant
	Path, Namespace, Form string
}

// Report is what Measure wrote.
type Report struct {
	Run                                       int64 // the mutants run (0 when nothing was written)
	Status                                    store.RunStatus
	Note                                      string   // the counts, then how the run degraded (the run's note)
	Mutants                                   []Mutant // by path and byte offset
	Ran, Carried, Killed, Survived, Uncovered int
	// Owned is how many of the carried sites kept an owner's kill
	// (Request.Owners) instead of running.
	Owned    int
	Unstable []string // canary failures the stored results pass (or lack): worker-unstable
	Failing  []string // canary failures the stored results fail too
	Flaky    []string // tests that failed at random within the run: credited with no kill
	Seconds  float64
}

// unstablePrefix marks a worker-unstable test row of a mutants run;
// flakyPrefix a flaky one (the row's Flaky is set too).
const (
	unstablePrefix = "worker-unstable: "
	flakyPrefix    = "flaky: "
)

// Measure runs one module's mutants and writes its mutants run: every
// site of req.Files, killed / survived / uncovered with the killing test
// ids, timeouts and build failures as sentinels. Tests run with no store
// transaction open; the run is written in one Update at the end.
func Measure(ctx context.Context, s *store.Store, req Request) (Report, error) {
	started := time.Now()
	e, err := newEngine(ctx, s, req)
	if err != nil {
		return Report{}, err
	}
	if dirs, killed := reapRuns(e.root); dirs > 0 { // what runs that died left (rundir.go)
		e.note("reaped %d mutants run dir(s) a run that died left, killing %d process(es) it left running", dirs, killed)
	}
	defer func() { _ = e.run.close() }() // the run dir exists once a site runs
	defer func() {                       // so does the pool
		if e.pool != nil {
			_ = e.pool.close()
		}
	}()
	defer e.reap() // an interrupted run too
	for _, f := range req.Files {
		if err := e.addFile(f); err != nil {
			return Report{}, err
		}
	}
	if err := e.carryAndSelect(); err != nil {
		return Report{}, err
	}
	if err := e.runAll(ctx); err != nil {
		return Report{}, err
	}
	if e.sch != nil {
		e.note("%s", e.sch.stats())
	}
	if line := e.limits.note(); line != "" {
		e.note("%s", line)
	}
	if e.guard != nil {
		if line := e.guard.summary(); line != "" {
			e.note("%s", line)
		}
	}
	rep := e.report(time.Since(started).Seconds())
	if err := e.write(ctx, &rep); err != nil {
		return Report{}, err
	}
	return rep, nil
}

// fileSites is one source file: its unit, sites and per-site decisions.
type fileSites struct {
	File
	abs     string
	data    []byte
	unit    *fileUnit
	sites   []Site
	digests map[formKey]string
	covered []bool
	ident   []identity
	owner   []identity // ident numbered against the owners' runs (Request.Owners)
	nth     []int      // store.Mutant.Nth of each site
	plan    *groupPlan // nil: the file cannot be tested (note says why)
}

// siteOutcome is one site's result.
type siteOutcome struct {
	status   store.Outcome
	sentinel string
	by       []string
	narrowed bool
	carried  int64 // the base mutant's id (0 when it lives in another store)
	reused   bool  // carried from a previous run
	owned    bool  // carried from an owner's kill (Request.Owners)
	set      bool
	// lim and tests are the limits and the tests (nil = all) of the run that
	// decided it, predicted that run's predicted seconds when its timeout was
	// per-test (0 otherwise): confirmLimits judges a kill at a per-test
	// limit by them.
	lim       Limits
	tests     []string
	predicted float64
}

// groupPlan is one test command: the files it tests share a canary.
type groupPlan struct {
	key       string
	tc        TestCommand
	cwd       string // real cwd (the module dir)
	moduleRel string
	canary    *canary
	failed    string    // the canary could not run: why
	ended     []float64 // seconds of each mutant run that ended by itself (confirmLimits)
	sizing    sizing    // what per-test limits are sized from (limits.go)
}

type canary struct {
	seconds     float64
	testSeconds float64         // the sum of its tests' durations, parents left out (sizeGroup)
	peak        int64           // the unmutated runs' largest tree, resident bytes (memoryLimits)
	clean       bool            // exit 0: a failing exit with no failing test is a build failure
	excluded    map[string]bool // every canary failure: never credited with a kill
}

type siteRef struct{ file, site int }

type engine struct {
	ctx      context.Context
	s        *store.Store
	req      Request
	root     string
	stderr   io.Writer
	runner   Runner
	cov      map[string]store.FileCoverage
	covered  map[string]bool // paths whose coverage row matches the file's blob
	fps      map[string][]store.Footprint
	results  map[string]store.Test
	peaks    map[string]int64 // each test's stored peak memory (the footprints run's rows; per-test limits)
	limits   limitStats       // the narrowed runs' limits, for the note
	prev     map[identity]store.Mutant
	prevForm map[identity]string // the previous digest of the site's form
	prevKeys map[siteKey]int     // how many previous sites share each key
	// owned are the owners' killed sites (Request.Owners), ownedForm their
	// form's digest, ownedKeys how many sites of each key the owners' runs
	// hold.
	owned     map[identity]store.Mutant
	ownedForm map[identity]string
	ownedKeys map[siteKey]int
	files     []*fileSites
	out       map[siteRef]*siteOutcome
	toRun     []siteRef
	groups    map[string]*groupPlan
	run       *runDir // the run's own dir (rundir.go): its lock, its sessions
	pool      pool
	guard     *memGuard // the runs' memory guard (nil = a runner that runs no process)
	// memWorkers caps the workers by memory (memoryLimits); 0 = no cap.
	memWorkers int
	sch        schemataEngine // the schemata engine (schemata.go); nil = mirrors (workdir.go)
	notes      []string
	unstable   map[string]testresult.Case // worker-only failures
	failing    map[string]bool
	flaky      map[string]testresult.Case // tests failing at random within the run (Failure: why)
	// suspects are the suite's tests with a flaky row in the store (any
	// earlier run, any layer): a kill whose only killer is one of them is
	// run again (confirmKills step 2).
	suspects map[string]bool
	// unconfirmed are, per mutant, the killers whose kill did not happen
	// again when the mutant ran again with its killers only (confirmKills
	// step 2): never credited with that mutant, credited with the rest.
	unconfirmed map[siteRef]map[string]bool
	status      store.RunStatus
	lock        sync.Mutex
}

func newEngine(ctx context.Context, s *store.Store, req Request) (*engine, error) {
	if !filepath.IsAbs(req.Root) {
		return nil, fmt.Errorf("mutate: root %q is not absolute", req.Root)
	}
	if req.Mode == "" {
		req.Mode = ModeChanged
	}
	if req.Mode != ModeChanged && req.Mode != ModeAll {
		return nil, fmt.Errorf("mutate: unknown mode %q", req.Mode)
	}
	if req.TimeoutFactor == 0 {
		req.TimeoutFactor = 10
	}
	if req.MinTimeout == 0 {
		req.MinTimeout = 2
	}
	if req.MemoryFactor == 0 {
		req.MemoryFactor = 4
	}
	if req.MinMemoryMB == 0 {
		req.MinMemoryMB = 1024
	}
	if req.Limits == "" {
		req.Limits = LimitsPerTest
	}
	if req.Limits != LimitsPerTest && req.Limits != LimitsSuite {
		return nil, fmt.Errorf("mutate: unknown limits %q", req.Limits)
	}
	e := &engine{ctx: ctx, s: s, req: req, root: discover.Resolve(req.Root), stderr: req.Stderr, runner: req.Runner,
		cov: map[string]store.FileCoverage{}, covered: map[string]bool{}, fps: map[string][]store.Footprint{},
		results: map[string]store.Test{}, peaks: map[string]int64{}, prev: map[identity]store.Mutant{}, prevForm: map[identity]string{}, prevKeys: map[siteKey]int{},
		owned: map[identity]store.Mutant{}, ownedForm: map[identity]string{}, ownedKeys: map[siteKey]int{},
		out: map[siteRef]*siteOutcome{}, groups: map[string]*groupPlan{}, unstable: map[string]testresult.Case{},
		failing: map[string]bool{}, flaky: map[string]testresult.Case{}, suspects: map[string]bool{}, unconfirmed: map[siteRef]map[string]bool{},
		status: store.RunOK}
	if e.stderr == nil {
		e.stderr = io.Discard
	}
	if e.runner == nil {
		e.runner = &CommandRunner{Verbose: req.Verbose, Stderr: e.stderr}
	}
	if r, ok := e.runner.(*CommandRunner); ok { // a real runner: its runs' memory is watched
		if r.Guard == nil {
			ram, err := machineRAM()
			if err != nil {
				e.note("memory: the machine's RAM is unknown (%v): runs have no memory budget", err)
			}
			r.Guard = newMemGuard(ram, systemMemory, listProcesses, memTick, e.stderr)
		}
		e.guard = r.Guard
	}
	if req.Coverage != 0 {
		rows, err := s.Coverage(ctx, req.Coverage)
		if err != nil {
			return nil, err
		}
		for _, c := range rows {
			e.cov[c.Path] = c
		}
	} else if !req.IncludeUncovered {
		e.note("no coverage layer: every site is uncovered (--include-uncovered runs them)")
	}
	if req.Footprints != 0 {
		rows, err := s.Footprints(ctx, req.Footprints)
		if err != nil {
			return nil, err
		}
		for _, fp := range rows {
			e.fps[fp.Path] = append(e.fps[fp.Path], fp)
		}
		tests, err := s.Tests(ctx, req.Footprints)
		if err != nil {
			return nil, err
		}
		for _, t := range tests {
			if t.Peak > 0 {
				e.peaks[t.Key] = t.Peak
			}
		}
	}
	if req.Results != 0 {
		tests, err := s.Tests(ctx, req.Results)
		if err != nil {
			return nil, err
		}
		for _, t := range tests {
			e.results[t.Key] = t
		}
	}
	if req.Mode == ModeChanged {
		if err := e.loadPrevious(); err != nil {
			return nil, err
		}
	}
	if !req.NoConfirmKills {
		suspects, err := s.FlakyTests(ctx, req.Key.Module, req.Key.Suite)
		if err != nil {
			return nil, err
		}
		e.suspects = suspects
	}
	if err := e.loadOwners(); err != nil {
		return nil, err
	}
	return e, nil
}

func (e *engine) note(format string, args ...any) {
	e.lock.Lock()
	defer e.lock.Unlock()
	e.notes = append(e.notes, fmt.Sprintf(format, args...))
}

// siteKey is where a site is without byte offsets or file lines: its
// function (path, namespace, form, and which of the form's functions in
// start order), its line counted from that function's first line, and the
// mutation. A function whose text is unchanged has the same keys in any
// version of the file, however its lines moved and whichever sites a run
// stored: an impact run stores only the sites it judged, so a key must not
// depend on the others (numbering repeats over a whole form let a covered
// site take the key of a stored uncovered one and run again).
type siteKey struct {
	path, ns, form            string
	fn, line                  int // the function's rank in its form; the site's line - the function's start line
	op, original, replacement string
}

// identity is a site's siteKey and its rank among the sites of that key in
// byte order (equal mutations on one line). n < 0 matches nothing: the
// previous run stored some but not all sites of the key, so which is which
// is unknown.
type identity struct {
	siteKey
	n int
}

// identities is the identity of each of n sites whose keys are key(i) and
// start bytes start(i).
func identities(n int, key func(i int) siteKey, start func(i int) int) []identity {
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return start(order[a]) < start(order[b]) })
	out := make([]identity, n)
	seen := map[siteKey]int{}
	for _, i := range order {
		k := key(i)
		out[i] = identity{k, seen[k]}
		seen[k]++
	}
	return out
}

// formRanks is each function's rank among the functions of its form (same
// namespace and form id) in (start line, start byte) order, by index of fs.
func formRanks(fs []store.Func) []int {
	order := make([]int, len(fs))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		fa, fb := fs[order[a]], fs[order[b]]
		return fa.StartLine < fb.StartLine || fa.StartLine == fb.StartLine && fa.StartByte < fb.StartByte
	})
	out := make([]int, len(fs))
	seen := map[formKey]int{}
	for _, i := range order {
		k := formKey{fs[i].Namespace, fs[i].Form}
		out[i] = seen[k]
		seen[k]++
	}
	return out
}

// loadPrevious reads the previous mutants run of the module's suite (any
// other key).
func (e *engine) loadPrevious() error {
	runID := e.req.BaseMutants
	switch {
	case e.req.Changed != nil && runID == 0:
		return nil // impact mode, the base has no mutants: nothing carries
	case e.req.Changed == nil:
		run, ok, err := e.s.LatestRun(e.ctx, e.req.Key.Module, e.req.Key.Suite, store.Mutants)
		if err != nil || !ok {
			return err
		}
		runID = run.ID
	}
	ms, ids, funcs, err := e.readSites(runID)
	if err != nil {
		return err
	}
	for i, id := range ids {
		e.prev[id] = ms[i]
		e.prevForm[id] = funcs[ms[i].Func].Digest
		e.prevKeys[id.siteKey]++
	}
	return nil
}

// readSites reads a stored mutants run's mutants with each one's identity
// (its function's rank among its form's, base paths renamed onto the
// head) and the functions they belong to.
func (e *engine) readSites(runID int64) ([]store.Mutant, []identity, map[int64]store.Func, error) {
	ms, err := e.s.Mutants(e.ctx, runID)
	if err != nil {
		return nil, nil, nil, err
	}
	funcs, err := e.s.MutantFuncs(e.ctx, runID)
	if err != nil {
		return nil, nil, nil, err
	}
	ranks := map[int64]int{} // func id -> rank in its form
	for _, f := range funcs {
		if _, done := ranks[f.ID]; done {
			continue
		}
		all, err := e.s.Funcs(e.ctx, f.FileVersion)
		if err != nil {
			return nil, nil, nil, err
		}
		for i, r := range formRanks(all) {
			ranks[all[i].ID] = r
		}
	}
	for id, f := range funcs {
		if head, ok := e.req.Renames[f.Path]; ok {
			f.Path = head
			funcs[id] = f
		}
	}
	ids := identities(len(ms), func(i int) siteKey {
		m, f := ms[i], funcs[ms[i].Func]
		return siteKey{f.Path, f.Namespace, f.Form, ranks[f.ID], m.Line - f.StartLine, m.Op, m.Original, m.Replacement}
	}, func(i int) int { return ms[i].StartByte })
	return ms, ids, funcs, nil
}

// loadOwners reads the owners' kills (Request.Owners): the killed sites
// of each owner's run in its own project's functions.
func (e *engine) loadOwners() error {
	for _, o := range e.req.Owners {
		ms, ids, funcs, err := e.readSites(o.Run)
		if err != nil {
			return err
		}
		for i, id := range ids {
			f := funcs[ms[i].Func]
			e.ownedKeys[id.siteKey]++
			if ms[i].Outcome != store.Killed || !inProject(f.Path, o.Project) {
				continue
			}
			e.owned[id] = ms[i]
			e.ownedForm[id] = f.Digest
		}
	}
	return nil
}

// inProject reports whether the repo-relative path lies in the project
// dir ("." holds every path).
func inProject(path, project string) bool {
	return project == "." || path == project || strings.HasPrefix(path, project+"/")
}

// gitBlob is `git hash-object` of content: what measure stores file
// versions under inside git.
func gitBlob(data []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

func (e *engine) addFile(f File) error {
	abs := filepath.Join(e.root, filepath.FromSlash(f.Path))
	data, err := os.ReadFile(abs)
	if err != nil {
		return err
	}
	if f.Blob == "" {
		f.Blob = gitBlob(data)
	}
	fs := &fileSites{File: f, abs: abs, data: data}
	e.files = append(e.files, fs)
	unit, why := mutableUnit(e.root, f.Path, abs, data, e.req.NoReact)
	if unit == nil {
		e.note("%s: %s", f.Path, why)
		return nil
	}
	fs.unit = unit
	fs.sites = fs.unit.sites()
	fs.digests = fs.unit.digests()
	fs.covered = make([]bool, len(fs.sites))
	hit, measured := e.hitLines(f)
	if !measured && !e.req.IncludeUncovered && e.req.Coverage != 0 && len(fs.sites) > 0 {
		e.note("%s: no coverage for this version; its sites are uncovered", f.Path)
	}
	for i, s := range fs.sites {
		fs.covered[i] = e.req.IncludeUncovered || hit.Has(s.Line) || hit.Has(s.AnchorLine)
	}
	fs.ident = fs.unit.identities(f.Path, fs.sites)
	fs.nth = nths(fs.sites)
	count := map[siteKey]int{}
	for _, id := range fs.ident {
		count[id.siteKey]++
	}
	fs.owner = append([]identity(nil), fs.ident...)
	for i, id := range fs.ident {
		if n := e.prevKeys[id.siteKey]; n > 0 && n != count[id.siteKey] {
			fs.ident[i].n = -1
		}
		if n := e.ownedKeys[id.siteKey]; n > 0 && n != count[id.siteKey] {
			fs.owner[i].n = -1
		}
	}
	return nil
}

// identities is the identity of each site of this unit under path, keyed
// on the function row write stores the site under: the store keeps one row
// per namespace, name and start line, the first.
func (u *fileUnit) identities(path string, sites []Site) []identity {
	type row struct {
		ns, name string
		line     int
	}
	rows := u.storeFuncs(0, nil)
	stored := make([]int, len(rows)) // function index -> the index of its stored row
	first := map[row]int{}
	var kept []store.Func
	var keptAt []int
	for i, r := range rows {
		k := row{r.Namespace, r.Name, r.StartLine}
		if j, ok := first[k]; ok {
			stored[i] = j
			continue
		}
		first[k] = i
		stored[i] = i
		kept = append(kept, r)
		keptAt = append(keptAt, i)
	}
	rank := make([]int, len(rows))
	for j, r := range formRanks(kept) {
		rank[keptAt[j]] = r
	}
	return identities(len(sites), func(i int) siteKey {
		s := sites[i]
		fn := stored[owner(u.functions, s.Line, s.Start)]
		return siteKey{path, s.Namespace, s.FormID, rank[fn], s.Line - rows[fn].StartLine, s.Category, s.Original, s.Mutant}
	}, func(i int) int { return sites[i].Start })
}

// nths is each site's store.Mutant.Nth: its 1-based place among the
// sites of its form with the same mutation, in source order. Numbered here
// over every site of the file, so a run that stores only some (impact
// mode, --lines) gives a site the finding key a full run gives it.
func nths(sites []Site) []int {
	out := make([]int, len(sites))
	ids := identities(len(sites), func(i int) siteKey {
		s := sites[i]
		return siteKey{ns: s.Namespace, form: s.FormID, op: s.Category, original: s.Original, replacement: s.Mutant}
	}, func(i int) int { return sites[i].Start })
	for i, id := range ids {
		out[i] = id.n + 1
	}
	return out
}

// mutableUnit is a file's unit with the React operators unless noReact
// (they apply to files that use React), or nil and why it is not mutated.
func mutableUnit(root, path, abs string, data []byte, noReact bool) (*fileUnit, string) {
	if discover.LanguageOf(abs) == "" {
		return nil, "no mutation operators for this file"
	}
	if !utf8.Valid(data) {
		return nil, "not UTF-8, not mutated"
	}
	u := newFileUnit(string(data), abs, root, path)
	u.react = !noReact
	return u, ""
}

// PlanSites is every mutation site of the files (repo-relative paths
// below root) in file order, before coverage decides which run: what
// measure --mutants --plan lists (docs/design-cli.md §2.2). Files with no
// operators or not UTF-8 have none.
func PlanSites(root string, paths []string, noReact bool) ([]Site, error) {
	root = discover.Resolve(root)
	var out []Site
	for _, p := range paths {
		abs := filepath.Join(root, filepath.FromSlash(p))
		data, err := os.ReadFile(abs)
		if err != nil {
			return nil, err
		}
		if u, _ := mutableUnit(root, p, abs, data, noReact); u != nil {
			out = append(out, u.sites()...)
		}
	}
	return out, nil
}

// hitLines is the file's executed lines when the coverage run measured
// this version of it.
func (e *engine) hitLines(f File) (store.Bits, bool) {
	c, ok := e.cov[f.Path]
	if !ok {
		return nil, false
	}
	fv, found, err := e.s.FindFileVersion(e.ctx, f.Path, f.Blob)
	if err != nil || !found || fv.ID != c.FileVersion {
		return nil, false
	}
	return c.Hit, true
}

// carryAndSelect decides each site: uncovered, carried, or to run.
func (e *engine) carryAndSelect() error {
	for fi, f := range e.files {
		for si, s := range f.sites {
			ref := siteRef{fi, si}
			if !f.covered[si] {
				e.out[ref] = &siteOutcome{status: store.Uncovered, set: true}
				continue
			}
			digest := f.digests[formKey{s.Namespace, s.FormID}]
			if m, ok := e.owned[f.owner[si]]; ok && e.ownedForm[f.owner[si]] == digest && (e.req.Lines == nil || e.req.Lines[s.Line]) {
				o := carriedOutcome(m)
				o.owned = true
				e.out[ref] = o
				continue
			}
			prev, had := e.prev[f.ident[si]]
			same := had && e.prevForm[f.ident[si]] == digest
			if e.req.Changed != nil {
				e.impactSite(ref, f, s, prev, had, same)
				continue
			}
			if e.req.Lines != nil && !e.req.Lines[s.Line] {
				if same && prev.Outcome != store.Uncovered {
					e.out[ref] = carriedOutcome(prev)
				}
				continue // not judged in this run
			}
			if same && prev.Outcome == store.Killed && e.killersExist(prev) {
				e.out[ref] = carriedOutcome(prev)
				continue
			}
			e.toRun = append(e.toRun, ref)
		}
	}
	return nil
}

func carriedOutcome(m store.Mutant) *siteOutcome {
	return &siteOutcome{status: m.Outcome, sentinel: m.Sentinel, by: m.KilledBy, narrowed: m.Narrowed, carried: m.ID, reused: true, set: true}
}

// impactSite decides a covered site in impact mode: a changed function's
// site runs; an unchanged one carries the base's outcome when the rules of
// §3.5 allow, runs when they do not (or the base judged it uncovered), and
// is left out when the base never judged it.
func (e *engine) impactSite(ref siteRef, f *fileSites, s Site, prev store.Mutant, had, same bool) {
	lo, hi := f.formSpan(s)
	switch {
	case e.req.Changed(f.Path, lo, hi) || had && !same:
		e.toRun = append(e.toRun, ref)
	case !had:
		// not judged: the base has no outcome and the function did not change
	case prev.Outcome == store.Killed && e.killersExist(prev) && !e.changedAny(prev.KilledBy),
		prev.Outcome == store.Survived && e.survivorCarries(f, s):
		e.out[ref] = carriedOutcome(prev)
	default:
		e.toRun = append(e.toRun, ref)
	}
}

// changedAny reports whether one of the tests is new or in a changed test file.
func (e *engine) changedAny(tests []string) bool {
	for _, t := range tests {
		if e.req.Changes[t] {
			return true
		}
	}
	return false
}

// survivorCarries: a survivor carries when footprints say which tests
// cover it and none of them is new or changed (§3.5).
func (e *engine) survivorCarries(f *fileSites, s Site) bool {
	if e.req.Footprints == 0 {
		return false
	}
	for _, fp := range e.fps[f.Path] {
		if (fp.Lines.Has(s.Line) || fp.Lines.Has(s.AnchorLine)) && e.req.Changes[fp.Test] {
			return false
		}
	}
	return true
}

// killersExist: a carried kill needs every killing test to still exist
// (§3.5); without a results layer the killers cannot be checked and are
// trusted.
func (e *engine) killersExist(m store.Mutant) bool {
	if e.req.Results == 0 {
		return true
	}
	for _, k := range m.KilledBy {
		if _, ok := e.results[k]; !ok {
			return false
		}
	}
	return true
}

// planFor is the test command of a file: the module's, the call's command
// wrapped by its family (measure decides it; nothing is guessed here).
func (e *engine) planFor(*fileSites) (*groupPlan, string) {
	c := e.req.Command
	if c == nil {
		return nil, "no mutant test command: measure the suite with a call"
	}
	key := "module"
	if g := e.groups[key]; g != nil {
		return g, ""
	}
	cwd := discover.Resolve(e.req.ModuleDir)
	g := &groupPlan{key: key, tc: *c, cwd: cwd, moduleRel: testrun.ModuleRel(e.root, cwd)}
	e.groups[key] = g
	return g, ""
}

// runAll runs every selected site, file group by file group.
func (e *engine) runAll(ctx context.Context) error {
	if len(e.toRun) == 0 {
		return nil
	}
	run, err := openRunDir(e.root)
	if err != nil {
		return err
	}
	e.run = run
	if r, ok := e.runner.(*CommandRunner); ok {
		r.Started = run.record // every test run's session, for the reaper of a run that dies
	}
	pool, err := e.newPool()
	if err != nil {
		return err
	}
	e.pool = pool
	byGroup := map[*groupPlan][]siteRef{}
	var order []*groupPlan
	for _, ref := range e.toRun {
		f := e.files[ref.file]
		if f.plan == nil {
			g, hint := e.planFor(f)
			if hint != "" {
				e.note("%s: %s", f.Path, hint)
				e.status = store.RunError
				continue
			}
			f.plan = g
		}
		if _, ok := byGroup[f.plan]; !ok {
			order = append(order, f.plan)
		}
		byGroup[f.plan] = append(byGroup[f.plan], ref)
	}
	for _, g := range order {
		if err := ctx.Err(); err != nil {
			return err
		}
		if e.sch != nil {
			if err := e.sch.prepare(ctx, e, g, byGroup[g]); err != nil {
				return err
			}
		}
		if err := e.runCanary(g); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err // an interrupted canary is no verdict
		}
		if g.failed != "" {
			e.note("%s", g.failed)
			e.status = store.RunError
			continue
		}
		if err := e.runGroup(ctx, g, byGroup[g]); err != nil {
			return err
		}
		e.reap()
	}
	return ctx.Err()
}

// reap kills what the group's finished test runs left running
// (CommandRunner.Reap) and notes it.
func (e *engine) reap() {
	r, ok := e.runner.(interface{ Reap() int })
	if !ok {
		return
	}
	if n := r.Reap(); n > 0 {
		e.note("killed %d process(es) that finished test runs left running", n)
	}
}

// resultsPath is where a run in worker writes its report.
func (g *groupPlan) resultsPath(worker, dir string) string {
	switch {
	case g.tc.GoJSON:
		return ""
	case g.tc.ReportDir != "":
		return filepath.Join(dir, g.tc.ReportDir)
	case g.tc.ReportFile != "":
		return filepath.Join(dir, g.tc.ReportFile)
	}
	return filepath.Join(worker, store.DirName, "results.xml")
}

// newPool is the run's workers: the schemata engine's (schemata.go) when
// Request.Engine asks for it and the call is one it builds (schemataFor),
// else mirrors of the project (workdir.go), with a note saying why when
// schemata was asked for.
func (e *engine) newPool() (pool, error) {
	ok, why := schemataFor(e.req.Engine, e.req.Command)
	if ok {
		s, err := newSchemata(e)
		if err != nil {
			return nil, err
		}
		e.sch = s
		return s, nil
	}
	if why != "" {
		e.note("mutants.engine schemata: %s; this call ran on mirrors", why)
	}
	return newWorkerPool(e.root, e.req.Lang, e.req.MaxWorkers, len(e.toRun), e.req.WorkMaxMB, e.stderr)
}

// once runs the group's tests (nil = all) in a worker and parses the
// report. A run the memory guard killed for the system's sake (Evicted)
// runs again alone: only its own limit judges it.
func (e *engine) once(g *groupPlan, worker string, tests []string, lim Limits) (CommandResult, *testresult.Run, error) {
	res, run, err := e.attempt(g, worker, tests, lim)
	if res.Evicted && e.ctx.Err() == nil {
		lim.Alone = true
		return e.attempt(g, worker, tests, lim)
	}
	return res, run, err
}

// attempt is one run of once.
func (e *engine) attempt(g *groupPlan, worker string, tests []string, lim Limits) (CommandResult, *testresult.Run, error) {
	if e.sch != nil {
		cmd, results, l := e.sch.command(g, worker, tests, lim)
		return e.execute(g, cmd, e.sch.dir(), results, l)
	}
	dir := mappedCwd(worker, e.root, g.cwd)
	results := g.resultsPath(worker, dir)
	if results != "" {
		if g.tc.ReportDir != "" {
			matches, _ := filepath.Glob(filepath.Join(results, "TEST-*.xml"))
			for _, m := range matches {
				_ = os.Remove(m)
			}
		} else {
			_ = os.Remove(results)
			_ = os.MkdirAll(filepath.Dir(results), 0o777)
		}
	}
	return e.execute(g, g.tc.Command(dir, results, tests), dir, results, lim)
}

// execute runs cmd in dir and reads its report (results, or go test -json
// on stdout).
func (e *engine) execute(g *groupPlan, cmd Command, dir, results string, lim Limits) (CommandResult, *testresult.Run, error) {
	if cmd.Prepare != nil {
		if err := cmd.Prepare(); err != nil {
			return CommandResult{}, nil, fmt.Errorf("preparing the run: %v", err)
		}
	}
	res := e.runner.Run(e.ctx, cmd, dir, lim)
	if cmd.Collect != nil {
		if err := cmd.Collect(); err != nil {
			return res, nil, fmt.Errorf("collecting the reports: %v", err)
		}
	}
	var run *testresult.Run
	var err error
	if g.tc.GoJSON {
		run, err = testresult.ParseGoJSON(strings.NewReader(res.Output), dir)
		if err == nil && len(run.Cases) == 0 && !run.BuildFailed {
			err = errors.New("no test events")
		}
	} else {
		run, err = testresult.Load(results, dir, g.tc.Tool)
	}
	if err != nil {
		return res, nil, err
	}
	run.Rebase(g.moduleRel)
	return res, run, nil
}

// runCanary is bug 5's canary: the suite in one unmutated worker. Its
// failing tests are excluded from attribution; those the stored results
// pass (or lack) are worker-unstable and reported, so a test that fails
// only because it runs in a copy can never turn every mutant into a kill.
// With confirmKills, Request.CanaryRepeats more unmutated runs go at the
// same time on other workers (one after the other when the pool has one):
// repeatCanary compares them with the canary. Like the canary, they run
// with no timeout; their trees may hold 0.6 x RAM each (the memory
// budget): a canary over it stops the group (exit 2), the unmutated suite
// alone takes more than mutants can safely run beside.
func (e *engine) runCanary(g *groupPlan) error {
	if g.canary != nil || g.failed != "" {
		return nil
	}
	repeats := 0
	if !e.req.NoConfirmKills {
		repeats = max(0, e.req.CanaryRepeats)
	}
	type unmutated struct {
		res CommandResult
		run *testresult.Run
		err error
	}
	runs := make([]unmutated, 1+repeats)
	var budget int64
	if e.guard != nil {
		budget = e.guard.budget()
	}
	if err := e.parallel(e.ctx, len(runs), func(worker string, i int) error {
		res, run, err := e.once(g, worker, nil, Limits{Memory: budget})
		runs[i] = unmutated{res, run, err}
		return nil
	}); err != nil {
		return err
	}
	res, run, perr := runs[0].res, runs[0].run, runs[0].err
	switch {
	case res.OverMemory:
		g.failed = fmt.Sprintf("canary (%s) outgrew %d MB, 0.6 x RAM: the unmutated suite alone holds more memory than "+
			"mutants can safely run with; no mutant ran", g.key, budget>>20)
		fmt.Fprintf(e.stderr, "coderefinery: %s\n", g.failed)
	case perr != nil:
		g.failed = fmt.Sprintf("canary (%s) wrote no test report: %v", g.key, perr)
	case run.BuildFailed:
		g.failed = fmt.Sprintf("canary (%s) failed to build or collect:\n%s", g.key, lastLines(res.Output, 20))
	}
	if g.failed != "" {
		return nil
	}
	c := &canary{seconds: res.Seconds, clean: res.Code == 0, excluded: map[string]bool{}}
	for _, tc := range run.Cases {
		if !tc.Parent {
			c.testSeconds += tc.Duration
		}
	}
	for _, r := range runs {
		if !r.res.CutShort() {
			c.peak = max(c.peak, r.res.Peak)
		}
	}
	byID := map[string]testresult.Case{}
	for _, tc := range run.Cases {
		byID[tc.ID] = tc
	}
	for _, id := range run.Failing() {
		c.excluded[id] = true
		if t, ok := e.results[id]; ok && (t.Status == store.TestFail || t.Status == store.TestError) {
			e.failing[id] = true
		} else {
			e.unstable[id] = byID[id]
		}
	}
	if n := len(c.excluded); n > 0 {
		fmt.Fprintf(e.stderr, "coderefinery: %d test(s) fail in an unmutated worker and are not credited with kills: %s\n",
			n, strings.Join(sortedSet(c.excluded), " "))
	}
	if !e.req.NoConfirmKills { // failed in this snapshot's results, passes here: it fails at random (confirmKills)
		for _, tc := range run.Cases {
			if t, ok := e.results[tc.ID]; ok && tc.Status == testresult.Pass && (t.Flaky || t.Status == store.TestFail || t.Status == store.TestError) {
				c.excluded[tc.ID] = true
				e.markFlaky(tc.ID, tc, "failed in the measured results, passed in the canary")
			}
		}
	}
	passed := 0
	for _, tc := range run.Cases {
		if tc.Status == testresult.Pass {
			passed++
		}
	}
	if len(c.excluded) > 0 && passed == 0 {
		g.failed = fmt.Sprintf("canary (%s): every test fails in an unmutated worker", g.key)
		return nil
	}
	g.canary = c
	for _, r := range runs[1:] {
		if r.err == nil && !r.res.CutShort() && !r.run.BuildFailed {
			e.repeatCanary(g, run, r.run)
		}
	}
	return nil
}

// repeatCanary compares a repeat of the canary (runCanary) with the canary
// (first), before any mutant (confirmKills): a test that passes in one and
// fails in the other fails at random on unmutated code. It is flaky from the
// first mutant, never credited, and listed as flaky, not worker-unstable or
// failing, when the canary was the run that failed it. Cost: one run of the
// suite per repeat (mutants.canary-repeats, default 1), beside the canary.
func (e *engine) repeatCanary(g *groupPlan, first, again *testresult.Run) {
	status := map[string]testresult.Case{}
	for _, tc := range first.Cases {
		status[tc.ID] = tc
	}
	for _, tc := range again.Cases {
		was, ok := status[tc.ID]
		if !ok || tc.Parent || failed(was.Status) == failed(tc.Status) || !judged(was.Status) || !judged(tc.Status) {
			continue
		}
		c := tc
		if failed(was.Status) {
			c = was
		}
		g.canary.excluded[tc.ID] = true
		delete(e.unstable, tc.ID) // it passed in one run: random, not the worker
		delete(e.failing, tc.ID)
		e.markFlaky(tc.ID, c, "failed on unmutated code in one canary run, passed in another")
	}
}

// failed reports whether a case's status is a failure (fail or error).
func failed(s testresult.Status) bool { return s == testresult.Fail || s == testresult.Error }

// judged reports whether a case ran to a verdict (passed or failed).
func judged(s testresult.Status) bool { return s == testresult.Pass || failed(s) }

// runGroup runs one group's sites on the pool's workers in parallel, a
// narrowed run with per-test limits (limits.go) unless mutants.limits is
// suite, then confirms their timeouts and memory kills (confirmLimits) and
// kills (confirmKills).
func (e *engine) runGroup(ctx context.Context, g *groupPlan, refs []siteRef) error {
	lim := Limits{Timeout: time.Duration(max(e.req.MinTimeout, g.canary.seconds*e.req.TimeoutFactor) * float64(time.Second))}
	lim.Memory, lim.Build = e.memoryLimits(g)
	e.sizeGroup(g)
	if err := e.runSites(ctx, g, refs, runLimits{suite: lim, sized: e.req.Limits == LimitsPerTest}); err != nil {
		return err
	}
	lim, err := e.confirmLimits(ctx, g, refs, lim)
	if err != nil || e.req.NoConfirmKills {
		return err
	}
	return e.confirmKills(ctx, g, refs, lim)
}

// memoryLimits is the group's memory limit of a mutant run, and of one
// that also builds (a schemata fallback; 0 on mirrors, whose canary
// built): max(mutants.min-memory-mb, mutants.memory-factor x the canary's
// peak; the instrumented build's peak too for a run that builds), capped by
// the budget (0.6 x RAM) over the workers. The workers are capped first,
// default or --max-workers, to as many runs of that limit as the budget
// holds (noted), so the cap only binds a single run over the budget. No
// guard (a runner that runs no process): no limit.
func (e *engine) memoryLimits(g *groupPlan) (run, build int64) {
	if e.guard == nil {
		return 0, 0
	}
	least := int64(e.req.MinMemoryMB) << 20
	want := memoryLimit(least, e.req.MemoryFactor, g.canary.peak)
	budget := e.guard.budget()
	if n := e.pool.size(); e.memWorkers == 0 {
		if fit := memoryWorkers(n, budget, want); fit < n {
			e.memWorkers = fit
			e.note("memory: %d worker(s), not %d: a run may hold %d MB (max(mutants.min-memory-mb %d, %g x the canary's peak %d MB)) "+
				"and the runs share 0.6 x RAM, %d MB", fit, n, want>>20, e.req.MinMemoryMB, e.req.MemoryFactor, g.canary.peak>>20, budget>>20)
		}
	}
	run = capLimit(want, budget, e.size())
	if e.sch != nil {
		build = capLimit(memoryLimit(least, e.req.MemoryFactor, max(g.canary.peak, e.sch.buildPeak())), budget, e.size())
	}
	return run, build
}

// size is how many workers run at once: the pool's, capped by memory
// (memWorkers).
func (e *engine) size() int {
	if e.memWorkers > 0 {
		return min(e.pool.size(), e.memWorkers)
	}
	return e.pool.size()
}

// runSites runs each site (runSite) on the pool's workers in parallel and
// keeps its outcome.
func (e *engine) runSites(ctx context.Context, g *groupPlan, refs []siteRef, rl runLimits) error {
	return e.parallel(ctx, len(refs), func(worker string, i int) error {
		o, err := e.runSite(g, worker, refs[i], rl)
		if err != nil {
			return err
		}
		e.lock.Lock()
		e.out[refs[i]] = o
		e.lock.Unlock()
		return nil
	})
}

// confirmLimits never kills a mutant by timeout because the machine was
// slow, nor by a per-test limit (limits.go) that was too tight. The timeout
// is a multiple of the canary, one unmutated run alone (its build possibly
// cached), while every mutant rebuilds the code and runs beside the other
// workers: under load, a mutant whose tests end can outlast it, and a
// survivor became a <timeout> kill at random (diff's e2e of never-judged
// survivors failed so under load 10-17). After the group's sites ran, each
// <timeout> kill runs again, once, beside the other kills it runs again
// only, with the timeout raised to the factor times the median run of the
// group that ended by itself (the mutants' own baseline under this load;
// never below the suite's timeout). Only a mutant that times out again is a
// kill by timeout; one that ends takes the outcome of that run. A kill whose
// timeout is already at least the raised one (the minimum timeout
// dominates: --min-timeout 300 against mutant runs of a few seconds) is
// confirmed as it is: running it again would wait for the same timeout, so
// a mutant that hangs cost it twice (benchmark v0.2.0: flask's and bytes'
// two hanging mutants added a second 300 s round to each run, most of the
// doubling first put on confirmKills).
//
// A kill at a per-test limit (limits.go): a <memory> kill runs again with
// the suite's limits, and so does a <timeout> kill unless its limit held
// heldMargin x what its run takes, by the group's narrowed runs that ended
// (held: the load, the rebuilds) and by its tests run again on unmutated
// code (fits: the tests' own time, which their stored durations may
// under-report). A runaway costs its per-test timeout and that short
// unmutated run; a run the limit cut short for want of time is judged with
// the suite's limits, as under mutants.limits suite.
//
// It returns the suite's limits with the raised timeout, which the
// confirmation runs after it use too. Cost: one run per kill run again, up
// to the raised timeout (the suite's memory limit), and one unmutated run of
// the covering tests per <timeout> kill at a per-test limit that held; none
// for a group whose kills are confirmed as they are.
func (e *engine) confirmLimits(ctx context.Context, g *groupPlan, refs []siteRef, lim Limits) (Limits, error) {
	if s := median(g.ended); s > 0 {
		lim.Timeout = max(lim.Timeout, time.Duration(s*e.req.TimeoutFactor*float64(time.Second)))
	}
	var again, held []siteRef
	for _, ref := range refs {
		o := e.out[ref]
		switch {
		case o.sentinel == store.SentinelMemory && o.lim.Memory < lim.Memory:
			e.limits.memoryAgain++
		case o.sentinel != store.SentinelTimeout || o.lim.Timeout >= lim.Timeout:
			continue // no kill by timeout, or the same timeout again would decide nothing new
		case o.predicted > 0 && g.held(o):
			held = append(held, ref)
			continue
		case o.predicted > 0:
			e.limits.timeoutsAgain++
		}
		again = append(again, ref)
	}
	fit, err := e.fits(ctx, g, held, lim)
	if err != nil {
		return lim, err
	}
	for i, ref := range held {
		if fit[i] {
			e.limits.keptTimeouts++
		} else {
			e.limits.timeoutsAgain++
			again = append(again, ref)
		}
	}
	before := map[siteRef]string{}
	for _, ref := range again {
		before[ref] = e.out[ref].sentinel
	}
	if err := e.runSites(ctx, g, again, runLimits{suite: lim}); err != nil {
		return lim, err
	}
	ended, fitted := 0, 0
	for _, ref := range again {
		switch was, now := before[ref], e.out[ref].sentinel; {
		case was == store.SentinelTimeout && now != store.SentinelTimeout:
			ended++
		case was == store.SentinelMemory && now != store.SentinelMemory:
			fitted++
		}
	}
	if ended > 0 {
		e.note("%d <timeout> kill(s) not confirmed: the mutant ended when run again with a %s timeout", ended, lim.Timeout.Round(time.Millisecond))
	}
	if fitted > 0 {
		e.note("%d <memory> kill(s) not confirmed: the run fit the suite's %d MB limit when run again", fitted, lim.Memory>>20)
	}
	return lim, nil
}

// median is the middle of seconds (the mean of the two middle ones); 0
// when there are none.
func median(seconds []float64) float64 {
	if len(seconds) == 0 {
		return 0
	}
	s := slices.Sorted(slices.Values(seconds))
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// parallel calls fn for items 0..n-1 on min(n, pool limit) workers, each
// worker taking the next item; an interrupted run is no verdict.
func (e *engine) parallel(ctx context.Context, n int, fn func(worker string, i int) error) error {
	count := min(n, e.size())
	workers := make([]string, count)
	for i := range workers {
		w, err := e.pool.worker(i)
		if err != nil {
			return err
		}
		workers[i] = w
	}
	pending := make(chan int, n)
	for i := range n {
		pending <- i
	}
	close(pending)
	var wg sync.WaitGroup
	errs := make([]error, count)
	for k, w := range workers {
		wg.Add(1)
		go func(k int, worker string) {
			defer wg.Done()
			for i := range pending {
				if ctx.Err() != nil {
					errs[k] = ctx.Err()
					return
				}
				err := fn(worker, i)
				if err == nil {
					err = ctx.Err() // an interrupted run is no verdict
				}
				if err != nil {
					errs[k] = err
					return
				}
			}
		}(k, w)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err // once, not once per worker
	}
	return errors.Join(errs...)
}

// confirmKills never credits a kill to a test that fails at random within
// the run (final benchmark 2026-11-09, bug 2: ripgrep's racing `ignore`
// tests were credited with 17 kills of globset mutants that survive when
// the tests run one at a time). Before any mutant, repeatCanary has run the
// suite on unmutated code once more (Request.CanaryRepeats): a test whose
// status differed is flaky from the start. After the group's sites ran:
//
//  1. every test credited with a kill runs on unmutated code once in each
//     worker at the same time (the load the mutants ran under); one that
//     fails is flaky. This is the guarantee: a test that fails on unmutated
//     code within the run never keeps a kill. A run the timeout cut short,
//     that wrote no report or failed to build is no verdict (load, not the
//     test);
//  2. a kill runs again on the mutant with its killers only when there is a
//     reason to doubt it (doubted): no killer's footprint executes the site
//     (the full suite killed a site whose footprints say none of its
//     killers runs it), or its only killer is a suspect (a test with a flaky
//     row in the store, or one the measured results lack). A killer the run
//     reports passing, in a run that ended, loses that kill only: the kill
//     is not confirmed. It is not flaky: a test is flaky when it fails on
//     unmutated code (the canary runs, step 1). A kill that does not happen
//     twice says the mutant's effect on that test is random as much as the
//     test: a mutant with undefined behaviour (bytes' pointer-tag mutants
//     in unsafe code crash a random subset of their killers with SIGSEGV,
//     SIGABRT or SIGTRAP) made deterministic tests "flaky" and took every
//     kill of the run from them (benchmark v0.2.0, finding 2). A killer the
//     run does not report (not run, skipped) is no verdict either. A race
//     that fails a test under the load of the first run rarely fails it
//     twice. A <timeout> kill has no killer: confirmLimits confirmed it;
//  3. flaky tests lose every kill of the run and are never credited after
//     it, unconfirmed killers lose their mutant; a mutant left with no
//     killer runs once more without them (its covering tests, a survivor
//     confirmed with the full suite).
//
// Cost: one run of the suite (the canary repeat), one run of the killers
// per worker per test command, one run per doubted kill (the killers only:
// a few tests; none on a suite whose kills all come from covering tests
// and that has no flaky history), and one or two per mutant of step 3
// (none on a suite whose tests do not fail at random). Before the v0.2.0
// benchmark step 2 re-ran every kill: one more run per kill (ripgrep, whose
// mutants never time out: 9.2 -> 13.4 min).
func (e *engine) confirmKills(ctx context.Context, g *groupPlan, refs []siteRef, lim Limits) error {
	killers := map[string]bool{}
	for _, ref := range refs {
		for _, id := range e.out[ref].by {
			killers[id] = true
		}
	}
	if len(killers) == 0 {
		return nil
	}
	ids := sortedSet(killers)
	if !g.tc.Selects || len(ids) > maxSelected {
		ids = nil
	}
	err := e.parallel(ctx, min(len(refs), e.size()), func(worker string, _ int) error {
		res, run, err := e.once(g, worker, ids, lim)
		if err != nil || res.CutShort() || run.BuildFailed {
			return nil // no report, a run cut short or a build that failed: no verdict
		}
		for _, id := range run.Failing() {
			if killers[id] {
				e.markFlaky(id, caseOf(run, id), "fails on unmutated code")
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	var again []siteRef
	for _, ref := range refs {
		if o := e.out[ref]; len(o.by) > 0 && e.doubted(ref, o) {
			again = append(again, ref)
		}
	}
	dropped := 0
	err = e.parallel(ctx, len(again), func(worker string, i int) error {
		ref := again[i]
		by := e.out[ref].by
		tests := by
		if !g.tc.Selects || len(tests) > maxSelected {
			tests = nil
		}
		return e.mutated(worker, ref, func() {
			res, run, err := e.once(g, worker, tests, lim)
			if err != nil || res.CutShort() || run.BuildFailed {
				return // no verdict
			}
			for _, id := range by {
				if c, ok := caseIn(run, id); ok && c.Status == testresult.Pass {
					e.lock.Lock()
					if e.unconfirmed[ref] == nil {
						e.unconfirmed[ref] = map[string]bool{}
					}
					e.unconfirmed[ref][id] = true
					dropped++
					e.lock.Unlock()
				}
			}
		})
	})
	if err != nil || len(e.flaky) == 0 && dropped == 0 {
		return err
	}
	if dropped > 0 {
		e.note("%d kill(s) not confirmed: the killer passed when its mutant ran again with its killers only", dropped)
	}
	return e.uncredit(ctx, g, refs, lim)
}

// doubted reports whether a kill runs again with its killers only
// (confirmKills step 2): no killer's footprint executes the site, or its
// only killer is a suspect, so dropping that killer would turn the kill
// into a survivor.
func (e *engine) doubted(ref siteRef, o *siteOutcome) bool {
	if !o.narrowed && e.req.Footprints != 0 && !e.anyCovers(ref, o.by) {
		return true
	}
	return len(o.by) == 1 && e.suspect(o.by[0])
}

// suspect reports whether a test has a flaky history in the store, or is
// one the measured results lack (a results layer exists and has no row for
// it).
func (e *engine) suspect(id string) bool {
	if e.suspects[id] {
		return true
	}
	_, known := e.results[id]
	return e.req.Results != 0 && !known
}

// uncredit drops the flaky tests from every kill of refs and excludes them
// from attribution, and each unconfirmed killer from its mutant; a mutant
// left with no killer runs again without them (runSite).
func (e *engine) uncredit(ctx context.Context, g *groupPlan, refs []siteRef, lim Limits) error {
	for id := range e.flaky {
		g.canary.excluded[id] = true
	}
	var orphans []siteRef
	for _, ref := range refs {
		o := e.out[ref]
		if len(o.by) == 0 {
			continue
		}
		kept := o.by[:0]
		for _, id := range o.by {
			if !g.canary.excluded[id] && !e.unconfirmed[ref][id] {
				kept = append(kept, id)
			}
		}
		if o.by = kept; len(kept) == 0 {
			orphans = append(orphans, ref)
		}
	}
	return e.runSites(ctx, g, orphans, runLimits{suite: lim})
}

// anyCovers reports whether a footprint says one of tests runs the site.
func (e *engine) anyCovers(ref siteRef, tests []string) bool {
	f := e.files[ref.file]
	s := f.sites[ref.site]
	set := map[string]bool{}
	for _, id := range tests {
		set[id] = true
	}
	for _, fp := range e.fps[f.Path] {
		if set[fp.Test] && (fp.Lines.Has(s.Line) || fp.Lines.Has(s.AnchorLine)) {
			return true
		}
	}
	return false
}

// markFlaky records a test that failed at random within the run (the first
// reason stays); a canary failure is excluded already and stays unstable.
func (e *engine) markFlaky(id string, c testresult.Case, why string) {
	e.lock.Lock()
	defer e.lock.Unlock()
	if _, ok := e.flaky[id]; ok || e.unstable[id].ID != "" || e.failing[id] {
		return
	}
	c.Status, c.Failure = testresult.Fail, why
	e.flaky[id] = c
}

// covering is the tests whose footprint executes the site, minus the
// canary's failures and skip (the site's unconfirmed killers); nil when the
// run cannot be narrowed.
func (e *engine) covering(g *groupPlan, f *fileSites, s Site, skip map[string]bool) []string {
	if !g.tc.Selects || e.req.Footprints == 0 {
		return nil
	}
	set := map[string]bool{}
	for _, fp := range e.fps[f.Path] {
		if (fp.Lines.Has(s.Line) || fp.Lines.Has(s.AnchorLine)) && !g.canary.excluded[fp.Test] && !skip[fp.Test] {
			set[fp.Test] = true
		}
	}
	if len(set) == 0 || len(set) > maxSelected {
		return nil
	}
	return sortedSet(set)
}

// runSite applies one mutant in the worker's copy, runs its covering tests
// (a survivor is confirmed with the full suite) and puts the file back.
func (e *engine) runSite(g *groupPlan, worker string, ref siteRef, rl runLimits) (*siteOutcome, error) {
	f := e.files[ref.file]
	s := f.sites[ref.site]
	if !bytes.Equal(f.data[s.Start:s.End], []byte(s.Original)) {
		fmt.Fprintf(e.stderr, "Skipped %s:%d %s; source bytes moved\n", f.Path, s.Line, s.Description())
		return &siteOutcome{status: store.Survived, set: true}, nil
	}
	if e.runner.IsVerbose() {
		e.lock.Lock()
		fmt.Fprintf(e.stderr, "%s:%d %s\n", f.Path, s.Line, s.Description())
		e.lock.Unlock()
	}
	var o *siteOutcome
	skip := e.unconfirmed[ref] // set between the group's phases, read-only during one
	err := e.mutated(worker, ref, func() {
		tests := e.covering(g, f, s, skip)
		o = e.decide(g, worker, tests, rl, skip)
		if tests != nil {
			if o.status == store.Killed || e.req.NoConfirmSurvivors {
				o.narrowed = true
			} else {
				o = e.decide(g, worker, nil, rl, skip)
			}
		}
	})
	return o, err
}

// mutated calls fn with the site applied in the worker's copy, then puts
// the file back.
func (e *engine) mutated(worker string, ref siteRef, fn func()) error {
	if e.sch != nil {
		return e.sch.mutated(worker, ref, e.files[ref.file], fn)
	}
	f := e.files[ref.file]
	s := f.sites[ref.site]
	dest := filepath.Join(worker, filepath.FromSlash(f.Path))
	if err := os.WriteFile(dest, applySite(f.data, s.Start, s.End, s.Mutant), 0o666); err != nil {
		return err
	}
	defer func() { _ = os.WriteFile(dest, f.data, 0o666) }()
	fn()
	return nil
}

// decide runs tests (nil = all) once, with the limits of rl (a narrowed
// run's per-test ones when sized: perTest), and classifies (judge); a run
// that ended by itself counts in the group's baselines (confirmLimits).
func (e *engine) decide(g *groupPlan, worker string, tests []string, rl runLimits, skip map[string]bool) *siteOutcome {
	lim, predicted := rl.suite, 0.0
	if rl.sized && tests != nil {
		lim, predicted = e.perTest(g, tests, rl.suite)
	}
	res, run, err := e.once(g, worker, tests, lim)
	o := e.judge(g, res, run, err, skip)
	o.lim, o.tests, o.predicted = lim, tests, predicted
	if !res.CutShort() {
		e.lock.Lock()
		g.ended = append(g.ended, res.Seconds)
		if predicted > 0 {
			g.sizing.ratios = append(g.sizing.ratios, res.Seconds/predicted)
		}
		e.lock.Unlock()
	}
	return o
}

// judge classifies a run: a tree that outgrew its memory limit kills
// (<memory>: the mutant changed what the tests allocate, the 2026-12-20
// kernel panics); a timeout kills (<timeout>); exit 0 survives; failing
// tests outside the canary's kill; a run with no report or a build failure
// kills (<build>), and so does a failing exit with no test failing when the
// canary was clean; a failing exit whose failing tests are all excluded
// (the canary's failures, flaky ones, and skip: the site's unconfirmed
// killers) survives (bug 5).
func (e *engine) judge(g *groupPlan, res CommandResult, run *testresult.Run, err error, skip map[string]bool) *siteOutcome {
	if res.OverMemory {
		return &siteOutcome{status: store.Killed, sentinel: store.SentinelMemory, set: true}
	}
	if res.TimedOut {
		return &siteOutcome{status: store.Killed, sentinel: store.SentinelTimeout, set: true}
	}
	switch {
	case res.Code == 0:
		return &siteOutcome{status: store.Survived, set: true}
	case err != nil:
		return &siteOutcome{status: store.Killed, sentinel: store.SentinelBuild, set: true}
	}
	failing := run.Failing()
	var by []string
	for _, id := range failing {
		if !g.canary.excluded[id] && !skip[id] {
			by = append(by, id)
		}
	}
	switch {
	case len(by) > 0:
		return &siteOutcome{status: store.Killed, by: by, set: true}
	case run.BuildFailed || g.canary.clean && len(failing) == 0:
		return &siteOutcome{status: store.Killed, sentinel: store.SentinelBuild, set: true}
	}
	return &siteOutcome{status: store.Survived, set: true}
}

func (e *engine) report(seconds float64) Report {
	rep := Report{Status: e.status, Seconds: seconds}
	for fi, f := range e.files {
		for si, s := range f.sites {
			o := e.out[siteRef{fi, si}]
			if o == nil || !o.set {
				continue
			}
			m := Mutant{Path: f.Path, Namespace: s.Namespace, Form: s.FormID, Mutant: store.Mutant{
				Site: s.ID, Line: s.Line, StartByte: s.Start, EndByte: s.End, Op: s.Category, Original: s.Original,
				Replacement: s.Mutant, Label: s.Label, Outcome: o.status, Sentinel: o.sentinel, Narrowed: o.narrowed,
				CarriedFrom: o.carried, KilledBy: o.by, Nth: f.nth[si],
			}}
			rep.Mutants = append(rep.Mutants, m)
			switch {
			case o.reused:
				rep.Carried++
			case o.status != store.Uncovered:
				rep.Ran++
			}
			if o.owned {
				rep.Owned++
			}
			switch o.status {
			case store.Killed:
				rep.Killed++
			case store.Survived:
				rep.Survived++
			default:
				rep.Uncovered++
			}
		}
	}
	for id := range e.unstable {
		rep.Unstable = append(rep.Unstable, id)
	}
	sort.Strings(rep.Unstable)
	if len(e.failing) > 0 {
		rep.Failing = sortedSet(e.failing)
	}
	for id := range e.flaky {
		rep.Flaky = append(rep.Flaky, id)
	}
	sort.Strings(rep.Flaky)
	notes := append([]string(nil), e.notes...)
	if len(rep.Unstable) > 0 {
		notes = append(notes, fmt.Sprintf("%d worker-unstable test(s) not credited: %s", len(rep.Unstable), strings.Join(rep.Unstable, " ")))
	}
	if len(rep.Flaky) > 0 {
		notes = append(notes, fmt.Sprintf("%d flaky test(s) not credited: %s", len(rep.Flaky), strings.Join(rep.Flaky, " ")))
	}
	if len(rep.Failing) > 0 {
		notes = append(notes, fmt.Sprintf("%d test(s) failing before mutation not credited", len(rep.Failing)))
	}
	if rep.Owned > 0 {
		notes = append(notes, fmt.Sprintf("own-project-first: %d site(s) other projects' own suites kill in the baseline kept "+
			"their outcome, not re-run", rep.Owned))
	}
	notes = append([]string{fmt.Sprintf("%d killed, %d survived, %d uncovered (%d run, %d carried)",
		rep.Killed, rep.Survived, rep.Uncovered, rep.Ran, rep.Carried)}, notes...)
	rep.Note = strings.Join(notes, "; ")
	return rep
}

// write stores the run in one transaction: file versions, functions (with
// the mutate form id and digest), the canary's worker-unstable tests and
// the flaky ones (rows with a prefixed Failure), the mutants and their
// killers, then Finish.
func (e *engine) write(ctx context.Context, rep *Report) error {
	key := e.req.Key
	key.Layer, key.Producer = store.Mutants, Producer
	idx := 0
	return e.s.Update(ctx, func(tx *store.Tx) error {
		for fi, f := range e.files {
			if f.unit == nil {
				continue
			}
			fv, err := tx.FileVersion(f.Path, f.Blob, len(f.unit.lines))
			if err != nil {
				return err
			}
			funcs := f.unit.storeFuncs(fv, f.digests)
			if err := tx.Funcs(funcs); err != nil {
				return err
			}
			for si, s := range f.sites {
				o := e.out[siteRef{fi, si}]
				if o == nil || !o.set {
					continue
				}
				rep.Mutants[idx].Func = funcs[owner(f.unit.functions, s.Line, s.Start)].ID
				idx++
			}
		}
		rw, err := tx.NewRun(e.req.Snapshot, key)
		if err != nil {
			return err
		}
		var rows []store.Test
		row := func(id string, c testresult.Case, prefix string) store.Test {
			return store.Test{Key: id, Locator: c.Locator, File: c.File, Suite: c.Suite, Name: c.Name, Base: c.Base, Parent: c.Parent,
				Status: store.TestStatus(c.Status), Duration: c.Duration, Flaky: prefix == flakyPrefix, Failure: prefix + c.Failure}
		}
		for _, id := range rep.Unstable {
			rows = append(rows, row(id, e.unstable[id], unstablePrefix))
		}
		for _, id := range rep.Flaky {
			rows = append(rows, row(id, e.flaky[id], flakyPrefix))
		}
		if err := rw.Tests(rows); err != nil {
			return err
		}
		ms := make([]store.Mutant, len(rep.Mutants))
		for i := range rep.Mutants {
			ms[i] = rep.Mutants[i].Mutant
		}
		if err := rw.Mutants(ms); err != nil {
			return err
		}
		for i := range ms {
			rep.Mutants[i].ID = ms[i].ID
		}
		if err := rw.Finish(e.status, rep.Note, rep.Seconds); err != nil {
			return err
		}
		rep.Run = rw.ID()
		return nil
	})
}

// storeFuncs is the unit's functions as store rows of file version fv:
// Form is the mutate form id, Digest the form digest differential runs
// compare (functions.go).
func (u *fileUnit) storeFuncs(fv int64, digests map[formKey]string) []store.Func {
	out := make([]store.Func, len(u.functions))
	for i, fn := range u.functions {
		k := u.formKey(i)
		out[i] = store.Func{FileVersion: fv, Namespace: fn.Namespace, Name: fn.Name, Form: k.ID, StartLine: fn.StartLine,
			EndLine: fn.EndLine, StartByte: fn.StartByte, EndByte: fn.EndByte, Complexity: fn.Complexity, Digest: digests[k]}
	}
	return out
}

// lastLines is the last n lines of output.
func lastLines(output string, n int) string {
	lines := coverage.SplitLines(output)
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// maxSelected: more covering tests than this run the full suite (an argv
// that long would be slower than the suite, and may pass ARG_MAX).
const maxSelected = 200

// caseOf is the run's case of id (one with the id only when the run has
// none).
func caseOf(run *testresult.Run, id string) testresult.Case {
	if c, ok := caseIn(run, id); ok {
		return c
	}
	return testresult.Case{ID: id}
}

// caseIn is the run's case of id, if the run reports one.
func caseIn(run *testresult.Run, id string) (testresult.Case, bool) {
	for _, c := range run.Cases {
		if c.ID == id {
			return c, true
		}
	}
	return testresult.Case{}, false
}

func sortedSet(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
