package mutate

// Kill a test run with everything it started. A run is its own session and
// process group (CommandRunner), but a test runner may put tests in groups
// of their own (cargo-nextest gives each test one): killing the run's group
// then kills nextest and leaves the test running with PPID 1 (benchmarks
// 2026-11-09 bug 1: 20 timed-out tests ran on for 85 min). So the tree is
// frozen, walked through parent pids, and killed group by group.

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// killTree SIGKILLs leader's process group and every process descending
// from leader, each with its process group. Processes are stopped first
// (SIGSTOP), and the tree walked again until it stops growing, so none
// forks a child past the walk.
func killTree(leader int) {
	_ = syscall.Kill(-leader, syscall.SIGSTOP)
	tree := map[int]bool{leader: true}
	for range 5 {
		grew := false
		for _, pid := range descendants(leader) {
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
	for pid := range tree {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

// descendants is every process whose chain of parents reaches root.
func descendants(root int) []int {
	children := map[int][]int{}
	for pid, ppid := range parents() {
		children[ppid] = append(children[ppid], pid)
	}
	var out []int
	queue := []int{root}
	seen := map[int]bool{root: true}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		for _, c := range children[p] {
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
				queue = append(queue, c)
			}
		}
	}
	return out
}

// parents is pid -> parent pid of every process: /proc on Linux, ps
// elsewhere (macOS).
func parents() map[int]int {
	out := map[int]int{}
	if runtime.GOOS == "linux" {
		stats, _ := filepath.Glob("/proc/[0-9]*/stat")
		for _, path := range stats {
			data, err := os.ReadFile(path)
			if err != nil {
				continue // gone since the glob
			}
			// "pid (comm) state ppid ...": comm may hold spaces and parentheses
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
				out[pid] = ppid
			}
		}
		return out
	}
	raw, err := exec.Command("ps", "-A", "-o", "pid=", "-o", "ppid=").Output()
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		if err1 == nil && err2 == nil {
			out[pid] = ppid
		}
	}
	return out
}
