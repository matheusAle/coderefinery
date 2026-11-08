package main

import (
	"fmt"
	"io"
	"strings"
	"time"

	"coderefinery/harness/internal/matrix"
)

// Result is the verdict on one case.
type Result struct {
	Case      matrix.Case
	Err       string // a side could not run or its output could not be read
	WantRows  int
	GotRows   int
	Diffs     []Diff
	Duration  time.Duration
	failing   bool
	flakes    int
	wantValid bool
}

func judge(c matrix.Case, want, got outcome, tol Tolerance) Result {
	r := Result{Case: c, Duration: got.duration, WantRows: -1, GotRows: -1}
	var errs []string
	if want.err != nil {
		errs = append(errs, "upstream: "+want.err.Error())
	} else {
		r.WantRows, r.wantValid = want.values.Rows(), true
	}
	if got.err != nil {
		errs = append(errs, "ours: "+got.err.Error())
	} else {
		r.GotRows = got.values.Rows()
	}
	if len(errs) > 0 {
		r.Err = strings.Join(errs, "; ")
		return r
	}
	r.Diffs = Compare(want.values, got.values, tol)
	r.failing = Failing(r.Diffs)
	for _, d := range r.Diffs {
		if d.Kind == "flake" {
			r.flakes++
		}
	}
	return r
}

// Verdict is PASS, FAIL or ERROR.
func (r Result) Verdict() string {
	switch {
	case r.Err != "":
		return "ERROR"
	case r.failing:
		return "FAIL"
	}
	return "PASS"
}

const rowFormat = "%-40s %6s %6s %6s %-6s %s\n"

func printHeader(w io.Writer) {
	fmt.Fprintf(w, rowFormat, "CASE", "WANT", "GOT", "DIFFS", "RESULT", "TIME")
	fmt.Fprintln(w, strings.Repeat("-", 78))
}

func printRow(w io.Writer, r Result) {
	count := func(n int) string {
		if n < 0 {
			return "-"
		}
		return fmt.Sprint(n)
	}
	diffs := "-"
	if r.Err == "" {
		diffs = fmt.Sprint(len(r.Diffs) - r.flakes)
		if r.flakes > 0 {
			diffs += fmt.Sprintf("+%df", r.flakes)
		}
	}
	fmt.Fprintf(w, rowFormat, r.Case.Name(), count(r.WantRows), count(r.GotRows), diffs, r.Verdict(), r.Duration.Round(time.Millisecond))
}

// printDiffs prints, for every case that did not pass (and every case with
// excused flakes), its error or its first max value diffs.
func printDiffs(w io.Writer, results []Result, max int) {
	for _, r := range results {
		if r.Verdict() == "PASS" && r.flakes == 0 {
			continue
		}
		fmt.Fprintf(w, "\n=== %s %s  args=%q\n", r.Verdict(), r.Case.Name(), r.Case.Args)
		if r.Err != "" {
			fmt.Fprintf(w, "  %s\n", r.Err)
			continue
		}
		for i, d := range r.Diffs {
			if i == max {
				fmt.Fprintf(w, "  ... %d more (raise -max-diffs)\n", len(r.Diffs)-max)
				break
			}
			fmt.Fprintf(w, "  %s\n", d)
		}
	}
}

// printSummary prints per-tool pass counts and the totals, and returns the
// exit status: 0 when every case passed, 1 otherwise.
func printSummary(w io.Writer, mode, adapter string, results []Result) int {
	var pass, fail, errs, rows, diffs, flakes int
	perTool := map[string][2]int{}
	var tools []string
	for _, r := range results {
		t := perTool[r.Case.Tool]
		if _, seen := perTool[r.Case.Tool]; !seen {
			tools = append(tools, r.Case.Tool)
		}
		t[1]++
		switch r.Verdict() {
		case "PASS":
			pass++
			t[0]++
		case "FAIL":
			fail++
		default:
			errs++
		}
		perTool[r.Case.Tool] = t
		if r.wantValid {
			rows += r.WantRows
		}
		diffs += len(r.Diffs) - r.flakes
		flakes += r.flakes
	}
	var parts []string
	for _, t := range tools {
		parts = append(parts, fmt.Sprintf("%s %d/%d", t, perTool[t][0], perTool[t][1]))
	}
	fmt.Fprintf(w, "\nSUMMARY mode=%s adapter=%s cases=%d PASS=%d FAIL=%d ERROR=%d | %s | rows=%d diffs=%d flakes=%d\n",
		mode, adapter, len(results), pass, fail, errs, strings.Join(parts, " "), rows, diffs, flakes)
	if fail+errs > 0 {
		return 1
	}
	return 0
}
