package impact

// Rust inline test code: a crate source file may hold test-only items
// beside its source. By convention the unit tests sit in a `#[cfg(test)]
// mod tests { ... }` at the end of the file, but a test-only item can come
// anywhere (ripgrep's globset/src/glob.rs has a `#[cfg(test)] struct` at
// line 162, before most of the source; final benchmark 2026-11-09, bug 1).
// So a change is a test change only when it touches the span of such an
// item, read from the file's syntax tree; every other line is source.

import (
	"regexp"
	"strings"

	"github.com/matheusAle/coderefinery/internal/change"
	"github.com/matheusAle/coderefinery/internal/lang"
	"github.com/matheusAle/coderefinery/internal/syntax"
)

// RustTestSpans is the test code of a Rust file as 1-based inclusive line
// spans: every item a cfg attribute compiles for tests only (cfg(test),
// cfg(all(test, …)); not cfg(any(test, …)) nor cfg(not(test))), and every
// fn a test attribute marks (#[test], #[tokio::test], #[rstest], …), each
// from its first attribute to its last line. An inner #![cfg(test)] makes
// the enclosing module test code (the whole file at the top). A file the
// parser cannot read is test code whole when it mentions cfg(test): the
// cautious side, its tests run.
func RustTestSpans(text string) [][2]int {
	if !strings.Contains(text, "test") {
		return nil
	}
	tree, err := lang.ParseText("rust", text)
	if err != nil {
		if strings.Contains(text, "cfg(test)") {
			return [][2]int{{1, strings.Count(text, "\n") + 1}}
		}
		return nil
	}
	var spans [][2]int
	rustTestItems(tree.Root, tree.Source, &spans)
	return spans
}

// rustTestItems adds the test items among the children of a source file or
// declaration list, descending into the items that are not test code (an
// impl block or a plain module may hold a test-only fn or module).
func rustTestItems(list *syntax.Node, src []byte, spans *[][2]int) {
	for _, c := range list.Children {
		if c.Type == "inner_attribute_item" && cfgTestOnly(c, src) {
			lo, hi := list.StartLine(), list.EndLine()
			if list.Parent != nil {
				lo, hi = list.Parent.StartLine(), list.Parent.EndLine()
			}
			*spans = append(*spans, [2]int{lo, hi})
			return
		}
	}
	var attrs []*syntax.Node
	for _, c := range list.Children {
		switch {
		case c.Type == "attribute_item":
			attrs = append(attrs, c)
			continue
		case c.Extra || !c.Named:
			continue
		}
		if testItem(c, attrs, src) {
			lo := c.StartLine()
			if len(attrs) > 0 {
				lo = attrs[0].StartLine()
			}
			*spans = append(*spans, [2]int{lo, c.EndLine()})
		} else if body := c.ChildOfType("declaration_list"); body != nil {
			rustTestItems(body, src, spans)
		}
		attrs = nil
	}
}

// rustTestAttribute is a test attribute's path: test and any path ending
// in ::test (tokio, async_std), rstest, test_case, quickcheck.
var rustTestAttribute = regexp.MustCompile(`^((\w+::)*test|rstest|test_case|quickcheck)$`)

// testItem reports whether item is test code by its attributes.
func testItem(item *syntax.Node, attrs []*syntax.Node, src []byte) bool {
	for _, a := range attrs {
		if cfgTestOnly(a, src) {
			return true
		}
		if item.Type == "function_item" {
			if attr := a.ChildOfType("attribute"); attr != nil && attr.ChildCount() > 0 &&
				rustTestAttribute.MatchString(attr.Children[0].Text(src)) {
				return true
			}
		}
	}
	return false
}

// cfgTestOnly reports whether an attribute (outer or inner) is a cfg whose
// predicate holds only in test builds.
func cfgTestOnly(item *syntax.Node, src []byte) bool {
	attr := item.ChildOfType("attribute")
	if attr == nil || attr.ChildCount() == 0 || attr.Children[0].Text(src) != "cfg" {
		return false
	}
	args := attr.ChildByFieldName("arguments")
	if args == nil {
		return false
	}
	p := &cfgParser{toks: cfgTokens.FindAllString(args.Text(src), -1)}
	if !p.eat("(") {
		return false
	}
	return p.needsTest() && p.eat(")") && p.i == len(p.toks)
}

// cfgTokens splits a cfg predicate: identifiers, string literals and
// punctuation.
var cfgTokens = regexp.MustCompile(`\w+|"(?:[^"\\]|\\.)*"|\S`)

// cfgParser reads a cfg predicate (ident, ident = "lit", all(…), any(…),
// not(…)) and tells whether it requires test.
type cfgParser struct {
	toks []string
	i    int
}

func (p *cfgParser) eat(tok string) bool {
	if p.i < len(p.toks) && p.toks[p.i] == tok {
		p.i++
		return true
	}
	return false
}

// needsTest reads one predicate: all(…) needs test when one of its parts
// does, any(…) when every part does, not(…) never, a bare `test` does.
func (p *cfgParser) needsTest() bool {
	if p.i >= len(p.toks) {
		return false
	}
	head := p.toks[p.i]
	p.i++
	switch {
	case (head == "all" || head == "any" || head == "not") && p.eat("("):
		var parts []bool
		for !p.eat(")") {
			if p.i >= len(p.toks) {
				return false
			}
			parts = append(parts, p.needsTest())
			p.eat(",")
		}
		return combine(head, parts)
	case p.eat("="):
		p.i++ // the literal
		return false
	}
	return head == "test"
}

func combine(op string, parts []bool) bool {
	switch op {
	case "all":
		for _, b := range parts {
			if b {
				return true
			}
		}
		return false
	case "any":
		for _, b := range parts {
			if !b {
				return false
			}
		}
		return len(parts) > 0
	}
	return false // not
}

// RustTestChange reports whether a change to the Rust source file p (head
// path) touches its test code: a hunk's head lines inside a test span of
// the head file, or its base lines inside one of the base file (f.OldPath
// at commit; a deleted test is a test change too). An added file is a test
// change when it holds test code.
func RustTestChange(root, commit, p string, f *change.File) bool {
	head := RustTestSpans(readHead(root, p))
	if f.Whole {
		return len(head) > 0
	}
	var base [][2]int
	if f.OldPath != "" {
		base = RustTestSpans(showBase(root, commit, f.OldPath))
	}
	for _, h := range f.Hunks {
		if h.NewLines > 0 && overlaps(head, h.NewStart, h.NewStart+h.NewLines-1) ||
			h.OldLines > 0 && overlaps(base, h.OldStart, h.OldStart+h.OldLines-1) {
			return true
		}
	}
	return false
}

// overlaps reports whether lines lo..hi meet one of the spans.
func overlaps(spans [][2]int, lo, hi int) bool {
	for _, s := range spans {
		if s[0] <= hi && s[1] >= lo {
			return true
		}
	}
	return false
}
