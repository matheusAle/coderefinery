package main

// End to end: history is written only by `measure --record` (design-monorepo
// §11.4, decision 15): one schema 3 line per (commit, project, suite).
// measure without --record, assay, refine and decide write none.

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

const goTestsCmd = `go test -json -count=1 -covermode=count -coverprofile="$CODEREFINERY_COVERAGE_DIR/coverage.out" ./... > "$CODEREFINERY_RESULTS"`

func TestMeasureWritesNoHistoryWithoutRecord(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	root := copyFixture(t, "go-tests")
	gitRoot(t, root)
	callOK(t, root, "--suite", "test", "--", "sh", "-c", goTestsCmd)
	eqCall(t, "no record: no line", historyFile(t, root), []historyLine(nil))
	if matches, _ := filepath.Glob(filepath.Join(root, ".coderefinery", "history", "*")); len(matches) != 0 {
		t.Fatalf("history files %v", matches)
	}
	callOK(t, root, "--record", "--suite", "test", "--", "sh", "-c", goTestsCmd)
	lines := historyFile(t, root)
	eqCall(t, "--record: one line", len(lines), 1)
	eqCall(t, "its event and suite", []string{lines[0].Event, lines[0].Project, lines[0].Suite}, []string{"record", ".", "test"})
}

func TestAssayAndRefineWriteNoHistory(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	root := copyFixture(t, "go-tests")
	gitRoot(t, root)
	callOK(t, root, "--suite", "test", "--", "sh", "-c", goTestsCmd)
	if code, _, stderr := cr(t, root, "assay", "--set", "thresholds.crap=2"); code != 3 {
		t.Fatalf("assay: exit %d\n%s", code, stderr)
	}
	if code, _, stderr := cr(t, root, "refine"); code != 3 {
		t.Fatalf("refine: exit %d\n%s", code, stderr)
	}
	eqCall(t, "assay and refine: no line", historyFile(t, root), []historyLine(nil))
	code, stdout, _ := cr(t, root, "history")
	if code != 0 || !strings.Contains(stdout, "no runs recorded yet (measure --record adds a line)") {
		t.Fatalf("history: exit %d\n%s", code, stdout)
	}
}

// decide prune and list --stale judge from the store's findings and
// not-judged rows: with no history at all the duplicate that went away is
// still stale and prune revokes it.
func TestDecidePruneReadsTheStoreNotHistory(t *testing.T) {
	root := copyFixture(t, "python")
	gitRoot(t, root)
	id := string(reportsPair.Short())
	if code, _, stderr := cr(t, root, "assay"); code != 3 {
		t.Fatalf("assay: exit %d\n%s", code, stderr)
	}
	if code, _, stderr := cr(t, root, "decide", "accept", id, "--why", "on purpose", "--who", "ana"); code != 0 {
		t.Fatalf("accept: exit %d\n%s", code, stderr)
	}
	testutil.WriteFile(t, filepath.Join(root, "src", "shop", "reports.py"), "def format_line(label, amount):\n    return f\"{label}: {amount:.2f}\"\n")
	if code, _ := assayFindings(t, root); code != 0 {
		t.Fatalf("assay after the fix: exit %d", code)
	}
	eqCall(t, "nothing ever recorded", historyFile(t, root), []historyLine(nil))
	code, stdout, _ := cr(t, root, "decide", "list", "--stale")
	if code != 0 || !strings.Contains(stdout, id+"  accepted  "+string(reportsPair)) {
		t.Fatalf("list --stale: exit %d\n%s", code, stdout)
	}
	code, stdout, _ = cr(t, root, "decide", "prune", "--who", "ana")
	if code != 0 || stdout != "revoked "+id+" "+string(reportsPair)+" (ana: prune: no current finding matches the key)\n" {
		t.Fatalf("prune: exit %d %q", code, stdout)
	}
}

// fixtures/monorepo-js: --record on each of the README's three calls
// writes three lines, each with its own suite's numbers.
func TestRecordWritesOneLinePerSuite(t *testing.T) {
	pinAsdfNode(t)
	root := copyFixture(t, "monorepo-js", "node_modules")
	gitRoot(t, root)
	head := strings.TrimSpace(testutil.Git(t, root, "rev-parse", "HEAD"))
	callOK(t, root, "--record", "--project", "packages/core", "--suite", "unit", "--", "npx", "vitest", "run")
	callOK(t, root, "--record", "--project", "apps/web", "--suite", "unit", "--", "npx", "vitest", "run", "--project", "unit")
	callOK(t, root, "--record", "--project", "apps/web", "--suite", "dom", "--kind", "integration", "--", "npx", "vitest", "run", "--project", "dom")

	lines := historyFile(t, root)
	eqCall(t, "one line per (project, suite)", len(lines), 3)
	var keys []string
	for _, l := range lines {
		keys = append(keys, l.Project+" "+l.Suite)
		eqCall(t, l.Suite+": schema 4, event record, this commit", []any{l.Schema, l.Event, l.Commit}, []any{4, "record", head})
	}
	eqCall(t, "in call order", keys, []string{"packages/core unit", "apps/web unit", "apps/web dom"})
	eqCall(t, "the suite's kind", []string{lines[0].Kind, lines[2].Kind}, []string{"", "integration"})
	eqCall(t, "tests per suite", []float64{lines[0].Metrics["tests"], lines[1].Metrics["tests"], lines[2].Metrics["tests"]}, []float64{3, 3, 4})
	eqCall(t, "nothing failed", []float64{lines[0].Metrics["failed"], lines[2].Metrics["failed"]}, []float64{0, 0})
	for _, l := range lines {
		if l.Metrics["coverage"] <= 0 || l.Metrics["suite_s"] <= 0 {
			t.Errorf("%s %s metrics = %v", l.Project, l.Suite, l.Metrics)
		}
	}
	if lines[2].Metrics["coverage"] <= lines[1].Metrics["coverage"] { // renderPrice: 0% in web/unit, run by web/dom
		t.Errorf("web/dom covers renderPrice, web/unit does not: dom %v, unit %v", lines[2].Metrics["coverage"], lines[1].Metrics["coverage"])
	}
	eqCall(t, "the repository's totals: every suite of the snapshot", lines[2].Totals["tests"], 10.0)

	code, stdout, _ := cr(t, root, "history", "--suite", "apps/web/dom", "--metric", "tests")
	if code != 0 || !strings.Contains(stdout, "history: tests over 1 snapshot,") || !strings.Contains(stdout, " 4") {
		t.Fatalf("history --suite apps/web/dom: exit %d\n%s", code, stdout)
	}
	if code, stdout, _ = cr(t, root, "history", "--suite", "apps/web/nope"); code != 0 || !strings.Contains(stdout, "no runs recorded yet") {
		t.Fatalf("history --suite apps/web/nope: exit %d\n%s", code, stdout)
	}
}
