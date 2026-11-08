package refine

// dups: duplicated test functions (old `dry --tests`, docs/design-tests.md
// §7): the dry engine over test files only, both sides test functions.
// Static: it needs no store. Empty and disabled stubs are left out before
// pairing (commons-cli: 1830 of 1934 test pairs were empty
// `@Override @Test @Disabled("…") void testX() {}` overrides paired with
// each other; docs/benchmarks.md 2026-11-07).

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/matheusAle/coderefinery/internal/crap"
	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/dry"
	"github.com/matheusAle/coderefinery/internal/findings"
	"github.com/matheusAle/coderefinery/internal/report"
	"github.com/matheusAle/coderefinery/internal/source"
)

func (j *judge) dups() error {
	cfg := j.opts.Config
	files := discover.IterFilesWith([]string{j.root}, func(p string) bool { return dry.LanguageOf(p) != "" && dry.IsTestFile(p) }, true)
	entries, warnings, err := dry.ScanFiles(files, j.root, cfg.Dry.MinLines, cfg.Dry.MinNodes)
	if err != nil {
		return err
	}
	for _, w := range warnings {
		j.res.Notes = append(j.res.Notes, "refine: dups: "+w)
	}
	texts := map[string][]string{}
	lines := func(file string) []string {
		if t, ok := texts[file]; ok {
			return t
		}
		text, _ := source.Read(abs(j.root, file))
		texts[file] = strings.Split(text, "\n")
		return texts[file]
	}
	kept := entries[:0]
	stubs := 0
	for _, e := range entries {
		if isStub(e.Language, lines(e.Span.File), e.Span.StartLine, e.Span.EndLine) {
			stubs++
			continue
		}
		kept = append(kept, e)
	}
	pairs := dry.FindDuplicates(kept, cfg.Thresholds.Dry)
	names := newNamer(j.root)
	for _, e := range kept { // file and source order: "#2" suffixes follow the source
		names.ref(e.Language, e.Span)
	}
	tb := report.NewTable("ID", "Score", "Test function", "Same structure as")
	tb.Columns[1].Right = true
	for _, p := range pairs {
		a, b := names.ref(p.Language, p.Left), names.ref(p.Language, p.Right)
		f := findings.Finding{Key: findings.PairKey(findings.DupTest, a, b), File: p.Left.File, Line: p.Left.StartLine, Value: round4(p.Score),
			Threshold: cfg.Thresholds.Dry, Over: p.Score >= cfg.Thresholds.Dry,
			Detail: detail(map[string]any{"a": span(p.Left), "b": span(p.Right), "language": p.Language})}
		if err := j.add(f); err != nil {
			return err
		}
		j.extraFiles[f.Key] = []string{p.Right.File}
		j.row(tb, f.Key, nil, string(f.Key.Short()), report.Fixed(p.Score, 2), span(p.Left), span(p.Right))
	}
	summary := fmt.Sprintf("%d %s at score ≥ %s", len(pairs), plural(len(pairs), "pair", "pairs"), report.Fixed(cfg.Thresholds.Dry, 2))
	if stubs > 0 {
		summary += fmt.Sprintf(" (%d empty or disabled %s left out)", stubs, plural(stubs, "stub", "stubs"))
	}
	j.res.Sections[Dups] = map[string]any{"pairs": len(pairs), "threshold": cfg.Thresholds.Dry, "min_lines": cfg.Dry.MinLines,
		"min_nodes": cfg.Dry.MinNodes, "stubs": stubs, "test_files": len(files)}
	j.res.Text = append(j.res.Text, report.Section{Name: Dups, Title: "Duplicated tests", Summary: summary, Table: tb})
	return nil
}

func round4(x float64) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 4, 64), 64)
	return v
}

func span(s dry.Span) string { return fmt.Sprintf("%s:%d-%d", s.File, s.StartLine, s.EndLine) }

func abs(root, rel string) string {
	if strings.HasPrefix(rel, "/") {
		return rel
	}
	return root + "/" + rel
}

// disabled marks a test the framework never runs: JUnit @Disabled/@Ignore,
// Rust #[ignore], pytest/unittest skip decorators.
var disabled = regexp.MustCompile(`^\s*(@Disabled\b|@Ignore\b|#\[ignore\b|@pytest\.mark\.skip\b|@unittest\.skip\b|@pytest\.mark\.skipif\b)`)

// isStub reports whether the function on lines start..end (1-based) is an
// empty body or a disabled test. The annotation or decorator lines just
// above the span count too (a grammar may leave them out of the node).
func isStub(language string, lines []string, start, end int) bool {
	if start < 1 || end > len(lines) || start > end {
		return false
	}
	for i := max(1, start-3); i <= end; i++ { // annotations and decorators, up to the signature
		l := lines[i-1]
		if disabled.MatchString(l) {
			return true
		}
		t := strings.TrimSpace(l)
		if i >= start && (strings.Contains(l, "{") || strings.HasPrefix(t, "def ") || strings.HasPrefix(t, "async def ")) {
			break
		}
	}
	body := lines[start-1 : end]
	if language == "python" {
		return emptyPython(body)
	}
	return emptyBraces(strings.Join(body, "\n"))
}

// emptyBraces: the text between the function's first '{' (after its
// annotations and signature) and its last '}' holds only comments.
func emptyBraces(text string) bool {
	open := -1
	depth := 0
	for i, r := range text { // skip annotation arguments: the first '{' outside parentheses
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case '{':
			if depth == 0 && open < 0 {
				open = i
			}
		}
		if open >= 0 {
			break
		}
	}
	end := strings.LastIndex(text, "}")
	if open < 0 || end <= open {
		return false
	}
	return strings.TrimSpace(stripComments(text[open+1:end])) == ""
}

func stripComments(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		switch {
		case strings.HasPrefix(s, "//"):
			i := strings.IndexByte(s, '\n')
			if i < 0 {
				return b.String()
			}
			s = s[i:]
		case strings.HasPrefix(s, "/*"):
			i := strings.Index(s[2:], "*/")
			if i < 0 {
				return b.String()
			}
			s = s[i+4:]
		default:
			b.WriteByte(s[0])
			s = s[1:]
		}
	}
	return b.String()
}

// emptyPython: after the def line(s) up to the colon, only pass, `...`,
// a docstring or comments.
func emptyPython(lines []string) bool {
	i := 0
	for i < len(lines) && !strings.HasSuffix(strings.TrimSpace(stripHash(lines[i])), ":") {
		i++
	}
	inDoc := ""
	for _, l := range lines[min(i+1, len(lines)):] {
		t := strings.TrimSpace(stripHash(l))
		switch {
		case inDoc != "":
			if strings.Contains(t, inDoc) {
				inDoc = ""
			}
		case t == "" || t == "pass" || t == "...":
		case strings.HasPrefix(t, `"""`) || strings.HasPrefix(t, `'''`):
			q := t[:3]
			if !strings.Contains(t[3:], q) {
				inDoc = q
			}
		default:
			return false
		}
	}
	return true
}

func stripHash(l string) string {
	if i := strings.Index(l, "#"); i >= 0 {
		return l[:i]
	}
	return l
}

// namer resolves a span to the function it is, as assay keys dup pairs:
// the function starting on the span's first line, else the innermost one
// containing the span, else "<anon>" in the file's namespace; a second
// span resolving to the same name gets "#2", "#3" in source order.
type namer struct {
	root  string
	funcs map[string][]fnSpan
	seen  map[string]map[string]int // file -> span -> ordinal suffix
	used  map[string]int
}

type fnSpan struct {
	ns, name   string
	start, end int
}

func newNamer(root string) *namer {
	return &namer{root: root, funcs: map[string][]fnSpan{}, seen: map[string]map[string]int{}, used: map[string]int{}}
}

func (n *namer) load(language, file string) []fnSpan {
	if fs, ok := n.funcs[file]; ok {
		return fs
	}
	var out []fnSpan
	path := abs(n.root, file)
	if text, err := source.Read(path); err == nil {
		fns, _ := crap.FunctionsInFile(language, text, path, n.root)
		for _, f := range fns {
			out = append(out, fnSpan{f.Namespace, f.Name, f.StartLine, f.EndLine})
		}
	}
	n.funcs[file] = out
	return out
}

func (n *namer) ref(language string, s dry.Span) string {
	fns := n.load(language, s.File)
	var best *fnSpan
	for i := range fns {
		f := &fns[i]
		if f.start == s.StartLine {
			best = f
			break
		}
		if f.start <= s.StartLine && f.end >= s.EndLine && (best == nil || f.end-f.start < best.end-best.start) {
			best = f
		}
	}
	ns, name := "", "<anon>"
	if best != nil {
		ns, name = best.ns, best.name
	} else if len(fns) > 0 {
		ns = fns[0].ns
	}
	ref := findings.Ref(s.File, ns, name)
	key := span(s)
	if n.seen[ref] == nil {
		n.seen[ref] = map[string]int{}
	}
	ord, ok := n.seen[ref][key]
	if !ok {
		n.used[ref]++
		ord = n.used[ref]
		n.seen[ref][key] = ord
	}
	if ord > 1 {
		ref += "#" + strconv.Itoa(ord)
	}
	return ref
}
