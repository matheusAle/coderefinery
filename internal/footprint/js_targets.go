package footprint

// Direct targets and assertions of a JS/TS test, read from the test file
// with the repo's parser: the `it`/`test` callback is found by its describe
// chain and title, and the calls in it are resolved through the file's
// imports (ESM import and CommonJS require of relative paths) onto crap's
// functions: f() an imported function, new C() C's constructor, ns.f() a
// function of a namespace import, x.m() method m of an imported class.
// Helpers declared in the test file are transparent.

import (
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/crap"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/dry"
	"github.com/coderefinery-dev/coderefinery/internal/lang"
	"github.com/coderefinery-dev/coderefinery/internal/source"
	"github.com/coderefinery-dev/coderefinery/internal/syntax"
)

// jsBinding is an imported name: a source file and the name it exports
// ("" = the module object, a namespace import or a plain require).
type jsBinding struct {
	file, name string
}

// jsTestFile is one parsed test file.
type jsTestFile struct {
	src      []byte
	root     *syntax.Node
	bindings map[string]jsBinding
	helpers  map[string]*syntax.Node // local functions: name -> body
}

type jsTargets struct {
	root  string
	ix    *index
	files map[string]*jsTestFile
}

func newJSTargets(root string) *jsTargets {
	return &jsTargets{root: root, ix: newIndex(root), files: map[string]*jsTestFile{}}
}

// parseJSTest parses a test file (abs) and its import bindings; nil when it
// cannot be read or parsed.
func parseJSTest(root, abs string) *jsTestFile {
	text, err := source.Read(abs)
	if err != nil {
		return nil
	}
	tree, err := lang.ParseText(lang.GrammarFor(abs), text)
	if err != nil {
		return nil
	}
	tf := &jsTestFile{src: tree.Source, root: tree.Root, bindings: map[string]jsBinding{}, helpers: map[string]*syntax.Node{}}
	dir := filepath.Dir(abs)
	tree.Root.Descendants(func(n *syntax.Node) bool {
		switch n.Type {
		case "import_statement":
			tf.importStatement(root, dir, n)
		case "variable_declarator":
			tf.declarator(root, dir, n)
		case "function_declaration":
			if name := n.ChildByFieldName("name"); name != nil && n.ChildByFieldName("body") != nil {
				tf.helpers[name.Text(tf.src)] = n.ChildByFieldName("body")
			}
		}
		return true
	})
	return tf
}

func (tf *jsTestFile) importStatement(root, dir string, n *syntax.Node) {
	spec := n.ChildByFieldName("source")
	if spec == nil {
		return
	}
	file := resolveJSImport(root, dir, jsStringValue(spec, tf.src))
	clause := n.ChildOfType("import_clause")
	if file == "" || clause == nil {
		return
	}
	for _, c := range clause.Children {
		switch c.Type {
		case "identifier":
			tf.bindings[c.Text(tf.src)] = jsBinding{file, "default"}
		case "namespace_import":
			if id := c.ChildOfType("identifier"); id != nil {
				tf.bindings[id.Text(tf.src)] = jsBinding{file, ""}
			}
		case "named_imports":
			for _, s := range c.Children {
				if s.Type != "import_specifier" {
					continue
				}
				name, alias := s.ChildByFieldName("name"), s.ChildByFieldName("alias")
				if name == nil {
					continue
				}
				local := name
				if alias != nil {
					local = alias
				}
				tf.bindings[local.Text(tf.src)] = jsBinding{file, name.Text(tf.src)}
			}
		}
	}
}

// declarator: `const x = require("./m")`, `const { a, b: c } = require("./m")`,
// and local arrow/function helpers.
func (tf *jsTestFile) declarator(root, dir string, n *syntax.Node) {
	name, value := n.ChildByFieldName("name"), n.ChildByFieldName("value")
	if name == nil || value == nil {
		return
	}
	if value.Type == "arrow_function" || value.Type == "function_expression" || value.Type == "function" {
		if body := value.ChildByFieldName("body"); body != nil && name.Type == "identifier" {
			tf.helpers[name.Text(tf.src)] = body
		}
		return
	}
	if value.Type != "call_expression" || jsCallee(value, tf.src) != "require" {
		return
	}
	args := value.ChildByFieldName("arguments")
	if args == nil || len(args.NamedChildren()) != 1 {
		return
	}
	file := resolveJSImport(root, dir, jsStringValue(args.NamedChildren()[0], tf.src))
	if file == "" {
		return
	}
	switch name.Type {
	case "identifier":
		tf.bindings[name.Text(tf.src)] = jsBinding{file, ""}
	case "object_pattern":
		for _, p := range name.NamedChildren() {
			switch p.Type {
			case "shorthand_property_identifier_pattern":
				tf.bindings[p.Text(tf.src)] = jsBinding{file, p.Text(tf.src)}
			case "pair_pattern":
				key, val := p.ChildByFieldName("key"), p.ChildByFieldName("value")
				if key != nil && val != nil && val.Type == "identifier" {
					tf.bindings[val.Text(tf.src)] = jsBinding{file, key.Text(tf.src)}
				}
			}
		}
	}
}

var jsSourceSuffixes = []string{"", ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs",
	"/index.ts", "/index.tsx", "/index.js", "/index.jsx", "/index.mjs"}

// resolveJSImport is a specifier's source file, repo-relative: a relative
// one from dir, a bare one through a node_modules workspace link
// (resolveJSPackage); "" for a dependency, an alias or a file that does not
// exist. TypeScript's "./m.js" naming "./m.ts" is followed.
func resolveJSImport(root, dir, spec string) string {
	if !strings.HasPrefix(spec, "./") && !strings.HasPrefix(spec, "../") {
		return resolveJSPackage(root, dir, spec)
	}
	return jsSourceFile(root, filepath.Join(dir, filepath.FromSlash(spec)))
}

// jsSourceFile is the source file a module path names (base itself, with
// an extension, or its index), repo-relative; "" when none exists.
func jsSourceFile(root, base string) string {
	cands := []string{}
	for _, s := range jsSourceSuffixes {
		cands = append(cands, base+s)
	}
	if ext := filepath.Ext(base); ext == ".js" || ext == ".mjs" || ext == ".cjs" || ext == ".jsx" {
		stem := strings.TrimSuffix(base, ext)
		cands = append(cands, stem+".ts", stem+".tsx", stem+".mts", stem+".cts")
	}
	for _, c := range cands {
		if discover.IsFile(c) && discover.LanguageOf(c) != "" {
			if rel, ok := discover.RelativeTo(discover.Resolve(c), root); ok {
				return rel
			}
		}
	}
	return ""
}

// jsStringValue is a string literal's content ("" for anything else).
func jsStringValue(n *syntax.Node, src []byte) string {
	switch n.Type {
	case "string":
		t := n.Text(src)
		if len(t) >= 2 {
			return t[1 : len(t)-1]
		}
	case "template_string":
		if n.ChildOfType("template_substitution") == nil {
			t := n.Text(src)
			return t[1 : len(t)-1]
		}
	}
	return ""
}

// jsCallee is the base name of a call's callee chain: it.each(...)(...) ->
// it, test.only(...) -> test, f(...) -> f.
func jsCallee(call *syntax.Node, src []byte) string {
	fn := call.ChildByFieldName("function")
	for fn != nil {
		switch fn.Type {
		case "identifier":
			return fn.Text(src)
		case "member_expression":
			fn = fn.ChildByFieldName("object")
		case "call_expression":
			fn = fn.ChildByFieldName("function")
		default:
			return ""
		}
	}
	return ""
}

var (
	jsTestNames  = map[string]bool{"it": true, "test": true, "xit": true, "xtest": true, "fit": true}
	jsSuiteNames = map[string]bool{"describe": true, "suite": true, "xdescribe": true, "fdescribe": true, "context": true}
	jsFormat     = regexp.MustCompile(`%[sdifjoOpc#%]|\$[A-Za-z_][\w.]*`)
)

// jsTitle is a test/describe call's title and its callback (the last
// function argument).
func jsTitle(call *syntax.Node, src []byte) (string, *syntax.Node) {
	args := call.ChildByFieldName("arguments")
	if args == nil {
		return "", nil
	}
	named := args.NamedChildren()
	if len(named) == 0 {
		return "", nil
	}
	var cb *syntax.Node
	for _, a := range named[1:] {
		if a.Type == "arrow_function" || a.Type == "function_expression" || a.Type == "function" {
			cb = a
		}
	}
	return jsStringValue(named[0], src), cb
}

// titleMatches: the JUnit title equals the literal, or matches it as a
// printf/$-template (it.each).
func titleMatches(title, want string) bool {
	if title == want {
		return true
	}
	if !jsFormat.MatchString(title) {
		return false
	}
	parts := jsFormat.Split(title, -1)
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	re, err := regexp.Compile("^" + strings.Join(parts, ".*") + "$")
	return err == nil && re.MatchString(want)
}

// testCallback finds the callback of the test suites... > name: describe
// calls are followed by title, a test call must sit directly in the scope.
func (tf *jsTestFile) testCallback(suites []string, name string) *syntax.Node {
	var found *syntax.Node
	var search func(scope *syntax.Node, suites []string)
	search = func(scope *syntax.Node, suites []string) {
		syntax.Walk(scope, func(n *syntax.Node) bool {
			if found != nil {
				return false
			}
			if n == scope || n.Type != "call_expression" {
				return true
			}
			callee := jsCallee(n, tf.src)
			switch {
			case jsSuiteNames[callee]:
				title, cb := jsTitle(n, tf.src)
				if len(suites) > 0 && cb != nil && titleMatches(title, suites[0]) {
					search(cb, suites[1:])
				}
				return false
			case jsTestNames[callee]:
				title, cb := jsTitle(n, tf.src)
				if len(suites) == 0 && cb != nil && titleMatches(title, name) {
					found = cb
				}
				return false
			}
			return true
		})
	}
	search(tf.root, suites)
	return found
}

func (t *jsTargets) file(rel string) *jsTestFile {
	if tf, ok := t.files[rel]; ok {
		return tf
	}
	tf := parseJSTest(t.root, filepath.Join(t.root, filepath.FromSlash(rel)))
	t.files[rel] = tf
	return tf
}

// of is a test's direct targets; nil when its callback is not found.
func (t *jsTargets) of(test JSTest) []Target {
	if len(test.Names) == 0 {
		return []Target{}
	}
	rel, ok := discover.RelativeTo(discover.Resolve(test.File), t.root)
	if !ok {
		return []Target{}
	}
	tf := t.file(rel)
	if tf == nil {
		return []Target{}
	}
	cb := tf.testCallback(test.Names[:len(test.Names)-1], test.Names[len(test.Names)-1])
	if cb == nil {
		return []Target{}
	}
	out := []Target{}
	seen := map[Target]bool{}
	visited := map[*syntax.Node]bool{}
	var walk func(body *syntax.Node)
	walk = func(body *syntax.Node) {
		if visited[body] {
			return
		}
		visited[body] = true
		syntax.Walk(body, func(n *syntax.Node) bool {
			if n.Type != "call_expression" && n.Type != "new_expression" {
				return true
			}
			if helper := tf.helperCalled(n); helper != nil {
				walk(helper)
			}
			for _, fn := range t.resolve(tf, n) {
				target := Target{File: fn.File, Line: fn.StartLine, Name: fn.Name}
				if !seen[target] {
					seen[target] = true
					out = append(out, target)
				}
			}
			return true
		})
	}
	walk(cb)
	return out
}

func (tf *jsTestFile) helperCalled(call *syntax.Node) *syntax.Node {
	if call.Type != "call_expression" {
		return nil
	}
	if fn := call.ChildByFieldName("function"); fn != nil && fn.Type == "identifier" {
		return tf.helpers[fn.Text(tf.src)]
	}
	return nil
}

// moduleOf is crap's namespace of a source file's top-level functions.
func (t *jsTargets) moduleOf(rel string) string {
	return crap.TypeScriptModuleNamespace(filepath.Join(t.root, filepath.FromSlash(rel)), t.root)
}

// resolve maps one call or new expression onto crap's functions.
func (t *jsTargets) resolve(tf *jsTestFile, n *syntax.Node) []*Func {
	if n.Type == "new_expression" {
		ctor := n.ChildByFieldName("constructor")
		if ctor == nil || ctor.Type != "identifier" {
			return nil
		}
		b, ok := tf.bindings[ctor.Text(tf.src)]
		if !ok || b.name == "" || b.name == "default" {
			return nil
		}
		b = t.follow(b)
		return t.named(b.file, t.moduleOf(b.file)+"."+b.name, "constructor")
	}
	fn := n.ChildByFieldName("function")
	if fn == nil {
		return nil
	}
	switch fn.Type {
	case "identifier":
		b, ok := tf.bindings[fn.Text(tf.src)]
		if !ok || b.name == "" || b.name == "default" {
			return nil
		}
		b = t.follow(b)
		return t.named(b.file, t.moduleOf(b.file), b.name)
	case "member_expression":
		obj, prop := fn.ChildByFieldName("object"), fn.ChildByFieldName("property")
		if obj == nil || prop == nil {
			return nil
		}
		method := prop.Text(tf.src)
		if obj.Type == "identifier" {
			if b, ok := tf.bindings[obj.Text(tf.src)]; ok {
				if b.name != "" && b.name != "default" {
					b = t.follow(b) // a namespace re-exported by a barrel (export { Pattern as P })
				}
				if b.name == "" {
					b = t.follow(jsBinding{b.file, method})
					return t.named(b.file, t.moduleOf(b.file), b.name)
				}
			}
		}
		var out []*Func
		for _, b := range tf.bindings { // x.m(): m of a class the test imports
			if b.name != "" && b.name != "default" {
				b = t.follow(b)
				out = append(out, t.named(b.file, t.moduleOf(b.file)+"."+b.name, method)...)
			}
		}
		sortFuncs(out)
		return out
	}
	return nil
}

// follow resolves an imported name through the re-exports of a barrel
// file (index.ts: `export { f } from "./f"`, `export { X as Y }` of an
// import, `export * from "./m"`) to the file that defines it, like the Rust
// reader follows `pub use` (bug 7 of docs/design-cli.md §6). A name the
// file defines, or cannot follow, stays as it is.
func (t *jsTargets) follow(b jsBinding) jsBinding {
	if found, ok := t.followFrom(b, 0); ok {
		return found
	}
	return b
}

func (t *jsTargets) defines(b jsBinding) bool {
	sf := t.ix.file(b.file)
	if sf == nil {
		return false
	}
	module := t.moduleOf(b.file)
	for _, fn := range sf.funcs {
		if fn.Namespace == module && fn.Name == b.name || fn.Namespace == module+"."+b.name {
			return true
		}
	}
	return false
}

func (t *jsTargets) followFrom(b jsBinding, depth int) (jsBinding, bool) {
	if depth > 8 || b.name == "" || b.name == "default" {
		return b, false
	}
	if t.defines(b) {
		return b, true
	}
	tf := t.file(b.file)
	if tf == nil {
		return b, false
	}
	dir := filepath.Dir(filepath.Join(t.root, filepath.FromSlash(b.file)))
	var stars []string
	for _, n := range tf.root.Children {
		if n.Type != "export_statement" {
			continue
		}
		from := ""
		if spec := n.ChildByFieldName("source"); spec != nil {
			if from = resolveJSImport(t.root, dir, jsStringValue(spec, tf.src)); from == "" {
				continue
			}
		}
		if clause := n.ChildOfType("export_clause"); clause != nil {
			for _, sp := range clause.Children {
				name, alias := sp.ChildByFieldName("name"), sp.ChildByFieldName("alias")
				if sp.Type != "export_specifier" || name == nil {
					continue
				}
				exported := name
				if alias != nil {
					exported = alias
				}
				if exported.Text(tf.src) != b.name {
					continue
				}
				if from != "" {
					return t.followFrom(jsBinding{from, name.Text(tf.src)}, depth+1)
				}
				if local, ok := tf.bindings[name.Text(tf.src)]; ok {
					if local.name == "" {
						return local, true // a namespace re-exported: import * as P
					}
					return t.followFrom(local, depth+1)
				}
			}
			continue
		}
		if from != "" && n.ChildOfType("namespace_export") == nil && n.ChildOfType("*") != nil {
			stars = append(stars, from)
		}
	}
	for _, from := range stars {
		if found, ok := t.followFrom(jsBinding{from, b.name}, depth+1); ok {
			return found, true
		}
	}
	return b, false
}

func (t *jsTargets) named(rel, namespace, name string) []*Func {
	sf := t.ix.file(rel)
	if sf == nil {
		return nil
	}
	if fn := sf.named(namespace, name); fn != nil {
		return []*Func{fn}
	}
	return nil
}

// jsAssertions: in the test's callback (found like the targets), every
// expression statement that is an assertion whose arguments hold a call:
// expect(<call>)...toX(...) (the whole chain), assert(...)/assert.x(...)
// and t.x(...) (node:test, tap).
func jsAssertions(root *syntax.Node, src []byte, c Case) []*syntax.Node {
	tf := &jsTestFile{src: src, root: root}
	cb := tf.testCallback(c.Suite, c.Name)
	if cb == nil {
		return nil
	}
	var out []*syntax.Node
	syntax.Walk(cb, func(n *syntax.Node) bool {
		if n.Type != "expression_statement" {
			return true
		}
		expr := n.NamedChildren()
		if len(expr) == 0 {
			return false
		}
		call := expr[0]
		if call.Type == "await_expression" && len(call.NamedChildren()) > 0 {
			call = call.NamedChildren()[0]
		}
		if call.Type == "call_expression" && jsAssertionHoldsCall(call, src) {
			out = append(out, call)
		}
		return false
	})
	return out
}

// jsAssertionHoldsCall: the chain's root is expect(...) whose arguments
// hold a call, or assert/t whose outermost arguments hold one.
func jsAssertionHoldsCall(call *syntax.Node, src []byte) bool {
	switch jsCallee(call, src) {
	case "expect":
		inner := call
		for inner != nil {
			fn := inner.ChildByFieldName("function")
			if fn != nil && fn.Type == "identifier" {
				break
			}
			for fn != nil && fn.Type == "member_expression" {
				fn = fn.ChildByFieldName("object")
			}
			if fn == nil || fn.Type != "call_expression" {
				return false
			}
			inner = fn
		}
		return inner != nil && jsHoldsCall(inner.ChildByFieldName("arguments"))
	case "assert", "t":
		return jsHoldsCall(call.ChildByFieldName("arguments"))
	}
	return false
}

func jsHoldsCall(n *syntax.Node) bool {
	found := false
	if n == nil {
		return false
	}
	syntax.Walk(n, func(x *syntax.Node) bool {
		if x.Type == "call_expression" || x.Type == "new_expression" {
			found = true
		}
		return !found
	})
	return found
}

func init() {
	assertionFinders["typescript"] = jsAssertions
	assertionPrints["typescript"] = jsAssertionPrint
}

// jsAssertionPrint is dry's fingerprint, except that a function declared
// in the test (`const f = (input) => match(input)…`) is printed as its
// definition: `expect(f({})).toBe(true)` in three tests whose f differ is
// not one assertion (ts-pattern, 2026-11-09).
func jsAssertionPrint(n *syntax.Node, src []byte) string {
	print := dry.Pr(dry.Normalize(n, src))
	locals := map[string]string{} // functions declared in the enclosing functions (the test, its describes)
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Type != "arrow_function" && p.Type != "function_expression" && p.Type != "function" {
			continue
		}
		syntax.Walk(p, func(x *syntax.Node) bool {
			if x != p && (x.Type == "arrow_function" || x.Type == "function_expression" || x.Type == "function") {
				return false // another scope: its own ancestors walk covers it
			}
			if x.Type != "variable_declarator" {
				return true
			}
			name, value := x.ChildByFieldName("name"), x.ChildByFieldName("value")
			if name != nil && name.Type == "identifier" && value != nil && (value.Type == "arrow_function" || value.Type == "function_expression") {
				if v := dry.Normalize(value, src); v != nil && locals[name.Text(src)] == "" { // the innermost scope's wins
					locals[name.Text(src)] = dry.Pr(v)
				}
			}
			return true
		})
	}
	names := make([]string, 0, len(locals))
	for name := range locals {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		print = strings.ReplaceAll(print, `[:symbol "`+name+`"]`, "[:local "+locals[name]+"]")
	}
	return print
}
