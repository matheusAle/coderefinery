package main

// End to end: the Python collector's readers, its line tier, its no-context
// path and the coverage.py version matrix (docs/design-footprints.md §6),
// through `measure --per-test --keep-raw` on scratch copies of
// fixtures/python-footprints (the doc measure stored is kept as
// .coderefinery/work/raw/python/test/footprints.json, the call's raw dir).

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/report"
)

// pythonGolden is fixtures/python-footprints' footprints.json under the
// fixture venv (coverage.py 7.17.1, pytest-cov 7.0.0).
const pythonGolden = "testdata/python-footprints.json"

// readerKnob forces the helper's reader (a test and debug knob).
const readerKnob = "CODEREFINERY_FOOTPRINT_READER"

// pythonRun is one `measure --per-test` on a copy of the fixture.
type pythonRun struct {
	root, stderr string
	code         int
	m            measured
	raw          []byte // footprints.json, nil when none was written
	doc          *footprint.Doc
	contexts     map[string]any // the helper's contexts.json
	elapsed      time.Duration
}

func (r pythonRun) reader() string { s, _ := r.contexts["reader"].(string); return s }

// footprints is the root module's footprints layer: "status: note".
func (r pythonRun) footprints() string {
	for _, l := range r.m.doc.Sections.Modules[0].Layers {
		if l.Layer == "footprints" {
			return l.Status + ": " + l.Note
		}
	}
	return "none"
}

// runPythonFootprints runs `measure --per-test` on a copy of the fixture whose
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
	m := measureRun(t, root, "--per-test", "--keep-raw")
	run := pythonRun{root: root, stderr: m.stderr, code: m.code, m: m, elapsed: time.Since(start)}
	out := filepath.Join(root, ".coderefinery", "work", "raw", "python", "test")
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

const pythonMeasured = ". test: pytest (behind .venv/bin/python -m) 8 passed, 0 failed, 0 skipped [results, coverage, footprints]\n"

func TestPythonFootprintReadersAgree(t *testing.T) {
	fixturePython(t)
	auto, sqlite, api := runPythonFootprints(t, "", ""), runPythonFootprints(t, "", "sqlite"), runPythonFootprints(t, "", "api")
	for name, r := range map[string]pythonRun{"auto": auto, "sqlite": sqlite, "api": api} {
		if r.code != 0 || r.raw == nil || r.footprints() != "ok: " || !strings.HasSuffix(r.stderr, pythonMeasured) {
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
	const note = "line footprints only, no branch arms: the per-test arcs are unreadable (CODEREFINERY_FOOTPRINT_READER=json), " +
		"the lines come from coverage json --show-contexts"
	if r.code != 0 || r.footprints() != "ok: "+note || !strings.HasSuffix(r.stderr, pythonMeasured+"  footprints: "+note+"\n") {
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
	// the mutants run and refine work on line footprints (old mutate --attribute, tests)
	if m := measureRun(t, r.root, "--per-test", "--mutants", "--min-timeout", "300"); m.code != 0 || mutantsNote(m) != "6 killed, 1 survived, 0 uncovered (7 run, 0 carried)" {
		t.Fatalf("measure --mutants exit %d, note %q:\n%s", m.code, mutantsNote(m), m.stderr)
	}
	ref := refineRun(t, r.root)
	fp := ref.doc.Sections.Footprints
	if ref.code != 3 || !reflect.DeepEqual(fp.Granularity, map[string]string{"python": "line"}) || fp.Tests != 8 {
		t.Errorf("refine exit %d, footprints %+v:\n%s", ref.code, fp, ref.text)
	}
}

func TestPythonFootprintsWithoutContextsRunTheTestsAndNameTheInstall(t *testing.T) {
	py := fixturePython(t)
	// the fixture's interpreter behind a wrapper that hides pytest-cov (an
	// import that fails, no plugin autoload): the run goes through
	// `coverage run`, which records no per-test context
	venv := filepath.Join(t.TempDir(), "venv")
	shadow := filepath.Join(venv, "shadow", "pytest_cov")
	if err := os.MkdirAll(shadow, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shadow, "__init__.py"), []byte("raise ImportError(\"hidden by the test\")\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/sh\nPYTHONPATH=" + filepath.Dir(shadow) + " PYTEST_DISABLE_PLUGIN_AUTOLOAD=1 exec " + py + " \"$@\"\n"
	if err := os.MkdirAll(filepath.Join(venv, "bin"), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(venv, "bin", "python"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	r := runPythonFootprints(t, venv, "")
	interp := filepath.Join(r.root, ".venv", "bin", "python")
	want := "error: no footprints: no per-test contexts (they need coverage.py 5+ and pytest-cov 2.8+): run " + interp + " -m pip install -U coverage pytest-cov"
	if r.code != 0 || r.footprints() != want || strings.Count(r.stderr, "no footprints") != 1 {
		t.Fatalf("exit %d, footprints %q, want the tests run and one install line:\n%s", r.code, r.footprints(), r.stderr)
	}
	if r.raw != nil || r.contexts != nil {
		t.Errorf("no footprints.json and no helper output: %s %v", r.raw, r.contexts)
	}
	if got := r.m.layers("."); !reflect.DeepEqual(got, []string{"results:ok", "coverage:ok", "footprints:error"}) {
		t.Errorf("results and branch coverage are still stored: %v", got)
	}
}

// matrixVenvs is PY_FOOTPRINTS_VENVS: venvs (a path list) holding a
// coverage.py and pytest-cov pair each (CI's python-footprints-matrix job).
func matrixVenvs(t *testing.T) []string {
	t.Helper()
	venvs := filepath.SplitList(os.Getenv("PY_FOOTPRINTS_VENVS"))
	if len(venvs) == 0 {
		t.Skip("PY_FOOTPRINTS_VENVS is not set (a path list of venvs to run the fixture with)")
	}
	return venvs
}

func venvVersion(t *testing.T, venv, probe string) string {
	t.Helper()
	out, err := exec.Command(filepath.Join(venv, "bin", "python"), "-c", probe).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// atLeastPy compares a "major.minor[.patch]" version with major.minor.
func atLeastPy(version string, major, minor int) bool {
	var ma, mi int
	parts := strings.SplitN(version, ".", 3)
	if len(parts) < 2 {
		return false
	}
	for i, n := range []*int{&ma, &mi} {
		for _, c := range parts[i] {
			*n = *n*10 + int(c-'0')
		}
	}
	return ma > major || ma == major && mi >= minor
}

func TestPythonFootprintsVersionMatrix(t *testing.T) {
	if testing.Short() {
		t.Skip("runs pytest")
	}
	golden := readGolden(t)
	for _, venv := range matrixVenvs(t) {
		venv, _ := filepath.Abs(venv)
		cov := venvVersion(t, venv, "import coverage; print(coverage.__version__)")
		pcov := venvVersion(t, venv, "import importlib.metadata as m; print(m.version('pytest-cov'))")
		t.Run("coverage-"+cov, func(t *testing.T) {
			if cov == "" {
				t.Fatalf("%s: no coverage.py", venv)
			}
			auto := runPythonFootprints(t, venv, "")
			if !atLeastPy(cov, 5, 0) || !atLeastPy(pcov, 2, 8) {
				interp := filepath.Join(auto.root, ".venv", "bin", "python")
				// coverage.py before 5.0 has no `coverage json`: the results are
				// stored, coverage is missing with the upgrade line (exit 0)
				wantCode, layers := 0, []string{"results:ok", "coverage:ok", "footprints:error"}
				if !atLeastPy(cov, 5, 0) {
					layers = []string{"results:ok", "coverage:error", "footprints:error"}
				}
				if auto.code != wantCode || auto.raw != nil || !reflect.DeepEqual(auto.m.layers("."), layers) ||
					auto.footprints() != "error: no footprints: no per-test contexts (they need coverage.py 5+ and pytest-cov 2.8+): run "+
						interp+" -m pip install -U coverage pytest-cov" {
					t.Fatalf("coverage %s, pytest-cov %s: exit %d, layers %v:\n%s", cov, pcov, auto.code, auto.m.layers("."), auto.stderr)
				}
				if !atLeastPy(cov, 5, 0) {
					a := assayRun(t, auto.root, "--only", "crap")
					why := "not judged: missing coverage: python .: coverage.py " + cov + " has no `coverage json` (5.0+ does): run " +
						interp + " -m pip install -U coverage pytest-cov\n"
					// --only crap requires its layers: exit 4 (not judged), the reason the upgrade line
					if a.code != report.ExitNotJudged || !strings.Contains(a.stdout, why) || strings.Contains(auto.stderr, "no per-test footprints for python yet") {
						t.Fatalf("assay exit %d:\n%s\nmeasure:\n%s", a.code, a.stdout, auto.stderr)
					}
				}
				t.Logf("coverage %s, pytest-cov %s: no contexts, no footprints, tests ran, layers %v (%.2fs)", cov, pcov, layers, auto.elapsed.Seconds())
				return
			}
			if auto.code != 0 || auto.raw == nil || !strings.Contains(auto.stderr, pythonMeasured) {
				t.Fatalf("exit %d:\n%s", auto.code, auto.stderr)
			}
			api := runPythonFootprints(t, venv, "api")
			if auto.reader() != "sqlite" || api.reader() != "api" || !bytes.Equal(api.raw, auto.raw) {
				t.Errorf("readers %q/%q; the API reader's footprints.json differs:\n%s\n%s", auto.reader(), api.reader(), api.raw, auto.raw)
			}
			branch := atLeastPy(cov, 6, 5)
			sameLines(t, auto.root, branch, coveredLines(auto.doc), coveredLines(golden))
			universe := "identical universe lines"
			for path, f := range auto.doc.Files {
				if !reflect.DeepEqual(f.Lines, golden.Files[path].Lines) {
					universe = "universe lines differ: " + path + " " + intsText(f.Lines)
				}
			}
			if branch {
				if auto.doc.Granularity != footprint.GranBranch || strings.Contains(auto.stderr, "line footprints") {
					t.Errorf("granularity %q:\n%s", auto.doc.Granularity, auto.stderr)
				}
				for path, f := range auto.doc.Files {
					if !reflect.DeepEqual(f.Units, golden.Files[path].Units) {
						t.Errorf("%s units differ: %+v", path, f.Units)
					}
				}
				for id, test := range auto.doc.Tests {
					if !reflect.DeepEqual(test, golden.Tests[id]) {
						t.Errorf("%s differs: %+v", id, test)
					}
				}
			} else if auto.doc.Granularity != footprint.GranLine || !strings.HasPrefix(auto.footprints(), "ok: line footprints only, no branch arms: coverage.py "+
				cov+"'s JSON report lists no branch arcs (6.5+ does): run ") {
				t.Errorf("before 6.5 the footprints are lines: %q\n%s", auto.doc.Granularity, auto.stderr)
			}
			line := runPythonFootprints(t, venv, "json")
			if line.doc == nil || line.doc.Granularity != footprint.GranLine {
				t.Fatalf("the line tier: %+v\n%s", line.doc, line.stderr)
			}
			sameLines(t, line.root, branch, coveredLines(line.doc), coveredLines(golden))
			lines := "covered lines identical"
			if !branch {
				lines = "covered lines identical plus def lines"
			}
			t.Logf("coverage %s, pytest-cov %s: reader %s, %s, %s, %s; api reader identical; line tier too; %.2fs (api %.2fs, line %.2fs)",
				cov, pcov, auto.reader(), auto.doc.Granularity, lines, universe, auto.elapsed.Seconds(), api.elapsed.Seconds(), line.elapsed.Seconds())
		})
	}
}

// sameLines compares each test's covered lines with the golden's. Before
// coverage.py 6.5 (strict false; 5.x runs its Python tracer on 3.12) a test
// also covers the `def` line of each function it calls; the analysis never
// counts a function's first line, so only those may be extra.
func sameLines(t *testing.T, root string, strict bool, got, want map[string]map[string][]int) {
	t.Helper()
	if strict {
		if !reflect.DeepEqual(got, want) {
			t.Errorf("covered lines differ from %s:\n got %v\nwant %v", pythonGolden, got, want)
		}
		return
	}
	if len(got) != len(want) {
		t.Fatalf("tests: got %d, want %d", len(got), len(want))
	}
	for id, files := range want {
		for path, lines := range files {
			src, _ := os.ReadFile(filepath.Join(root, path))
			text := strings.Split(string(src), "\n")
			wanted := map[int]bool{}
			for _, l := range lines {
				wanted[l] = true
			}
			for _, l := range got[id][path] {
				if !wanted[l] && (l < 1 || l > len(text) || !strings.HasPrefix(strings.TrimSpace(text[l-1]), "def ")) {
					t.Errorf("%s %s: extra line %d is not a def line", id, path, l)
				}
				delete(wanted, l)
			}
			if len(wanted) > 0 {
				t.Errorf("%s %s: lines %v missing", id, path, wanted)
			}
		}
	}
}

func intsText(xs []int) string {
	s := append([]int(nil), xs...)
	sort.Ints(s)
	b, _ := json.Marshal(s)
	return string(b)
}
