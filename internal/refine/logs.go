package refine

// The logs section ("Logged errors", design-cli §2.4): what passing tests
// logged, as measure stored it per results run (internal/logged), grouped
// per project by kind and signature, each with its count, the tests that
// logged it and the source location the output named. One gate finding
// per group (findings.LoggedKey), so a signature new against the baseline
// fails the gates like a new survivor.

import (
	"fmt"
	"sort"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/logged"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// logRow is one stored log row with its suite and its test id as read.
type logRow struct {
	store.Log
	project, suite string
	test           string // as the snapshot reads it (" @<suite>" when shared)
}

// LoggedKind is the finding kind of a logged kind.
func LoggedKind(k logged.Kind) findings.Kind {
	switch k {
	case logged.Warning:
		return findings.LoggedWarning
	case logged.Swallowed:
		return findings.Swallowed
	}
	return findings.LoggedError
}

// loggedRank orders the kinds in the section: errors, swallowed failures,
// warnings.
var loggedRank = map[findings.Kind]int{findings.LoggedError: 0, findings.Swallowed: 1, findings.LoggedWarning: 2}

// LogEntry is one group of the logs section: a signature one project's
// passing tests logged.
type LogEntry struct {
	Key       findings.Key   `json:"key"`
	ID        findings.Short `json:"id"`
	Kind      string         `json:"kind"` // error, warning or swallowed
	Project   string         `json:"project"`
	Signature string         `json:"signature"`
	Sample    string         `json:"sample"`
	Count     int            `json:"count"`    // messages, every test and repeat
	Location  *Location      `json:"location"` // nil when the output named none
	Tests     []string       `json:"tests"`    // test ids as read; "(suite)" for output no test owns
	Suites    []string       `json:"suites"`   // "project suite"
}

// Location is a source file and line.
type Location struct {
	File string `json:"file"`
	Line int    `json:"line"`
}

func (l *Location) String() string {
	if l == nil {
		return "-"
	}
	if l.Line == 0 {
		return l.File
	}
	return fmt.Sprintf("%s:%d", l.File, l.Line)
}

// LogsJudged says whether a snapshot's runs judge the logs section: at
// least one usable results run, and every one captured logs (a results
// run of producer 2 or later). why is the reason when not.
func LogsJudged(runs []store.Run) (ok bool, why string) {
	var old []string
	results := 0
	for _, r := range runs {
		if r.Key.Layer != store.Results || !usable(r) {
			continue
		}
		results++
		if !store.LogsCaptured(r) {
			old = append(old, r.Module.Dir+" "+r.Suite.Name)
		}
	}
	switch {
	case results == 0:
		return false, "no results layer"
	case len(old) > 0:
		sort.Strings(old)
		return false, "measured before log capture: " + strings.Join(old, ", ")
	}
	return true, ""
}

// logs is the logs section.
func (j *judge) logs() error {
	if j.notJudged(Logs, "Logged errors") {
		return nil
	}
	d := j.d
	if len(d.logSuites) == 0 { // no results run captured logs
		j.res.NotJudged = append(j.res.NotJudged, report.Stale(findings.Refine, Logs, "measured before log capture", d.call, store.Results))
		j.res.Text = append(j.res.Text, report.Section{Name: Logs, Title: "Logged errors"})
		return nil
	}
	if len(d.uncaptured) > 0 {
		j.res.Notes = append(j.res.Notes, fmt.Sprintf("refine: logs: %s measured before log capture: their tests' logs are not judged (measure them again)",
			strings.Join(d.uncaptured, ", ")))
	}
	entries := j.logEntries()
	tb := report.NewTable("ID", "Kind", "Count", "Message", "Where", "Tests")
	counts := map[findings.Kind]int{}
	messages := 0
	for _, e := range entries {
		kind := LoggedKind(logged.Kind(e.Kind))
		counts[kind]++
		messages += e.Count
		f := findings.Finding{Key: e.Key, Over: true, Detail: detail(map[string]any{"kind": e.Kind, "project": e.Project,
			"signature": e.Signature, "sample": e.Sample, "count": e.Count, "location": e.Location, "tests": e.Tests, "suites": e.Suites})}
		if e.Location != nil {
			f.File, f.Line = e.Location.File, e.Location.Line
		}
		if err := j.add(f); err != nil {
			return err
		}
		j.extraFiles[f.Key] = append(j.extraFiles[f.Key], j.caseFiles(e.Tests)...)
		message := e.Sample
		if message == "" {
			message = e.Signature
		}
		j.row(tb, f.Key, nil, string(f.Key.Short()), e.Kind, fmt.Sprint(e.Count), truncate(message, 100), e.Location.String(),
			listed(e.Tests, 2))
	}
	summary := "none in passing tests"
	var lines []string
	if len(entries) > 0 {
		summary = fmt.Sprintf("%d %s in passing tests: %d %s, %d swallowed, %d %s (%d %s)", len(entries),
			plural(len(entries), "signature", "signatures"), counts[findings.LoggedError], plural(counts[findings.LoggedError], "error", "errors"),
			counts[findings.Swallowed], counts[findings.LoggedWarning], plural(counts[findings.LoggedWarning], "warning", "warnings"),
			messages, plural(messages, "message", "messages"))
		lines = []string{"Each is a problem a green test hides: fix the code that logs it; or, when the test means it, assert on the log " +
			"and silence it in the test; or accept it: coderefinery decide accept ID --why \"<reason>\""}
	}
	if entries == nil {
		entries = []LogEntry{}
	}
	j.res.Sections[Logs] = map[string]any{"signatures": len(entries), "errors": counts[findings.LoggedError],
		"warnings": counts[findings.LoggedWarning], "swallowed": counts[findings.Swallowed], "messages": messages, "entries": entries}
	j.res.Text = append(j.res.Text, report.Section{Name: Logs, Title: "Logged errors", Summary: summary, Table: tb, Lines: lines})
	return nil
}

// logEntries groups the stored rows by (project, kind, signature): counts
// summed, tests and suites listed once, the first sample and location in
// test order kept; errors first, then swallowed failures, then warnings,
// each by count (most first), project and signature.
func (j *judge) logEntries() []LogEntry {
	d := j.d
	rows := append([]logRow(nil), d.logs...)
	sort.SliceStable(rows, func(a, b int) bool { return rows[a].test < rows[b].test })
	at := map[findings.Key]int{}
	var out []LogEntry
	for _, r := range rows {
		key := findings.LoggedKey(LoggedKind(logged.Kind(r.Kind)), r.project, r.Signature)
		i, ok := at[key]
		if !ok {
			i = len(out)
			at[key] = i
			out = append(out, LogEntry{Key: key, ID: key.Short(), Kind: r.Kind, Project: r.project, Signature: r.Signature,
				Tests: []string{}, Suites: []string{}})
		}
		e := &out[i]
		e.Count += r.Count
		if e.Sample == "" {
			e.Sample = r.Sample
		}
		if e.Location == nil && r.File != "" {
			e.Location = &Location{File: r.File, Line: r.Line}
		}
		test := r.test
		if test == logged.SuiteTest && len(d.logSuites[r.project]) > 1 {
			test = store.TestIDWithSuite(test, r.suite)
		}
		if !contains(e.Tests, test) {
			e.Tests = append(e.Tests, test)
		}
		if s := r.project + " " + r.suite; !contains(e.Suites, s) {
			e.Suites = append(e.Suites, s)
		}
	}
	for i := range out {
		sort.Strings(out[i].Suites)
	}
	sort.SliceStable(out, func(a, b int) bool {
		x, y := out[a], out[b]
		kx, ky := loggedRank[LoggedKind(logged.Kind(x.Kind))], loggedRank[LoggedKind(logged.Kind(y.Kind))]
		switch {
		case kx != ky:
			return kx < ky
		case x.Count != y.Count:
			return x.Count > y.Count
		case x.Project != y.Project:
			return x.Project < y.Project
		}
		return x.Signature < y.Signature
	})
	return out
}

// listed is the first n items, then "+K more".
func listed(items []string, n int) string {
	if len(items) <= n {
		return strings.Join(items, ", ")
	}
	return strings.Join(items[:n], ", ") + fmt.Sprintf(" +%d more", len(items)-n)
}

// truncate is s at most n runes, "…" ending a cut one.
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
