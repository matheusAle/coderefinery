package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// The dryer pair of fixtures/python (summarize_orders / summarize_refunds).
const reportsPair = findings.Key("dup:src/shop/reports.py#shop.reports/summarize_orders|src/shop/reports.py#shop.reports/summarize_refunds")

func decisionLines(t *testing.T, root string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, ".coderefinery", "decisions", "decisions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
}

func assayFindings(t *testing.T, root string) (int, []findings.Finding) {
	t.Helper()
	code, stdout, stderr := cr(t, root, "assay", "--json")
	var doc struct {
		Findings []findings.Finding `json:"findings"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("assay --json: %v\n%s\n%s", err, stdout, stderr)
	}
	return code, doc.Findings
}

// accept → the gate passes and still reports the finding; revoke → it
// gates again; an expired acceptance gates; prune revokes what no current
// finding matches, only among the kinds that were judged.
func TestDecideAcceptRevokeExpireAndPrune(t *testing.T) {
	root := copyFixture(t, "python")
	gitRoot(t, root)
	id := string(reportsPair.Short())

	code, stdout, _ := cr(t, root, "assay")
	if code != 3 || !strings.Contains(stdout, id+"   1.00  src/shop/reports.py:4-12") {
		t.Fatalf("assay before: exit %d\n%s", code, stdout)
	}

	code, _, stderr := cr(t, root, "decide", "accept", id, "--who", "ana@x.io")
	if code != 1 || !strings.Contains(stderr, "coderefinery: a reason is required: --why TEXT") {
		t.Fatalf("accept without --why: exit %d %q", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(root, ".coderefinery", "decisions", "decisions.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("a refused accept wrote the file: %v", err)
	}

	code, stdout, stderr = cr(t, root, "decide", "accept", id, "--why", "two report shapes on purpose", "--who", "ana@x.io", "--expires", "2099-12-31")
	if want := "accepted " + id + " " + string(reportsPair) + " (ana@x.io: two report shapes on purpose; until 2099-12-31)\n"; code != 0 || stdout != want {
		t.Fatalf("accept: exit %d\n got %q\nwant %q\n%s", code, stdout, want, stderr)
	}
	var event map[string]any
	lines := decisionLines(t, root)
	if err := json.Unmarshal([]byte(lines[0]), &event); err != nil || len(lines) != 1 {
		t.Fatalf("decision file %v: %v", lines, err)
	}
	if event["key"] != string(reportsPair) || event["verdict"] != "accept" || event["who"] != "ana@x.io" || event["expires"] != "2099-12-31" ||
		event["commit"] != strings.TrimSpace(testutil.Git(t, root, "rev-parse", "HEAD")) {
		t.Fatalf("event = %v", event)
	}

	code, stdout, _ = cr(t, root, "assay")
	if code != 0 || !strings.Contains(stdout, "src/shop/reports.py:15-23  accepted (ana@x.io: two report shapes on purpose)") {
		t.Fatalf("assay after accept: exit %d\n%s", code, stdout)
	}
	code, fs := assayFindings(t, root)
	if code != 0 || len(fs) != 1 || fs[0].Key != reportsPair || fs[0].Status != findings.Accepted {
		t.Fatalf("assay --json after accept: exit %d %+v", code, fs)
	}

	code, stdout, _ = cr(t, root, "decide", "revoke", id[:5], "--why", "merge them instead", "--who", "bo")
	if code != 0 || stdout != "revoked "+id+" "+string(reportsPair)+" (bo: merge them instead)\n" {
		t.Fatalf("revoke: exit %d %q", code, stdout)
	}
	if code, fs := assayFindings(t, root); code != 3 || fs[0].Status != "" {
		t.Fatalf("assay after revoke: exit %d %+v", code, fs)
	}

	// A hand-written acceptance (as a reviewer might add) whose expiry passed:
	// imported on the next open, it is the key's last event and gates.
	expired := `{"schema":1,"key":"` + string(reportsPair) + `","verdict":"accept","who":"cy","why":"old call","at":"` +
		time.Now().UTC().Format(time.RFC3339) + `","expires":"2026-01-31","commit":""}` + "\n"
	appendFile(t, filepath.Join(root, ".coderefinery", "decisions", "decisions.jsonl"), expired)
	code, stdout, _ = cr(t, root, "decide", "list")
	if code != 0 || !strings.Contains(stdout, id+"  expired  "+string(reportsPair)+"  cy   old call") {
		t.Fatalf("list with an expired acceptance: exit %d\n%s", code, stdout)
	}
	if code, fs := assayFindings(t, root); code != 3 || fs[0].Status != "" {
		t.Fatalf("an expired acceptance must gate: exit %d %+v", code, fs)
	}

	// A pattern accepts every matching gate finding; one matching nothing is an error.
	if code, _, stderr := cr(t, root, "decide", "accept", "jsx:*", "--why", "x", "--who", "ana"); code != 1 || !strings.Contains(stderr, `no finding matches: "jsx:*"`) {
		t.Fatalf("accept of a pattern matching nothing: exit %d %q", code, stderr)
	}
	code, stdout, _ = cr(t, root, "decide", "accept", "dup:src/shop/*", "--why", "reviewed in PR 12", "--who", "ana")
	if code != 0 || stdout != "accepted "+id+" "+string(reportsPair)+" (ana: reviewed in PR 12)\n" {
		t.Fatalf("accept by pattern: exit %d %q", code, stdout)
	}
	// A crap decision: crap is not judged without coverage, so it is never stale here.
	if code, _, stderr := cr(t, root, "decide", "accept", "crap:src/gone.py#gone/f", "--why", "kept", "--who", "ana"); code != 0 {
		t.Fatalf("accept of a full key: exit %d %s", code, stderr)
	}
	if code, _ := assayFindings(t, root); code != 0 {
		t.Fatalf("assay after accepting by pattern: exit %d", code)
	}
	if code, stdout, _ := cr(t, root, "decide", "prune", "--who", "ana"); code != 0 || stdout != "decide prune: no stale decisions\n" {
		t.Fatalf("prune with nothing stale: exit %d %q", code, stdout)
	}

	// The duplicate goes away: its decision is stale and prune revokes it.
	testutil.WriteFile(t, filepath.Join(root, "src", "shop", "reports.py"), "def format_line(label, amount):\n    return f\"{label}: {amount:.2f}\"\n")
	if code, fs := assayFindings(t, root); code != 0 || len(fs) != 0 {
		t.Fatalf("assay after the fix: exit %d %+v", code, fs)
	}
	code, stdout, _ = cr(t, root, "decide", "list", "--stale")
	if code != 0 || !strings.Contains(stdout, id+"  accepted  "+string(reportsPair)) || strings.Contains(stdout, "crap:src/gone.py") {
		t.Fatalf("list --stale: exit %d\n%s", code, stdout)
	}
	code, stdout, _ = cr(t, root, "decide", "prune", "--who", "ana")
	if code != 0 || stdout != "revoked "+id+" "+string(reportsPair)+" (ana: prune: no current finding matches the key)\n" {
		t.Fatalf("prune: exit %d %q", code, stdout)
	}
	var list struct {
		Sections struct {
			Decide struct {
				Decisions []struct {
					Key   string `json:"key"`
					State string `json:"state"`
				} `json:"decisions"`
			} `json:"decide"`
		} `json:"sections"`
	}
	code, stdout, _ = cr(t, root, "decide", "list", "--json")
	if err := json.Unmarshal([]byte(stdout), &list); err != nil || code != 0 {
		t.Fatalf("list --json: exit %d %v\n%s", code, err, stdout)
	}
	got := map[string]string{}
	for _, d := range list.Sections.Decide.Decisions {
		got[d.Key] = d.State
	}
	if len(got) != 2 || got[string(reportsPair)] != "revoked" || got["crap:src/gone.py#gone/f"] != "accepted" {
		t.Fatalf("states after prune: %v", got)
	}
	if n := len(decisionLines(t, root)); n != 6 {
		t.Fatalf("%d decision lines, want 6 (accept, revoke, hand-written, two accepts, prune's revoke)", n)
	}
}

func appendFile(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o666)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func TestDecideUsageErrors(t *testing.T) {
	root := t.TempDir()
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"decide"}, "decide needs an action: accept, revoke, list or prune"},
		{[]string{"decide", "approve"}, `unknown action "approve"`},
		{[]string{"decide", "accept"}, "decide accept needs a finding key or id"},
		{[]string{"decide", "list", "x"}, `decide list takes no arguments, got ["x"]`},
		{[]string{"decide", "list", "--why", "x"}, "--why does not apply to decide list"},
		{[]string{"decide", "accept", "nope:x", "--why", "x", "--who", "a"}, `unknown kind "nope"`},
		{[]string{"decide", "accept", "crap:a.py#a/f", "--why", "x", "--who", "a", "--expires", "2001-01-01"}, "--expires 2001-01-01 is in the past"},
		{[]string{"decide", "revoke", "crap:a.py#a/f", "--why", "x", "--who", "a"}, "crap:a.py#a/f: not accepted (none)"},
	} {
		code, _, stderr := cr(t, root, c.args...)
		if code != 1 || !strings.Contains(stderr, c.want) {
			t.Errorf("%v: exit %d, stderr %q, want %q", c.args, code, stderr, c.want)
		}
	}
}
