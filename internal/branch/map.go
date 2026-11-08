package branch

import (
	"sort"
	"strings"
)

func pointsOn(decs []Point, line int, keep func(Point) bool) []Point {
	var out []Point
	for _, d := range decs {
		if d.Line == line && (keep == nil || keep(d)) {
			out = append(out, d)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Column < out[j].Column })
	return out
}

// arcStatements are the Python nodes coverage.py measures arcs from.
var arcStatements = map[string]bool{"if_statement": true, "elif_clause": true, "for_statement": true,
	"while_statement": true, "case_clause": true, "except_clause": true}

// ArcArm locates a coverage.py arc (from, to): it belongs to the branch point on
// line from (among the statements coverage.py measures arcs from), and to
// the arm whose span holds to; otherwise to the branch point's spanless arm
// (false/exit/no match). ok is false when no branch point or arm matches.
func ArcArm(decs []Point, from, to int) (Point, Arm, bool) {
	on := pointsOn(decs, from, func(d Point) bool { return arcStatements[d.Kind] })
	if len(on) == 0 {
		return Point{}, Arm{}, false
	}
	d := on[0]
	var arm *Arm
	for i := range d.Arms {
		if a := &d.Arms[i]; to > 0 && a.containsLine(to) && (arm == nil || a.StartLine > arm.StartLine) {
			arm = a
		}
	}
	if arm == nil {
		for i := range d.Arms {
			if !d.Arms[i].spanned() {
				arm = &d.Arms[i]
				break
			}
		}
	}
	if arm == nil {
		return d, Arm{}, false
	}
	return d, *arm, true
}

// istanbulKinds are the branch point node types an Istanbul branch type maps to.
var istanbulKinds = map[string]map[string]bool{
	"if":          {"if_statement": true},
	"cond-expr":   {"ternary_expression": true},
	"binary-expr": {"binary_expression": true},
	"switch":      {"switch_case": true, "switch_default": true},
}

// IstanbulArm locates arm index (0-based) of an Istanbul branch of type kind
// with of arms, at (line, col) (a switch arm: at its case): the branch point of a
// matching kind on the line, nearest column, ties broken by the arm count; a
// case's single arm. ok is false when nothing matches.
func IstanbulArm(decs []Point, kind string, line, col, index, of int) (Point, Arm, bool) {
	kinds := istanbulKinds[kind]
	on := pointsOn(decs, line, func(d Point) bool { return kinds[d.Kind] })
	if len(on) == 0 {
		return Point{}, Arm{}, false
	}
	best := on[0]
	for _, d := range on[1:] {
		db, dd := absInt(best.Column-col), absInt(d.Column-col)
		if dd < db || dd == db && len(d.Arms) == of && len(best.Arms) != of {
			best = d
		}
	}
	if best.Kind == "switch_case" || best.Kind == "switch_default" {
		index = 0
	}
	if index < 0 || index >= len(best.Arms) {
		return best, Arm{}, false
	}
	return best, best.Arms[index], true
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// BlockArm locates a block or region starting at (line, col): the
// innermost arm (the latest start) whose span holds that point, with its
// branch point. ok is false outside every arm.
func BlockArm(decs []Point, line, col int) (Point, Arm, bool) {
	var owner Point
	var arm *Arm
	for _, d := range decs {
		for k := range d.Arms {
			a := &d.Arms[k]
			if !a.contains(line, col) {
				continue
			}
			if arm == nil || less(arm.StartLine, arm.StartColumn, a.StartLine, a.StartColumn) {
				owner, arm = d, a
			}
		}
	}
	if arm == nil {
		return Point{}, Arm{}, false
	}
	return owner, *arm, true
}

// llvmPoints are the Rust branch points whose condition llvm-cov --branch
// measures as a true/false pair.
var llvmPoints = map[string]bool{"if_expression": true, "while_expression": true}

// LlvmOutcome names an llvm-cov branch outcome: index 0 is true, 1 false.
func LlvmOutcome(index int) string { return []string{"true", "false"}[min(max(index, 0), 1)] }

// LlvmArm locates the llvm-cov --branch condition starting at (line, col),
// outcome index (0 true, 1 false): the operand arm of a && / || chain that
// starts there; otherwise the arm index of the nearest if/while on its line
// that starts before it (true its first arm, false its second).
func LlvmArm(decs []Point, line, col, index int) (Point, Arm, bool) {
	if d, a, ok := operandAt(decs, line, col); ok {
		return d, a, true
	}
	var owner *Point
	for _, d := range pointsOn(decs, line, func(d Point) bool { return llvmPoints[d.Kind] }) {
		if d.Column <= col {
			owner = &d
		}
	}
	if owner != nil && index >= 0 && index < len(owner.Arms) {
		return *owner, owner.Arms[index], true
	}
	return Point{}, Arm{}, false
}

func isOperand(a Arm) bool { return strings.HasPrefix(a.Label, "operand ") }

// operandAt finds the operand arm of a logical chain starting at (line, col).
func operandAt(decs []Point, line, col int) (Point, Arm, bool) {
	for _, d := range decs {
		for _, a := range d.Arms {
			if isOperand(a) && a.StartLine == line && a.StartColumn == col {
				return d, a, true
			}
		}
	}
	return Point{}, Arm{}, false
}
