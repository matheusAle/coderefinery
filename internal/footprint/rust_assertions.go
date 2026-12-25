package footprint

import (
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/dry"
	"github.com/coderefinery-dev/coderefinery/internal/syntax"
)

func init() {
	assertionFinders["rust"] = rustAssertions
	assertionPrints["rust"] = rustAssertionPrint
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

// rustAssertionPrint fingerprints an assertion macro. A macro's arguments
// are a flat token tree, which dry's normalizer turns into bare symbols:
// `assert!(a.is_empty())` and `assert_eq!(b.is_unique(), x)` would print
// alike. Here the macro's name and every name written as a call or a path
// head (`f(`, `.m(`, `Type::`, `matches!`) keep their spelling; other names
// are :symbol and literals :literal, as dry has them.
func rustAssertionPrint(n *syntax.Node, src []byte) string {
	out := dry.List(dry.K(n.Type))
	if m := n.ChildByFieldName("macro"); m != nil {
		out.Items = append(out.Items, dry.List(dry.K("symbol"), dry.Str(strings.Join(rustPath(m, src), "::"))))
	}
	if tree := n.ChildOfType("token_tree"); tree != nil {
		out.Items = append(out.Items, rustTokenPrint(tree, src))
	}
	return dry.Pr(out)
}

func rustTokenPrint(tree *syntax.Node, src []byte) *dry.Value {
	out := dry.List(dry.K("token_tree"))
	kids := tree.Children
	for i, k := range kids {
		switch {
		case k.Type == "token_tree":
			out.Items = append(out.Items, rustTokenPrint(k, src))
		case k.Type == "identifier":
			next := ""
			if i+1 < len(kids) {
				next = kids[i+1].Text(src)
			}
			if strings.HasPrefix(next, "(") && kids[i+1].Type == "token_tree" || next == "::" || next == "!" {
				out.Items = append(out.Items, dry.List(dry.K("symbol"), dry.Str(k.Text(src))))
			} else {
				out.Items = append(out.Items, dry.K("symbol"))
			}
		case strings.HasSuffix(k.Type, "_literal") || k.Type == "true" || k.Type == "false":
			out.Items = append(out.Items, dry.K("literal"))
		case k.Type == "(" || k.Type == ")" || k.Type == "[" || k.Type == "]" || k.Type == "{" || k.Type == "}":
		default:
			out.Items = append(out.Items, dry.Str(k.Text(src)))
		}
	}
	return out
}
