package mutate

// Kill a test run with everything it started. A run is its own session and
// process group (CommandRunner), but a test runner may put tests in groups
// of their own (cargo-nextest gives each test one): killing the run's group
// then kills nextest and leaves the test running with PPID 1 (benchmarks
// 2026-11-09 bug 1: 20 timed-out tests ran on for 85 min). So the tree is
// frozen, walked through parent pids, and killed group by group.
//
// A walk through parent pids misses a process whose parent exited before
// the kill (it was reparented to init), and a process listing can fail
// under load (ps cannot fork). Both left 21 test processes running with
// PPID 1 after a measure under load 65-140 (final benchmark 2026-11-09,
// bug 4). So the run's members are also found by session (getsid: a
// process in a group of its own is still in the run's session), the
// listing is retried, and the kill is repeated until no member is left.
// A run that ends normally may leave members too (a runner that exits
// before its tests): CommandRunner.Reap kills those of every finished run.

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// killTree SIGKILLs every member of the run leader leads (members) with
// its process group. Processes are stopped first (SIGSTOP), and the members
// listed again until the set stops growing, so none forks a child past the
// listing; the kill is repeated while members are left. It reports how many
// processes it killed besides the leader.
func killTree(leader int) int {
	_ = syscall.Kill(-leader, syscall.SIGSTOP)
	killed := map[int]bool{}
	for range 5 {
		tree := map[int]bool{}
		for range 5 {
			grew := false
			for _, pid := range members(leader) {
				if !tree[pid] {
					tree[pid], grew = true, true
					_ = syscall.Kill(pid, syscall.SIGSTOP)
				}
			}
			if !grew {
				break
			}
		}
		groups := map[int]bool{leader: true}
		for pid := range tree {
			if g, err := syscall.Getpgid(pid); err == nil && g > 1 {
				groups[g] = true
			}
		}
		for g := range groups {
			_ = syscall.Kill(-g, syscall.SIGKILL)
		}
		_ = syscall.Kill(leader, syscall.SIGKILL)
		for pid := range tree {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			killed[pid] = true
		}
		if len(tree) == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond) // the kills land before the next listing
	}
	return len(killed)
}

// members is every live process of the run leader leads, the leader
// itself left out: its descendants through parent pids, and the processes
// of its session and of its process group (both have leader's pid as id).
// Zombies are left out: they are dead, their parent reaps them.
func members(leader int) []int {
	procs := processes()
	children := map[int][]int{}
	for _, p := range procs {
		children[p.ppid] = append(children[p.ppid], p.pid)
	}
	seen := map[int]bool{leader: true}
	queue := []int{leader}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		for _, c := range children[p] {
			if !seen[c] {
				seen[c] = true
				queue = append(queue, c)
			}
		}
	}
	self := os.Getpid()
	var out []int
	for _, p := range procs {
		if p.pid == leader || p.pid == self || p.zombie {
			continue
		}
		if seen[p.pid] || inSession(p.pid, leader) {
			out = append(out, p.pid)
		}
	}
	return out
}

// inSession reports whether pid is in the session or process group whose
// id is leader.
func inSession(pid, leader int) bool {
	if sid, err := syscall.Getsid(pid); err == nil && sid == leader {
		return true
	}
	g, err := syscall.Getpgid(pid)
	return err == nil && g == leader
}

// proc is one row of the process table.
type proc struct {
	pid, ppid int
	zombie    bool
	start     time.Time // when it started (zero = unknown); ps gives whole seconds
}

// processes is the process table: /proc on Linux, ps elsewhere (macOS). A
// listing that fails (ps cannot fork under load) is retried, so a kill is
// never decided on an empty table.
func processes() []proc {
	var out []proc
	for attempt := range 5 {
		if out = listProcesses(); len(out) > 0 {
			return out
		}
		time.Sleep(time.Duration(attempt+1) * 50 * time.Millisecond)
	}
	return out
}

func listProcesses() []proc {
	if runtime.GOOS == "linux" {
		return procTable()
	}
	raw, err := exec.Command("ps", "-A", "-o", "pid=", "-o", "ppid=", "-o", "stat=", "-o", "etime=").Output()
	if err != nil {
		return nil
	}
	now := time.Now()
	var out []proc
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) != 4 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		if err1 == nil && err2 == nil {
			p := proc{pid: pid, ppid: ppid, zombie: strings.HasPrefix(f[2], "Z")}
			if d, ok := parseEtime(f[3]); ok {
				p.start = now.Add(-d)
			}
			out = append(out, p)
		}
	}
	return out
}

// parseEtime reads ps's elapsed time, [[dd-]hh:]mm:ss.
func parseEtime(s string) (time.Duration, bool) {
	days := 0
	if d, rest, ok := strings.Cut(s, "-"); ok {
		n, err := strconv.Atoi(d)
		if err != nil {
			return 0, false
		}
		days, s = n, rest
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	secs := 0
	for _, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil {
			return 0, false
		}
		secs = secs*60 + n
	}
	return time.Duration(days*86400+secs) * time.Second, true
}

// procTable reads /proc/<pid>/stat: "pid (comm) state ppid ...", where comm
// may hold spaces and parentheses; field 22 is the start time in clock
// ticks since boot (/proc/stat's btime; USER_HZ is 100 on every Linux
// architecture Go supports).
func procTable() []proc {
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	boot := bootTime()
	var out []proc
	for _, path := range stats {
		data, err := os.ReadFile(path)
		if err != nil {
			continue // gone since the glob
		}
		end := bytes.LastIndexByte(data, ')')
		if end < 0 {
			continue
		}
		pid, err1 := strconv.Atoi(strings.TrimSpace(string(data[:bytes.IndexByte(data, ' ')])))
		fields := strings.Fields(string(data[end+1:]))
		if err1 != nil || len(fields) < 2 {
			continue
		}
		if ppid, err := strconv.Atoi(fields[1]); err == nil {
			p := proc{pid: pid, ppid: ppid, zombie: fields[0] == "Z"}
			if len(fields) > 19 && !boot.IsZero() {
				if ticks, err := strconv.ParseInt(fields[19], 10, 64); err == nil {
					p.start = boot.Add(time.Duration(ticks) * 10 * time.Millisecond)
				}
			}
			out = append(out, p)
		}
	}
	return out
}

// bootTime is /proc/stat's btime (zero when unknown).
func bootTime() time.Time {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}
	}
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(line, "btime "); ok {
			if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
				return time.Unix(n, 0)
			}
		}
	}
	return time.Time{}
}
