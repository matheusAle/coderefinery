package footprint

// Per-test peak memory (store.Test.Peak): where a collector runs each test in
// a process of its own (Go's go test -exec runs, cargo nextest), the
// process's largest resident size as the kernel accounts it when the process
// is waited for (getrusage's ru_maxrss: on Linux the largest of the process
// and the descendants it waited for). The mutants engine sizes a narrowed
// run's memory limit from the peaks of the tests it runs
// (internal/mutate, mutants.limits per-test).

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// PeakCommand is the hidden command the Rust runner runs each test through
// (not in the usage): `coderefinery __peak <file> <command> [args]`.
const PeakCommand = "__peak"

// Hidden runs the hidden command args name, one a collector's wrapper calls
// back (GoExecCommand, PeakCommand); ok is false when args name none. A test
// binary that stands in for coderefinery calls it from its TestMain.
func Hidden(args []string, stdout, stderr io.Writer) (code int, ok bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case GoExecCommand:
		return GoExec(args[1:], stdout, stderr), true
	case PeakCommand:
		return Peak(args[1:], stdout, stderr), true
	}
	return 0, false
}

// peakOf is a waited process's largest resident size in bytes (0 when the
// OS reports none): ru_maxrss is bytes on macOS, kilobytes on Linux.
func peakOf(ps *os.ProcessState) int64 {
	if ps == nil {
		return 0
	}
	ru, ok := ps.SysUsage().(*syscall.Rusage)
	if !ok || ru == nil || ru.Maxrss <= 0 {
		return 0
	}
	if runtime.GOOS == "darwin" {
		return int64(ru.Maxrss)
	}
	return int64(ru.Maxrss) << 10
}

// Peak is PeakCommand's body; args are the peak file and the command. It runs
// the command with this process's streams and environment, writes its peak
// (bytes, one line) to the file, and exits as it did: its status, or 128+N
// for signal N (a Go process cannot die by every signal a child can).
func Peak(args []string, stdout, stderr io.Writer) int {
	if len(args) < 2 {
		fmt.Fprintln(stderr, "usage: coderefinery "+PeakCommand+" <peak file> <command> [args]")
		return 2
	}
	cmd := exec.Command(args[1], args[2:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, stderr
	err := cmd.Run()
	if cmd.ProcessState == nil {
		fmt.Fprintf(stderr, "coderefinery %s: %v\n", PeakCommand, err)
		return 127
	}
	if peak := peakOf(cmd.ProcessState); peak > 0 {
		_ = os.WriteFile(args[0], []byte(strconv.FormatInt(peak, 10)+"\n"), 0o666)
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return ee.ExitCode()
	}
	if err != nil {
		return 1
	}
	return 0
}

// readPeak is the peak a PeakCommand wrote to path (0 when none).
func readPeak(path string) int64 {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}
