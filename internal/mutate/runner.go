package mutate

// Run a project's tests, and decide the command for each language
// (upstream mutator/runner.py).

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/source"
	"github.com/coderefinery-dev/coderefinery/internal/testplan"
)

// Command is a test command: a shell string or an argument vector
// (internal/testplan).
type Command = testplan.Command

// CommandResult is runner.CommandResult.
type CommandResult struct {
	Code     int
	TimedOut bool
	// OverMemory: the memory guard killed the run, its tree outgrew
	// Limits.Memory (memguard.go); Evicted: it killed it for the system's
	// sake (available memory low), which says nothing of the run: run it
	// again alone. Peak is its tree's largest resident size the guard saw.
	OverMemory, Evicted bool
	Peak                int64
	Seconds             float64
	Output              string
}

// CutShort reports whether a limit ended the run (timeout or memory): its
// report is not a verdict on its tests.
func (r CommandResult) CutShort() bool { return r.TimedOut || r.OverMemory }

// Runner runs a command; CommandRunner is the real one, tests use fakes.
// A canceled ctx ends the run: what it returns then is not a verdict.
type Runner interface {
	Run(ctx context.Context, command Command, cwd string, lim Limits) CommandResult
	IsVerbose() bool
}

// CommandRunner is runner.CommandRunner.
type CommandRunner struct {
	Verbose bool
	Stderr  io.Writer
	// Started is told each run's session leader as it starts (nil = no
	// one): the engine records it in the run dir (runDir.record), so the
	// next run kills what a run killed with -9 left running.
	Started func(leader int)
	// Guard watches each run's memory (nil = none): Limits.Memory, the
	// system's available memory, Limits.Alone.
	Guard *memGuard
	mu    sync.Mutex
	ended []int // sessions (leader pids) of the runs that ended since the last Reap
}

// Reap kills what the runs that ended left running: the members of their
// sessions (a test runner that exits before the tests it started, which a
// group of their own keeps from the run's group). One process listing for
// every session; a session whose leader's pid is alive again belongs to
// another process (the pid was reused) and is left alone. It reports how
// many processes it killed.
func (r *CommandRunner) Reap() int {
	r.mu.Lock()
	ended := map[int]bool{}
	for _, s := range r.ended {
		ended[s] = true
	}
	r.ended = nil
	r.mu.Unlock()
	if len(ended) == 0 {
		return 0
	}
	left := map[int]bool{}
	self := os.Getpid()
	for _, p := range processes() {
		if p.zombie || p.pid == self {
			continue
		}
		if sid, err := getsid(p.pid); err == nil && ended[sid] {
			left[sid] = true
		}
	}
	n := 0
	for s := range left {
		if err := syscall.Kill(s, 0); errors.Is(err, syscall.ESRCH) {
			n += killTree(s)
		}
	}
	return n
}

func (r *CommandRunner) IsVerbose() bool { return r.Verbose }

// workerHome is runner._worker_home: the worker-N dir when cwd is inside
// target/mutation-workers/run-*/, or the worker when cwd is inside
// .coderefinery/work/workers/<n>/ (workdir.go).
func workerHome(cwd string) string {
	for cand := cwd; ; {
		parent := filepath.Dir(cand)
		if strings.HasPrefix(filepath.Base(cand), "worker-") && strings.HasPrefix(filepath.Base(parent), "run-") &&
			filepath.Base(filepath.Dir(parent)) == "mutation-workers" || isWorkerHome(cand) {
			return cand
		}
		if parent == cand {
			return ""
		}
		cand = parent
	}
}

// commandEnv is os.environ + PYTHONDONTWRITEBYTECODE=1, with worker sources
// first on PYTHONPATH (runner._prefer_worker_sources) and, in a worker of
// .coderefinery/work/workers, the worker's own temp dir as TMPDIR, TMP and
// TEMP (workerTemp).
func commandEnv(cwd string) ([]string, error) {
	env := setEnv(os.Environ(), "PYTHONDONTWRITEBYTECODE", "1")
	worker := workerHome(cwd)
	if worker == "" {
		return env, nil
	}
	tmp, err := workerTemp(worker, false)
	if err != nil {
		return nil, err
	}
	if tmp != "" {
		for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
			env = setEnv(env, k, tmp)
		}
	}
	var entries []string
	for _, dir := range []string{filepath.Join(cwd, "src"), cwd, filepath.Join(worker, "src"), worker} {
		if !containsString(entries, dir) && discover.IsDir(dir) {
			entries = append(entries, dir)
		}
	}
	if current := os.Getenv("PYTHONPATH"); current != "" {
		entries = append(entries, current)
	}
	if len(entries) == 0 {
		return env, nil
	}
	return setEnv(env, "PYTHONPATH", strings.Join(entries, string(os.PathListSeparator))), nil
}

// workerTemp is the temp dir of a worker of .coderefinery/work/workers,
// "" for any other dir: <system temp>/coderefinery-worker-<hash of the
// worker's path>, created if missing; fresh empties it first. It is not
// inside the worker: a test's temp project there would sit inside the
// user's git repository (git commands in it would act on that repo) and
// under a .coderefinery dir, and its socket paths would grow long.
func workerTemp(worker string, fresh bool) (string, error) {
	if worker == "" || !isWorkerHome(worker) {
		return "", nil
	}
	dir := workerTempPath(worker)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if fresh {
		if err := emptyDir(dir); err != nil {
			return "", err
		}
	}
	return dir, nil
}

// workerTempPath is where workerTemp puts worker's temp dir.
func workerTempPath(worker string) string {
	sum := sha1.Sum([]byte(worker))
	return filepath.Join(os.TempDir(), "coderefinery-worker-"+hex.EncodeToString(sum[:6]))
}

// removeWorkerTemp removes a worker's temp dir: emptied through an
// os.Root on it (nothing outside it can be reached), then the empty dir.
func removeWorkerTemp(worker string) error {
	dir, err := workerTemp(worker, true)
	if err != nil || dir == "" {
		return err
	}
	return os.Remove(dir)
}

// emptyDir removes every entry of dir through an os.Root opened on it.
func emptyDir(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := root.RemoveAll(e.Name()); err != nil {
			return err
		}
	}
	return nil
}

func setEnv(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, key+"=") {
			out = append(out, kv)
		}
	}
	return append(out, key+"="+value)
}

// spawnError is one line for a command that could not start.
func spawnError(err error, argv0, cwd string) string {
	if info, serr := os.Stat(cwd); serr != nil || !info.IsDir() {
		return "cannot run " + argv0 + ": no directory " + cwd
	}
	switch {
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		return "cannot run " + argv0 + ": not found"
	case errors.Is(err, fs.ErrPermission):
		return "cannot run " + argv0 + ": permission denied"
	}
	return "cannot run " + argv0 + ": " + err.Error()
}

// Run is CommandRunner.run: merged stdout+stderr captured as text, its own
// session; on timeout (code 124), when the memory guard kills it (its tree
// outgrew lim.Memory, or the system ran low: OverMemory, Evicted) and when
// ctx is canceled (measure interrupted) the run is killed with every
// process it started (killTree):
// a run in a worker is its own process group, which no signal to
// coderefinery's group reaches, and a test runner may give each test a
// group of its own, so anything less leaves tests running. A run that
// ends by itself is listed for Reap (what it left running). In a worker,
// TMPDIR, TMP and TEMP are the worker's own (workerTemp): tests of two
// workers writing one temp path would fail each other.
func (r *CommandRunner) Run(ctx context.Context, command Command, cwd string, lim Limits) CommandResult {
	if r.Verbose {
		r.mu.Lock()
		fmt.Fprintf(r.Stderr, "+ (%s) %s\n", cwd, command.Display())
		r.mu.Unlock()
	}
	if r.Guard != nil {
		defer r.Guard.enter(ctx, lim.Alone)()
	}
	started := time.Now()
	if err := ctx.Err(); err != nil {
		return CommandResult{Code: 1, Output: err.Error()}
	}
	argv0 := command.Argv[0]
	cmd := exec.Command(argv0, command.Argv[1:]...)
	cmd.Dir = cwd
	env, err := commandEnv(cwd)
	if err != nil {
		return CommandResult{Code: 127, Seconds: time.Since(started).Seconds(), Output: "cannot run " + argv0 + ": " + err.Error()}
	}
	cmd.Env = append(env, command.Env...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return CommandResult{Code: 127, Seconds: time.Since(started).Seconds(), Output: spawnError(err, argv0, cwd)}
	}
	leader := cmd.Process.Pid
	if r.Started != nil {
		r.Started(leader)
	}
	var w *watch
	if r.Guard != nil {
		w = r.Guard.watch(leader, lim.Memory, !lim.Alone)
	}
	var killed atomic.Bool
	stop := context.AfterFunc(ctx, func() {
		killed.Store(true)
		killTree(leader)
	})
	var timedOut atomic.Bool
	var timer *time.Timer
	if lim.Timeout > 0 {
		timer = time.AfterFunc(lim.Timeout, func() {
			timedOut.Store(true)
			killed.Store(true)
			killTree(leader)
		})
	}
	err = cmd.Wait()
	stop()
	if timer != nil {
		timer.Stop()
	}
	var seen watch
	if w != nil {
		seen = r.Guard.done(w)
	}
	r.mu.Lock()
	r.ended = append(r.ended, leader)
	r.mu.Unlock()
	if killed.Load() || seen.over || seen.evicted {
		_, _ = workerTemp(workerHome(cwd), true) // what a killed run left in its temp dir
	}
	result := CommandResult{Peak: seen.peak, Seconds: time.Since(started).Seconds(), Output: source.UniversalNewlines(source.DecodeReplace(out.Bytes()))}
	if err != nil {
		result.Code = exitCode(err)
	}
	switch {
	case seen.over:
		result.OverMemory = true
	case timedOut.Load():
		result.Code, result.TimedOut = 124, true
	case seen.evicted:
		result.Evicted = true
	}
	return result
}

// exitCode is Popen.returncode: the status, or -N for signal N.
func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return -int(ws.Signal())
		}
		return ee.ExitCode()
	}
	return 1
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
