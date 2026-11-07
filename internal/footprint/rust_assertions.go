package footprint

import (
	"strings"

	"github.com/matheusAle/coderefinery/internal/syntax"
)

func init() {
	assertionFinders["rust"] = rustAssertions
	caseFiles["rust"] = rustCaseFile
}

// rustAssertMacros are the std assertion macros.
var rustAssertMacros = map[string]bool{"assert": true, "assert_eq": true, "assert_ne": true,
	"debug_assert": true, "debug_assert_eq": true, "debug_assert_ne": true}

// rustAssertions: the test fn (the name's last segment, inside the mods its
// module path ends with) and, in its body (nested fn items excluded), every
// assert!/assert_eq!/assert_ne!/debug_assert*! invocation whose token tree
// holds a call (`assert!(matches!(parse(x), Ok(_)))` included; a
// capitalized callee such as Ok(..) is a constructor, not a call).
func rustAssertions(root *syntax.Node, src []byte, c Case) []*syntax.Node {
	segments := strings.Split(c.Name, "::")
	name, mods := segments[len(segments)-1], segments[:len(segments)-1]
	var fn *syntax.Node
	root.Descendants(func(n *syntax.Node) bool {
		if n.Type == "function_item" && identText(n, src) == name && endsWith(mods, rustMods(n, src)) {
			fn = n
		}
		return fn == nil
	})
	if fn == nil {
		return nil
	}
	body := fn.ChildByFieldName("body")
	if body == nil {
		return nil
	}
	var out []*syntax.Node
	syntax.Walk(body, func(n *syntax.Node) bool {
		switch n.Type {
		case "function_item":
			return false
		case "macro_invocation":
			path := rustPath(n.ChildByFieldName("macro"), src)
			if len(path) > 0 && rustAssertMacros[path[len(path)-1]] {
				if tree := n.ChildOfType("token_tree"); tree != nil && len(tokenCalls(tree, src)) > 0 {
					out = append(out, n)
				}
			}
			return false
		}
		return true
	})
	return out
}

// rustMods is the names of the mod items enclosing n, outermost first.
func rustMods(n *syntax.Node, src []byte) []string {
	var names []string
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Type == "mod_item" {
			names = append([]string{identText(p, src)}, names...)
		}
	}
	return names
}

// endsWith: suffix is the tail of list.
func endsWith(list, suffix []string) bool {
	return len(suffix) <= len(list) && sameStrings(list[len(list)-len(suffix):], suffix)
}
