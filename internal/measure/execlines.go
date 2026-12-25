package measure

// Executable lines and coverage-ignore pragmas read with our own parsers
// (docs/design-monorepo.md §13.4). What counts as a line of code is the
// coverage tool's call; these are the fallbacks for what the tool does not
// say: the executable lines of a source file the tool omitted (stored with
// no hit line and a note), and the lines a tool dropped because of an
// ignore pragma (the tool never says which).

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/lang"
	"github.com/coderefinery-dev/coderefinery/internal/source"
	"github.com/coderefinery-dev/coderefinery/internal/syntax"
	"github.com/coderefinery-dev/coderefinery/internal/testcode"
)

// stmtContainers are, per grammar family, the node types whose named
// children are statements: a module body (Python, JS/TS) and the bodies of
// functions and their nested blocks. Go, Java and Rust have no executable
// statement at the top level.
var stmtContainers = map[string]map[string]bool{
	"python": {"module": true, "block": true},
	"js":     {"program": true, "statement_block": true, "switch_case": true, "switch_default": true},
	"go":     {"statement_list": true},
	"java":   {"block": true, "constructor_body": true, "switch_block_statement_group": true},
	"rust":   {"block": true, "match_block": true},
}

// notStatements are children of a container that hold no executable code:
// declarations a tool does not count as statements, labels, docstrings.
var notStatements = map[string]map[string]bool{
	"python": {"string": true},
	"js": {"import_statement": true, "function_declaration": true, "generator_function_declaration": true, "class_declaration": true,
		"interface_declaration": true, "type_alias_declaration": true, "ambient_declaration": true, "empty_statement": true},
	"go":   {"empty_statement": true},
	"java": {"switch_label": true, "local_class_declaration": true},
	"rust": {"function_item": true, "struct_item": true, "enum_item": true, "impl_item": true, "trait_item": true, "use_declaration": true},
}

// family is the grammar's family in the tables above.
func family(grammar string) string {
	switch grammar {
	case "typescript", "tsx", "javascript":
		return "js"
	}
	return grammar
}

// statements is every statement node of a parsed file (see stmtContainers).
func statements(tree *syntax.Tree) []*syntax.Node {
	fam := family(tree.Language)
	containers, skip := stmtContainers[fam], notStatements[fam]
	var out []*syntax.Node
	syntax.Walk(tree.Root, func(n *syntax.Node) bool {
		if !containers[n.Type] {
			return true
		}
		for _, c := range n.Children {
			if !c.Named || c.Extra || c.Field == "value" || skip[c.Type] || skip[exportedType(c)] {
				continue
			}
			out = append(out, c)
		}
		return true
	})
	return out
}

// exportedType is the declaration type an export statement wraps ("" for
// any other node), so an exported function counts as the function does.
func exportedType(n *syntax.Node) string {
	if n.Type != "export_statement" {
		return ""
	}
	if d := n.ChildByFieldName("declaration"); d != nil {
		return d.Type
	}
	return ""
}

// parseSource parses a source file with its grammar (nil when there is no
// grammar or the parser rejects it).
func parseSource(path string) *syntax.Tree {
	grammar := lang.GrammarFor(path)
	if grammar == "" {
		return nil
	}
	text, err := source.Read(path)
	if err != nil {
		return nil
	}
	tree, err := lang.ParseText(grammar, text)
	if err != nil {
		return nil
	}
	return tree
}

// ExecLines is the executable lines of a parsed file: the first line of
// each statement inside a function or module body, ascending.
func ExecLines(tree *syntax.Tree) []int {
	set := map[int]bool{}
	for _, n := range statements(tree) {
		set[n.StartLine()] = true
	}
	return sortedLines(set)
}

func sortedLines(set map[int]bool) []int {
	out := make([]int, 0, len(set))
	for l := range set {
		out = append(out, l)
	}
	sort.Ints(out)
	return out
}

// Pragma is one coverage-ignore pragma of a source file.
type Pragma struct {
	Line  int    // the comment's line
	Token string // "# pragma: no cover", "istanbul ignore next", "c8 ignore start", "//go:build ignore" ...
	// Lines are the lines it asks the tool to leave out: the statement it
	// marks (Python: the whole block of a compound statement), the next
	// node (istanbul, v8), the next N lines (c8), a start-stop range, or the
	// whole file.
	Lines []int
	File  bool // it ignores the whole file
}

var (
	pyNoCover = regexp.MustCompile(`#\s*(pragma|PRAGMA)[:\s]?\s*(no|NO)\s*(cover|COVER)`)
	jsPragma  = regexp.MustCompile(`\b(istanbul|v8|c8)\s+ignore\s+(next|if|else|file|start|stop)\b(?:\s+(\d+))?`)
	goBuild   = regexp.MustCompile(`^//\s*go:build\s+(.*)$`)
)

// Pragmas is every coverage-ignore pragma of a parsed file, by line.
func Pragmas(tree *syntax.Tree) []Pragma {
	src := tree.Source
	last := strings.Count(string(src), "\n") + 1
	stmts := statements(tree)
	var comments []*syntax.Node
	syntax.Walk(tree.Root, func(n *syntax.Node) bool {
		if n.Extra && strings.Contains(n.Type, "comment") {
			comments = append(comments, n)
		}
		return true
	})
	var out []Pragma
	var open *Pragma // a start pragma waiting for its stop
	for _, c := range comments {
		text, line := c.Text(src), c.StartLine()
		switch family(tree.Language) {
		case "python":
			if pyNoCover.MatchString(text) {
				if s := statementAt(stmts, line); s != nil {
					out = append(out, Pragma{Line: line, Token: "# pragma: no cover", Lines: span(s.StartLine(), s.EndLine())})
				}
			}
		case "go":
			if m := goBuild.FindStringSubmatch(text); m != nil && hasWord(m[1], "ignore") {
				out = append(out, Pragma{Line: line, Token: "//go:build ignore", Lines: span(1, last), File: true})
			}
		case "js":
			m := jsPragma.FindStringSubmatch(text)
			if m == nil {
				continue
			}
			p := Pragma{Line: line, Token: m[1] + " ignore " + m[2]}
			switch m[2] {
			case "file":
				p.Lines, p.File = span(1, last), true
			case "start":
				open = &p
				continue
			case "stop":
				if open != nil {
					open.Lines = span(open.Line, line)
					out = append(out, *open)
					open = nil
				}
				continue
			case "next":
				if m[1] == "c8" { // c8 counts lines
					n := 1
					if m[3] != "" {
						n, _ = strconv.Atoi(m[3])
					}
					p.Lines = span(c.EndLine()+1, c.EndLine()+n)
					p.Token += strings.TrimRight(" "+m[3], " ")
				} else if next := nextNode(tree.Root, c.EndByte); next != nil {
					p.Lines = span(next.StartLine(), next.EndLine())
				}
			case "if", "else":
				if ifn := nextOfType(tree.Root, c.EndByte, "if_statement"); ifn != nil {
					field := "consequence"
					if m[2] == "else" {
						field = "alternative"
					}
					if arm := ifn.ChildByFieldName(field); arm != nil {
						p.Lines = span(arm.StartLine(), arm.EndLine())
					}
				}
			}
			out = append(out, p)
		}
	}
	if open != nil { // a start with no stop runs to the end of the file
		open.Lines = span(open.Line, last)
		out = append(out, *open)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Line < out[j].Line })
	return out
}

func hasWord(expr, word string) bool {
	for _, f := range strings.FieldsFunc(expr, func(r rune) bool { return !(r == '_' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') }) {
		if f == word {
			return true
		}
	}
	return false
}

func span(lo, hi int) []int {
	var out []int
	for l := lo; l <= hi; l++ {
		out = append(out, l)
	}
	return out
}

// statementAt is the statement starting on line (the outermost), nil when none.
func statementAt(stmts []*syntax.Node, line int) *syntax.Node {
	var best *syntax.Node
	for _, s := range stmts {
		if s.StartLine() == line && (best == nil || s.EndByte-s.StartByte > best.EndByte-best.StartByte) {
			best = s
		}
	}
	return best
}

// nextNode is the outermost named node starting first at or after offset.
func nextNode(root *syntax.Node, offset int) *syntax.Node {
	var best *syntax.Node
	syntax.Walk(root, func(n *syntax.Node) bool {
		if n.Named && !n.Extra && n.StartByte >= offset && n != root &&
			(best == nil || n.StartByte < best.StartByte || n.StartByte == best.StartByte && n.EndByte > best.EndByte) {
			best = n
		}
		return true
	})
	return best
}

// nextOfType is the first node of typ starting at or after offset.
func nextOfType(root *syntax.Node, offset int, typ string) *syntax.Node {
	var best *syntax.Node
	syntax.Walk(root, func(n *syntax.Node) bool {
		if n.Type == typ && n.StartByte >= offset && (best == nil || n.StartByte < best.StartByte) {
			best = n
		}
		return true
	})
	return best
}

// PragmasOf is the coverage-ignore pragmas of a source file (nil when it
// has no grammar or does not parse).
func PragmasOf(path string) []Pragma {
	tree := parseSource(path)
	if tree == nil {
		return nil
	}
	return Pragmas(tree)
}

// IgnoredLines is the lines of a parsed file the tool dropped because of
// its pragmas: executable by our parser, inside a pragma's lines, and not
// in exec, the tool's executable lines (nil exec: the tool reported none).
func IgnoredLines(tree *syntax.Tree, exec []int) []int {
	tool := map[int]bool{}
	for _, l := range exec {
		tool[l] = true
	}
	ours := map[int]bool{}
	for _, l := range ExecLines(tree) {
		ours[l] = true
	}
	set := map[int]bool{}
	for _, p := range Pragmas(tree) {
		for _, l := range p.Lines {
			if ours[l] && !tool[l] {
				set[l] = true
			}
		}
	}
	return sortedLines(set)
}

// generated is whether a file says it is generated: Go's "Code generated
// ... DO NOT EDIT." or an @generated marker in its first lines.
func generated(tree *syntax.Tree) bool {
	head := string(tree.Source)
	if i := nthIndex(head, '\n', 10); i >= 0 {
		head = head[:i]
	}
	return strings.Contains(head, "@generated") || strings.Contains(head, "Code generated") && strings.Contains(head, "DO NOT EDIT")
}

func nthIndex(s string, b byte, n int) int {
	for i := 0; i < len(s); i++ {
		if s[i] == b {
			if n--; n == 0 {
				return i
			}
		}
	}
	return -1
}

// UnloadedNote is the coverage note of a run whose tool omitted source
// files: their executable lines come from our parser, none hit.
func UnloadedNote(n int) string {
	return fmt.Sprintf("%d source %s the tool never loaded: executable lines from our parser, none hit", n, plural(n, "file", "files"))
}

// FillUnloaded adds to cov every file of files (absolute paths below root:
// the source files of the suite's language, paths.exclude applied) that
// cov does not name, with its executable lines from our parser, no hit
// line, the lines its pragmas ignore and its test code left out
// (design-monorepo §13.4), marked Parsed: a reader takes these lines only
// when no suite's tool reported the file's version. Test code is what the
// tool path leaves out too: a Rust file's `#[cfg(test)]` items, test
// functions and `mod tests` (testcode.RustTestCode); test files (Go
// _test.go, Python test modules, JS test files, test dirs) are skipped
// whole, as are generated files, files a pragma ignores whole and files our
// parser rejects. It notes the count on cov and returns the repo-relative
// paths it added; a file cov names is never touched, so calling it twice
// adds nothing.
func FillUnloaded(root string, cov *Coverage, files []string) []string {
	var added []string
	for _, f := range files {
		r := rel(root, f)
		if _, ok := cov.Files[r]; ok || discover.IsTestFile(r) {
			continue
		}
		tree := parseSource(f)
		if tree == nil || generated(tree) {
			continue
		}
		ignored := map[int]bool{}
		whole := false
		for _, p := range Pragmas(tree) {
			whole = whole || p.File
			for _, l := range p.Lines {
				ignored[l] = true
			}
		}
		if whole {
			continue
		}
		var tests [][2]int
		if tree.Language == "rust" {
			tests = testcode.RustTestCode(string(tree.Source))
		}
		var lines []int
		for _, l := range ExecLines(tree) {
			if !ignored[l] && !testcode.In(tests, l) {
				lines = append(lines, l)
			}
		}
		cov.Files[r] = &CoverageFile{Granularity: "line", Lines: lines, Hit: []int{}, Parsed: true}
		added = append(added, r)
	}
	if len(added) > 0 {
		cov.Note = joinNotes(cov.Note, UnloadedNote(len(added)))
	}
	return added
}

// SourceFilesOf is the include set of a suite of language lang
// (discover.LanguageOf): every source file of the repo below root of that
// language, paths.exclude applied (design-monorepo §5.3); nil for an
// opaque command, whose language is unknown.
func SourceFilesOf(root, lang string, exclude []string) []string {
	if lang == "" || lang == CommandLang {
		return nil
	}
	var out []string
	for _, f := range discover.IterSourceFiles([]string{root}) {
		if discover.LanguageOf(f) == lang && !Excluded(rel(root, f), exclude) && !strings.HasPrefix(rel(root, f), ".coderefinery/") {
			out = append(out, filepath.Clean(f))
		}
	}
	sort.Strings(out)
	return out
}

// Ignored is a suite's lines its tool dropped because of pragmas.
type Ignored struct {
	Total int            `json:"total"`
	Files map[string]int `json:"files"` // repo-relative path -> lines
}

// ignoredOf counts, over the files cov names, the lines their pragmas made
// the tool drop (IgnoredLines); nil when there are none.
func ignoredOf(root string, cov *Coverage) *Ignored {
	out := &Ignored{Files: map[string]int{}}
	for r, f := range cov.Files {
		path := filepath.Join(root, filepath.FromSlash(r))
		if _, err := os.Stat(path); err != nil {
			continue
		}
		tree := parseSource(path)
		if tree == nil {
			continue
		}
		if n := len(IgnoredLines(tree, f.Lines)); n > 0 {
			out.Files[r] = n
			out.Total += n
		}
	}
	if out.Total == 0 {
		return nil
	}
	return out
}

// String is the measure line: "ignored by coverage pragmas: 7 lines in 2
// files (a.py 5, b.js 2)".
func (ig *Ignored) String() string {
	paths := make([]string, 0, len(ig.Files))
	for p := range ig.Files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	per := make([]string, len(paths))
	for i, p := range paths {
		per[i] = fmt.Sprintf("%s %d", p, ig.Files[p])
	}
	return fmt.Sprintf("ignored by coverage pragmas: %d %s in %d %s (%s)", ig.Total, plural(ig.Total, "line", "lines"),
		len(paths), plural(len(paths), "file", "files"), strings.Join(per, ", "))
}
