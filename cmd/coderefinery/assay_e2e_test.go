package main

// End to end: `coderefinery assay` on scratch copies of the fixtures, after
// `measure` (or without it), reading its JSON document and the store.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/assay"
	"github.com/coderefinery-dev/coderefinery/internal/coverage"
	"github.com/coderefinery-dev/coderefinery/internal/crap"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

type assayed struct {
	code           int
	stdout, stderr string
	doc            struct {
		Schema   int    `json:"schema"`
		Command  string `json:"command"`
		Snapshot struct {
			ID int64 `json:"id"`
		} `json:"snapshot"`
		Sections  map[string]json.RawMessage `json:"sections"`
		Findings  []findings.Finding         `json:"findings"`
		NotJudged []report.NotJudged         `json:"not_judged"`
	}
}

func assayRun(t *testing.T, root string, args ...string) assayed {
	t.Helper()
	code, stdout, stderr := runCapture(append([]string{"assay", "--root", root}, args...), "v0.0.0-test")
	a := assayed{code: code, stdout: stdout, stderr: stderr}
	if strings.HasPrefix(stdout, "{") {
		if err := json.Unmarshal([]byte(stdout), &a.doc); err != nil {
			t.Fatalf("stdout is not the JSON document: %v\n%s", err, stdout)
		}
	}
	return a
}

func (a assayed) keys(kind findings.Kind) []string {
	var out []string
	for _, f := range a.doc.Findings {
		if f.Kind == kind {
			out = append(out, string(f.Key))
		}
	}
	return out
}

// crapRow is crapper's row as the value oracle compares it.
type crapRow struct {
	NS       string   `json:"ns"`
	Name     string   `json:"name"`
	CC       int      `json:"cc"`
	Coverage *float64 `json:"coverage"`
	Crap     *float64 `json:"crap"`
}

func (r crapRow) String() string {
	opt := func(v *float64) string {
		if v == nil {
			return "nil"
		}
		return fmt.Sprintf("%.4f", *v)
	}
	return fmt.Sprintf("%s %s cc=%d cov=%s crap=%s", r.NS, r.Name, r.CC, opt(r.Coverage), opt(r.Crap))
}

func (a assayed) crapRows(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, f := range a.doc.Findings {
		if f.Kind != findings.Crap {
			continue
		}
		var r crapRow
		if err := json.Unmarshal(f.Detail, &r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r.String())
	}
	sort.Strings(out)
	return out
}

// goldenCrap is the oracle's recorded upstream rows of a fixture variant.
func goldenCrap(t *testing.T, fixture, variant string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "harness", "values", "crap", fixture, variant+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ Crap []crapRow }
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range doc.Crap {
		out = append(out, r.String())
	}
	sort.Strings(out)
	return out
}

func measureOK(t *testing.T, root string, args ...string) {
	t.Helper()
	m := measureRun(t, root, args...)
	if m.code != 0 {
		for _, mod := range m.doc.Sections.Modules {
			if mod.Action == "cannot measure" {
				t.Skipf("cannot measure %s: %s", mod.Dir, mod.Note)
			}
		}
		t.Fatalf("measure exit %d\n%s", m.code, m.stderr)
	}
}

// oracle is the value oracle's assay invocation: every function a finding.
var oracle = []string{"--json", "--only", "crap", "--report-only", "--set", "react.split=false", "--set", "thresholds.crap=1"}

func TestAssayReproducesUpstreamCrapFromTheStoredCoverage(t *testing.T) {
	for _, fixture := range []string{"go", "python"} {
		t.Run(fixture, func(t *testing.T) {
			root := copyFixture(t, fixture)
			measureOK(t, root)
			a := assayRun(t, root, oracle...)
			if a.code != 0 {
				t.Fatalf("exit %d\n%s", a.code, a.stderr)
			}
			if got, want := a.crapRows(t), goldenCrap(t, fixture, "coverage"); !reflect.DeepEqual(got, want) {
				t.Fatalf("crap rows:\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
			}
			if len(a.doc.NotJudged) != 0 {
				t.Fatalf("not judged: %+v", a.doc.NotJudged)
			}
			// the same findings are in the store, on the measured snapshot
			s := openStore(t, root)
			stored, err := s.Findings(context.Background(), a.doc.Snapshot.ID)
			if err != nil || len(stored) != len(a.doc.Findings) {
				t.Fatalf("stored %d findings (%v), printed %d", len(stored), err, len(a.doc.Findings))
			}
			snaps, _ := s.Snapshots(context.Background())
			if len(snaps) != 1 || !snaps[0].Complete || snaps[0].ID != a.doc.Snapshot.ID {
				t.Fatalf("assay did not write onto the measured snapshot: %+v", snaps)
			}
		})
	}
}

func TestAssayWithoutCoverageScoresComplexityOnlyAndSaysWhatIsNotJudged(t *testing.T) {
	root := copyFixture(t, "go")
	a := assayRun(t, root, "--json", "--only", "crap", "--set", "thresholds.crap=6", "--set", "react.split=false")
	want := []string{
		"example.com/ubfix Grade cc=7 cov=nil crap=nil",
		"example.com/ubfix/geometry Collect cc=6 cov=nil crap=nil",
	}
	if got := a.crapRows(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("CC-floor rows = %v, want %v", got, want)
	}
	if a.code != report.ExitGate {
		t.Fatalf("exit %d, want 3 (a CC-floor offender gates)", a.code)
	}
	if got := a.doc.Findings[0]; got.Value != 7 || got.Threshold != 6 || got.Key != "crap:calc.go#example.com/ubfix/Grade" {
		t.Fatalf("worst finding = %+v", got)
	}
	nj := a.doc.NotJudged
	if len(nj) != 1 || nj[0].Section != "crap" || nj[0].Reason != "missing results+coverage: run coderefinery measure --project DIR --suite NAME -- <command>" ||
		fmt.Sprint(nj[0].Missing) != "[results coverage]" {
		t.Fatalf("not judged = %+v", nj)
	}

	// named with --only and nothing over: exit 4; the text says why
	text := assayRun(t, root, "--only", "crap")
	if text.code != report.ExitNotJudged || !strings.Contains(text.stdout, "CRAP: 0 of 9 functions at CC (no coverage) ≥ 10.0\n"+
		"  not judged: missing results+coverage: run coderefinery measure --project DIR --suite NAME -- <command>\n") {
		t.Fatalf("exit %d\n%s", text.code, text.stdout)
	}
	if r := assayRun(t, root, "--only", "crap", "--report-only"); r.code != 0 {
		t.Fatalf("--report-only exit %d", r.code)
	}
	// plain assay: the dup pair gates; gates.require only matters with nothing over
	if r := assayRun(t, root); r.code != report.ExitGate || !strings.Contains(r.stdout, "Duplicates: 1 pairs at score ≥ 0.80") {
		t.Fatalf("plain: exit %d\n%s", r.code, r.stdout)
	}
	if r := assayRun(t, root, "--only", "jsx", "--set", `gates.require=["coverage"]`); r.code != 0 {
		t.Fatalf("jsx needs no coverage: exit %d\n%s", r.code, r.stdout)
	}
}

func TestAssayFindingKeysAreStableAcrossRunsAndEdits(t *testing.T) {
	root := copyFixture(t, "go")
	measureOK(t, root)
	first := assayRun(t, root, "--json", "--set", "thresholds.crap=6")
	wantCrap := []string{"crap:calc.go#example.com/ubfix/SumWeights", "crap:calc.go#example.com/ubfix/clampIndex",
		"crap:calc.go#example.com/ubfix/Grade", "crap:geometry/shapes.go#example.com/ubfix/geometry/Collect",
		"crap:geometry/shapes.go#example.com/ubfix/geometry.Rect/Scale", "crap:geometry/shapes.go#example.com/ubfix/geometry.Rect/square"}
	if got := first.keys(findings.Crap); !reflect.DeepEqual(got, wantCrap) {
		t.Fatalf("crap keys = %v", got)
	}
	wantDup := []string{"dup:calc.go#example.com/ubfix/SumPositive|calc.go#example.com/ubfix/SumWeights"}
	if got := first.keys(findings.Dup); !reflect.DeepEqual(got, wantDup) {
		t.Fatalf("dup keys = %v", got)
	}
	var d assay.PairDetail
	if err := json.Unmarshal(first.doc.Findings[len(first.doc.Findings)-1].Detail, &d); err != nil ||
		d.A != (assay.SideDetail{File: "calc.go", StartLine: 52, EndLine: 62, Ref: "calc.go#example.com/ubfix/SumPositive", Nodes: d.A.Nodes}) ||
		d.B.StartLine != 65 || d.B.EndLine != 75 || d.Language != "go" {
		t.Fatalf("dup detail = %+v (%v)", d, err)
	}
	again := assayRun(t, root, "--json", "--set", "thresholds.crap=6")
	if !reflect.DeepEqual(again.doc.Findings, first.doc.Findings) {
		t.Fatalf("a re-run changed the findings:\n%+v\n%+v", again.doc.Findings, first.doc.Findings)
	}
	// lines move: the keys stay, the coverage of the edited file goes stale
	calc := filepath.Join(root, "calc.go")
	src, _ := os.ReadFile(calc)
	testutil.WriteFile(t, calc, strings.Replace(string(src), "package ubfix\n", "package ubfix\n\n// moved\n\n", 1))
	edited := assayRun(t, root, "--json", "--set", "thresholds.crap=6")
	// calc.go scores CC only now: SumWeights and clampIndex (CC 3) drop out, Grade stays at CC 7
	if got := edited.keys(findings.Crap); !reflect.DeepEqual(got, []string{"crap:geometry/shapes.go#example.com/ubfix/geometry/Collect",
		"crap:calc.go#example.com/ubfix/Grade", "crap:geometry/shapes.go#example.com/ubfix/geometry.Rect/Scale",
		"crap:geometry/shapes.go#example.com/ubfix/geometry.Rect/square"}) {
		t.Fatalf("after the edit: %v", got)
	}
	if got := edited.keys(findings.Dup); !reflect.DeepEqual(got, wantDup) {
		t.Fatalf("dup key after the edit = %v", got)
	}
	if nj := edited.doc.NotJudged; len(nj) != 1 || nj[0].Reason != "stale coverage (1 file changed since measure): run coderefinery measure --project . --suite test -- <command>" || !nj[0].Stale {
		t.Fatalf("not judged = %+v", nj)
	}
	rows := strings.Join(edited.crapRows(t), "\n")
	if !strings.Contains(rows, "example.com/ubfix Grade cc=7 cov=nil crap=nil") ||
		!strings.Contains(rows, "example.com/ubfix/geometry Collect cc=6 cov=66.6667 crap=7.3333") {
		t.Fatalf("rows after the edit:\n%s", rows)
	}
}

func TestAssayChangedAndBaseListOnlyFindingsInChangedFiles(t *testing.T) {
	root := copyFixture(t, "go")
	gitRoot(t, root)
	base := strings.TrimSpace(testutil.Git(t, root, "rev-parse", "HEAD"))
	shapes := filepath.Join(root, "geometry", "shapes.go")
	src, _ := os.ReadFile(shapes)
	testutil.WriteFile(t, shapes, string(src)+"\n// touched\n")
	args := []string{"--json", "--set", "thresholds.crap=2", "--set", "react.split=false"}
	all := assayRun(t, root, args...)
	changed := assayRun(t, root, append(args, "--changed")...)
	for _, f := range changed.doc.Findings {
		if f.File != "geometry/shapes.go" {
			t.Fatalf("--changed listed %s", f.Key)
		}
	}
	if len(changed.doc.Findings) != 4 || len(all.doc.Findings) <= len(changed.doc.Findings) {
		t.Fatalf("--changed: %v of %v", changed.keys(findings.Crap), all.keys(findings.Crap))
	}
	if string(changed.doc.Sections["scope"]) != `"changed files"` {
		t.Fatalf("scope = %s", changed.doc.Sections["scope"])
	}
	// the whole tree's findings are still stored (the math used it)
	s := openStore(t, root)
	stored, _ := s.Findings(context.Background(), changed.doc.Snapshot.ID)
	if len(stored) != len(all.doc.Findings) {
		t.Fatalf("stored %d, want %d", len(stored), len(all.doc.Findings))
	}
	testutil.Git(t, root, "commit", "-qam", "touch shapes")
	since := assayRun(t, root, append(args, "--base", base)...)
	if !reflect.DeepEqual(since.keys(findings.Crap), changed.keys(findings.Crap)) || string(since.doc.Sections["scope"]) != `"changed since `+base+`"` {
		t.Fatalf("--base: %v scope %s", since.keys(findings.Crap), since.doc.Sections["scope"])
	}
	if r := assayRun(t, root, "--changed"); r.code != 0 || !strings.Contains(r.stdout, "changed files only") {
		t.Fatalf("--changed text: exit %d\n%s", r.code, r.stdout) // the dup pair is in calc.go, unchanged
	}
	if r := assayRun(t, root, "--changed", "--base", base); r.code != 1 || !strings.Contains(r.stderr, "--changed and --base exclude each other") {
		t.Fatalf("both: exit %d %s", r.code, r.stderr)
	}
}

func TestAssayReactSplitsComponentsAndJudgesUnitMetrics(t *testing.T) {
	root := copyFixture(t, "react")
	a := assayRun(t, root, "--json")
	if got, want := a.keys(findings.Crap), []string{"crap:src/Cart.tsx#Cart/Cart#useEffect#1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("split crap keys = %v", got)
	}
	var d assay.CrapDetail
	_ = json.Unmarshal(a.doc.Findings[0].Detail, &d)
	if d != (assay.CrapDetail{NS: "Cart", Name: "Cart#useEffect#1", CC: 10, Language: "typescript", StartLine: 22, EndLine: 40, Kind: "callback"}) {
		t.Fatalf("callback detail = %+v", d)
	}
	wantReact := map[string]float64{
		"react:src/SettingsPanel.tsx#SettingsPanel#props": 9, "react:src/Toolbar.tsx#Toolbar#props": 8,
		"react:src/Dashboard.tsx#Dashboard#pass-through": 5, "react:src/SettingsPanel.tsx#SettingsPanel#bool-props": 5,
		"react:src/Dashboard.tsx#Layout#pass-through": 4, "react:src/Cart.tsx#Cart#setter-effects": 1,
		"react:src/TodoList.tsx#TodoList#nested": 1,
	}
	gotReact := map[string]float64{}
	for _, f := range a.doc.Findings {
		if f.Kind == findings.React {
			gotReact[string(f.Key)] = f.Value
		}
	}
	if !reflect.DeepEqual(gotReact, wantReact) {
		t.Fatalf("react findings = %v", gotReact)
	}
	var sum assay.ReactSummary
	if err := json.Unmarshal(a.doc.Sections["react"], &sum); err != nil || len(sum.Units) != 15 || sum.Violations != 7 || sum.Profiled {
		t.Fatalf("react section = %+v (%v)", sum, err)
	}
	if a.code != report.ExitGate {
		t.Fatalf("exit %d", a.code)
	}
	// the text names the open props unit (--json: open_props), its counts lower bounds
	if text := assayRun(t, root, "--only", "react"); !strings.Contains(text.stdout,
		"\n  + open props (counts are lower bounds) in 1 unit: ToolbarGroup (src/Toolbar.tsx:25)\n") {
		t.Errorf("react text:\n%s", text.stdout)
	}
	// react.split=false: one crapper row per function, Cart whole at CC 14
	whole := assayRun(t, root, "--json", "--only", "crap", "--set", "react.split=false")
	if got := whole.keys(findings.Crap); !reflect.DeepEqual(got, []string{"crap:src/Cart.tsx#Cart/Cart"}) || whole.doc.Findings[0].Value != 14 {
		t.Fatalf("unsplit = %v", whole.doc.Findings)
	}
	// a limit set to null switches the metric off
	off := assayRun(t, root, "--json", "--only", "react", "--set", "react.props=null", "--set", "react.pass-through=null")
	if got := len(off.keys(findings.React)); got != 3 {
		t.Fatalf("with props and pass-through off: %v", off.keys(findings.React))
	}
}

func TestAssayFindsDuplicateJSXByUnitAndTagPath(t *testing.T) {
	root := copyFixture(t, "react-jsx")
	a := assayRun(t, root, "--json", "--only", "jsx")
	want := map[string]float64{
		"jsx:src/NavMenu.jsx#NavMenu>nav>ul>li|src/NavMenu.jsx#QuickLinks>aside>li":           1,
		"jsx:src/ProfileCard.tsx#ProfileCard>section|src/TeamCard.tsx#TeamCard>section":       1,
		"jsx:src/Settings.tsx#Settings>form>label|src/Settings.tsx#Settings>form>label#2":     1,
		"jsx:src/ArticleCard.tsx#ArticleCard>section|src/ProfileCard.tsx#ProfileCard>section": 0.8409,
		"jsx:src/ArticleCard.tsx#ArticleCard>section|src/TeamCard.tsx#TeamCard>section":       0.8409,
	}
	got := map[string]float64{}
	for _, f := range a.doc.Findings {
		got[string(f.Key)] = float64(int(f.Value*10000+0.5)) / 10000
	}
	if !reflect.DeepEqual(got, want) || a.code != report.ExitGate {
		t.Fatalf("jsx findings = %v (exit %d)", got, a.code)
	}
	text := assayRun(t, root, "--only", "jsx")
	if !strings.Contains(text.stdout, "Duplicate JSX: 5 subtree pairs at score ≥ 0.80") ||
		!strings.Contains(text.stdout, "src/ProfileCard.tsx:6-17 <section> 7 elements") {
		t.Fatalf("text:\n%s", text.stdout)
	}
}

// TestAssayCrapEqualsCrapperOnTheRunnersOwnReport keeps the CRAP formula
// proven where the oracle cannot (docs: oracle deviations, "coverage
// collection differs by design"): measure's JS/TS coverage is not the
// instrumentation upstream runs, but on the same run's own LCOV (kept with
// --keep-raw) crapper's Bundle and crap.AnalyzeFiles must give exactly the
// rows assay computes from the stored layer.
func TestAssayCrapEqualsCrapperOnTheRunnersOwnReport(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the fixtures' suites")
	}
	for _, fixture := range []string{"typescript", "react", "javascript", "js-jest-tests"} {
		t.Run(fixture, func(t *testing.T) {
			if _, err := os.Stat(filepath.Join("..", "..", "fixtures", fixture, "node_modules")); err != nil {
				t.Skip("fixtures/" + fixture + "/node_modules missing: run fixtures/setup-tests.sh")
			}
			pinAsdfNode(t)
			root := copyFixture(t, fixture, "node_modules")
			measureOK(t, root, "--keep-raw")
			a := assayRun(t, root, oracle...)
			if a.code != 0 {
				t.Fatalf("exit %d\n%s", a.code, a.stderr)
			}
			var lcov []string
			_ = filepath.WalkDir(filepath.Join(root, ".coderefinery", "work", "raw"), func(p string, d os.DirEntry, err error) error {
				if err == nil && d.Name() == "lcov.info" {
					lcov = append(lcov, p)
				}
				return nil
			})
			if len(lcov) != 1 {
				t.Fatalf("raw lcov reports: %v", lcov)
			}
			raw, err := os.ReadFile(lcov[0])
			if err != nil {
				t.Fatal(err)
			}
			b := coverage.NewBundle()
			parsed := coverage.ParseLcov(string(raw))
			for _, k := range parsed.Keys {
				b.Lcov.Set(k, parsed.Records[k])
			}
			files, err := crap.SelectFiles(crap.Options{ProjectRoot: root})
			if err != nil {
				t.Fatal(err)
			}
			entries, err := crap.AnalyzeFiles(files, root, b)
			if err != nil {
				t.Fatal(err)
			}
			var want []string
			for _, e := range entries {
				want = append(want, crapRow{NS: e.Namespace, Name: e.Name, CC: e.Complexity, Coverage: e.Coverage, Crap: e.Crap}.String())
			}
			sort.Strings(want)
			if got := a.crapRows(t); !reflect.DeepEqual(got, want) || len(want) == 0 {
				t.Fatalf("assay vs crapper on %s:\n got %s\nwant %s", lcov[0], strings.Join(got, "\n     "), strings.Join(want, "\n     "))
			}
		})
	}
}

// 2026-11-09 re-benchmark, bug 8 (commons-cli): `measure CommandLine.java`
// ran the whole Maven module but stored JaCoCo coverage of the selected
// file alone ("33 source files of the JaCoCo report are not among the
// module's sources"), under the run key a full measure reuses; assay then
// scored every other file 0% (HelpFormatter.appendOptions CRAP 420, not
// 20.0). A file-scoped measure stores the module's whole coverage: assay
// scores every file as after a full measure.
func TestAFileScopedMeasureKeepsTheCoverageOfTheModulesOtherFiles(t *testing.T) {
	if !mavenAvailable(t) {
		t.Skip("needs mvn and a JDK on PATH (with asdf: ASDF_JAVA_VERSION)")
	}
	root := copyFixture(t, "java-footprints")
	measureOK(t, root, "src/main/java/shop/pricing/PricingService.java")
	scoped := assayRun(t, root, oracle...)
	dropStore(t, root)
	measureOK(t, root)
	full := assayRun(t, root, oracle...)
	if scoped.code != 0 || full.code != 0 || len(scoped.doc.NotJudged)+len(full.doc.NotJudged) != 0 {
		t.Fatalf("exit %d/%d, not judged %+v / %+v", scoped.code, full.code, scoped.doc.NotJudged, full.doc.NotJudged)
	}
	if got, want := scoped.crapRows(t), full.crapRows(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("crap rows after measure <file>:\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
	quote := 0
	for _, row := range full.crapRows(t) {
		if strings.HasPrefix(row, "shop.quote.QuoteService ") && !strings.Contains(row, "cov=0.0000") {
			quote++
		}
	}
	if quote == 0 {
		t.Fatalf("smoke: QuoteService has covered functions: %v", full.crapRows(t))
	}
}

// 2026-11-09 re-benchmark, bug 9 (commons-cli): after a full measure, the
// crap section was "not judged: missing coverage: run coderefinery measure --project DIR --suite NAME -- <command>"
// because of src/site/*.js, which no measure covers. Running the same
// measure again changes nothing: the reason lists the files no stored
// suite covers and the call that would measure them (design-monorepo §4.4:
// measure discovers no module).
func TestAssayListsTheFilesNoSuiteCovers(t *testing.T) {
	root := copyFixture(t, "go")
	testutil.WriteFile(t, filepath.Join(root, "site", "a.js"), "function a(x) {\n  return x ? 1 : 2;\n}\n")
	testutil.WriteFile(t, filepath.Join(root, "site", "b.js"), "function b(x) {\n  return x ? 3 : 4;\n}\n")
	measureOK(t, root)                // go test ./...: the Go module's suite
	a := assayRun(t, root, oracle...) // every function a row
	want := "missing coverage: not measured (no suite covers it): site/a.js, site/b.js; " +
		"add a measure call for it: coderefinery measure --project DIR --suite NAME -- <command>"
	if len(a.doc.NotJudged) != 1 || a.doc.NotJudged[0].Reason != want {
		t.Fatalf("not judged %+v, want %q", a.doc.NotJudged, want)
	}
	judged := 0
	for _, row := range a.crapRows(t) {
		if !strings.Contains(row, "cov=nil") {
			judged++
		}
	}
	if judged == 0 {
		t.Errorf("smoke: the Go files are judged: %v", a.crapRows(t))
	}
}
