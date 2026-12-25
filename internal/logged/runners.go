package logged

// What each runner captures, read into records: a test case's captured
// output (Captured) and the runner's own report of failures no test
// owns (Process).

import (
	"regexp"
	"strings"
)

// pytestSection is a header of pytest's JUnit captured output
// (junit_logging): "----- Captured Log -----", "----- Captured stdout call -----".
var pytestSection = regexp.MustCompile(`(?i)^-{3,} Captured (log|out|err|stdout|stderr)\b[^-]*-{3,}$`)

// Captured is a test case's captured output as records: pytest's
// sections (its log records, stdout and stderr), go test's interleaved
// output, any other runner's stdout and stderr.
func Captured(tool, test, stdout, stderr string) []Record {
	var out []Record
	add := func(stream Stream, text string) {
		if strings.TrimSpace(text) != "" {
			out = append(out, Record{Test: test, Stream: stream, Text: text})
		}
	}
	switch tool {
	case "go":
		add(Mixed, stdout+"\n"+stderr)
		return out
	case "pytest":
		for _, part := range []struct {
			text   string
			stream Stream
		}{{stdout, Stdout}, {stderr, Stderr}} {
			stream := part.stream
			var cur []string
			flush := func() {
				add(stream, strings.Join(cur, "\n"))
				cur = nil
			}
			for _, l := range strings.Split(part.text, "\n") {
				if m := pytestSection.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
					flush()
					switch strings.ToLower(m[1]) {
					case "log":
						stream = Log
					case "err", "stderr":
						stream = Stderr
					default:
						stream = Stdout
					}
					continue
				}
				cur = append(cur, l)
			}
			flush()
		}
		return out
	}
	add(Stdout, stdout)
	add(Stderr, stderr)
	return out
}

var (
	vitestHeader  = regexp.MustCompile(`^⎯+ (Unhandled Rejection|Unhandled Error|Uncaught Exception) ⎯+$`)
	vitestOrigin  = regexp.MustCompile(`^This error originated in "([^"]+)" test file`)
	vitestLatest  = regexp.MustCompile(`^The latest test that might've caused the error is "(.+)"\. It might mean`)
	jestHandles   = regexp.MustCompile(`^Jest has detected the following \d+ open handles? potentially keeping Jest from exiting`)
	jestHandle    = regexp.MustCompile(`^\s*●\s+(.+)$`)
	jestAfterDone = regexp.MustCompile(`^\s*Cannot log after tests are done`)
	jestWorker    = regexp.MustCompile(`^\s*A worker process has failed to exit gracefully|^Jest did not exit one second after the test run has completed`)
	nodeWarning   = regexp.MustCompile(`^\(node:\d+\) (?:\[[\w-]+\] )?(\w*Warning): (.*)$`)
	nextestLeak   = regexp.MustCompile(`^\s*LEAK(?:-FAIL)? \[\s*[\d.]+s\] (?:\(\s*\d+/\d+\) )?\S+ (\S+)\s*$`)
)

// Process is what a runner reported about the whole run in its own output
// (output: the run's stdout and stderr as it printed them): Vitest's
// unhandled errors (with the test file and the latest test it names),
// Jest's open handles, logs after the tests ended and workers that did not
// exit, Node's process warnings, nextest's leaky tests. Messages a runner
// prints per test (console output, captured logs) are the reports' and
// are not read here.
func Process(tool, output string) []Record {
	lines := strings.Split(strings.ReplaceAll(stripANSI(output), "\r\n", "\n"), "\n")
	var out []Record
	for i := 0; i < len(lines); i++ {
		l := strings.TrimRight(lines[i], " \t")
		switch {
		case vitestHeader.MatchString(l):
			r, next := vitestSection(lines, i)
			out = append(out, r)
			i = next - 1
		case jestHandles.MatchString(l):
			rs, next := jestOpenHandles(lines, i+1)
			out = append(out, rs...)
			i = next - 1
		case jestAfterDone.MatchString(l):
			text := strings.TrimSpace(l)
			if i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != "" {
				text += " " + strings.TrimSpace(lines[i+1])
			}
			out = append(out, Record{Stream: Stderr, Kind: Swallowed, Text: text})
		case jestWorker.MatchString(l):
			out = append(out, Record{Stream: Stderr, Kind: Swallowed, Text: strings.TrimSpace(l)})
		case nodeWarning.MatchString(l):
			m := nodeWarning.FindStringSubmatch(l)
			kind := Warning
			if strings.Contains(m[1], "Rejection") {
				kind = Swallowed
			}
			out = append(out, Record{Stream: Stderr, Kind: kind, Text: m[1] + ": " + m[2]})
		case tool == "nextest" && nextestLeak.MatchString(l):
			m := nextestLeak.FindStringSubmatch(l)
			out = append(out, Record{Stream: Stderr, Kind: Swallowed, Hint: Hint{Name: m[1]},
				Text: "leaked handles: the test's process left a handle open after it ended (nextest LEAK)"})
		}
	}
	return out
}

// vitestSection reads one of Vitest's unhandled-error sections from its
// header at i: the error's first line, its frames, the test file it
// originated in and the latest test that ran. next is the line after it.
func vitestSection(lines []string, i int) (Record, int) {
	what := vitestHeader.FindStringSubmatch(strings.TrimSpace(lines[i]))[1]
	r := Record{Stream: Stderr, Kind: Swallowed}
	var trace []string
	message := ""
	j := i + 1
	for ; j < len(lines); j++ {
		l := strings.TrimRight(lines[j], " \t")
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "⎯") {
			break
		}
		if m := vitestOrigin.FindStringSubmatch(t); m != nil {
			r.Hint.File = m[1]
			continue
		}
		if m := vitestLatest.FindStringSubmatch(t); m != nil {
			r.Hint.Name = m[1]
			continue
		}
		if message == "" && t != "" {
			message = t
			continue
		}
		if strings.HasPrefix(t, "❯") {
			trace = append(trace, t)
		}
	}
	r.Text = what + ": " + message
	r.Trace = strings.Join(trace, "\n")
	return r, j
}

// jestOpenHandles reads the "●  Kind" entries under Jest's open-handle
// report, each with its frames, until the report ends (a line that is not
// indented). next is the line after it.
func jestOpenHandles(lines []string, i int) ([]Record, int) {
	var out []Record
	var cur *Record
	for ; i < len(lines); i++ {
		l := strings.TrimRight(lines[i], " \t")
		if l == "" {
			continue
		}
		if !indented(l) {
			break
		}
		if m := jestHandle.FindStringSubmatch(l); m != nil {
			out = append(out, Record{Stream: Stderr, Kind: Swallowed, Text: "open handle: " + m[1]})
			cur = &out[len(out)-1]
			continue
		}
		if cur != nil {
			cur.Trace += strings.TrimSpace(l) + "\n"
		}
	}
	return out, i
}
