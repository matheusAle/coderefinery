package refine

// What a survivor row hands the agent next, with no model: the tests whose
// footprint runs the site's line (they ran the change and missed it) and
// what a killing test must observe, per mutation operator.

import (
	"fmt"
	"sort"
	"strings"
)

// shownCovering is how many covering tests a survivor's text row names.
const shownCovering = 3

// noFootprints is the covering line of a survivor in a file no stored
// per-test footprint names.
const noFootprints = "no per-test footprints: run with --per-test"

// opHints is what a killing test must observe, per internal/mutate
// operator category (sites.go, clojure.go). unary, logical `??` and the
// React operators (by label) are hint's own.
var opHints = map[string]string{
	"comparison":  "assert at the boundary: an input equal to the compared value",
	"equality":    "assert both the equal and the unequal case",
	"logical":     "assert a case where exactly one side is true",
	"arithmetic":  "assert the computed value, not only that it ran",
	"boolean":     "assert the value this constant produces",
	"constant":    "assert the value this constant produces",
	"optional":    "assert with a null or undefined receiver",
	"conditional": "assert both branches: a case where the test holds and one where it does not",
	"coercion":    "assert with a fractional value",
	"seq":         "assert the exact elements returned, with two or more of them",
	"numeric":     "assert with two different values",
	"predicate":   "assert both an input it matches and one it does not",
}

// reactHints is the hint of a React operator, by its label's prefix
// (internal/mutate react_sites.go). The rest of the label fills the %s;
// "drop prop" and "drop dep" labels end in " from <where>", the second %s.
var reactHints = []struct{ prefix, hint string }{
	{"drop render ", "assert %s renders when its condition holds"},
	{"always render ", "assert %s is absent when its condition is false"},
	{"swap ternary ", "assert what renders on each side of the condition (%s)"},
	{"drop prop ", "assert what prop %s does to %s"},
	{"noop ", "fire %s and assert its effect"},
	{"drop dep ", "change %s and assert %s runs again"},
}

// hint is what a test that kills mu must observe.
func hint(mu mutant) string {
	switch {
	case mu.Op == "react":
		for _, h := range reactHints {
			rest, ok := strings.CutPrefix(mu.Label, h.prefix)
			if !ok {
				continue
			}
			if strings.Count(h.hint, "%s") == 2 {
				name, where, _ := strings.Cut(rest, " from ")
				return fmt.Sprintf(h.hint, name, where)
			}
			return fmt.Sprintf(h.hint, rest)
		}
	case mu.Op == "unary" && mu.Original == "-":
		return "assert with a negative input"
	case mu.Op == "unary":
		return "assert the false branch"
	case mu.Op == "logical" && mu.Original == "??":
		return "assert with a falsy left side that is not null (0, \"\" or false)"
	case opHints[mu.Op] != "":
		return opHints[mu.Op]
	}
	return "assert the value this change alters"
}

// covering is, per file and line, the tests whose footprint runs it,
// smallest footprint first (the most focused test), then by id; a file
// with footprints but none on a line maps it to an empty list.
type covering map[string]map[int][]string

// coveringTests indexes the snapshot's per-test footprints.
func (j *judge) coveringTests() covering {
	out := covering{}
	if j.d == nil {
		return out
	}
	size := map[string]int{}
	for _, doc := range j.d.docs {
		for path := range doc.Files {
			if out[path] == nil {
				out[path] = map[int][]string{}
			}
		}
		for id, t := range doc.Tests {
			for path, c := range t.Covered {
				size[id] += len(c.Lines)
				if out[path] == nil {
					out[path] = map[int][]string{}
				}
				for _, l := range c.Lines {
					out[path][l] = append(out[path][l], id)
				}
			}
		}
	}
	for _, lines := range out {
		for l, ids := range lines {
			sort.Slice(ids, func(a, b int) bool {
				if size[ids[a]] != size[ids[b]] {
					return size[ids[a]] < size[ids[b]]
				}
				return ids[a] < ids[b]
			})
			lines[l] = dedupe(ids)
		}
	}
	return out
}

// of is the tests that run path's line; ok is false when no footprint
// names path.
func (c covering) of(path string, line int) (ids []string, ok bool) {
	lines, ok := c[path]
	if !ok {
		return nil, false
	}
	return append([]string{}, lines[line]...), true
}

// coveringText is a survivor's covering line: up to shownCovering tests,
// then "+N more".
func coveringText(ids []string, ok bool, line int) string {
	switch {
	case !ok:
		return noFootprints
	case len(ids) == 0:
		return fmt.Sprintf("covered by: no per-test footprint runs line %d", line)
	}
	text := "covered by: " + strings.Join(ids[:min(shownCovering, len(ids))], ", ")
	if len(ids) > shownCovering {
		text += fmt.Sprintf(" +%d more", len(ids)-shownCovering)
	}
	return text
}

// dedupe drops adjacent repeats of a sorted list (one test in two docs).
func dedupe(ids []string) []string {
	out := ids[:0]
	for i, id := range ids {
		if i == 0 || id != ids[i-1] {
			out = append(out, id)
		}
	}
	return out
}
