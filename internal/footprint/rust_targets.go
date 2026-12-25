package footprint

// Direct targets of a Rust test, statically: the crate functions and methods
// its #[test] fn body calls, inside macro token trees too (assert_eq!(f(x),
// ..)). The test fn is found from its nextest binary id and name: the binary
// names the crate root (src/lib.rs, src/main.rs, src/bin/<x>.rs,
// tests/<x>.rs, conventional layouts only) and the name's module path is
// followed through inline `mod m { }` and `mod m;` files. Paths resolve to
// crap's namespaces (crate::module::Type): `crate::`, `self::`, `super::`,
// the crate's own name, and the `use` declarations of the test's module and
// body (aliases, lists and globs). A method call `x.m()` names every method
// m of the types imported there or defined in the test's module and the glob
// imported ones (receiver types are not inferred). A call to a helper fn of
// the test's own module is followed into the helper.

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/coderefinery-dev/coderefinery/internal/crap"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/lang"
	"github.com/coderefinery-dev/coderefinery/internal/source"
	"github.com/coderefinery-dev/coderefinery/internal/syntax"
	"github.com/coderefinery-dev/coderefinery/internal/testresult"
)

// rustSource is one parsed .rs file.
type rustSource struct {
	rel  string // repo-relative
	src  []byte
	root *syntax.Node
}

func parseRust(root, rel string) *rustSource {
	text, err := source.Read(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return nil
	}
	tree, err := lang.ParseText("rust", text)
	if err != nil {
		return nil
	}
	return &rustSource{rel: rel, src: tree.Source, root: tree.Root}
}

// rustTestFn is a test function found from its nextest binary and name.
type rustTestFn struct {
	file   *rustSource
	fn     *syntax.Node // the function_item
	scope  *syntax.Node // its module's items: source_file or a mod's declaration_list
	module []string     // its module path, crate name first (crap's namespace)
}

// rustCrateRoots are the root files of a nextest binary id, relative to the
// crate dir: <pkg> (lib, else main), <pkg>::bin/<x>, <pkg>::<x> (tests/).
func rustCrateRoots(binary, crateName string) []string {
	_, kind, ok := strings.Cut(binary, "::")
	switch {
	case !ok:
		return []string{"src/lib.rs", "src/main.rs"}
	case strings.HasPrefix(kind, "bin/"):
		x := strings.TrimPrefix(kind, "bin/")
		roots := []string{"src/bin/" + x + ".rs", "src/bin/" + x + "/main.rs"}
		if strings.ReplaceAll(x, "-", "_") == crateName {
			roots = append(roots, "src/main.rs")
		}
		return roots
	case strings.Contains(kind, "/"):
		return nil // examples and benches
	}
	return []string{"tests/" + kind + ".rs", "tests/" + kind + "/main.rs"}
}

// findRustTest finds the test fn of binary::name under the crate at dir
// (moduleRel: dir relative to the repo root, "." at the root).
func findRustTest(root, moduleRel, binary, name string, parse func(root, rel string) *rustSource) *rustTestFn {
	prefix := ""
	if moduleRel != "." && moduleRel != "" {
		prefix = moduleRel + "/"
	}
	dir := filepath.Join(root, filepath.FromSlash(moduleRel))
	crateName, _, _ := crap.RustCrateName(filepath.Join(dir, "Cargo.toml"))
	segments := strings.Split(name, "::")
	mods, fnName := segments[:len(segments)-1], segments[len(segments)-1]
	for _, r := range rustCrateRoots(binary, crateName) {
		if !discover.IsFile(filepath.Join(dir, filepath.FromSlash(r))) {
			continue
		}
		file := parse(root, prefix+r)
		if file == nil {
			return nil
		}
		module := []string{crateName}
		if strings.HasPrefix(r, "tests/") {
			module = []string{strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(r, "tests/"), ".rs"), "/main")}
		}
		scope, childDir := file.root, filepath.Dir(prefix+r)
		for _, m := range mods {
			module = append(module, m)
			item := rustChild(scope, file.src, "mod_item", m)
			if item == nil {
				return nil
			}
			if body := item.ChildByFieldName("body"); body != nil {
				scope, childDir = body, childDir+"/"+m
				continue
			}
			next := ""
			for _, cand := range []string{childDir + "/" + m + ".rs", childDir + "/" + m + "/mod.rs"} {
				if discover.IsFile(filepath.Join(root, filepath.FromSlash(cand))) {
					next = cand
					break
				}
			}
			if next == "" {
				return nil
			}
			if file = parse(root, next); file == nil {
				return nil
			}
			scope, childDir = file.root, childDir+"/"+m
		}
		if fn := rustChild(scope, file.src, "function_item", fnName); fn != nil {
			return &rustTestFn{file: file, fn: fn, scope: scope, module: module}
		}
		return nil
	}
	return nil
}

// rustChild is the item of this type and name directly in scope.
func rustChild(scope *syntax.Node, src []byte, typ, name string) *syntax.Node {
	for _, n := range scope.Children {
		if n.Type == typ && identText(n, src) == name {
			return n
		}
	}
	return nil
}

// rustCaseFile is the source file of a Rust test whose results have none
// (unit tests in src/: their nextest id names the binary, not a file).
func rustCaseFile(root, moduleRel string, c Case) string {
	binary, ok := strings.CutSuffix(c.ID, "::"+c.Name)
	if !ok {
		return ""
	}
	if t := findRustTest(root, rustCrateRel(root, moduleRel, binary), binary, c.Name, parseRust); t != nil {
		return t.file.rel
	}
	return ""
}

// rustPath is the segments of a path node (a::b::C, crate, super, self).
func rustPath(n *syntax.Node, src []byte) []string {
	if n == nil {
		return nil
	}
	switch n.Type {
	case "scoped_identifier", "scoped_type_identifier":
		return append(rustPath(n.ChildByFieldName("path"), src), identText(n, src))
	case "identifier", "type_identifier", "crate", "super", "self":
		return []string{n.Text(src)}
	}
	return nil
}

// rustScope is what names mean inside a test's module: its path, the
// aliases its `use` declarations bring in and the modules they glob.
type rustScope struct {
	module  []string
	aliases map[string][]string // name -> path (unresolved)
	globs   [][]string
	crates  map[string]bool // other crates of the repo: a path headed by one is absolute
}

// addUse records one use tree under prefix.
func (s *rustScope) addUse(n *syntax.Node, src []byte, prefix []string) {
	switch n.Type {
	case "use_as_clause":
		if alias := n.ChildByFieldName("alias"); alias != nil {
			s.aliases[alias.Text(src)] = append(append([]string{}, prefix...), rustPath(n.ChildByFieldName("path"), src)...)
		}
	case "scoped_use_list":
		full := append(append([]string{}, prefix...), rustPath(n.ChildByFieldName("path"), src)...)
		if list := n.ChildByFieldName("list"); list != nil {
			s.addUse(list, src, full)
		}
	case "use_list":
		for _, c := range n.NamedChildren() {
			s.addUse(c, src, prefix)
		}
	case "use_wildcard":
		for _, c := range n.NamedChildren() {
			s.globs = append(s.globs, append(append([]string{}, prefix...), rustPath(c, src)...))
		}
	case "self":
		if len(prefix) > 0 {
			s.aliases[prefix[len(prefix)-1]] = prefix
		}
	default:
		if path := rustPath(n, src); len(path) > 0 {
			s.aliases[path[len(path)-1]] = append(append([]string{}, prefix...), path...)
		}
	}
}

// resolve turns a path as written into crap's namespace segments.
func (s *rustScope) resolve(path []string, crateName string, depth int) []string {
	if len(path) == 0 || depth > 8 {
		return nil
	}
	head, rest := path[0], path[1:]
	switch head {
	case "crate":
		return append([]string{crateName}, rest...)
	case "self":
		return append(append([]string{}, s.module...), rest...)
	case "super":
		levels := 1
		for len(rest) > 0 && rest[0] == "super" {
			levels, rest = levels+1, rest[1:]
		}
		up := s.module[:max(len(s.module)-levels, 1)]
		return append(append([]string{}, up...), rest...)
	case crateName:
		return path
	}
	if _, aliased := s.aliases[head]; !aliased && s.crates[head] {
		return path
	}
	if alias, ok := s.aliases[head]; ok && !(len(alias) == 1 && alias[0] == head) {
		return s.resolve(append(append([]string{}, alias...), rest...), crateName, depth+1)
	}
	return append(append([]string{}, s.module...), path...)
}

// rustTargets resolves test bodies to the crate's functions.
type rustTargets struct {
	ix        *index
	root      string
	moduleRel string
	crateName string
	funcs     []*Func                // every function crap scores under the crate's src/
	parsed    map[string]*rustSource // test files, parsed once
	reexports map[string][]string    // "crate::m::Name" -> the path a `pub use` in module m names
	crates    map[string]bool        // the other crates below the root, by crate name
}

func (t *rustTargets) parse(root, rel string) *rustSource {
	if f, ok := t.parsed[rel]; ok {
		return f
	}
	f := parseRust(root, rel)
	t.parsed[rel] = f
	return f
}

func newRustTargets(ix *index, root, moduleRel string) *rustTargets {
	dir := filepath.Join(root, filepath.FromSlash(moduleRel))
	name, _, _ := crap.RustCrateName(filepath.Join(dir, "Cargo.toml"))
	t := &rustTargets{ix: ix, root: root, moduleRel: moduleRel, crateName: name, parsed: map[string]*rustSource{},
		crates: map[string]bool{}, reexports: map[string][]string{}}
	// the other crates below the root: a test calls what its dependencies
	// export by crate name (design-monorepo §8.3)
	others := map[string]string{} // crate name -> dir
	for pkg, rel := range testresult.RustPackageDirs(discover.Resolve(root)) {
		if other := strings.ReplaceAll(pkg, "-", "_"); other != name {
			t.crates[other] = true
			others[other] = filepath.Join(root, filepath.FromSlash(rel))
		}
	}
	t.addCrate(dir, name)
	names := make([]string, 0, len(others))
	for other := range others {
		names = append(names, other)
	}
	sort.Strings(names)
	for _, other := range names {
		t.addCrate(others[other], other)
	}
	return t
}

// addCrate adds the functions of the crate at dir (named name) and its
// `pub use` table to the targets.
func (t *rustTargets) addCrate(dir, name string) {
	var rels []string
	_ = filepath.WalkDir(filepath.Join(dir, "src"), func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".rs") {
			if rel, ok := discover.RelativeTo(path, discover.Resolve(t.root)); ok {
				rels = append(rels, rel)
			}
		}
		return nil
	})
	sort.Strings(rels)
	for _, rel := range rels {
		if sf := t.ix.file(rel); sf != nil {
			t.funcs = append(t.funcs, sf.funcs...)
		}
	}
	for k, v := range rustReexports(t.root, dir, name, rels, t.crates) {
		t.reexports[k] = v
	}
}

// rustReexports is the crate's `pub use` table (bug 7 of docs/design-cli.md
// §6): per module file of src/ (lib.rs/main.rs the crate root, a.rs and
// a/mod.rs module a), each name a top-level `pub use` (pub(crate) too)
// brings in, with the path it names resolved from that module.
func rustReexports(root, dir, crateName string, rels []string, crates map[string]bool) map[string][]string {
	out := map[string][]string{}
	srcRel, _ := discover.RelativeTo(filepath.Join(dir, "src"), discover.Resolve(root))
	for _, rel := range rels {
		inSrc := strings.TrimPrefix(rel, srcRel+"/")
		module := []string{crateName}
		switch inSrc {
		case "lib.rs", "main.rs":
		default:
			parts := strings.Split(strings.TrimSuffix(inSrc, ".rs"), "/")
			if parts[len(parts)-1] == "mod" {
				parts = parts[:len(parts)-1]
			}
			if len(parts) > 0 && parts[0] == "bin" {
				continue
			}
			module = append(module, parts...)
		}
		file := parseRust(root, rel)
		if file == nil {
			continue
		}
		for _, n := range file.root.Children {
			if n.Type != "use_declaration" || !rustPublic(n, file.src) {
				continue
			}
			arg := n.ChildByFieldName("argument")
			if arg == nil {
				continue
			}
			scope := &rustScope{module: module, aliases: map[string][]string{}, crates: crates}
			scope.addUse(arg, file.src, nil)
			for name, path := range scope.aliases {
				// `use a::b` paths are crate-relative in edition 2018+ only through crate::/self::/super::
				full := scope.resolve(path, crateName, 0)
				if len(path) > 0 && path[0] != "crate" && path[0] != "self" && path[0] != "super" && path[0] != crateName && !crates[path[0]] {
					full = append(append([]string{}, module...), path...)
				}
				out[strings.Join(append(append([]string{}, module...), name), "::")] = full
			}
		}
	}
	return out
}

// rustPublic is whether an item has a pub visibility (pub, pub(crate), ...).
func rustPublic(n *syntax.Node, src []byte) bool {
	for _, c := range n.Children {
		if c.Type == "visibility_modifier" {
			return strings.HasPrefix(c.Text(src), "pub")
		}
	}
	return false
}

// reexported is whether a canonical path is the target of a re-export.
func (t *rustTargets) reexported(path []string) bool {
	joined := strings.Join(path, "::")
	for _, target := range t.reexports {
		if strings.Join(target, "::") == joined {
			return true
		}
	}
	return false
}

// canonical rewrites a resolved path through the re-export table until no
// prefix is a re-exported name (bytes::Bytes -> bytes::bytes::Bytes).
func (t *rustTargets) canonical(path []string) []string {
	for depth := 0; depth < 8; depth++ {
		changed := false
		for i := len(path); i >= 2; i-- {
			if target, ok := t.reexports[strings.Join(path[:i], "::")]; ok && strings.Join(target, "::") != strings.Join(path[:i], "::") {
				path = append(append([]string{}, target...), path[i:]...)
				changed = true
				break
			}
		}
		if !changed {
			return path
		}
	}
	return path
}

// rustCall is one call in a test body: a path f / a::b::f, or a method .m.
type rustCall struct {
	path   []string
	method string
}

// of is the direct targets of the test binary::name.
func (t *rustTargets) of(binary, name string) []Target {
	test := findRustTest(t.root, t.moduleRel, binary, name, t.parse)
	if test == nil {
		return nil
	}
	scope := &rustScope{module: test.module, aliases: map[string][]string{}, crates: t.crates}
	for _, n := range test.scope.Children {
		if n.Type == "use_declaration" {
			if arg := n.ChildByFieldName("argument"); arg != nil {
				scope.addUse(arg, test.file.src, nil)
			}
		}
	}
	var found []*Func
	seen := map[*syntax.Node]bool{}
	var walk func(fn *syntax.Node)
	walk = func(fn *syntax.Node) {
		if seen[fn] {
			return
		}
		seen[fn] = true
		body := fn.ChildByFieldName("body")
		if body == nil {
			return
		}
		body.Descendants(func(n *syntax.Node) bool {
			if n.Type == "use_declaration" {
				if arg := n.ChildByFieldName("argument"); arg != nil {
					scope.addUse(arg, test.file.src, nil)
				}
			}
			return true
		})
		for _, c := range rustCalls(body, test.file.src) {
			if len(c.path) == 1 {
				if helper := rustChild(test.scope, test.file.src, "function_item", c.path[0]); helper != nil && helper != fn {
					walk(helper)
					continue
				}
			}
			found = append(found, t.callees(scope, c)...)
		}
	}
	walk(test.fn)
	var out []Target
	dup := map[*Func]bool{}
	for _, fn := range found {
		if !dup[fn] {
			dup[fn] = true
			out = append(out, Target{File: fn.File, Line: fn.StartLine, Name: fn.Name})
		}
	}
	return out
}

// callees resolves one call to crate functions.
func (t *rustTargets) callees(scope *rustScope, c rustCall) []*Func {
	if c.method == "" {
		candidates := [][]string{t.canonical(scope.resolve(c.path, t.crateName, 0))}
		if _, aliased := scope.aliases[c.path[0]]; !aliased {
			for _, g := range scope.globs { // use super::*; f(x), Type::new()
				candidates = append(candidates, t.canonical(scope.resolve(append(append([]string{}, g...), c.path...), t.crateName, 0)))
			}
		}
		var out []*Func
		for _, path := range candidates {
			if len(path) >= 2 {
				ns := strings.Join(path[:len(path)-1], "::")
				out = append(out, named(t.funcs, path[len(path)-1], func(n string) bool { return n == ns })...)
			}
		}
		return out
	}
	types := map[string]bool{}
	modules := map[string]bool{strings.Join(scope.module, "::"): true}
	for alias := range scope.aliases {
		path := t.canonical(scope.resolve([]string{alias}, t.crateName, 0))
		types[strings.Join(path, "::")] = true
		if t.reexported(path) && len(path) > 1 { // a re-exported trait: crap names its default methods by its module
			modules[strings.Join(path[:len(path)-1], "::")+"::"] = true
		}
	}
	for _, g := range scope.globs {
		modules[strings.Join(t.canonical(scope.resolve(g, t.crateName, 0)), "::")] = true
	}
	return named(t.funcs, c.method, func(ns string) bool {
		parent := ns[:max(strings.LastIndex(ns, "::"), 0)]
		return types[ns] || modules[parent] || modules[ns+"::"]
	})
}

// rustCalls is every call under n: call expressions (generic ones too) and
// the calls written in macro token trees, in source order.
func rustCalls(n *syntax.Node, src []byte) []rustCall {
	var out []rustCall
	syntax.Walk(n, func(x *syntax.Node) bool {
		switch x.Type {
		case "call_expression":
			callee := x.ChildByFieldName("function")
			if callee != nil && callee.Type == "generic_function" {
				callee = callee.ChildByFieldName("function")
			}
			if callee == nil {
				break
			}
			if callee.Type == "field_expression" {
				if f := callee.ChildByFieldName("field"); f != nil {
					out = append(out, rustCall{method: f.Text(src)})
				}
			} else if path := rustPath(callee, src); len(path) > 0 && rustFnName(path[len(path)-1]) {
				out = append(out, rustCall{path: path})
			}
		case "token_tree":
			out = append(out, tokenCalls(x, src)...)
			return false
		}
		return true
	})
	return out
}

// rustFnName: functions and methods are snake_case; a capitalized callee is
// a tuple struct or enum variant (Ok(..), Some(..), Point(..)).
func rustFnName(name string) bool {
	for _, r := range name {
		return !unicode.IsUpper(r)
	}
	return false
}

// tokenCalls reads calls out of a macro's token tree: a path followed by a
// parenthesized tree is a call (`. m (` a method call); nested trees too.
func tokenCalls(tree *syntax.Node, src []byte) []rustCall {
	var out []rustCall
	kids := tree.Children
	for i, k := range kids {
		if k.Type == "token_tree" {
			out = append(out, tokenCalls(k, src)...)
			continue
		}
		if k.Type != "identifier" || i+1 >= len(kids) || kids[i+1].Type != "token_tree" || !strings.HasPrefix(kids[i+1].Text(src), "(") {
			continue
		}
		if !rustFnName(k.Text(src)) {
			continue
		}
		if i > 0 && kids[i-1].Text(src) == "." {
			out = append(out, rustCall{method: k.Text(src)})
			continue
		}
		path := []string{k.Text(src)}
		for j := i - 1; j >= 1 && kids[j].Text(src) == "::" && rustPathToken(kids[j-1]); j -= 2 {
			path = append([]string{kids[j-1].Text(src)}, path...)
		}
		out = append(out, rustCall{path: path})
	}
	return out
}

func rustPathToken(n *syntax.Node) bool {
	switch n.Type {
	case "identifier", "crate", "super", "self":
		return true
	}
	return false
}
