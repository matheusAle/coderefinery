package footprint

// Direct targets of a Go test, statically: the module functions and methods
// its body calls (closures passed to t.Run included). A call to a helper
// declared in the package's test files is followed into the helper, as the
// Python plugin treats helpers of the test's own file as transparent.
// `pkg.F(...)` resolves through the file's imports; `F(...)` to the test's
// own package (internal tests only); a method call `x.M(...)` to every
// method M of the test's package and of the module packages the file
// imports (receiver types are not inferred, so a common method name may
// name several targets). A subtest's targets are its test function's.

import (
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/matheusAle/coderefinery/internal/lang"
	"github.com/matheusAle/coderefinery/internal/source"
	"github.com/matheusAle/coderefinery/internal/syntax"
)

type goTargets struct {
	ix    *index
	m     goModule
	pkgs  map[string][]*Func      // import path -> the functions of its source files
	tests map[string]*goTestFiles // package dir -> its parsed test files
}

func newGoTargets(ix *index, m goModule) *goTargets {
	return &goTargets{ix: ix, m: m, pkgs: map[string][]*Func{}, tests: map[string]*goTestFiles{}}
}

// goTestFile is one parsed _test.go file.
type goTestFile struct {
	src     []byte
	root    *syntax.Node
	pkg     string            // its package clause (x or x_test)
	imports map[string]string // name in the file -> module import path
}

type goTestFiles struct{ files []*goTestFile }

// decl is the function declaration named name in the files of package pkg.
func (tf *goTestFiles) decl(pkg, name string) (*goTestFile, *syntax.Node) {
	for _, f := range tf.files {
		if f.pkg != pkg {
			continue
		}
		for _, n := range f.root.Children {
			if n.Type == "function_declaration" && identText(n, f.src) == name {
				return f, n
			}
		}
	}
	return nil, nil
}

var goPackageClause = regexp.MustCompile(`(?m)^package\s+(\w+)`)

// packageDir is the dir of a module import path, "" outside the module.
func (g *goTargets) packageDir(path string) string {
	if path == g.m.path {
		return g.m.dir
	}
	below, ok := strings.CutPrefix(path, g.m.path+"/")
	if !ok {
		return ""
	}
	return filepath.Join(g.m.dir, filepath.FromSlash(below))
}

// funcs is every function crap scores in the source files of a module package.
func (g *goTargets) funcs(path string) []*Func {
	if fns, ok := g.pkgs[path]; ok {
		return fns
	}
	var fns []*Func
	if dir := g.packageDir(path); dir != "" {
		matches, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		sort.Strings(matches)
		for _, abs := range matches {
			if rel, ok := g.m.fileOf(abs); ok {
				if sf := g.ix.file(rel); sf != nil {
					fns = append(fns, sf.funcs...)
				}
			}
		}
	}
	g.pkgs[path] = fns
	return fns
}

// packageName is a module package's name, from its first source file.
func (g *goTargets) packageName(path string) string {
	for _, fn := range g.funcs(path) {
		if sf := g.ix.file(fn.File); sf != nil {
			if m := goPackageClause.FindStringSubmatch(sf.text); m != nil {
				return m[1]
			}
		}
	}
	return path[strings.LastIndex(path, "/")+1:]
}

func (g *goTargets) testFiles(dir string) *goTestFiles {
	if tf, ok := g.tests[dir]; ok {
		return tf
	}
	tf := &goTestFiles{}
	matches, _ := filepath.Glob(filepath.Join(dir, "*_test.go"))
	sort.Strings(matches)
	for _, path := range matches {
		text, err := source.Read(path)
		if err != nil {
			continue
		}
		tree, err := lang.ParseText("go", text)
		if err != nil {
			continue
		}
		f := &goTestFile{src: tree.Source, root: tree.Root, imports: map[string]string{}}
		if m := goPackageClause.FindStringSubmatch(text); m != nil {
			f.pkg = m[1]
		}
		tree.Root.Descendants(func(n *syntax.Node) bool {
			if n.Type == "import_spec" {
				g.addImport(f, n)
			}
			return true
		})
		tf.files = append(tf.files, f)
	}
	g.tests[dir] = tf
	return tf
}

// addImport records a module import under the name the file uses for it.
func (g *goTargets) addImport(f *goTestFile, spec *syntax.Node) {
	lit := spec.ChildByFieldName("path")
	if lit == nil {
		return
	}
	path, err := strconv.Unquote(lit.Text(f.src))
	if err != nil || g.packageDir(path) == "" {
		return
	}
	name := g.packageName(path)
	if alias := spec.ChildByFieldName("name"); alias != nil {
		name = alias.Text(f.src)
	}
	f.imports[name] = path
}

// of is the direct targets of test name (TestX or TestX/sub) of the
// package in dir.
func (g *goTargets) of(dir, name string) []Target {
	top, _, _ := strings.Cut(name, "/")
	tf := g.testFiles(dir)
	own := g.m.importPath(dir)
	var found []*Func
	seen := map[*syntax.Node]bool{}
	var walk func(f *goTestFile, decl *syntax.Node)
	walk = func(f *goTestFile, decl *syntax.Node) {
		if seen[decl] {
			return
		}
		seen[decl] = true
		body := decl.ChildByFieldName("body")
		if body == nil {
			return
		}
		body.Descendants(func(n *syntax.Node) bool {
			if n.Type != "call_expression" {
				return true
			}
			callee := n.ChildByFieldName("function")
			if callee != nil && callee.Type == "identifier" {
				if hf, helper := tf.decl(f.pkg, callee.Text(f.src)); helper != nil {
					walk(hf, helper)
					return true
				}
			}
			found = append(found, g.callees(f, own, callee)...)
			return true
		})
	}
	for _, f := range tf.files {
		if file, decl := tf.decl(f.pkg, top); decl != nil {
			walk(file, decl)
			break
		}
	}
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

// callees resolves one callee expression to module functions.
func (g *goTargets) callees(f *goTestFile, own string, callee *syntax.Node) []*Func {
	switch {
	case callee == nil:
		return nil
	case callee.Type == "identifier":
		if strings.HasSuffix(f.pkg, "_test") {
			return nil // an external test package sees its package only through the import
		}
		return named(g.funcs(own), callee.Text(f.src), func(ns string) bool { return ns == own })
	case callee.Type != "selector_expression":
		return nil
	}
	field := callee.ChildByFieldName("field")
	if field == nil {
		return nil
	}
	name := field.Text(f.src)
	if op := callee.ChildByFieldName("operand"); op != nil && op.Type == "identifier" {
		if path, ok := f.imports[op.Text(f.src)]; ok {
			return named(g.funcs(path), name, func(ns string) bool { return ns == path })
		}
	}
	paths := []string{own}
	for _, path := range f.imports {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	var out []*Func
	for _, path := range paths {
		out = append(out, named(g.funcs(path), name, func(ns string) bool { return strings.HasPrefix(ns, path+".") })...)
	}
	return out
}

// named is the functions called name whose namespace passes keep.
func named(fns []*Func, name string, keep func(string) bool) []*Func {
	var out []*Func
	for _, fn := range fns {
		if fn.Name == name && keep(fn.Namespace) {
			out = append(out, fn)
		}
	}
	return out
}
