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

	"github.com/coderefinery-dev/coderefinery/internal/testutil"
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
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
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
			for _, dir := range []string{"workers", "mutants"} {
				if _, err := os.Stat(filepath.Join(root, ".coderefinery", "work", dir)); !os.IsNotExist(err) {
					t.Errorf("work/%s is removed: %v", dir, err)
				}
			}
			if left, _ := filepath.Glob(filepath.Join(tmp, "coderefinery-*")); len(left) != 0 {
				t.Errorf("the run's scratch and worker temps are removed: %v", left)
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

// hangTest is a Go package whose test, under mutation (in a worker's copy,
// or as the schemata engine's binary) and while $HANG_DIR/hang exists,
// starts a child sleep, records both pids in $HANG_DIR and never ends: a
// test run a kill -9 of measure leaves running.
const hangTest = `package calc

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAdd(t *testing.T) {
	if Add(1, 2) != 3 {
		t.Fatal("Add")
	}
	dir := os.Getenv("HANG_DIR")
	wd, _ := os.Getwd()
	mutating := os.Getenv("CODEREFINERY_MUTANT") != "" || strings.Contains(wd, "/.coderefinery/work/workers/")
	if _, err := os.Stat(filepath.Join(dir, "hang")); dir == "" || !mutating || err != nil {
		return
	}
	sleep := exec.Command("sleep", "300")
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	me := strconv.Itoa(os.Getpid())
	_ = os.WriteFile(filepath.Join(dir, me+".tmp"), []byte(me+" "+strconv.Itoa(sleep.Process.Pid)), 0o666)
	_ = os.Rename(filepath.Join(dir, me+".tmp"), filepath.Join(dir, me))
	time.Sleep(300 * time.Second)
}
`

// A measure killed with -9 runs nothing at exit: its test runs, each its
// own session, run on as orphans. The run recorded each session's leader
// (pid and start time) in its run dir's scratch (system temp), so the next
// run kills them, then removes the dir and its scratch. Both engines.
func TestAKilledMeasuresTestRunsAreKilledByTheNextRun(t *testing.T) {
	needTools(t, "go")
	for _, engine := range []string{"mirrors", "schemata"} {
		t.Run(engine, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "proj")
			testutil.WriteFile(t, filepath.Join(root, "go.mod"), "module example.com/calc\n\ngo 1.22\n")
			testutil.WriteFile(t, filepath.Join(root, "calc.go"), "package calc\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n")
			testutil.WriteFile(t, filepath.Join(root, "calc_test.go"), hangTest)
			hang := t.TempDir()
			flag := testutil.WriteFile(t, filepath.Join(hang, "hang"), "")
			t.Setenv("HANG_DIR", hang)
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			scratch := func() []string { m, _ := filepath.Glob(filepath.Join(tmp, "coderefinery-run-*")); return m }
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			args := []string{"measure", "--root", root, "--no-coverage", "--include-uncovered", "--mutants=all", "--max-workers", "2",
				"--suite", "test", "--set", "mutants.engine=" + engine, "--", "go", "test", "./..."}
			first := exec.Command(exe, args...)
			var stderr bytes.Buffer
			first.Stderr = &stderr
			if err := first.Start(); err != nil {
				t.Fatal(err)
			}
			orphans := waitForRuns(t, hang, 1, first, &stderr)
			if err := first.Process.Kill(); err != nil { // kill -9
				t.Fatal(err)
			}
			_ = first.Wait()
			for _, pid := range orphans {
				if !stillRuns(pid, 500*time.Millisecond) {
					t.Fatalf("process %d died with measure: nothing to reap", pid)
				}
			}
			runs, _ := filepath.Glob(filepath.Join(root, ".coderefinery", "work", "mutants", "r*"))
			if len(runs) != 1 || len(scratch()) != 1 {
				t.Fatalf("the killed run left %d run dir(s) and %d scratch dir(s), want 1 each", len(runs), len(scratch()))
			}
			t.Cleanup(func() { // whatever the test's outcome, nothing outlives it
				for _, pid := range orphans {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			})
			if err := os.Remove(flag); err != nil {
				t.Fatal(err)
			}
			second := exec.Command(exe, args...)
			out, err := second.CombinedOutput()
			if err != nil {
				t.Fatalf("the next run: %v\n%s", err, out)
			}
			left := []int{}
			for _, pid := range orphans {
				if stillRuns(pid, 5*time.Second) {
					left = append(left, pid)
				}
			}
			if len(left) != 0 {
				t.Errorf("orphans %v of %v outlived the next run", left, orphans)
			}
			for _, dir := range []string{"mutants", "workers"} {
				if _, err := os.Stat(filepath.Join(root, ".coderefinery", "work", dir)); !os.IsNotExist(err) {
					t.Errorf("work/%s is left: %v", dir, err)
				}
			}
			if left := scratch(); len(left) != 0 {
				t.Errorf("the run dirs' scratch is left in the temp: %v", left)
			}
			note := "reaped 1 mutants run dir(s) a run that died left, killing "
			if !strings.Contains(string(out), note) {
				t.Errorf("the next run's output says what it reaped (%q):\n%s", note, out)
			}
			if engine == "schemata" && !strings.Contains(string(out), "schemata: 1 site(s) switched") {
				t.Errorf("mutants.engine=schemata ran the schemata engine:\n%s", out)
			}
		})
	}
}
