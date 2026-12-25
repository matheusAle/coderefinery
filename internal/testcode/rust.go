// Package testcode finds the test-only code inside a source file: the code
// a test build compiles and a normal build does not. Change impact reads it
// to tell a test change from a source change; coverage and CRAP leave it
// out, so a file's test code is never in a denominator, whichever tool or
// parser reports the file.
package testcode

// Rust inline test code: a crate source file may hold test-only items
// beside its source. By convention the unit tests sit in a `#[cfg(test)]
// mod tests { ... }` at the end of the file, but a test-only item can come
// anywhere (ripgrep's globset/src/glob.rs has a `#[cfg(test)] struct` at
// line 162, before most of the source; final benchmark 2026-11-09, bug 1).

import (
	"regexp"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/lang"
	"github.com/coderefinery-dev/coderefinery/internal/syntax"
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
	var items []testItemAt
	rustTestItems(tree.Root, tree.Source, &items)
	return spansOf(items)
}

// testItemAt is a test item and the line its first attribute starts on.
type testItemAt struct {
	node *syntax.Node
	lo   int
}

func spansOf(items []testItemAt) [][2]int {
	var spans [][2]int
	for _, it := range items {
		spans = append(spans, [2]int{it.lo, it.node.EndLine()})
	}
	return spans
}

// rustTestItems adds the test items among the children of a source file or
// declaration list, descending into the items that are not test code (an
// impl block or a plain module may hold a test-only fn or module).
func rustTestItems(list *syntax.Node, src []byte, items *[]testItemAt) {
	for _, c := range list.Children {
		if c.Type == "inner_attribute_item" && cfgTestOnly(c, src) {
			whole := list
			if list.Parent != nil {
				whole = list.Parent
			}
			*items = append(*items, testItemAt{whole, whole.StartLine()})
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
			*items = append(*items, testItemAt{c, lo})
		} else if body := c.ChildOfType("declaration_list"); body != nil {
			rustTestItems(body, src, items)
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

// RustTestCode is the test code coverage leaves out of a Rust file as line
// spans: RustTestNodes' items, each from its first attribute. nil when the
// file does not parse: its lines stay as the tool reports them.
func RustTestCode(text string) [][2]int {
	if !strings.Contains(text, "test") {
		return nil
	}
	tree, err := lang.ParseText("rust", text)
	if err != nil {
		return nil
	}
	return spansOf(rustTestCode(tree.Root, tree.Source))
}

// RustTestNodes is the test code of a parsed Rust file, coverage's and
// CRAP's one rule: RustTestSpans' items (`#[cfg(test)]` items, test
// functions, a module an inner #![cfg(test)] marks) and every `mod tests`
// item whatever its attributes (upstream crap does not score a function
// inside one). A node inside one of them is test code.
func RustTestNodes(root *syntax.Node, src []byte) []*syntax.Node {
	var out []*syntax.Node
	for _, it := range rustTestCode(root, src) {
		out = append(out, it.node)
	}
	return out
}

func rustTestCode(root *syntax.Node, src []byte) []testItemAt {
	var items []testItemAt
	rustTestItems(root, src, &items)
	syntax.Walk(root, func(n *syntax.Node) bool {
		if n.Type == "mod_item" {
			if name := n.ChildByFieldName("name"); name != nil && name.Text(src) == "tests" && !inside(items, n) {
				items = append(items, testItemAt{n, n.StartLine()})
			}
		}
		return true
	})
	return items
}

// inside reports whether n is one of the items or below one.
func inside(items []testItemAt, n *syntax.Node) bool {
	for p := n; p != nil; p = p.Parent {
		for _, it := range items {
			if it.node == p {
				return true
			}
		}
	}
	return false
}

// In reports whether line is inside one of spans.
func In(spans [][2]int, line int) bool {
	for _, s := range spans {
		if line >= s[0] && line <= s[1] {
			return true
		}
	}
	return false
}
