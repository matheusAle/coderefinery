package main

// End to end: logged errors (design-cli §2.4, "Logged errors") on the
// fixtures/logged-* projects, one per runner family, whose tests all pass
// while the code logs: measure's count line, refine's logs section (text
// and JSON: grouped signatures, the tests that logged them, the source
// locations), stats' per-suite numbers and the history line, the gates (a
// new signature fails measure --base --gate and store merge --gate, an
// existing one never does, a warning warns), decide accept, and a mutants
// run recording nothing.

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// loggedFixture is a scratch copy of fixtures/<name> whose dependency dir
// (node_modules, .venv) links to another fixture's; the test skips when
// that one is not installed.
func loggedFixture(t *testing.T, name, dep, from string) string {
	t.Helper()
	root := copyFixture(t, name)
	if dep == "" {
		return root
	}
	src, err := filepath.Abs(filepath.Join("..", "..", "fixtures", from, dep))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixtures/%s/%s missing: run fixtures/setup-tests.sh", from, dep)
	}
	if err := os.Symlink(src, filepath.Join(root, dep)); err != nil {
		t.Fatal(err)
	}
	return root
}

// logEntry is one entry of refine's logs section.
type logEntry struct {
	Key       string `json:"key"`
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Project   string `json:"project"`
	Signature string `json:"signature"`
	Sample    string `json:"sample"`
	Count     int    `json:"count"`
	Location  *struct {
		File string `json:"file"`
		Line int    `json:"line"`
	} `json:"location"`
	Tests  []string `json:"tests"`
	Suites []string `json:"suites"`
}

// line is "<kind> <signature> @<file:line> <tests>" of an entry.
func (e logEntry) line() string {
	where := "-"
	if e.Location != nil {
		where = e.Location.File + ":" + strconv.Itoa(e.Location.Line)
	}
	return e.Kind + " " + e.Signature + " @" + where + " " + strings.Join(e.Tests, ",")
}

// refineLogs runs `refine --only logs --json` and returns its entries and
// exit code.
func refineLogs(t *testing.T, root string, extra ...string) ([]logEntry, int) {
	t.Helper()
	code, stdout, stderr := runCapture(append([]string{"refine", "--root", root, "--only", "logs", "--json"}, extra...), "v0.0.0-test")
	var doc struct {
		Sections struct {
			Logs struct {
				Entries []logEntry `json:"entries"`
			} `json:"logs"`
		} `json:"sections"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("refine exit %d: %v\n%s\n%s", code, err, stdout, stderr)
	}
	return doc.Sections.Logs.Entries, code
}

func entryLines(entries []logEntry) []string {
	var out []string
	for _, e := range entries {
		out = append(out, e.line())
	}
	return out
}

// loggedCount is measure's JSON count of the call (nil when it captured none).
type loggedCount struct{ Errors, Warnings, Swallowed, Messages int }

func measureLogged(t *testing.T, m measured) *loggedCount {
	t.Helper()
	var doc struct {
		Sections struct {
			Modules []struct {
				Logged *loggedCount `json:"logged"`
			} `json:"modules"`
		} `json:"sections"`
	}
	if err := json.Unmarshal([]byte(m.stdout), &doc); err != nil || len(doc.Sections.Modules) != 1 {
		t.Fatalf("measure document: %v\n%s", err, m.stdout)
	}
	return doc.Sections.Modules[0].Logged
}

// Every runner family captures what its passing tests logged and refine
// groups it with its test and, where the output names one, its source
// location.
func TestLoggedErrorsOfEveryRunner(t *testing.T) {
	if testing.Short() {
		t.Skip("runs every family's tests")
	}
	cases := []struct {
		name, fixture, dep, from string
		call                     []string
		exit                     int // vitest fails the run for its unhandled rejection
		need                     string
		count                    loggedCount
		want                     []string
	}{
		{"pytest", "logged-python", ".venv", "python-tests", words(".venv/bin/python -m pytest"), 0, "", loggedCount{1, 1, 1, 3}, []string{
			"error withdrawal of <n> refused: balance is <n> @src/ledger/accounts.py:11 tests/test_accounts.py::test_withdraw_past_balance_keeps_it",
			"swallowed bad amount '<n>x' @src/ledger/accounts.py:25 tests/test_accounts.py::TestParse::test_bad_amount_is_zero",
			"warning DeprecationWarning: legacy_rate() is deprecated, use rate() @tests/test_accounts.py:13 tests/test_accounts.py::test_legacy_rate",
		}},
		{"go test", "logged-go", "", "", words("go test ./..."), 0, "go", loggedCount{1, 1, 1, 3}, []string{
			"error cannot ship <n>: only <n> in stock @- example.com/loggedgo/orders::TestShipPastStock",
			"swallowed recovered: index <n> out of range @- example.com/loggedgo/orders::TestSafe",
			"warning Discount is deprecated, use Promo @- example.com/loggedgo/orders::TestDiscount",
		}},
		{"jest", "logged-jest", "node_modules", "js-jest-tests", words("npx jest"), 0, "node", loggedCount{1, 1, 1, 3}, []string{
			"error cannot reserve <n> items: only <n> left @lib/inventory.js:5 __tests__/inventory.test.js::reserve::gives nothing past the stock",
			"swallowed SyntaxError: Expected property name or '}' in JSON at position <n> (line <n> column <n>) @lib/inventory.js:18 " +
				"__tests__/inventory.test.js::restore falls back to an empty cart",
			"warning legacyTotal is deprecated: use total() @lib/inventory.js:12 __tests__/inventory.test.js::legacy total sums",
		}},
		{"vitest", "logged-vitest", "node_modules", "ts-tests", words("npx vitest run"), 2, "node", loggedCount{1, 1, 1, 3}, []string{
			"error cannot reserve <n> items: only <n> left @- test/inventory.test.js::reserve::gives nothing past the stock",
			"swallowed Unhandled Rejection: Error: refresh failed for cache <n> @src/inventory.js:17 (suite)",
			"warning legacyTotal is deprecated: use total() @- test/inventory.test.js::legacy total sums",
		}},
		{"maven", "logged-java", "", "", words("mvn -q test"), 0, "mvn", loggedCount{1, 0, 1, 2}, []string{
			"error cart of <n> is full: <n> items refused @- src/test/java/shop/CartTest.java::CartTest::refusesPastCapacity",
			"swallowed java.lang.NumberFormatException: For input string: \"<n>x\" @src/main/java/shop/Cart.java:21 " +
				"src/test/java/shop/CartTest.java::CartTest::badQuantityIsZero",
		}},
		{"cargo nextest", "logged-rust", "", "", words("cargo nextest run"), 0, "cargo-nextest", loggedCount{1, 0, 1, 2}, []string{
			"error withdrawal of <n> refused, balance is <n> @- ledger::tests::withdraw_past_balance_keeps_it",
			"swallowed panic: not an amount: ParseIntError { kind: InvalidDigit } @src/lib.rs:18 ledger::tests::bad_amount_is_zero",
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.need != "" {
				if _, err := exec.LookPath(c.need); err != nil {
					t.Skipf("%s not installed", c.need)
				}
			}
			if c.dep == "node_modules" {
				pinAsdfNode(t)
			}
			if c.need == "mvn" && os.Getenv("MAVEN_OPTS") == "" && os.Getenv("MAVEN_ARGS") == "" {
				t.Skip("set MAVEN_OPTS=-Dmaven.repo.local=... (the repo's .local/m2) to run Maven offline")
			}
			root := loggedFixture(t, c.fixture, c.dep, c.from)
			if c.dep == ".venv" {
				needPython(t, root)
			}
			call := append([]string{"--suite", "unit", "--"}, c.call...)
			m := measureRun(t, root, call...)
			if m.code != c.exit {
				t.Fatalf("measure exit %d, want %d\n%s\n%s", m.code, c.exit, m.stdout, m.stderr)
			}
			got := measureLogged(t, m)
			if got == nil || *got != c.count {
				t.Fatalf("measure's count: %+v, want %+v", got, c.count)
			}
			entries, code := refineLogs(t, root)
			eqCall(t, "refine's logs: kind, signature, location and tests", entryLines(entries), c.want)
			eqCall(t, "an error (or a swallowed failure) exits 3", code, 3)
			for _, e := range entries {
				if e.Count < 1 || e.Sample == "" || e.Project != "." || !slices.Equal(e.Suites, []string{". unit"}) || len(e.ID) != 8 {
					t.Errorf("entry %+v: a count, a sample, its project, suite and id", e)
				}
			}
			// smoke: the text forms, from the binary itself
			text := binary(t, root, append([]string{"measure"}, call...)...)
			wantText(t, text, ". unit: logged in passing tests: ")
			text = binary(t, root, "refine", "--only", "logs")
			wantText(t, text, "Logged errors: ", "in passing tests: ", "coderefinery decide accept ID --why")
		})
	}
}

// binary runs the test binary as coderefinery (TestMain) in root and
// returns its stdout, whatever its exit.
func binary(t *testing.T, root string, args ...string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, append(args[:1:1], append([]string{"--root", root}, args[1:]...)...)...)
	cmd.Dir = root
	out, _ := cmd.Output()
	return string(out)
}

// loggedGoRepo is fixtures/logged-go as a repository on main, measured,
// assayed and refined into the store baseline (store "" : the default).
func loggedGoRepo(t *testing.T, baseline string) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	root := filepath.Join(discover.Resolve(t.TempDir()), "loggedgo")
	src, err := filepath.Abs(filepath.Join("..", "..", "fixtures", "logged-go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"go.mod", "orders/orders.go", "orders/orders_test.go"} {
		raw, err := os.ReadFile(filepath.Join(src, f))
		if err != nil {
			t.Fatal(err)
		}
		testutil.WriteFile(t, filepath.Join(root, f), string(raw))
	}
	gitRoot(t, root)
	testutil.Git(t, root, "branch", "-M", "main")
	callOK(t, root, withStore(baseline, append([]string{"--suite", "unit", "--"}, words("go test ./...")...)...)...)
	if code, _, stderr := runCapture([]string{"refine", "--root", root, "--store", baseline, "--report-only"}, "v0.0.0-test"); code != 0 {
		t.Fatalf("refine: exit %d\n%s", code, stderr)
	}
	return root
}

// A signature new against the baseline fails measure --base --gate and
// store merge --gate; the ones the baseline logged never do; a new warning
// warns; decide accept lets the new one pass. stats counts each kind per
// suite, and the history line records them.
func TestLoggedErrorsGateLikeANewSurvivor(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test")
	}
	baseline := jobStore(t, "main.db")
	root := loggedGoRepo(t, baseline)

	testutil.Git(t, root, "checkout", "-q", "-b", "feature")
	orders := filepath.Join(root, "orders", "orders.go")
	raw, err := os.ReadFile(orders)
	if err != nil {
		t.Fatal(err)
	}
	// a new error in Ship (the old one stays), a new warning in Discount
	edited := strings.Replace(string(raw), "\t\treturn 0\n\t}\n\treturn wanted",
		"\t\tlog.Printf(\"backorder %d queued for %d\", wanted-stock, wanted)\n\t\treturn 0\n\t}\n\treturn wanted", 1)
	edited = strings.Replace(edited, "\treturn total - total/10", "\tfmt.Fprintln(os.Stderr, \"warning: rounding total\", total)\n\treturn total - total/10", 1)
	if edited == string(raw) {
		t.Fatal("the edit did not apply")
	}
	testutil.WriteFile(t, orders, edited)
	commitAll(t, root, "log more")

	job := jobStore(t, "job.db")
	copyFile(t, baseline, job)
	call := withStore(job, append([]string{"--base", "main", "--gate", "--suite", "unit", "--"}, words("go test ./...")...)...)
	g := gateRun(t, root, call...)
	var logs []string
	for _, e := range g.v.Ratchet.Entries {
		if strings.HasPrefix(string(e.Key), "logged-") || strings.HasPrefix(string(e.Key), "swallowed:") {
			s := string(e.Class) + " " + string(e.Key)
			if e.Gates {
				s += " gates"
			}
			logs = append(logs, s)
		}
	}
	slices.Sort(logs)
	eqCall(t, "the call's logged signatures", logs, []string{
		"new logged-error:.#backorder <n> queued for <n> gates",
		"new logged-warning:.#rounding total <n>",
		"unchanged logged-error:.#cannot ship <n>: only <n> in stock",
		"unchanged logged-warning:.#Discount is deprecated, use Promo",
		"unchanged swallowed:.#recovered: index <n> out of range",
	})
	wantGateExit(t, g, 3)
	eqCall(t, "the totals line", g.total("logged-error"), "1 → 2")

	head := jobStore(t, "head.db")
	mg := mergeRun(t, root, job, "--into", head, "--base", "main", "--gate")
	var gating []string
	for _, e := range mg.doc.Sections.Gates.Ratchet.Entries {
		if e.Gates {
			gating = append(gating, e.Class+" "+e.Key)
		}
	}
	eqCall(t, "store merge --gate: the same new signature gates", gating, []string{"new logged-error:.#backorder <n> queued for <n>"})
	eqCall(t, "store merge exit", mg.code, 3)

	// decide accept by its short id: the call passes
	entries, _ := refineLogs(t, root, "--store", job)
	id := ""
	for _, e := range entries {
		if e.Signature == "backorder <n> queued for <n>" {
			id = e.ID
		}
	}
	if code, _, stderr := cr(t, root, "decide", "accept", id, "--store", job, "--why", "backorders are logged on purpose", "--who", "dev@example.com"); code != 0 {
		t.Fatalf("decide accept %s: exit %d\n%s", id, code, stderr)
	}
	again := gateRun(t, root, call...)
	wantGateExit(t, again, 0)
	for _, e := range again.v.Ratchet.Entries {
		if string(e.Key) == "logged-error:.#backorder <n> queued for <n>" && (e.Accepted == nil || e.Accepted.Why != "backorders are logged on purpose") {
			t.Errorf("the accepted signature: %+v", e)
		}
	}
	// gates.findings.logged-warning=fail makes the new warning fail too
	strict := gateRun(t, root, append([]string{"--gate", "findings.logged-warning=fail"}, call...)...)
	wantGateExit(t, strict, 3)

	// stats: per suite; the record line keeps them
	code, stdout, stderr := cr(t, root, "stats", "--store", job, "--by", "suite", "--json")
	if code != 0 {
		t.Fatalf("stats: exit %d\n%s", code, stderr)
	}
	var st statsDoc
	if err := json.Unmarshal([]byte(stdout), &st); err != nil || len(st.rows()) != 1 {
		t.Fatalf("stats document: %v\n%s", err, stdout)
	}
	m := st.rows()[0].Metrics
	eqCall(t, "stats --by suite", []float64{m["logged_errors"], m["logged_warnings"], m["swallowed"]}, []float64{2, 2, 1})
	callOK(t, root, withStore(job, append([]string{"--record", "--suite", "unit", "--"}, words("go test ./...")...)...)...)
	files, _ := filepath.Glob(filepath.Join(root, ".coderefinery", "history", "*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("history files: %v", files)
	}
	hist, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var line struct {
		Metrics map[string]float64 `json:"metrics"`
	}
	rows := strings.Split(strings.TrimSpace(string(hist)), "\n")
	if err := json.Unmarshal([]byte(rows[len(rows)-1]), &line); err != nil {
		t.Fatal(err)
	}
	eqCall(t, "the record line's metrics", []float64{line.Metrics["logged_errors"], line.Metrics["logged_warnings"], line.Metrics["swallowed"]},
		[]float64{2, 2, 1})
}

// A mutants run records no logs: mutated code logs nonsense, so only the
// call's results run holds log rows, the same ones a plain call stores.
func TestMutantRunsRecordNoLogs(t *testing.T) {
	if testing.Short() {
		t.Skip("runs mutants")
	}
	st := jobStore(t, "main.db")
	root := loggedGoRepo(t, st)
	before := logRows(t, root, st)
	callOK(t, root, withStore(st, append([]string{"--mutants=all", "--max-workers", "2", "--suite", "unit", "--"}, words("go test ./...")...)...)...)
	after := logRows(t, root, st)
	eqCall(t, "log rows by layer after --mutants", after, before)
	if len(before) != 1 || !strings.HasPrefix(before[0], "results 3 example.com/loggedgo/orders::TestDiscount ") {
		t.Fatalf("smoke: the results run holds the 3 rows: %v", before)
	}
}

// logRows is "<layer> <rows> <test signature>|..." per run of the head
// snapshot holding log rows.
func logRows(t *testing.T, root, path string) []string {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(ctx, root, store.Options{Tool: "v0.0.0-test", Path: path})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	snap, ok, err := s.HeadSnapshot(ctx)
	if err != nil || !ok {
		t.Fatalf("head snapshot: %v", err)
	}
	runs, err := s.Runs(ctx, snap.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range runs {
		logs, err := s.Logs(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(logs) == 0 {
			continue
		}
		var sigs []string
		for _, l := range logs {
			sigs = append(sigs, l.Test+" "+l.Signature)
		}
		out = append(out, string(r.Key.Layer)+" "+strconv.Itoa(len(logs))+" "+strings.Join(sigs, "|"))
	}
	return out
}

// --affected runs the tests a change can reach and carries the others
// from the baseline: their logs come with them, so the head still holds
// every signature the suite logs.
func TestAffectedCarriesTheLogsOfCarriedTests(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test")
	}
	baseline := jobStore(t, "main.db")
	root := loggedGoRepo(t, baseline)
	callOK(t, root, withStore(baseline, append([]string{"--per-test", "--suite", "unit", "--"}, words("go test ./...")...)...)...)
	testutil.Git(t, root, "checkout", "-q", "-b", "feature")
	orders := filepath.Join(root, "orders", "orders.go")
	edited := strings.Replace(testutil.ReadFile(t, orders), "\treturn total - total/10", "\treturn total - total/10 // ten percent off", 1)
	testutil.WriteFile(t, orders, edited)
	commitAll(t, root, "say what Discount takes off")
	job := jobStore(t, "job.db")
	copyFile(t, baseline, job)
	m := callOK(t, root, withStore(job, append([]string{"--base", "main", "--affected", "--suite", "unit", "--"}, words("go test ./...")...)...)...)
	var doc struct {
		Sections struct {
			Modules []struct {
				Impact struct{ Ran, Carried int } `json:"impact"`
			} `json:"modules"`
		} `json:"sections"`
	}
	if err := json.Unmarshal([]byte(m.stdout), &doc); err != nil || len(doc.Sections.Modules) != 1 {
		t.Fatalf("measure: %v\n%s", err, m.stdout)
	}
	eqCall(t, "ran TestDiscount, carried the other three", doc.Sections.Modules[0].Impact, struct{ Ran, Carried int }{1, 3})
	eqCall(t, "the head's results run: the carried tests' logs and the new run's, each on its test", logRows(t, root, job), []string{
		"results 3 example.com/loggedgo/orders::TestDiscount Discount is deprecated, use Promo|" +
			"example.com/loggedgo/orders::TestSafe recovered: index <n> out of range|" +
			"example.com/loggedgo/orders::TestShipPastStock cannot ship <n>: only <n> in stock"})
	got := measureLogged(t, m)
	if got == nil || *got != (loggedCount{1, 1, 1, 3}) {
		t.Errorf("measure's count over the merged run: %+v", got)
	}
}
