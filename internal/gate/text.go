package gate

// The ratchet's text: the totals before → after, then one table per class
// (new, newly judged, deferred, worsened, fixed, improved, accepted;
// unchanged as a count), then what was not judged. measure --gate prints
// it under its gates block.

import (
	"fmt"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"io"
	"slices"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/report"
)

// WriteTables prints o's totals, entries and sections not judged on w.
// verbose also lists the unchanged findings and the sections neither side
// judged.
func (o *Outcome) WriteTables(w io.Writer, verbose bool) {
	if len(o.Totals) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Totals (base → head)")
		tb := report.NewTable("", "", "")
		tb.Columns[1].Right = true
		for _, t := range o.Totals {
			places := 0
			if t.Name == store.TotalMutationScore {
				places = 1
			}
			tb.Add("  "+t.Label, report.Opt(t.Before, places)+" → "+report.Opt(t.After, places), delta(t))
		}
		writeRows(w, tb)
	}
	var accepted []Entry
	for _, c := range []struct {
		class findings.Status
		title string
	}{
		{findings.New, "New: " + ruled(o.Rules.New, "new", "fails the ratchet")},
		{findings.NewlyJudged, "Newly judged: never judged on the base, on lines this change did not touch; " +
			ruled(o.Rules.NewlyJudged, "newly-judged", "")},
		{Deferred, "Deferred: another suite covers the function in the baseline; judged by store merge, never fails this call"},
		{findings.Worsened, "Worsened: " + ruled(o.Rules.Worsened, "worsened", "")},
		{findings.Fixed, "Fixed: the floor moves when this merges"},
		{findings.Improved, "Improved: still over, but better"},
		{findings.Unchanged, "Unchanged: old debt, not this change's"},
	} {
		var rows []Entry
		for _, e := range o.Class(c.class) {
			if e.Accepted != nil {
				accepted = append(accepted, e)
				continue
			}
			rows = append(rows, e)
		}
		var warned []Entry // new, of a kind whose own rule warns (a logged warning)
		if c.class == findings.New && o.Rules.New == "fail" {
			rows, warned = splitGating(rows)
		}
		if len(rows) > 0 {
			fmt.Fprintln(w)
			fmt.Fprintf(w, "%s (%d)\n", c.title, len(rows))
			if c.class == findings.Unchanged && !verbose {
				fmt.Fprintln(w, "  --verbose lists them")
				continue
			}
			writeEntries(w, rows)
		}
		if len(warned) > 0 {
			fmt.Fprintln(w)
			fmt.Fprintf(w, "New, of a kind that warns: reported, passes (%s) (%d)\n", warnedRules(warned), len(warned))
			writeEntries(w, warned)
		}
	}
	if len(accepted) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintf(w, "Accepted: never fail (%d)\n", len(accepted))
		writeEntries(w, accepted)
	}
	var njs []SectionState
	for _, s := range o.NotJudged {
		if s.Blocks || verbose || s.Side != "both" {
			njs = append(njs, s)
		}
	}
	if len(njs) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Not judged")
		for _, s := range njs {
			fmt.Fprintf(w, "  %s (%s): %s\n", s.Section, s.Side, s.Reason)
		}
	}
}

// splitGating splits new entries into those that gate and those whose
// kind's own rule warns (gates.findings.logged-warning by default).
func splitGating(es []Entry) (gating, warned []Entry) {
	for _, e := range es {
		if e.Gates {
			gating = append(gating, e)
		} else {
			warned = append(warned, e)
		}
	}
	return gating, warned
}

// warnedRules names the kind rules that let warned entries pass:
// "gates.findings.logged-warning=warn".
func warnedRules(es []Entry) string {
	var keys []string
	for _, e := range es {
		if k := "gates.findings." + string(e.Kind) + "=warn"; !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	return strings.Join(keys, ", ")
}

// ruled says what a class's rule does: "reported, passes
// (gates.findings.worsened=warn)" or "fails (gates.findings.worsened=fail)";
// fails replaces "fails" when given.
func ruled(rule, key, fails string) string {
	if rule == "fail" {
		if fails != "" {
			return fails
		}
		return "fails (gates.findings." + key + "=fail)"
	}
	return "reported, passes (gates.findings." + key + "=warn)"
}

// Verdict is the ratchet's word for exit: FAIL, NOT JUDGED or PASS (PASS
// (--report-only) when an entry gates but the exit says otherwise).
func (o *Outcome) Verdict(exit int) string {
	switch exit {
	case report.ExitGate:
		return "FAIL"
	case report.ExitNotJudged:
		return "NOT JUDGED"
	}
	if o.Regressions > 0 {
		return "PASS (--report-only)"
	}
	return "PASS"
}

// Summary is the count of each class, "1 new · 2 fixed", or what says
// there is nothing over a threshold.
func (o *Outcome) Summary() string {
	var parts []string
	for _, c := range []findings.Status{findings.New, findings.NewlyJudged, Deferred, findings.Worsened, findings.Fixed, findings.Improved,
		findings.Unchanged} {
		if n := o.Count(c); n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, strings.ReplaceAll(string(c), "-", " ")))
		}
	}
	if accepted := o.Count(findings.Accepted); accepted > 0 {
		parts = append(parts, fmt.Sprintf("%d accepted", accepted))
	}
	if len(parts) == 0 {
		return "no finding over a threshold on either side"
	}
	return strings.Join(parts, " · ")
}

func delta(t Total) string {
	if t.Before == nil || t.After == nil || *t.Before == *t.After {
		return ""
	}
	d := *t.After - *t.Before
	if t.Name == store.TotalMutationScore {
		return fmt.Sprintf("(%+.1f)", d)
	}
	return fmt.Sprintf("(%+.0f)", d)
}

func writeEntries(w io.Writer, es []Entry) {
	tb := report.NewTable("ID", "Where", "Finding", "Before", "After", "Note")
	tb.Columns[1].Max, tb.Columns[2].Max = 48, 72
	tb.Columns[3].Right, tb.Columns[4].Right = true, true
	for _, e := range es {
		note := e.Note
		if e.From != "" {
			note = join(note, "was "+string(e.From))
		}
		if e.Accepted != nil {
			a := "accepted (" + e.Accepted.Who + ": " + e.Accepted.Why + ")"
			if e.Accepted.Expires != nil {
				a += " until " + *e.Accepted.Expires
			}
			note = join(string(e.Class), join(note, a))
		}
		tb.Add(string(e.Short), report.Loc(e.File, e.Line), string(e.Key), value(e.Before, e), value(e.After, e), note)
	}
	tb.Write(w)
}

func value(v *float64, e Entry) string {
	if v == nil {
		return "-"
	}
	if e.Kind == findings.Survivor { // a mutation score %
		return report.Fixed(*v, 1) + "%"
	}
	if e.Kind == findings.Dup || e.Kind == findings.JSX || e.Kind == findings.DupTest {
		return report.Fixed(*v, 2)
	}
	return report.Fixed(*v, 1)
}

func join(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "; " + b
}

// writeRows prints a table without its (empty) header line.
func writeRows(w io.Writer, tb *report.Table) {
	var sb strings.Builder
	tb.Write(&sb)
	_, rest, _ := strings.Cut(sb.String(), "\n")
	fmt.Fprint(w, rest)
}

// Findings is the classified findings of the --json envelope: each
// entry's head finding (its base one when fixed) with Status set to its
// class, or accepted. A function's mutation score has no finding: it is in
// the entries only.
func (o *Outcome) Findings() []findings.Finding {
	out := []findings.Finding{}
	for _, e := range o.Entries {
		f := e.Head
		if f == nil {
			f = e.Base
		}
		if f == nil {
			continue
		}
		c := *f
		c.Status = e.Class
		if e.Accepted != nil {
			c.Status = findings.Accepted
		}
		out = append(out, c)
	}
	return out
}

// String is the baseline as the gates block names it: "baseline: store
// (main 9b8e7d)", an ancestor's snapshot "baseline: store (main 3f2a1c,
// ancestor of the merge base 9b8e7d)" (design-monorepo §10.1),
// "baseline: history (store cache missing) · main 3f2a1c", or with no
// history line "baseline: history (store cache missing) · none".
func (b Baseline) String() string {
	if b.From == FromStore {
		if b.Commit != b.MergeBase {
			return fmt.Sprintf("baseline: store (%s %s, ancestor of the merge base %s)", b.Ref, report.ShortHash(b.Commit),
				report.ShortHash(b.MergeBase))
		}
		return fmt.Sprintf("baseline: store (%s %s)", b.Ref, report.ShortHash(b.Commit))
	}
	s := "baseline: history (store cache missing)"
	if b.Commit == "" {
		return s + " · no history line on " + b.Branch
	}
	return fmt.Sprintf("%s · %s %s", s, b.Branch, report.ShortHash(b.Commit))
}

// WriteText prints the gates block (design-monorepo §11.3): the verdict
// with the call and its baseline, one line per metric rule, the finding
// ratchet, coverage-ignore pragmas on changed lines, deferred items and
// missing layers, then the ratchet's tables.
func (v *Verdict) WriteText(w io.Writer, verbose bool) {
	word := map[int]string{report.ExitOK: "PASS", report.ExitGate: "FAIL", report.ExitNotJudged: "NOT JUDGED"}[v.Exit]
	fmt.Fprintf(w, "gates: %s · %s %s · %s\n", word, v.Project, v.Suite, v.Baseline)
	tb := report.NewTable("", "", "", "")
	for _, m := range v.Metrics {
		tb.Add("  "+m.Gate, m.value(), m.rule(), m.verdict())
	}
	o := v.Ratchet
	tb.Add("  findings", o.Summary(), "", ratchetWord(o))
	if len(v.Pragmas) > 0 {
		var where []string
		gates := false
		for _, p := range v.Pragmas {
			where = append(where, report.Loc(p.File, p.Line))
			gates = gates || p.Gates
		}
		word := "warn"
		if gates {
			word = "FAIL"
		}
		tb.Add("  coverage-ignore", fmt.Sprintf("%d %s on changed lines", len(v.Pragmas), plural(len(v.Pragmas), "pragma", "pragmas")),
			strings.Join(where, ", "), word)
	}
	for _, e := range o.Class(Deferred) {
		what := "survivor "
		if e.Kind == findings.LostGuard {
			what = "lost guard "
		}
		tb.Add("  deferred", what+string(e.Short)+" in "+report.Loc(e.File, e.Line), "("+e.Note+")", "judged by store merge")
	}
	for _, d := range v.Deferred {
		tb.Add("  deferred", "uncovered line "+report.Loc(d.File, d.Line), "("+d.Reason+")", "judged by store merge")
	}
	for _, l := range v.Missing {
		tb.Add("  require", l+" not measured by this call", "gates.require", "NOT JUDGED")
	}
	writeRows(w, tb)
	o.WriteTables(w, verbose)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// ratchetWord is the findings line's verdict: FAIL (and the classes that
// fail), NOT JUDGED when a section blocks, else pass.
func ratchetWord(o *Outcome) string {
	if o.Regressions > 0 {
		var classes []string
		for _, c := range []findings.Status{findings.New, findings.NewlyJudged, findings.Worsened} {
			for _, e := range o.Class(c) {
				if e.Gates {
					classes = append(classes, strings.ReplaceAll(string(c), "-", " "))
					break
				}
			}
		}
		return "FAIL (" + strings.Join(classes, ", ") + ")"
	}
	if o.Exit == report.ExitNotJudged {
		return "NOT JUDGED"
	}
	return "pass"
}

// value is a rule's numbers: "81.2 % → 79.9 %", "6/8 75.0 %", "3 → 4".
func (m Metric) value() string {
	pctGate := m.Gate == "coverage" || m.Gate == KillRateGate
	num := func(v *float64) string {
		if v == nil {
			return "-"
		}
		if pctGate {
			return report.Fixed(*v, 1) + " %"
		}
		return report.Fixed(*v, 0)
	}
	switch m.Rule {
	case "no-drop":
		return num(m.Before) + " → " + num(m.After)
	case "changed-lines":
		if m.Of == 0 {
			return "-"
		}
		return fmt.Sprintf("%d/%d %s", m.Hit, m.Of, num(m.After))
	}
	return num(m.After)
}

// rule is "no-drop (tolerance 0.5)", "min 60 %", "max 3", "changed-lines 80 %".
func (m Metric) rule() string {
	unit := ""
	if m.Gate == "coverage" || m.Gate == KillRateGate {
		unit = " %"
	}
	if m.Rule == "no-drop" {
		return fmt.Sprintf("no-drop (tolerance %g)", m.Limit)
	}
	return fmt.Sprintf("%s %g%s", m.Rule, m.Limit, unit)
}

// verdict is pass, FAIL or "not judged: why".
func (m Metric) verdict() string {
	switch m.Status {
	case Failed:
		return "FAIL"
	case NotJudged:
		return "not judged: " + m.Reason
	}
	if m.Reason != "" {
		return "pass (" + m.Reason + ")"
	}
	return "pass"
}
