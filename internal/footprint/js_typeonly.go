package footprint

import (
	"path/filepath"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/syntax"
)

// Type-only tests: a TypeScript test that asserts types and nothing at
// run time (`type t = Expect<Equal<A, B>>`, expectTypeOf, assertType, tsd's
// expectType/expectError, `satisfies`, `// @ts-expect-error`). The type
// checker judges it; runtime mutants cannot, so its kill count says nothing
// (ts-pattern, 2026-11-09: 168 of 177 zero-kill cases). refine reports these
// apart, out of the zero-kill and shadowed math.

// jsTypeAsserts are the calls that assert a type, not a value.
var jsTypeAsserts = map[string]bool{"expectTypeOf": true, "assertType": true, "expectType": true, "expectNotType": true,
	"expectAssignable": true, "expectNotAssignable": true, "expectError": true, "expectDeprecated": true, "expectNotDeprecated": true}

// jsRuntimeAsserts are the calls that assert a value at run time.
var jsRuntimeAsserts = map[string]bool{"expect": true, "assert": true, "should": true}

// TypeOnly is the ids of the cases whose test (a TypeScript/JavaScript
// it()/test() callback, found by its describe chain and title) holds a
// type assertion and no runtime one.
func TypeOnly(root string, cases []Case) map[string]bool {
	out := map[string]bool{}
	files := map[string]*jsTestFile{}
	for _, c := range cases {
		if c.File == "" || discover.LanguageOf(c.File) != "typescript" {
			continue
		}
		tf, ok := files[c.File]
		if !ok {
			tf = parseJSTest(root, filepath.Join(root, filepath.FromSlash(c.File)))
			files[c.File] = tf
		}
		if tf == nil {
			continue
		}
		if cb := tf.testCallback(c.Suite, c.Name); cb != nil && jsTypeOnly(cb, tf.src) {
			out[c.ID] = true
		}
	}
	return out
}

func jsTypeOnly(cb *syntax.Node, src []byte) bool {
	types, runtime := false, false
	syntax.Walk(cb, func(n *syntax.Node) bool {
		switch n.Type {
		case "type_alias_declaration", "satisfies_expression":
			types = true
		case "comment":
			types = types || strings.Contains(n.Text(src), "@ts-expect-error")
		case "call_expression":
			callee := jsCallee(n, src)
			types = types || jsTypeAsserts[callee]
			runtime = runtime || jsRuntimeAsserts[callee]
		}
		return !runtime
	})
	return types && !runtime
}
