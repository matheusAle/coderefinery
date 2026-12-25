package footprint

// The Go collector (docs/design-footprints.md §6b): `go test -json -count=1
// -covermode=count -coverpkg=./... -exec <wrapper>` runs every test in its
// own process (golang_exec.go). BuildGo turns the merged coverprofile (the
// universe) and the per-test sparse profiles into the standard file.
// Granularity "block": a unit is a Go cover block `l.c-l.c`; blocks without
// statements (an empty case or else) are never counted by the tool, so they
// are left out as unknown, not untaken. The implicit else of an `if` without
// one is derived in count mode: the block holding the condition ran more
// often than the then block (unit kind "else", id `<if line>.<col>!else`).

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/branch"
	"github.com/coderefinery-dev/coderefinery/internal/coverage"
	"github.com/coderefinery-dev/coderefinery/internal/crap"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
)

// Unit kinds of the Go collector.
const (
	KindBlock = "block"
	KindElse  = "else" // derived: the implicit else of an if without one
)

// goModule is a Go module's paths: its import path and where it sits.
type goModule struct {
	path   string // module path from go.mod
	dir    string // absolute
	prefix string // the module dir relative to the repo root, with a trailing /, "" at the root
	rel    string // "." at the root
}

func newGoModule(root, moduleDir string) (goModule, error) {
	m := goModule{dir: discover.Resolve(moduleDir), rel: "."}
	path, err := crap.GoPackageNamespace(filepath.Join(m.dir, "go.mod"), "")
	if err != nil || path == "" {
		return m, fmt.Errorf("no module path in %s", filepath.Join(m.dir, "go.mod"))
	}
	m.path = path
	if rel, ok := discover.RelativeTo(m.dir, discover.Resolve(root)); ok && rel != "" && rel != "." {
		m.rel, m.prefix = rel, rel+"/"
	}
	return m, nil
}

// file is the repo-relative path of a coverprofile key; ok is false outside
// the module.
func (m goModule) file(key string) (string, bool) {
	below, ok := strings.CutPrefix(key, m.path+"/")
	if !ok {
		return "", false
	}
	return m.prefix + below, true
}

// fileOf is the repo-relative path of a source file (not a test file) in
// the module.
func (m goModule) fileOf(abs string) (string, bool) {
	rel, ok := discover.RelativeTo(discover.Resolve(abs), m.dir)
	if !ok || discover.IsTestFile(rel) {
		return "", false
	}
	return m.prefix + rel, true
}

// importPath is the import path of a package dir inside the module.
func (m goModule) importPath(dir string) string {
	rel, ok := discover.RelativeTo(discover.Resolve(dir), m.dir)
	if !ok || rel == "" || rel == "." {
		return m.path
	}
	return m.path + "/" + rel
}

func blockID(b coverage.GoBlock) string {
	return fmt.Sprintf("%d.%d-%d.%d", b.Pos[0], b.Pos[1], b.Pos[2], b.Pos[3])
}

// goElse is a derived implicit-else unit and the two blocks it comes from.
type goElse struct {
	unit       Unit
	cond, then string // block ids: the block holding the condition, the then block
}

// goUniverse is the measured blocks of one file.
type goUniverse struct {
	file   *File
	blocks map[string]bool // block ids with statements
	elses  []goElse
	stmts  map[string][]int // block id -> the lines its statements start on (coverage.GoBlockLines; nil: the source did not parse)
}

// lines is the executable lines of blocks (coverage.GoBlockLinesOf): the
// lines their statements start on.
func (u *goUniverse) lines(blocks []Unit) []int {
	set := map[int]bool{}
	for _, b := range blocks {
		for _, l := range coverage.GoBlockLinesOf(u.stmts, b.ID, b.Line, b.EndLine) {
			set[l] = true
		}
	}
	lines := make([]int, 0, len(set))
	for l := range set {
		lines = append(lines, l)
	}
	sort.Ints(lines)
	return lines
}

// BuildGo is the standard file of one Go module: the universe from the
// merged coverprofile (blocks with statements, keyed by repo path through
// the module paths of every go.mod below the root; files outside them and
// test files left out), each test's executed
// blocks and derived else arms from its sparse profile, and its direct
// targets from its body (golang_targets.go). Test ids are go test -json's
// (import path::TestX[/sub]).
func BuildGo(root, moduleDir, profile string, f GoFiles) (*Doc, error) {
	m, w, universe, _, err := goProfileUniverse(root, moduleDir, profile)
	if err != nil {
		return nil, err
	}
	ix := newIndex(root)
	doc := &Doc{Format: Format, Language: "go", Module: m.rel, Tool: "go test -covermode=count -coverpkg (a process per test)",
		Granularity: GranBlock, Targets: TargetFunction, Files: map[string]*File{}, Tests: map[string]*Test{}}
	for rel, u := range universe {
		doc.Files[rel] = u.file
	}
	runs, err := readGoRuns(f.Tests)
	if err != nil {
		return nil, err
	}
	targets := newGoTargets(ix, w)
	for _, run := range runs {
		pkg := w.importPath(run.dir)
		for _, t := range run.tests {
			test := &Test{Covered: goCovered(w, universe, t.blocks), Peak: t.peak}
			test.Targets = targets.of(run.dir, t.name)
			doc.Tests[pkg+"::"+t.name] = test
		}
	}
	return doc, nil
}

// goProfileUniverse reads a merged coverprofile: the module, the measured
// blocks of each file (keyed by repo path through the module's import path:
// files outside the module and test files left out) with the derived else
// arms, and every block line of the profile.
func goProfileUniverse(root, moduleDir, profile string) (goModule, goWorld, map[string]*goUniverse, []coverage.GoBlock, error) {
	m, err := newGoModule(root, moduleDir)
	if err != nil {
		return m, nil, nil, nil, err
	}
	w := newGoWorld(root)
	raw, err := os.ReadFile(profile)
	if err != nil {
		return m, nil, nil, nil, err
	}
	universe := map[string]*goUniverse{}
	var all []coverage.GoBlock
	for i, line := range coverage.SplitLines(string(raw)) {
		b, ok, err := coverage.ParseGoBlockLine(line, i+1)
		if err != nil {
			return m, nil, nil, nil, fmt.Errorf("%s: %v", profile, err)
		}
		if !ok {
			continue
		}
		all = append(all, b)
		rel, in := w.file(b.File)
		if !in || b.Stmts == 0 || discover.IsTestFile(rel) {
			continue
		}
		u := universe[rel]
		if u == nil {
			u = &goUniverse{file: &File{}, blocks: map[string]bool{}}
			universe[rel] = u
		}
		if id := blockID(b); !u.blocks[id] {
			u.blocks[id] = true
			u.file.Units = append(u.file.Units, Unit{ID: id, Kind: KindBlock, Line: b.Pos[0], Column: b.Pos[1], EndLine: b.Pos[2], EndColumn: b.Pos[3]})
		}
	}
	ix := newIndex(root)
	for rel, u := range universe {
		sort.Slice(u.file.Units, func(i, j int) bool { return unitLess(u.file.Units[i], u.file.Units[j]) })
		if src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
			u.stmts, _ = coverage.GoBlockLines(src)
		}
		u.file.Lines = u.lines(u.file.Units)
		if sf := ix.file(rel); sf != nil {
			u.elses = derivedElses(sf.decs, u.file.Units)
			for _, e := range u.elses {
				u.file.Units = append(u.file.Units, e.unit)
			}
		}
	}
	return m, w, universe, all, nil
}

// GoCoverage reads a module's merged coverprofile as the coverage layer:
// per repo-relative source file its blocks and derived else arms (the
// footprint collector's units and ids) and what ran. Profile keys are
// import paths; they map to files through the module path in go.mod, so a
// module whose path does not mirror its directories is still covered
// (upstream mutator finds no coverage there: docs/DEVIATIONS.md, oracle
// deviations).
func GoCoverage(root, moduleDir, profile string) (map[string]*File, map[string]*Covered, error) {
	_, w, universe, blocks, err := goProfileUniverse(root, moduleDir, profile)
	if err != nil {
		return nil, nil, err
	}
	files := map[string]*File{}
	for rel, u := range universe {
		files[rel] = u.file
	}
	return files, goCovered(w, universe, blocks), nil
}

// derivedElses: every `if` without an else whose condition block and then
// block are both measured.
func derivedElses(decs []branch.Point, blocks []Unit) []goElse {
	var out []goElse
	for _, d := range decs {
		if d.Kind != "if_statement" || len(d.Arms) != 2 || d.Arms[1].StartLine > 0 {
			continue
		}
		cond, then := innermostBlock(blocks, d.ReachLine, d.ReachColumn), ""
		for _, b := range blocks { // in line order: the first block in the then arm is its entry
			if owner, arm, ok := branch.BlockArm([]branch.Point{d}, b.Line, b.Column); ok && owner.Line == d.Line && arm.Label == d.Arms[0].Label {
				then = b.ID
				break
			}
		}
		if cond != "" && then != "" {
			out = append(out, goElse{unit: Unit{ID: fmt.Sprintf("%d.%d!else", d.Line, d.Column), Kind: KindElse, Line: d.Line, Column: d.Column},
				cond: cond, then: then})
		}
	}
	return out
}

func posLess(l1, c1, l2, c2 int) bool { return l1 < l2 || l1 == l2 && c1 < c2 }

// innermostBlock is the id of the smallest block holding (line, col).
func innermostBlock(blocks []Unit, line, col int) string {
	var best *Unit
	for i := range blocks {
		b := &blocks[i]
		if posLess(line, col, b.Line, b.Column) || !posLess(line, col, b.EndLine, b.EndColumn) {
			continue
		}
		if best == nil || posLess(b.EndLine-b.Line, b.EndColumn-b.Column, best.EndLine-best.Line, best.EndColumn-best.Column) {
			best = b
		}
	}
	if best == nil {
		return ""
	}
	return best.ID
}

// goCovered is one test's executed units and lines per file: its blocks,
// and each derived else whose condition block ran more often than its then
// block.
func goCovered(w goWorld, universe map[string]*goUniverse, blocks []coverage.GoBlock) map[string]*Covered {
	hits := map[string]map[string]int{}
	for _, b := range blocks {
		rel, ok := w.file(b.File)
		if u := universe[rel]; ok && u != nil && u.blocks[blockID(b)] {
			if hits[rel] == nil {
				hits[rel] = map[string]int{}
			}
			hits[rel][blockID(b)] += b.Hits
		}
	}
	out := map[string]*Covered{}
	for rel, byID := range hits {
		u := universe[rel]
		c := &Covered{}
		var units []Unit
		for _, unit := range u.file.Units {
			if unit.Kind == KindBlock && byID[unit.ID] > 0 {
				c.Units = append(c.Units, unit.ID)
				units = append(units, unit)
			}
		}
		for _, e := range u.elses {
			if byID[e.cond] > byID[e.then] {
				c.Units = append(c.Units, e.unit.ID)
			}
		}
		c.Lines = u.lines(units)
		if len(c.Units) > 0 {
			out[rel] = c
		}
	}
	return out
}

// goTestRun is one test's sparse profile and peak memory (0 = none).
type goTestRun struct {
	name   string
	blocks []coverage.GoBlock
	peak   int64
}

// goPackageRun is one test binary's .prof file.
type goPackageRun struct {
	dir   string
	tests []goTestRun
}

// readGoRuns reads every <package>.prof the wrapper wrote: "dir <package
// dir>", then per test "test <name>", "peak <bytes>" when measured, and its
// executed blocks.
func readGoRuns(dir string) ([]goPackageRun, error) {
	matches, _ := filepath.Glob(filepath.Join(dir, "*.prof"))
	sort.Strings(matches)
	var runs []goPackageRun
	for _, path := range matches {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var run goPackageRun
		for i, line := range coverage.SplitLines(string(raw)) {
			if d, ok := strings.CutPrefix(line, "dir "); ok {
				run.dir = d
				continue
			}
			if name, ok := strings.CutPrefix(line, "test "); ok {
				run.tests = append(run.tests, goTestRun{name: name})
				continue
			}
			if peak, ok := strings.CutPrefix(line, "peak "); ok && len(run.tests) > 0 {
				n, err := strconv.ParseInt(peak, 10, 64)
				if err != nil || n < 0 {
					return nil, fmt.Errorf("%s: line %d is not a peak", path, i+1)
				}
				run.tests[len(run.tests)-1].peak = n
				continue
			}
			b, ok, err := coverage.ParseGoBlockLine(line, i+1)
			if err != nil || ok && len(run.tests) == 0 {
				return nil, fmt.Errorf("%s: line %d is not a footprint line", path, i+1)
			}
			if ok {
				last := &run.tests[len(run.tests)-1]
				last.blocks = append(last.blocks, b)
			}
		}
		if run.dir == "" {
			return nil, fmt.Errorf("%s: no package dir", path)
		}
		runs = append(runs, run)
	}
	return runs, nil
}

// onBranchPoint: a unit (a Go block, a JaCoCo probe, an llvm region) lies in
// an arm of a branch point crap counts.
func (sf *sourceFile) onBranchPoint(u Unit) bool {
	d, _ := sf.locate(u)
	return d != ""
}

// locateGo maps a Go unit onto the branch point and arm crap counts: a block by
// the arm holding its start (internal/branch), a derived else onto the
// false arm of its if.
func (sf *sourceFile) locateGo(u Unit) (branchPoint, arm string) {
	switch u.Kind {
	case KindBlock:
		if d, a, ok := branch.BlockArm(sf.decs, u.Line, u.Column); ok {
			return d.Header, a.Label
		}
	case KindElse:
		for _, d := range sf.decs {
			if d.Kind == "if_statement" && d.Line == u.Line && d.Column == u.Column && len(d.Arms) == 2 {
				return d.Header, d.Arms[1].Label
			}
		}
	}
	return "", ""
}
