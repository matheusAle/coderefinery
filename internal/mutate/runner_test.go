package mutate

// Ported from upstream tests/test_runner.py and the command parts of
// tests/test_boundaries.py.

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/matheusAle/coderefinery/internal/testplan"
)

func TestAGoPackagePathIsOneArgument(t *testing.T) {
	root := filepath.Join(tempRoot(t), "proj")
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/demo\n")
	src := writeFile(t, filepath.Join(root, "a;echo no", "widget.go"), "package main\n")
	command, dir := testplan.Plan(root, src, "go", "")
	if !reflect.DeepEqual(command.Argv, []string{"go", "test", "-count=1", "./a;echo no"}) || dir != root {
		t.Fatalf("plan %v %s", command.Argv, dir)
	}
	if command.Display() != "go test -count=1 './a;echo no'" {
		t.Fatalf("display %q", command.Display())
	}
	echoed := (&CommandRunner{}).Run(context.Background(), Command{Argv: []string{"/bin/echo", command.Argv[3]}}, dir, 0)
	if echoed.Code != 0 || strings.TrimSpace(echoed.Output) != "./a;echo no" {
		t.Fatalf("echo %+v", echoed)
	}
}

func TestCommandRunnerCodesOutputAndTimeouts(t *testing.T) {
	dir := tempRoot(t)
	r := &CommandRunner{}
	if res := r.Run(context.Background(), Command{Shell: "printf 'a\\r\\nb'; echo err >&2; exit 3"}, dir, 0); res.Code != 3 || res.Output != "a\nberr\n" || res.TimedOut {
		t.Fatalf("shell %+v", res)
	}
	started := time.Now()
	res := r.Run(context.Background(), Command{Shell: "sleep 30"}, dir, 400*time.Millisecond)
	if !res.TimedOut || res.Code != 124 || time.Since(started) > 10*time.Second {
		t.Fatalf("timeout %+v", res)
	}
	if res := r.Run(context.Background(), Command{Argv: []string{"definitely-not-a-command-coderefinery"}}, dir, 0); res.Code != 127 ||
		res.Output != "cannot run definitely-not-a-command-coderefinery: not found" {
		t.Fatalf("spawn failure %+v", res)
	}
	if res := r.Run(context.Background(), Command{Shell: "kill -9 $$"}, dir, 0); res.Code != -9 {
		t.Fatalf("a signal is -N: %+v", res)
	}
	if res := r.Run(context.Background(), Command{Shell: "echo $PYTHONDONTWRITEBYTECODE"}, dir, 0); strings.TrimSpace(res.Output) != "1" {
		t.Fatalf("env %+v", res)
	}
	var stderr strings.Builder
	(&CommandRunner{Verbose: true, Stderr: &stderr}).Run(context.Background(), Command{Argv: []string{"true", "a b"}}, dir, 0)
	if stderr.String() != "+ ("+dir+") true 'a b'\n" {
		t.Fatalf("verbose %q", stderr.String())
	}
}

func TestAWorkerOverlayIsImportedAheadOfTheEnvironment(t *testing.T) {
	root := tempRoot(t)
	worker := filepath.Join(root, "target", "mutation-workers", "run-1", "worker-0")
	writeFile(t, filepath.Join(worker, "src", "demo.py"), "VALUE = 'worker'\n")
	if workerHome(filepath.Join(worker, "src")) != worker || workerHome(root) != "" {
		t.Fatal("workerHome")
	}
	env, err := commandEnv(worker)
	if err != nil {
		t.Fatal(err)
	}
	want := "PYTHONPATH=" + filepath.Join(worker, "src") + ":" + worker
	if os.Getenv("PYTHONPATH") != "" {
		want += ":" + os.Getenv("PYTHONPATH")
	}
	if !containsString(env, want) {
		t.Fatalf("env lacks %s", want)
	}
	if py, err := exec.LookPath("python3"); err == nil {
		res := (&CommandRunner{}).Run(context.Background(), Command{Shell: py + " -c 'import demo; print(demo.VALUE)'"}, worker, 120*time.Second) // a hang guard, not a speed check
		if res.Code != 0 || strings.TrimSpace(res.Output) != "worker" {
			t.Fatalf("python import %+v", res)
		}
	}
}

// treeScript starts a shell with two sleeps: one in a process group of its
// own (perl setpgrp, as cargo-nextest runs each test) and one in the run's
// group, then lists the three pids in pids.
const treeScript = `echo $$ > pids.tmp
perl -e 'setpgrp(0, 0); open(my $f, ">", "grouped"); close $f; exec @ARGV' sleep 300 & echo $! >> pids.tmp
while [ ! -f grouped ]; do sleep 0.05; done
sleep 300 & echo $! >> pids.tmp
mv pids.tmp pids; wait`

// A canceled run (measure interrupted) is killed with everything it
// started, its own process group and the groups its children made: no
// signal to coderefinery reaches them, since the run has its own session.
func TestACanceledRunKillsEveryProcessItStarted(t *testing.T) {
	dir := tempRoot(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan CommandResult)
	go func() { done <- (&CommandRunner{}).Run(ctx, Command{Shell: treeScript}, dir, 0) }()
	started := waitForPids(t, filepath.Join(dir, "pids"), 3)
	if g, _ := syscall.Getpgid(started[1]); g != started[1] {
		t.Fatalf("smoke: the first sleep leads its own group (%d), not %d", started[1], g)
	}
	cancel()
	select {
	case res := <-done:
		if res.Code != -9 || res.TimedOut {
			t.Fatalf("a canceled run is killed: %+v", res)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the run outlived its context")
	}
	for _, pid := range started {
		if waitGone(pid, 5*time.Second) {
			t.Errorf("process %d still runs after the cancel", pid)
		}
	}
	// a context canceled before the run starts nothing
	if res := (&CommandRunner{}).Run(ctx, Command{Shell: "touch ran"}, dir, 0); res.Code == 0 || fileExists(filepath.Join(dir, "ran")) {
		t.Fatalf("a canceled context ran the command: %+v", res)
	}
}

// A timed-out run is killed the same way (benchmarks 2026-11-09 bug 1: a
// timed-out nextest test ran on with PPID 1).
func TestATimedOutRunKillsEveryProcessItStarted(t *testing.T) {
	dir := tempRoot(t)
	done := make(chan CommandResult)
	go func() {
		done <- (&CommandRunner{}).Run(context.Background(), Command{Shell: treeScript}, dir, time.Second)
	}()
	started := waitForPids(t, filepath.Join(dir, "pids"), 3)
	select {
	case res := <-done:
		if !res.TimedOut || res.Code != 124 {
			t.Fatalf("a run over its timeout: %+v", res)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the timeout did not end the run")
	}
	for _, pid := range started {
		if waitGone(pid, 5*time.Second) {
			t.Errorf("process %d still runs after the timeout", pid)
		}
	}
}

// orphanScript: a child shell lists itself, starts a sleep in a process
// group of its own with its output detached, and exits, so the sleep is
// reparented to init: neither the run's group nor a walk from the run's
// pid reaches it. Then a sleep in the run's group; pids lists the leader,
// the child shell, the orphan and that sleep.
const orphanScript = `echo $$ > pids.tmp
sh -c 'echo $$ >> pids.tmp; perl -e "setpgrp(0, 0); exec @ARGV" sleep 300 </dev/null >/dev/null 2>&1 & echo $! >> pids.tmp'
sleep 300 & echo $! >> pids.tmp
mv pids.tmp pids; wait`

// Final benchmark 2026-11-09, bug 4: 21 test processes ran on with PPID 1
// after a measure under load with the process-tree kill in place. A
// process whose parent exited before the kill is out of the parent walk
// and, in a group of its own, out of the group kill; it is still in the
// run's session, which the kill sweeps.
func TestATimedOutRunKillsAnOrphanInAGroupOfItsOwn(t *testing.T) {
	dir := tempRoot(t)
	done := make(chan CommandResult)
	go func() {
		done <- (&CommandRunner{}).Run(context.Background(), Command{Shell: orphanScript}, dir, 3*time.Second)
	}()
	started := waitForPids(t, filepath.Join(dir, "pids"), 4)
	orphan := started[2]
	t.Cleanup(func() { _ = syscall.Kill(orphan, syscall.SIGKILL) })
	if waitGone(started[1], 2*time.Second) {
		t.Fatalf("smoke: the child shell %d exits at once", started[1])
	}
	deadline := time.Now().Add(2 * time.Second)
	for g, _ := syscall.Getpgid(orphan); g != orphan; g, _ = syscall.Getpgid(orphan) {
		if time.Now().After(deadline) {
			t.Fatalf("smoke: the orphan %d leads its own group, not %d", orphan, g)
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case res := <-done:
		if !res.TimedOut || res.Code != 124 {
			t.Fatalf("a run over its timeout: %+v", res)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the timeout did not end the run")
	}
	for _, pid := range []int{started[0], orphan, started[3]} {
		if waitGone(pid, 5*time.Second) {
			t.Errorf("process %d still runs after the timeout", pid)
		}
	}
}

// A runner that exits before a test it started (in a group of its own,
// its output detached) ends the run normally and leaves the test running;
// Reap kills it, once.
func TestReapKillsWhatAFinishedRunLeftRunning(t *testing.T) {
	dir := tempRoot(t)
	r := &CommandRunner{}
	script := `sh -c 'perl -e "setpgrp(0, 0); exec @ARGV" sleep 300 </dev/null >/dev/null 2>&1 & echo $! > pids'`
	if res := r.Run(context.Background(), Command{Shell: script}, dir, 20*time.Second); res.Code != 0 || res.TimedOut {
		t.Fatalf("the run ends by itself: %+v", res)
	}
	left := waitForPids(t, filepath.Join(dir, "pids"), 1)[0]
	t.Cleanup(func() { _ = syscall.Kill(left, syscall.SIGKILL) })
	if !waitGone(left, 0) {
		t.Fatalf("smoke: the run left %d running", left)
	}
	if n := r.Reap(); n != 1 {
		t.Fatalf("Reap killed %d processes, want 1", n)
	}
	if waitGone(left, 5*time.Second) {
		t.Errorf("process %d still runs after Reap", left)
	}
	if n := r.Reap(); n != 0 {
		t.Errorf("a second Reap has nothing left to kill: %d", n)
	}
}

// Tests of two workers writing the same temp file name each see their own:
// a worker's runs get TMPDIR, TMP and TEMP inside the worker (benchmarks
// 2026-11-09 bug 2: ripgrep's workers deleted each other's temp dirs).
func TestWorkersHaveTheirOwnTempDir(t *testing.T) {
	root := tempRoot(t)
	script := `for v in "$TMPDIR" "$TMP" "$TEMP"; do [ "$v" = "$TMPDIR" ] || exit 3; done
printf %s "$PWD" > "$TMPDIR/shared"; sleep 1; [ "$(cat "$TMPDIR/shared")" = "$PWD" ] || exit 4; echo "$TMPDIR"`
	var workers [2]string
	results := make(chan CommandResult, 2)
	for i := range workers {
		workers[i] = filepath.Join(root, ".coderefinery", "work", "workers", strconv.Itoa(i))
		if err := os.MkdirAll(workers[i], 0o777); err != nil {
			t.Fatal(err)
		}
		go func(w string) { results <- (&CommandRunner{}).Run(context.Background(), Command{Shell: script}, w, 0) }(workers[i])
	}
	seen := map[string]bool{}
	for range workers {
		res := <-results
		if res.Code != 0 {
			t.Fatalf("a worker's test saw the other's temp file: %+v", res)
		}
		seen[strings.TrimSpace(res.Output)] = true
	}
	want := map[string]bool{}
	for _, w := range workers {
		dir, err := workerTemp(w, false)
		if err != nil || strings.HasPrefix(dir, root) || !strings.HasPrefix(dir, os.TempDir()) {
			t.Fatalf("worker %s: temp %q %v, want one outside the project, in the system temp", w, dir, err)
		}
		want[dir] = true
		t.Cleanup(func() { _ = removeWorkerTemp(w) })
	}
	if len(want) != 2 || !reflect.DeepEqual(seen, want) {
		t.Fatalf("temp dirs %v, want %v", seen, want)
	}
	// outside a worker the environment's TMPDIR stays
	if res := (&CommandRunner{}).Run(context.Background(), Command{Shell: `printf %s "$TMPDIR"`}, root, 0); res.Output != os.Getenv("TMPDIR") {
		t.Fatalf("TMPDIR outside a worker: %q", res.Output)
	}
	// a killed run's temp files are removed; a finished run's stay for the next
	res := (&CommandRunner{}).Run(context.Background(), Command{Shell: `touch "$TMPDIR/left"; sleep 30`}, workers[0], 300*time.Millisecond)
	tmp0, _ := workerTemp(workers[0], false)
	tmp1, _ := workerTemp(workers[1], false)
	if !res.TimedOut || fileExists(filepath.Join(tmp0, "left")) || !fileExists(filepath.Join(tmp1, "shared")) {
		t.Fatalf("after a timeout: %+v", res)
	}
	// removing a worker's temp dir removes what is in it, and only that
	if err := removeWorkerTemp(workers[1]); err != nil || fileExists(tmp1) || !fileExists(workers[1]) {
		t.Fatalf("remove: %v", err)
	}
}

// waitForPids waits for path to list n pids, one per line.
func waitForPids(t *testing.T, path string, n int) []int {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil {
			var pids []int
			for _, f := range strings.Fields(string(data)) {
				pid, err := strconv.Atoi(f)
				if err != nil {
					t.Fatalf("pid %q", f)
				}
				pids = append(pids, pid)
			}
			if len(pids) == n {
				return pids
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s never listed %d pids", path, n)
	return nil
}

// waitGone reports whether pid still exists after waiting up to d for it
// to go (an orphan is reaped by init shortly after it dies).
func waitGone(pid int, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return false
		}
		if time.Now().After(deadline) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
