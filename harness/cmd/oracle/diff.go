package main

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Tolerance says when two numbers are the same value.
//
// The default (FloatTol 0) is exact at upstream's rounding: both sides are
// rounded to the places upstream prints (crapper 4 for coverage and CRAP,
// dryer 12 for scores) and must then be equal, so an unrounded store value
// that rounds to upstream's number passes and nothing else does. FloatTol > 0
// replaces that with |want − got| ≤ FloatTol.
//
// TimeoutFlakes excuses a mutant that one side killed by a timeout (the
// store's '<timeout>' sentinel) and the other let survive: a timeout under
// CPU load is not a value. The metrics adapter cannot see timeouts, so there
// the timeouts are kept out of play instead (--min-timeout 300 for ours,
// --timeout-factor 1000 for upstream; README "Mutant timeouts").
type Tolerance struct {
	FloatTol      float64
	TimeoutFlakes bool
}

// Places upstream prints.
const (
	crapPlaces = 4
	dryPlaces  = 12
)

// Diff is one value difference of a case.
type Diff struct {
	Kind  string // "missing" (want has it, ours not), "extra" (ours only), "value", "flake" (excused)
	Key   string // the row: crap ns/name, dry pair, mutant site
	Field string // the value that differs ("" for missing/extra)
	Want  string
	Got   string
}

func (d Diff) String() string {
	switch d.Kind {
	case "missing":
		return fmt.Sprintf("missing  %s  want %s", d.Key, d.Want)
	case "extra":
		return fmt.Sprintf("extra    %s  got %s", d.Key, d.Got)
	case "flake":
		return fmt.Sprintf("flake    %s %s: want %s, got %s (timeout, excused by -timeout-flakes)", d.Key, d.Field, d.Want, d.Got)
	}
	return fmt.Sprintf("value    %s %s: want %s, got %s", d.Key, d.Field, d.Want, d.Got)
}

// Failing reports whether any diff counts against the case.
func Failing(diffs []Diff) bool {
	for _, d := range diffs {
		if d.Kind != "flake" {
			return true
		}
	}
	return false
}

// field is one compared value of a row.
type field struct {
	name    string
	text    string   // non-numeric value, compared exactly
	num     *float64 // numeric value; nil with isNum = a nil (no coverage)
	isNum   bool
	places  int
	timeout bool // mutate outcome only: this side's kill was a timeout
}

func (f field) render() string {
	if !f.isNum {
		return f.text
	}
	if f.num == nil {
		return "nil"
	}
	return strconv.FormatFloat(*f.num, 'f', -1, 64)
}

type row struct {
	key    string
	fields []field
}

func (r row) render() string {
	parts := make([]string, len(r.fields))
	for i, f := range r.fields {
		parts[i] = f.name + "=" + f.render()
	}
	return strings.Join(parts, " ")
}

func numField(name string, v *float64, places int) field {
	return field{name: name, num: v, isNum: true, places: places}
}

func intField(name string, v int) field {
	f := float64(v)
	return field{name: name, num: &f, isNum: true}
}

// rows flattens the case's values into keyed rows. A key can repeat (two
// crapper entries with the same namespace and name): such rows are compared
// as a sorted multiset.
func rows(v Values) []row {
	var out []row
	switch v.Tool {
	case "crap":
		for _, c := range v.Crap {
			out = append(out, row{key: c.NS + " " + c.Name, fields: []field{
				intField("cc", c.CC), numField("coverage", c.Coverage, crapPlaces), numField("crap", c.Crap, crapPlaces)}})
		}
	case "dry":
		for _, p := range v.Dry {
			out = append(out, row{key: p.A.String() + " | " + p.B.String(), fields: []field{numField("score", &p.Score, dryPlaces)}})
		}
	case "mutate":
		for _, m := range v.Mutants {
			key := fmt.Sprintf("%s %s %s [%d,%d) %q->%q", m.File, m.NS, m.Form, m.Start, m.End, m.Original, m.Replacement)
			out = append(out, row{key: key, fields: []field{{name: "outcome", text: m.Outcome, timeout: m.Timeout}}})
		}
	}
	return out
}

// Compare judges got (ours) against want (golden or live upstream).
func Compare(want, got Values, tol Tolerance) []Diff {
	wg, gg := group(rows(want)), group(rows(got))
	keys := map[string]bool{}
	for k := range wg {
		keys[k] = true
	}
	for k := range gg {
		keys[k] = true
	}
	var diffs []Diff
	for _, k := range sortedKeys(keys) {
		w, g := wg[k], gg[k]
		n := max(len(w), len(g))
		for i := 0; i < n; i++ {
			label := k
			if n > 1 {
				label = fmt.Sprintf("%s (#%d)", k, i+1)
			}
			switch {
			case i >= len(g):
				diffs = append(diffs, Diff{Kind: "missing", Key: label, Want: w[i].render()})
			case i >= len(w):
				diffs = append(diffs, Diff{Kind: "extra", Key: label, Got: g[i].render()})
			default:
				diffs = append(diffs, compareRow(label, w[i], g[i], tol)...)
			}
		}
	}
	return diffs
}

func group(rs []row) map[string][]row {
	out := map[string][]row{}
	for _, r := range rs {
		out[r.key] = append(out[r.key], r)
	}
	for _, g := range out {
		sort.SliceStable(g, func(i, j int) bool { return g[i].render() < g[j].render() })
	}
	return out
}

func compareRow(key string, w, g row, tol Tolerance) []Diff {
	var diffs []Diff
	for i, wf := range w.fields {
		gf := g.fields[i]
		if sameValue(wf, gf, tol) {
			continue
		}
		d := Diff{Kind: "value", Key: key, Field: wf.name, Want: wf.render(), Got: gf.render()}
		if tol.TimeoutFlakes && isTimeoutFlake(wf, gf) {
			d.Kind = "flake"
		}
		diffs = append(diffs, d)
	}
	return diffs
}

func sameValue(a, b field, tol Tolerance) bool {
	if !a.isNum || !b.isNum {
		return a.isNum == b.isNum && a.text == b.text
	}
	if a.num == nil || b.num == nil {
		return a.num == nil && b.num == nil
	}
	x, y := *a.num, *b.num
	if tol.FloatTol > 0 {
		return math.Abs(x-y) <= tol.FloatTol
	}
	if a.places == 0 {
		return x == y
	}
	return strconv.FormatFloat(x, 'f', a.places, 64) == strconv.FormatFloat(y, 'f', a.places, 64)
}

// isTimeoutFlake: killed by a timeout on one side, survived on the other.
func isTimeoutFlake(w, g field) bool {
	return (w.text == Killed && w.timeout && g.text == Survived) || (g.text == Killed && g.timeout && w.text == Survived)
}
