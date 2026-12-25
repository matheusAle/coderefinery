// Package logged is what tests logged while they passed (docs/design-cli.md
// §2.4, "Logged errors"): the errors, warnings and swallowed failures a
// green run hides. measure hands it the output its runners captured per
// test (JUnit <system-out>/<system-err>, go test -json output events,
// pytest's captured log and recorded warnings, the Jest console hook) and
// the runner's own output (Vitest's unhandled errors, Jest's open
// handles); it splits that text into messages, classifies each as an
// error, a warning or a swallowed failure, names it by a signature free of
// numbers, paths, hex and timestamps, finds the source location the output
// names, and folds the messages per (test, kind, signature) with a count.
//
// The package is stdlib-only and imports nothing internal.
package logged

import (
	"sort"
	"strings"
	"unicode/utf8"
)

// Kind is what a logged message is.
type Kind string

// The kinds, in report order.
const (
	Error     Kind = "error"     // a message logged at error level, or anything a test wrote to stderr
	Warning   Kind = "warning"   // a warning: console.warn, a Python warning, a deprecation
	Swallowed Kind = "swallowed" // a failure that did not fail the test: an unhandled rejection, a caught panic, a logged exception, a leak
)

// Kinds is every kind in report order.
var Kinds = []Kind{Error, Warning, Swallowed}

// SuiteTest is the test of output no single test owns: suite setup, a
// module's top level, the runner's own report.
const SuiteTest = "(suite)"

// Stream says how a record's text reads.
type Stream int

// Streams.
const (
	// Stdout is plain standard output: only a line that says what it is (a
	// level, a warning, an error prefix) counts.
	Stdout Stream = iota
	// Stderr is standard error: every message counts, an error unless it
	// reads as a warning or a lower level.
	Stderr
	// Mixed is stdout and stderr interleaved (go test -json): like Stdout,
	// plus the log package's timestamped lines, which go to stderr.
	Mixed
	// Log is captured log records (pytest's "Captured Log"): a record's
	// level decides.
	Log
)

// Record is one piece of captured output.
type Record struct {
	Test   string // canonical test id; "" or SuiteTest: the suite
	Stream Stream
	// Kind is the kind the source states (console.warn, a Python warning's
	// category); "" means the text decides.
	Kind Kind
	Text string
	// File and Line are a location the source states (a Python warning's
	// filename and lineno); Trace is a stack the source captured beside the
	// text (the Jest hook's), read for locations only.
	File  string
	Line  int
	Trace string
	// Hint names the test when the source names it only loosely (Vitest's
	// "originated in" file and "latest test"): the caller resolves it.
	Hint Hint
}

// Hint is a loosely named test: its file (relative to the runner's
// directory) and its name.
type Hint struct {
	File string
	Name string
}

// Entry is one signature a test logged, with how many times.
type Entry struct {
	Test      string `json:"test"`
	Kind      Kind   `json:"kind"`
	Signature string `json:"signature"`
	Sample    string `json:"sample"`         // the first message as logged, at most MaxSample bytes
	File      string `json:"file,omitempty"` // repo-relative source location, "" when the output names none
	Line      int    `json:"line,omitempty"`
	Count     int    `json:"count"`
}

// Caps: what is scanned and stored per test, so a test that logs megabytes
// never bloats the store.
const (
	MaxScan    = 64 << 10 // bytes of one record's text read
	MaxSample  = 240      // bytes of an entry's sample
	MaxPerTest = 8 << 10  // bytes of samples stored per test; past it entries keep their counts with an empty sample
	MaxEntries = 100      // entries per test; past it the messages are dropped (Collect's dropped count)
)

// Locate maps a path a message names onto a repo-relative file of the
// project ("" when it is none: a dependency, the runtime, a missing file).
type Locate func(path string) string

// Collect turns records into entries folded per (test, kind, signature),
// in test, kind, signature order. dropped counts the messages past
// MaxEntries of their test.
func Collect(records []Record, locate Locate) (entries []Entry, dropped int) {
	type key struct {
		test, kind, sig string
	}
	at := map[key]int{}
	perTest := map[string]int{}
	textOf := map[string]int{}
	for _, r := range records {
		test := r.Test
		if test == "" {
			test = SuiteTest
		}
		for _, m := range Messages(r) {
			k := key{test, string(m.Kind), m.Signature}
			if i, ok := at[k]; ok {
				entries[i].Count++
				continue
			}
			if perTest[test] >= MaxEntries {
				dropped++
				continue
			}
			perTest[test]++
			e := Entry{Test: test, Kind: m.Kind, Signature: m.Signature, Count: 1}
			if textOf[test]+len(m.Sample) <= MaxPerTest {
				e.Sample = m.Sample
				textOf[test] += len(m.Sample)
			}
			e.File, e.Line = m.locate(r, locate)
			at[k] = len(entries)
			entries = append(entries, e)
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.Test != b.Test {
			return a.Test < b.Test
		}
		if a.Kind != b.Kind {
			return kindRank(a.Kind) < kindRank(b.Kind)
		}
		return a.Signature < b.Signature
	})
	return entries, dropped
}

func kindRank(k Kind) int {
	for i, x := range Kinds {
		if x == k {
			return i
		}
	}
	return len(Kinds)
}

// Message is one classified message of a record.
type Message struct {
	Kind      Kind
	Signature string
	Sample    string
	lines     []string // the message's lines, for its location
}

// Messages splits a record's text into messages and keeps those that are
// an error, a warning or a swallowed failure.
func Messages(r Record) []Message {
	text := r.Text
	if len(text) > MaxScan {
		text = cut(text, MaxScan)
	}
	var out []Message
	for _, b := range blocks(stripANSI(text), r.Stream) {
		kind, ok := classify(b, r.Stream, r.Kind)
		if !ok {
			continue
		}
		msg := b.message()
		out = append(out, Message{Kind: kind, Signature: Signature(msg), Sample: cut(oneLine(b.sample()), MaxSample), lines: b.lines})
	}
	return out
}

// cut is s at most n bytes, UTF-8 kept whole.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
