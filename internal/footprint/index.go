package footprint

import (
	"path/filepath"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/branch"
	"github.com/coderefinery-dev/coderefinery/internal/crap"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/source"
)

// Func is a function as crap scores it (and mutate names its forms).
type Func struct {
	File, Namespace, Name string
	StartLine, EndLine    int
}

// Label is how reports name a function: namespace/name.
func (f *Func) Label() string {
	if f.Namespace == "" {
		return f.File + "/" + f.Name
	}
	return f.Namespace + "/" + f.Name
}

// sourceFile is one source file's functions and branch points, parsed once.
type sourceFile struct {
	path  string // repo-relative
	text  string
	funcs []*Func
	decs  []branch.Point
}

// index loads source files lazily from the root.
type index struct {
	root  string
	files map[string]*sourceFile
}

func newIndex(root string) *index {
	return &index{root: discover.Resolve(root), files: map[string]*sourceFile{}}
}

// file is the parsed file at a repo-relative path; nil when it cannot be
// read or its language has no crap reader. Test files are never sources.
func (ix *index) file(rel string) *sourceFile {
	if f, ok := ix.files[rel]; ok {
		return f
	}
	var sf *sourceFile
	abs := filepath.Join(ix.root, filepath.FromSlash(rel))
	if language := discover.LanguageOf(abs); language != "" && !discover.IsTestFile(rel) {
		if text, err := source.Read(abs); err == nil {
			sf = &sourceFile{path: rel, text: text}
			fns, _ := crap.FunctionsInFile(language, text, abs, ix.root)
			for _, fn := range fns {
				sf.funcs = append(sf.funcs, &Func{File: rel, Namespace: fn.Namespace, Name: fn.Name, StartLine: fn.StartLine, EndLine: fn.EndLine})
			}
			sf.decs, _ = crap.BranchPoints(text, abs, ix.root)
		}
	}
	ix.files[rel] = sf
	return sf
}

// at is the innermost function whose span holds line; body excludes the
// function's first line (a Python def line runs at import time).
func (sf *sourceFile) at(line int, body bool) *Func {
	var best *Func
	for _, fn := range sf.funcs {
		first := fn.StartLine
		if body {
			first++
		}
		if line >= first && line <= fn.EndLine && (best == nil || fn.EndLine-fn.StartLine < best.EndLine-best.StartLine) {
			best = fn
		}
	}
	return best
}

// named is the function with this namespace and name.
func (sf *sourceFile) named(namespace, name string) *Func {
	for _, fn := range sf.funcs {
		if fn.Namespace == namespace && fn.Name == name {
			return fn
		}
	}
	return nil
}

// targets resolves a direct target: the whole file without a line; else the
// function holding the line, or the first function with the target's name
// starting below it (a decorator line precedes the def line).
func (sf *sourceFile) targets(t Target) []*Func {
	if t.Line <= 0 {
		return sf.funcs
	}
	if fn := sf.at(t.Line, false); fn != nil && (t.Name == "" || fn.Name == t.Name) {
		return []*Func{fn}
	}
	var best *Func
	for _, fn := range sf.funcs {
		if fn.StartLine > t.Line && (t.Name == "" || fn.Name == t.Name) && (best == nil || fn.StartLine < best.StartLine) {
			best = fn
		}
	}
	if best != nil {
		return []*Func{best}
	}
	return nil
}

// ArmCounted is the arm of a branch-count unit: the tool counts a line's
// branches (JaCoCo mb/cb), it never says which arm ran.
const ArmCounted = "counted"

// locate maps a unit onto the branch point and arm crap counts (the
// internal/branch rules): an arc by ArcArm, Go units by
// locateGo, an Istanbul arm by IstanbulArm, a JaCoCo probe by locateProbe,
// llvm units by locateRust. Other kinds are located by the collector waves
// that produce them.
func (sf *sourceFile) locate(u Unit) (branchPoint, arm string) {
	switch {
	case u.Kind == "arc":
		if d, a, ok := branch.ArcArm(sf.decs, u.Line, u.To); ok {
			return d.Header, a.Label
		}
	case u.Kind == KindBlock, u.Kind == KindElse:
		return sf.locateGo(u)
	case u.Kind == KindProbe:
		return sf.locateProbe(u)
	case u.Kind == KindRegion, u.Kind == "branch" && u.Type == TypeCondition:
		return sf.locateRust(u)
	case u.Kind == "branch": // an Istanbul arm (JS/TS)
		if d, a, ok := branch.IstanbulArm(sf.decs, u.Type, u.Line, u.Column, u.Arm-1, u.Of); ok {
			return d.Header, a.Label
		}
	case u.Kind == GranBranchCount: // a JaCoCo line count: the line's branch point, never which arm
		for _, d := range sf.decs {
			if d.Line == u.Line {
				return d.Header, ArmCounted
			}
		}
	}
	return "", ""
}

// lineOf is the 1-based line of a byte offset.
func (sf *sourceFile) lineOf(offset int) int {
	if offset > len(sf.text) {
		offset = len(sf.text)
	}
	return strings.Count(sf.text[:max(offset, 0)], "\n") + 1
}
