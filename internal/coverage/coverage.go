// Package coverage is upstream crapper/coverage.py's report-key matching and
// per-function percentages (Bundle, built by assay from the store's coverage
// layer), the LCOV parser, Go cover-block statements and llvm-cov units.
package coverage

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/model"
	"github.com/coderefinery-dev/coderefinery/internal/source"
)

// Hits is (covered, total) for one line.
type Hits struct{ Covered, Total int }

// FileCoverage is one LCOV record: line -> hits from DA, plus BRDA branch
// hits aggregated per line.
type FileCoverage struct {
	Lines    map[int]Hits
	Branches map[int]Hits
}

func newFileCoverage() *FileCoverage {
	return &FileCoverage{Lines: map[int]Hits{}, Branches: map[int]Hits{}}
}

// OrderedLcov is a dict[str, FileCoverage] keeping first-insertion order
// (Python dict.update semantics: replacing a key keeps its position).
type OrderedLcov struct {
	Keys    []string
	Records map[string]*FileCoverage
}

func NewOrderedLcov() *OrderedLcov { return &OrderedLcov{Records: map[string]*FileCoverage{}} }

func (o *OrderedLcov) Set(key string, rec *FileCoverage) {
	if _, ok := o.Records[key]; !ok {
		o.Keys = append(o.Keys, key)
	}
	o.Records[key] = rec
}

// Segment is one Go coverprofile block.
type Segment struct{ Start, End, Statements, Hits int }

// GoProfile is file -> segments, keys in first-seen order.
type GoProfile struct {
	Keys     []string
	Segments map[string][]Segment
}

// JacocoMethod is one method's INSTRUCTION counter.
type JacocoMethod struct{ Missed, Covered, Line int }

func (m JacocoMethod) Percent() float64 { return Percent(m.Covered, m.Missed+m.Covered) }

// Jacoco is "binary.class.name#method" -> methods.
type Jacoco map[string][]JacocoMethod

// FormMap is one Cloverage HTML file: line -> forms.
type FormMap = map[int]Hits

// Bundle is coverage.CoverageBundle.
type Bundle struct {
	Lcov        *OrderedLcov
	GoProfile   *GoProfile // nil = None
	Jacoco      Jacoco     // nil = None
	FormKeys    []string
	FormHTML    map[string]FormMap
	SourceParts [][]string
}

// NewBundle is CoverageBundle() (empty: every function scores 0%).
func NewBundle() *Bundle {
	return &Bundle{Lcov: NewOrderedLcov(), FormHTML: map[string]FormMap{}}
}

// NormalizePath is coverage.normalize_path.
func NormalizePath(p string) string {
	text := strings.ReplaceAll(unquote(p), `\`, "/")
	text = strings.TrimPrefix(text, "file:")
	for strings.HasPrefix(text, "./") {
		text = text[2:]
	}
	for strings.Contains(text, "//") {
		text = strings.ReplaceAll(text, "//", "/")
	}
	return text
}

// unquote is urllib.parse.unquote (UTF-8, errors=replace, '+' kept).
func unquote(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var raw []byte
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				raw = append(raw, byte(v))
				i += 2
				continue
			}
		}
		raw = append(raw, s[i])
	}
	return source.DecodeReplace(raw)
}

func segments(p string) []string {
	var out []string
	for _, part := range strings.Split(NormalizePath(p), "/") {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func hasSuffixParts(parts, suffix []string) bool {
	if len(suffix) > len(parts) {
		return false
	}
	off := len(parts) - len(suffix)
	for i := range suffix {
		if parts[off+i] != suffix[i] {
			return false
		}
	}
	return true
}

var srcPrefix = regexp.MustCompile(`^src/`)

// Candidates is coverage._candidates. The absolute form resolves relative
// paths against the process CWD (upstream quirk).
func Candidates(sourcePath string) []string {
	rel := NormalizePath(sourcePath)
	abs := rel
	if sourcePath != "" {
		abs = NormalizePath(discover.Resolve(sourcePath))
	}
	values := []string{rel, abs, srcPrefix.ReplaceAllString(rel, ""), strings.ReplaceAll(abs, "/src/", "/")}
	var found []string
	for _, v := range values {
		if v == "" {
			continue
		}
		dup := false
		for _, f := range found {
			if f == v {
				dup = true
			}
		}
		if !dup {
			found = append(found, v)
		}
	}
	return found
}

func equalParts(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// SelectKey is coverage._select_key.
func SelectKey(keys []string, sourcePath string, sourceParts [][]string) (string, bool) {
	norms := make([]string, len(keys))
	for i, k := range keys {
		norms[i] = NormalizePath(k)
	}
	cands := Candidates(sourcePath)
	for _, c := range cands {
		for i := range keys {
			if norms[i] == c {
				return keys[i], true
			}
		}
	}
	var partsOf [][]string
	for _, c := range cands {
		if p := segments(c); len(p) > 0 {
			partsOf = append(partsOf, p)
		}
	}
	// forward: the key is longer than the source
	type fwd struct {
		extra int
		key   string
	}
	var forward []fwd
	for _, parts := range partsOf {
		for i, key := range keys {
			kp := segments(norms[i])
			if !hasSuffixParts(kp, parts) || longerSourceOwns(kp, len(parts), sourceParts) {
				continue
			}
			forward = append(forward, fwd{len(kp) - len(parts), key})
		}
	}
	if len(forward) > 0 {
		smallest := forward[0].extra
		for _, f := range forward {
			smallest = min(smallest, f.extra)
		}
		var unique []string
		for _, f := range forward {
			if f.extra == smallest && !containsStr(unique, f.key) {
				unique = append(unique, f.key)
			}
		}
		if len(unique) == 1 {
			return unique[0], true
		}
		return "", false
	}
	// reverse: the key is shorter than the source
	var reverse []string
	for _, parts := range partsOf {
		for i, key := range keys {
			kp := segments(norms[i])
			if len(kp) == 0 || len(kp) >= len(parts) || !hasSuffixParts(parts, kp) {
				continue
			}
			if anotherSourceEndsWith(kp, sourceParts, partsOf) {
				continue
			}
			if !containsStr(reverse, key) {
				reverse = append(reverse, key)
			}
		}
	}
	if len(reverse) == 1 {
		return reverse[0], true
	}
	return "", false
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func longerSourceOwns(keyParts []string, sourceLen int, sourceParts [][]string) bool {
	for _, other := range sourceParts {
		if len(other) <= sourceLen {
			continue
		}
		if len(other) <= len(keyParts) && hasSuffixParts(keyParts, other) {
			return true
		}
	}
	return false
}

func anotherSourceEndsWith(keyParts []string, sourceParts, own [][]string) bool {
	for _, other := range sourceParts {
		isOwn := false
		for _, o := range own {
			if equalParts(o, other) {
				isOwn = true
				break
			}
		}
		if isOwn || len(other) < len(keyParts) {
			continue
		}
		if hasSuffixParts(other, keyParts) {
			return true
		}
	}
	return false
}

// Percent is coverage.coverage_percent.
func Percent(covered, total int) float64 {
	if total <= 0 {
		return 0.0
	}
	return (100.0 * float64(covered)) / float64(total)
}

// PercentForRange is coverage.percent_for_range (lines non-nil).
func PercentForRange(lines map[int]Hits, start, end int) float64 {
	covered, total := 0, 0
	for line := start; line <= end; line++ {
		if h, ok := lines[line]; ok {
			covered += h.Covered
			total += h.Total
		}
	}
	if total == 0 {
		return 0.0
	}
	return Percent(covered, total)
}

var (
	lcovDA   = regexp.MustCompile(`^DA:([0-9]+),([0-9]+)`)
	lcovBRDA = regexp.MustCompile(`^BRDA:([0-9]+),([^,]*),([^,]*),(-|[0-9]+)`)
)

// SplitLines is Python str.splitlines() (no keepends).
func SplitLines(text string) []string {
	var out []string
	start := 0
	i := 0
	for i < len(text) {
		r, size := rune(text[i]), 1
		if r >= 0x80 {
			r, size = utf8.DecodeRuneInString(text[i:])
		}
		brk := 0
		switch r {
		case '\n', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
			brk = size
		case '\r':
			brk = 1
			if i+1 < len(text) && text[i+1] == '\n' {
				brk = 2
			}
		}
		if brk > 0 {
			out = append(out, text[start:i])
			i += brk
			start = i
			continue
		}
		i += size
	}
	if start < len(text) {
		out = append(out, text[start:])
	}
	return out
}

// PyStrip is Python str.strip() (Unicode whitespace).
func PyStrip(s string) string {
	return strings.TrimFunc(s, isPySpace)
}

func isPySpace(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\v', '\f', '\r', 0x1c, 0x1d, 0x1e, 0x1f, 0x85, 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// ParseLcov is coverage.parse_lcov.
func ParseLcov(text string) *OrderedLcov {
	out := NewOrderedLcov()
	var currentFile *string
	current := newFileCoverage()
	store := func() {
		if currentFile != nil {
			out.Set(*currentFile, current)
		}
	}
	for _, raw := range SplitLines(text) {
		line := PyStrip(raw)
		switch {
		case strings.HasPrefix(line, "SF:"):
			store()
			f := line[3:]
			currentFile = &f
			current = newFileCoverage()
		case line == "end_of_record":
			store()
			currentFile = nil
			current = newFileCoverage()
		case currentFile != nil:
			if m := lcovDA.FindStringSubmatch(line); m != nil {
				n, _ := strconv.Atoi(m[1])
				hits, _ := strconv.Atoi(m[2])
				covered := 0
				if hits > 0 {
					covered = 1
				}
				current.Lines[n] = Hits{covered, 1}
			} else if m := lcovBRDA.FindStringSubmatch(line); m != nil {
				n, _ := strconv.Atoi(m[1])
				h := current.Branches[n]
				taken, err := strconv.Atoi(m[4])
				if m[4] != "-" && err == nil && taken > 0 {
					h.Covered++
				}
				h.Total++
				current.Branches[n] = h
			}
		}
	}
	store()
	return out
}

// BranchPercent is coverage.branch_percent; ok=false means "no branches".
func BranchPercent(rec *FileCoverage, start, end int) (float64, bool) {
	if len(rec.Branches) == 0 {
		return 0, false
	}
	covered, total := 0, 0
	for line := start; line <= end; line++ {
		if h, ok := rec.Branches[line]; ok {
			covered += h.Covered
			total += h.Total
		}
	}
	if total == 0 {
		return 0, false
	}
	return Percent(covered, total), true
}

// GoPercent is coverage.go_percent; ok=false = not in the profile.
func GoPercent(profile *GoProfile, path string, start, end int, sourceParts [][]string) (float64, bool) {
	if profile == nil {
		return 0, false
	}
	key, ok := SelectKey(profile.Keys, path, sourceParts)
	if !ok {
		return 0, false
	}
	total, covered := 0, 0
	for _, s := range profile.Segments[key] {
		if s.End < start || s.Start > end {
			continue
		}
		total += s.Statements
		if s.Hits > 0 {
			covered += s.Statements
		}
	}
	if total == 0 {
		return 0.0, true
	}
	return Percent(covered, total), true
}

func jacocoFromIndex(classes Jacoco, names []string, method string, line int) (float64, bool) {
	var pool []JacocoMethod
	for _, n := range names {
		pool = append(pool, classes[n+"#"+method]...)
	}
	if len(pool) == 0 {
		return 0, false
	}
	for _, m := range pool {
		if m.Line == line {
			return m.Percent(), true
		}
	}
	best := pool[0]
	for _, m := range pool[1:] {
		if abs(m.Line-line) < abs(best.Line-line) {
			best = m
		}
	}
	return best.Percent(), true
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// BindSources is CoverageBundle.bind_sources.
func (b *Bundle) BindSources(paths []string) {
	var found [][]string
	for _, src := range paths {
		for _, c := range Candidates(src) {
			parts := segments(c)
			if len(parts) == 0 {
				continue
			}
			dup := false
			for _, f := range found {
				if equalParts(f, parts) {
					dup = true
					break
				}
			}
			if !dup {
				found = append(found, parts)
			}
		}
	}
	b.SourceParts = found
}

// PercentFor is CoverageBundle.percent_for; ok=false = not in any report.
func (b *Bundle) PercentFor(fn model.Function) (float64, bool) {
	switch fn.Language {
	case "java":
		var names []string
		if fn.JacocoClass != "" {
			names = append(names, fn.JacocoClass)
		}
		if !containsStr(names, fn.Namespace) {
			names = append(names, fn.Namespace)
		}
		j := b.Jacoco
		if j == nil {
			j = Jacoco{}
		}
		return jacocoFromIndex(j, names, fn.Name, fn.StartLine)
	case "go":
		return GoPercent(b.GoProfile, fn.Path, fn.StartLine, fn.EndLine, b.SourceParts)
	}
	if len(b.FormHTML) > 0 {
		if key, ok := SelectKey(b.FormKeys, fn.Path, b.SourceParts); ok {
			return PercentForRange(b.FormHTML[key], fn.StartLine, fn.EndLine), true
		}
	}
	if b.Lcov == nil || len(b.Lcov.Keys) == 0 {
		return 0, false
	}
	key, ok := SelectKey(b.Lcov.Keys, fn.Path, b.SourceParts)
	if !ok {
		return 0, false
	}
	rec := b.Lcov.Records[key]
	if pct, ok := BranchPercent(rec, fn.StartLine, fn.EndLine); ok {
		return pct, true
	}
	return PercentForRange(rec.Lines, fn.StartLine, fn.EndLine), true
}
