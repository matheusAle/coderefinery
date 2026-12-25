package mutate

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/store"
)

func TestRunDirsAreRemovedAtCloseAndReapedWhenTheirOwnerDied(t *testing.T) {
	root := tempRoot(t)
	tmp := tempRoot(t)
	t.Setenv("TMPDIR", tmp)
	// a run that died: its lock is not held (kill -9 drops the flock); its
	// scratch in the system temp, named from its path, holds a build and a
	// worker whose temp is named from the worker's path
	dead := filepath.Join(mutantsHome(root), "r1-1")
	writeFile(t, filepath.Join(dead, "lock"), "")
	deadScratch := scratchPath(dead)
	writeFile(t, filepath.Join(deadScratch, "target", "debug", "x"), "binary")
	deadTemp := schemataTemp(filepath.Join(deadScratch, "w0"))
	writeFile(t, filepath.Join(deadScratch, "w0", "results.xml"), "<testsuites/>")
	writeFile(t, filepath.Join(deadTemp, "leftover"), "x")
	// and one an earlier version left, its scratch in the run dir
	older := filepath.Join(mutantsHome(root), "r4-4")
	writeFile(t, filepath.Join(older, "lock"), "")
	writeFile(t, filepath.Join(older, "bin", "0", "x.test"), "binary")
	olderTemp := schemataTemp(filepath.Join(older, "w0"))
	writeFile(t, filepath.Join(older, "w0", "overlay.json"), "{}")
	writeFile(t, filepath.Join(olderTemp, "leftover"), "x")
	// a live run of another process in the same root: its lock is held
	live := filepath.Join(mutantsHome(root), "r2-2")
	writeFile(t, filepath.Join(live, "lock"), "")
	held, err := os.OpenFile(filepath.Join(live, "lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	// a run that is opening its dir right now: pending, fresh
	opening := filepath.Join(mutantsHome(root), ".r3-3")
	writeFile(t, filepath.Join(opening, "lock"), "")
	if dirs, killed := reapRuns(root); dirs != 2 || killed != 0 {
		t.Fatalf("reaped %d dir(s), killed %d", dirs, killed)
	}
	run, err := openRunDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for path, exists := range map[string]bool{dead: false, deadScratch: false, deadTemp: false, older: false, olderTemp: false,
		live: true, opening: true, run.path: true, filepath.Join(run.scratch, "sessions"): true,
		filepath.Join(mutantsHome(root), "."+run.name): false} {
		if _, err := os.Stat(path); (err == nil) != exists {
			t.Errorf("%s exists: %v, want %v", path, err == nil, exists)
		}
	}
	if !runName.MatchString(filepath.Base(run.path)) || filepath.Dir(run.path) != filepath.Join(root, store.DirName, "work", "mutants") {
		t.Fatalf("run dir %s", run.path)
	}
	// the run dir in the project holds the lock only; its scratch is in the
	// system temp, outside the project
	if entries, _ := os.ReadDir(run.path); len(entries) != 1 || entries[0].Name() != "lock" {
		t.Errorf("the run dir holds %v, want the lock only", entries)
	}
	if run.scratch != scratchPath(run.path) || filepath.Dir(run.scratch) != filepath.Clean(tmp) || strings.HasPrefix(run.scratch, root+"/") {
		t.Errorf("scratch %s, want %s in %s", run.scratch, scratchPath(run.path), tmp)
	}
	if ownerGone(run.path) {
		t.Fatal("this run's own dir is held by its lock")
	}
	if err := run.close(); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{run.path, run.scratch} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("%s outlives its run: %v", dir, err)
		}
	}
	if _, err := os.Stat(mutantsHome(root)); err != nil {
		t.Fatalf("the home holds the live run: %v", err)
	}
	_ = held.Close()
	old := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(opening, old, old); err != nil {
		t.Fatal(err)
	}
	if dirs, _ := reapRuns(root); dirs != 2 {
		t.Fatalf("the released run and the stale pending dir are reaped: %d", dirs)
	}
	if left, _ := os.ReadDir(mutantsHome(root)); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Fatalf("the temp keeps %v", left)
	}
}

// spawnSession starts `sh -c 'sleep 300 & echo $!; wait'` in a session of
// its own, as CommandRunner runs a test command, and returns the shell
// (the leader) and its sleep.
func spawnSession(t *testing.T) (leader, child int) {
	t.Helper()
	cmd := exec.Command("sh", "-c", "sleep 300 & echo $!; wait")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { killTree(cmd.Process.Pid); _ = cmd.Wait() })
	buf := make([]byte, 32)
	n, err := out.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	child, err = strconv.Atoi(strings.TrimSpace(string(buf[:n])))
	if err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid, child
}

func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// gone waits up to 5 s for pid to exit (a killed child is a zombie until
// its parent reaps it: only its own exit is checked, through ps).
func gone(pid int) bool {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		live := false
		for _, p := range processes() {
			live = live || p.pid == pid && !p.zombie
		}
		if !live {
			return true
		}
	}
	return false
}

// A run killed with -9 leaves its sessions running. The next run kills
// every session it recorded whose leader still has the recorded start
// time, with the leader's whole tree, and a session whose leader is gone
// but whose members are not; a recorded pid that now belongs to a process
// started at another time is another process and is left alone.
func TestReapingADeadRunKillsTheSessionsItRecorded(t *testing.T) {
	root := tempRoot(t)
	t.Setenv("TMPDIR", tempRoot(t))
	run, err := openRunDir(root)
	if err != nil {
		t.Fatal(err)
	}
	ours, oursChild := spawnSession(t)
	run.record(ours)
	orphaned, orphanedChild := spawnSession(t)
	run.record(orphaned)
	other, otherChild := spawnSession(t)
	// other's pid, recorded at a time it was not started: a reused pid
	if _, err := run.sessions.WriteString(strconv.Itoa(other) + " " + strconv.FormatInt(time.Now().Add(-time.Hour).UnixNano(), 10) + "\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := run.sessions.WriteString("12345 torn"); err != nil { // the owner died writing
		t.Fatal(err)
	}
	if err := syscall.Kill(orphaned, syscall.SIGKILL); err != nil { // its leader is gone, its sleep is not
		t.Fatal(err)
	}
	if !gone(orphaned) || !alive(orphanedChild) {
		t.Fatal("the orphaned session's leader is gone and its member alive")
	}
	got := readSessions(run.scratch)
	if len(got) != 3 || got[0].pid != ours || got[1].pid != orphaned || got[2].pid != other || time.Since(got[0].start) > time.Minute {
		t.Fatalf("sessions %+v", got)
	}
	// the owner dies: its flock goes with it; its dir and processes stay
	_ = run.sessions.Close()
	_ = run.lock.Close()
	dirs, killed := reapRuns(root)
	if dirs != 1 || killed != 3 {
		t.Errorf("reaped %d dir(s), killed %d process(es); want 1 and 3 (ours, its sleep, the orphaned sleep)", dirs, killed)
	}
	status := map[string]bool{"other": !alive(other), "other's sleep": !alive(otherChild)}
	for name, pid := range map[string]int{"ours": ours, "ours' sleep": oursChild, "orphaned sleep": orphanedChild} {
		status[name] = gone(pid)
	}
	want := map[string]bool{"ours": true, "ours' sleep": true, "orphaned sleep": true, "other": false, "other's sleep": false}
	if !reflect.DeepEqual(status, want) {
		t.Fatalf("gone\n got %v\nwant %v", status, want)
	}
	for _, dir := range []string{run.path, run.scratch} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("the dead run's %s is left: %v", dir, err)
		}
	}
}

func TestParseEtimeReadsPsElapsedTime(t *testing.T) {
	got := map[string]time.Duration{}
	for _, s := range []string{"00:07", "01:02", "03:00:01", "2-01:00:00", "x", "1:2:3:4", "-01:00"} {
		d, ok := parseEtime(s)
		if !ok {
			d = -1
		}
		got[s] = d
	}
	want := map[string]time.Duration{"00:07": 7 * time.Second, "01:02": 62 * time.Second, "03:00:01": 3*time.Hour + time.Second,
		"2-01:00:00": 49 * time.Hour, "x": -1, "1:2:3:4": -1, "-01:00": -1}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("etime\n got %v\nwant %v", got, want)
	}
}
