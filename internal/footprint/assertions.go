package footprint

import (
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/dry"
	"github.com/coderefinery-dev/coderefinery/internal/lang"
	"github.com/coderefinery-dev/coderefinery/internal/source"
	"github.com/coderefinery-dev/coderefinery/internal/syntax"
)

// assertion is one assertion statement of a test body.
type assertion struct {
	fingerprint, text string
	line              int
}

// assertionFinder returns the assertion nodes of the test c in a parsed
// test file. One per language; a language without one has no "same
// assertion" findings.
type assertionFinder func(root *syntax.Node, src []byte, c Case) []*syntax.Node

var assertionFinders = map[string]assertionFinder{"python": pythonAssertions}

// assertionPrints fingerprint an assertion node where dry's normalizer
// loses what matters (Rust macro token trees); the default is dry's.
var assertionPrints = map[string]func(n *syntax.Node, src []byte) string{}

// caseFiles find the source file of a test whose results name none (Rust
// unit tests: nextest names their binary), by its footprints' language;
// module is the footprints' module dir.
var caseFiles = map[string]func(root, module string, c Case) string{}

// assertions fingerprints the assertions of one test, dryer-style: the
// node normalized by internal/dry (names to :symbol, literals to :literal,
// called names kept) and printed. An assertion that calls nothing (assert
// total == 5) says nothing about the code it checks and is skipped.
func assertions(root string, c Case) []assertion {
	if c.File == "" {
		return nil
	}
	language := discover.LanguageOf(c.File)
	find := assertionFinders[language]
	if find == nil {
		return nil
	}
	text, err := source.Read(filepath.Join(root, filepath.FromSlash(c.File)))
	if err != nil {
		return nil
	}
	tree, err := lang.ParseText(lang.GrammarFor(c.File), text)
	if err != nil {
		return nil
	}
	print := assertionPrints[language]
	if print == nil {
		print = func(n *syntax.Node, src []byte) string { return dry.Pr(dry.Normalize(n, src)) }
	}
	var out []assertion
	for _, n := range find(tree.Root, tree.Source, c) {
		first, _, _ := strings.Cut(n.Text(tree.Source), "\n")
		out = append(out, assertion{fingerprint: print(n, tree.Source), text: shorten(strings.TrimSpace(first), 60), line: n.StartLine()})
	}
	return out
}

func shorten(text string, n int) string {
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	return string([]rune(text)[:n]) + "…"
}

// pythonAssertions: the test function (its name without the [params], inside
// the classes of its suite) and, in its body (nested functions and classes
// excluded), every assert statement holding a call and every
// assert*-method call statement (self.assertEqual, mock.assert_called_with)
// whose arguments hold a call.
func pythonAssertions(root *syntax.Node, src []byte, c Case) []*syntax.Node {
	name, _, _ := strings.Cut(c.Name, "[")
	var fn *syntax.Node
	root.Descendants(func(n *syntax.Node) bool {
		if fn != nil {
			return false
		}
		if n.Type == "function_definition" && identText(n, src) == name && sameStrings(pythonClasses(n, src), c.Suite) {
			fn = n
		}
		return true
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
		case "function_definition", "class_definition":
			return false
		case "assert_statement":
			if holdsCall(n) {
				out = append(out, n)
			}
			return false
		case "call": // a call statement: the block's child (the parser hides expression_statement there)
			if n.Parent != nil && (n.Parent.Type == "block" || n.Parent.Type == "expression_statement") && strings.HasPrefix(calleeName(n, src), "assert") {
				if args := n.ChildByFieldName("arguments"); args != nil && holdsCall(args) {
					out = append(out, n)
				}
				return false
			}
		}
		return true
	})
	return out
}

func identText(n *syntax.Node, src []byte) string {
	if id := n.ChildByFieldName("name"); id != nil {
		return id.Text(src)
	}
	return ""
}

func pythonClasses(n *syntax.Node, src []byte) []string {
	var names []string
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Type == "class_definition" {
			names = append([]string{identText(p, src)}, names...)
		}
	}
	return names
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func holdsCall(n *syntax.Node) bool {
	found := false
	syntax.Walk(n, func(x *syntax.Node) bool {
		if x.Type == "call" {
			found = true
		}
		return !found
	})
	return found
}

// calleeName is the called name: f(...) -> f, a.b.f(...) -> f.
func calleeName(call *syntax.Node, src []byte) string {
	fn := call.ChildByFieldName("function")
	if fn == nil {
		return ""
	}
	if fn.Type == "attribute" {
		fn = fn.ChildByFieldName("attribute")
	}
	if fn == nil || fn.Type != "identifier" {
		return ""
	}
	return fn.Text(src)
}

// sameAssertion: per weighty target, the fingerprints found in two or more
// test bases among the tests that target it. Findings with the same
// fingerprint and sites merge their targets.
func (a *analysis) sameAssertion() []SameAssertion {
	type baseInfo struct {
		tests   []*testPrint
		asserts []assertion
	}
	bases := map[string]*baseInfo{}
	var order []string
	for _, t := range a.tests {
		b := t.c.Base
		if b == "" {
			b = t.c.ID
		}
		if bases[b] == nil {
			bases[b] = &baseInfo{asserts: assertions(a.in.Root, t.c)}
			order = append(order, b)
		}
		bases[b].tests = append(bases[b].tests, t)
	}
	byKey := map[string]*SameAssertion{}
	var keys []string
	for _, fn := range a.allTargets() {
		perPrint := map[string][]Site{}
		texts := map[string]string{} // base + fingerprint -> the assertion's text there
		for _, b := range order {
			info := bases[b]
			targets := false
			for _, t := range info.tests {
				targets = targets || t.targets[fn]
			}
			if !targets {
				continue
			}
			seen := map[string]bool{}
			for _, as := range info.asserts {
				if seen[as.fingerprint] {
					continue
				}
				seen[as.fingerprint] = true
				c := info.tests[0].c
				perPrint[as.fingerprint] = append(perPrint[as.fingerprint], Site{Test: b, File: c.File, Line: as.line})
				texts[key(b, as.fingerprint)] = as.text
			}
		}
		for fp, sites := range perPrint {
			if len(sites) < 2 {
				continue
			}
			sort.Slice(sites, func(i, j int) bool { return siteLess(sites[i], sites[j]) })
			k := fp + "\x00" + sitesKey(sites)
			if byKey[k] == nil {
				byKey[k] = &SameAssertion{Fingerprint: fp, Text: texts[key(sites[0].Test, fp)], Sites: sites}
				keys = append(keys, k)
			}
			if !slices.Contains(byKey[k].Targets, fn.Label()) { // same-label overloads the test ran: one name
				byKey[k].Targets = append(byKey[k].Targets, fn.Label())
			}
		}
	}
	out := make([]SameAssertion, 0, len(keys))
	for _, k := range keys {
		sort.Strings(byKey[k].Targets)
		out = append(out, *byKey[k])
	}
	sort.Slice(out, func(i, j int) bool {
		if !sameSites(out[i].Sites, out[j].Sites) {
			return siteLess(out[i].Sites[0], out[j].Sites[0])
		}
		return out[i].Fingerprint < out[j].Fingerprint
	})
	return out
}

// allTargets is every weighty target of a test, sorted by label.
func (a *analysis) allTargets() []*Func {
	set := map[*Func]bool{}
	for _, t := range a.tests {
		for fn := range t.targets {
			if a.weighty(fn) {
				set[fn] = true
			}
		}
	}
	fns := make([]*Func, 0, len(set))
	for fn := range set {
		fns = append(fns, fn)
	}
	sortFuncs(fns)
	return fns
}

func siteLess(a, b Site) bool {
	if a.File != b.File {
		return a.File < b.File
	}
	if a.Line != b.Line {
		return a.Line < b.Line
	}
	return a.Test < b.Test
}

func sitesKey(sites []Site) string {
	parts := make([]string, len(sites))
	for i, s := range sites {
		parts[i] = s.Test + ":" + itoa(s.Line)
	}
	return strings.Join(parts, "\x01")
}

func sameSites(a, b []Site) bool { return sitesKey(a) == sitesKey(b) }
