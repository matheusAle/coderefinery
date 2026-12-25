package refine

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/decisions"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

func eqv(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got  %#v\n want %#v", what, got, want)
	}
}

// loggedWorld is algo's tests with what they logged: TestMatch and
// TestShort log the same error with other numbers, TestShort swallows a
// panic, the suite's setup warns, and TestFlakyPath, which failed, logged
// an error no one should see here (measure keeps passing tests only; the
// row is there to prove refine does not filter by itself).
func loggedWorld(t *testing.T) *world {
	w := newWorld(t)
	m := algoMeasured()
	m.mutants = nil
	m.logs = []store.Log{
		{Test: "(suite)", Kind: "warning", Signature: "config <path> is deprecated", Sample: "config /tmp/x.toml is deprecated", Count: 1},
		{Test: pkg + "TestMatch", Kind: "error", Signature: "cannot match <n> bytes", Sample: "cannot match 3 bytes", File: "algo/algo.go",
			Line: 5, Count: 2},
		{Test: pkg + "TestShort", Kind: "error", Signature: "cannot match <n> bytes", Sample: "cannot match 9 bytes", Count: 1},
		{Test: pkg + "TestShort", Kind: "swallowed", Signature: "recovered: index out of range", Sample: "recovered: index out of range",
			File: "algo/algo.go", Line: 6, Count: 1},
	}
	w.store(t, m)
	return w
}

func TestLogsSectionGroupsWhatPassingTestsLoggedBySignature(t *testing.T) {
	w := loggedWorld(t)
	res := run(t, w, func(o *Options) { o.Only = map[string]bool{Logs: true} })
	var got []string
	for _, f := range res.Findings {
		got = append(got, string(f.Key)+" "+string(f.Severity)+" "+f.File)
	}
	eqv(t, "one gate finding per (project, kind, signature), worst first", got, []string{
		"logged-error:.#cannot match <n> bytes gate algo/algo.go",
		"logged-warning:.#config <path> is deprecated gate ",
		"swallowed:.#recovered: index out of range gate algo/algo.go",
	})
	eqv(t, "an error and a swallowed failure exit 3", res.Exit, report.ExitGate)

	raw, err := json.Marshal(res.Sections[Logs])
	if err != nil {
		t.Fatal(err)
	}
	var sec struct {
		Signatures, Errors, Warnings, Swallowed, Messages int
		Entries                                           []LogEntry
	}
	if err := json.Unmarshal(raw, &sec); err != nil {
		t.Fatal(err)
	}
	eqv(t, "the section's counts", []int{sec.Signatures, sec.Errors, sec.Warnings, sec.Swallowed, sec.Messages}, []int{3, 1, 1, 1, 5})
	first := sec.Entries[0]
	eqv(t, "the error: both tests, every message, the first sample and location", first, LogEntry{
		Key: "logged-error:.#cannot match <n> bytes", ID: findings.Key("logged-error:.#cannot match <n> bytes").Short(), Kind: "error",
		Project: ".", Signature: "cannot match <n> bytes", Sample: "cannot match 3 bytes", Count: 3,
		Location: &Location{File: "algo/algo.go", Line: 5}, Tests: []string{pkg + "TestMatch", pkg + "TestShort"}, Suites: []string{". test"}})
	eqv(t, "kinds in order: errors, swallowed, warnings", []string{sec.Entries[0].Kind, sec.Entries[1].Kind, sec.Entries[2].Kind},
		[]string{"error", "swallowed", "warning"})
	eqv(t, "output no test owns is the suite's", sec.Entries[2].Tests, []string{"(suite)"})

	var out bytes.Buffer
	report.Text{Sections: res.Text, NotJudged: res.NotJudged}.Write(&out)
	text := out.String()
	for _, want := range []string{
		"Logged errors: 3 signatures in passing tests: 1 error, 1 swallowed, 1 warning (5 messages)",
		"cannot match 3 bytes", "algo/algo.go:5", pkg + "TestMatch, " + pkg + "TestShort",
		"coderefinery decide accept ID --why",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}

	// the findings are the snapshot's: what gates and decide read
	s, err := store.Open(w.ctx, w.root, store.Options{Tool: "vtest"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	snaps, err := s.Snapshots(w.ctx)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := s.Findings(w.ctx, snaps[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	eqv(t, "stored with the refine layer", len(stored), 3)
}

// gates.findings.<kind> = warn lists a kind and never makes refine exit 3:
// by default warnings warn, errors and swallowed failures fail.
func TestLogsExitFollowsEachKindsRule(t *testing.T) {
	w := loggedWorld(t)
	warn := run(t, w, func(o *Options) {
		o.Only = map[string]bool{Logs: true}
		o.Config.Gates.Findings.LoggedError, o.Config.Gates.Findings.Swallowed = config.Warn, config.Warn
	})
	eqv(t, "every kind warns: exit 0, findings still listed", []any{warn.Exit, len(warn.Findings)}, []any{report.ExitOK, 3})

	// accepting the error and the swallowed failure leaves the warning, which warns
	s, err := store.Open(w.ctx, w.root, store.Options{Tool: "vtest"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decisions.Accept(w.ctx, s, time.Now(), decisions.Request{Who: "dev", Why: "logged on purpose",
		Keys: []findings.Key{"logged-error:.#cannot match <n> bytes", "swallowed:.#recovered: index out of range"}}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	res := run(t, w, func(o *Options) { o.Only = map[string]bool{Logs: true} })
	var accepted []string
	for _, f := range res.Findings {
		if f.Status == findings.Accepted {
			accepted = append(accepted, string(f.Kind))
		}
	}
	eqv(t, "accepted kinds", accepted, []string{"logged-error", "swallowed"})
	eqv(t, "what is left warns", res.Exit, report.ExitOK)
}

// A results run measured before log capture holds no logs, which is not
// "nothing logged": the section is not judged and says how to fix it.
func TestLogsAreNotJudgedOnResultsMeasuredBeforeCapture(t *testing.T) {
	w := newWorld(t)
	m := algoMeasured()
	m.mutants, m.producer = nil, 1
	w.store(t, m)
	res := run(t, w, func(o *Options) { o.Only = map[string]bool{Logs: true} })
	eqv(t, "not judged", res.NotJudged, []report.NotJudged{{Layer: findings.Refine, Section: Logs, Missing: []store.Layer{store.Results},
		Stale: true, Reason: "stale results (measured before log capture): run coderefinery measure --project . --suite test -- <command>"}})
	eqv(t, "--only logs requires it", res.Exit, report.ExitNotJudged)
	ok, why := LogsJudged([]store.Run{{Key: store.RunKey{Layer: store.Results, Producer: 1}, Module: store.Module{Dir: "."},
		Suite: store.Suite{Name: "unit"}, Status: store.RunOK}})
	eqv(t, "LogsJudged says why", []any{ok, why}, []any{false, "measured before log capture: . unit"})
	ok, why = LogsJudged(nil)
	eqv(t, "smoke: no results run", []any{ok, why}, []any{false, "no results layer"})
}
