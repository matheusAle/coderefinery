package footprint

// Direct targets of a Java test, statically: the repo's methods its @Test
// method's body calls (lambdas and anonymous classes included; a call to a
// helper method of the test class is followed into the helper). `foo()`
// resolves through the file's static imports; `Type.foo()` to the module
// class Type the test can see (its own package, single-type and on-demand
// imports); `x.foo()` on anything else to every method foo of those
// classes (receiver types are not inferred). Constructors are not crap
// functions, so `new T()` names no target.

import (
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/lang"
	"github.com/coderefinery-dev/coderefinery/internal/source"
	"github.com/coderefinery-dev/coderefinery/internal/syntax"
)

type javaTargets struct {
	ix      *index
	root    string
	classes map[string][]*Func // class namespace (pkg.Outer.Inner) -> its functions
	pkgs    map[string][]string
	files   map[string]*javaTestFile
}

// javaTestFile is one parsed test file.
type javaTestFile struct {
	src     []byte
	root    *syntax.Node
	pkg     string
	imports []javaImport
}

type javaImport struct {
	path             string // a.b.C, a.b (on demand), a.b.C.m or a.b.C (static)
	static, wildcard bool
}

var javaImportLine = regexp.MustCompile(`(?m)^\s*import\s+(static\s+)?([\w.]+?)(\.\*)?\s*;`)

// newJavaTargets indexes the functions of every main source of the repo by
// class: a test's FQCNs resolve in any project (design-monorepo §8.3), so a
// dependent's test calling an internal module's class names it as a target.
func newJavaTargets(ix *index, root string) *javaTargets {
	t := &javaTargets{ix: ix, root: root, classes: map[string][]*Func{}, pkgs: map[string][]string{}, files: map[string]*javaTestFile{}}
	for _, paths := range javaSources(root) {
		for _, abs := range paths {
			rel, ok := discover.RelativeTo(abs, root)
			if !ok {
				continue
			}
			sf := ix.file(rel)
			if sf == nil {
				continue
			}
			pkg := ""
			if m := javaPackageLine.FindStringSubmatch(sf.text); m != nil {
				pkg = m[1]
			}
			for _, fn := range sf.funcs {
				if t.classes[fn.Namespace] == nil {
					t.pkgs[pkg] = append(t.pkgs[pkg], fn.Namespace)
				}
				t.classes[fn.Namespace] = append(t.classes[fn.Namespace], fn)
			}
		}
	}
	return t
}

func (t *javaTargets) file(rel string) *javaTestFile {
	if tf, ok := t.files[rel]; ok {
		return tf
	}
	var tf *javaTestFile
	if text, err := source.Read(filepath.Join(t.root, filepath.FromSlash(rel))); err == nil {
		if tree, err := lang.ParseText("java", text); err == nil {
			tf = &javaTestFile{src: tree.Source, root: tree.Root}
			if m := javaPackageLine.FindStringSubmatch(text); m != nil {
				tf.pkg = m[1]
			}
			for _, m := range javaImportLine.FindAllStringSubmatch(text, -1) {
				tf.imports = append(tf.imports, javaImport{path: m[2], static: m[1] != "", wildcard: m[3] != ""})
			}
		}
	}
	t.files[rel] = tf
	return tf
}

// visible is the module classes a test file names by simple name: its own
// package's, then its imports' (single-type imports win).
func (t *javaTargets) visible(tf *javaTestFile) map[string]string {
	out := map[string]string{}
	add := func(pkg string) {
		for _, ns := range t.pkgs[pkg] {
			out[strings.TrimPrefix(ns, pkg+".")] = ns
		}
	}
	add(tf.pkg)
	for _, im := range tf.imports {
		if !im.static && im.wildcard {
			add(im.path)
		}
	}
	for _, im := range tf.imports {
		if !im.static && !im.wildcard && t.classes[im.path] != nil {
			out[im.path[strings.LastIndex(im.path, ".")+1:]] = im.path
		}
	}
	return out
}

// of is the direct targets of the test c.
func (t *javaTargets) of(c Case) []Target {
	tf := t.file(c.File)
	if tf == nil {
		return nil
	}
	method := javaTestMethod(tf.root, tf.src, c.Suite, javaMethodName(c.Name))
	if method == nil {
		return nil
	}
	visible := t.visible(tf)
	found := map[*Func]bool{}
	followed := map[*syntax.Node]bool{method: true}
	var walk func(n *syntax.Node)
	walk = func(n *syntax.Node) {
		syntax.Walk(n, func(x *syntax.Node) bool {
			if x.Type != "method_invocation" {
				return true
			}
			name := x.ChildByFieldName("name")
			if name == nil {
				return true
			}
			callee := name.Text(tf.src)
			obj := x.ChildByFieldName("object")
			switch {
			case obj == nil:
				if helper := javaSibling(method, tf.src, callee); helper != nil {
					if !followed[helper] {
						followed[helper] = true
						walk(helper)
					}
					return true
				}
				for _, im := range tf.imports {
					if im.static && (im.wildcard || strings.HasSuffix(im.path, "."+callee)) {
						class := im.path
						if !im.wildcard {
							class = im.path[:strings.LastIndex(im.path, ".")]
						}
						t.add(found, []string{class}, callee)
					}
				}
			case javaTypeName(obj, tf.src):
				text := obj.Text(tf.src)
				if ns, ok := visible[text]; ok {
					t.add(found, []string{ns}, callee)
				} else if t.classes[text] != nil {
					t.add(found, []string{text}, callee)
				}
			default:
				var all []string
				for _, ns := range visible {
					all = append(all, ns)
				}
				t.add(found, all, callee)
			}
			return true
		})
	}
	walk(method)
	var out []Target
	for fn := range found {
		out = append(out, Target{File: fn.File, Line: fn.StartLine, Name: fn.Name})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].File < out[j].File || out[i].File == out[j].File && out[i].Line < out[j].Line
	})
	return out
}

func (t *javaTargets) add(found map[*Func]bool, classes []string, name string) {
	for _, ns := range classes {
		for _, fn := range t.classes[ns] {
			if fn.Name == name {
				found[fn] = true
			}
		}
	}
}

// javaTypeName: a receiver that names a type (Type.m(), a.b.Type.m()) by
// Java's naming convention, not a variable.
func javaTypeName(obj *syntax.Node, src []byte) bool {
	if obj.Type != "identifier" && obj.Type != "field_access" && obj.Type != "scoped_identifier" {
		return false
	}
	text := obj.Text(src)
	last := text[strings.LastIndex(text, ".")+1:]
	return last != "" && unicode.IsUpper([]rune(last)[0])
}

// javaMethodName is a Surefire test name without its parameter types and
// invocation index (tiers(String)[1] -> tiers).
func javaMethodName(name string) string {
	if i := strings.IndexAny(name, "(["); i >= 0 {
		return name[:i]
	}
	return name
}

// javaTestMethod is the method named name of the class chain suite (top
// level class first, then nested ones) in a parsed test file.
func javaTestMethod(root *syntax.Node, src []byte, suite []string, name string) *syntax.Node {
	if len(suite) == 0 {
		return nil
	}
	scope := root
	for _, class := range suite {
		var next *syntax.Node
		for _, n := range javaMembers(scope) {
			if javaTypeDecl(n) && identText(n, src) == class {
				next = n.ChildByFieldName("body")
				break
			}
		}
		if next == nil {
			return nil
		}
		scope = next
	}
	for _, n := range javaMembers(scope) {
		if n.Type == "method_declaration" && identText(n, src) == name {
			return n
		}
	}
	return nil
}

// javaMembers is the declarations directly in a file or a class body.
func javaMembers(scope *syntax.Node) []*syntax.Node {
	return scope.NamedChildren()
}

func javaTypeDecl(n *syntax.Node) bool {
	return n.Type == "class_declaration" || n.Type == "interface_declaration" || n.Type == "enum_declaration" || n.Type == "record_declaration"
}

// javaSibling is a method named name declared next to method (a helper of
// the test class), nil when there is none.
func javaSibling(method *syntax.Node, src []byte, name string) *syntax.Node {
	if method.Parent == nil {
		return nil
	}
	for _, n := range method.Parent.NamedChildren() {
		if n != method && n.Type == "method_declaration" && identText(n, src) == name {
			return n
		}
	}
	return nil
}
