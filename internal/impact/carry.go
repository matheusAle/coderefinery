package impact

// Carry (docs/design-cli.md §4.4 step 3, last sentence): every base test
// the selection did not run keeps its result, footprint and targets, moved
// onto the head: renamed files take their new path, edited files map each
// line through the hunks (change.File.MapLine) and each arm, block or
// region to the head unit at the mapped place. The head coverage of a file
// is what the run executed, plus what the carried tests executed, plus
// what the base executed outside any test (import time, class loading).
// Whatever cannot be mapped exactly is Unresolved: the caller runs the
// whole module instead of storing an approximation.

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/change"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// FileCov is one file's coverage: the tool's universe and what ran.
type FileCov struct {
	Granularity string
	Lines       []int            // executable lines
	Units       []footprint.Unit // every arm, block, region or probe
	Hit         []int            // lines executed
	Taken       []string         // unit ids executed
	Parsed      bool             // Lines are our parser's (store.FileCoverage.Parsed)
}

// Method is one JaCoCo method counter (Java's CRAP coverage).
type Method struct {
	File            string
	Name            string
	Line            int
	Covered, Missed int
}

// Fresh is what the selected run measured (head paths and unit ids).
type Fresh struct {
	Tests   map[string]bool     // every test key the run reported
	Files   map[string]*FileCov // the run's coverage by head path
	Methods []Method
	// Universe is the footprint collector's files (its units may differ
	// from the coverage report's: JaCoCo probes beside branch counts).
	Universe map[string]*footprint.File
}

// Merged is the head module: the fresh run plus everything carried.
type Merged struct {
	Tests      []store.Test               // carried results rows
	Footprints map[string]*footprint.Test // carried tests' footprints and targets, on the head
	Universe   map[string]*footprint.File // the head universe of every file a carried footprint names
	Files      map[string]*FileCov        // the merged coverage of every head file
	Methods    []Method                   // the merged method counters
	Unresolved []string                   // what could not be carried exactly (run the whole module)
}

// carrier is one Carry call's state.
type carrier struct {
	ctx     context.Context
	in      Input
	sel     *Selection
	fresh   *Fresh
	out     *Merged
	units   map[int64][]store.Unit          // base units by file version
	heads   map[string]map[unitKey][]string // head unit ids by structure, per head file
	baseCov map[string]store.FileCoverage   // base coverage rows by base path
}

// Carry merges the base's carried tests into the fresh run of sel.
func Carry(ctx context.Context, in Input, sel *Selection, fresh *Fresh) (*Merged, error) {
	c := &carrier{ctx: ctx, in: in, sel: sel, fresh: fresh, units: map[int64][]store.Unit{}, heads: map[string]map[unitKey][]string{},
		baseCov: map[string]store.FileCoverage{},
		out:     &Merged{Footprints: map[string]*footprint.Test{}, Universe: map[string]*footprint.File{}, Files: map[string]*FileCov{}}}
	if fresh == nil {
		c.fresh = &Fresh{Tests: map[string]bool{}, Files: map[string]*FileCov{}}
	}
	if in.Runs.Has(store.Coverage) {
		rows, err := in.Base.Store.Coverage(ctx, in.Runs.Coverage.ID)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			c.baseCov[r.Path] = r
		}
	}
	carried := map[string]bool{}
	for _, t := range sel.tests {
		if sel.carries(t) && !c.fresh.Tests[t.Key] {
			carried[t.Key] = true
			c.out.Tests = append(c.out.Tests, t)
		}
	}
	if sel.footprints == nil && in.Runs.Has(store.Footprints) {
		var err error
		if sel.footprints, err = in.Base.Store.Footprints(ctx, in.Runs.Footprints.ID); err != nil {
			return nil, err
		}
	}
	if err := c.footprints(carried); err != nil {
		return nil, err
	}
	if err := c.targets(carried); err != nil {
		return nil, err
	}
	if err := c.coverage(carried); err != nil {
		return nil, err
	}
	if err := c.methods(); err != nil {
		return nil, err
	}
	sort.Strings(c.out.Unresolved)
	return c.out, nil
}

func (c *carrier) unresolved(format string, args ...any) {
	why := fmt.Sprintf(format, args...)
	for _, u := range c.out.Unresolved {
		if u == why {
			return
		}
	}
	c.out.Unresolved = append(c.out.Unresolved, why)
}

// headPath is where a base path lives in the head ("" deleted) and its change.
func (c *carrier) headPath(old string) (string, *change.File) {
	ch := c.in.Changes
	if ch.Deleted[old] {
		return "", nil
	}
	head := old
	if r, ok := ch.Renames[old]; ok {
		head = r
	}
	return head, ch.Files[head]
}

// moved reports whether a file's lines or unit ids may differ in the head:
// edited, or renamed (unit ids may embed the path).
func moved(head, old string, f *change.File) bool {
	return f != nil && (len(f.Hunks) > 0 || f.Whole || head != old)
}

// footprints moves the carried tests' footprints onto the head.
func (c *carrier) footprints(carried map[string]bool) error {
	for _, fp := range c.sel.footprints {
		if !carried[fp.Test] {
			continue
		}
		head, f := c.headPath(fp.Path)
		if head == "" {
			c.unresolved("carried test %s ran %s, which was deleted", fp.Test, fp.Path)
			continue
		}
		lines, ok1 := c.mapLines(fp.Lines, f)
		setup, ok2 := c.mapLines(fp.SetupLines, f)
		units, ok3, err := c.mapUnits(fp.FileVersion, fp.Units, head, fp.Path, f)
		if err != nil {
			return err
		}
		setupUnits, ok4, err := c.mapUnits(fp.FileVersion, fp.SetupUnits, head, fp.Path, f)
		if err != nil {
			return err
		}
		if !ok1 || !ok2 || !ok3 || !ok4 {
			c.unresolved("the footprint of %s in %s does not map onto the head", fp.Test, head)
			continue
		}
		t := c.out.Footprints[fp.Test]
		if t == nil {
			t = &footprint.Test{Covered: map[string]*footprint.Covered{}}
			c.out.Footprints[fp.Test] = t
		}
		t.Covered[head] = &footprint.Covered{Lines: lines, Units: units, SetupLines: setup, SetupUnits: setupUnits}
		if err := c.universe(head, fp.Path, fp.FileVersion, f); err != nil {
			return err
		}
	}
	return nil
}

// universe records the head universe of a file carried footprints name:
// the fresh run's when it reported the file, else the base's (unchanged).
func (c *carrier) universe(head, old string, fv int64, f *change.File) error {
	if _, ok := c.out.Universe[head]; ok {
		return nil
	}
	if u := c.fresh.Universe[head]; u != nil {
		c.out.Universe[head] = u
		return nil
	}
	if moved(head, old, f) {
		c.unresolved("%s changed but the selected tests did not report it", head)
		return nil
	}
	units, err := c.baseUnits(fv)
	if err != nil {
		return err
	}
	u := &footprint.File{Units: make([]footprint.Unit, 0, len(units))}
	for _, su := range units {
		u.Units = append(u.Units, toFootprint(su))
	}
	if row, ok := c.baseCov[old]; ok {
		u.Granularity, u.Lines = row.Granularity, row.Exec.Ints()
	}
	c.out.Universe[head] = u
	return nil
}

// mapLines maps base lines onto the head (ok false: one was changed).
func (c *carrier) mapLines(b store.Bits, f *change.File) ([]int, bool) {
	lines := b.Ints()
	if f == nil || len(f.Hunks) == 0 && !f.Whole {
		return lines, true
	}
	out := make([]int, 0, len(lines))
	for _, l := range lines {
		n, ok := f.MapLine(l)
		if !ok {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

// mapUnits maps base unit ordinals to head unit ids: the same id in an
// unmoved file, else the head unit with the same structure at the mapped
// lines (ok false: none, or more than one).
func (c *carrier) mapUnits(fv int64, b store.Bits, head, old string, f *change.File) ([]string, bool, error) {
	if len(b) == 0 {
		return nil, true, nil
	}
	units, err := c.baseUnits(fv)
	if err != nil {
		return nil, false, err
	}
	byOrd := make(map[int]store.Unit, len(units))
	for _, u := range units {
		byOrd[u.Ord] = u
	}
	var index map[unitKey][]string
	if moved(head, old, f) {
		if index = c.headIndex(head); index == nil {
			return nil, false, nil
		}
	}
	var out []string
	for _, ord := range b.Ints() {
		u, ok := byOrd[ord]
		if !ok {
			return nil, false, nil
		}
		if index == nil {
			out = append(out, u.UID)
			continue
		}
		k, ok := keyOf(toFootprint(u), f)
		if !ok || len(index[k]) != 1 {
			return nil, false, nil
		}
		out = append(out, index[k][0])
	}
	return out, true, nil
}

func (c *carrier) baseUnits(fv int64) ([]store.Unit, error) {
	if u, ok := c.units[fv]; ok {
		return u, nil
	}
	u, err := c.in.Base.Store.Units(c.ctx, fv)
	c.units[fv] = u
	return u, err
}

// headIndex is the fresh run's units of a head file by structure (nil:
// the run did not report the file).
func (c *carrier) headIndex(head string) map[unitKey][]string {
	if idx, ok := c.heads[head]; ok {
		return idx
	}
	fc, fu := c.fresh.Files[head], c.fresh.Universe[head]
	if fc == nil && fu == nil {
		c.heads[head] = nil
		return nil
	}
	idx := map[unitKey][]string{}
	seen := map[string]bool{}
	var units []footprint.Unit
	if fc != nil {
		units = append(units, fc.Units...)
	}
	if fu != nil {
		units = append(units, fu.Units...)
	}
	for _, u := range units {
		if seen[u.ID] {
			continue
		}
		seen[u.ID] = true
		k, _ := keyOf(u, nil)
		idx[k] = append(idx[k], u.ID)
	}
	c.heads[head] = idx
	return idx
}

// unitKey is a unit's structure: everything but its id, lines mapped. A
// JaCoCo probe also keeps its index in the class (probe: the id's part
// after the class id, which any edit of the class changes): probes of one
// line share everything else, and the index tells them apart as long as
// the class's probes keep their numbers.
type unitKey struct {
	kind                     string
	line, col, endLine, endC int
	to, arm, of              int
	typ                      string
	probe                    string
}

// keyOf is u's structure with its lines mapped through f (ok false: a line changed).
func keyOf(u footprint.Unit, f *change.File) (unitKey, bool) {
	m := func(l int) (int, bool) {
		if l == 0 || f == nil || len(f.Hunks) == 0 {
			return l, true
		}
		return f.MapLine(l)
	}
	line, ok1 := m(u.Line)
	end, ok2 := m(u.EndLine)
	to, ok3 := u.To, true
	switch {
	case u.To > 0:
		to, ok3 = m(u.To)
	case u.To < 0:
		var n int
		n, ok3 = m(-u.To)
		to = -n
	}
	probe := ""
	if u.Kind == footprint.KindProbe {
		probe = u.ID[strings.LastIndexByte(u.ID, ':')+1:]
	}
	return unitKey{kind: u.Kind, line: line, col: u.Column, endLine: end, endC: u.EndColumn, to: to, arm: u.Arm, of: u.Of, typ: u.Type, probe: probe},
		ok1 && ok2 && ok3
}

func toFootprint(u store.Unit) footprint.Unit {
	return footprint.Unit{ID: u.UID, Kind: u.Kind, Line: u.Line, Column: u.Column, EndLine: u.EndLine, EndColumn: u.EndColumn,
		To: u.To, Arm: u.Arm, Of: u.Of, Type: u.Type}
}

// targets moves the carried tests' direct targets onto the head.
func (c *carrier) targets(carried map[string]bool) error {
	if !c.in.Runs.Has(store.Footprints) {
		return nil
	}
	ts, err := c.in.Base.Store.Targets(c.ctx, c.in.Runs.Footprints.ID)
	if err != nil {
		return err
	}
	for _, t := range ts {
		if !carried[t.Test] {
			continue
		}
		head, f := c.headPath(t.Path)
		line, ok := t.Line, head != ""
		if ok && t.Line > 0 && f != nil && len(f.Hunks) > 0 {
			line, ok = f.MapLine(t.Line)
		}
		if !ok {
			c.unresolved("the target %s of %s does not map onto the head", t.Name, t.Test)
			continue
		}
		ft := c.out.Footprints[t.Test]
		if ft == nil {
			ft = &footprint.Test{Covered: map[string]*footprint.Covered{}}
			c.out.Footprints[t.Test] = ft
		}
		ft.Targets = append(ft.Targets, footprint.Target{File: head, Line: line, Name: t.Name})
	}
	return nil
}

// coverage merges each head file's coverage: fresh ∪ carried ∪ the base's
// executed lines and units no base test owns.
func (c *carrier) coverage(carried map[string]bool) error {
	type acc struct {
		lines map[int]bool
		units map[string]bool
	}
	add := func(m map[string]*acc, head string, lines []int, units []string) {
		a := m[head]
		if a == nil {
			a = &acc{lines: map[int]bool{}, units: map[string]bool{}}
			m[head] = a
		}
		for _, l := range lines {
			a.lines[l] = true
		}
		for _, u := range units {
			a.units[u] = true
		}
	}
	extra := map[string]*acc{}
	for key, t := range c.out.Footprints {
		if !carried[key] {
			continue
		}
		for head, cov := range t.Covered {
			add(extra, head, cov.Lines, cov.Units)
		}
	}
	// what the base ran outside every test, per base path
	ownedLines, ownedUnits := map[string]store.Bits{}, map[string]store.Bits{}
	for _, fp := range c.sel.footprints {
		ownedLines[fp.Path] = store.Or(ownedLines[fp.Path], fp.Lines)
		ownedUnits[fp.Path] = store.Or(ownedUnits[fp.Path], fp.Units)
	}
	olds := make([]string, 0, len(c.baseCov))
	for old := range c.baseCov {
		olds = append(olds, old)
	}
	sort.Strings(olds)
	for _, old := range olds {
		row := c.baseCov[old]
		head, f := c.headPath(old)
		if head == "" {
			continue
		}
		lines, _ := c.mapLinesLoose(store.AndNot(row.Hit, ownedLines[old]), f)
		units, err := c.mapUnitsLoose(row.FileVersion, store.AndNot(row.Taken, ownedUnits[old]), head, old, f)
		if err != nil {
			return err
		}
		add(extra, head, lines, units)
		if c.fresh.Files[head] != nil {
			continue
		}
		if moved(head, old, f) {
			if len(row.Exec) > 0 && (len(extra[head].lines) > 0 || len(c.sel.Picks) > 0) {
				c.unresolved("%s changed but the selected tests did not report it", head)
			}
			continue
		}
		all, err := c.baseUnits(row.FileVersion)
		if err != nil {
			return err
		}
		fc := &FileCov{Granularity: row.Granularity, Lines: row.Exec.Ints(), Parsed: row.Parsed}
		for _, u := range all {
			if row.Units.Has(u.Ord) {
				fc.Units = append(fc.Units, toFootprint(u))
			}
		}
		c.out.Files[head] = fc
	}
	for head, fc := range c.fresh.Files {
		c.out.Files[head] = &FileCov{Granularity: fc.Granularity, Lines: fc.Lines, Units: fc.Units, Hit: fc.Hit, Taken: fc.Taken, Parsed: fc.Parsed}
	}
	for head, a := range extra {
		fc := c.out.Files[head]
		if fc == nil {
			continue
		}
		hit := map[int]bool{}
		for _, l := range fc.Hit {
			hit[l] = true
		}
		for l := range a.lines {
			hit[l] = true
		}
		taken := map[string]bool{}
		for _, u := range fc.Taken {
			taken[u] = true
		}
		for u := range a.units {
			taken[u] = true
		}
		fc.Hit, fc.Taken = sortedInts(hit), sortedKeys(taken)
	}
	return nil
}

// mapLinesLoose maps what maps (a changed line is dropped: the fresh run,
// which loaded the changed file, reports it).
func (c *carrier) mapLinesLoose(b store.Bits, f *change.File) ([]int, error) {
	lines := b.Ints()
	if f == nil || len(f.Hunks) == 0 && !f.Whole {
		return lines, nil
	}
	out := make([]int, 0, len(lines))
	for _, l := range lines {
		if n, ok := f.MapLine(l); ok {
			out = append(out, n)
		}
	}
	return out, nil
}

func (c *carrier) mapUnitsLoose(fv int64, b store.Bits, head, old string, f *change.File) ([]string, error) {
	if len(b) == 0 {
		return nil, nil
	}
	units, err := c.baseUnits(fv)
	if err != nil {
		return nil, err
	}
	var index map[unitKey][]string
	if moved(head, old, f) {
		if index = c.headIndex(head); index == nil {
			return nil, nil
		}
	}
	var out []string
	for _, u := range units {
		if !b.Has(u.Ord) {
			continue
		}
		if index == nil {
			out = append(out, u.UID)
			continue
		}
		if k, ok := keyOf(toFootprint(u), f); ok && len(index[k]) == 1 {
			out = append(out, index[k][0])
		}
	}
	return out, nil
}

// methods merges JaCoCo method counters, which footprints (lines) cannot
// add up: a method no carried test runs keeps the fresh counter; one only
// carried tests run, or whose executed lines are the base's, keeps the
// base counter; any other mix is unresolved.
func (c *carrier) methods() error {
	if len(c.fresh.Methods) == 0 {
		return nil
	}
	var base []store.Method
	if c.in.Runs.Has(store.Coverage) {
		var err error
		if base, err = c.in.Base.Store.Methods(c.ctx, c.in.Runs.Coverage.ID); err != nil {
			return err
		}
	}
	carriedLines := map[string]map[int]bool{} // head file -> lines carried tests ran
	for _, t := range c.out.Footprints {
		for head, cov := range t.Covered {
			if carriedLines[head] == nil {
				carriedLines[head] = map[int]bool{}
			}
			for _, l := range cov.Lines {
				carriedLines[head][l] = true
			}
		}
	}
	baseFV := map[int64]string{} // base fv -> base path
	for old, row := range c.baseCov {
		baseFV[row.FileVersion] = old
	}
	byFile := map[string][]Method{}
	for _, m := range c.fresh.Methods {
		byFile[m.File] = append(byFile[m.File], m)
	}
	for head, ms := range byFile {
		sort.SliceStable(ms, func(i, j int) bool { return ms[i].Line < ms[j].Line })
		used := map[int]bool{} // base counters already paired
		for i, m := range ms {
			hi := rangeEnd(ms, i)
			if !anyIn(carriedLines[head], m.Line, hi) {
				c.out.Methods = append(c.out.Methods, m)
				continue
			}
			b, ok := c.baseMethod(base, baseFV, head, m, used)
			if !ok || b.Covered+b.Missed != m.Covered+m.Missed || !c.sameLines(head, m.Line, hi) {
				c.unresolved("the JaCoCo counter of %s#%s mixes selected and carried tests", head, m.Name)
				c.out.Methods = append(c.out.Methods, m)
				continue
			}
			c.out.Methods = append(c.out.Methods, Method{File: head, Name: m.Name, Line: m.Line, Covered: b.Covered, Missed: b.Missed})
		}
	}
	sort.Slice(c.out.Methods, func(i, j int) bool {
		a, b := c.out.Methods[i], c.out.Methods[j]
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Line < b.Line
	})
	return nil
}

// rangeEnd is the last line of ms[i]'s range: before the next line that
// holds another method (methods on one line, such as two constructors
// whose field initializers come first, share the range).
func rangeEnd(ms []Method, i int) int {
	for _, n := range ms[i+1:] {
		if n.Line > ms[i].Line {
			return n.Line - 1
		}
	}
	return 1 << 30
}

// baseMethod is the base counter of a head method (same name, mapped
// line) not yet paired (used, by index into base). Methods sharing name
// and line (overloaded constructors starting at the same field
// initializer: JaCoCo names both <init>) pair with the counter of the same
// size (covered + missed), else the first one left.
func (c *carrier) baseMethod(base []store.Method, baseFV map[int64]string, head string, m Method, used map[int]bool) (store.Method, bool) {
	first := -1
	for i, b := range base {
		if used[i] {
			continue
		}
		old := baseFV[b.FileVersion]
		h, f := c.headPath(old)
		if h != head || b.Name != m.Name {
			continue
		}
		line := b.Line
		if f != nil && len(f.Hunks) > 0 {
			var ok bool
			if line, ok = f.MapLine(b.Line); !ok {
				continue
			}
		}
		if line != m.Line {
			continue
		}
		if b.Covered+b.Missed == m.Covered+m.Missed {
			used[i] = true
			return b, true
		}
		if first < 0 {
			first = i
		}
	}
	if first < 0 {
		return store.Method{}, false
	}
	used[first] = true
	return base[first], true
}

// sameLines reports whether the merged head lines executed in lo..hi are
// the base's executed lines there (mapped): the method ran the same code.
func (c *carrier) sameLines(head string, lo, hi int) bool {
	fc := c.out.Files[head]
	if fc == nil {
		return false
	}
	var old string
	var f *change.File
	for o := range c.baseCov {
		if h, ch := c.headPath(o); h == head {
			old, f = o, ch
		}
	}
	if old == "" {
		return false
	}
	baseHit, _ := c.mapLinesLoose(c.baseCov[old].Hit, f)
	want := map[int]bool{}
	for _, l := range baseHit {
		if l >= lo && l <= hi {
			want[l] = true
		}
	}
	got := 0
	for _, l := range fc.Hit {
		if l >= lo && l <= hi {
			if !want[l] {
				return false
			}
			got++
		}
	}
	return got == len(want)
}

func anyIn(set map[int]bool, lo, hi int) bool {
	for l := range set {
		if l >= lo && l <= hi {
			return true
		}
	}
	return false
}

func sortedInts(set map[int]bool) []int {
	out := make([]int, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Ints(out)
	return out
}
