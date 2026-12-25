package assay

// Presentation through internal/report: the --json document and the text
// tables, one section per --only name.

import (
	"fmt"
	"io"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/react"
	"github.com/coderefinery-dev/coderefinery/internal/report"
)

// WriteJSON prints the --json document.
func (r *Result) WriteJSON(w io.Writer) error {
	doc := report.NewDoc("assay", report.SnapshotOf(r.Snapshot))
	for _, sec := range r.Sections {
		doc.Sections[sec] = r.sectionData(sec)
	}
	if r.Scoped != "" {
		doc.Sections["scope"] = r.Scoped
	}
	if len(r.NotRun) > 0 {
		doc.Sections[NotRunSection] = r.NotRun
	}
	doc.Findings, doc.NotJudged = r.Findings, r.NotJudged
	return doc.Write(w)
}

func (r *Result) sectionData(sec string) any {
	switch sec {
	case SectionCrap:
		return r.Crap
	case SectionDry:
		return r.Dry
	case SectionJSX:
		return r.JSX
	}
	return r.React
}

// WriteText prints the text report: one section per --only name, worst
// first; top > 0 caps each table.
func (r *Result) WriteText(w io.Writer, top int, quiet bool) {
	t := report.Text{Header: report.Header("assay", report.SnapshotOf(r.Snapshot)), NotJudged: r.NotJudged, Quiet: quiet}
	if r.Scoped != "" {
		t.Header += " · " + r.Scoped + " only"
	}
	byKind := map[findings.Kind][]findings.Finding{}
	for _, f := range r.Findings {
		byKind[f.Kind] = append(byKind[f.Kind], f)
	}
	for _, sec := range r.Sections {
		var s report.Section
		switch sec {
		case SectionCrap:
			s = r.crapSection(byKind[findings.Crap])
		case SectionDry:
			s = r.pairSection(sec, "Duplicates", "pairs", r.Dry.Threshold, byKind[findings.Dup])
		case SectionJSX:
			s = r.pairSection(sec, "Duplicate JSX", "subtree pairs", r.JSX.Threshold, byKind[findings.JSX])
		case SectionReact:
			s = r.reactSection(byKind[findings.React])
		}
		if s.Table != nil {
			s.Table.Top = top
		}
		t.Sections = append(t.Sections, s)
		if sec == SectionReact && r.React.Profiled {
			t.Sections = append(t.Sections, r.rendersSection(top))
		}
	}
	if len(r.NotRun) > 0 {
		t.Sections = append(t.Sections, NotRunText(r.NotRun))
	}
	t.Write(w)
}

// note is the last cell: an accepted finding says who accepted it and why.
func (r *Result) note(f findings.Finding) string {
	if f.Status != findings.Accepted || r.decisions == nil {
		return ""
	}
	return r.decisions.Lookup(f.Key).Note()
}

func (r *Result) crapSection(fs []findings.Finding) report.Section {
	c := r.Crap
	measure := "CRAP"
	if c.WithCoverage == 0 && c.Functions > 0 {
		measure = "CC (no coverage)"
	}
	s := report.Section{Name: SectionCrap, Title: "CRAP",
		Summary: fmt.Sprintf("%d of %d functions at %s ≥ %s", c.Over, c.Functions, measure, report.Fixed(c.Threshold, 1))}
	tb := report.NewTable("ID", "CRAP", "CC", "Cov%", "Function", "Location", "")
	for _, i := range []int{1, 2, 3} {
		tb.Columns[i].Right = true
	}
	tb.Columns[4].Max = 48
	for _, f := range fs {
		var d CrapDetail
		_ = decode(f.Detail, &d)
		name := d.Name
		if d.Kind != "" {
			name += " (" + d.Kind + ")"
		}
		cov := report.Opt(d.Coverage, 1)
		if d.Approx {
			cov += "~"
		}
		tb.Add(string(f.Short), report.Opt(d.Crap, 1), fmt.Sprint(d.CC), cov, name, report.Loc(f.File, f.Line), r.note(f))
	}
	s.Table = tb
	s.Lines = append(s.Lines, coverageLines(c)...)
	return s
}

// coverageLines name the suites of the union when there are several, or
// an e2e suite (design-monorepo §11.5), then the union's notes.
func coverageLines(c CrapSummary) []string {
	var out []string
	if len(c.Suites) > 1 || len(c.E2E) > 0 {
		line := "coverage: " + strings.Join(c.Suites, ", ")
		if len(c.Suites) == 0 {
			line = "coverage: no suite but e2e"
		}
		if len(c.E2E) > 0 {
			line += " (e2e reported apart: " + strings.Join(c.E2E, ", ") + ")"
		}
		out = append(out, line)
	}
	for _, n := range c.Notes {
		out = append(out, "note: "+n)
	}
	return out
}

func (r *Result) pairSection(sec, title, what string, threshold float64, fs []findings.Finding) report.Section {
	s := report.Section{Name: sec, Title: title, Summary: fmt.Sprintf("%d %s at score ≥ %s", len(fs), what, report.Fixed(threshold, 2))}
	tb := report.NewTable("ID", "Score", "A", "B", "")
	tb.Columns[1].Right = true
	for _, f := range fs {
		var d PairDetail
		_ = decode(f.Detail, &d)
		tb.Add(string(f.Short), report.Fixed(f.Value, 2), sideText(d.A), sideText(d.B), r.note(f))
	}
	s.Table = tb
	return s
}

func sideText(s SideDetail) string {
	text := fmt.Sprintf("%s:%d-%d", s.File, s.StartLine, s.EndLine)
	if s.Elements > 0 {
		tag := s.Tag
		if tag == "" {
			tag = "<>"
		}
		text += fmt.Sprintf(" <%s> %d elements", tag, s.Elements)
	}
	return text
}

func (r *Result) reactSection(fs []findings.Finding) report.Section {
	components, hooks := 0, 0
	for _, u := range r.React.Units {
		if u.Kind == "hook" {
			hooks++
		} else {
			components++
		}
	}
	s := report.Section{Name: SectionReact, Title: "React",
		Summary: fmt.Sprintf("%d over a limit in %d components and %d hooks", len(fs), components, hooks)}
	tb := report.NewTable("ID", "Metric", "Value", "Limit", "Unit", "Location", "")
	tb.Columns[2].Right, tb.Columns[3].Right = true, true
	open := map[string]bool{} // path + unit name + line of the units whose props are open
	var names []string
	for _, u := range r.React.Units {
		if u.OpenProps {
			open[openKey(u.Path, u.Name, u.Line)] = true
			names = append(names, u.Name+" ("+report.Loc(u.Path, u.Line)+")")
		}
	}
	for _, f := range fs {
		var d ReactDetail
		_ = decode(f.Detail, &d)
		value := report.Fixed(d.Value, 0)
		if propsMetrics[d.Metric] && open[openKey(f.File, d.Unit, d.StartLine)] {
			value += "+" // a lower bound: the props type has parts not resolved
		}
		tb.Add(string(f.Short), d.Metric, value, report.Fixed(d.Limit, 0), d.Unit, report.Loc(f.File, f.Line), r.note(f))
	}
	s.Table = tb
	if len(names) > 0 {
		s.Lines = append(s.Lines, fmt.Sprintf("+ open props (counts are lower bounds) in %d %s: %s", len(names),
			plural(len(names), "unit", "units"), strings.Join(names, ", ")))
	}
	return s
}

// propsMetrics are the counts an open props type makes lower bounds.
var propsMetrics = map[string]bool{"props": true, "bool-props": true, "optional-props": true, "callback-props": true}

func openKey(path, name string, line int) string {
	return fmt.Sprintf("%s\x00%s\x00%d", path, name, line)
}

func (r *Result) rendersSection(top int) report.Section {
	s := report.Section{Name: "renders", Title: "Runtime renders",
		Summary: fmt.Sprintf("%d components rendered by the tests", len(r.React.Renders))}
	tb := report.NewTable("Component", "Renders", "Mounts", "Updates", "Upd/Mount", "TotalMs", "MaxMs", "Flag")
	for i := 1; i <= 6; i++ {
		tb.Columns[i].Right = true
	}
	for _, row := range r.React.Renders {
		flag := ""
		if row.Flagged {
			flag = react.FlagText
		}
		tb.Add(row.Name, fmt.Sprint(row.Renders), fmt.Sprint(row.Mounts), fmt.Sprint(row.Updates), report.Fixed(row.UpdatesPerMount, 1),
			report.Fixed(row.TotalMs, 1), report.Fixed(row.MaxMs, 1), flag)
	}
	tb.Top = top
	s.Table = tb
	if n := len(r.React.NotRendered); n > 0 {
		s.Lines = append(s.Lines, fmt.Sprintf("Not rendered by the tests (%d): %s", n, strings.Join(r.React.NotRendered, ", ")))
	}
	return s
}
