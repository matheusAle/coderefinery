package main

// coderefinery stats (docs/design-cli.md §2.6): the numbers of the latest
// snapshot at every granularity, with --base and --changed, a missing layer
// shown as – with the call that adds it, and the same numbers as the gates
// and history give for the snapshot.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

type statsRow struct {
	Key       string             `json:"key"`
	Project   string             `json:"project"`
	Suite     string             `json:"suite"`
	File      string             `json:"file"`
	Function  string             `json:"function"`
	Line      int                `json:"line"`
	Metrics   map[string]float64 `json:"metrics"`
	NotJudged map[string]string  `json:"not_judged"`
	Base      map[string]float64 `json:"base"`
	Delta     map[string]float64 `json:"delta"`
	BaseOnly  bool               `json:"base_only"`
	Measured  *struct {
		Commit string `json:"commit"`
	} `json:"measured"`
}

type statsDoc struct {
	Command  string `json:"command"`
	Snapshot struct {
		Commit string `json:"commit"`
	} `json:"snapshot"`
	Sections struct {
		Stats struct {
			By       string   `json:"by"`
			Numbers  string   `json:"numbers"`
			Suites   []string `json:"suites"`
			Changed  bool     `json:"changed"`
			Baseline *struct {
				Ref       string `json:"ref"`
				MergeBase string `json:"merge_base"`
				Commit    string `json:"commit"`
				Text      string `json:"text"`
				Snapshot  int64  `json:"snapshot"`
			} `json:"baseline"`
			Summary statsRow   `json:"summary"`
			Rows    []statsRow `json:"rows"`
			Notes   []string   `json:"notes"`
		} `json:"stats"`
	} `json:"sections"`
	Findings  []any `json:"findings"`
	NotJudged []any `json:"not_judged"`
}

// statsJSON runs `stats --json` at root and decodes it; it fails the test
// unless stats exits 0.
func statsJSON(t *testing.T, root string, args ...string) statsDoc {
	t.Helper()
	code, stdout, stderr := cr(t, root, append([]string{"stats", "--json"}, args...)...)
	var doc statsDoc
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil || code != 0 || doc.Command != "stats" {
		t.Fatalf("stats %v: exit %d %v\n%s\n%s", args, code, err, stdout, stderr)
	}
	return doc
}

func (d statsDoc) rows() []statsRow { return d.Sections.Stats.Rows }

func (d statsDoc) keys() []string {
	var out []string
	for _, r := range d.rows() {
		out = append(out, r.Key)
	}
	return out
}

func (d statsDoc) row(t *testing.T, key string) statsRow {
	t.Helper()
	for _, r := range d.rows() {
		if r.Key == key {
			return r
		}
	}
	t.Fatalf("no row %q in %q", key, d.keys())
	return statsRow{}
}

// sum is a metric added over the rows.
func (d statsDoc) sum(key string) float64 {
	var n float64
	for _, r := range d.rows() {
		n += r.Metrics[key]
	}
	return n
}

// some is the named metrics of m (absent ones left out).
func some(m map[string]float64, keys ...string) map[string]float64 {
	out := map[string]float64{}
	for _, k := range keys {
		if v, ok := m[k]; ok {
			out[k] = v
		}
	}
	return out
}

func statsText(t *testing.T, root string, args ...string) string {
	t.Helper()
	code, stdout, stderr := cr(t, root, append([]string{"stats"}, args...)...)
	if code != 0 {
		t.Fatalf("stats %v: exit %d\n%s\n%s", args, code, stdout, stderr)
	}
	return stdout
}

const clampIndexRef = "calc.go#example.com/ubfix/clampIndex"

var goMutantsCall = []string{"--suite", "test", "--mutants", "--max-workers", "2", "--", "go", "test", "./..."}

// fixtures/go measured with mutants: before assay and refine their numbers
// are – with the command that adds them; after, every granularity counts
// the same sites, and a record line holds the numbers stats prints.
func TestStatsOnGoAtEveryGranularityAndAsHistoryRecordsThem(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test and mutants")
	}
	root := copyFixture(t, "go")
	gitRoot(t, root)
	code, _, stderr := cr(t, root, "stats")
	eqCall(t, "no store: exit 1", []any{code, strings.Contains(stderr, "no store at ") && strings.Contains(stderr, "run coderefinery measure first")},
		[]any{1, true})
	callOK(t, root, goMutantsCall...)

	// a missing layer: – and its footnote, never 0
	doc := statsJSON(t, root)
	sum := doc.Sections.Stats.Summary
	eqCall(t, "not assayed, not refined", []string{sum.NotJudged["crap_over"], sum.NotJudged["functions"], sum.NotJudged["zero_kill"]},
		[]string{"not assayed: run coderefinery assay", "not assayed: run coderefinery assay", "not refined: run coderefinery refine"})
	if _, ok := sum.Metrics["crap_over"]; ok {
		t.Fatalf("crap_over before assay: %v", sum.Metrics)
	}
	text := statsText(t, root)
	crapLine := ""
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, "  CRAP≥ ") {
			crapLine = l
		}
	}
	if !strings.Contains(crapLine, "–") || strings.HasSuffix(crapLine, " 0") || !strings.Contains(text, " not assayed: run coderefinery assay\n") {
		t.Fatalf("CRAP≥ line %q of the text:\n%s", crapLine, text)
	}

	for _, cmd := range []string{"assay", "refine"} {
		if code, _, stderr := cr(t, root, cmd, "--report-only"); code != 0 {
			t.Fatalf("%s: exit %d\n%s", cmd, code, stderr)
		}
	}
	repo := statsJSON(t, root)
	head := strings.TrimSpace(testutil.Git(t, root, "rev-parse", "HEAD"))
	eqCall(t, "one project: the repository by default", []any{repo.Sections.Stats.By, repo.keys(), repo.Snapshot.Commit},
		[]any{"repo", []string{"repo"}, head})
	r := repo.rows()[0]
	eqCall(t, "the repository's numbers", some(r.Metrics, "functions", "crap_over", "dup_pairs", "mutants", "tests"),
		map[string]float64{"functions": 9, "crap_over": 3, "dup_pairs": 1, "mutants": 49, "tests": 5})
	if r.Metrics["coverage"] <= 0 || r.Metrics["crap_max"] < 10 || r.Measured == nil || r.Measured.Commit != head {
		t.Fatalf("repo row: %+v", r)
	}
	eqCall(t, "Go coverage has no arms", r.NotJudged["arm_coverage"],
		"its coverage reports no branch arms (Go blocks, JaCoCo probes, llvm-cov regions or lines only)")
	eqCall(t, "the summary is the repository row", repo.Sections.Stats.Summary.Metrics, r.Metrics)

	project := statsJSON(t, root, "--by", "project")
	suite := statsJSON(t, root, "--by", "suite")
	eqCall(t, "project and suite rows", []any{project.keys(), suite.keys(), suite.Sections.Stats.Numbers}, []any{[]string{"."}, []string{". test"}, "suite"})
	eqCall(t, "one suite: its own numbers are the union's", suite.rows()[0].Metrics, project.rows()[0].Metrics)
	eqCall(t, "one project: its numbers are the repository's", project.rows()[0].Metrics, r.Metrics)

	files := statsJSON(t, root, "--by", "file")
	eqCall(t, "files", files.keys(), []string{"calc.go", "geometry/shapes.go"})
	fns := statsJSON(t, root, "--by", "function")
	eqCall(t, "every function and every site once", []float64{float64(len(fns.rows())), files.sum("mutants"), fns.sum("mutants"),
		files.sum("functions"), files.sum("crap_over"), fns.sum("crap_over")}, []float64{9, 49, 49, 9, 3, 3})
	clamp := fns.row(t, clampIndexRef)
	eqCall(t, "clampIndex: untested", []any{clamp.Function, clamp.File, clamp.Line, some(clamp.Metrics, "coverage", "crap_max", "crap_over",
		"mutants", "uncovered")}, []any{"clampIndex", "calc.go", 41,
		map[string]float64{"coverage": 0, "crap_max": 12, "crap_over": 1, "mutants": 6, "uncovered": 6}})
	geo := statsJSON(t, root, "--by", "file", "geometry")
	eqCall(t, "a path keeps to its files", geo.keys(), []string{"geometry/shapes.go"})
	// smoke: the function table and its sort
	text = statsText(t, root, "--by", "function", "--sort", "crap_max", "--top", "2")
	if !strings.Contains(text, "stats: 9 functions · snapshot ") || !strings.Contains(text, "  CRAP  ") ||
		!strings.Contains(text, "… 7 more (--top 0 prints all)") {
		t.Fatalf("function text:\n%s", text)
	}

	// a record line holds exactly what stats prints: the suite's row as
	// metrics, the repository's as totals
	callOK(t, root, append([]string{"--record"}, goMutantsCall...)...)
	lines := historyFile(t, root)
	eqCall(t, "one line of schema 4", []any{len(lines), lines[0].Schema}, []any{1, 4})
	eqCall(t, "metrics: the suite's row", lines[0].Metrics, suite.rows()[0].Metrics)
	eqCall(t, "totals: the repository's row", lines[0].Totals, r.Metrics)
	for _, m := range []string{"functions", "crap_max", "uncovered", "flaky", "kill_rate"} {
		code, stdout, _ := cr(t, root, "history", "--metric", m)
		if code != 0 || !strings.HasPrefix(stdout, "history: "+m+" over 1 snapshot, newest first\n") {
			t.Fatalf("history --metric %s: exit %d\n%s", m, code, stdout)
		}
	}
	code, stdout, _ := cr(t, root, "history", "--metric", "arm_coverage")
	eqCall(t, "arms are not recorded for Go", []any{code, stdout}, []any{0, "history: arm_coverage is not recorded in the 1 snapshot shown: " +
		"the coverage layer measures it where the tool reports branch arms; record a call without --no-coverage\n"})

	// older lines still read: schema 3 named the suite's seconds "seconds",
	// schema 1 had totals only and the mutation score as "score"
	old := `{"schema":1,"at":"2026-01-02T10:00:00Z","commit":"aaaa","tree":"ta","event":"measure","layers":["mutants"],"totals":{"score":20,"tests":4}}
{"schema":3,"at":"2026-01-03T10:00:00Z","commit":"bbbb","tree":"tb","event":"record","project":".","suite":"test","layers":["results"],"metrics":{"tests":4,"seconds":2.5},"totals":{"tests":4,"suite_s":2.5}}
`
	if err := os.WriteFile(filepath.Join(root, ".coderefinery", "history", "2026-01.jsonl"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, _ = cr(t, root, "history", "--metric", "mutation_score")
	if code != 0 || !strings.HasPrefix(stdout, "history: mutation_score over 2 snapshots, newest first\n") || !strings.Contains(stdout, " 20\n") {
		t.Fatalf("schema 1 beside schema 4: exit %d\n%s", code, stdout)
	}
	code, stdout, _ = cr(t, root, "history", "--suite", "test", "--metric", "suite_s")
	if code != 0 || !strings.HasPrefix(stdout, "history: suite_s over 2 snapshots, newest first\n") || !strings.Contains(stdout, "2.5\n") {
		t.Fatalf("schema 3's seconds read as suite_s: exit %d\n%s", code, stdout)
	}
	// smoke: stats wrote nothing; history still has one line of its own
	eqCall(t, "lines after stats", len(historyFile(t, root)), 3)
}

// A branch tests clampIndex and edits it: --base adds main's numbers and
// the change, --changed keeps clampIndex alone, and the per-call gate
// judges the very numbers stats prints for the suite.
func TestStatsBaseDeltasChangedRowsAndTheGatesNumbers(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test and mutants")
	}
	root := copyFixture(t, "go")
	gitRoot(t, root)
	testutil.Git(t, root, "branch", "-M", "main")
	main := strings.TrimSpace(testutil.Git(t, root, "rev-parse", "HEAD"))
	testutil.Git(t, root, "checkout", "-qb", "feat")
	calc, err := os.ReadFile(filepath.Join(root, "calc.go"))
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(calc), "\tif i >= n {\n\t\treturn n - 1\n\t}", "\tif i > n-1 {\n\t\treturn n - 1\n\t}", 1)
	if edited == string(calc) {
		t.Fatal("clampIndex not found")
	}
	testutil.WriteFile(t, filepath.Join(root, "calc.go"), edited)
	f, err := os.OpenFile(filepath.Join(root, "calc_test.go"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("\nfunc TestClampIndex(t *testing.T) {\n\tif clampIndex(-1, 3) != 0 || clampIndex(5, 3) != 2 || clampIndex(1, 3) != 1 {\n\t\tt.Fatal(\"clamp\")\n\t}\n}\n")
	f.Close()
	testutil.Git(t, root, "commit", "-qam", "test and edit clampIndex")

	// no baseline snapshot yet: said the gate's way, no base columns
	callOK(t, root, "--suite", "test", "--", "go", "test", "./...")
	none := statsJSON(t, root, "--base", "main")
	b := none.Sections.Stats.Baseline
	eqCall(t, "no baseline", []any{b.Snapshot, b.MergeBase, none.rows()[0].Base}, []any{int64(0), main, map[string]float64(nil)})
	if !strings.Contains(statsText(t, root, "--base", "main"), "baseline: none · no baseline snapshot in the store (store cache missing): merge base ") {
		t.Fatal("the text does not say the baseline is missing")
	}

	testutil.Git(t, root, "checkout", "-q", "main")
	callOK(t, root, goMutantsCall...)
	for _, cmd := range []string{"assay", "refine"} {
		if code, _, stderr := cr(t, root, cmd, "--report-only"); code != 0 {
			t.Fatalf("%s main: exit %d\n%s", cmd, code, stderr)
		}
	}
	testutil.Git(t, root, "checkout", "-q", "feat")
	g := gate(t, root, "coverage.min=1", "mutation.min=1", "crap.max=99", "duplication.max=99", "--mutants", "--max-workers", "2")
	suite := statsJSON(t, root, "--by", "suite").row(t, ". test")
	gateSays := map[string]float64{}
	for _, m := range g.v.Metrics {
		if m.After != nil {
			gateSays[map[string]string{"coverage": "coverage", "kill-rate": "kill_rate", "crap": "crap_over", "duplication": "dup_pairs"}[m.Gate]] = *m.After
		}
	}
	eqCall(t, "the gate judged the suite's row", gateSays, some(suite.Metrics, "coverage", "kill_rate", "crap_over", "dup_pairs"))

	based := statsJSON(t, root, "--base", "main")
	bb, row := based.Sections.Stats.Baseline, based.rows()[0]
	eqCall(t, "the baseline is main's snapshot", []any{bb.Commit, bb.Ref, strings.HasPrefix(bb.Text, "baseline: store (main ")}, []any{main, "main", true})
	if row.Delta["coverage"] <= 0 || row.Delta["tests"] != 1 || row.Base["tests"] != 5 || row.Metrics["tests"] != 6 {
		t.Fatalf("repo row with its base: %+v", row)
	}
	fns := statsJSON(t, root, "--base", "main", "--by", "function", "--changed")
	eqCall(t, "--changed: the one function the change touched", fns.keys(), []string{clampIndexRef})
	clamp := fns.rows()[0]
	eqCall(t, "clampIndex from untested to tested", []any{clamp.Base["coverage"], clamp.Metrics["coverage"], clamp.Delta["coverage"],
		clamp.Delta["crap_over"]}, []any{0.0, 100.0, 100.0, -1.0})
	files := statsJSON(t, root, "--base", "main", "--by", "file", "--changed")
	eqCall(t, "--changed files: calc.go", files.keys(), []string{"calc.go"})
	// smoke: the text signs the change
	text := statsText(t, root, "--base", "main", "--by", "function", "--changed")
	if !strings.Contains(text, "▲100.0") || !strings.Contains(text, "scope: only what the change touched") {
		t.Fatalf("text:\n%s", text)
	}
}

// fixtures/monorepo-js: two projects, three suites. Project rows are the
// union (web's suites cover core's toCents), suite rows each suite's own,
// and the merged gate judges the project rows' numbers.
func TestStatsOnMonorepoJSUnionAndSuites(t *testing.T) {
	if testing.Short() {
		t.Skip("runs vitest")
	}
	pinAsdfNode(t)
	root := copyWorkspace(t, "monorepo-js")
	gitRoot(t, root)
	callOK(t, root, "--project", "packages/core", "--suite", "unit", "--mutants", "--max-workers", "2", "--", "npx", "vitest", "run")
	callOK(t, root, "--project", "apps/web", "--suite", "unit", "--", "npx", "vitest", "run", "--project", "unit")
	callOK(t, root, "--project", "apps/web", "--suite", "dom", "--", "npx", "vitest", "run", "--project", "dom")
	for _, cmd := range []string{"assay", "refine"} {
		if code, _, stderr := cr(t, root, cmd, "--report-only"); code != 0 {
			t.Fatalf("%s: exit %d\n%s", cmd, code, stderr)
		}
	}
	projects := statsJSON(t, root)
	eqCall(t, "two projects: project rows by default", []any{projects.Sections.Stats.By, projects.keys(), projects.Sections.Stats.Suites},
		[]any{"project", []string{"apps/web", "packages/core"}, []string{"apps/web dom", "apps/web unit", "packages/core unit"}})
	suites := statsJSON(t, root, "--by", "suite")
	eqCall(t, "suite rows", suites.keys(), []string{"apps/web dom", "apps/web unit", "packages/core unit"})
	core, coreUnit := projects.row(t, "packages/core"), suites.row(t, "packages/core unit")
	if core.Metrics["coverage"] <= coreUnit.Metrics["coverage"] {
		t.Fatalf("core's union coverage %v is not above its own suite's %v", core.Metrics["coverage"], coreUnit.Metrics["coverage"])
	}
	eqCall(t, "a suite without mutants: – and the call that adds them", suites.row(t, "apps/web dom").NotJudged["mutants"],
		"no mutants layer: run coderefinery measure --project apps/web --suite dom --mutants -- <command>")
	eqCall(t, "tests per project: its suites'", projects.sum("tests"), suites.sum("tests"))
	own := statsJSON(t, root, "--by", "file", "--suite", "packages/core/unit", "packages/core/src")
	union := statsJSON(t, root, "--by", "file", "packages/core/src")
	const index = "packages/core/src/index.js"
	if own.row(t, index).Metrics["coverage"] >= union.row(t, index).Metrics["coverage"] || own.Sections.Stats.Numbers != "suite" {
		t.Fatalf("index.js: core unit's own %v, the union %v", own.row(t, index).Metrics, union.row(t, index).Metrics)
	}
	if _, ok := union.row(t, index).Metrics["arm_coverage"]; !ok {
		t.Fatalf("Istanbul reports arms: %+v", union.row(t, index))
	}

	// the merged gate's project numbers are the project rows'
	m := mergeRun(t, root, "--into", filepath.Join(root, ".coderefinery", "coderefinery.db"), "--base", "HEAD", "--gate",
		"--gate", "coverage.min=1", "--gate", "crap.max=99")
	if m.doc.Sections.Gates == nil {
		t.Fatalf("store merge --gate: exit %d\n%s\n%s", m.code, m.stdout, m.stderr)
	}
	judged := map[string]map[string]float64{}
	for _, sc := range m.doc.Sections.Gates.Scopes {
		judged[sc.Project] = map[string]float64{}
		for _, mt := range sc.Metrics {
			if mt.After != nil {
				judged[sc.Project][map[string]string{"coverage": "coverage", "crap": "crap_over"}[mt.Gate]] = *mt.After
			}
		}
	}
	after := statsJSON(t, root)
	for _, p := range []string{"apps/web", "packages/core"} {
		eqCall(t, p+": the merged gate's numbers", judged[p], some(after.row(t, p).Metrics, "coverage", "crap_over"))
	}
	eqCall(t, "repo: the merged gate's totals", judged["repo"], some(after.Sections.Stats.Summary.Metrics, "coverage", "crap_over"))
	// smoke: the text labels the union and prints both projects
	text := statsText(t, root)
	if !strings.Contains(text, "numbers: union over suites: coverage and mutants of 3 suites") || !strings.Contains(text, "packages/core  ") {
		t.Fatalf("text:\n%s", text)
	}
	if !reflect.DeepEqual(after.keys(), projects.keys()) {
		t.Fatalf("rows changed: %q", after.keys())
	}
}
