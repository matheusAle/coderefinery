package e2e

// End to end: the store-backed mutants engine (internal/mutate Measure, the
// engine of `measure --mutants`) on the footprints fixtures, per language.
// `test --footprints` stands in for measure's level 0/1 (results, coverage,
// footprints are loaded into a store the way measure writes them); the
// engine then runs once narrowed to covering tests and once with the full
// suite, and both must store the same outcomes and killers.

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/mutate"
	"github.com/matheusAle/coderefinery/internal/store"
	"github.com/matheusAle/coderefinery/internal/testrun"
)

// TestMain lets this test binary stand in for coderefinery when the Go
// footprint wrapper calls it back (`<exe> __go-exec ...`), as
// cmd/coderefinery's tests do.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == footprint.GoExecCommand {
		os.Exit(footprint.GoExec(os.Args[2:], os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

// copyFixture copies fixtures/<name> to a temp dir; top-level entries named
// in linked (node_modules) are symlinked; .metrics, caches and target skipped.
func copyFixture(t *testing.T, name string, linked ...string) string {
	t.Helper()
	src, err := filepath.Abs(filepath.Join("..", "..", "..", "fixtures", name))
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(discover.Resolve(t.TempDir()), name)
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		for _, l := range linked {
			if rel == l {
				if err := os.Symlink(p, target); err != nil {
					return err
				}
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case d.IsDir():
			if d.Name() == ".metrics" || d.Name() == "__pycache__" || d.Name() == ".pytest_cache" || d.Name() == "target" {
				return filepath.SkipDir
			}
			return os.MkdirAll(target, 0o777)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode().Perm())
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

// pinAsdfNode: outside the repo asdf's node shim has no .tool-versions.
func pinAsdfNode(t *testing.T) {
	probe := exec.Command("node", "--version")
	probe.Dir = t.TempDir()
	if probe.Run() == nil || os.Getenv("ASDF_NODEJS_VERSION") != "" {
		return
	}
	shim, err := exec.LookPath("node")
	if err != nil {
		return
	}
	versions, _ := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(shim)), "installs", "nodejs", "*"))
	sort.Strings(versions)
	if len(versions) > 0 {
		t.Setenv("ASDF_NODEJS_VERSION", filepath.Base(versions[len(versions)-1]))
	}
}

func mavenAvailable(t *testing.T) bool {
	for _, argv := range [][]string{{"mvn", "-v"}, {"javac", "-version"}} {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir = t.TempDir()
		if cmd.Run() != nil {
			return false
		}
	}
	return true
}

func rustToolchainMissing() string {
	for _, tool := range []string{"cargo", "cargo-nextest", "cargo-llvm-cov"} {
		if _, err := exec.LookPath(tool); err != nil {
			return tool
		}
	}
	if _, _, err := footprint.FindRustTools("."); err != nil {
		return "llvm-tools-preview (" + err.Error() + ")"
	}
	return ""
}

func needPython(t *testing.T, root string) {
	t.Helper()
	if err := exec.Command(filepath.Join(root, ".venv", "bin", "python"), "-c", "import pytest, coverage, pytest_cov").Run(); err != nil {
		t.Skipf("the fixture venv lacks pytest/coverage/pytest-cov (run fixtures/setup-tests.sh): %v", err)
	}
}

type mutantsFixture struct {
	s   *store.Store
	req mutate.Request
}

func blobOf(data []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

// storeLayers runs `test --footprints` on root and stores its one module's
// results, coverage (the union of the footprints) and footprints.
func storeLayers(t *testing.T, root, lang, wantSummary string) mutantsFixture {
	t.Helper()
	var out, errb bytes.Buffer
	code := testrun.Main([]string{"--root", root, "--footprints"}, &out, &errb)
	stderr := errb.String()
	if code != 0 || !strings.Contains(stderr, wantSummary) {
		t.Fatalf("test --footprints exit %d, want %q:\n%s", code, wantSummary, stderr)
	}
	recs, err := testrun.ReadRuns(root)
	if err != nil || len(recs) != 1 {
		t.Fatalf("runs.edn %v %+v", err, recs)
	}
	rec := recs[0]
	results, err := testrun.LoadModuleResults(root, rec.Results, rec.Module, rec.Tool)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := footprint.Read(filepath.Join(root, filepath.FromSlash(rec.Footprints)))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s, err := store.Open(ctx, root, store.Options{Tool: "e2e"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	var tests []store.Test
	for _, c := range results.Cases {
		tests = append(tests, store.Test{Key: c.ID, Locator: c.Locator, File: c.File, Suite: c.Suite, Name: c.Name, Base: c.Base,
			Parent: c.Parent, Status: store.TestStatus(c.Status), Duration: c.Duration, Failure: c.Failure})
	}
	var files []mutate.File
	req := mutate.Request{Root: root, Lang: lang, ModuleDir: filepath.Join(root, filepath.FromSlash(rec.Module)),
		Mode: mutate.ModeAll, MinTimeout: 300, MaxWorkers: 4, Stderr: &strings.Builder{}}
	err = s.Update(ctx, func(tx *store.Tx) error {
		snap, err := tx.Snapshot("e2e", "tree", false)
		if err != nil {
			return err
		}
		mod, err := tx.Module(rec.Module, lang, rec.Tool)
		if err != nil {
			return err
		}
		req.Snapshot, req.Key = snap.ID, store.RunKey{Module: mod.ID, InputHash: "in"}
		fvs := map[string]int64{}
		var cov []store.FileCoverage
		var paths []string
		for p := range doc.Files {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
			if err != nil {
				return err
			}
			blob := blobOf(data)
			fv, err := tx.FileVersion(p, blob, strings.Count(string(data), "\n"))
			if err != nil {
				return err
			}
			fvs[p] = fv
			files = append(files, mutate.File{Path: p, Blob: blob})
			hit := store.Bits{}
			for _, ft := range doc.Tests {
				if c := ft.Covered[p]; c != nil {
					for _, l := range c.Lines {
						hit.Set(l)
					}
				}
			}
			cov = append(cov, store.FileCoverage{FileVersion: fv, Exec: store.BitsOf(doc.Files[p].Lines...), Hit: hit})
		}
		key := func(l store.Layer) store.RunKey {
			return store.RunKey{Module: mod.ID, Layer: l, InputHash: "in", Producer: 1}
		}
		rw, err := tx.NewRun(snap.ID, key(store.Results))
		if err == nil {
			err = rw.Tests(tests)
		}
		if err == nil {
			err = rw.Finish(store.RunOK, "", 1)
		}
		if err != nil {
			return err
		}
		req.Results = rw.ID()
		if rw, err = tx.NewRun(snap.ID, key(store.Coverage)); err == nil {
			err = rw.Coverage(cov)
		}
		if err == nil {
			err = rw.Finish(store.RunOK, "", 1)
		}
		if err != nil {
			return err
		}
		req.Coverage = rw.ID()
		var fps []store.Footprint
		for id, ft := range doc.Tests {
			for p, c := range ft.Covered {
				if fv, ok := fvs[p]; ok {
					fps = append(fps, store.Footprint{Test: id, FileVersion: fv, Lines: store.BitsOf(c.Lines...)})
				}
			}
		}
		if rw, err = tx.NewRun(snap.ID, key(store.Footprints)); err == nil {
			err = rw.Tests(tests)
		}
		if err == nil {
			err = rw.Footprints(fps)
		}
		if err == nil {
			err = rw.Finish(store.RunOK, "", 1)
		}
		req.Footprints = rw.ID()
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	req.Files = files
	return mutantsFixture{s: s, req: req}
}

// measureBoth runs the engine narrowed (footprints) and with the full
// suite (no footprints), as two runs of different options.
func (f mutantsFixture) measureBoth(t *testing.T) (narrowed, full mutate.Report) {
	t.Helper()
	ctx := context.Background()
	req := f.req
	req.Key.Options = `{"narrow":true}`
	narrowed, err := mutate.Measure(ctx, f.s, req)
	if err != nil {
		t.Fatal(err)
	}
	req.Key.Options, req.Footprints = `{"narrow":false}`, 0
	full, err = mutate.Measure(ctx, f.s, req)
	if err != nil {
		t.Fatal(err)
	}
	return narrowed, full
}

// verdicts is "<path>:<line> <original> -> <replacement>" -> "<outcome>[ sentinel][ killers]".
func verdicts(rep mutate.Report) map[string]string {
	out := map[string]string{}
	for _, m := range rep.Mutants {
		k := fmt.Sprintf("%s:%d %s -> %s @%d", m.Path, m.Line, m.Original, m.Replacement, m.StartByte)
		v := string(m.Outcome)
		if m.Sentinel != "" {
			v += " " + m.Sentinel
		}
		if len(m.KilledBy) > 0 {
			v += " " + strings.Join(m.KilledBy, ",")
		}
		out[k] = v
	}
	return out
}

func narrowedCount(rep mutate.Report) int {
	n := 0
	for _, m := range rep.Mutants {
		if m.Narrowed {
			n++
		}
	}
	return n
}

// expectEquivalent: same verdicts narrowed and full, some kills narrowed,
// every named verdict as given, and nothing left in the project.
func expectEquivalent(t *testing.T, root string, narrowed, full mutate.Report, named map[string]string) {
	t.Helper()
	nv, fv := verdicts(narrowed), verdicts(full)
	if !reflect.DeepEqual(nv, fv) {
		for k := range fv {
			if nv[k] != fv[k] {
				t.Errorf("%s: narrowed %q full %q", k, nv[k], fv[k])
			}
		}
		t.Fatalf("narrowed and full verdicts differ (%d vs %d sites)", len(nv), len(fv))
	}
	if narrowed.Killed == 0 || narrowed.Survived == 0 || narrowedCount(narrowed) == 0 || narrowedCount(full) != 0 {
		t.Fatalf("killed %d survived %d narrowed %d (full %d)", narrowed.Killed, narrowed.Survived, narrowedCount(narrowed), narrowedCount(full))
	}
	if os.Getenv("CR_DUMP_VERDICTS") != "" {
		for k, v := range nv {
			t.Logf("%s => %s", k, v)
		}
	}
	for k, want := range named {
		if nv[k] != want {
			t.Errorf("%s: got %q want %q", k, nv[k], want)
		}
	}
	if narrowed.Status != store.RunOK || len(narrowed.Unstable) != 0 {
		t.Errorf("status %s unstable %v note %q", narrowed.Status, narrowed.Unstable, narrowed.Note)
	}
	if _, err := os.Stat(filepath.Join(root, ".coderefinery", "work", "workers")); !os.IsNotExist(err) {
		t.Error("workers are removed")
	}
}

func TestMutantsEngineNarrowsLikeTheFullSuiteOnPython(t *testing.T) {
	if testing.Short() {
		t.Skip("runs pytest and mutants")
	}
	t.Parallel()
	root := copyFixture(t, "python-footprints")
	needPython(t, root)
	narrowed, full := storeLayers(t, root, "python", "python .: pytest 8 passed").measureBoth(t)
	expectEquivalent(t, root, narrowed, full, map[string]string{
		"src/shop/pricing.py:16 >= -> > @405": "killed tests/test_quote.py::test_shipping_is_free_from_100",
		"src/shop/pricing.py:12 * -> / @315":  "killed tests/test_quote.py::test_vip_quote_total,tests/unit/test_pricing.py::test_vip_customers_get_their_rate",
		"src/shop/quote.py:12 + -> - @302":    "survived",
	})
}

func TestMutantsEngineNarrowsLikeTheFullSuiteOnGo(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test and mutants")
	}
	t.Parallel()
	root := copyFixture(t, "go-footprints")
	narrowed, full := storeLayers(t, root, "go", "go .: go 8 passed").measureBoth(t)
	// the built-in Go plan runs the mutated package: quote's tests cannot kill a pricing mutant
	expectEquivalent(t, root, narrowed, full, map[string]string{
		"pricing/pricing.go:29 0 -> 1 @672":    "killed example.com/shop/pricing::TestBigOrdersShipFree",
		"pricing/pricing.go:28 >= -> > @654":   "survived",
		"quote/quote.go:21 false -> true @577": "uncovered",
	})
}

func TestMutantsEngineNarrowsLikeTheFullSuiteOnJS(t *testing.T) {
	if testing.Short() {
		t.Skip("runs vitest/jest and mutants")
	}
	for _, c := range []struct {
		fixture, runner string
		named           map[string]string
	}{
		{"ts-footprints", "vitest", map[string]string{
			"src/pricing.ts:16 >= -> > @409": "killed test/quote.test.ts::shipping is free from 100",
			"src/quote.ts:17 + -> - @467":    "survived",
		}},
		{"js-footprints", "jest", map[string]string{
			"lib/pricing.js:18 >= -> > @375": "killed __tests__/quote.test.js::shipping is free from 100",
			"lib/quote.js:12 + -> - @326":    "survived",
		}},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			if _, err := os.Stat(filepath.Join("..", "..", "..", "fixtures", c.fixture, "node_modules")); err != nil {
				t.Skip("node_modules missing: run fixtures/setup-tests.sh")
			}
			pinAsdfNode(t)
			root := copyFixture(t, c.fixture, "node_modules")
			narrowed, full := storeLayers(t, root, "typescript", "typescript .: "+c.runner+" 8 passed").measureBoth(t)
			expectEquivalent(t, root, narrowed, full, c.named)
		})
	}
}

func TestMutantsEngineNarrowsLikeTheFullSuiteOnRust(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the fixture crate and runs mutants")
	}
	if missing := rustToolchainMissing(); missing != "" {
		t.Skip("the Rust footprint collector needs " + missing)
	}
	if shared, ok := os.LookupEnv("CARGO_TARGET_DIR"); ok {
		_ = os.Unsetenv("CARGO_TARGET_DIR")
		t.Cleanup(func() { _ = os.Setenv("CARGO_TARGET_DIR", shared) })
	}
	root := copyFixture(t, "rust-footprints")
	narrowed, full := storeLayers(t, root, "rust", "rust .: nextest").measureBoth(t)
	expectEquivalent(t, root, narrowed, full, map[string]string{
		"src/pricing.rs:23 >= -> > @544": "killed tests/quote.rs::shipping_is_free_from_100",
		"src/pricing.rs:13 < -> <= @297": "killed shop::pricing::tests::price_of_nothing_is_zero",
		"src/quote.rs:25 + -> - @621":    "survived",
	})
}

func TestMutantsEngineNarrowsLikeTheFullSuiteOnJava(t *testing.T) {
	if testing.Short() {
		t.Skip("runs Maven and mutants")
	}
	t.Parallel()
	if !mavenAvailable(t) {
		t.Skip("needs mvn and a JDK on PATH (with asdf: ASDF_JAVA_VERSION)")
	}
	root := copyFixture(t, "java-footprints")
	f := storeLayers(t, root, "java", "java .: surefire 8 passed")
	// each Maven run costs seconds: two lines, a cross-class kill and a survivor
	f.req.Lines = map[int]bool{24: true, 28: true}
	narrowed, full := f.measureBoth(t)
	expectEquivalent(t, root, narrowed, full, map[string]string{
		"src/main/java/shop/pricing/PricingService.java:28 >= -> > @723": "killed src/test/java/shop/quote/QuoteServiceTest.java::QuoteServiceTest::shippingIsFreeFrom100",
		"src/main/java/shop/quote/QuoteService.java:24 + -> - @637":      "survived",
	})
}

// Bug 5 (benchmarks 2026-11-07): flask's test_run_cert_path failed in every
// mutate worker, unmutated, so every mutant counted as killed. Here
// test_runs_from_the_checkout stands in for it (it compares its own location
// with the checkout's, which no copy of the project can pass), and
// test_real_path fails under the old symlink overlay but passes in a copy.
func TestMutantsEngineCanaryKeepsAWorkerOnlyFailureFromKilling(t *testing.T) {
	if testing.Short() {
		t.Skip("runs pytest and mutants")
	}
	root := copyFixture(t, "python-footprints")
	needPython(t, root)
	t.Setenv("CR_E2E_CHECKOUT", root)
	writeTestFile(t, filepath.Join(root, "tests", "test_where.py"), `import os


def test_runs_from_the_checkout():
    assert os.path.dirname(os.path.dirname(os.path.abspath(__file__))) == os.environ["CR_E2E_CHECKOUT"]


def test_real_path():
    assert os.path.realpath(__file__) == os.path.abspath(__file__)
`)
	f := storeLayers(t, root, "python", "python .: pytest 10 passed")
	rep, err := mutate.Measure(context.Background(), f.s, f.req)
	if err != nil {
		t.Fatal(err)
	}
	unstable := "tests/test_where.py::test_runs_from_the_checkout"
	if !reflect.DeepEqual(rep.Unstable, []string{unstable}) || rep.Failing != nil || rep.Status != store.RunOK ||
		!strings.Contains(rep.Note, "1 worker-unstable test(s) not credited: "+unstable) {
		t.Fatalf("unstable %v failing %v status %s note %q", rep.Unstable, rep.Failing, rep.Status, rep.Note)
	}
	v := verdicts(rep)
	for k, want := range map[string]string{
		"src/shop/pricing.py:16 >= -> > @405": "killed tests/test_quote.py::test_shipping_is_free_from_100",
		"src/shop/quote.py:12 + -> - @302":    "survived",
	} {
		if v[k] != want {
			t.Errorf("%s: got %q want %q", k, v[k], want)
		}
	}
	for k, verdict := range v {
		if strings.Contains(verdict, "test_where.py") {
			t.Errorf("%s credited to a test_where test: %s", k, verdict)
		}
	}
	if rep.Survived == 0 {
		t.Fatal("a worker-only failure turned every mutant into a kill")
	}
	stored, err := f.s.Tests(context.Background(), rep.Run)
	if err != nil || len(stored) != 1 || stored[0].Key != unstable || !strings.HasPrefix(stored[0].Failure, "worker-unstable: ") {
		t.Fatalf("worker-unstable rows %v %+v", err, stored)
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
		t.Fatal(err)
	}
}
