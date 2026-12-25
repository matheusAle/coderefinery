package mutate

// Rust mutant schemata (schemata_rust.go): every site of a file behind a
// switch on its mutant id, in one instrumented copy of the file. Rust has
// no type checker here, so a switch never names a type: it is an if
// expression whose branches are the textual mutant and the original, each
// typed by rustc exactly where the original stood:
//
//	a + b    if __coderefinery_mutants::on(7) { a - b } else { a + b }
//
// Only one branch runs, so every operand is evaluated once, in order, with
// the moves, borrows and integer inference of the original (or of the
// textual mutant when the switch is on). The mutant branch is the textual
// mutant of the switched expression with no other switch in it (with one
// mutant active every other switch is off): its text is put on one line,
// comments dropped, so the file keeps every line; the original branch
// keeps its newlines and holds the switches nested in it. A switched
// expression is:
//
//   - a binary operator's expression; for && and || the whole chain of
//     && and || around it (the textual mutant regroups it: && binds
//     tighter than ||);
//   - a unary operator's expression (the operator deleted);
//   - a true/false literal;
//   - a 0/1 literal, or the binary, unary or cast expression right around
//     it, or the index expression it indexes when that is read as a value
//     (readAsValue: never a place, which a copy would stand for): the
//     mutant branch then holds the literal where rustc's deny-by-default
//     lints see it (x / 1 becomes x / 0, a[0] of a one-element array a[1]:
//     "this operation will panic at runtime" fails the textual mutant's
//     build, and the instrumented one's at that switch, which then falls
//     back).
//
// A switched expression gets parentheses where an if expression needs them
// (an operand, a receiver, a statement, a let-else initializer) and only
// there (unused_parens). The switches call a module appended to the end
// of the file (rustHelper: lines unchanged), which reads
// CODEREFINERY_MUTANT once per process.
//
// A site the switch cannot hold falls back (why in the run's note): it is
// not run-time code (a const or static item, a const fn, a const block, an
// enum discriminant, an array length, a const generic argument, an
// attribute), not an expression (a pattern, a tuple field index), inside a
// macro's tokens (a macro invocation's arguments or a macro_rules body:
// a macro may do anything with them), or its expression holds a string
// literal spanning lines (the mutant branch cannot be put on one line).
// Whatever the rules miss rustc rejects: the build maps each error to its
// switch and demotes it (schemata_rust.go).

import (
	"strconv"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/lang"
	"github.com/coderefinery-dev/coderefinery/internal/syntax"
)

// rustHelperModule is the module the switches call.
const rustHelperModule = "__coderefinery_mutants"

// rustSwitch is one site to switch: its ref, switch id and site.
type rustSwitch struct {
	ref  siteRef
	id   int
	site Site
}

// rustSpan is a switched site's byte span in the instrumented source.
type rustSpan struct {
	lo, hi int
	ref    siteRef
}

// rustEdit is one switch: the original span it replaces, its mutant
// branch, and how it is written there.
type rustEdit struct {
	lo, hi int
	plain  string // the textual mutant of [lo, hi), on one line
	ref    siteRef
	id     int
	paren  bool   // the expression stands where an if expression needs parentheses
	path   string // the helper module's path from the expression's module
}

// rustTyped is a parsed file: its leaves by span.
type rustTyped struct {
	data   []byte
	root   *syntax.Node
	leaves map[[2]int]*syntax.Node
}

// parseRust parses a Rust file for instrumentation; nil when it does not
// parse.
func parseRust(data []byte) *rustTyped {
	tree, err := lang.Parse("rust", data)
	if err != nil {
		return nil
	}
	r := &rustTyped{data: data, root: tree.Root, leaves: map[[2]int]*syntax.Node{}}
	visit(tree.Root, func(n *syntax.Node) {
		if len(n.Children) == 0 {
			r.leaves[[2]int{n.StartByte, n.EndByte}] = n
		}
	})
	return r
}

// instrumentRust is the file's source with each switch in place and the
// helper module appended, the switches' spans in it, and why each site it
// could not switch was left out. With no switch left the source is nil.
func instrumentRust(r *rustTyped, switches []rustSwitch) ([]byte, []rustSpan, map[siteRef]string) {
	skipped := map[siteRef]string{}
	var edits []rustEdit
	for _, sw := range switches {
		ed, why := r.edit(sw)
		if why != "" {
			skipped[sw.ref] = why
			continue
		}
		edits = append(edits, ed)
	}
	if len(edits) == 0 {
		return nil, nil, skipped
	}
	sortStable(edits, func(a, b rustEdit) bool {
		if a.lo != b.lo {
			return a.lo < b.lo
		}
		if a.hi != b.hi {
			return a.hi > b.hi
		}
		return a.id < b.id
	})
	w := &rustRenderer{data: r.data}
	w.render(0, len(r.data), edits, nil)
	if len(r.data) > 0 && r.data[len(r.data)-1] != '\n' {
		w.out.WriteByte('\n')
	}
	w.out.WriteString(rustHelper)
	return []byte(w.out.String()), w.spans, skipped
}

// rustRenderer writes the instrumented source.
type rustRenderer struct {
	data  []byte
	out   strings.Builder
	spans []rustSpan
}

// render writes data[lo:hi) with edits (sorted by start, longest first;
// each one inside [lo, hi), nested or disjoint) in place. A switch's
// original branch holds the edits inside it, an edit of the same span
// included (it then fills that branch: no parentheses).
func (w *rustRenderer) render(lo, hi int, edits []rustEdit, enclosing *rustEdit) {
	cur := lo
	for i := 0; i < len(edits); {
		e := edits[i]
		j := i + 1
		for j < len(edits) && edits[j].lo < e.hi {
			j++
		}
		w.out.Write(w.data[cur:e.lo])
		start := w.out.Len()
		paren := e.paren && (enclosing == nil || enclosing.lo != e.lo || enclosing.hi != e.hi)
		if paren {
			w.out.WriteByte('(')
		}
		w.out.WriteString("if " + e.path + "on(" + strconv.Itoa(e.id) + ") { " + e.plain + " } else { ")
		w.render(e.lo, e.hi, edits[i+1:j], &e)
		w.out.WriteString(" }")
		if paren {
			w.out.WriteByte(')')
		}
		w.spans = append(w.spans, rustSpan{lo: start, hi: w.out.Len(), ref: e.ref})
		cur = e.hi
		i = j
	}
	w.out.Write(w.data[cur:hi])
}

// rustOperandParents are the expressions in which an if expression
// standing for a child needs parentheses.
var rustOperandParents = map[string]bool{
	"binary_expression": true, "unary_expression": true, "type_cast_expression": true, "reference_expression": true,
	"try_expression": true, "await_expression": true, "range_expression": true, "let_chain": true,
	"expression_statement": true,
}

// edit is the switch of one site, or why it falls back.
func (r *rustTyped) edit(sw rustSwitch) (rustEdit, string) {
	s := sw.site
	leaf := r.leaves[[2]int{s.Start, s.End}]
	if leaf == nil || leaf.Parent == nil || string(r.data[s.Start:s.End]) != s.Original {
		return rustEdit{}, "no expression at the site"
	}
	if why := rustContext(leaf); why != "" {
		return rustEdit{}, why
	}
	parent := leaf.Parent
	var expr *syntax.Node
	switch {
	case parent.Type == "binary_expression" && leaf.Field == "operator":
		expr = parent
		if s.Original == "&&" || s.Original == "||" {
			for expr.Parent != nil && expr.Parent.Type == "binary_expression" && isLogical(r.operator(expr.Parent)) {
				expr = expr.Parent
			}
		}
	case parent.Type == "unary_expression" && parent.Children[0] == leaf:
		expr = parent
	case leaf.Type == "true" || leaf.Type == "false":
		expr = leaf
		if parent.Type == "boolean_literal" {
			expr = parent
		}
	case leaf.Type == "integer_literal":
		if parent.Type == "field_expression" && leaf.Field == "field" {
			return rustEdit{}, "tuple field index"
		}
		expr = leaf
		switch {
		case parent.Type == "binary_expression", parent.Type == "unary_expression",
			parent.Type == "type_cast_expression" && leaf.Field == "value":
			expr = parent
		case parent.Type == "index_expression" && parent.Children[0] != leaf && readAsValue(parent):
			expr = parent
		}
	default:
		return rustEdit{}, "no expression at the site"
	}
	lo, hi := expr.StartByte, expr.EndByte
	if multilineString(r.data, expr) {
		return rustEdit{}, "a string literal spanning lines in the expression"
	}
	return rustEdit{lo: lo, hi: hi, plain: r.plain(expr, s), ref: sw.ref, id: sw.id, paren: needsParens(expr),
		path: strings.Repeat("super::", modDepth(expr)) + rustHelperModule + "::"}, ""
}

// readAsValue reports whether expr's value is read where it stands (an
// operand, an argument, an initializer...), not used as a place: an index
// expression switched whole there reads the same element, while an
// assignment, a borrow or a method's &mut self would act on a copy.
func readAsValue(expr *syntax.Node) bool {
	p := expr.Parent
	if p == nil {
		return false
	}
	switch p.Type {
	case "binary_expression", "arguments", "return_expression", "tuple_expression", "array_expression":
		return true
	case "let_declaration", "field_initializer", "match_arm":
		return expr.Field == "value"
	case "type_cast_expression":
		return expr.Field == "value"
	case "assignment_expression", "compound_assignment_expr":
		return expr.Field == "right"
	case "unary_expression":
		return p.Children[0].Type == "-" || p.Children[0].Type == "!"
	}
	return false
}

// operator is a binary expression's operator text.
func (r *rustTyped) operator(n *syntax.Node) string {
	if op := n.ChildByFieldName("operator"); op != nil {
		return string(r.data[op.StartByte:op.EndByte])
	}
	return ""
}

func isLogical(op string) bool { return op == "&&" || op == "||" }

// needsParens reports whether an if expression standing for expr needs
// parentheses where expr stands: as an operand, a receiver, a callee, an
// indexed value, a statement of its own, or a let-else initializer.
func needsParens(expr *syntax.Node) bool {
	p := expr.Parent
	switch {
	case p == nil:
		return false
	case rustOperandParents[p.Type]:
		return true
	case p.Type == "field_expression":
		return expr.Field == "value"
	case p.Type == "call_expression":
		return expr.Field == "function"
	case p.Type == "index_expression":
		return len(p.Children) > 0 && p.Children[0] == expr
	case p.Type == "let_declaration":
		return p.ChildByFieldName("alternative") != nil
	}
	return false
}

// modDepth is how many inline modules hold n: the helper sits at the
// file's top level, super:: that many times up.
func modDepth(n *syntax.Node) int {
	depth := 0
	for cur := n.Parent; cur != nil; cur = cur.Parent {
		if cur.Type == "mod_item" {
			depth++
		}
	}
	return depth
}

// rustContext is why a site at leaf cannot be a switch where it stands
// ("" = it can): not run-time code, not an expression, or a macro's
// tokens.
func rustContext(leaf *syntax.Node) string {
	child := leaf
	for n := leaf.Parent; n != nil; child, n = n, n.Parent {
		switch n.Type {
		case "token_tree":
			for up := n.Parent; up != nil; up = up.Parent {
				if up.Type == "macro_definition" {
					return "macro_rules body"
				}
			}
			return "macro argument"
		case "macro_definition":
			return "macro_rules body"
		case "attribute_item", "inner_attribute_item", "attribute":
			return "attribute"
		case "const_item", "static_item":
			return "const or static item"
		case "const_block":
			return "const block"
		case "array_type":
			return "array length in a type"
		case "type_arguments", "const_parameter", "type_parameters":
			return "const generic argument"
		case "enum_variant":
			if child.Field == "value" {
				return "enum discriminant"
			}
		case "array_expression":
			if child.Field == "length" {
				return "array repeat length"
			}
		case "match_pattern":
			if child.Field != "condition" {
				return "pattern"
			}
		case "let_declaration", "parameter", "for_expression", "let_condition":
			if child.Field == "pattern" {
				return "pattern"
			}
		case "closure_parameters", "negative_literal":
			return "pattern"
		case "function_item":
			for _, c := range n.Children {
				if c.Type == "function_modifiers" {
					for _, m := range c.Children {
						if m.Type == "const" {
							return "const fn"
						}
					}
				}
			}
			return ""
		default:
			if strings.HasSuffix(n.Type, "_pattern") {
				return "pattern"
			}
		}
	}
	return ""
}

// multilineString reports whether a string literal inside n spans lines.
func multilineString(data []byte, n *syntax.Node) bool {
	found := false
	visit(n, func(c *syntax.Node) {
		if strings.Contains(c.Type, "string") && strings.ContainsRune(string(data[c.StartByte:c.EndByte]), '\n') {
			found = true
		}
	})
	return found
}

// plain is the textual mutant of expr on one line: the site replaced,
// line comments dropped, every other line break a space.
func (r *rustTyped) plain(expr *syntax.Node, s Site) string {
	var drop [][2]int
	visit(expr, func(c *syntax.Node) {
		if c.Type == "line_comment" {
			drop = append(drop, [2]int{c.StartByte, c.EndByte})
		}
	})
	var b strings.Builder
	for i := expr.StartByte; i < expr.EndByte; i++ {
		if i == s.Start {
			b.WriteString(s.Mutant)
			i = s.End - 1
			continue
		}
		skip := false
		for _, d := range drop {
			if d[0] <= i && i < d[1] {
				skip = true
				i = d[1] - 1
				break
			}
		}
		if skip {
			b.WriteByte(' ')
			continue
		}
		c := r.data[i]
		if c == '\n' || c == '\r' {
			c = ' '
		}
		b.WriteByte(c)
	}
	return b.String()
}

// rustHelper is the module appended to an instrumented file: the active
// mutant, read from CODEREFINERY_MUTANT once per process (an atomic, so
// no unsafe and no std version newer than 1.43), and the switch.
const rustHelper = `
#[doc(hidden)]
#[allow(dead_code, unused, non_snake_case, clippy::all)]
mod ` + rustHelperModule + ` {
    static ACTIVE: ::std::sync::atomic::AtomicUsize = ::std::sync::atomic::AtomicUsize::new(usize::MAX);

    #[inline]
    pub(super) fn on(k: usize) -> bool {
        let mut active = ACTIVE.load(::std::sync::atomic::Ordering::Relaxed);
        if active == usize::MAX {
            active = ::std::env::var("` + MutantEnv + `").ok().and_then(|v| v.parse().ok()).unwrap_or(0);
            ACTIVE.store(active, ::std::sync::atomic::Ordering::Relaxed);
        }
        active == k
    }
}
`
