package footprint

import (
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/syntax"
)

func init() { assertionFinders["java"] = javaAssertions }

// javaAssertions: the test method (found by its class chain and its name
// without parameters) and, in its body (lambdas included), every expression
// statement that is an assertion call chain whose first call is assert*
// (unqualified or on a class: Assertions.assertEquals) and whose arguments
// hold a call: JUnit assertEquals/assertTrue/assertThrows..., AssertJ
// assertThat(actual).isX(...) (the whole chain; assertThat's argument must
// hold the call) and Hamcrest assertThat([reason,] actual, matcher) (the
// actual must hold it: a matcher is always a call).
func javaAssertions(root *syntax.Node, src []byte, c Case) []*syntax.Node {
	method := javaTestMethod(root, src, c.Suite, javaMethodName(c.Name))
	if method == nil {
		return nil
	}
	body := method.ChildByFieldName("body")
	if body == nil {
		return nil
	}
	var out []*syntax.Node
	syntax.Walk(body, func(n *syntax.Node) bool {
		if n.Type != "expression_statement" {
			return true
		}
		if named := n.NamedChildren(); len(named) == 1 && named[0].Type == "method_invocation" && javaAssertion(named[0], src) {
			out = append(out, named[0])
			return false
		}
		return true
	})
	return out
}

func javaAssertion(call *syntax.Node, src []byte) bool {
	first := call
	for obj := first.ChildByFieldName("object"); obj != nil && obj.Type == "method_invocation"; obj = first.ChildByFieldName("object") {
		first = obj
	}
	name := first.ChildByFieldName("name")
	if name == nil || !strings.HasPrefix(name.Text(src), "assert") {
		return false
	}
	if obj := first.ChildByFieldName("object"); obj != nil && !javaTypeName(obj, src) {
		return false
	}
	args := first.ChildByFieldName("arguments")
	if args == nil {
		return false
	}
	named := args.NamedChildren()
	if name.Text(src) == "assertThat" && len(named) >= 2 {
		return holdsJavaCall(named[len(named)-2])
	}
	for _, a := range named {
		if holdsJavaCall(a) {
			return true
		}
	}
	return false
}

func holdsJavaCall(n *syntax.Node) bool {
	found := false
	syntax.Walk(n, func(x *syntax.Node) bool {
		found = found || x.Type == "method_invocation" || x.Type == "object_creation_expression"
		return !found
	})
	return found
}
