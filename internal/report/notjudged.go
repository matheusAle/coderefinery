package report

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/matheusAle/coderefinery/internal/findings"
	"github.com/matheusAle/coderefinery/internal/store"
)

// NotJudged is a section a command could not judge (§2.5): the measure
// layers it needed and did not find (or found stale), and the one-line
// reason printed in text and stored in the not_judged table. A section
// that is not judged never counts as clean in a gate, and gates.require
// turns it into ExitNotJudged.
type NotJudged struct {
	Layer   findings.Layer `json:"layer"`   // assay or refine
	Section string         `json:"section"` // crap, dry, jsx, react, gaps, kills, footprints, dups, levels
	Missing []store.Layer  `json:"missing"` // results, coverage, footprints, mutants, renders; never empty
	Stale   bool           `json:"stale"`   // the layers exist but no longer match the files (§2.5)
	Reason  string         `json:"reason"`  // "missing mutants: run coderefinery measure --mutants"
}

// measureLevels orders the store layers from the shallowest measure level
// to the deepest; the deepest missing one picks the command to suggest.
var measureLevels = []store.Layer{store.Results, store.Coverage, store.Renders, store.Footprints, store.Mutants}

// measureCommand is what supplies each layer.
var measureCommand = map[store.Layer]string{
	store.Results:    "coderefinery measure",
	store.Coverage:   "coderefinery measure",
	store.Footprints: "coderefinery measure --per-test",
	store.Mutants:    "coderefinery measure --mutants",
	store.Renders:    "coderefinery measure --renders",
}

// measureFor is one measure command that supplies every layer of ls:
// footprints+mutants is "coderefinery measure --per-test --mutants".
func measureFor(ls []store.Layer) string {
	cmd := "coderefinery measure"
	for _, l := range ls {
		if flag := strings.TrimPrefix(measureCommand[l], "coderefinery measure"); flag != "" && !strings.Contains(cmd, flag) {
			cmd += flag
		}
	}
	return cmd
}

// Missing is a section not judged because the snapshot has none of the
// given layers (with no store at all, pass results and coverage). The
// reason names the layers and the measure command that adds the deepest:
// "missing coverage+mutants: run coderefinery measure --mutants".
func Missing(layer findings.Layer, section string, missing ...store.Layer) NotJudged {
	return newNotJudged(layer, section, false, "", missing)
}

// MissingWhy is Missing when measure stored why some layers could not be
// measured (its error runs' notes, keyed by layer): the reason names each
// such layer's why, then the measure command for the layers without one,
// "missing footprints+mutants: java .: per-test footprints need javac …;
// run coderefinery measure --mutants". With no why it is Missing.
func MissingWhy(layer findings.Layer, section string, why map[store.Layer]string, missing ...store.Layer) NotJudged {
	nj := newNotJudged(layer, section, false, "", missing)
	var parts []string
	var rest []store.Layer
	names := make([]string, len(nj.Missing))
	for i, l := range nj.Missing {
		names[i] = string(l)
		if w := why[l]; w != "" {
			if !slices.Contains(parts, w) {
				parts = append(parts, w)
			}
		} else {
			rest = append(rest, l)
		}
	}
	if len(parts) == 0 {
		return nj
	}
	if len(rest) > 0 {
		parts = append(parts, "run "+measureFor(rest))
	}
	nj.Reason = "missing " + strings.Join(names, "+") + ": " + strings.Join(parts, "; ")
	return nj
}

// Stale is a section not judged because the given layers no longer match
// the files (a blob changed since measure); detail says how
// ("3 files changed since measure"): "stale coverage (3 files changed
// since measure): run coderefinery measure".
func Stale(layer findings.Layer, section, detail string, stale ...store.Layer) NotJudged {
	return newNotJudged(layer, section, true, detail, stale)
}

func newNotJudged(layer findings.Layer, section string, stale bool, detail string, layers []store.Layer) NotJudged {
	ls := sortLayers(layers)
	word := "missing "
	if stale {
		word = "stale "
	}
	names := make([]string, len(ls))
	for i, l := range ls {
		names[i] = string(l)
	}
	reason := word + strings.Join(names, "+")
	if detail != "" {
		reason += " (" + detail + ")"
	}
	if len(ls) > 0 {
		reason += ": run " + measureFor(ls)
	}
	return NotJudged{Layer: layer, Section: section, Missing: ls, Stale: stale, Reason: reason}
}

// sortLayers dedupes layers and orders them shallowest first (unknown
// names last, by name).
func sortLayers(layers []store.Layer) []store.Layer {
	out := []store.Layer{}
	for _, l := range layers {
		if !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	rank := func(l store.Layer) int {
		if i := slices.Index(measureLevels, l); i >= 0 {
			return i
		}
		return len(measureLevels)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if rank(out[i]) != rank(out[j]) {
			return rank(out[i]) < rank(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

// ToStore is the stored row (the reason carries the layers).
func (nj NotJudged) ToStore() store.NotJudged {
	return store.NotJudged{Layer: nj.Layer, Section: nj.Section, Reason: nj.Reason}
}

// ToStore converts a command's not-judged sections for tx.WriteFindings.
func ToStore(njs []NotJudged) []store.NotJudged {
	out := make([]store.NotJudged, len(njs))
	for i, nj := range njs {
		out[i] = nj.ToStore()
	}
	return out
}

// FromStore reads a stored row back: Missing and Stale are parsed from a
// reason Missing or Stale wrote. A reason in any other form keeps
// Missing empty (it then never matches gates.require).
func FromStore(row store.NotJudged) NotJudged {
	nj := NotJudged{Layer: row.Layer, Section: row.Section, Reason: row.Reason, Missing: []store.Layer{}}
	rest, stale := strings.CutPrefix(row.Reason, "stale ")
	if !stale {
		var ok bool
		if rest, ok = strings.CutPrefix(row.Reason, "missing "); !ok {
			return nj
		}
	}
	end := strings.IndexAny(rest, " :")
	if end < 0 {
		end = len(rest)
	}
	for _, name := range strings.Split(rest[:end], "+") {
		if name != "" {
			nj.Missing = append(nj.Missing, store.Layer(name))
		}
	}
	nj.Stale = stale
	return nj
}

// FromStoreAll converts stored rows (store.Store.NotJudged).
func FromStoreAll(rows []store.NotJudged) []NotJudged {
	out := make([]NotJudged, len(rows))
	for i, r := range rows {
		out[i] = FromStore(r)
	}
	return out
}

// Required is the not-judged sections that miss a layer require lists
// (config gates.require): the ones that make ExitNotJudged.
func Required(njs []NotJudged, require []string) []NotJudged {
	var out []NotJudged
	for _, nj := range njs {
		for _, l := range nj.Missing {
			if slices.Contains(require, string(l)) {
				out = append(out, nj)
				break
			}
		}
	}
	return out
}

// SortNotJudged orders sections by layer, then section.
func SortNotJudged(njs []NotJudged) {
	sort.SliceStable(njs, func(i, j int) bool {
		if njs[i].Layer != njs[j].Layer {
			return njs[i].Layer < njs[j].Layer
		}
		return njs[i].Section < njs[j].Section
	})
}

// String is the text line: "refine kills: missing mutants: run coderefinery measure --mutants".
func (nj NotJudged) String() string { return fmt.Sprintf("%s %s: %s", nj.Layer, nj.Section, nj.Reason) }
