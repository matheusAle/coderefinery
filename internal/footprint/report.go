package footprint

import (
	"fmt"
	"sort"
	"strings"

	"github.com/matheusAle/coderefinery/internal/edn"
)

// Keep narrows the findings to the given tests (`tests --changed`): a
// finding stays when one of its tests is kept.
func (r *Report) Keep(keep func(id string) bool) {
	var retested []Retested
	for _, f := range r.Retested {
		if keep(f.Test) {
			retested = append(retested, f)
		}
	}
	var only []OnlyGuard
	for _, f := range r.OnlyGuard {
		if keep(f.Test) {
			only = append(only, f)
		}
	}
	var same []SamePath
	for _, f := range r.SamePath {
		if keep(f.A) || keep(f.B) {
			same = append(same, f)
		}
	}
	var asserts []SameAssertion
	for _, f := range r.SameAssertion {
		for _, s := range f.Sites {
			if keep(s.Test) {
				asserts = append(asserts, f)
				break
			}
		}
	}
	r.Retested, r.OnlyGuard, r.SamePath, r.SameAssertion = retested, only, same, asserts
}

// shortName is a test id's leaf (after the last "::").
func shortName(id string) string {
	if i := strings.LastIndex(id, "::"); i >= 0 {
		return id[i+2:]
	}
	return id
}

// someOf prints up to two items, then +N.
func someOf(items []string, short bool) string {
	shown := items
	if len(shown) > 2 {
		shown = shown[:2]
	}
	names := make([]string, len(shown))
	for i, s := range shown {
		names[i] = s
		if short {
			names[i] = shortName(s)
		}
	}
	text := strings.Join(names, ", ")
	if len(items) > 2 {
		text += fmt.Sprintf(" +%d", len(items)-2)
	}
	return text
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func percent(x float64) string { return fmt.Sprintf("%.0f%%", x*100) }

func granularityText(g map[string]string) string {
	var langs []string
	for l := range g {
		langs = append(langs, l)
	}
	sort.Strings(langs)
	parts := make([]string, len(langs))
	for i, l := range langs {
		parts[i] = l + " " + g[l]
	}
	return strings.Join(parts, ", ")
}

// Section is the text the `tests` report adds when footprints exist.
func (r *Report) Section() string {
	var b strings.Builder
	fmt.Fprintf(&b, "\nTest footprints (%s): %d %s, %d %s\n", r.GranularityText(), r.Tests, plural(r.Tests, "test", "tests"),
		r.Findings(), plural(r.Findings(), "finding", "findings"))
	if len(r.Retested) > 0 {
		b.WriteString("\nRe-tested dependencies: assert the test's own behaviour, or stub the dependency\n")
		for _, f := range r.Retested {
			b.WriteString(f.Line() + "\n")
		}
	}
	if len(r.OnlyGuard) > 0 {
		b.WriteString("\nOnly guard of a dependency: move the check down into the dependency's unit tests\n")
		for _, f := range r.OnlyGuard {
			b.WriteString(f.Line() + "\n")
		}
	}
	if len(r.SamePath) > 0 {
		b.WriteString("\nSame path, same checks: merge or parametrize\n")
		for _, f := range r.SamePath {
			b.WriteString(f.Line() + "\n")
		}
	}
	if len(r.SameAssertion) > 0 {
		b.WriteString("\nSame assertion in tests sharing a target: parametrize, or keep one\n")
		for _, f := range r.SameAssertion {
			b.WriteString(f.Line() + "\n")
		}
	}
	return b.String()
}

// GranularityText is "python branch, go block": each language's granularity.
func (r *Report) GranularityText() string { return granularityText(r.Granularity) }

// Line is the finding's report line.
func (f Retested) Line() string {
	return fmt.Sprintf("%s re-tests %s · %d %s there, all also made by its own tests (%s; %s covered, %d/%d mutants killed)",
		f.Test, f.Function, f.Kills, plural(f.Kills, "kill", "kills"), someOf(f.Own, true), percent(f.OwnCoverage), f.OwnKilled, f.Mutants)
}

// Line is the finding's report line.
func (f OnlyGuard) Line() string {
	own := "no test targets it"
	if len(f.Own) > 0 {
		own = "its own tests: " + someOf(f.Own, true)
	}
	labels := f.Labels
	if len(labels) > 3 {
		labels = append(append([]string(nil), labels[:3]...), fmt.Sprintf("+%d", len(f.Labels)-3))
	}
	return fmt.Sprintf("%s is the only guard of %s for %d %s: %s · %s", f.Test, f.Function, len(f.Mutants),
		plural(len(f.Mutants), "mutant", "mutants"), strings.Join(labels, ", "), own)
}

// Line is the finding's report line.
func (f SamePath) Line() string {
	return fmt.Sprintf("%s ~ %s · footprint %.2f · same %d %s · target %s", f.A, f.B, f.Jaccard, f.Kills,
		plural(f.Kills, "kill", "kills"), someOf(f.Targets, false))
}

// Line is the finding's report line.
func (f SameAssertion) Line() string {
	sites := make([]string, len(f.Sites))
	for i, s := range f.Sites {
		sites[i] = fmt.Sprintf("%s:%d %s", s.File, s.Line, shortName(s.Test))
	}
	return fmt.Sprintf("%s · %s · target %s", f.Text, strings.Join(sites, ", "), someOf(f.Targets, false))
}

func ednStrings(list []string) string {
	parts := make([]string, len(list))
	for i, s := range list {
		parts[i] = edn.String(s)
	}
	return "[" + strings.Join(parts, " ") + "]"
}

// EDN is the :footprints value of .metrics/tests.edn.
func (r *Report) EDN() string {
	var b strings.Builder
	var langs []string
	for l := range r.Granularity {
		langs = append(langs, l)
	}
	sort.Strings(langs)
	gran := make([]string, len(langs))
	for i, l := range langs {
		gran[i] = edn.String(l) + " " + edn.String(r.Granularity[l])
	}
	fmt.Fprintf(&b, "{:granularity {%s} :tests %d :thresholds {:own-coverage %s :own-score %s :same-path %s} :retested [",
		strings.Join(gran, " "), r.Tests, edn.Number4(r.Thresholds.OwnCoverage), edn.Number4(r.Thresholds.OwnScore), edn.Number4(r.Thresholds.SamePath))
	for _, f := range r.Retested {
		fmt.Fprintf(&b, "\n  {:test %s :function %s :file %s :kills %d :own %s :own-coverage %s :own-killed %d :mutants %d}",
			edn.String(f.Test), edn.String(f.Function), edn.String(f.File), f.Kills, ednStrings(f.Own), edn.Number4(f.OwnCoverage), f.OwnKilled, f.Mutants)
	}
	b.WriteString("\n] :only-guard [")
	for _, f := range r.OnlyGuard {
		fmt.Fprintf(&b, "\n  {:test %s :function %s :file %s :mutants %s :own %s}",
			edn.String(f.Test), edn.String(f.Function), edn.String(f.File), ednStrings(f.Mutants), ednStrings(f.Own))
	}
	b.WriteString("\n] :same-path [")
	for _, f := range r.SamePath {
		fmt.Fprintf(&b, "\n  {:tests %s :targets %s :jaccard %s :kills %d}",
			ednStrings([]string{f.A, f.B}), ednStrings(f.Targets), edn.Number4(f.Jaccard), f.Kills)
	}
	b.WriteString("\n] :same-assertion [")
	for _, f := range r.SameAssertion {
		sites := make([]string, len(f.Sites))
		for i, s := range f.Sites {
			sites[i] = fmt.Sprintf("{:test %s :file %s :line %d}", edn.String(s.Test), edn.String(s.File), s.Line)
		}
		fmt.Fprintf(&b, "\n  {:text %s :fingerprint %s :targets %s :sites [%s]}",
			edn.String(f.Text), edn.String(f.Fingerprint), ednStrings(f.Targets), strings.Join(sites, " "))
	}
	b.WriteString("\n]}")
	return b.String()
}
