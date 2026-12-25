package stats

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/report"
)

// Report is one `coderefinery stats` answer: sections.stats of its --json
// document (docs/design-cli.md §2.6).
type Report struct {
	By string `json:"by"`
	// Numbers says how rows are counted: "union" (coverage and mutants over
	// every suite of the scope, a line covered or a site killed when any
	// suite did; e2e coverage apart) or "suite" (each suite's own runs).
	Numbers  string    `json:"numbers"`
	Suites   []string  `json:"suites"`     // "project suite" whose coverage the union holds
	E2E      []string  `json:"e2e_suites"` // e2e suites, their coverage apart
	Project  string    `json:"project,omitempty"`
	Suite    string    `json:"suite,omitempty"`
	Paths    []string  `json:"paths"`
	Changed  bool      `json:"changed"`
	Baseline *Baseline `json:"baseline"` // null without --base
	Summary  Row       `json:"summary"`  // the repository's numbers (union)
	Metrics  []Def     `json:"metrics"`  // the granularity's metrics, in column order
	Rows     []Row     `json:"rows"`
	Shown    int       `json:"shown"` // rows printed (--top), len(rows) when all
	Notes    []string  `json:"notes"`
}

// Baseline is what --base compared with: the gate's choice of snapshot.
type Baseline struct {
	Ref       string `json:"ref"`
	MergeBase string `json:"merge_base"`
	Commit    string `json:"commit,omitempty"`   // the baseline snapshot's ("" when none)
	Snapshot  int64  `json:"snapshot,omitempty"` // 0: the store has no baseline snapshot
	Text      string `json:"text"`               // the line text prints ("baseline: store (origin/main 1a2b3c4d5e)")
}

const dash = "–"

var superscripts = []rune("⁰¹²³⁴⁵⁶⁷⁸⁹")

func sup(n int) string {
	var b strings.Builder
	for _, c := range strconv.Itoa(n) {
		b.WriteRune(superscripts[c-'0'])
	}
	return b.String()
}

// Value is a metric's value as text: a percentage and CRAP to one place,
// seconds to two, counts whole.
func Value(key string, v float64) string {
	switch key {
	case Seconds:
		return strconv.FormatFloat(v, 'f', 2, 64)
	case CrapMax:
		return strconv.FormatFloat(v, 'f', 1, 64)
	}
	if d, _ := DefOf(key); d.Unit == "%" {
		return strconv.FormatFloat(v, 'f', 1, 64)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// Delta is a signed change: ▲ up, ▼ down, = none.
func Delta(key string, d float64) string {
	switch {
	case d > 0:
		return "▲" + Value(key, d)
	case d < 0:
		return "▼" + Value(key, -d)
	}
	return "="
}

// Age is a duration as one unit: 42s, 5m, 3h, 2d.
func Age(seconds int64) string {
	d := time.Duration(seconds) * time.Second
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", seconds)
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// footnotes numbers each distinct reason once, in the order cells ask.
type footnotes struct{ list []string }

func (f *footnotes) mark(why string) string {
	i := slices.Index(f.list, why)
	if i < 0 {
		f.list = append(f.list, why)
		i = len(f.list) - 1
	}
	return dash + sup(i+1)
}

// cell is a metric of a row: its value, or – and the footnote of why.
func (f *footnotes) cell(r Row, key string) string {
	if v, ok := r.Metrics[key]; ok {
		return Value(key, v)
	}
	if r.BaseOnly {
		return ""
	}
	if why := r.NotJudged[key]; why != "" {
		return f.mark(why)
	}
	return dash
}

// columns is the metrics the rows print: those of the granularity some
// row has or lacks for a reason; the sentinel kills and failed tests only
// when some row has one, e2e coverage only when some row has it.
func columns(rep *Report, rows []Row) []Def {
	var out []Def
	for _, d := range rep.Metrics {
		some, why := false, false
		for _, r := range rows {
			v, ok := r.Metrics[d.Key]
			b := r.Base[d.Key]
			some = some || ok && v != 0 || b != 0
			why = why || ok || r.NotJudged[d.Key] != ""
		}
		switch d.Key {
		case Timeout, Memory, Build, Failed, E2ECoverage, LostGuards:
			if !some {
				continue
			}
		}
		if why || some {
			out = append(out, d)
		}
	}
	return out
}

// WriteText prints the report: the one-line summary, what the numbers are
// and the baseline, the table (one metric per line for a single row), and
// the footnotes of every –.
func WriteText(w io.Writer, rep *Report, snapshot string) {
	notes := &footnotes{}
	fmt.Fprintln(w, summaryLine(rep, snapshot))
	numbers := "union over suites: coverage and mutants of " + plural(len(rep.Suites), "suite", "suites") + " (" + strings.Join(rep.Suites, ", ") + ")"
	if rep.Numbers == "suite" {
		numbers = "each suite's own runs"
	}
	if len(rep.E2E) > 0 && rep.Numbers != "suite" {
		numbers += "; e2e coverage apart (" + strings.Join(rep.E2E, ", ") + ")"
	}
	fmt.Fprintln(w, "numbers: "+numbers)
	if rep.Baseline != nil {
		fmt.Fprintln(w, rep.Baseline.Text)
	}
	var scope []string
	if rep.Project != "" {
		scope = append(scope, "project "+rep.Project)
	}
	if rep.Suite != "" {
		scope = append(scope, "suite "+rep.Suite)
	}
	if len(rep.Paths) > 0 {
		scope = append(scope, "paths "+strings.Join(rep.Paths, " "))
	}
	if rep.Changed {
		scope = append(scope, "only what the change touched")
	}
	if len(scope) > 0 {
		fmt.Fprintln(w, "scope: "+strings.Join(scope, " · "))
	}
	fmt.Fprintln(w)
	rows := rep.Rows[:rep.Shown]
	switch {
	case len(rep.Rows) == 0:
		fmt.Fprintln(w, "no rows")
	case len(rep.Rows) == 1:
		vertical(w, rep, rows[0], notes)
	default:
		wide(w, rep, rows, notes)
	}
	if more := len(rep.Rows) - rep.Shown; more > 0 {
		fmt.Fprintf(w, "… %d more (--top 0 prints all)\n", more)
	}
	if len(notes.list) > 0 {
		fmt.Fprintln(w)
		for i, n := range notes.list {
			fmt.Fprintf(w, "%s %s\n", dash+sup(i+1), n)
		}
	}
	for _, n := range rep.Notes {
		fmt.Fprintln(w, "note: "+n)
	}
}

// summaryLine is "stats: 2 projects · snapshot 1a2b3c4d5e (3h) · coverage
// 81.2% ▲1.3 · CRAP≥ 2 · ...": the repository's headline numbers.
func summaryLine(rep *Report, snapshot string) string {
	unit := map[string][2]string{ByRepo: {"repository", "repository"}, ByProject: {"project", "projects"}, BySuite: {"suite", "suites"},
		ByFile: {"file", "files"}, ByFunction: {"function", "functions"}}[rep.By]
	n := len(rep.Rows)
	parts := []string{fmt.Sprintf("stats: %d %s", n, pick(n, unit[0], unit[1])), "snapshot " + snapshot}
	for _, h := range []struct{ key, label string }{{Coverage, "coverage"}, {ArmCoverage, "arms"}, {CrapOver, "CRAP≥"}, {DupPairs, "dups"},
		{MutationScore, "mutation score"}, {KillRate, "kill rate"}, {Survived, "survived"}, {Tests, "tests"}} {
		v, ok := rep.Summary.Metrics[h.key]
		if !ok {
			continue
		}
		s := h.label + " " + Value(h.key, v)
		if d, _ := DefOf(h.key); d.Unit == "%" {
			s += "%"
		}
		if d, ok := rep.Summary.Delta[h.key]; ok {
			s += " " + Delta(h.key, d)
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " · ")
}

func pick(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func plural(n int, one, many string) string { return strconv.Itoa(n) + " " + pick(n, one, many) }

// label is a row's name as the first cell(s) print it.
func label(r Row, by string) []string {
	gone := ""
	if r.BaseOnly {
		gone = " (gone)"
	}
	switch by {
	case ByProject:
		return []string{r.Project + gone}
	case BySuite:
		return []string{r.Project, r.Suite + gone}
	case ByFile:
		return []string{r.File + gone}
	case ByFunction:
		name := r.Function
		if r.Namespace != "" {
			name = r.Namespace + "." + name
		}
		return []string{name + gone, report.Loc(r.File, r.Line)}
	}
	return []string{"repository"}
}

func titles(by string) []string {
	return map[string][]string{ByRepo: {"Scope"}, ByProject: {"Project"}, BySuite: {"Project", "Suite"}, ByFile: {"File"},
		ByFunction: {"Function", "Where"}}[by]
}

func measuredCell(m *Measured) string {
	if m == nil {
		return dash
	}
	return report.ShortHash(m.Commit) + " " + Age(m.AgeS)
}

// wide prints one row per scope, one column per metric (and its base and
// Δ with --base).
func wide(w io.Writer, rep *Report, rows []Row, notes *footnotes) {
	cols := columns(rep, rows)
	head := titles(rep.By)
	fixed := len(head)
	paired := map[string]bool{} // metrics some row has on either side: their base and Δ columns
	for _, d := range cols {
		head = append(head, title(d, rep.By))
		for _, r := range rows {
			_, a := r.Metrics[d.Key]
			_, b := r.Base[d.Key]
			paired[d.Key] = paired[d.Key] || rep.Baseline != nil && (a || b)
		}
		if paired[d.Key] {
			head = append(head, "base", "Δ")
		}
	}
	measured := rep.By == ByRepo || rep.By == ByProject || rep.By == BySuite
	if measured {
		head = append(head, "Measured")
	}
	tb := report.NewTable(head...)
	for i := fixed; i < len(head); i++ {
		tb.Columns[i].Right = true
	}
	if measured {
		tb.Columns[len(head)-1].Right = false
	}
	for _, r := range rows {
		cells := label(r, rep.By)
		for _, d := range cols {
			cells = append(cells, notes.cell(r, d.Key))
			if paired[d.Key] {
				b, ok := r.Base[d.Key]
				cells = append(cells, pickCell(ok, Value(d.Key, b)))
				dv, ok := r.Delta[d.Key]
				cells = append(cells, pickCell(ok, Delta(d.Key, dv)))
			}
		}
		if measured {
			cells = append(cells, measuredCell(r.Measured))
		}
		tb.Add(cells...)
	}
	tb.Write(w)
}

// title is a metric's column title: a function's CRAP max is its CRAP.
func title(d Def, by string) string {
	if by == ByFunction && d.Key == CrapMax {
		return "CRAP"
	}
	return d.Title
}

func pickCell(ok bool, s string) string {
	if ok {
		return s
	}
	return dash
}

// vertical prints a single row as one metric per line.
func vertical(w io.Writer, rep *Report, r Row, notes *footnotes) {
	fmt.Fprintln(w, strings.Join(label(r, rep.By), " "))
	head := []string{"Metric", "Value"}
	if rep.Baseline != nil {
		head = append(head, "Base", "Δ")
	}
	tb := report.NewTable(head...)
	for i := 1; i < len(head); i++ {
		tb.Columns[i].Right = true
	}
	for _, d := range columns(rep, []Row{r}) {
		cells := []string{"  " + title(d, rep.By), notes.cell(r, d.Key)}
		if rep.Baseline != nil {
			b, ok := r.Base[d.Key]
			dv, okd := r.Delta[d.Key]
			cells = append(cells, pickCell(ok, Value(d.Key, b)), pickCell(okd, Delta(d.Key, dv)))
		}
		tb.Add(cells...)
	}
	if rep.By == ByRepo || rep.By == ByProject || rep.By == BySuite {
		tb.Add("  Measured", measuredCell(r.Measured))
	}
	tb.Write(w)
}
