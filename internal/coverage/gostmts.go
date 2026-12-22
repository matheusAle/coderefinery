package coverage

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
)

// GoBlockStatements is the statement count of every basic block `go test
// -cover` instruments in one Go source file, keyed by the block's profile
// position "line.col-line.col" (the unit ids the coverage layer stores). A
// coverprofile weighs each block by these counts (GoPercent); the store
// keeps the blocks but not their counts, which are a property of the
// source, so assay recomputes them from the file the profile measured.
//
// The blocks are cmd/cover's (addCounters): a statement list is cut after
// every statement that ends a basic block; a block starts at the list's
// opening brace (a case clause: after its colon; an else: after the
// closing brace of its if) or at the statement after a cut, and ends at the
// cut statement's boundary (an if, for, switch or select: the opening brace
// of its body) or at the list's closing brace. Its count is the number of
// the list's statements that start inside it, so statements of nested
// lists and function literals are counted by their own blocks.
func GoBlockStatements(src []byte) (map[string]int, error) {
	g, err := goBlocksOf(src)
	if err != nil {
		return nil, err
	}
	return g.out, nil
}

// GoBlockLines is, per block (GoBlockStatements' keys), the lines its
// statements start on (a labeled control statement: the label's and the
// statement's): a Go file's executable lines, as coverage.py counts a
// statement on its first line. A block spans from an opening brace to a
// cut, so every line it spans would count the blank and comment lines
// between statements and the closing braces.
func GoBlockLines(src []byte) (map[string][]int, error) {
	g, err := goBlocksOf(src)
	if err != nil {
		return nil, err
	}
	return g.lines, nil
}

// GoBlockLinesOf is one block's executable lines: its statements' (lines,
// GoBlockLines of the measured source), or every line from start to end
// when lines has no such block (the source changed since the profile, or
// did not parse).
func GoBlockLinesOf(lines map[string][]int, id string, start, end int) []int {
	if ls, ok := lines[id]; ok {
		return ls
	}
	var out []int
	for l := start; l <= max(start, end); l++ {
		out = append(out, l)
	}
	return out
}

func goBlocksOf(src []byte) (*goBlocks, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	g := &goBlocks{fset: fset, src: src, out: map[string]int{}, lines: map[string][]int{}}
	ast.Inspect(file, g.visit)
	return g, nil
}

type goBlocks struct {
	fset  *token.FileSet
	src   []byte
	out   map[string]int
	lines map[string][]int // block -> the lines its statements start on
}

func (g *goBlocks) visit(n ast.Node) bool {
	switch n := n.(type) {
	case *ast.FuncDecl:
		if n.Name.Name == "_" || n.Body == nil {
			return false
		}
	case *ast.BlockStmt:
		if len(n.List) > 0 {
			switch n.List[0].(type) {
			case *ast.CaseClause, *ast.CommClause:
				for _, s := range n.List {
					switch c := s.(type) {
					case *ast.CaseClause:
						g.add(c.Colon+1, c.End(), c.Body, false)
					case *ast.CommClause:
						g.add(c.Colon+1, c.End(), c.Body, false)
					}
				}
				return true
			}
		}
		g.add(n.Lbrace, n.Rbrace+1, n.List, true)
	case *ast.IfStmt:
		g.walkIf(n)
		return false
	}
	return true
}

// walkIf visits an if statement the way cmd/cover rewrites it: an else
// block starts right after the "else" keyword, and an else-if becomes a
// hidden block holding the inner if.
func (g *goBlocks) walkIf(n *ast.IfStmt) {
	if n.Init != nil {
		ast.Inspect(n.Init, g.visit)
	}
	ast.Inspect(n.Cond, g.visit)
	ast.Inspect(n.Body, g.visit)
	if n.Else == nil {
		return
	}
	pos := g.afterElse(n.Body.End())
	switch e := n.Else.(type) {
	case *ast.IfStmt:
		g.add(pos, e.End()+1, []ast.Stmt{e}, true)
		g.walkIf(e)
	case *ast.BlockStmt:
		g.add(pos, e.Rbrace+1, e.List, true)
		for _, s := range e.List {
			ast.Inspect(s, g.visit)
		}
	}
}

// afterElse is the position after the first "else" at or after from that
// is not inside a comment (cmd/cover's findText).
func (g *goBlocks) afterElse(from token.Pos) token.Pos {
	file := g.fset.File(from)
	s, i := g.src, file.Offset(from)
	for i < len(s) {
		switch {
		case bytes.HasPrefix(s[i:], []byte("else")):
			return file.Pos(i + 4)
		case bytes.HasPrefix(s[i:], []byte("//")):
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case bytes.HasPrefix(s[i:], []byte("/*")):
			end := bytes.Index(s[i+2:], []byte("*/"))
			if end < 0 {
				return from
			}
			i += end + 4
		default:
			i++
		}
	}
	return from
}

// add is cmd/cover's addCounters over one statement list.
func (g *goBlocks) add(pos, blockEnd token.Pos, list []ast.Stmt, extendToClosingBrace bool) {
	if len(list) == 0 {
		return // an empty block: a counter of 0 statements
	}
	for {
		last, end := 0, blockEnd
		for ; last < len(list); last++ {
			end = statementBoundary(list[last])
			if endsBasicSourceBlock(list[last]) {
				if label, ok := list[last].(*ast.LabeledStmt); ok && !isControl(label.Stmt) {
					// cmd/cover ends the block before the label and counts
					// the label (an empty statement) in it; the labeled
					// statement opens the next block.
					end = label.Pos()
					list = append(append(append([]ast.Stmt(nil), list[:last+1]...), label.Stmt), list[last+1:]...)
				}
				last++
				extendToClosingBrace = false
				break
			}
		}
		if extendToClosingBrace {
			end = blockEnd
		}
		if pos != end {
			start, stop := g.fset.Position(pos), g.fset.Position(end)
			id := fmt.Sprintf("%d.%d-%d.%d", start.Line, start.Column, stop.Line, stop.Column)
			g.out[id] += last
			for _, st := range list[:last] {
				g.lines[id] = append(g.lines[id], g.fset.Position(st.Pos()).Line)
				if label, ok := st.(*ast.LabeledStmt); ok && isControl(label.Stmt) {
					// a labeled for or switch: its header runs in this block too
					g.lines[id] = append(g.lines[id], g.fset.Position(label.Stmt.Pos()).Line)
				}
			}
		}
		list = list[last:]
		if len(list) == 0 {
			return
		}
		pos = list[0].Pos()
	}
}

// statementBoundary is where a block holding s ends: the opening brace of a
// control statement's body (its body is a block of its own), else s's end.
func statementBoundary(s ast.Stmt) token.Pos {
	switch s := s.(type) {
	case *ast.BlockStmt:
		return s.Lbrace
	case *ast.IfStmt:
		if found, pos := hasFuncLiteral(s.Init); found {
			return pos
		}
		if found, pos := hasFuncLiteral(s.Cond); found {
			return pos
		}
		return s.Body.Lbrace
	case *ast.ForStmt:
		if found, pos := hasFuncLiteral(s.Init); found {
			return pos
		}
		if found, pos := hasFuncLiteral(s.Cond); found {
			return pos
		}
		if found, pos := hasFuncLiteral(s.Post); found {
			return pos
		}
		return s.Body.Lbrace
	case *ast.LabeledStmt:
		return statementBoundary(s.Stmt)
	case *ast.RangeStmt:
		if found, pos := hasFuncLiteral(s.X); found {
			return pos
		}
		return s.Body.Lbrace
	case *ast.SwitchStmt:
		if found, pos := hasFuncLiteral(s.Init); found {
			return pos
		}
		if found, pos := hasFuncLiteral(s.Tag); found {
			return pos
		}
		return s.Body.Lbrace
	case *ast.SelectStmt:
		return s.Body.Lbrace
	case *ast.TypeSwitchStmt:
		if found, pos := hasFuncLiteral(s.Init); found {
			return pos
		}
		return s.Body.Lbrace
	}
	if found, pos := hasFuncLiteral(s); found {
		return pos
	}
	return s.End()
}

// endsBasicSourceBlock reports whether s changes the flow of control.
func endsBasicSourceBlock(s ast.Stmt) bool {
	switch s := s.(type) {
	case *ast.BlockStmt, *ast.BranchStmt, *ast.ForStmt, *ast.IfStmt, *ast.RangeStmt,
		*ast.SwitchStmt, *ast.SelectStmt, *ast.TypeSwitchStmt:
		return true
	case *ast.LabeledStmt:
		return true // cmd/cover splits at every label (a goto target starts a block)
	case *ast.ExprStmt:
		if call, ok := s.X.(*ast.CallExpr); ok {
			if ident, ok := call.Fun.(*ast.Ident); ok && ident.Name == "panic" && len(call.Args) == 1 {
				return true
			}
		}
	}
	found, _ := hasFuncLiteral(s)
	return found
}

// isControl: a labeled statement cmd/cover cannot separate from its label.
func isControl(s ast.Stmt) bool {
	switch s.(type) {
	case *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.SelectStmt, *ast.TypeSwitchStmt:
		return true
	}
	return false
}

// hasFuncLiteral reports whether n holds a function literal, and the
// position of the first one's body.
func hasFuncLiteral(n ast.Node) (bool, token.Pos) {
	if n == nil {
		return false, 0
	}
	var lit *ast.FuncLit
	ast.Inspect(n, func(n ast.Node) bool {
		if lit != nil {
			return false
		}
		if f, ok := n.(*ast.FuncLit); ok {
			lit = f
			return false
		}
		return true
	})
	if lit == nil {
		return false, 0
	}
	return true, lit.Body.Lbrace
}
