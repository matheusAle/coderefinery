package main

// An interrupted measure (SIGTERM from CI's job timeout, ^C) stops its
// mutants' test runs: each runs in its own process group in a worker,
// which no signal to coderefinery reaches, so they used to run on.

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/matheusAle/coderefinery/internal/testutil"
)

func TestATerminatedMeasureLeavesNoTestRunsBehind(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String(), func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "proj")
			source := "def f(a, b):\n    return a + b + 1 + 2\n"
			testutil.WriteFile(t, filepath.Join(root, "calc.py"), source)
			orig := testutil.WriteFile(t, filepath.Join(t.TempDir(), "orig.py"), source)
			pids := filepath.Join(t.TempDir(), "pids")
			if err := os.MkdirAll(pids, 0o777); err != nil {
				t.Fatal(err)
			}
			// unmutated (measure's run, the canary): one passing test; a
			// mutant: a run that never ends, which records its pids
			command := `if cmp -s calc.py '` + orig + `'; then ` + junitCommand("test_a", "") + `; else ` +
				`sleep 300 & echo $$ $! > '` + pids + `'/$$.tmp; mv '` + pids + `'/$$.tmp '` + pids + `'/$$; wait; fi`
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(exe, "measure", "--root", root, "--no-coverage", "--include-uncovered", "--mutants=all",
				"--max-workers", "3", "--suite", "test", "--", "sh", "-c", command)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			running := waitForRuns(t, pids, 3, cmd, &stderr)
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			exited := make(chan error, 1)
			go func() { exited <- cmd.Wait() }()
			select {
			case <-exited:
			case <-time.After(30 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatalf("measure did not stop on %v:\n%s", sig, stderr.String())
			}
			if code := cmd.ProcessState.ExitCode(); code != 128+int(sig) {
				t.Errorf("exit %d, want %d:\n%s", code, 128+int(sig), stderr.String())
			}
			for _, pid := range running {
				if stillRuns(pid, 5*time.Second) {
					t.Errorf("test run process %d outlived measure", pid)
				}
			}
			if _, err := os.Stat(filepath.Join(root, ".coderefinery", "work", "workers")); !os.IsNotExist(err) {
				t.Errorf("the workers are removed: %v", err)
			}
			if !strings.Contains(stderr.String(), "stopping") {
				t.Errorf("stderr says it stops:\n%s", stderr.String())
			}
		})
	}
}

// waitForRuns waits for n mutant runs to record their pids in dir and
// returns every pid they recorded (the shell and its sleep).
func waitForRuns(t *testing.T, dir string, n int, cmd *exec.Cmd, stderr *bytes.Buffer) []int {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		files, _ := filepath.Glob(filepath.Join(dir, "[0-9]*"))
		var pids []int
		for _, f := range files {
			if strings.HasSuffix(f, ".tmp") {
				continue
			}
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, field := range strings.Fields(string(data)) {
				pid, err := strconv.Atoi(field)
				if err != nil {
					t.Fatalf("pid %q", field)
				}
				pids = append(pids, pid)
			}
		}
		if len(files) >= n {
			return pids
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
	t.Fatalf("%d mutant runs never started:\n%s", n, stderr.String())
	return nil
}

// stillRuns reports whether pid exists after waiting up to d for it to go.
func stillRuns(pid int, d time.Duration) bool {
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
