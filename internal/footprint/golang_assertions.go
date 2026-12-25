package footprint

import (
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/syntax"
)

func init() { assertionFinders["go"] = goAssertions }

// goReporters are the testing.TB methods that fail a test.
var goReporters = map[string]bool{"Error": true, "Errorf": true, "Fatal": true, "Fatalf": true, "Fail": true, "FailNow": true}

// goAssertions: the test function (TestX of TestX/sub, closures included)
// and, in its body, every `if` whose then block reports a failure
// (t.Errorf, t.Fatal, ...) and whose initializer or condition holds a call
// (`if got := Quote(x); got != want { t.Errorf(...) }`), and every testify
// assert./require. call statement whose arguments after t hold a call.
func goAssertions(root *syntax.Node, src []byte, c Case) []*syntax.Node {
	top, _, _ := strings.Cut(c.Name, "/")
	var body *syntax.Node
	for _, n := range root.Children {
		if n.Type == "function_declaration" && identText(n, src) == top {
			body = n.ChildByFieldName("body")
		}
	}
	if body == nil {
		return nil
	}
	var out []*syntax.Node
	syntax.Walk(body, func(n *syntax.Node) bool {
		switch {
		case n.Type == "if_statement" && goReportsFailure(n, src) &&
			(holdsGoCall(n.ChildByFieldName("initializer")) || holdsGoCall(n.ChildByFieldName("condition"))):
			out = append(out, n)
			return false
		case n.Type == "call_expression" && n.Parent != nil && n.Parent.Type == "expression_statement" && goTestify(n, src):
			out = append(out, n)
			return false
		}
		return true
	})
	return out
}

// goSelector is the operand and field of a call's callee x.f, "" when the
// callee is not a selector on an identifier.
func goSelector(call *syntax.Node, src []byte) (operand, field string) {
	fn := call.ChildByFieldName("function")
	if fn == nil || fn.Type != "selector_expression" {
		return "", ""
	}
	op, f := fn.ChildByFieldName("operand"), fn.ChildByFieldName("field")
	if op == nil || f == nil || op.Type != "identifier" {
		return "", ""
	}
	return op.Text(src), f.Text(src)
}

// goReportsFailure: the if's then block has a t.Error*/t.Fatal*/t.Fail* call statement.
func goReportsFailure(ifStmt *syntax.Node, src []byte) bool {
	then := ifStmt.ChildByFieldName("consequence")
	if then == nil {
		return false
	}
	found := false
	syntax.Walk(then, func(n *syntax.Node) bool {
		if n.Type == "call_expression" && n.Parent != nil && n.Parent.Type == "expression_statement" {
			_, field := goSelector(n, src)
			found = found || goReporters[field]
		}
		return !found && n.Type != "func_literal" && (n == then || n.Type != "if_statement")
	})
	return found
}

// goTestify: assert.X(t, ...) or require.X(t, ...) with a call among the
// arguments after t.
func goTestify(call *syntax.Node, src []byte) bool {
	if pkg, _ := goSelector(call, src); pkg != "assert" && pkg != "require" {
		return false
	}
	args := call.ChildByFieldName("arguments")
	if args == nil {
		return false
	}
	named := args.NamedChildren()
	for _, a := range named[min(1, len(named)):] {
		if holdsGoCall(a) {
			return true
		}
	}
	return false
}

func holdsGoCall(n *syntax.Node) bool {
	if n == nil {
		return false
	}
	found := false
	syntax.Walk(n, func(x *syntax.Node) bool {
		found = found || x.Type == "call_expression"
		return !found
	})
	return found
}
