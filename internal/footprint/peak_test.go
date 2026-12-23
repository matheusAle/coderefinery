package footprint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// __peak runs its command with this process's streams, writes the
// command's peak to its file, and exits as the command did; a signal N is
// 128+N.
func TestPeakRunsTheCommandAndWritesItsPeak(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "t.peak")
	out, err := os.Create(filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	var stderr strings.Builder
	if code := Peak([]string{file, "/bin/sh", "-c", "echo hi; exit 3"}, out, &stderr); code != 3 {
		t.Fatalf("exit %d, want the command's 3 (stderr %q)", code, stderr.String())
	}
	if got, _ := os.ReadFile(out.Name()); string(got) != "hi\n" {
		t.Errorf("the command writes this process's stdout: %q", got)
	}
	if p := readPeak(file); p < 64<<10 || p > 1<<30 {
		t.Errorf("peak %d, want a shell's resident peak", p)
	}
	if code := Peak([]string{file, "/bin/sh", "-c", "kill -TERM $$"}, out, &stderr); code != 128+15 {
		t.Errorf("a command killed by SIGTERM: exit %d, want 143", code)
	}
	if code := Peak([]string{filepath.Join(dir, "none.peak"), filepath.Join(dir, "missing")}, out, &stderr); code != 127 ||
		!strings.Contains(stderr.String(), "coderefinery __peak: ") || readPeak(filepath.Join(dir, "none.peak")) != 0 {
		t.Errorf("a command that cannot start: exit %d, stderr %q", code, stderr.String())
	}
	if code := Peak([]string{file}, out, &stderr); code != 2 || !strings.Contains(stderr.String(), "usage: coderefinery __peak") {
		t.Errorf("no command: exit %d", code)
	}
	if code, ok := Hidden([]string{"measure"}, out, &stderr); ok || code != 0 {
		t.Errorf("a command that is not hidden: %d %v", code, ok)
	}
	if code, ok := Hidden([]string{PeakCommand, file, "/bin/sh", "-c", "exit 0"}, out, &stderr); !ok || code != 0 {
		t.Errorf("smoke: Hidden runs __peak: %d %v", code, ok)
	}
}

// A .prof's "peak" line is the peak of the test before it; a test without
// one has none, and a malformed one is an error.
func TestReadGoRunsTakesEachTestsPeak(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "_.prof"), "dir /m\ntest TestA\npeak 4096\nm/a.go:1.1,2.2 1 1\ntest TestB\n", 0o666)
	runs, err := readGoRuns(dir)
	if err != nil || len(runs) != 1 || len(runs[0].tests) != 2 {
		t.Fatalf("runs %+v: %v", runs, err)
	}
	if a, b := runs[0].tests[0], runs[0].tests[1]; a.peak != 4096 || len(a.blocks) != 1 || b.peak != 0 {
		t.Errorf("TestA peak %d blocks %d, TestB peak %d", a.peak, len(a.blocks), b.peak)
	}
	writeFile(t, filepath.Join(dir, "_.prof"), "dir /m\ntest TestA\npeak lots\n", 0o666)
	if _, err := readGoRuns(dir); err == nil || !strings.Contains(err.Error(), "line 3 is not a peak") {
		t.Errorf("a malformed peak: %v", err)
	}
}
