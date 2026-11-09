package diff

// The diff's text report: PR-friendly, the verdict first, then the totals
// before → after, then one table per class (new, newly judged, worsened,
// fixed, improved, accepted; unchanged as a count), then what was not
// judged.

import (
	"fmt"
	"io"
	"strings"

	"github.com/matheusAle/coderefinery/internal/findings"
	"github.com/matheusAle/coderefinery/internal/report"
)

// WriteText prints r on w. verbose also lists the unchanged findings.
func (r *Result) WriteText(w io.Writer, verbose bool) {
	fmt.Fprintf(w, "diff · base %s (merge base %s", r.Ref, short(r.BaseCommit))
	if r.BaseFrom != "" {
		fmt.Fprintf(w, ", from %s", r.BaseFrom)
	}
	fmt.Fprint(w, ")")
	if r.Head != nil {
		tree := "tree " + report.ShortHash(r.Head.Tree)
		if r.Head.Dirty {
			tree += " (dirty)"
		}
		fmt.Fprintf(w, " → head %s", tree)
	}
	fmt.Fprintln(w)
	o := r.Outcome
	if o == nil {
		fmt.Fprintf(w, "ratchet: NOT JUDGED · %s\n", r.Hint)
		return
	}
	fmt.Fprintf(w, "ratchet: %s · %s\n", verdict(r.Exit, o), counts(o))

	if len(o.Totals) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Totals (base → head)")
		tb := report.NewTable("", "", "")
		tb.Columns[1].Right = true
		for _, t := range o.Totals {
			places := 0
			if t.Name == "score" {
				places = 1
			}
			tb.Add("  "+t.Label, report.Opt(t.Before, places)+" → "+report.Opt(t.After, places), delta(t))
		}
		writeRows(w, tb)
	}
	worsened := "reported, passes (ratchet.worsened=warn)"
	if o.Worsened == "fail" {
		worsened = "fails (ratchet.worsened=fail)"
	}
	var accepted []Entry
	for _, c := range []struct {
		class findings.Status
		title string
	}{
		{findings.New, "New: fails the ratchet"},
		{findings.NewlyJudged, "Newly judged: never judged on the base, on lines this change did not touch; reported, passes"},
		{findings.Worsened, "Worsened: " + worsened},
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
		if len(rows) == 0 {
			continue
		}
		fmt.Fprintln(w)
		fmt.Fprintf(w, "%s (%d)\n", c.title, len(rows))
		if c.class == findings.Unchanged && !verbose {
			fmt.Fprintln(w, "  --verbose lists them")
			continue
		}
		writeEntries(w, rows)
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

func verdict(exit int, o *Outcome) string {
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

func counts(o *Outcome) string {
	var parts []string
	for _, c := range []findings.Status{findings.New, findings.NewlyJudged, findings.Worsened, findings.Fixed, findings.Improved,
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
	if t.Name == "score" {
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

// Doc is the --json document: the shared envelope with the head snapshot,
// the classified findings (Status = their class, or accepted) and, in
// sections.ratchet, the base, the totals, every entry and the sections
// not judged on either side.
func (r *Result) Doc() *report.Doc {
	doc := report.NewDoc("diff", r.Head)
	doc.Sections["ratchet"] = r
	doc.NotJudged = r.HeadNotJudged
	if r.Outcome == nil {
		return doc
	}
	for _, e := range r.Outcome.Entries {
		f := e.Head
		if f == nil {
			f = e.Base
		}
		if f == nil {
			continue // a function's mutation score: in sections.ratchet only
		}
		c := *f
		c.Status = e.Class
		if e.Accepted != nil {
			c.Status = findings.Accepted
		}
		doc.Findings = append(doc.Findings, c)
	}
	return doc
}
