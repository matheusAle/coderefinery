package logged

import (
	"reflect"
	"strings"
	"testing"
)

func eq(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got  %#v\n want %#v", what, got, want)
	}
}

// project is a locator over a fixed set of repo files: a path resolves
// when it is one of them, or ends with "/" + one of them (absolute paths,
// a pytest record's bare file name).
func project(files ...string) Locate {
	return func(p string) string {
		for _, f := range files {
			if p == f || strings.HasSuffix(p, "/"+f) || strings.HasSuffix(f, "/"+p) {
				return f
			}
		}
		return ""
	}
}

func TestSignatureStripsWhatChangesBetweenTwoLogs(t *testing.T) {
	cases := []struct{ in, want string }{
		{"cannot reserve 7 items: only 3 left", "cannot reserve <n> items: only <n> left"},
		{"2026/12/25 12:20:58 cannot ship 4: only 1 in stock", "cannot ship <n>: only <n> in stock"},
		{"ERROR    ledger:accounts.py:11 withdrawal of 30 refused: balance is 10", "withdrawal of <n> refused: balance is <n>"},
		{"time=2026-12-25T12:00:00.123Z level=ERROR msg=\"db down\" id=7f3a9c21", `msg="db down" id=<hex>`},
		{"open /tmp/TestX123/abc/cfg.json: no such file", "open <path>: no such file"},
		{"cache 0xdeadbeef at src/cache/store.js:17:9 for 123e4567-e89b-12d3-a456-426614174000",
			"cache <hex> at <path> for <uuid>"},
		{"panic: not an amount: ParseIntError { kind: InvalidDigit }", "panic: not an amount: ParseIntError { kind: InvalidDigit }"},
		{"   ", "(empty)"},
	}
	for _, c := range cases {
		eq(t, c.in, Signature(c.in), c.want)
	}
	if a, b := Signature("user 12 failed after 3.5s"), Signature("user 977 failed after 0.25s"); a != b {
		t.Errorf("two logs of one problem sign alike: %q vs %q", a, b)
	}
	long := Signature(strings.Repeat("word ", 100))
	eq(t, "a long message is capped", len([]rune(long)), MaxSignature)
}

func TestStderrMessagesAreErrorsUnlessTheyReadAsWarnings(t *testing.T) {
	ms := Messages(Record{Stream: Stderr, Text: "cannot reserve 7 items: only 3 left\n\nlegacyTotal is deprecated: use total()\n"})
	eq(t, "kinds and signatures", kindsOf(ms), []string{
		"error cannot reserve <n> items: only <n> left",
		"warning legacyTotal is deprecated: use total()",
	})
	eq(t, "samples are the lines as logged", []string{ms[0].Sample, ms[1].Sample},
		[]string{"cannot reserve 7 items: only 3 left", "legacyTotal is deprecated: use total()"})
}

// React's development warnings are warnings whether they carry React 18's
// "Warning:" prefix or reach console.error bare (React 19).
func TestReactWarningsAreWarnings(t *testing.T) {
	ms := Messages(Record{Stream: Stderr, Text: "An update to Cart inside a test was not wrapped in act(...).\n\n" +
		"Warning: Each child in a list should have a unique \"key\" prop.\n\n" +
		"Each child in a list should have a unique \"key\" prop. Check the render method of `List`.\n"})
	eq(t, "kinds", kindsOf(ms), []string{
		"warning An update to Cart inside a test was not wrapped in act(...).",
		"warning Each child in a list should have a unique \"key\" prop.",
		"warning Each child in a list should have a unique \"key\" prop. Check the render method of `List`.",
	})
}

func TestStdoutCountsOnlyWhatSaysWhatItIs(t *testing.T) {
	ms := Messages(Record{Stream: Stdout, Text: "running 1 test\ntest tests::x ... ok\nrecovered 3 records from the cache\n" +
		"[2026-12-25T12:00:00Z WARN  ledger] retrying\nINFO ready\nerror: lost the lock\n"})
	eq(t, "plain lines and info are left out", kindsOf(ms), []string{
		"warning ledger] retrying", // the level and its time go, the logger stays
		"error lost the lock",
	})
}

func TestGoOutputKeepsTheLogPackageAndWarningsAndRecoveredPanics(t *testing.T) {
	out := "2026/12/25 12:20:58 cannot ship 4: only 1 in stock\n" +
		"    orders_test.go:18: note: rounding down\n" +
		"warning: Discount is deprecated, use Promo\n" +
		"plain stdout line\n" +
		"2026/12/25 12:20:58 recovered: index 3 out of range\n"
	ms := Messages(Record{Stream: Mixed, Text: out})
	eq(t, "go test -json output", kindsOf(ms), []string{
		"error cannot ship <n>: only <n> in stock",
		"warning Discount is deprecated, use Promo",
		"swallowed recovered: index <n> out of range",
	})
	loc := project("orders/orders_test.go")
	tlog := Messages(Record{Stream: Mixed, Text: "    orders_test.go:12: warning: slow path taken"})
	eq(t, "a t.Log warning", kindsOf(tlog), []string{"warning slow path taken"})
	f, l := tlog[0].locate(Record{}, loc)
	eq(t, "a t.Log line names its file", []any{f, l}, []any{"orders/orders_test.go", 12})
}

func TestPytestSectionsSplitLogRecordsFromOutput(t *testing.T) {
	out := "--------------------------------- Captured Log ---------------------------------\n" +
		"ERROR    ledger:accounts.py:25 bad amount '12x'\n" +
		"Traceback (most recent call last):\n" +
		"  File \"/repo/src/ledger/accounts.py\", line 23, in parse_amount\n" +
		"    return int(text)\n" +
		"ValueError: invalid literal for int() with base 10: '12x'\n" +
		"INFO     ledger:accounts.py:9 opened\n" +
		"WARNING  ledger:accounts.py:30 slow ledger\n" +
		"--------------------------------- Captured Out ---------------------------------\n" +
		"hello\n"
	recs := Captured("pytest", "tests/test_a.py::test_x", out, "--------- Captured Err ---------\nboom\n")
	entries, dropped := Collect(recs, project("src/ledger/accounts.py"))
	eq(t, "dropped", dropped, 0)
	eq(t, "a logged exception is swallowed, a warning record a warning, stderr an error; info and stdout are left out",
		entries, []Entry{
			{Test: "tests/test_a.py::test_x", Kind: Error, Signature: "boom", Sample: "boom", Count: 1},
			{Test: "tests/test_a.py::test_x", Kind: Warning, Signature: "slow ledger", Sample: "WARNING ledger:accounts.py:30 slow ledger",
				File: "src/ledger/accounts.py", Line: 30, Count: 1},
			{Test: "tests/test_a.py::test_x", Kind: Swallowed, Signature: "bad amount '<n>x'", Sample: "ERROR ledger:accounts.py:25 bad amount '12x'",
				File: "src/ledger/accounts.py", Line: 25, Count: 1},
		})
}

func TestRustPanicIsSwallowedWithItsMessageAndLocation(t *testing.T) {
	stderr := "\nthread 'tests::bad_amount_is_zero' (72332758) panicked at src/lib.rs:18:18:\n" +
		"not an amount: ParseIntError { kind: InvalidDigit }\n" +
		"note: run with `RUST_BACKTRACE=1` environment variable to display a backtrace\n"
	entries, _ := Collect(Captured("nextest", "src/lib.rs::tests::bad_amount_is_zero", "running 1 test\n", stderr), project("src/lib.rs"))
	eq(t, "one swallowed entry", entries, []Entry{{Test: "src/lib.rs::tests::bad_amount_is_zero", Kind: Swallowed,
		Signature: "panic: not an amount: ParseIntError { kind: InvalidDigit }",
		Sample:    "thread 'tests::bad_amount_is_zero' (72332758) panicked at src/lib.rs:18:18: not an amount: ParseIntError { kind: InvalidDigit }",
		File:      "src/lib.rs", Line: 18, Count: 1}})
}

func TestJavaLoggingAndStackTraces(t *testing.T) {
	stderr := "Dec 25, 2026 9:00:00 AM com.shop.Cart add\n" +
		"SEVERE: cart 42 is full\n" +
		"Dec 25, 2026 9:00:01 AM com.shop.Cart add\n" +
		"INFO: added 3\n" +
		"java.lang.IllegalStateException: closed\n" +
		"\tat com.shop.Store.read(Store.java:31)\n" +
		"\tat com.shop.CartTest.reads(CartTest.java:12)\n"
	entries, _ := Collect([]Record{{Test: "CartTest::reads", Stream: Stderr, Text: stderr}},
		project("src/main/java/com/shop/Store.java"))
	eq(t, "SEVERE is an error, INFO is left out, a stack trace is a swallowed exception", entries, []Entry{
		{Test: "CartTest::reads", Kind: Error, Signature: "cart <n> is full", Sample: "SEVERE: cart 42 is full", Count: 1},
		{Test: "CartTest::reads", Kind: Swallowed, Signature: "java.lang.IllegalStateException: closed",
			Sample: "java.lang.IllegalStateException: closed", File: "src/main/java/com/shop/Store.java", Line: 31, Count: 1},
	})
}

func TestCollectFoldsRepeatsAndCapsWhatATestStores(t *testing.T) {
	var recs []Record
	for i := 0; i < 3; i++ {
		recs = append(recs, Record{Test: "a::t", Stream: Stderr, Text: "retry " + strings.Repeat("9", i+1) + " failed"})
	}
	recs = append(recs, Record{Stream: Stderr, Kind: Warning, Text: "global setup is slow"})
	entries, _ := Collect(recs, nil)
	eq(t, "repeats fold into one count; a record with no test is the suite's", entries, []Entry{
		{Test: SuiteTest, Kind: Warning, Signature: "global setup is slow", Sample: "global setup is slow", Count: 1},
		{Test: "a::t", Kind: Error, Signature: "retry <n> failed", Sample: "retry 9 failed", Count: 3},
	})

	var many []string
	for i := 0; i < MaxEntries+5; i++ {
		many = append(many, "error kind "+strings.Repeat("x", i%26+1)+strings.Repeat("y", i/26+1)+" "+strings.Repeat("z", 90))
	}
	entries, dropped := Collect([]Record{{Test: "a::loud", Stream: Stderr, Text: strings.Join(many, "\n")}}, nil)
	eq(t, "entries per test are capped, the rest counted as dropped", []int{len(entries), dropped}, []int{MaxEntries, 5})
	text := 0
	for _, e := range entries {
		text += len(e.Sample)
	}
	if text > MaxPerTest {
		t.Errorf("samples of one test hold %d bytes, more than %d", text, MaxPerTest)
	}
	if entries[len(entries)-1].Sample != "" || entries[len(entries)-1].Count != 1 {
		t.Errorf("past the text cap an entry keeps its count and no sample: %+v", entries[len(entries)-1])
	}
}

func TestProcessReadsVitestUnhandledErrors(t *testing.T) {
	out := "stderr | test/inventory.test.js > legacy total sums\nlegacyTotal is deprecated\n\n" +
		"⎯⎯⎯⎯⎯⎯ Unhandled Errors ⎯⎯⎯⎯⎯⎯\n\nVitest caught 1 unhandled error during the test run.\n\n" +
		"⎯⎯⎯⎯ Unhandled Rejection ⎯⎯⎯⎯⎯\n" +
		"Error: refresh failed for cache 42\n" +
		" ❯ refresh src/inventory.js:17:18\n" +
		"     17|   Promise.reject(new Error(`refresh failed for cache ${cache.id}`));\n" +
		" ❯ ../node_modules/@vitest/runner/dist/chunk-hooks.js:155:11\n" +
		"\nThis error originated in \"test/inventory.test.js\" test file. It doesn't mean the error was thrown inside the file itself, but while it was running.\n" +
		"The latest test that might've caused the error is \"refresh keeps the items\". It might mean one of the following:\n" +
		"⎯⎯⎯⎯⎯⎯⎯⎯⎯⎯⎯⎯⎯\n"
	recs := Process("vitest", out)
	eq(t, "one swallowed record naming its test loosely", len(recs), 1)
	eq(t, "the record", []any{recs[0].Kind, recs[0].Text, recs[0].Hint}, []any{Swallowed, "Unhandled Rejection: Error: refresh failed for cache 42",
		Hint{File: "test/inventory.test.js", Name: "refresh keeps the items"}})
	entries, _ := Collect(recs, project("src/inventory.js"))
	eq(t, "located at the first project frame", []any{entries[0].Signature, entries[0].File, entries[0].Line},
		[]any{"Unhandled Rejection: Error: refresh failed for cache <n>", "src/inventory.js", 17})
}

func TestProcessReadsJestNodeAndNextestReports(t *testing.T) {
	out := "Jest has detected the following 1 open handle potentially keeping Jest from exiting:\n\n" +
		"  ●  Timeout\n\n      3 | test(\"waits\", () => {\n    > 4 |   setTimeout(() => {}, 100000);\n\n" +
		"      at Object.<anonymous> (__tests__/wait.test.js:4:3)\n\n" +
		"Cannot log after tests are done. Did you forget to wait for something async in your test?\n" +
		"    Attempted to log \"late 5\".\n" +
		"(node:4242) [DEP0040] DeprecationWarning: The `punycode` module is deprecated.\n" +
		"(node:4242) UnhandledPromiseRejectionWarning: Error: gone\n" +
		"        LEAK [   0.107s] (1/3) ledger tests::spawns\n"
	recs := Process("jest", out)
	entries, _ := Collect(recs, project("__tests__/wait.test.js"))
	var got []string
	for _, e := range entries {
		got = append(got, string(e.Kind)+" "+e.Signature+" @"+e.File)
	}
	eq(t, "jest and node reports (nextest's only under nextest)", got, []string{
		"warning DeprecationWarning: The `punycode` module is deprecated. @",
		"swallowed Cannot log after tests are done. Did you forget to wait for something async in your test? Attempted to log \"late <n>\". @",
		"swallowed UnhandledPromiseRejectionWarning: Error: gone @",
		"swallowed open handle: Timeout @__tests__/wait.test.js",
	})
	leak := Process("nextest", out)
	eq(t, "nextest's leaky test", []any{leak[len(leak)-1].Kind, leak[len(leak)-1].Hint.Name}, []any{Swallowed, "tests::spawns"})
}

func kindsOf(ms []Message) []string {
	var out []string
	for _, m := range ms {
		out = append(out, string(m.Kind)+" "+m.Signature)
	}
	return out
}
