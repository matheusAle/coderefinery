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

	"github.com/matheusAle/coderefinery/internal/testutil"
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

// measure, assay and refine each append one line; history folds them per
// snapshot, newest first, with the trend; --metric, --since, --limit and
// --json narrow or reshape it.
func TestEveryRunAppendsAHistoryLineAndHistoryFoldsThem(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	root := copyFixture(t, "go-tests")
	gitRoot(t, root)
	head := strings.TrimSpace(testutil.Git(t, root, "rev-parse", "HEAD"))
	branch := strings.TrimSpace(testutil.Git(t, root, "symbolic-ref", "--short", "HEAD"))
	cmd := `go test -json -count=1 -covermode=count -coverprofile="$CODEREFINERY_COVERAGE_DIR/coverage.out" ./... > "$CODEREFINERY_RESULTS"`
	if m := measureRun(t, root, "--record", "--suite", "test", "--", "sh", "-c", cmd); m.code != 0 { // a call writes history with --record only
		t.Fatalf("measure: exit %d\n%s", m.code, m.stderr)
	}
	if code, _, stderr := cr(t, root, "assay", "--set", "thresholds.crap=2"); code != 3 {
		t.Fatalf("assay: exit %d\n%s", code, stderr)
	}
	code, stdout, stderr := cr(t, root, "refine")
	if code != 3 || !strings.Contains(stdout, "Duplicated tests: 2 pairs at score ≥ 0.80") {
		t.Fatalf("refine: exit %d\n%s\n%s", code, stdout, stderr)
	}
	lines := historyFile(t, root)
	if len(lines) != 3 {
		t.Fatalf("lines = %+v", lines)
	}
	var events []string
	for _, l := range lines {
		events = append(events, l.Event)
		if l.Commit != head || l.Tree != lines[0].Tree || l.Branch != branch || l.Tool != "v0.0.0-test" ||
			!reflect.DeepEqual(l.Layers, []string{"coverage", "results"}) {
			t.Errorf("%s line = %+v", l.Event, l)
		}
	}
	if !reflect.DeepEqual(events, []string{"measure", "assay", "refine"}) {
		t.Fatalf("events = %v", events)
	}
	if m := lines[0].Totals; m["tests"] < 3 || m["suite_s"] <= 0 || len(m) != 2 {
		t.Errorf("measure totals = %v", m)
	}
	if a := lines[1].Totals; a["functions"] < 4 || a["crap_over"] < 1 || a["dup_pairs"] != 0 || a["jsx_pairs"] != 0 || a["react_violations"] != 0 {
		t.Errorf("assay totals = %v", a)
	}
	// refine without footprints or mutants judges only dups
	if r := lines[2].Totals; !reflect.DeepEqual(r, map[string]float64{"dup_test_pairs": 2}) {
		t.Errorf("refine totals = %v", r)
	}

	// A second snapshot: one more offender.
	testutil.WriteFile(t, filepath.Join(root, "pricing", "extra.go"), "package pricing\n\nfunc Extra(a, b int) int {\n\tif a > b {\n\t\treturn a\n\t}\n\tif b > 10 {\n\t\treturn b\n\t}\n\treturn 0\n}\n")
	testutil.Git(t, root, "add", "-A")
	testutil.Git(t, root, "commit", "-qm", "extra")
	if code, _, stderr := cr(t, root, "assay", "--set", "thresholds.crap=2"); code != 3 {
		t.Fatalf("assay 2: exit %d\n%s", code, stderr)
	}
	first, second := lines[1].Totals["crap_over"], historyFile(t, root)[3].Totals["crap_over"]
	if second != first+1 {
		t.Fatalf("crap_over %v then %v", first, second)
	}

	code, stdout, _ = cr(t, root, "history")
	if code != 0 || !strings.HasPrefix(stdout, "history: 2 snapshots, newest first\n") ||
		!strings.Contains(stdout, "When              Commit        Branch  CRAP≥  Dups  JSX  React  Dup tests  Tests  Suite s  Layers") ||
		!strings.Contains(stdout, "trend "+head[:12]+" → ") || !strings.Contains(stdout, "CRAP≥ "+num(first)+" → "+num(second)+" (+1)") {
		t.Fatalf("history: exit %d\n%s", code, stdout)
	}
	code, stdout, _ = cr(t, root, "history", "--metric", "crap_over")
	if code != 0 || !strings.Contains(stdout, "history: crap_over over 2 snapshots") || !strings.Contains(stdout, num(second)+"      +1\n") {
		t.Fatalf("history --metric: exit %d\n%s", code, stdout)
	}
	code, stdout, _ = cr(t, root, "history", "--since", "2999-01-01")
	if code != 0 || stdout != "history: no runs recorded yet (measure, assay and refine each add a line)\n" {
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
	if doc.Command != "history" || len(h.Rows) != 1 || h.Rows[0].Commit == head || !reflect.DeepEqual(h.Rows[0].Events, []string{"assay"}) ||
		h.Rows[0].Totals["crap_over"] != second || len(h.Lines) != 1 || h.Lines[0].Event != "assay" {
		t.Fatalf("history --json --limit 1: %+v", doc)
	}
	if code, _, stderr := cr(t, root, "history", "--since", "yesterday"); code != 1 || !strings.Contains(stderr, `--since "yesterday": want YYYY-MM-DD`) {
		t.Fatalf("bad --since: exit %d %q", code, stderr)
	}
}

func num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
