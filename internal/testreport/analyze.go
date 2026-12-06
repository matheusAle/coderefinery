package testreport

import (
	"math"
	"path"
	"regexp"
	"sort"
	"strings"
)

// Level is a test level.
type Level string

const (
	Unit        Level = "unit"
	Integration Level = "integration"
	API         Level = "api"
	E2E         Level = "e2e"
)

var levelOrder = map[Level]int{Unit: 0, Integration: 1, API: 2, E2E: 3}

// Row is one report row (a case, or a parametrized group with --group).
type Row struct {
	ID, File           string
	Level              Level
	LevelInferred      bool // decided by fan-out, shown as "unit~"
	Kills, Unique, Fns int
	Runs               int // functions executed per contexts; -1 when unknown
	InCover            bool
	ShadowedBy         []string
	// Copies is the ids of this test in its project's other suites (the
	// same bare id, design-monorepo §7), sorted; nil for a test one suite
	// runs. Copies are one test to the set cover (see Analyze).
	Copies []string
	// TestKills is the kills of the test over its copies (the union); Kills
	// without copies.
	TestKills  int
	Flaky      bool
	Cases      int
	Duration   float64 // seconds; +Inf when unknown
	kills      []int
	namespaces map[string]bool
}

// KillIndices is the row's kills: ascending indices into Matrix.Mutants.
func (r Row) KillIndices() []int { return r.kills }

// Offender is a zero-kill or shadowed row (exit 3).
func (r Row) Offender() bool { return !r.Flaky && (r.ZeroKill() || len(r.ShadowedBy) > 0) }

// ZeroKill is a row whose test kills nothing in any of its copies.
func (r Row) ZeroKill() bool { return r.Kills == 0 && r.TestKills == 0 }

var levelDirs = []struct {
	level Level
	dirs  []string
}{
	{E2E, []string{"e2e", "end2end", "end-to-end", "cypress", "playwright", "acceptance"}},
	{API, []string{"api", "contract", "contracts", "http", "rest", "graphql"}},
	{Integration, []string{"integration", "integration_tests", "integration-tests", "it", "functional"}},
	{Unit, []string{"unit", "unit_tests", "unittest"}},
}

var levelNames = []struct {
	level Level
	re    *regexp.Regexp
}{
	{E2E, regexp.MustCompile(`(\.e2e\.|_e2e)`)},
	{API, regexp.MustCompile(`(\.api\.|^test_api_|_api_test\.)`)},
	{Integration, regexp.MustCompile(`(\.int\.|\.integration\.|^test_integration_|_integration_test\.)`)},
	{Unit, regexp.MustCompile(`\.unit\.`)},
}

var javaIT = regexp.MustCompile(`(IT|ITCase)\.java$`) // case-sensitive

var rustIntegration = regexp.MustCompile(`(^|/)tests/[^/]+\.rs$`)

// LevelOf is §4's path rule: lowercased directory segments first, then the
// file name; ok=false means it must be inferred from fan-out.
func LevelOf(file string) (Level, bool) {
	if file == "" {
		return "", false
	}
	dir, name := path.Split(file)
	for _, seg := range strings.Split(strings.ToLower(strings.Trim(dir, "/")), "/") {
		for _, l := range levelDirs {
			for _, d := range l.dirs {
				if seg == d {
					return l.level, true
				}
			}
		}
	}
	if javaIT.MatchString(name) {
		return Integration, true
	}
	for _, l := range levelNames {
		if l.re.MatchString(strings.ToLower(name)) {
			return l.level, true
		}
	}
	if rustIntegration.MatchString(file) {
		return Integration, true
	}
	return "", false
}

// Analyze computes the rows over the whole matrix (§4 definitions).
//
// The copies of one test (its ids in a project's several suites,
// Matrix.Copies; design-monorepo §7) are one test to the math: one
// candidate of the covering set with the union of their kills, its level
// the lowest and its duration the shortest of theirs. So copies never
// shadow each other, a kill they share is unique when no other test kills
// it, and a copy that kills nothing while another copy kills is not
// zero-kill. Each copy keeps its own row (its own Kills); a shadowed test
// is shadowed in each of its copies, and a covering test is named by its
// copies that kill what it covers.
func Analyze(m *Matrix, durations map[string]float64) []Row {
	rows := make([]Row, len(m.Tests))
	for i, c := range m.Tests {
		r := Row{ID: c.ID, File: c.File, Runs: -1, Cases: 1, Flaky: m.Flaky[c.ID], kills: m.Kills[c.ID], namespaces: map[string]bool{}}
		if n := m.caseCounts[c.ID]; n > 0 {
			r.Cases = n
		}
		r.Duration = math.Inf(1)
		if d, ok := durations[c.ID]; ok {
			r.Duration = d
		}
		forms := map[string]bool{}
		for _, k := range r.kills {
			mu := m.Mutants[k]
			forms[mu.Namespace+"\x00"+mu.Form] = true
			r.namespaces[mu.Namespace] = true
		}
		r.Kills, r.Fns = len(r.kills), len(forms)
		if m.Runs != nil {
			r.Runs = len(m.Runs[c.ID])
		}
		locator := c.File
		if locator == "" {
			locator = c.Locator
		}
		if kind := m.Kinds[c.ID]; kind != "" { // the suite's declared kind beats the path rule and fan-out
			r.Level = kind
		} else if lvl, ok := LevelOf(locator); ok {
			r.Level = lvl
		} else {
			fanout := max(len(r.namespaces), r.Runs)
			r.Level, r.LevelInferred = Unit, true
			if fanout >= 3 {
				r.Level = Integration
			}
		}
		rows[i] = r
	}
	units, unitOf := unitsOf(m, rows)
	owners := map[int]int{} // mutant -> number of tests (units) killing it
	var candidates []int
	universe := map[int]bool{}
	for u, t := range units {
		if len(t.live) == 0 {
			continue
		}
		candidates = append(candidates, u)
		for _, k := range t.kills {
			owners[k]++
			universe[k] = true
		}
	}
	for i := range rows {
		t := units[unitOf[i]]
		rows[i].TestKills = len(t.kills)
		for _, j := range t.rows {
			if j != i {
				rows[i].Copies = append(rows[i].Copies, rows[j].ID)
			}
		}
		sort.Strings(rows[i].Copies)
		if rows[i].Flaky {
			continue
		}
		for _, k := range rows[i].kills {
			if owners[k] == 1 {
				rows[i].Unique++
			}
		}
	}
	cover := greedy(units, candidates, universe)
	inCover := map[int]bool{}
	for _, u := range cover {
		inCover[u] = true
	}
	for u, t := range units {
		if len(t.live) == 0 {
			continue
		}
		var by []string
		if !inCover[u] && len(t.kills) > 0 {
			own := map[int]bool{}
			for _, k := range t.kills {
				own[k] = true
			}
			for _, c := range greedy(units, cover, own) {
				by = append(by, units[c].killersOf(rows, own)...)
			}
		}
		for _, i := range t.live {
			rows[i].InCover = inCover[u]
			rows[i].ShadowedBy = by
		}
	}
	return rows
}

// unit is one test to the covering set: a row, or the copies of one test
// in a project's several suites.
type unit struct {
	id       string // the smallest id of its live rows (the tie-break)
	rows     []int  // its rows, ascending
	live     []int  // its rows that are not flaky
	kills    []int  // the union of the live rows' kills, ascending
	level    Level  // the lowest of the live rows'
	duration float64
}

// unitsOf groups the rows by Matrix.Copies (a row without one is its own
// unit), in row order; unitOf is each row's unit.
func unitsOf(m *Matrix, rows []Row) (units []unit, unitOf []int) {
	unitOf = make([]int, len(rows))
	at := map[string]int{}
	for i, r := range rows {
		key := "\x00" + r.ID
		if c := m.Copies[r.ID]; c != "" {
			key = c
		}
		u, ok := at[key]
		if !ok {
			u = len(units)
			at[key] = u
			units = append(units, unit{duration: math.Inf(1)})
		}
		unitOf[i] = u
		units[u].rows = append(units[u].rows, i)
	}
	for u := range units {
		t := &units[u]
		set := map[int]bool{}
		for _, i := range t.rows {
			r := rows[i]
			if r.Flaky {
				continue
			}
			if len(t.live) == 0 || r.ID < t.id {
				t.id = r.ID
			}
			if len(t.live) == 0 || levelOrder[r.Level] < levelOrder[t.level] {
				t.level = r.Level
			}
			t.live = append(t.live, i)
			t.duration = min(t.duration, r.Duration)
			for _, k := range r.kills {
				set[k] = true
			}
		}
		t.kills = sortedInts(set)
	}
	return units, unitOf
}

// killersOf is the ids of the unit's live rows that kill a mutant of own,
// sorted.
func (t unit) killersOf(rows []Row, own map[int]bool) []string {
	var out []string
	for _, i := range t.live {
		for _, k := range rows[i].kills {
			if own[k] {
				out = append(out, rows[i].ID)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// greedy is the covering-set heuristic over units: each step takes the
// unit with the most uncovered kills; ties go to the lower level, then to a
// clearly shorter duration, then to the smaller id. A duration is clearly
// shorter only when the other is more than durationRatio times it AND more
// than durationGap longer (an unknown duration is +Inf, so a known one is
// clearly shorter): JUnit durations of equivalent tests jitter between runs
// by more than their difference, so "the shorter" alone flipped which of two
// tests with the same kills was shadowed from one run to the next (commons-cli
// testBuilderGet / testBuilderBuild, bytes' allocator test copies). The
// rule is applied to the tied units as a pool, not pairwise: the shortest
// duration among them sets the bar, every unit not clearly longer than it
// stays in, and the smallest id among those wins, so the pick depends on
// neither the scan order nor durations that are close.
func greedy(units []unit, candidates []int, universe map[int]bool) []int {
	left := map[int]bool{}
	for k := range universe {
		left[k] = true
	}
	var picked []int
	used := map[int]bool{}
	gains := make(map[int]int, len(candidates))
	for len(left) > 0 {
		bestGain, bestLevel, shortest := 0, 0, math.Inf(1)
		for _, i := range candidates {
			if used[i] {
				continue
			}
			gain := 0
			for _, k := range units[i].kills {
				if left[k] {
					gain++
				}
			}
			gains[i] = gain
			lvl := levelOrder[units[i].level]
			switch {
			case gain == 0:
			case gain > bestGain || gain == bestGain && lvl < bestLevel:
				bestGain, bestLevel, shortest = gain, lvl, units[i].duration
			case gain == bestGain && lvl == bestLevel:
				shortest = min(shortest, units[i].duration)
			}
		}
		if bestGain == 0 {
			break
		}
		best := -1
		for _, i := range candidates {
			if used[i] || gains[i] != bestGain || levelOrder[units[i].level] != bestLevel || clearlyShorter(shortest, units[i].duration) {
				continue
			}
			if best < 0 || units[i].id < units[best].id {
				best = i
			}
		}
		used[best] = true
		picked = append(picked, best)
		for _, k := range units[best].kills {
			delete(left, k)
		}
	}
	return picked
}

// A duration decides a tie only past both bars (greedy).
const (
	durationRatio = 2.0
	durationGap   = 0.050 // seconds
)

// clearlyShorter reports whether duration a is clearly shorter than b: b is
// more than durationRatio times a and more than durationGap longer. Two
// unknown (+Inf) durations are not.
func clearlyShorter(a, b float64) bool {
	if math.IsInf(b, 1) {
		return !math.IsInf(a, 1)
	}
	return b > a*durationRatio && b-a > durationGap
}

// LevelGroup is one form killed at two or more levels.
type LevelGroup struct {
	Namespace, Form string
	ByLevel         map[Level][]string // level -> row IDs (sorted)
	KillsAt         map[Level]int      // level -> distinct kills in the form
	Higher, Lower   Level
	Extra           int // kills of the highest level the lower ones miss
}

// Recommendation is "keep-lower" or "keep-both".
func (g LevelGroup) Recommendation() string {
	if g.Extra == 0 {
		return "keep-lower"
	}
	return "keep-both"
}

// SameFunction is every form killed by rows at two or more levels, by
// namespace and form (flaky rows left out).
func SameFunction(m *Matrix, rows []Row) []LevelGroup {
	type key struct{ ns, form string }
	byForm := map[key]map[Level]map[string]bool{}
	kills := map[key]map[Level]map[int]bool{}
	for _, r := range rows {
		if r.Flaky {
			continue
		}
		for _, k := range r.kills {
			mu := m.Mutants[k]
			fk := key{mu.Namespace, mu.Form}
			if byForm[fk] == nil {
				byForm[fk], kills[fk] = map[Level]map[string]bool{}, map[Level]map[int]bool{}
			}
			if byForm[fk][r.Level] == nil {
				byForm[fk][r.Level], kills[fk][r.Level] = map[string]bool{}, map[int]bool{}
			}
			byForm[fk][r.Level][r.ID] = true
			kills[fk][r.Level][k] = true
		}
	}
	var out []LevelGroup
	for fk, levels := range byForm {
		if len(levels) < 2 {
			continue
		}
		g := LevelGroup{Namespace: fk.ns, Form: fk.form, ByLevel: map[Level][]string{}, KillsAt: map[Level]int{}}
		var present []Level
		for l, ids := range levels {
			present = append(present, l)
			for id := range ids {
				g.ByLevel[l] = append(g.ByLevel[l], id)
			}
			sort.Strings(g.ByLevel[l])
			g.KillsAt[l] = len(kills[fk][l])
		}
		sort.Slice(present, func(i, j int) bool { return levelOrder[present[i]] < levelOrder[present[j]] })
		g.Lower, g.Higher = present[0], present[len(present)-1]
		lower := map[int]bool{}
		for _, l := range present[:len(present)-1] {
			for k := range kills[fk][l] {
				lower[k] = true
			}
		}
		for k := range kills[fk][g.Higher] {
			if !lower[k] {
				g.Extra++
			}
		}
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Form < out[j].Form
	})
	return out
}
