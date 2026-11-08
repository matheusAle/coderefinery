package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"coderefinery/harness/internal/matrix"
)

// Pair mode compares ONE upstream run with ONE coderefinery run that some
// other program made (bench/run.sh on the benchmark repos), with the same
// projection and judgement as the fixture oracle:
//
//	oracle -pair -tool crap|dry|mutate -metrics DIR -export FILE [-case NAME] [-jsonl FILE]
//
// DIR is the upstream run's .metrics directory (or a copy of it), FILE the
// `coderefinery export --json` document of the coderefinery run. Nothing is
// run and no scratch directory is claimed. The verdict is printed like a
// fixture case; -jsonl appends one pairLine per call (the benchmark's
// parity.jsonl). Exit 0 PASS, 1 FAIL or ERROR, 2 usage.

// pairLine is one compared pair, as a JSON line.
type pairLine struct {
	Case     string   `json:"case"`
	Tool     string   `json:"tool"`
	Verdict  string   `json:"verdict"`   // PASS, FAIL or ERROR
	WantRows int      `json:"want_rows"` // upstream's rows (-1: unreadable)
	GotRows  int      `json:"got_rows"`  // coderefinery's rows (-1: unreadable)
	Diffs    int      `json:"diffs"`     // value diffs that count (flakes excluded)
	Flakes   int      `json:"flakes"`    // timeout flakes excused by -timeout-flakes
	First    []string `json:"first,omitempty"`
	Error    string   `json:"error,omitempty"`
}

func runPair(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("oracle -pair", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		_        = fs.Bool("pair", true, "pair mode (this mode)")
		tool     = fs.String("tool", "", "crap, dry or mutate: which values to project")
		metrics  = fs.String("metrics", "", "upstream: the run's .metrics directory (or a copy of it)")
		export   = fs.String("export", "", "coderefinery: the run's `export --json` document")
		upExit   = fs.Int("upstream-exit", 0, "upstream's exit status (dryer writes no dry.edn when no file is of its languages: an empty set after exit 0)")
		name     = fs.String("case", "", "label printed and written to -jsonl (default <tool>)")
		jsonl    = fs.String("jsonl", "", "append the verdict as one JSON line here")
		floatTol = fs.Float64("float-tol", 0, "absolute tolerance for numbers; 0 = exact at upstream's rounding")
		flakes   = fs.Bool("timeout-flakes", false, "excuse killed-by-timeout vs survived disagreements")
		maxDiffs = fs.Int("max-diffs", 10, "print at most this many value diffs")
	)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	usage := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "oracle -pair: "+format+"\n", a...)
		return 2
	}
	switch {
	case fs.NArg() > 0:
		return usage("unexpected arguments %q", fs.Args())
	case *tool != "crap" && *tool != "dry" && *tool != "mutate":
		return usage("-tool %q: want crap, dry or mutate", *tool)
	case *metrics == "" || *export == "":
		return usage("needs -metrics DIR and -export FILE")
	}
	label := *name
	if label == "" {
		label = *tool
	}
	c := matrix.Case{Tool: *tool, Fixture: label}
	var want, got outcome
	if files, err := readMetricsDir(*metrics); err != nil {
		want.err = err
	} else {
		want.values, want.err = projectMetrics(*tool, files, *upExit, nil)
	}
	if doc, err := os.ReadFile(*export); err != nil {
		got.err = err
	} else {
		got.values, got.err = projectExport(*tool, doc)
	}
	want.values.Tool, got.values.Tool = *tool, *tool
	res := judge(c, want, got, Tolerance{FloatTol: *floatTol, TimeoutFlakes: *flakes}, nil)

	line := pairLine{Case: label, Tool: *tool, Verdict: res.Verdict(), WantRows: res.WantRows, GotRows: res.GotRows,
		Diffs: len(res.Diffs) - res.flakes, Flakes: res.flakes, Error: res.Err}
	for i, d := range res.Diffs {
		if i == *maxDiffs {
			break
		}
		line.First = append(line.First, d.String())
	}
	fmt.Fprintf(stdout, "%-40s want=%d got=%d diffs=%d flakes=%d %s\n", label, res.WantRows, res.GotRows, line.Diffs, res.flakes, line.Verdict)
	if res.Err != "" {
		fmt.Fprintf(stdout, "  %s\n", res.Err)
	}
	for _, d := range line.First {
		fmt.Fprintf(stdout, "  %s\n", d)
	}
	if n := len(res.Diffs) - len(line.First); n > 0 {
		fmt.Fprintf(stdout, "  ... %d more (raise -max-diffs)\n", n)
	}
	if *jsonl != "" {
		if err := appendJSONLine(*jsonl, line); err != nil {
			fmt.Fprintln(stderr, "oracle -pair:", err)
			return 2
		}
	}
	if line.Verdict != "PASS" {
		return 1
	}
	return 0
}

// readMetricsDir reads every file under dir, keyed ".metrics/<relative
// path>" like fixture.ReadMetrics keys a project's .metrics/.
func readMetricsDir(dir string) (map[string][]byte, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", dir)
	}
	files := map[string][]byte{}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		files[".metrics/"+filepath.ToSlash(rel)] = data
		return err
	})
	return files, err
}

func appendJSONLine(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return errors.Join(err, f.Close())
}

// isPair reports whether the arguments ask for pair mode.
func isPair(args []string) bool {
	for _, a := range args {
		if a == "-pair" || a == "--pair" {
			return true
		}
	}
	return false
}
