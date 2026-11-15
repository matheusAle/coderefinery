package mutate

// Go mutant schemata (schemata.go): every site of a file behind a switch
// on its mutant id, in one instrumented copy of the file. Every Go site
// is an expression (a binary or unary operator, true/false, 0/1), so a
// switch replaces the expression with a call of a generic helper the
// overlay adds to the package (goHelper), instantiated with the type the
// type checker gave the expression, so the unmutated program computes
// exactly what it did:
//
//	a < b      coderefineryLT[T](k, a, b)            a <= b when k is active
//	a + b      coderefineryAdd[T](k, a, b)           a - b
//	a == b     coderefineryFlip[bool](k, a == b)     a != b
//	!a         coderefineryFlip[T](k, !a)            a
//	-a         coderefineryNeg[T](k, a)              a
//	a && b     Flip(k, Flip(k, a) && Flip(k, b))     a || b, short-circuit kept
//	true, 0    coderefineryFlip[T](k, true), coderefineryK[T](k, 0, 1)
//
// Operands appear once, in their own text, so they are evaluated once and
// in order; the copy keeps every newline, so lines (and runtime.Caller,
// panics, coverage of other files) are unchanged. A site the switch cannot
// hold faithfully falls back (why in the run's note): a constant
// expression (its mutant is checked at compile time, its arithmetic is
// exact), a literal where Go needs a constant (case values, composite keys,
// array lengths and constant indexes, make sizes, a zero divisor), a type
// the file cannot name, a logical chain the textual mutant would regroup
// (&& and || differ in precedence) or that go vet's bools check may reject
// (go test vets: the textual mutant is a build failure).

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strconv"
	"strings"
)

// goTyped is a type-checked package: its files by absolute path.
type goTyped struct {
	fset  *token.FileSet
	info  *types.Info
	pkg   *types.Package
	files map[string]*ast.File
}

// goSwitch is one site to switch: its ref, switch id and site.
type goSwitch struct {
	ref  siteRef
	id   int
	site Site
}

// goSpan is a switched site's byte span in the instrumented source.
type goSpan struct {
	lo, hi int
	ref    siteRef
}

// goSeg is one piece of a switch's text: literal text, or a hole that
// renders the original span [lo, hi) with the switches inside it.
type goSeg struct {
	text   string
	lo, hi int
	hole   bool
}

// goEdit is one switched expression: its original span and its text.
type goEdit struct {
	lo, hi int
	segs   []goSeg
	ref    siteRef
}

func text(s string) goSeg              { return goSeg{text: s} }
func hole(lo, hi int) goSeg            { return goSeg{lo: lo, hi: hi, hole: true} }
func (c *goTyped) off(p token.Pos) int { return c.fset.Position(p).Offset }

// goNode is a candidate node with its nearest non-paren parent and the
// child of that parent it sits in (itself or a paren around it).
type goNode struct {
	node, parent, child ast.Node
	inConst             bool
	up                  []ast.Node // a logical operator's ancestors, nearest first
}

// index maps each candidate site position to its node: binary and unary
// operators by operator position, true/false and int literals by start.
func (c *goTyped) index(file *ast.File) map[int]goNode {
	out := map[int]goNode{}
	var stack []ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		at := -1
		switch x := n.(type) {
		case *ast.BinaryExpr:
			at = c.off(x.OpPos)
		case *ast.UnaryExpr:
			at = c.off(x.OpPos)
		case *ast.Ident:
			if x.Name == "true" || x.Name == "false" {
				at = c.off(x.Pos())
			}
		case *ast.BasicLit:
			if x.Kind == token.INT {
				at = c.off(x.Pos())
			}
		}
		if at >= 0 {
			gn := goNode{node: n, child: n}
			for i := len(stack) - 1; i >= 0; i-- {
				if g, ok := stack[i].(*ast.GenDecl); ok && g.Tok == token.CONST {
					gn.inConst = true
				}
				if gn.parent == nil {
					if _, paren := stack[i].(*ast.ParenExpr); paren {
						gn.child = stack[i]
						continue
					}
					gn.parent = stack[i]
				}
			}
			if b, ok := n.(*ast.BinaryExpr); ok && (b.Op == token.LAND || b.Op == token.LOR) {
				for i := len(stack) - 1; i >= 0; i-- {
					gn.up = append(gn.up, stack[i])
				}
			}
			out[at] = gn
		}
		stack = append(stack, n)
		return true
	})
	return out
}

// instrument is file's source with each switch in place, the switches'
// spans in it, and why each site it could not switch was left out.
func (c *goTyped) instrument(file *ast.File, data []byte, switches []goSwitch) ([]byte, []goSpan, map[siteRef]string) {
	nodes := c.index(file)
	names := c.importNames(file)
	skipped := map[siteRef]string{}
	var edits []goEdit
	for _, sw := range switches {
		n, ok := nodes[sw.site.Start]
		if !ok {
			skipped[sw.ref] = "no expression at the site"
			continue
		}
		ed, why := c.edit(n, sw, data, names)
		if why != "" {
			skipped[sw.ref] = why
			continue
		}
		edits = append(edits, ed)
	}
	r := &goRenderer{data: data, edits: edits}
	sortStable(r.edits, func(a, b goEdit) bool { return a.lo < b.lo || a.lo == b.lo && a.hi > b.hi })
	r.span(0, len(data))
	return []byte(r.out.String()), r.spans, skipped
}

// goRenderer writes the instrumented source: original text with each
// switch in place, nested switches inside their holes.
type goRenderer struct {
	data  []byte
	edits []goEdit
	out   strings.Builder
	spans []goSpan
}

func (r *goRenderer) span(lo, hi int) {
	cur := lo
	for _, ed := range r.edits {
		if ed.lo < cur || ed.hi > hi {
			continue
		}
		r.out.Write(r.data[cur:ed.lo])
		start := r.out.Len()
		for _, seg := range ed.segs {
			if seg.hole {
				r.span(seg.lo, seg.hi)
			} else {
				r.out.WriteString(seg.text)
			}
		}
		r.spans = append(r.spans, goSpan{lo: start, hi: r.out.Len(), ref: ed.ref})
		cur = ed.hi
	}
	r.out.Write(r.data[cur:hi])
}

// importNames maps the file's imported package paths to the names the
// file uses for them ("" for a dot import).
func (c *goTyped) importNames(file *ast.File) map[string]string {
	pkgName := map[string]string{}
	if c.pkg != nil {
		for _, p := range c.pkg.Imports() {
			pkgName[p.Path()] = p.Name()
		}
	}
	out := map[string]string{}
	for _, spec := range file.Imports {
		p, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		switch {
		case spec.Name == nil:
			out[p] = pkgName[p]
		case spec.Name.Name == "_":
		case spec.Name.Name == ".":
			out[p] = ""
		default:
			out[p] = spec.Name.Name
		}
	}
	return out
}

// spell is t as this file can write it, false when a package it names is
// not imported here.
func (c *goTyped) spell(t types.Type, names map[string]string) (string, bool) {
	ok := true
	s := types.TypeString(t, func(p *types.Package) string {
		if p == c.pkg {
			return ""
		}
		if n, found := names[p.Path()]; found {
			return n
		}
		ok = false
		return p.Name()
	})
	return s, ok
}

func (c *goTyped) isConst(e ast.Node) bool {
	x, ok := e.(ast.Expr)
	if !ok {
		return false
	}
	tv, found := c.info.Types[x]
	return found && tv.Value != nil
}

// basicKind is the type's basic info; a type parameter has every kind (the
// type check decides).
func basicKind(t types.Type) types.BasicInfo {
	if _, ok := t.(*types.TypeParam); ok {
		return types.IsNumeric | types.IsOrdered | types.IsBoolean
	}
	if b, ok := t.Underlying().(*types.Basic); ok {
		return b.Info()
	}
	return 0
}

func untyped(t types.Type) bool { return t == nil || basicKind(t)&types.IsUntyped != 0 }

var helperOf = map[string]string{
	"<": "LT", "<=": "LE", ">": "GT", ">=": "GE", "+": "Add", "-": "Sub", "*": "Mul",
}

// edit is the switch of one site, or why it falls back.
func (c *goTyped) edit(n goNode, sw goSwitch, data []byte, names map[string]string) (goEdit, string) {
	s := sw.site
	k := strconv.Itoa(sw.id)
	if n.inConst {
		return goEdit{}, "constant declaration"
	}
	lo, hi := c.off(n.node.Pos()), c.off(n.node.End())
	ed := goEdit{lo: lo, hi: hi, ref: sw.ref}
	// targ is "[T]" for t, or "" to let the call infer it from a typed
	// operand; must: the site has no typed operand to infer from.
	targ := func(t types.Type, must bool) (string, string) {
		if untyped(t) {
			if b, ok := t.(*types.Basic); ok && b.Kind() == types.UntypedBool {
				return "[bool]", ""
			}
			return "", "untyped constant context"
		}
		if name, ok := c.spell(t, names); ok {
			return "[" + name + "]", ""
		}
		if must {
			return "", "type not nameable in the file"
		}
		return "", ""
	}
	switch x := n.node.(type) {
	case *ast.BinaryExpr:
		if c.isConst(x) {
			return goEdit{}, "constant expression"
		}
		if x.Op.String() != s.Original {
			return goEdit{}, "no expression at the site"
		}
		xlo, xhi, ylo, yhi := c.off(x.X.Pos()), c.off(x.X.End()), c.off(x.Y.Pos()), c.off(x.Y.End())
		switch s.Category {
		case "equality":
			ta, why := targ(c.info.TypeOf(x), true)
			if why != "" {
				return goEdit{}, why
			}
			f := "coderefineryFlip" + ta + "(" + k + ", "
			ed.segs = []goSeg{text(f), hole(xlo, xhi), text(string(data[xhi:ylo])), hole(ylo, yhi), text(")")}
		case "logical":
			if why := c.logicalFallback(n, x, data); why != "" {
				return goEdit{}, why
			}
			ta, why := targ(c.info.TypeOf(x), true)
			if why != "" {
				return goEdit{}, why
			}
			f := "coderefineryFlip" + ta + "(" + k + ", "
			ed.segs = []goSeg{text(f + f), hole(xlo, xhi), text(")" + string(data[xhi:ylo]) + f), hole(ylo, yhi), text("))")}
		case "comparison", "arithmetic":
			t := c.info.TypeOf(x)
			want := types.IsNumeric
			if s.Category == "comparison" {
				want = types.IsOrdered
				if t = c.info.TypeOf(x.X); untyped(t) {
					t = c.info.TypeOf(x.Y)
				}
			}
			if t == nil || basicKind(t)&want == 0 || basicKind(t)&types.IsString != 0 && s.Category == "arithmetic" {
				return goEdit{}, "operand type"
			}
			if s.Original == "*" && c.isZero(x.Y) {
				return goEdit{}, "the mutant divides by a constant zero"
			}
			ta, why := targ(t, false)
			if why != "" {
				return goEdit{}, why
			}
			gap := "," + string(data[s.End:ylo])
			ed.segs = []goSeg{text("coderefinery" + helperOf[s.Original] + ta + "(" + k + ", "), hole(xlo, xhi),
				text(string(data[xhi:s.Start]) + gap), hole(ylo, yhi), text(")")}
		default:
			return goEdit{}, "no expression at the site"
		}
	case *ast.UnaryExpr:
		if c.isConst(x) {
			return goEdit{}, "constant expression"
		}
		xlo, xhi := c.off(x.X.Pos()), c.off(x.X.End())
		t := c.info.TypeOf(x)
		switch {
		case x.Op == token.NOT && s.Original == "!" && basicKind(t)&types.IsBoolean != 0:
			ta, why := targ(t, true)
			if why != "" {
				return goEdit{}, why
			}
			ed.segs = []goSeg{text("coderefineryFlip" + ta + "(" + k + ", " + string(data[lo:xlo])), hole(xlo, xhi), text(")")}
		case x.Op == token.SUB && s.Original == "-" && basicKind(t)&types.IsNumeric != 0:
			ta, why := targ(t, false)
			if why != "" {
				return goEdit{}, why
			}
			ed.segs = []goSeg{text("coderefineryNeg" + ta + "(" + k + ", " + newlines(data[lo:xlo])), hole(xlo, xhi), text(")")}
		default:
			return goEdit{}, "operand type"
		}
	case *ast.Ident, *ast.BasicLit:
		if why := c.literalFallback(n, s); why != "" {
			return goEdit{}, why
		}
		t := c.info.TypeOf(x.(ast.Expr))
		ta, why := targ(t, true)
		if why != "" {
			return goEdit{}, why
		}
		if s.Category == "boolean" {
			if basicKind(t)&types.IsBoolean == 0 {
				return goEdit{}, "operand type"
			}
			ed.segs = []goSeg{text("coderefineryFlip" + ta + "(" + k + ", " + s.Original + ")")}
		} else {
			if basicKind(t)&types.IsNumeric == 0 {
				return goEdit{}, "operand type"
			}
			ed.segs = []goSeg{text("coderefineryK" + ta + "(" + k + ", " + s.Original + ", " + s.Mutant + ")")}
		}
	default:
		return goEdit{}, "no expression at the site"
	}
	return ed, ""
}

// newlines keeps only the line breaks of dropped text.
func newlines(b []byte) string { return strings.Repeat("\n", strings.Count(string(b), "\n")) }

// isZero reports whether e is a constant equal to zero.
func (c *goTyped) isZero(e ast.Expr) bool {
	tv, ok := c.info.Types[e]
	return ok && tv.Value != nil && constant.Sign(tv.Value) == 0
}

// literalFallback is why a true/false or 0/1 literal cannot be a value
// chosen at run time where it sits ("" = it can).
func (c *goTyped) literalFallback(n goNode, s Site) string {
	switch p := n.parent.(type) {
	case *ast.ArrayType:
		return "array length"
	case *ast.CaseClause:
		return "case value"
	case *ast.KeyValueExpr:
		if p.Key == n.child {
			return "composite literal key"
		}
	case *ast.IndexExpr:
		if p.Index == n.child && c.arrayLike(p.X) {
			return "constant array index"
		}
	case *ast.SliceExpr:
		if c.arrayLike(p.X) {
			return "constant slice bound"
		}
	case *ast.CallExpr:
		if id, ok := ast.Unparen(p.Fun).(*ast.Ident); ok && id.Name == "make" {
			if _, builtin := c.info.Uses[id].(*types.Builtin); builtin {
				return "make size"
			}
		}
	case *ast.BinaryExpr:
		if (p.Op == token.QUO || p.Op == token.REM) && p.Y == n.child && s.Mutant == "0" {
			return "the mutant divides by a constant zero"
		}
	case *ast.AssignStmt:
		if (p.Tok == token.QUO_ASSIGN || p.Tok == token.REM_ASSIGN) && s.Mutant == "0" {
			return "the mutant divides by a constant zero"
		}
	}
	if c.isConst(n.parent) {
		return "part of a constant expression"
	}
	return ""
}

// arrayLike: an array or a pointer to one (constant indexes are checked).
func (c *goTyped) arrayLike(e ast.Expr) bool {
	t := c.info.TypeOf(e)
	if t == nil {
		return true
	}
	if p, ok := t.Underlying().(*types.Pointer); ok {
		t = p.Elem()
	}
	_, ok := t.Underlying().(*types.Array)
	return ok || basicKind(t)&types.IsString != 0 && c.isConst(e)
}

// logicalFallback is why flipping x's && / || cannot be a switch: the
// textual mutant groups differently (&& binds tighter than ||: in
// a && b && c the first && becomes a || (b && c); in a || b || c the second
// || becomes a || (b && c)), or go vet's bools check may reject it (go test
// vets: the textual mutant is a build failure): the flipped chain repeats an
// operand (redundant) or compares one operand with two constants
// (x != 1 || x != 2, suspect). The vet check is conservative: any repeat in
// the chain falls back, side effects or not.
func (c *goTyped) logicalFallback(n goNode, x *ast.BinaryExpr, data []byte) string {
	flipped := token.LAND
	if x.Op == token.LAND {
		flipped = token.LOR
	}
	if p, ok := n.parent.(*ast.BinaryExpr); x.Op == token.LAND && ok && p.Op == token.LAND && n.child == ast.Node(x) {
		return "the textual mutant regroups the chain"
	}
	if b, ok := x.X.(*ast.BinaryExpr); x.Op == token.LOR && ok && b.Op == token.LOR {
		return "the textual mutant regroups the chain"
	}
	top := ast.Node(x)
	for _, a := range n.up {
		if _, paren := a.(*ast.ParenExpr); paren {
			continue
		}
		if b, ok := a.(*ast.BinaryExpr); ok && b.Op == flipped {
			top = b
			continue
		}
		break
	}
	bad := token.NEQ
	if flipped == token.LAND {
		bad = token.EQL
	}
	seen := map[string]bool{}
	repeated := false
	note := func(e ast.Expr) {
		key := strings.Join(strings.Fields(string(data[c.off(e.Pos()):c.off(e.End())])), "")
		repeated = repeated || seen[key]
		seen[key] = true
	}
	var walk func(e ast.Expr)
	walk = func(e ast.Expr) {
		e = ast.Unparen(e)
		b, ok := e.(*ast.BinaryExpr)
		if ok && (b.Op == flipped || b == x) {
			walk(b.X)
			walk(b.Y)
			return
		}
		note(e)
		if ok && b.Op == bad {
			switch {
			case c.isConst(b.Y):
				note(b.X)
			case c.isConst(b.X):
				note(b.Y)
			}
		}
	}
	walk(top.(ast.Expr))
	if repeated {
		return "go vet's bools check may reject the mutant"
	}
	return ""
}

// goHelper is the file the overlay adds to an instrumented package: the
// active mutant, read once from CODEREFINERY_MUTANT, and the switches.
func goHelper(pkg string) []byte {
	return []byte(`// Code generated by coderefinery (mutant schemata). DO NOT EDIT.

package ` + pkg + `

import (
	coderefineryOS "os"
	coderefineryStrconv "strconv"
)

var coderefineryMutant = func() int {
	n, _ := coderefineryStrconv.Atoi(coderefineryOS.Getenv("` + MutantEnv + `"))
	return n
}()

type coderefineryNumber interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr |
		~float32 | ~float64 | ~complex64 | ~complex128
}

type coderefineryOrdered interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr |
		~float32 | ~float64 | ~string
}

func coderefineryFlip[T ~bool](k int, v T) T {
	if coderefineryMutant == k {
		return !v
	}
	return v
}

func coderefineryK[T any](k int, v, m T) T {
	if coderefineryMutant == k {
		return m
	}
	return v
}

func coderefineryNeg[T coderefineryNumber](k int, a T) T {
	if coderefineryMutant == k {
		return a
	}
	return -a
}

func coderefineryAdd[T coderefineryNumber](k int, a, b T) T {
	if coderefineryMutant == k {
		return a - b
	}
	return a + b
}

func coderefinerySub[T coderefineryNumber](k int, a, b T) T {
	if coderefineryMutant == k {
		return a + b
	}
	return a - b
}

func coderefineryMul[T coderefineryNumber](k int, a, b T) T {
	if coderefineryMutant == k {
		return a / b
	}
	return a * b
}

func coderefineryLT[T coderefineryOrdered](k int, a, b T) bool {
	if coderefineryMutant == k {
		return a <= b
	}
	return a < b
}

func coderefineryLE[T coderefineryOrdered](k int, a, b T) bool {
	if coderefineryMutant == k {
		return a < b
	}
	return a <= b
}

func coderefineryGT[T coderefineryOrdered](k int, a, b T) bool {
	if coderefineryMutant == k {
		return a >= b
	}
	return a > b
}

func coderefineryGE[T coderefineryOrdered](k int, a, b T) bool {
	if coderefineryMutant == k {
		return a > b
	}
	return a >= b
}
`)
}
