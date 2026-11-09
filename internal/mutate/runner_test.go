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
	env := commandEnv(worker)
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

// A canceled run (measure interrupted) kills the command's whole process
// group: the shell and what it started, which no signal to coderefinery
// reaches since the run has its own session.
func TestACanceledRunKillsItsProcessGroup(t *testing.T) {
	dir := tempRoot(t)
	pids := filepath.Join(dir, "pids")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan CommandResult)
	go func() {
		done <- (&CommandRunner{}).Run(ctx, Command{Shell: `echo $$ > pids.tmp; sleep 300 & echo $! >> pids.tmp; sleep 300 & echo $! >> pids.tmp; mv pids.tmp pids; wait`}, dir, 0)
	}()
	started := waitForPids(t, pids, 3)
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
		if alive := waitGone(pid, 5*time.Second); alive {
			t.Errorf("process %d still runs after the cancel", pid)
		}
	}
	// a context canceled before the run starts nothing
	if res := (&CommandRunner{}).Run(ctx, Command{Shell: "touch ran"}, dir, 0); res.Code == 0 || fileExists(filepath.Join(dir, "ran")) {
		t.Fatalf("a canceled context ran the command: %+v", res)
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
