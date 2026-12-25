package measure

// Running a plan's steps in the real tree, with no store transaction open.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testresult"
)

// outcome is what running a module's plan produced, parsed in memory.
type outcome struct {
	results   *testresult.Run // nil: the runner wrote no results
	resultErr string          // why results is nil
	flaky     map[string]bool
	coverage  *Coverage
	covErr    string
	exit      int    // the last repetition's first failing non-optional step exit code
	tail      string // the last lines the steps wrote, for a non-zero exit with no failing case
	// output is the last maxProcessOutput bytes the first step (the test
	// run) printed in the last repetition: what the runner reported about
	// the whole run (logs.go)
	output  string
	seconds float64
	// carriedLogs are the log rows of the tests --affected carried from
	// the baseline (impact.go)
	carriedLogs []store.Log
}

// execute runs p Repeat times and reads what it wrote.
func execute(env Env, p *Plan, repeat int, out, progress io.Writer, verbose bool) outcome {
	var o outcome
	start := time.Now()
	var runs []*testresult.Run
	last := &tailWriter{}
	out = io.MultiWriter(out, last)
	first := &tailWriter{max: maxProcessOutput}
	for i := 0; i < repeat; i++ {
		last.reset()
		first.reset()
		clearReports(p)
		o.exit = 0
		for k, s := range p.Steps {
			if verbose {
				fmt.Fprintf(progress, "+ (%s) %s\n", env.Module.Dir, s.Display())
			}
			w := out
			if k == 0 && env.Level.Logs {
				w = io.MultiWriter(out, first)
			}
			if c := runStep(s, env.Module.Dir, w); c != 0 && !s.Optional && o.exit == 0 {
				o.exit = c
			}
		}
		if p.Collect != nil {
			if err := p.Collect(); err != nil && verbose {
				fmt.Fprintf(progress, "%s %s: collect: %v\n", env.Module.Lang, env.Module.Rel, err)
			}
		}
		run, err := loadResults(env, p)
		if err != nil {
			o.resultErr = err.Error()
		}
		runs = append(runs, run)
	}
	o.seconds = time.Since(start).Seconds()
	o.tail = last.lines(tailLines)
	o.output = first.text()
	o.results = runs[len(runs)-1]
	if o.results != nil {
		o.resultErr = ""
		dropOwnFiles(o.results)
	}
	o.flaky = flaky(runs)
	if p.Coverage != nil {
		cov, err := p.Coverage()
		if noTests(o.results) { // a tool with nothing to report may write no report (llvm-cov: no profiles)
			if err != nil {
				cov, err = &Coverage{Tool: p.Tool, Files: map[string]*CoverageFile{}}, nil
			}
			cov.Note = joinNotes(cov.Note, noTestsNote)
		}
		if err != nil {
			o.covErr = err.Error()
		} else {
			o.coverage = cov
		}
	}
	return o
}

// tailLines is how many of the runner's last output lines a failed run notes.
const tailLines = 5

// tailWriter keeps the last max bytes written to it (0: 4 KiB).
type tailWriter struct {
	buf []byte
	max int
}

func (w *tailWriter) Write(p []byte) (int, error) {
	limit := w.max
	if limit == 0 {
		limit = 4096
	}
	w.buf = append(w.buf, p...)
	if len(w.buf) > 2*limit {
		w.buf = append([]byte(nil), w.buf[len(w.buf)-limit:]...)
	}
	return len(p), nil
}

func (w *tailWriter) reset() { w.buf = nil }

// text is the last max bytes written (0: 4 KiB).
func (w *tailWriter) text() string {
	limit := w.max
	if limit == 0 {
		limit = 4096
	}
	if len(w.buf) > limit {
		return string(w.buf[len(w.buf)-limit:])
	}
	return string(w.buf)
}

// lines is the last n non-empty lines, joined by " | ".
func (w *tailWriter) lines(n int) string {
	var kept []string
	for _, l := range strings.Split(w.text(), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			kept = append(kept, l)
		}
	}
	if len(kept) > n {
		kept = kept[len(kept)-n:]
	}
	return strings.Join(kept, " | ")
}

// noTestsNote is the coverage and footprints note of a run with no tests
// (a crate without tests, a fuzz workspace): a result like any other, not a
// failure (2026-11-09 re-benchmark, bug 4).
const noTestsNote = "no tests ran: nothing is covered"

// noTests is whether the runner reported results holding no test (and no
// build failure).
func noTests(r *testresult.Run) bool { return r != nil && !r.BuildFailed && len(r.Cases) == 0 }

// clearReports removes the reports a previous repetition left at Results.
func clearReports(p *Plan) {
	if p.Results == "" {
		return
	}
	if discover.IsFile(p.Results) {
		_ = os.Remove(p.Results)
		return
	}
	matches, _ := filepath.Glob(filepath.Join(p.Results, "*.xml"))
	for _, m := range matches {
		_ = os.Remove(m)
	}
}

// loadResults is the plan's LoadResults, else testresult.Load rebased to
// the module.
func loadResults(env Env, p *Plan) (*testresult.Run, error) {
	if p.LoadResults != nil {
		return p.LoadResults()
	}
	if !discover.Exists(p.Results) {
		return nil, fmt.Errorf("the runner wrote no results (%s)", filepath.Base(p.Results))
	}
	run, err := testresult.Load(p.Results, env.Module.Dir, p.Tool)
	if err != nil {
		return nil, err
	}
	run.Rebase(env.Module.Rel)
	return run, nil
}

// dropOwnFiles drops cases whose file is under .coderefinery/ (a runner
// that collected a worker copy).
func dropOwnFiles(r *testresult.Run) {
	kept := r.Cases[:0]
	for _, c := range r.Cases {
		if !strings.HasPrefix(c.File, ".coderefinery/") && !strings.HasPrefix(c.Locator, ".coderefinery/") {
			kept = append(kept, c)
		}
	}
	r.Cases = kept
}

// flaky is the ids whose status differs between repetitions.
func flaky(runs []*testresult.Run) map[string]bool {
	seen := map[string]map[testresult.Status]bool{}
	for _, r := range runs {
		if r == nil {
			continue
		}
		for _, c := range r.Cases {
			if c.Parent {
				continue
			}
			if seen[c.ID] == nil {
				seen[c.ID] = map[testresult.Status]bool{}
			}
			seen[c.ID][c.Status] = true
		}
	}
	out := map[string]bool{}
	for id, statuses := range seen {
		if len(statuses) > 1 {
			out[id] = true
		}
	}
	return out
}

// failing is the non-flaky failing ids, sorted.
func failing(r *testresult.Run, flaky map[string]bool) []string {
	var out []string
	for _, id := range r.Failing() {
		if !flaky[id] {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// runStep runs one command; its output goes to out (stderr, or nothing
// with --quiet). A Stdout step's stdout goes to its file and the test
// output events are echoed.
func runStep(s Step, dir string, out io.Writer) int {
	cmd := exec.Command(s.Argv[0], s.Argv[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), s.Env...)
	cmd.Stderr = out
	if s.Stdout == "" {
		cmd.Stdout = out
		return exitCode(cmd.Run(), out)
	}
	sink, err := os.Create(s.Stdout)
	if err != nil {
		fmt.Fprintln(out, err)
		return 127
	}
	defer sink.Close()
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		fmt.Fprintln(out, err)
		return 127
	}
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(out, "failed to start: %v\n", err)
		return 127
	}
	sc := bufio.NewScanner(pipe)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		line := sc.Bytes()
		_, _ = sink.Write(append(line, '\n'))
		var ev struct{ Action, Output string }
		if len(line) > 0 && line[0] == '{' && json.Unmarshal(line, &ev) == nil {
			if ev.Action == "output" || ev.Action == "build-output" {
				fmt.Fprint(out, ev.Output)
			}
			continue
		}
		fmt.Fprintf(out, "%s\n", line)
	}
	return exitCode(cmd.Wait(), out)
}

func exitCode(err error, out io.Writer) int {
	if err == nil {
		return 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode()
	}
	fmt.Fprintln(out, err)
	return 127
}
