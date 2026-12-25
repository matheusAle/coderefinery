// Package testreport is the kill-matrix analysis refine runs
// (docs/design-tests.md §4): the matrix of the stored mutants and their
// killers, unique kills, a greedy covering set, shadowed and zero-kill
// tests, test levels.
package testreport

import (
	"sort"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/testresult"
)

// Mutant is one recorded mutant, decoded from its mutation id.
type Mutant struct {
	ID, File, Namespace, Form, Original, Mutant string
	Start, End                                  int
	Killed                                      bool
	KilledBy                                    []string // real test IDs only, sorted
	Sentinel                                    string   // "", "<build>", "<timeout>", "<memory>"
}

// Matrix is the kill matrix.
type Matrix struct {
	Tests        []testresult.Case // results ∪ killers; sorted by ID
	Mutants      []Mutant          // sorted by ID
	Kills        map[string][]int  // test ID -> ascending indices into Mutants
	Unattributed map[string]int    // sentinel -> count
	Attributed   bool              // some outcome has :killed-by
	Failing      []string          // failing (non-flaky) cases of the latest results
	BuildFailed  bool              // the latest results had a build/collection failure
	Flaky        map[string]bool
	Runs         map[string]map[string]bool // test ID -> functions executed (contexts); nil when unknown
	Stale        []string                   // killer ids missing from the results (dropped)
	caseCounts   map[string]int             // ByBase: cases per group row

	// Kinds is the declared kind of each test's suite (measure --kind),
	// by test ID; a test without one has its level inferred (§4).
	Kinds map[string]Level

	// Copies groups the copies of one test: the ids one test file gets in
	// a project's several suites (" @<suite>", design-monorepo §7) map to
	// one key (any string; refine uses project and bare id). Analyze
	// judges them as one test. A test one suite runs has no entry.
	Copies map[string]string
}

// Fold collapses cases onto the row rowOf names ("" = the case's own ID):
// kills are the union, durations summed (unknown when one is), a row is
// flaky when one of its cases is, and Runs is the union of the functions.
// ByBase folds every case onto its Base; refine folds only Go fuzz seeds
// by default (docs/design-cli.md §6).
func (m *Matrix) Fold(rowOf func(c testresult.Case) string) *Matrix {
	out := *m
	out.Kills = map[string][]int{}
	out.Tests = nil
	out.Flaky = map[string]bool{}
	out.Runs = nil
	if m.Kinds != nil {
		out.Kinds = map[string]Level{}
	}
	if m.Runs != nil {
		out.Runs = map[string]map[string]bool{}
	}
	if m.Copies != nil {
		out.Copies = map[string]string{}
	}
	group := map[string]*testresult.Case{}
	var order []string
	counts := map[string]int{}
	for _, c := range m.Tests {
		base := rowOf(c)
		if base == "" {
			base = c.ID
		}
		g := group[base]
		if g == nil {
			cp := c
			cp.ID, cp.Name = base, strings.TrimPrefix(base, strings.TrimSuffix(c.ID, c.Name))
			cp.Duration = 0
			group[base] = &cp
			g = &cp
			order = append(order, base)
		}
		if c.Duration < 0 || g.Duration < 0 {
			g.Duration = -1
		} else {
			g.Duration += c.Duration
		}
		counts[base]++
		if cp := m.Copies[c.ID]; cp != "" && base == c.ID { // a case folded onto its base is one row of every suite already
			out.Copies[base] = cp
		}
		if k := m.Kinds[c.ID]; k != "" {
			out.Kinds[base] = k
		}
		if m.Flaky[c.ID] {
			out.Flaky[base] = true
		}
		set := map[int]bool{}
		for _, i := range out.Kills[base] {
			set[i] = true
		}
		for _, i := range m.Kills[c.ID] {
			set[i] = true
		}
		out.Kills[base] = sortedInts(set)
		if m.Runs != nil {
			if fns := m.Runs[c.ID]; fns != nil {
				if out.Runs[base] == nil {
					out.Runs[base] = map[string]bool{}
				}
				for f := range fns {
					out.Runs[base][f] = true
				}
			}
		}
	}
	sort.Strings(order)
	for _, b := range order {
		out.Tests = append(out.Tests, *group[b])
	}
	out.caseCounts = counts
	return &out
}

func sortedInts(set map[int]bool) []int {
	out := make([]int, 0, len(set))
	for i := range set {
		out = append(out, i)
	}
	sort.Ints(out)
	return out
}
