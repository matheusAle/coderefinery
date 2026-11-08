package footprint

import (
	"fmt"
	"sort"
	"strings"
)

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
