package main

// End to end: the Python collector's readers and its line tier
// (docs/design-footprints.md §6), on scratch copies of
// fixtures/python-footprints.

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/matheusAle/coderefinery/internal/footprint"
)

// pythonGolden is fixtures/python-footprints' footprints.json under the
// fixture venv (coverage.py 7.17.1, pytest-cov 7.0.0).
const pythonGolden = "testdata/python-footprints.json"

// readerKnob forces the helper's reader (a test and debug knob).
const readerKnob = "CODEREFINERY_FOOTPRINT_READER"

// pythonRun is one `test --footprints` on a copy of the fixture.
type pythonRun struct {
	root, stderr string
	code         int
	raw          []byte // footprints.json, nil when none was written
	doc          *footprint.Doc
	contexts     map[string]any // the helper's contexts.json
	elapsed      time.Duration
}

func (r pythonRun) reader() string { s, _ := r.contexts["reader"].(string); return s }

// runPythonFootprints runs `test --footprints` on a copy of the fixture whose
// .venv links to venv ("" keeps the fixture's), the helper's reader forced
// to reader ("" = its own choice).
func runPythonFootprints(t *testing.T, venv, reader string) pythonRun {
	t.Helper()
	root := copyFixture(t, "python-footprints")
	if venv != "" {
		link := filepath.Join(root, ".venv")
		_ = os.Remove(link) // the copied symlink, never its target
		if err := os.Symlink(venv, link); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(readerKnob, reader)
	start := time.Now()
	code, _, stderr := runCapture([]string{"test", "--root", root, "--footprints"}, "v")
	run := pythonRun{root: root, stderr: stderr, code: code, elapsed: time.Since(start)}
	out := filepath.Join(root, ".metrics", "tests", "python")
	if raw, err := os.ReadFile(filepath.Join(out, footprint.FileName)); err == nil {
		run.raw = raw
		if run.doc, err = footprint.Read(filepath.Join(out, footprint.FileName)); err != nil {
			t.Fatal(err)
		}
	}
	if raw, err := os.ReadFile(filepath.Join(out, "coverage", "contexts.json")); err == nil {
		if err := json.Unmarshal(raw, &run.contexts); err != nil {
			t.Fatal(err)
		}
	}
	return run
}

func fixturePython(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("runs pytest")
	}
	py, _ := filepath.Abs("../../fixtures/python-footprints/.venv/bin/python")
	if err := exec.Command(py, "-c", "import pytest, coverage, pytest_cov").Run(); err != nil {
		t.Skip("fixtures/python-footprints/.venv missing: run fixtures/setup-tests.sh")
	}
	return py
}

func readGolden(t *testing.T) *footprint.Doc {
	t.Helper()
	doc, err := footprint.Read(pythonGolden)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// coveredLines is each test's covered lines per file.
func coveredLines(doc *footprint.Doc) map[string]map[string][]int {
	out := map[string]map[string][]int{}
	for id, test := range doc.Tests {
		out[id] = map[string][]int{}
		for f, c := range test.Covered {
			if len(c.Lines) > 0 {
				out[id][f] = c.Lines
			}
		}
	}
	return out
}

func TestPythonFootprintReadersAgree(t *testing.T) {
	fixturePython(t)
	auto, sqlite, api := runPythonFootprints(t, "", ""), runPythonFootprints(t, "", "sqlite"), runPythonFootprints(t, "", "api")
	for name, r := range map[string]pythonRun{"auto": auto, "sqlite": sqlite, "api": api} {
		if r.code != 0 || r.raw == nil || !strings.Contains(r.stderr, "python .: pytest 8 passed, 0 failed, 0 skipped (branch coverage, contexts, footprints)\n") {
			t.Fatalf("%s: exit %d:\n%s", name, r.code, r.stderr)
		}
	}
	if auto.reader() != "sqlite" || sqlite.reader() != "sqlite" || api.reader() != "api" {
		t.Fatalf("readers: auto %q, sqlite %q, api %q", auto.reader(), sqlite.reader(), api.reader())
	}
	if !bytes.Equal(api.raw, sqlite.raw) || !bytes.Equal(auto.raw, sqlite.raw) {
		t.Errorf("the API reader's footprints.json differs from the SQLite reader's:\n%s\n%s", api.raw, sqlite.raw)
	}
	for _, c := range []map[string]any{sqlite.contexts, api.contexts} {
		delete(c, "reader") // only the reader may differ (the schema is the data file's)
	}
	if !reflect.DeepEqual(api.contexts, sqlite.contexts) || len(api.contexts["tests"].(map[string]any)) != 8 {
		t.Errorf("contexts.json beyond its reader: api %v\nsqlite %v", api.contexts, sqlite.contexts)
	}
	golden, _ := os.ReadFile(pythonGolden)
	if !bytes.Equal(sqlite.raw, golden) {
		t.Errorf("footprints.json is not %s:\n%s", pythonGolden, sqlite.raw)
	}
	// smoke: the values the analysis relies on
	vip := api.doc.Tests["tests/test_quote.py::test_vip_quote_total"]
	if api.doc.Granularity != footprint.GranBranch || len(api.doc.Tests) != 8 || vip == nil ||
		strings.Join(vip.Covered["src/shop/pricing.py"].Units, " ") != "11>12 16>17 9>11" || len(vip.Targets) != 3 {
		t.Errorf("api footprints: %+v", vip)
	}
}

func TestPythonLineFootprintsWhenArcsAreUnreadable(t *testing.T) {
	fixturePython(t)
	r := runPythonFootprints(t, "", "json")
	if r.code != 0 || !strings.Contains(r.stderr, "python .: line footprints only, no branch arms: the per-test arcs are unreadable (CODEREFINERY_FOOTPRINT_READER=json), "+
		"the lines come from coverage json --show-contexts\npython .: pytest 8 passed, 0 failed, 0 skipped (branch coverage, contexts, footprints)\n") {
		t.Fatalf("exit %d:\n%s", r.code, r.stderr)
	}
	if r.reader() != "none" || r.doc.Granularity != footprint.GranLine || r.doc.Tool != "coverage.py 7.17.1 (pytest-cov contexts)" {
		t.Fatalf("reader %q, doc %+v", r.reader(), r.doc)
	}
	golden := readGolden(t)
	for path, f := range r.doc.Files {
		if len(f.Units) != 0 || !reflect.DeepEqual(f.Lines, golden.Files[path].Lines) {
			t.Errorf("%s: a line universe has the report's lines and no unit: %+v", path, f)
		}
	}
	if got, want := coveredLines(r.doc), coveredLines(golden); !reflect.DeepEqual(got, want) {
		t.Errorf("per-line contexts give the lines the arcs gave:\n got %v\nwant %v", got, want)
	}
	for id, test := range r.doc.Tests {
		if !reflect.DeepEqual(test.Targets, golden.Tests[id].Targets) {
			t.Errorf("%s: targets do not depend on the tier: %+v", id, test.Targets)
		}
	}
	arms, _ := os.ReadFile(filepath.Join(r.root, ".metrics", "tests", "arms.edn"))
	if !strings.HasSuffix(string(arms), " :arms [\n]}\n") {
		t.Errorf("arms.edn lists no arm it does not have:\n%s", arms)
	}
	if code, stdout, stderr := runCapture([]string{"mutate", "--root", r.root, "--attribute", "--min-timeout", "300"}, "v"); code != 3 {
		t.Fatalf("mutate --attribute exit %d:\n%s\n%s", code, stdout, stderr)
	}
	code, stdout, _ := runCapture([]string{"tests", "--root", r.root}, "v")
	edn, _ := os.ReadFile(filepath.Join(r.root, ".metrics", "tests.edn"))
	if code != 3 || !strings.Contains(stdout, "\nTest footprints (python line): 8 tests, ") || strings.Contains(stdout, "python branch") ||
		!strings.Contains(string(edn), ` :footprints {:granularity {"python" "line"} :tests 8 `) {
		t.Errorf("tests exit %d:\n%s\n%s", code, stdout, edn)
	}
}
