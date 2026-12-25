package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// cr runs the binary at root.
func cr(t *testing.T, root string, args ...string) (int, string, string) {
	t.Helper()
	return runCapture(append([]string{"--root", root}, args...), "v0.0.0-test")
}

type historyLine struct {
	Commit string             `json:"commit"`
	Tree   string             `json:"tree"`
	Branch string             `json:"branch"`
	Event  string             `json:"event"`
	Tool   string             `json:"tool"`
	Layers []string           `json:"layers"`
	Totals map[string]float64 `json:"totals"`

	Schema  int                `json:"schema"`
	Project string             `json:"project"`
	Suite   string             `json:"suite"`
	Kind    string             `json:"kind"`
	Metrics map[string]float64 `json:"metrics"`
}

// historyFile is every line of the month files, in file order.
func historyFile(t *testing.T, root string) []historyLine {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(root, ".coderefinery", "history", "*.jsonl"))
	var out []historyLine
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) == 0 {
			continue
		}
		for _, l := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
			var h historyLine
			if err := json.Unmarshal([]byte(l), &h); err != nil {
				t.Fatalf("%s: %v: %q", f, err, l)
			}
			out = append(out, h)
		}
	}
	return out
}

// Only `measure --record` appends: one schema 2 line per (commit, project,
// suite). history folds them per snapshot, newest first, with the trend;
// --metric, --since, --limit, --suite and --json narrow or reshape it.
func TestEveryRecordAppendsAHistoryLineAndHistoryFoldsThem(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	root := copyFixture(t, "go-tests")
	gitRoot(t, root)
	head := strings.TrimSpace(testutil.Git(t, root, "rev-parse", "HEAD"))
	branch := strings.TrimSpace(testutil.Git(t, root, "symbolic-ref", "--short", "HEAD"))
	cmd := `go test -json -count=1 -covermode=count -coverprofile="$CODEREFINERY_COVERAGE_DIR/coverage.out" ./... > "$CODEREFINERY_RESULTS"`
	record := func() {
		t.Helper()
		if m := measureRun(t, root, "--record", "--suite", "test", "--", "sh", "-c", cmd); m.code != 0 {
			t.Fatalf("measure: exit %d\n%s", m.code, m.stderr)
		}
	}
	if m := measureRun(t, root, "--suite", "test", "--", "sh", "-c", cmd); m.code != 0 {
		t.Fatalf("measure: exit %d\n%s", m.code, m.stderr)
	}
	if code, _, stderr := cr(t, root, "assay", "--set", "thresholds.crap=2"); code != 3 {
		t.Fatalf("assay: exit %d\n%s", code, stderr)
	}
	if code, stdout, stderr := cr(t, root, "refine"); code != 3 || !strings.Contains(stdout, "Duplicated tests: 2 pairs at score ≥ 0.80") {
		t.Fatalf("refine: exit %d\n%s\n%s", code, stdout, stderr)
	}
	if lines := historyFile(t, root); len(lines) != 0 {
		t.Fatalf("measure without --record, assay and refine wrote %+v", lines)
	}
	record()
	lines := historyFile(t, root)
	if len(lines) != 1 {
		t.Fatalf("lines = %+v", lines)
	}
	l := lines[0]
	if l.Schema != 4 || l.Event != "record" || l.Commit != head || l.Branch != branch || l.Tool != "v0.0.0-test" || l.Project != "." ||
		l.Suite != "test" || !reflect.DeepEqual(l.Layers, []string{"coverage", "results"}) {
		t.Errorf("line = %+v", l)
	}
	if m := l.Metrics; m["tests"] < 3 || m["suite_s"] <= 0 || m["failed"] != 0 || m["coverage"] <= 0 || m["crap_over"] < 1 {
		t.Errorf("metrics = %v", l.Metrics)
	}
	if a := l.Totals; a["tests"] < 3 || a["crap_over"] < 1 {
		t.Errorf("totals = %v", a)
	}

	// A second snapshot: one more offender.
	testutil.WriteFile(t, filepath.Join(root, "pricing", "extra.go"), "package pricing\n\nfunc Extra(a, b int) int {\n\tif a > b {\n\t\treturn a\n\t}\n\tif b > 10 {\n\t\treturn b\n\t}\n\treturn 0\n}\n")
	testutil.Git(t, root, "add", "-A")
	testutil.Git(t, root, "commit", "-qm", "extra")
	if m := measureRun(t, root, "--suite", "test", "--", "sh", "-c", cmd); m.code != 0 {
		t.Fatalf("measure 2: exit %d\n%s", m.code, m.stderr)
	}
	if code, _, stderr := cr(t, root, "assay", "--set", "thresholds.crap=2"); code != 3 {
		t.Fatalf("assay 2: exit %d\n%s", code, stderr)
	}
	record()
	first, second := lines[0].Totals["crap_over"], historyFile(t, root)[1].Totals["crap_over"]
	if second != first+1 {
		t.Fatalf("crap_over %v then %v", first, second)
	}

	code, stdout, _ := cr(t, root, "history")
	if code != 0 || !strings.HasPrefix(stdout, "history: 2 snapshots, newest first\n") ||
		!strings.Contains(stdout, "When              Commit        Branch  CRAP≥  Dups  Tests  Suite s  Layers") ||
		!strings.Contains(stdout, "trend "+head[:12]+" → ") || !strings.Contains(stdout, "CRAP≥ "+num(first)+" → "+num(second)+" (+1)") {
		t.Fatalf("history: exit %d\n%s", code, stdout)
	}
	code, stdout, _ = cr(t, root, "history", "--metric", "crap_over")
	if code != 0 || !strings.Contains(stdout, "history: crap_over over 2 snapshots") || !strings.Contains(stdout, num(second)+"      +1\n") {
		t.Fatalf("history --metric: exit %d\n%s", code, stdout)
	}
	code, stdout, _ = cr(t, root, "history", "--since", "2999-01-01")
	if code != 0 || stdout != "history: no runs recorded yet (measure --record adds a line)\n" {
		t.Fatalf("history --since: exit %d %q", code, stdout)
	}
	var doc struct {
		Command  string `json:"command"`
		Sections struct {
			History struct {
				Rows []struct {
					Commit string             `json:"commit"`
					Events []string           `json:"events"`
					Totals map[string]float64 `json:"totals"`
				} `json:"rows"`
				Lines []historyLine `json:"lines"`
			} `json:"history"`
		} `json:"sections"`
	}
	code, stdout, _ = cr(t, root, "history", "--json", "--limit", "1")
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil || code != 0 {
		t.Fatalf("history --json: exit %d %v\n%s", code, err, stdout)
	}
	h := doc.Sections.History
	if doc.Command != "history" || len(h.Rows) != 1 || h.Rows[0].Commit == head || !reflect.DeepEqual(h.Rows[0].Events, []string{"record"}) ||
		h.Rows[0].Totals["crap_over"] != second || len(h.Lines) != 1 || h.Lines[0].Event != "record" {
		t.Fatalf("history --json --limit 1: %+v", doc)
	}
	code, stdout, _ = cr(t, root, "history", "--suite", "test", "--metric", "tests")
	if code != 0 || !strings.Contains(stdout, "history: tests over 2 snapshots") {
		t.Fatalf("history --suite: exit %d\n%s", code, stdout)
	}
	if code, stdout, _ = cr(t, root, "history", "--suite", "other"); code != 0 || !strings.Contains(stdout, "no runs recorded yet") {
		t.Fatalf("history --suite other: exit %d\n%s", code, stdout)
	}
	if code, _, stderr := cr(t, root, "history", "--since", "yesterday"); code != 1 || !strings.Contains(stderr, `--since "yesterday": want YYYY-MM-DD`) {
		t.Fatalf("bad --since: exit %d %q", code, stderr)
	}
}

func num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// helpMetrics is the metric names `history --help` gives as examples of
// --metric.
func helpMetrics(t *testing.T) []string {
	t.Helper()
	code, stdout, stderr := runCapture([]string{"history", "--help"}, "v0.0.0-test")
	help := stdout + stderr
	_, after, ok := strings.Cut(help, "e.g. ")
	list, _, ok2 := strings.Cut(after, "\n  --since")
	if code != 0 || !ok || !ok2 {
		t.Fatalf("history --help: exit %d\n%s", code, help)
	}
	var out []string
	for _, f := range strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' }) {
		out = append(out, f)
	}
	return out
}

// The help's own examples of --metric hold without --suite: after measure,
// assay and refine, a --record call's totals carry every one of them
// (crap_over and dup_pairs 0 when clean, zero_kill and shadowed from
// refine), so each prints its series and exits 0. A snapshot recorded
// without assay says crap_over is not recorded, and still exits 0.
func TestHistoryHelpMetricsAreRecorded(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	metrics := helpMetrics(t)
	eqCall(t, "the help's examples", metrics, []string{"crap_over", "dup_pairs", "mutation_score", "survived", "zero_kill", "shadowed", "tests", "suite_s"})
	root := copyFixture(t, "go-tests")
	gitRoot(t, root)
	call := []string{"--suite", "test", "--mutants", "--", "go", "test", "./..."}
	callOK(t, root, call...)
	for _, cmd := range []string{"assay", "refine"} {
		if code, _, stderr := cr(t, root, cmd, "--report-only"); code != 0 {
			t.Fatalf("%s: exit %d\n%s", cmd, code, stderr)
		}
	}
	callOK(t, root, append([]string{"--record"}, call...)...)
	lines := historyFile(t, root)
	eqCall(t, "one line", len(lines), 1)
	var missing []string
	for _, m := range metrics {
		if _, ok := lines[0].Totals[m]; !ok {
			missing = append(missing, m)
		}
	}
	eqCall(t, "the line's totals carry every example", missing, []string(nil))
	eqCall(t, "assay judged it clean", []float64{lines[0].Totals["crap_over"], lines[0].Totals["dup_pairs"]}, []float64{0, 0})
	for _, m := range metrics {
		code, stdout, stderr := cr(t, root, "history", "--metric", m)
		if code != 0 || !strings.HasPrefix(stdout, "history: "+m+" over 1 snapshot, newest first\n") {
			t.Fatalf("history --metric %s: exit %d\n%s%s", m, code, stdout, stderr)
		}
	}

	testutil.WriteFile(t, filepath.Join(root, "pricing", "extra.go"), "package pricing\n\nfunc Extra(a int) int { return a + 1 }\n")
	testutil.Git(t, root, "add", "-A")
	testutil.Git(t, root, "commit", "-qm", "extra")
	callOK(t, root, "--record", "--suite", "test", "--", "go", "test", "./...")
	code, stdout, _ := cr(t, root, "history", "--limit", "1", "--metric", "crap_over")
	eqCall(t, "not assayed: not recorded, exit 0", []any{code, stdout}, []any{0,
		"history: crap_over is not recorded in the 1 snapshot shown: assay judges it; run coderefinery assay before measure --record\n"})
	// smoke: over both snapshots the series shows the one that has it
	code, stdout, _ = cr(t, root, "history", "--metric", "crap_over")
	if code != 0 || !strings.HasPrefix(stdout, "history: crap_over over 1 snapshot, newest first\n") {
		t.Fatalf("history --metric crap_over: exit %d\n%s", code, stdout)
	}
}
