package history

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/stats"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// column is one total the table prints.
type column struct{ title, key string }

// columns is the table's totals, in print order (§2.6: functions ≥ CRAP,
// duplicates, mutation score, survivors, test offenders, suite seconds).
// A column no row has a value for is left out.
var columns = []column{
	{"CRAP≥", store.TotalCrapOver}, {"Dups", store.TotalDupPairs}, {"JSX", store.TotalJSXPairs},
	{"React", store.TotalReactViolations}, {"Mutation score%", store.TotalMutationScore}, {"Kill rate%", store.TotalKillRate}, {"Survived", store.TotalSurvived},
	{"Lost guards", TotalLostGuards},
	{"Zero-kill", store.TotalZeroKill}, {"Shadowed", store.TotalShadowed}, {"Dup tests", TotalDupTestPairs},
	{"Tests", store.TotalTests}, {"Suite s", store.TotalSuiteSeconds}, {"Regressions", store.TotalRegressions},
}

func num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func short(commit string) string {
	if commit == "" {
		return "–"
	}
	return report.ShortHash(commit)
}

// when is an RFC 3339 time to the minute: "2026-11-08 12:00".
func when(at string) string {
	s := strings.Replace(at, "T", " ", 1)
	if len(s) > 16 {
		s = s[:16]
	}
	return s
}

// WriteTable prints rows (newest first) as one table and, under it (two
// rows or more), the trend of every column from the oldest row shown to
// the newest.
func WriteTable(w io.Writer, rows []Row) {
	if len(rows) == 0 {
		fmt.Fprintln(w, "history: no runs recorded yet (measure --record adds a line)")
		return
	}
	var shown []column
	for _, c := range columns {
		if anyHas(rows, c.key) {
			shown = append(shown, c)
		}
	}
	titles := []string{"When", "Commit", "Branch"}
	for _, c := range shown {
		titles = append(titles, c.title)
	}
	tb := report.NewTable(append(titles, "Layers")...)
	for i := 3; i < 3+len(shown); i++ {
		tb.Columns[i].Right = true
	}
	for _, r := range rows {
		cells := []string{when(r.At), short(r.Commit), r.Branch}
		for _, c := range shown {
			cells = append(cells, cell(r, c.key))
		}
		tb.Add(append(cells, strings.Join(r.Layers, ","))...)
	}
	fmt.Fprintf(w, "history: %d %s, newest first\n\n", len(rows), plural(len(rows), "snapshot", "snapshots"))
	tb.Write(w)
	if len(rows) < 2 {
		return
	}
	if trend := trendLine(rows, shown); trend != "" {
		fmt.Fprintf(w, "\ntrend %s → %s: %s\n", short(rows[len(rows)-1].Commit), short(rows[0].Commit), trend)
	}
}

func anyHas(rows []Row, key string) bool {
	for _, r := range rows {
		if _, ok := r.Totals[key]; ok {
			return true
		}
	}
	return false
}

func cell(r Row, key string) string {
	if v, ok := r.Totals[key]; ok {
		return num(v)
	}
	return "–"
}

// trendLine is "CRAP≥ 290 → 288 (-2) · ..." for the columns the oldest and
// the newest row that carry them differ in, oldest → newest.
func trendLine(rows []Row, shown []column) string {
	var parts []string
	for _, c := range shown {
		from, to, ok := ends(rows, c.key)
		if !ok || from == to {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s %s → %s (%s)", c.title, num(from), num(to), delta(to-from)))
	}
	if len(parts) == 0 {
		return "unchanged"
	}
	return strings.Join(parts, " · ")
}

// ends is key's value in the oldest and the newest row carrying it.
func ends(rows []Row, key string) (from, to float64, ok bool) {
	n := 0
	for _, r := range rows { // newest first
		if v, has := r.Totals[key]; has {
			if n == 0 {
				to = v
			}
			from = v
			n++
		}
	}
	return from, to, n > 1
}

// delta is a signed change, rounded to 4 places so float noise
// (100 - 85.7) prints as +14.3.
func delta(d float64) string {
	d = math.Round(d*1e4) / 1e4
	if d > 0 {
		return "+" + num(d)
	}
	return num(d)
}

// WriteSeries prints one total per row (newest first) with its change
// from the next older row that has it. It errors when no row has it.
// The name "score" of lines written before schema 3 is the mutation score
// (the kill rate when only that is there: a --suite view).
func WriteSeries(w io.Writer, rows []Row, key string) error {
	if key == store.LegacyScore {
		key = store.TotalMutationScore
		if !anyHas(rows, key) && anyHas(rows, store.TotalKillRate) {
			key = store.TotalKillRate
		}
	}
	var have []Row
	for _, r := range rows {
		if _, ok := r.Totals[key]; ok {
			have = append(have, r)
		}
	}
	if len(have) == 0 {
		if why, known := notRecorded(key); known {
			fmt.Fprintf(w, "history: %s is not recorded in the %d %s shown: %s\n", key, len(rows), plural(len(rows), "snapshot", "snapshots"), why)
			return nil
		}
		return fmt.Errorf("--metric %s: no history line has it (recorded: %s)", key, strings.Join(Metrics(rows), ", "))
	}
	tb := report.NewTable("When", "Commit", key, "Change")
	tb.Columns[2].Right, tb.Columns[3].Right = true, true
	for i, r := range have {
		change := ""
		if i+1 < len(have) {
			change = delta(r.Totals[key] - have[i+1].Totals[key])
		}
		tb.Add(when(r.At), short(r.Commit), num(r.Totals[key]), change)
	}
	fmt.Fprintf(w, "history: %s over %d %s, newest first\n\n", key, len(have), plural(len(have), "snapshot", "snapshots"))
	tb.Write(w)
	return nil
}

// notRecorded is why a metric a line can record is absent from every row
// shown; known is false for a name no line ever records.
func notRecorded(key string) (why string, known bool) {
	if key == LegacySeconds {
		key = stats.Seconds
	}
	if d, ok := stats.DefOf(key); ok {
		switch d.Layer {
		case string(store.Mutants):
			return "the mutants layer measures it; record a call with --mutants", true
		case string(store.Coverage):
			if key == stats.ArmCoverage {
				return "the coverage layer measures it where the tool reports branch arms; record a call without --no-coverage", true
			}
			return "the coverage layer measures it; record a call without --no-coverage", true
		case string(store.Results):
			return "no recorded call stored test results", true
		}
	}
	for k, total := range totalKeys {
		if total == key {
			key = string(k.Layer())
		}
	}
	if d, ok := stats.DefOf(key); ok {
		key = d.Layer
	}
	switch findings.Layer(key) {
	case findings.Assay:
		return "assay judges it; run coderefinery assay before measure --record", true
	case findings.Refine:
		return "refine judges it; run coderefinery refine before measure --record", true
	}
	return "", false
}

// Metrics is every totals key the rows carry, sorted.
func Metrics(rows []Row) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range rows {
		for k := range r.Totals {
			if !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	sort.Strings(out)
	return out
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
