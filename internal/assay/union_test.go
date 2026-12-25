package assay

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/stats"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// monoCore is fixtures/monorepo-python's core package: clamp (lines 1-6),
// round2 (9-10), to_cents (13-14), percent_of (17-18).
const monoCore = `def clamp(n, lo, hi):
    if n < lo:
        return lo
    if n > hi:
        return hi
    return n


def round2(n):
    return round(n * 100) / 100


def to_cents(n):
    return round(n * 100)


def percent_of(part, total):
    return 0 if total == 0 else part / total * 100
`

// suiteCov is one suite's coverage run: its project, name, kind and, per
// file, the executable and hit lines (status error when note is set); the
// rows of parsed are our parser's (a file the tool never loaded).
type suiteCov struct {
	project, name, kind string
	files               map[string][2][]int
	note                string
	parsed              []string
}

// storeSuites writes one complete snapshot of root's tree with a coverage
// run per suite (language python) and an empty results run of the first.
func storeSuites(t *testing.T, root string, suites ...suiteCov) {
	t.Helper()
	ctx := context.Background()
	tree, err := measure.ReadTree(root)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(ctx, root, store.Options{Tool: "vtest"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	err = s.Update(ctx, func(tx *store.Tx) error {
		snap, err := tx.Snapshot(tree.Commit, tree.Hash, tree.Dirty)
		if err != nil {
			return err
		}
		for i, sc := range suites {
			mod, err := tx.Module(sc.project, "python", "pytest")
			if err != nil {
				return err
			}
			u, err := tx.Suite(mod.ID, sc.name, "pytest", sc.kind)
			if err != nil {
				return err
			}
			opts := `{"suite":"` + sc.name + `"}`
			if i == 0 {
				rw, err := tx.NewRun(snap.ID, store.RunKey{Module: mod.ID, Suite: u.ID, Layer: store.Results, InputHash: "h", Producer: 1, Options: opts})
				if err != nil {
					return err
				}
				if err := rw.Finish(store.RunOK, "", 1); err != nil {
					return err
				}
			}
			rw, err := tx.NewRun(snap.ID, store.RunKey{Module: mod.ID, Suite: u.ID, Layer: store.Coverage, InputHash: "h", Producer: 1, Options: opts})
			if err != nil {
				return err
			}
			if sc.note != "" {
				if err := rw.Finish(store.RunError, sc.note, 0); err != nil {
					return err
				}
				continue
			}
			var rows []store.FileCoverage
			for path, lines := range sc.files {
				fv, err := tx.FileVersion(path, tree.Blobs[path], 20)
				if err != nil {
					return err
				}
				rows = append(rows, store.FileCoverage{FileVersion: fv, Granularity: "line", Exec: store.BitsOf(lines[0]...), Hit: store.BitsOf(lines[1]...),
					Parsed: slices.Contains(sc.parsed, path)})
			}
			if err := rw.Coverage(rows); err != nil {
				return err
			}
			if err := rw.Finish(store.RunOK, "", 1); err != nil {
				return err
			}
		}
		return tx.CompleteSnapshot(snap.ID)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// crapCoverage is each function's coverage percent ("name: pct", "name: -"
// when not judged), read from the findings (every function is one at
// threshold 0.5).
func crapCoverage(t *testing.T, res *Result) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, f := range res.Findings {
		if f.Kind != findings.Crap {
			continue
		}
		var d CrapDetail
		if err := json.Unmarshal(f.Detail, &d); err != nil {
			t.Fatal(err)
		}
		v := "-"
		if d.Coverage != nil {
			v = strconv.FormatFloat(*d.Coverage, 'f', -1, 64)
		}
		out[f.File+"#"+d.Name] = v
	}
	return out
}

func monoRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	testutil.WriteFile(t, filepath.Join(root, "core", "src", "mcore", "__init__.py"), monoCore)
	testutil.WriteFile(t, filepath.Join(root, "core", "src", "mcore", "extra.py"), "def unloaded(x):\n    return x + 1\n")
	testutil.WriteFile(t, filepath.Join(root, "scripts", "tool.py"), "def tool(x):\n    return x\n")
	return root
}

const coreFile = "core/src/mcore/__init__.py"

// coreExec is the executable lines of monoCore as coverage.py reports them.
var coreExec = []int{1, 2, 3, 4, 5, 6, 9, 10, 13, 14, 17, 18}

// design-monorepo §8.2: CRAP reads the union over the snapshot's suites
// that are not e2e. core's own suite runs clamp's low arm, round2 and
// nothing of to_cents; api's suite runs clamp's high arm and to_cents; an
// e2e suite runs percent_of, which still scores 0 %. A file of core no
// suite names is 0 % (core has a coverage suite); a file of no project's
// suite is not judged.
func TestCrapUsesTheUnionOfCoverageSuites(t *testing.T) {
	root := monoRoot(t)
	storeSuites(t, root,
		suiteCov{project: "core", name: "unit", files: map[string][2][]int{coreFile: {coreExec, {1, 2, 3, 4, 6, 9, 10, 13, 17}}}},
		suiteCov{project: "api", name: "unit", files: map[string][2][]int{coreFile: {coreExec, {1, 2, 4, 5, 6, 9, 10, 13, 14, 17}}}},
		suiteCov{project: "api", name: "e2e", kind: store.KindE2E, files: map[string][2][]int{coreFile: {coreExec, {1, 2, 4, 6, 9, 10, 13, 14, 17, 18}}}},
	)
	cfg := config.Default()
	cfg.Thresholds.Crap = 0.5
	res := run(t, root, Options{Config: cfg, Only: []string{SectionCrap}})
	got := crapCoverage(t, res)
	want := map[string]string{
		coreFile + "#clamp":                "100", // both arms: the low one by core, the high one by api
		coreFile + "#round2":               "100",
		coreFile + "#to_cents":             "100", // covered only by the dependent
		coreFile + "#percent_of":           "50",  // its def line ran at import; its body only in e2e, which never lowers CRAP
		"core/src/mcore/extra.py#unloaded": "0",
		"scripts/tool.py#tool":             "-",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("coverage per function:\n got %v\nwant %v", got, want)
	}
	if !reflect.DeepEqual([][]string{res.Crap.Suites, res.Crap.E2E}, [][]string{{"api unit", "core unit"}, {"api e2e"}}) {
		t.Errorf("suites %v, e2e %v", res.Crap.Suites, res.Crap.E2E)
	}
	if res.Crap.WithCoverage != 5 || res.Crap.Functions != 6 {
		t.Errorf("summary %+v", res.Crap)
	}
	if len(res.NotJudged) != 1 || !strings.Contains(res.NotJudged[0].Reason, "not measured (no suite covers it): scripts/tool.py;") {
		t.Errorf("not judged %+v", res.NotJudged)
	}
	// smoke: the text names the suites of the union and the e2e one apart
	var out bytes.Buffer
	res.WriteText(&out, 0, false)
	if !strings.Contains(out.String(), "coverage: api unit, core unit (e2e reported apart: api e2e)") {
		t.Errorf("text:\n%s", out.String())
	}
}

// Before the union, the deepest coverage module holding a file judged it
// alone: core's suite alone leaves to_cents at 0 %. A union of one suite is
// that suite.
func TestCrapOfOneSuiteIsThatSuitesCoverage(t *testing.T) {
	root := monoRoot(t)
	storeSuites(t, root, suiteCov{project: "core", name: "unit", files: map[string][2][]int{coreFile: {coreExec, {1, 2, 3, 4, 6, 9, 10, 13, 17}}}})
	cfg := config.Default()
	cfg.Thresholds.Crap = 0.5
	got := crapCoverage(t, run(t, root, Options{Config: cfg, Only: []string{SectionCrap}}))
	if got[coreFile+"#to_cents"] != "50" || got[coreFile+"#clamp"] != "83.3333" {
		t.Errorf("one suite: %v", got)
	}
}

// A suite whose tool never loaded core's file holds our parser's lines of
// it, here more than the tool's (the def lines): the union reads core's
// tool lines alone, so CRAP is core's suite's, as with core's suite alone.
// OR'ed, clamp would read 4 of 6 lines and round2 1 of 2.
func TestCrapReadsTheToolsExecutableLinesNeverTheParsers(t *testing.T) {
	root := monoRoot(t)
	toolExec := []int{2, 3, 4, 5, 6, 10, 14, 18}
	hit := []int{2, 3, 4, 6, 10}
	cfg := config.Default()
	cfg.Thresholds.Crap = 0.5
	storeSuites(t, root, suiteCov{project: "core", name: "unit", files: map[string][2][]int{coreFile: {toolExec, hit}}})
	alone := crapCoverage(t, run(t, root, Options{Config: cfg, Only: []string{SectionCrap}}))
	root = monoRoot(t)
	storeSuites(t, root,
		suiteCov{project: "core", name: "unit", files: map[string][2][]int{coreFile: {toolExec, hit}}},
		suiteCov{project: "api", name: "unit", files: map[string][2][]int{coreFile: {coreExec, nil}}, parsed: []string{coreFile}},
	)
	got := crapCoverage(t, run(t, root, Options{Config: cfg, Only: []string{SectionCrap}}))
	want := map[string]string{coreFile + "#clamp": "80", coreFile + "#round2": "100", coreFile + "#to_cents": "0",
		coreFile + "#percent_of": "0", "core/src/mcore/extra.py#unloaded": "0", "scripts/tool.py#tool": "-"}
	if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(alone, want) {
		t.Fatalf("coverage per function:\n got %v\nalone %v\nwant %v", got, alone, want)
	}
}

func TestUnionOfReadsTheParsersLinesOnlyWithoutATool(t *testing.T) {
	tool := store.FileCoverage{FileVersion: 7, Granularity: "region", Exec: store.BitsOf(2, 3), Hit: store.BitsOf(2), Units: store.BitsOf(0), Taken: store.BitsOf(0)}
	parsed := store.FileCoverage{FileVersion: 7, Granularity: "line", Exec: store.BitsOf(1, 2, 3, 4), Parsed: true}
	u := UnionOf([]store.FileCoverage{parsed, tool})
	got := []any{u.Granularity, u.Exec.Ints(), u.Hit.Ints(), u.Units.Ints(), u.Parsed}
	if want := []any{"region", []int{2, 3}, []int{2}, []int{0}, false}; !reflect.DeepEqual(got, want) {
		t.Errorf("a tool and a parser row: %v, want %v", got, want)
	}
	only := UnionOf([]store.FileCoverage{parsed, {FileVersion: 7, Granularity: "line", Exec: store.BitsOf(9), Parsed: true}})
	if got := []any{only.Exec.Ints(), only.Parsed}; !reflect.DeepEqual(got, []any{[]int{1, 2, 3, 4, 9}, true}) {
		t.Errorf("parser rows only: %v", got)
	}
}

// A file whose own project's coverage run is an error, named by no other
// suite, says why.
func TestAFileOfAProjectWhoseCoverageFailedSaysWhy(t *testing.T) {
	root := monoRoot(t)
	storeSuites(t, root,
		suiteCov{project: "api", name: "unit", files: map[string][2][]int{}},
		suiteCov{project: "core", name: "unit", note: "coverage.py is not installed"})
	cfg := config.Default()
	cfg.Thresholds.Crap = 0.5
	res := run(t, root, Options{Config: cfg, Only: []string{SectionCrap}})
	if len(res.NotJudged) != 1 || !strings.Contains(res.NotJudged[0].Reason, "python core: coverage.py is not installed") {
		t.Errorf("not judged %+v", res.NotJudged)
	}
}

func TestUnionOfOrsLinesAndUnits(t *testing.T) {
	u := UnionOf([]store.FileCoverage{
		{FileVersion: 7, Granularity: "line", Exec: store.BitsOf(1, 2, 3), Hit: store.BitsOf(1)},
		{FileVersion: 7, Granularity: "branch", Exec: store.BitsOf(1, 2, 3), Hit: store.BitsOf(3), Units: store.BitsOf(0, 1, 2), Taken: store.BitsOf(2)},
		{FileVersion: 7, Granularity: "branch", Exec: store.BitsOf(4), Hit: store.BitsOf(4), Units: store.BitsOf(0, 1, 2), Taken: store.BitsOf(0)},
	})
	got := []any{u.FileVersion, u.Granularity, u.Exec.Ints(), u.Hit.Ints(), u.Units.Ints(), u.Taken.Ints()}
	want := []any{int64(7), "branch", []int{1, 2, 3, 4}, []int{1, 3, 4}, []int{0, 1, 2}, []int{0, 2}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("union %v, want %v", got, want)
	}
	if stats.ProjectOf("apps/web/src/a.js", []string{".", "apps", "apps/web"}) != "apps/web" || stats.ProjectOf("lib/a.py", []string{"apps/web"}) != "." {
		t.Error("ProjectOf: the deepest project dir holding the file, else .")
	}
}
