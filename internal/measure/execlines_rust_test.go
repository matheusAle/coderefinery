package measure

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/source"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testcode"
)

// lcovOf is `cargo llvm-cov report --lcov` over the profiles a wrapped run
// left: per repo-relative file, its DA records (line -> count).
func (w rustWrapped) lcovOf(t *testing.T) map[string]map[int]int {
	t.Helper()
	path := filepath.Join(w.inv.CoverageDir, "lcov.info")
	cmd := exec.Command("cargo", "llvm-cov", "report", "--lcov", "--output-path", path)
	cmd.Dir, cmd.Env = w.inv.Dir, append(os.Environ(), w.env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("cargo llvm-cov report --lcov: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]map[int]int{}
	var file string
	for _, line := range strings.Split(string(raw), "\n") {
		if f, ok := strings.CutPrefix(line, "SF:"); ok {
			rel, _ := discover.RelativeTo(discover.Resolve(f), w.inv.Root)
			file = rel
			out[file] = map[int]int{}
		}
		if da, ok := strings.CutPrefix(line, "DA:"); ok {
			n, c, _ := strings.Cut(da, ",")
			l, _ := strconv.Atoi(n)
			count, _ := strconv.Atoi(c)
			out[file][l] = count
		}
	}
	return out
}

// withoutTests is the DA lines of a file outside its test code, and those
// with a count.
func withoutTests(t *testing.T, root, rel string, da map[int]int) (exec, hit []int) {
	t.Helper()
	text, err := source.Read(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	tests := testcode.RustTestCode(text)
	for l := 1; l <= strings.Count(text, "\n")+1; l++ {
		n, ok := da[l]
		if !ok || testcode.In(tests, l) {
			continue
		}
		exec = append(exec, l)
		if n > 0 {
			hit = append(hit, l)
		}
	}
	return exec, hit
}

// fixtures/rust-exec-lines measured suite by suite in one target dir, as
// pdfxray's calls ran: a suite's executable lines of a file it ran are
// `cargo llvm-cov --lcov`'s DA lines minus the test code, no line of a
// #[derive] type among them; the suite that never runs shapes reports the
// same lines of it (the binaries shapes left), none run; a suite whose
// report does not map it holds our parser's lines (no test code either),
// and its union with shapes' is shapes' numbers.
func TestRustExecutableLinesAreLlvmCovsOwnWhicheverSuiteReportsTheFile(t *testing.T) {
	requireTools(t, "cargo", "cargo-nextest", "cargo-llvm-cov")
	root := discover.Resolve(t.TempDir())
	copyProject(t, fixturePath(t, "rust-exec-lines"), root)
	level := runner.Level{Coverage: true}
	shapes := runRustWrappedAt(t, root, "shapes", []string{"cargo", "nextest", "run", "-p", "shapes"}, level, runner.Selection{})
	if shapes.failed {
		t.Fatalf("shapes:\n%s", shapes.out)
	}
	files, ran, err := footprint.RustCoverage(root, shapes.inv.Dir, shapes.wrap.Report)
	if err != nil {
		t.Fatal(err)
	}
	da := shapes.lcovOf(t)
	rows := map[string]store.FileCoverage{}
	for _, rel := range []string{"shapes/src/lib.rs", "shapes/src/extract.rs"} {
		wantExec, wantHit := withoutTests(t, root, rel, da[rel])
		f, c := files[rel], ran[rel]
		if f == nil || c == nil {
			t.Fatalf("%s: no coverage in %v", rel, files)
		}
		if !reflect.DeepEqual(f.Lines, wantExec) || !reflect.DeepEqual(c.Lines, wantHit) {
			t.Errorf("%s\n exec %v\n want %v\n hit  %v\n want %v", rel, f.Lines, wantExec, c.Lines, wantHit)
		}
		rows[rel] = store.FileCoverage{Exec: bitsOf(f.Lines), Hit: bitsOf(c.Lines)}
	}
	for _, l := range files["shapes/src/lib.rs"].Lines {
		if l >= 5 && l <= 19 {
			t.Errorf("lib.rs line %d, of a #[derive] type, is executable", l)
		}
	}
	// smoke: the test module ran (its lines have counts in llvm-cov's own LCOV), and is not ours
	if da["shapes/src/lib.rs"][86] == 0 || len(files["shapes/src/extract.rs"].Lines) != 14 {
		t.Errorf("lib.rs DA 86 = %d; extract.rs %d lines", da["shapes/src/lib.rs"][86], len(files["shapes/src/extract.rs"].Lines))
	}

	other := runRustWrappedAt(t, root, "other", []string{"cargo", "nextest", "run", "-p", "other"}, level, runner.Selection{})
	if other.failed {
		t.Fatalf("other:\n%s", other.out)
	}
	if raw, _ := os.ReadFile(other.wrap.Report); !strings.Contains(string(raw), "shapes/src/lib.rs") {
		t.Error("smoke: other's llvm-cov report maps shapes too, through the binaries the shapes suite left (pdfxray's case)")
	}
	ofiles, oran, err := footprint.RustCoverage(root, other.inv.Dir, other.wrap.Report)
	if err != nil {
		t.Fatal(err)
	}
	for rel, tool := range rows {
		f := ofiles[rel]
		if f == nil || !reflect.DeepEqual(f.Lines, tool.Exec.Ints()) || oran[rel] != nil {
			t.Errorf("%s in other: %v, ran %v; want shapes' lines %v, none run", rel, f, oran[rel], tool.Exec.Ints())
		}
	}
	// a suite whose report does not map the file at all: our parser's lines,
	// no test code, never OR'ed with the tool's
	cov := coverageOf("cargo llvm-cov", footprint.GranRegion, map[string]*footprint.File{}, nil)
	FillUnloaded(root, cov, SourceFilesOf(root, "rust", nil))
	for rel, tool := range rows {
		parsed := cov.Files[rel]
		if parsed == nil || !parsed.Parsed {
			t.Fatalf("%s: not filled by the parser: %+v", rel, parsed)
		}
		text, _ := source.Read(filepath.Join(root, filepath.FromSlash(rel)))
		for _, l := range parsed.Lines {
			if testcode.In(testcode.RustTestCode(text), l) {
				t.Errorf("%s: the parser counts line %d of the test code", rel, l)
			}
		}
		union := store.ExecOf([]store.FileCoverage{{Exec: bitsOf(parsed.Lines), Parsed: true}, tool})
		if !reflect.DeepEqual(union.Ints(), tool.Exec.Ints()) {
			t.Errorf("%s: the union's lines %v, shapes' %v", rel, union.Ints(), tool.Exec.Ints())
		}
	}
}
