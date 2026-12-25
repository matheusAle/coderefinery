package measure

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/logged"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testresult"
	"github.com/coderefinery-dev/coderefinery/internal/testrun"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// A call's logs: passing tests' captured output, the suite's, the plan's
// own records (named by a test the results hold, or by none) and the
// runner's own report (Vitest's unhandled error naming its test loosely);
// a failing test's output is left out, and locations resolve onto the tree.
func TestCallLogsKeepPassingTestsAndResolveTestsAndLocations(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	tree := &Tree{Root: root, Blobs: map[string]string{"web/src/inventory.js": "b1", "web/test/inventory.test.js": "b2",
		"other/src/inventory.js": "b3"}}
	results := &testresult.Run{Tool: "vitest", Stderr: "global setup is slow: warning", Cases: []testresult.Case{
		{ID: "web/test/inventory.test.js::reserve::past stock", File: "web/test/inventory.test.js", Suite: []string{"reserve"}, Name: "past stock",
			Status: testresult.Pass, Stderr: "cannot reserve 7 items: only 3 left"},
		{ID: "web/test/inventory.test.js::refresh keeps the items", File: "web/test/inventory.test.js", Name: "refresh keeps the items",
			Status: testresult.Pass},
		{ID: "web/test/inventory.test.js::breaks", File: "web/test/inventory.test.js", Name: "breaks", Status: testresult.Fail,
			Stderr: "this is why it failed"},
	}}
	plan := &Plan{Tool: "vitest", LogRecords: func(*testresult.Run) []logged.Record {
		return []logged.Record{
			{Test: "web/test/inventory.test.js::breaks", Stream: logged.Stderr, Text: "also from the failing test"},
			{Test: "web/test/gone.test.js::x", Stream: logged.Stderr, Kind: logged.Warning, Text: "a test the results do not hold"},
		}
	}}
	output := "⎯⎯⎯⎯ Unhandled Rejection ⎯⎯⎯⎯⎯\nError: refresh failed for cache 42\n ❯ refresh src/inventory.js:17:18\n" +
		"This error originated in \"test/inventory.test.js\" test file. It doesn't mean the error was thrown inside the file itself.\n" +
		"The latest test that might've caused the error is \"refresh keeps the items\". It might mean one of the following:\n⎯⎯⎯⎯\n"
	env := Env{Root: root, Module: Module{Lang: "typescript", Dir: filepath.Join(root, "web"), Rel: "web"}, Level: Level{Logs: true}}
	entries, dropped := callLogs(env, plan, outcome{results: results, output: output}, tree)
	wantEq(t, "dropped", dropped, 0)
	wantEq(t, "entries", entries, []logged.Entry{
		{Test: logged.SuiteTest, Kind: logged.Warning, Signature: "a test the results do not hold", Sample: "a test the results do not hold", Count: 1},
		{Test: logged.SuiteTest, Kind: logged.Warning, Signature: "global setup is slow: warning", Sample: "global setup is slow: warning", Count: 1},
		{Test: "web/test/inventory.test.js::refresh keeps the items", Kind: logged.Swallowed,
			Signature: "Unhandled Rejection: Error: refresh failed for cache <n>", Sample: "Unhandled Rejection: Error: refresh failed for cache 42",
			File: "web/src/inventory.js", Line: 17, Count: 1},
		{Test: "web/test/inventory.test.js::reserve::past stock", Kind: logged.Error, Signature: "cannot reserve <n> items: only <n> left",
			Sample: "cannot reserve 7 items: only 3 left", Count: 1},
	})
	if got, _ := callLogs(env, plan, outcome{}, tree); got != nil {
		t.Errorf("no results, no logs: %v", got)
	}
}

func TestLogLocatorFindsTreeFilesOnly(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	tree := &Tree{Root: root, Blobs: map[string]string{"svc/src/ledger/accounts.py": "a", "svc/tests/test_a.py": "b",
		"lib/src/ledger/accounts.py": "c", "svc/main.go": "d"}}
	locate := logLocator(tree, "svc")
	for _, c := range []struct{ in, want string }{
		{filepath.Join(root, "svc", "main.go"), "svc/main.go"},             // absolute, inside the root
		{"file://" + filepath.Join(root, "svc", "main.go"), "svc/main.go"}, // a file URL
		{"tests/test_a.py", "svc/tests/test_a.py"},                         // relative to the project
		{"lib/src/ledger/accounts.py", "lib/src/ledger/accounts.py"},       // relative to the root
		{"accounts.py", "svc/src/ledger/accounts.py"},                      // a bare name: the project's of two
		{"ledger/accounts.py", "svc/src/ledger/accounts.py"},
		{"/usr/lib/python3.12/logging/__init__.py", ""}, // the runtime
		{"node_modules/x/index.js", ""},                 // not in the tree
		{"../outside.go", ""},
		{"", ""},
	} {
		wantEq(t, c.in, locate(c.in), c.want)
	}
}

func TestLoggedCountsCountSignaturesOnce(t *testing.T) {
	c := countLogs([]store.Log{{Test: "a", Kind: "error", Signature: "x", Count: 2}, {Test: "b", Kind: "error", Signature: "x", Count: 1},
		{Test: "a", Kind: "warning", Signature: "y", Count: 1}})
	wantEq(t, "counts", c, LoggedCounts{Errors: 1, Warnings: 1, Messages: 4})
	wantEq(t, "the measure line", c.String(), "logged in passing tests: 1 error, 1 warning, 0 swallowed (4 messages)")
	wantEq(t, "plural", LoggedCounts{}.String(), "logged in passing tests: 0 errors, 0 warnings, 0 swallowed (0 messages)")
}

// Each family's reporter keeps what passing tests logged when measure asks
// (Level.Logs); a mutant run's plan (Level{}) never captures any.
func TestFamiliesCaptureLogsOnlyWhenAsked(t *testing.T) {
	fakePythons(t, fullPython)
	root := discover.Resolve(t.TempDir())
	testutil.WriteFile(t, filepath.Join(root, "src", "shop", "price.py"), "def price():\n    return 1\n")
	inv := pytestInvocation(t, root, ".", "unit", "python", "-m", "pytest")
	logs := runner.Level{Coverage: true, Logs: true}
	argv, env := wrapStep(t, inv, logs, runner.Selection{})
	if !containsRun(argv, "-o", "junit_logging=all", "-o", "junit_log_passing_tests=true", "-p", "coderefinery_logs") {
		t.Errorf("pytest keeps captured output and loads the warnings plugin: %q", argv)
	}
	if !slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, "CODEREFINERY_LOGS=") }) ||
		!slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, "PYTHONPATH=") }) {
		t.Errorf("pytest's env names the plugin's output and its dir: %q", env)
	}
	p := prepared(t, inv, logs, runner.Selection{})
	plugin := filepath.Join(pytestFiles(inv).Dir, "coderefinery_logs.py")
	if raw, err := os.ReadFile(plugin); err != nil || !strings.Contains(string(raw), "def pytest_warning_recorded") {
		t.Errorf("Prepare installs the plugin: %v", err)
	}
	testutil.WriteFile(t, filepath.Join(filepath.Dir(inv.Results), "logs.jsonl"),
		`{"nodeid": "tests/test_a.py::test_x", "category": "DeprecationWarning", "message": "old", "filename": "/x/a.py", "lineno": 3}`+"\n"+
			`{"nodeid": "", "category": "PytestUnraisableExceptionWarning", "message": "Exception ignored in: <x>", "filename": "", "lineno": 0}`+"\n")
	wantEq(t, "the plugin's records", p.LogRecords(nil), []logged.Record{
		{Test: "tests/test_a.py::test_x", Stream: logged.Stderr, Kind: logged.Warning, Text: "DeprecationWarning: old", File: "/x/a.py", Line: 3},
		{Stream: logged.Stderr, Kind: logged.Swallowed, Text: "PytestUnraisableExceptionWarning: Exception ignored in: <x>"},
	})
	plain, _ := wrapStep(t, inv, runner.Level{Coverage: true}, runner.Selection{})
	if slices.Contains(plain, "junit_logging=all") || slices.Contains(plain, "coderefinery_logs") {
		t.Errorf("without Logs nothing is added: %q", plain)
	}
	fakePythons(t, `{"python": "3.8.0", "pytest": "5.4.3", "coverage": "7.0.0", "pytest_cov": "4.1.0", "pythonpath": "ok"}`)
	old := pytestInvocation(t, discover.Resolve(t.TempDir()), ".", "unit", "python", "-m", "pytest")
	if op := familyPlan(old, logs, runner.Selection{}); op.LogRecords != nil || !strings.Contains(op.Note, "pytest 5.4.3 captures none") {
		t.Errorf("pytest before 6.0: no capture, a note: %q", op.Note)
	}
	// a wrapper that sets its own PYTHONPATH would drop the plugin's dir: JUnit output only
	fakePythons(t, `{"python": "3.12.3", "pytest": "9.2.0", "coverage": "7.17.1", "pytest_cov": "7.0.0"}`)
	wrapped := pytestInvocation(t, discover.Resolve(t.TempDir()), ".", "unit", "python", "-m", "pytest")
	wp := familyPlan(wrapped, logs, runner.Selection{})
	if wp.LogRecords != nil || !strings.Contains(wp.Note, "does not see the run's PYTHONPATH") || slices.Contains(wp.Steps[0].Argv, "coderefinery_logs") ||
		!slices.Contains(wp.Steps[0].Argv, "junit_logging=all") {
		t.Errorf("no plugin, the JUnit output still: %q %q", wp.Note, wp.Steps[0].Argv)
	}

	wantEq(t, "nextest keeps passing tests' output", testrun.NextestJUnitConfig("p", "/r.xml", true),
		"[profile.\"p\"]\nfail-fast = false\n\n[profile.\"p\".junit]\npath = \"/r.xml\"\nstore-success-output = true\nstore-failure-output = true\n")
	wantEq(t, "nextest without logs", testrun.NextestJUnitConfig("p", "/r.xml", false),
		"[profile.\"p\"]\nfail-fast = false\n\n[profile.\"p\".junit]\npath = \"/r.xml\"\n")
	if opts := testrun.MochaReporter("/r.xml", true)[3]; !strings.HasSuffix(opts, ",outputs=true") {
		t.Errorf("mocha-junit-reporter keeps console output: %q", opts)
	}
}

func containsRun(list []string, run ...string) bool {
	for i := range list {
		if i+len(run) <= len(list) && slices.Equal(list[i:i+len(run)], run) {
			return true
		}
	}
	return false
}

// The Jest hook's lines name their test by file and Jest's full name; a
// console.warn is a warning, a console.error what its text says, a line
// outside a test the suite's.
func TestJestHookRecordsNameTheirTest(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	inv := runner.Invocation{Root: root, Dir: root, Results: filepath.Join(root, ".coderefinery", "work", "raw", "results.xml")}
	l := jestLogsOf(inv)
	if !strings.Contains(l.hook, string(filepath.Separator)+"node_modules"+string(filepath.Separator)) {
		t.Errorf("the hook lives under a node_modules dir (Jest's code frames skip it): %s", l.hook)
	}
	if err := l.install(); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(l.hook); err != nil || !strings.Contains(string(raw), `wrap("error")`) {
		t.Fatalf("install writes the hook: %v", err)
	}
	test := filepath.Join(root, "__tests__", "inv.test.js")
	testutil.WriteFile(t, filepath.Join(l.dir, "logs-11.jsonl"),
		`{"level":"error","file":"`+test+`","test":"reserve gives nothing","message":"cannot reserve 7","stack":"Error\n    at error (`+root+`/lib/inv.js:5:13)"}`+"\n"+
			`{"level":"warn","file":"`+test+`","test":"legacy total","message":"old","stack":""}`+"\n"+
			`{"level":"error","file":"`+test+`","test":"","message":"at load time","stack":""}`+"\n")
	results := &testresult.Run{Cases: []testresult.Case{
		{ID: "__tests__/inv.test.js::reserve::gives nothing", File: "__tests__/inv.test.js", Suite: []string{"reserve"}, Name: "gives nothing"},
		{ID: "__tests__/inv.test.js::legacy total", File: "__tests__/inv.test.js", Name: "legacy total"},
	}}
	got := l.records(inv)(results)
	wantEq(t, "records", got, []logged.Record{
		{Test: "__tests__/inv.test.js::reserve::gives nothing", Stream: logged.Stderr, Text: "cannot reserve 7",
			Trace: "Error\n    at error (" + root + "/lib/inv.js:5:13)"},
		{Test: "__tests__/inv.test.js::legacy total", Stream: logged.Stderr, Kind: logged.Warning, Text: "old"},
		{Test: logged.SuiteTest, Stream: logged.Stderr, Text: "at load time"},
	})
	if err := l.install(); err != nil {
		t.Fatal(err)
	}
	if again := l.records(inv)(results); len(again) != 0 {
		t.Errorf("install clears an earlier run's lines: %v", again)
	}
}
