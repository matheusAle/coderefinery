package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Pair mode: one upstream .metrics directory against one coderefinery
// export document, both canned in testdata/repo/outputs.

const outputs = "testdata/repo/outputs"

func pair(t *testing.T, args ...string) (int, string, []pairLine) {
	t.Helper()
	jsonl := filepath.Join(t.TempDir(), "parity.jsonl")
	var stdout, stderr bytes.Buffer
	code := run(append([]string{"-pair", "-jsonl", jsonl}, args...), &stdout, &stderr)
	var lines []pairLine
	if b, err := os.ReadFile(jsonl); err == nil {
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			var p pairLine
			if err := json.Unmarshal([]byte(l), &p); err != nil {
				t.Fatalf("jsonl line %q: %v", l, err)
			}
			lines = append(lines, p)
		}
	}
	return code, stdout.String() + stderr.String(), lines
}

func TestPairPassesWhenTheExportHoldsUpstreamsCrapRows(t *testing.T) {
	code, out, lines := pair(t, "-tool", "crap", "-case", "assay-crap/mini",
		"-metrics", outputs+"/clean/crap/coverage", "-export", outputs+"/store/clean/crap-coverage.json")
	if code != 0 {
		t.Fatalf("exit %d, want 0\n%s", code, out)
	}
	expectLines(t, out, "assay-crap/mini                          want=2 got=2 diffs=0 flakes=0 PASS")
	want := []pairLine{{Case: "assay-crap/mini", Tool: "crap", Verdict: "PASS", WantRows: 2, GotRows: 2}}
	if !reflect.DeepEqual(lines, want) {
		t.Fatalf("jsonl %+v, want %+v", lines, want)
	}
}

func TestPairFailsOnASeededValueAndNamesIt(t *testing.T) {
	code, out, lines := pair(t, "-tool", "crap", "-case", "assay-crap/mini",
		"-metrics", outputs+"/seeded/crap/coverage", "-export", outputs+"/store/clean/crap-coverage.json")
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, out)
	}
	diff := "value    mini grade crap: want 32.2441, got 32.24404"
	expectLines(t, out, "want=2 got=2 diffs=1 flakes=0 FAIL", diff)
	want := []pairLine{{Case: "assay-crap/mini", Tool: "crap", Verdict: "FAIL", WantRows: 2, GotRows: 2, Diffs: 1, First: []string{diff}}}
	if !reflect.DeepEqual(lines, want) {
		t.Fatalf("jsonl %+v, want %+v", lines, want)
	}
}

func TestPairComparesDuplicatePairsAndMutantOutcomes(t *testing.T) {
	for _, c := range []struct{ tool, metrics, export string }{
		{"dry", "/clean/dry/default", "/store/clean/dry-default.json"},
		{"mutate", "/clean/mutate/include-uncovered", "/store/clean/mutate-include-uncovered.json"},
	} {
		code, out, lines := pair(t, "-tool", c.tool, "-metrics", outputs+c.metrics, "-export", outputs+c.export)
		if code != 0 || len(lines) != 1 || lines[0].Verdict != "PASS" || lines[0].Case != c.tool || lines[0].WantRows == 0 || lines[0].WantRows != lines[0].GotRows {
			t.Errorf("%s: exit %d, lines %+v; want PASS with equal, non-zero rows\n%s", c.tool, code, lines, out)
		}
	}
}

func TestPairDryWithoutDryEdnIsEmptyOnlyAfterACleanExit(t *testing.T) {
	empty := t.TempDir()
	export := filepath.Join(t.TempDir(), "export.json")
	if err := os.WriteFile(export, []byte(`{"schema":1,"findings":[],"sections":{"layers":{}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, lines := pair(t, "-tool", "dry", "-metrics", empty, "-export", export)
	if code != 0 || lines[0].Verdict != "PASS" || lines[0].WantRows != 0 || lines[0].GotRows != 0 {
		t.Fatalf("exit %d, lines %+v; want PASS with 0 rows\n%s", code, lines, out)
	}
	code, out, lines = pair(t, "-tool", "dry", "-upstream-exit", "1", "-metrics", empty, "-export", export)
	if code != 1 || lines[0].Verdict != "ERROR" || !strings.Contains(lines[0].Error, "upstream: no .metrics/dry.edn") {
		t.Fatalf("exit %d, lines %+v; want ERROR naming the missing dry.edn\n%s", code, lines, out)
	}
}

func TestPairAnUnreadableSideIsAnErrorNotAnEmptySet(t *testing.T) {
	code, out, lines := pair(t, "-tool", "crap", "-metrics", outputs+"/clean/crap/coverage", "-export", outputs+"/store/clean/absent.json")
	if code != 1 || lines[0].Verdict != "ERROR" || lines[0].GotRows != -1 || !strings.Contains(lines[0].Error, "ours: open ") {
		t.Fatalf("exit %d, lines %+v; want ERROR on ours\n%s", code, lines, out)
	}
	// a coverage run's mutate snapshots name uncovered sites pair mode has no universe for
	code, out, lines = pair(t, "-tool", "mutate", "-metrics", outputs+"/clean/mutate/full", "-export", outputs+"/store/clean/mutate-full.json")
	if code != 1 || lines[0].Verdict != "ERROR" || !strings.Contains(lines[0].Error, "no universe to name them") {
		t.Fatalf("exit %d, lines %+v; want ERROR on upstream's uncovered sites\n%s", code, lines, out)
	}
}

func TestPairUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{"-tool", "react", "-metrics", "x", "-export", "y"},
		{"-tool", "crap", "-export", "y"},
		{"-tool", "crap", "-metrics", "x", "-export", "y", "extra"},
	} {
		code, out, lines := pair(t, args...)
		if code != 2 || lines != nil || !strings.Contains(out, "oracle -pair: ") {
			t.Errorf("%q: exit %d, lines %+v; want a usage error and no jsonl line\n%s", args, code, lines, out)
		}
	}
}
