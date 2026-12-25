package logged

// Signatures (what groups the same message logged with other numbers,
// paths, ids or times) and the source locations a message names.

import (
	"regexp"
	"strconv"
	"strings"
)

// MaxSignature is the length of a signature at most, in runes.
const MaxSignature = 200

var (
	sigTimestamp = regexp.MustCompile(`\d{4}[-/]\d{2}[-/]\d{2}(?:[T ]\d{1,2}:\d{2}:\d{2}(?:[.,]\d+)?(?:Z|[+-]\d{2}:?\d{2})?)?|\b\d{1,2}:\d{2}:\d{2}(?:[.,]\d+)?\b|^[A-Z][a-z]{2} \d{1,2}, \d{4} \d{1,2}:\d{2}:\d{2} [AP]M`)
	// sigPrefix is a go test t.Log line's "file.go:12: ", a level ("ERROR",
	// "warning:") and a pytest record's "logger:file.py:12" after it.
	sigPrefix  = regexp.MustCompile(`(?i)^\W*(?:[\w.-]+\.go:\d+:\s*)?(?:(?:FATAL|CRITICAL|SEVERE|ERROR|WARNING|WARN|INFO|DEBUG|TRACE|NOTICE)\b[\]:]?\s*(?:\S+:[\w.-]+\.py:\d+\s+)?)?`)
	sigLevelKV = regexp.MustCompile(`\blevel=\w+\s*`)
	sigUUID    = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	sigAbsPath = regexp.MustCompile(`(^|[\s'"(=\[])((?:file://)?(?:[A-Za-z]:)?(?:[\\/][^\s'"()\[\]{}<>,;:]+)+(?::\d+)*)`)
	sigTimeKV  = regexp.MustCompile(`\b(?:time|ts|timestamp)=\S*\s*`)
	sigRelPath = regexp.MustCompile(`\b[\w.-]+(?:/[\w.-]+)+(?::\d+)*|\b[\w-]+(?:\.[\w-]+)*\.(?:py|js|jsx|mjs|cjs|ts|tsx|go|rs|java|kt|scala|clj|cljs|cljc|rb|cs)(?::\d+)+`)
	sigHex     = regexp.MustCompile(`\b0x[0-9a-fA-F]+\b|\b[0-9a-fA-F]*[0-9][0-9a-fA-F]*[a-fA-F][0-9a-fA-F]*\b|\b[0-9a-fA-F]*[a-fA-F][0-9a-fA-F]*[0-9][0-9a-fA-F]*\b`)
	sigNumber  = regexp.MustCompile(`\d+(?:\.\d+)?`)
	sigTmp     = regexp.MustCompile(`(?i)\b(?:tmp|temp)[\w.-]*`)
	sigSpace   = regexp.MustCompile(`\s+`)
	sigThread  = regexp.MustCompile(`thread '[^']*'(?: \(\d+\))?`)
)

// Signature is a message stripped of what changes between two logs of the
// same problem: timestamps, the level and logger prefix, absolute and
// relative paths (with their line numbers), temp dirs, UUIDs, hex, every
// number and a thread's name; spaces collapsed, at most MaxSignature
// runes. "" becomes "(empty)".
func Signature(msg string) string {
	s := stripANSI(msg)
	s = sigTimeKV.ReplaceAllString(s, "")
	s = sigTimestamp.ReplaceAllString(s, " ")
	s = strings.TrimSpace(s)
	s = sigPrefix.ReplaceAllString(s, "")
	s = sigLevelKV.ReplaceAllString(s, "")
	s = sigThread.ReplaceAllString(s, "thread '<name>'")
	s = sigUUID.ReplaceAllString(s, "<uuid>")
	s = sigAbsPath.ReplaceAllStringFunc(s, func(m string) string {
		parts := sigAbsPath.FindStringSubmatch(m)
		if p := parts[2]; strings.Count(p, "/")+strings.Count(p, `\`) < 2 && !strings.Contains(p, ".") {
			return m // a single "/word", not a path
		}
		return parts[1] + "<path>"
	})
	s = sigRelPath.ReplaceAllString(s, "<path>")
	s = sigTmp.ReplaceAllString(s, "<tmp>")
	s = sigHex.ReplaceAllString(s, "<hex>")
	s = sigNumber.ReplaceAllString(s, "<n>")
	s = strings.TrimSpace(sigSpace.ReplaceAllString(s, " "))
	if r := []rune(s); len(r) > MaxSignature {
		s = string(r[:MaxSignature])
	}
	if s == "" {
		return "(empty)"
	}
	return s
}

var (
	// locPython is a Python traceback frame.
	locPython = regexp.MustCompile(`File "([^"]+)", line (\d+)`)
	// locJava is a JVM frame: the class's package and the file name.
	locJava = regexp.MustCompile(`at ((?:[\w$]+\.)*)[\w$<>]+\.[\w$<>]+\(([\w$]+\.(?:java|kt|scala|groovy|clj)):(\d+)\)`)
	// locPath is any "path:line" with a source extension: JS frames
	// ("at f (src/x.js:3:9)"), Vitest's "❯ f src/x.js:3:9", a Rust panic,
	// Go's file:line prefix and stack frames, a pytest record's file.
	locPath = regexp.MustCompile(`((?:file://)?[\w./\\@~+-]*[\w-]\.(?:py|js|jsx|mjs|cjs|ts|tsx|mts|cts|go|rs|java|kt|scala|clj|cljs|cljc|rb|cs)):(\d+)`)
)

// candidate is a location a message names.
type candidate struct {
	path string
	line int
}

// candidates is every location in lines, innermost frame first: a
// Python traceback lists the innermost frame last, so its frames go in
// reverse.
func candidates(lines []string) []candidate {
	var out, python []candidate
	for _, l := range lines {
		if m := locPython.FindStringSubmatch(l); m != nil {
			n, _ := strconv.Atoi(m[2])
			python = append(python, candidate{m[1], n})
			continue
		}
		if m := locJava.FindStringSubmatch(l); m != nil {
			n, _ := strconv.Atoi(m[3])
			pkg := strings.ReplaceAll(strings.TrimSuffix(m[1], "."), ".", "/")
			p := m[2]
			if pkg != "" {
				p = pkg + "/" + p
			}
			out = append(out, candidate{p, n})
			continue
		}
		for _, m := range locPath.FindAllStringSubmatch(l, -1) {
			n, _ := strconv.Atoi(m[2])
			out = append(out, candidate{strings.TrimPrefix(m[1], "file://"), n})
		}
	}
	for i := len(python) - 1; i >= 0; i-- {
		out = append(out, python[i])
	}
	return out
}

// locate is the message's source location: the record's own when it
// states one in the project, else the first location its lines, then the
// record's trace, name in the project.
func (m Message) locate(r Record, locate Locate) (string, int) {
	if locate == nil {
		return "", 0
	}
	if r.File != "" {
		if f := locate(r.File); f != "" {
			return f, r.Line
		}
	}
	lines := m.lines
	if r.Trace != "" {
		lines = append(append([]string(nil), lines...), strings.Split(r.Trace, "\n")...)
	}
	for _, c := range candidates(lines) {
		if f := locate(c.path); f != "" {
			return f, c.line
		}
	}
	return "", 0
}
