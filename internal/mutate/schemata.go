package mutate

// The schemata engine (docs/design-mutants-engine.md), opted into with
// mutants.engine "schemata" (per project: projects.<dir>.mutants.engine)
// for go test, cargo test and cargo nextest calls: no worker mirrors the
// project. Every site of the group's mutated files is compiled into one
// instrumented copy of its file, each behind a switch on a mutant id read
// once from CODEREFINERY_MUTANT; the copies reach the build without
// touching the project: go's -overlay (schemata_go.go), a rustc wrapper
// compiling the crate from a sparse copy of the project
// (schemata_rust.go). One build serves every mutant; a run executes the
// tests with the mutant's id. A site the switch cannot hold (a constant
// expression, a pattern, a switch that does not compile) runs today's way
// without a mirror: rebuilt with that one mutant applied (a per-worker
// overlay for Go, a fallback slot's copy and target dir for Rust).
//
// Everything the run writes lives in its run dir's scratch (rundir.go: a
// dir under the system temp named from <root>/.coderefinery/work/mutants/
// <run>/, which holds the lock: overlays, instrumented files, binaries,
// go's own temp dir, cargo's sparse copies and target dirs, results), plus
// each worker's TMPDIR under the system temp, named from the worker's path.
// Nothing lands in the project while tests run, so cargo never sees a
// changed file in a package dir (a build script without rerun-if-changed
// would rebuild its package for every mutant); go needs none of it (its
// build cache keys on content, and ./... skips dot dirs) and takes the
// same layout. The run removes it when it ends; a run whose owner died
// (kill -9, a crash) is removed by the next run's reaper, with the test
// processes it left.
//
// The decisions of measure.go (canary, decide, confirmLimits,
// confirmKills, uncredit, confirm-survivors, narrowing, carry and
// own-project-first) are untouched: only once and mutated dispatch here.

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
)

// The engines (Request.Engine, config mutants.engine) and the switch
// variable of the schemata engine.
const (
	EngineMirrors  = "mirrors"             // a copy of the project per worker (workdir.go); the default
	EngineSchemata = "schemata"            // go test and cargo calls: one build behind switches, no copy
	MutantEnv      = "CODEREFINERY_MUTANT" // the active mutant's switch id; 0 or unset = none
)

// schemataFor reports whether the call runs on the schemata engine: it is
// asked for and the call is one the engine builds (go test without
// coverage flags, schemata_go.go; cargo test or cargo nextest without
// coverage instrumentation or a reused build, schemata_rust.go).
// Otherwise it runs on mirrors; why says why when schemata was asked for.
func schemataFor(engine string, tc *TestCommand) (ok bool, why string) {
	if engine != EngineSchemata {
		return false, ""
	}
	if tc == nil || tc.Call == nil {
		return false, "the call is not go test, cargo test or cargo nextest"
	}
	switch tc.Call.Runner {
	case "go test":
		if usesCover(tc.Call.Argv) {
			return false, "the call has a coverage flag, which go test -overlay does not reach"
		}
	case "cargo test", "cargo nextest":
		if why := rustMirrorsOnly(tc.Call); why != "" {
			return false, why
		}
	default:
		return false, "the call is not go test, cargo test or cargo nextest"
	}
	return true, ""
}

// schemataEngine is one call's schemata run, for go test (goSchemata) or
// cargo (rustSchemata): a pool whose workers are slots, not copies.
type schemataEngine interface {
	pool
	// prepare builds the group's instrumented tests once, before its canary.
	prepare(ctx context.Context, e *engine, g *groupPlan, refs []siteRef) error
	// mutated calls fn with the site active in the worker.
	mutated(worker string, ref siteRef, f *fileSites, fn func()) error
	// command is a run of tests (nil = all) in the worker, from dir(): the
	// command, its report path and the limits to use.
	command(g *groupPlan, worker string, tests []string, lim Limits) (Command, string, Limits)
	dir() string
	stats() string
	// buildPeak is the largest tree of the engine's own builds, resident
	// bytes: what a fallback run, which builds, may hold beside its tests.
	buildPeak() int64
}

// newSchemata is the call's schemata engine (schemataFor said yes).
func newSchemata(e *engine) (schemataEngine, error) {
	if e.req.Command.Call.Runner == "go test" {
		return newGoSchemata(e)
	}
	return newRustSchemata(e)
}

// workerName is a schemata worker dir's name inside its run dir.
var workerName = regexp.MustCompile(`^w[0-9]+$`)

// schemataTemp is a schemata worker's TMPDIR: under the system temp (a
// test's temp project inside the repo would sit in the user's git
// repository, design-cli §3.7), named from the worker's path.
func schemataTemp(worker string) string {
	sum := sha1.Sum([]byte(worker))
	return filepath.Join(os.TempDir(), "coderefinery-mutants-"+hex.EncodeToString(sum[:6]))
}

// removeTemp empties a temp dir through an os.Root (emptyDir) and removes
// it; a missing one is not an error.
func removeTemp(dir string) error {
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := emptyDir(dir); err != nil {
		return err
	}
	return os.Remove(dir)
}

// schWorker is one worker: no copy of the project, only its run state.
type schWorker struct {
	dir      string // <run>/w<i>: its results, and the Go fallback's mutated file and overlay
	tmp      string // its TMPDIR
	mutant   int    // the switch id of the active mutant (0 = none)
	fallback string // the fallback's state of the active mutant: Go's overlay, a Rust slot ("" = none)
}

// schBase is the state every schemata engine shares: its workers, which
// sites are switched (their ids) and which fall back, and the counts of
// its run's note.
type schBase struct {
	run    *runDir
	cwd    string  // the module dir: where every command starts
	factor float64 // Request.TimeoutFactor
	limit  int
	guard  *memGuard // measures the builds' memory (nil = none)

	ids map[siteRef]int // the switched sites' ids

	mu           sync.Mutex
	workers      map[string]*schWorker
	order        []string
	fell         map[siteRef]string // the fallback sites, with why
	next         int                // the last switch id given
	builds       int                // builds of the instrumented tests
	buildSeconds float64            // their wall time
	builtPeak    int64              // the largest tree of a session (session), resident bytes
	fallbackRuns int
	prepared     bool
}

func newSchBase(e *engine) schBase {
	return schBase{run: e.run, cwd: discover.Resolve(e.req.ModuleDir), factor: e.req.TimeoutFactor, guard: e.guard,
		limit: workerCount(len(e.toRun), e.req.MaxWorkers), ids: map[siteRef]int{}, workers: map[string]*schWorker{},
		fell: map[siteRef]string{}}
}

// worker is worker i, made on first use (pool).
func (s *schBase) worker(i int) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.order) <= i {
		dir := filepath.Join(s.run.scratch, "w"+strconv.Itoa(len(s.order)))
		w := &schWorker{dir: dir, tmp: schemataTemp(dir)}
		if err := os.MkdirAll(dir, 0o777); err != nil {
			return "", err
		}
		if err := removeTemp(w.tmp); err != nil {
			return "", err
		}
		if err := os.MkdirAll(w.tmp, 0o700); err != nil {
			return "", err
		}
		s.workers[dir] = w
		s.order = append(s.order, dir)
	}
	return s.order[i], nil
}

func (s *schBase) size() int { return s.limit }

// close is a no-op: everything a worker holds is in the run dir (and its
// temp, named from it), which the engine removes when the run ends.
func (s *schBase) close() error { return nil }

func (s *schBase) dir() string { return s.cwd }

func (s *schBase) get(worker string) *schWorker {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.workers[worker]
}

// session runs one of the engine's own commands (a build, a listing)
// from the module dir with env added: its own session, recorded in the run
// dir (a kill -9 of measure leaves it to the next run's reaper) and killed
// with its tree when ctx ends; the memory guard measures its tree, never
// kills it (buildPeak). It returns stdout and stderr.
func (s *schBase) session(ctx context.Context, argv, env []string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = s.cwd
	cmd.Env = append(os.Environ(), env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		killTree(cmd.Process.Pid)
		return nil
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Start()
	if err == nil {
		s.run.record(cmd.Process.Pid)
		var w *watch
		if s.guard != nil {
			w = s.guard.watch(cmd.Process.Pid, 0, false)
		}
		err = cmd.Wait()
		if w != nil {
			seen := s.guard.done(w)
			s.mu.Lock()
			s.builtPeak = max(s.builtPeak, seen.peak)
			s.mu.Unlock()
		}
	}
	return stdout.Bytes(), stderr.Bytes(), err
}

func (s *schBase) buildPeak() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.builtPeak
}

// tempEnv is the worker's TMPDIR, TMP and TEMP, and its active mutant.
func (s *schBase) tempEnv(w *schWorker) []string {
	var env []string
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		env = append(env, k+"="+w.tmp)
	}
	return append(env, MutantEnv+"="+strconv.Itoa(w.mutant))
}

// fallBack sends refs to the fallback (none of them switched); a site
// keeps the first reason it fell back for.
func (s *schBase) fallBack(refs []siteRef, why string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ref := range refs {
		delete(s.ids, ref)
		if s.fell[ref] == "" {
			s.fell[ref] = why
		}
	}
}

// countFallbackRun counts one run that rebuilds (a fallback site).
func (s *schBase) countFallbackRun() {
	s.mu.Lock()
	s.fallbackRuns++
	s.mu.Unlock()
}

// summary is the head of the run's note: switched and fallback sites,
// builds and fallback runs, then tail (the engine's own counts), then the
// fallback reasons.
func (s *schBase) summary(tail string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := map[string]int{}
	for _, reason := range s.fell {
		count[reason]++
	}
	why := make([]string, 0, len(count))
	for reason, n := range count {
		why = append(why, fmt.Sprintf("%d %s", n, reason))
	}
	sort.Strings(why)
	out := fmt.Sprintf("schemata: %d site(s) switched, %d by fallback; %d build(s) of test binaries, %d fallback run(s)",
		len(s.ids), len(s.fell), s.builds, s.fallbackRuns)
	if tail != "" {
		out += ", " + tail
	}
	if len(why) > 0 {
		out += " (fallback: " + strings.Join(why, ", ") + ")"
	}
	return out
}

// mutated calls fn with the site active in the worker: its switch id, or
// (a fallback site) an overlay replacing its file with the mutant applied.
func (s *goSchemata) mutated(worker string, ref siteRef, f *fileSites, fn func()) error {
	w := s.get(worker)
	if id, ok := s.ids[ref]; ok {
		w.mutant = id
		defer func() { w.mutant = 0 }()
		fn()
		return nil
	}
	site := f.sites[ref.site]
	src := filepath.Join(w.dir, "src", filepath.Base(f.abs))
	if err := os.MkdirAll(filepath.Dir(src), 0o777); err != nil {
		return err
	}
	if err := os.WriteFile(src, applySite(f.data, site.Start, site.End, site.Mutant), 0o666); err != nil {
		return err
	}
	overlay := filepath.Join(w.dir, "overlay.json")
	if err := writeOverlay(overlay, map[string]string{f.abs: src}); err != nil {
		return err
	}
	w.fallback = overlay
	defer func() { w.fallback = "" }()
	s.countFallbackRun()
	fn()
	return nil
}

// command is a run of tests (nil = all) in the worker: the test binaries
// with the active switch, or the call's own go test with the worker's
// overlay (a fallback site, or no binaries at all), from the module dir.
// It returns the report path and the limits to use: a fallback run builds,
// which the canary that timed the binaries did not.
func (s *goSchemata) command(g *groupPlan, worker string, tests []string, lim Limits) (Command, string, Limits) {
	w := s.get(worker)
	results := filepath.Join(w.dir, "results")
	var cmd Command
	if w.fallback != "" || len(s.bins) == 0 {
		cmd = g.tc.Command(s.cwd, results, tests)
		if w.fallback != "" {
			cmd.Argv = withOverlay(cmd.Argv, w.fallback)
		}
		if len(s.bins) > 0 { // the canary timed the binaries: a fallback run builds too
			lim.Timeout += time.Duration(s.factor * s.buildSeconds * float64(time.Second))
			lim.Memory = max(lim.Memory, lim.Build)
		}
	} else {
		cmd = s.binaries(tests, w.mutant)
	}
	env := append(append([]string(nil), s.env...), s.tempEnv(w)...)
	cmd.Env = append(cmd.Env, append(env, "GOTMPDIR="+s.goTmp)...)
	return cmd, results, lim
}

// withOverlay is a go test argv with -overlay after the subcommand.
func withOverlay(argv []string, overlay string) []string {
	for i, a := range argv {
		if a == "test" {
			out := append(append([]string(nil), argv[:i+1]...), "-overlay="+overlay)
			return append(out, argv[i+1:]...)
		}
	}
	return argv
}

// countSkipped counts one binary run left out (binaries).
func (s *goSchemata) countSkipped() {
	s.mu.Lock()
	s.skipped++
	s.mu.Unlock()
}

// stats is the run's engine summary for the run's note.
func (s *goSchemata) stats() string {
	s.mu.Lock()
	skipped := s.skipped
	s.mu.Unlock()
	return s.summary(fmt.Sprintf("%d binary run(s) skipped (no link to the mutant's package)", skipped))
}
