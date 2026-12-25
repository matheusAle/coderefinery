package assay

import (
	"sort"
	"strconv"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/model"
)

// Span is a line range of one file (1-based, inclusive).
type Span struct{ Start, End int }

// TopName is the name of a span no function of the file holds (module
// level code).
const TopName = "<top>"

// SpanRefs names spans of one file without line numbers, for the finding
// keys of pairs (docs/design-cli.md §4.3: dup and dup-test sides are
// "<file>#<ns>/<name>"). fns are the file's functions as crap reads them
// (crap.FunctionsInFile; for TS/TSX also the React entries); spans should be
// every candidate span of the file the detector considered (dry.Candidates),
// not only the reported ones, so a name does not change when another pair
// appears or goes.
//
// A span that starts on a function's first line is that function (several:
// the one whose end is nearest). Any other span is nested in the innermost
// function that holds it (TopName when none) and named after it with "#k",
// k its 1-based rank by start line among the nested spans of that function.
// Every span gets its own ref: a second span starting on the same function
// line (an arrow on the declaration's line) counts as nested in it.
func SpanRefs(file string, fns []model.Function, spans []Span) map[Span]string {
	out := map[Span]string{}
	nested := map[string][]Span{}
	used := map[string]bool{}
	list := uniqueSpans(spans)
	sort.Slice(list, func(i, j int) bool { return spanLess(list[i], list[j]) })
	for _, s := range list {
		if fn, ok := startsWith(fns, s); ok {
			if ref := findings.Ref(file, fn.Namespace, fn.Name); !used[ref] {
				out[s], used[ref] = ref, true
				continue
			}
		}
		ns, name := "", TopName
		if fn, ok := innermost(fns, s); ok {
			ns, name = fn.Namespace, fn.Name
		}
		ref := findings.Ref(file, ns, name)
		nested[ref] = append(nested[ref], s)
	}
	for ref, list := range nested { // already in span order
		for k, s := range list {
			out[s] = ref + "#" + strconv.Itoa(k+1)
		}
	}
	return out
}

func spanLess(a, b Span) bool {
	if a.Start != b.Start {
		return a.Start < b.Start
	}
	return a.End > b.End // the outer of two spans on one line first
}

func uniqueSpans(spans []Span) []Span {
	seen := map[Span]bool{}
	var out []Span
	for _, s := range spans {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// startsWith is the function whose first line is s's (nearest end first).
func startsWith(fns []model.Function, s Span) (model.Function, bool) {
	var best model.Function
	found := false
	for _, fn := range fns {
		if fn.StartLine != s.Start {
			continue
		}
		if !found || abs(fn.EndLine-s.End) < abs(best.EndLine-s.End) {
			best, found = fn, true
		}
	}
	return best, found
}

// innermost is the smallest function holding s.
func innermost(fns []model.Function, s Span) (model.Function, bool) {
	var best model.Function
	found := false
	for _, fn := range fns {
		if fn.StartLine > s.Start || fn.EndLine < s.End {
			continue
		}
		if !found || fn.EndLine-fn.StartLine < best.EndLine-best.StartLine {
			best, found = fn, true
		}
	}
	return best, found
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
