package dry

import (
	"cmp"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/lang"
	"github.com/coderefinery-dev/coderefinery/internal/source"
	"github.com/coderefinery-dev/coderefinery/internal/syntax"
)

// Duplicate JSX (assay --only jsx, docs/design-react.md §12): JSX element subtrees
// inside and across components, the "extract a component" signal. Every
// element (and fragment) of a .tsx/.jsx/.js file is a candidate; it is
// normalized with dryer's normalizer plus the JSX rules below, fingerprinted
// by the same interner and paired by the same size-pruned parallel Jaccard
// loop (groupHits). Pairs where one side holds the other are dropped, and a
// pair is only reported when no reported pair encloses it. The function
// pairs are their own section beside the function pairs.

// JSXOptions are the --jsx settings. Any --jsx-* flag turns --jsx on.
type JSXOptions struct {
	Enabled     bool
	Threshold   float64
	MinElements int
	MinNodes    int
}

// DefaultJSXOptions are the --jsx defaults (calibration: design-react §12).
func DefaultJSXOptions() JSXOptions {
	return JSXOptions{Enabled: true, Threshold: 0.82, MinElements: 4, MinNodes: 40}
}

// isJSXFile: the extensions that may hold JSX (.ts cannot).
func isJSXFile(path string) bool {
	switch filepath.Ext(path) {
	case ".tsx", ".jsx", ".js":
		return true
	}
	return false
}

// withJSXFiles widens the selection walk to JSX files: dry's own languages
// as before, plus .jsx/.js (test files only under --tests). ScanFiles skips
// the files dryer has no language for, so the function report is the same.
func withJSXFiles(tests bool, keep func(string) bool) (func([]string) []string, func(string) bool) {
	wider := func(p string) bool { return keep(p) || isJSXFile(p) && (tests || !discover.IsTestFile(p)) }
	return func(roots []string) []string { return discover.IterFilesWith(roots, wider, tests) }, wider
}

var jsxElementTypes = set("jsx_element", "jsx_self_closing_element")

// svgTags are SVG drawing elements (plus the fe* filter primitives). A
// subtree made only of them is an icon or a drawing: its content is in the
// attribute values normalization drops, so any two icons with as many
// paths look alike. Such subtrees are not candidates (excalidraw's
// icons.tsx alone gave 742 of 771 pairs; design-react §12).
var svgTags = set("svg", "g", "path", "circle", "ellipse", "line", "polyline", "polygon", "rect", "defs",
	"clipPath", "mask", "use", "symbol", "linearGradient", "radialGradient", "stop", "pattern", "marker",
	"text", "tspan", "textPath", "title", "desc", "filter", "image", "foreignObject")

// jsxCandidate is one normalized element or fragment.
type jsxCandidate struct {
	Span
	Start, End int    // byte range, for containment
	Tag        string // "" for a fragment
	TagPath    string // see JSXSide.TagPath
	Elements   int    // elements in the subtree, itself included (fragments do not count)
	Markup     int    // those that are not SVG drawing elements (svgTags)
	Nodes      int
	Norm       *Value
}

// jsxScan is the normalizer's JSX state for one file: it records every
// element it normalizes, nested ones included.
type jsxScan struct {
	src      []byte
	file     string
	elements int
	markup   int
	found    []jsxCandidate
	tags     []string       // the enclosing elements' tags ("<>" a fragment), outermost first
	paths    map[string]int // tag path -> elements seen with it
}

// element normalizes a jsx_element or jsx_self_closing_element:
//
//	[:element [:tag "Name"] attribute... child...]   or   [:fragment child...]
//
// Tag names stay (which component is used matters). An attribute is
// [:attr "name"]: its value is dropped (string, className, {expression}:
// values become props when the markup is extracted), unless the value
// holds JSX (icon={<Icon/>}, a render prop), which is normalized like a
// child. Children: elements, and {expression}s that hold more than
// comments, normalized by dryer's rules (locals become :symbol, literals
// :literal, callees keep their names; JSX inside them is normalized here);
// text and character references are dropped. <A/> and <A></A> normalize
// alike. A spread {...props} attribute stays as an expression; key is
// dropped.
func (s *jsxScan) element(z normalizer, n *syntax.Node) *Value {
	count, markup := s.elements, s.markup
	open := n
	if n.Type == "jsx_element" {
		open = n.ChildByFieldName("open_tag")
	}
	tag := ""
	out := List(K("fragment"))
	if name := open.ChildByFieldName("name"); name != nil {
		tag = strings.Join(strings.Fields(name.Text(s.src)), "")
		out = List(K("element"), List(K("tag"), Str(tag)))
		s.elements++
		if !svgTags[tag] && !strings.HasPrefix(tag, "fe") {
			s.markup++
		}
	}
	label := tag
	if label == "" {
		label = "<>"
	}
	s.tags = append(s.tags, label)
	path := strings.Join(s.tags, ">")
	for _, a := range open.ChildrenByFieldName("attribute") {
		out.append(s.attribute(z, a))
	}
	if n.Type == "jsx_element" {
		for _, c := range n.Children {
			switch {
			case jsxElementTypes[c.Type]:
				out.append(s.element(z, c))
			case c.Type == "jsx_expression":
				out.append(s.expression(z, c))
			}
		}
	}
	s.tags = s.tags[:len(s.tags)-1]
	if s.paths == nil {
		s.paths = map[string]int{}
	}
	if s.paths[path]++; s.paths[path] > 1 { // same-path elements finish in document order
		path += "#" + strconv.Itoa(s.paths[path])
	}
	s.found = append(s.found, jsxCandidate{
		Span:  Span{File: s.file, StartLine: n.StartLine(), EndLine: n.EndLine()},
		Start: n.StartByte, End: n.EndByte, Tag: tag, TagPath: path,
		Elements: s.elements - count, Markup: s.markup - markup, Nodes: NodeCount(out), Norm: out,
	})
	return out
}

func (s *jsxScan) attribute(z normalizer, a *syntax.Node) *Value {
	if a.Type == "jsx_expression" { // {...props}
		return s.expression(z, a)
	}
	name := a.Children[0].Text(s.src)
	if name == "key" { // reconciliation, not markup: list items have it, the same markup outside a .map does not
		return nil
	}
	out := List(K("attr"), Str(name))
	if value := a.Children[len(a.Children)-1]; len(a.Children) == 3 && holdsJSX(value) {
		out.append(z.norm(value, false))
	}
	return out
}

// holdsJSX: n is or contains a JSX element.
func holdsJSX(n *syntax.Node) bool {
	found := false
	syntax.Walk(n, func(c *syntax.Node) bool {
		found = found || jsxElementTypes[c.Type]
		return !found
	})
	return found
}

// expression is dryer's normalization of a {...}; nil when it holds only
// comments (or nothing).
func (s *jsxScan) expression(z normalizer, n *syntax.Node) *Value {
	v := z.norm(n, false)
	if v == nil || len(v.Items) < 2 {
		return nil
	}
	return v
}

// jsxCandidatesIn normalizes every element of one source text, outermost
// first in document order. A file the parser rejects has none (A2).
func jsxCandidatesIn(text, path, file string) []jsxCandidate {
	tree, err := lang.ParseText(lang.GrammarFor(path), text)
	if err != nil {
		return nil
	}
	s := &jsxScan{src: tree.Source, file: file}
	z := normalizer{src: tree.Source, jsx: s}
	syntax.Walk(tree.Root, func(n *syntax.Node) bool {
		if jsxElementTypes[n.Type] {
			z.norm(n, false)
			return false
		}
		return true
	})
	slices.SortFunc(s.found, func(a, b jsxCandidate) int { return cmp.Compare(a.Start, b.Start) })
	return s.found
}

// JSXSide is one side of a JSX duplicate.
type JSXSide struct {
	Span
	Tag string
	// TagPath names the element without a line number: the tags from the
	// outermost JSX element of its expression down to it ("div>ul>li";
	// a fragment is "<>"), and "#n" for the n-th element of the file with
	// that path (n > 1), in document order.
	TagPath         string
	Elements, Nodes int
}

// JSXDuplicate is a reported pair of element subtrees.
type JSXDuplicate struct {
	Score       float64
	Left, Right JSXSide
}

// findJSXDuplicates pairs the candidates (all files, in file then
// document order) that pass the size filters.
func findJSXDuplicates(all []jsxCandidate, o JSXOptions) []JSXDuplicate {
	var kept []jsxCandidate
	for _, c := range all {
		if c.Elements >= o.MinElements && c.Nodes >= o.MinNodes && c.Markup > 0 {
			kept = append(kept, c)
		}
	}
	fp := NewFingerprinter(false)
	entries := make([]Entry, len(kept))
	for i, c := range kept {
		entries[i] = Entry{Language: "jsx", Span: c.Span, Nodes: c.Nodes, Fingerprints: fp.Set(c.Norm)}
	}
	parent := enclosing(kept)
	hits := groupHits(entries, 0, o.Threshold)
	reported := dedupe(kept, parent, hits)
	slices.SortFunc(reported, func(a, b pairHit) int {
		l, r, m, n := kept[a.left], kept[a.right], kept[b.left], kept[b.right]
		return cmp.Or(cmp.Compare(b.dup.Score, a.dup.Score),
			cmp.Compare(l.File, m.File), cmp.Compare(l.StartLine, m.StartLine),
			cmp.Compare(r.File, n.File), cmp.Compare(r.StartLine, n.StartLine),
			cmp.Compare(a.left, b.left), cmp.Compare(a.right, b.right))
	})
	out := make([]JSXDuplicate, len(reported))
	for i, h := range reported {
		out[i] = JSXDuplicate{Score: h.dup.Score, Left: side(kept[h.left]), Right: side(kept[h.right])}
	}
	return out
}

func side(c jsxCandidate) JSXSide {
	return JSXSide{Span: c.Span, Tag: c.Tag, TagPath: c.TagPath, Elements: c.Elements, Nodes: c.Nodes}
}

// holds: outer's subtree contains inner (same file, byte range inside).
func holds(outer, inner jsxCandidate) bool {
	return outer.File == inner.File && outer.Start <= inner.Start && inner.End <= outer.End
}

// enclosing gives each candidate the index of the nearest candidate that
// holds it, -1 at the top. Candidates are in file then start order.
func enclosing(cands []jsxCandidate) []int {
	parent := make([]int, len(cands))
	var stack []int
	for i, c := range cands {
		for len(stack) > 0 && !holds(cands[stack[len(stack)-1]], c) {
			stack = stack[:len(stack)-1]
		}
		parent[i] = -1
		if len(stack) > 0 {
			parent[i] = stack[len(stack)-1]
		}
		stack = append(stack, i)
	}
	return parent
}

// dedupe drops the pairs where one side holds the other, then every pair
// another kept-so-far valid pair dominates: one whose sides are each the
// same candidate as, or an ancestor/descendant of, this pair's sides.
func dedupe(kept []jsxCandidate, parent []int, hits []pairHit) []pairHit {
	var valid []pairHit
	for _, h := range hits {
		if !holds(kept[h.left], kept[h.right]) && !holds(kept[h.right], kept[h.left]) {
			valid = append(valid, h)
		}
	}
	byCandidate := map[int][]int{}
	for i, h := range valid {
		byCandidate[h.left] = append(byCandidate[h.left], i)
		byCandidate[h.right] = append(byCandidate[h.right], i)
	}
	related := func(a, b int) bool { return a == b || holds(kept[a], kept[b]) || holds(kept[b], kept[a]) }
	// dominated: a pair q at an ancestor-or-self of one side and related to
	// the other. That covers every q not strictly inside p on both sides
	// (those never dominate).
	dominated := func(i int) bool {
		p := valid[i]
		for _, sides := range [2][2]int{{p.left, p.right}, {p.right, p.left}} {
			this, other := sides[0], sides[1]
			for a := this; a >= 0; a = parent[a] {
				for _, qi := range byCandidate[a] {
					q := valid[qi]
					b := q.left + q.right - a
					if qi != i && related(b, other) && dominates(kept, q, p, a, this, b, other) {
						return true
					}
				}
			}
		}
		return false
	}
	var out []pairHit
	for i := range valid {
		if !dominated(i) {
			out = append(out, valid[i])
		}
	}
	return out
}

// dominates: q, whose candidate a lines up with p's side this and b with
// p's side other, wins over p. A q that strictly encloses p on both sides
// always wins (the largest enclosing duplicate is the one to extract);
// otherwise (one side shared, or one side larger and one smaller) the
// higher score wins, then the larger pair.
func dominates(kept []jsxCandidate, q, p pairHit, a, this, b, other int) bool {
	if a != this && b != other && holds(kept[a], kept[this]) && holds(kept[b], kept[other]) {
		return true
	}
	if q.dup.Score != p.dup.Score {
		return q.dup.Score > p.dup.Score
	}
	return q.dup.LeftNodes+q.dup.RightNodes > p.dup.LeftNodes+p.dup.RightNodes
}

// JSXInFiles reads the JSX files among files and returns their duplicates.
func JSXInFiles(files []string, root string, o JSXOptions) ([]JSXDuplicate, error) {
	var all []jsxCandidate
	for _, path := range files {
		if !isJSXFile(path) {
			continue
		}
		text, err := source.Read(path)
		if err != nil {
			return nil, err
		}
		all = append(all, jsxCandidatesIn(text, path, displayPath(path, root))...)
	}
	return findJSXDuplicates(all, o), nil
}
