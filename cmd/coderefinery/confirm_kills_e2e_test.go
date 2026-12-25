package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// calcSource is the package the flaky suite tests: TestAdd checks Add,
// nothing checks Big.
const calcSource = "package calc\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n\nfunc Big(a int) bool {\n\treturn a > 100 && a != 7 || a < -5\n}\n"

// flakyGoTest is the suite. TestFlaky counts its runs in a mutation worker
// (its dir is under .coderefinery/work), under a lock in $FLAKY_DIR: it
// fails every second run on a mutant (random kills), and on the
// $FLAKY_UNMUTATED-th run on unmutated code (calc.go equal to $CALC_SOURCE).
// measure's own run, outside the workers, passes.
const flakyGoTest = `package calc

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestAdd(t *testing.T) {
	if Add(2, 3) != 5 {
		t.Fatal("Add(2, 3) != 5")
	}
}

func TestFlaky(t *testing.T) {
	wd, _ := os.Getwd()
	if !strings.Contains(wd, "/.coderefinery/work/") {
		return
	}
	src, _ := os.ReadFile("calc.go")
	counter := "mutated"
	if string(src) == os.Getenv("CALC_SOURCE") {
		counter = "unmutated"
	}
	f, err := os.OpenFile(filepath.Join(os.Getenv("FLAKY_DIR"), counter), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o666)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("x"); err != nil {
		t.Fatal(err)
	}
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	n := info.Size()
	if counter == "mutated" && n%2 == 0 || counter == "unmutated" && fmt.Sprint(n) == os.Getenv("FLAKY_UNMUTATED") {
		t.Fatalf("fails at random (%s run %d)", counter, n)
	}
}
`

// The deliberately flaky test of the kill confirmation (5cdb338: a test
// that fails on unmutated code within the run never keeps a kill), on a
// real go test suite run by the binary. TestFlaky fails every second
// mutant run (it kills some of Big's mutants, which no test checks) and
// once on unmutated code:
//   - without the confirmation it is credited with those kills (smoke);
//   - failing on the 2nd unmutated run, which is the canary's repeat (or the
//     canary: they run at once), it is flaky before any mutant runs;
//   - failing on the 3rd, a killers' run after the mutants (one per worker),
//     it is flaky there, with no canary repeat as well;
//
// and every time the run kills what TestAdd kills, nothing else.
func TestAGoTestThatFailsAtRandomIsNeverCredited(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test and mutants four times")
	}
	needTools(t, "go")
	t.Setenv("CALC_SOURCE", calcSource)
	call := []string{"--no-coverage", "--include-uncovered", "--mutants=all", "--fresh", "--max-workers", "2", "--min-timeout", "120",
		"--suite", "test", "--", "go", "test", "./..."}
	run := func(unmutated string, set ...string) string {
		root := filepath.Join(t.TempDir(), "calc")
		testutil.WriteFile(t, filepath.Join(root, "go.mod"), "module example.com/calc\n\ngo 1.22\n")
		testutil.WriteFile(t, filepath.Join(root, "calc.go"), calcSource)
		testutil.WriteFile(t, filepath.Join(root, "calc_test.go"), flakyGoTest)
		t.Setenv("FLAKY_DIR", t.TempDir())
		t.Setenv("FLAKY_UNMUTATED", unmutated)
		var args []string
		for _, kv := range set {
			args = append(args, "--set", kv)
		}
		m := callOK(t, root, append(args, call...)...)
		return layerNote(m, ".", "mutants")
	}
	unconfirmed := run("0", "mutants.confirm-kills=false")
	if strings.Contains(unconfirmed, "flaky") || strings.HasPrefix(unconfirmed, "1 killed") || !strings.Contains(unconfirmed, "(7 run, 0 carried)") {
		t.Fatalf("smoke: without the confirmation TestFlaky kills some of Big's mutants: %q", unconfirmed)
	}
	const want = "1 killed, 6 survived, 0 uncovered (7 run, 0 carried); 1 flaky test(s) not credited: example.com/calc::TestFlaky"
	for _, c := range []struct {
		name, unmutated string
		set             []string
	}{
		{"the canary repeat", "2", nil},
		{"a killers' run", "3", nil},
		{"a killers' run, no canary repeat", "3", []string{"mutants.canary-repeats=0"}},
	} {
		if note := run(c.unmutated, c.set...); note != want {
			t.Errorf("%s: note\n %q\nwant\n %q", c.name, note, want)
		}
	}
}
