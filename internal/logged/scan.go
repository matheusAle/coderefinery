package logged

// Splitting captured text into messages and classifying them.

import (
	"regexp"
	"strings"
)

// block is one message: its first line and the lines that continue it
// (indented lines, stack frames, a traceback, a panic's message).
type block struct {
	lines []string
	// panic is the index of a Rust "panicked at" line (-1: none): the line
	// after it is the panic's message.
	panic int
}

var (
	ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	// levelRe finds a log level near the start of a message (logging
	// formats put it after a timestamp, a thread or a logger at most).
	levelRe = regexp.MustCompile(`(?:^|[^A-Za-z])(FATAL|CRITICAL|SEVERE|ERROR|WARNING|WARN|INFO|DEBUG|TRACE|NOTICE|FINEST|FINER|FINE|CONFIG)(?:[^A-Za-z]|$)`)
	// levelReach is how far into a message levelRe looks.
	levelReach = 48
	// julHead is java.util.logging's first line ("Dec 25, 2026 9:00:00 AM
	// com.shop.Cart add"); its level is on the line under it.
	julHead = regexp.MustCompile(`^[A-Z][a-z]{2} \d{1,2}, \d{4} \d{1,2}:\d{2}:\d{2} [AP]M \S`)
	// goLogTime is the log package's timestamp prefix (it writes to stderr).
	goLogTime  = regexp.MustCompile(`^\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2}(\.\d+)? `)
	panicAt    = regexp.MustCompile(`panicked at `)
	traceStart = regexp.MustCompile(`^Traceback \(most recent call last\):`)
	// stackLine is a stack frame of JS, Java, Python or Go, or a stack's
	// header.
	stackLine = regexp.MustCompile(`^\s+at \S|^\s+File ".+", line \d+|^goroutine \d+ \[|^\s+\S+\.go:\d+(\s+\+0x[0-9a-f]+)?$|^stack backtrace:|^Caused by: |^Traceback \(most recent call last\):`)
	// goTestLog is a t.Log line of go test: a message of its own.
	goTestLog = regexp.MustCompile(`^\s+[\w.-]+\.go:\d+: `)
	warnWords = regexp.MustCompile(`(?i)\bwarn(ing|ings)?\b|deprecat|\b[A-Z]\w*Warning\b`)
	// reactWarning is React's development warnings, which React 19 logs
	// through console.error with no "Warning:" prefix.
	reactWarning = regexp.MustCompile(`not wrapped in act\(|should have a unique "key" prop|Failed prop type|` +
		`is not recognized in this browser|React does not recognize the|has been renamed, and is not recommended|` +
		`Cannot update a component .* while rendering a different component`)
	errorHead = regexp.MustCompile(`(?i)^\W{0,3}(error|fatal|failed|failure|exception)\b|^\W{0,3}(\w+\.)*[A-Z]\w*(Error|Exception)\b`)
	// swallowedRe is a failure a passing test survived: a panic (caught or
	// recovered), an unhandled rejection or error, an exception Python
	// could not raise, a leaked handle or worker.
	swallowedRe = regexp.MustCompile(`panicked at |^panic: |\bgoroutine \d+ \[running\]|http: panic serving|Unhandled ?(Promise ?)?Rejection|UnhandledPromiseRejection|Unhandled ?Error|Uncaught ?Exception|PytestUnraisableExceptionWarning|PytestUnhandledThreadExceptionWarning|Exception ignored in|Cannot log after tests are done|open handles? potentially keeping|did not exit one second|failed to exit gracefully`)
	// recoveredRe is a recovered panic in a logged message ("recovered:
	// index out of range"): only on stderr or a log line, never in plain
	// stdout, where "recovered 3 records" is just a print.
	recoveredRe = regexp.MustCompile(`(?i)\brecovered\b`)
)

func stripANSI(s string) string {
	if !strings.Contains(s, "\x1b[") {
		return s
	}
	return ansi.ReplaceAllString(s, "")
}

func indented(l string) bool { return l != "" && (l[0] == ' ' || l[0] == '\t') }

// blocks splits text into messages. A message starts at a line that is not
// indented and continues over indented lines and stack frames; a Python
// traceback runs to its exception line, a Rust panic takes the line after
// "panicked at", a java.util.logging header the level line under it. In
// captured log records (Log) only a line with a level near its start
// starts a record.
func blocks(text string, stream Stream) []block {
	var out []block
	var cur *block
	traceback := false // inside a Python traceback: the next unindented line ends it
	takeNext := false  // the next line belongs to the current block (a panic's message, a JUL level line)
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		l := strings.TrimRight(raw, " \t\r")
		if strings.TrimSpace(l) == "" {
			takeNext = false
			if cur != nil && !traceback {
				cur = nil
			}
			continue
		}
		cont := cur != nil && (takeNext || indented(l) || stackLine.MatchString(l) || traceback ||
			strings.HasPrefix(l, "note: run with `RUST_BACKTRACE"))
		if stream == Log && cur != nil && !hasLevel(l) && !julHead.MatchString(l) {
			cont = true
		}
		if stream == Mixed && goTestLog.MatchString(l) {
			cont = false
		}
		if cur != nil && traceback && !indented(l) && !traceStart.MatchString(l) {
			traceback = false // the exception line ends the traceback
		}
		if cont {
			cur.lines = append(cur.lines, l)
		} else {
			out = append(out, block{lines: []string{l}, panic: -1})
			cur = &out[len(out)-1]
		}
		takeNext = false
		switch {
		case traceStart.MatchString(l):
			traceback = true
		case panicAt.MatchString(l) && strings.HasSuffix(l, ":"):
			cur.panic = len(cur.lines) - 1
			takeNext = true
		case julHead.MatchString(l) && len(cur.lines) == 1:
			takeNext = true
		}
	}
	return out
}

// level is the log level near the start of l ("" when none).
func level(l string) string {
	head := l
	if len(head) > levelReach {
		head = cut(head, levelReach)
	}
	m := levelRe.FindStringSubmatch(head)
	if m == nil {
		return ""
	}
	return m[1]
}

func hasLevel(l string) bool { return level(l) != "" }

// levelKind maps a level onto a kind (ok false: below warning).
func levelKind(lv string) (Kind, bool) {
	switch lv {
	case "FATAL", "CRITICAL", "SEVERE", "ERROR":
		return Error, true
	case "WARNING", "WARN":
		return Warning, true
	}
	return "", false
}

// head is the line a block is classified by: its first, or the level line
// under a java.util.logging header.
func (b block) head() string {
	if len(b.lines) > 1 && julHead.MatchString(b.lines[0]) {
		return b.lines[1]
	}
	return b.lines[0]
}

// message is what a block's signature is made of: its head, or a Rust
// panic's message.
func (b block) message() string {
	if b.panic >= 0 && b.panic+1 < len(b.lines) {
		return "panic: " + b.lines[b.panic+1]
	}
	if m := panicAt.FindStringIndex(b.head()); m != nil && b.panic < 0 {
		return "panic: " + b.head()[m[1]:]
	}
	return b.head()
}

// sample is a block as a reader wants it: the head, and a panic's message.
func (b block) sample() string {
	if b.panic >= 0 && b.panic+1 < len(b.lines) {
		return b.lines[b.panic] + " " + b.lines[b.panic+1]
	}
	return b.head()
}

// stacked is whether the block carries a stack trace (an exception logged).
func (b block) stacked() bool {
	for _, l := range b.lines {
		if stackLine.MatchString(l) {
			return true
		}
	}
	return false
}

// classify says what a block is (ok false: nothing to report). given is
// the kind the source states.
func classify(b block, stream Stream, given Kind) (Kind, bool) {
	head := b.head()
	whole := strings.Join(b.lines, "\n")
	logLine := stream == Stderr || stream == Log || goLogTime.MatchString(head) || level(head) != ""
	if swallowedRe.MatchString(head) || b.panic >= 0 || given != Warning && swallowedRe.MatchString(whole) ||
		given != Warning && logLine && recoveredRe.MatchString(head) {
		return Swallowed, true
	}
	kind, ok := given, given != ""
	if !ok {
		kind, ok = classifyText(head, stream)
	}
	if !ok {
		return "", false
	}
	if kind == Error && b.stacked() {
		return Swallowed, true // an exception caught and logged
	}
	return kind, true
}

// classifyText reads a message's head line on its stream.
func classifyText(head string, stream Stream) (Kind, bool) {
	if lv := level(head); lv != "" {
		return levelKind(lv)
	}
	if stream == Log {
		return "", false
	}
	if warnWords.MatchString(head) || reactWarning.MatchString(head) {
		return Warning, true
	}
	switch {
	case errorHead.MatchString(head):
		return Error, true
	case stream == Stderr:
		return Error, true
	case stream == Mixed && goLogTime.MatchString(head):
		return Error, true // the log package writes to stderr
	}
	return "", false
}
