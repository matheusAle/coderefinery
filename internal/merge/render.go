package merge

// The merge's output (design-monorepo §11.5): the merged suites and where
// each came from, the notes, the merged gates block with --gate, then the
// test files no suite ran.

import (
	"fmt"
	"io"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/assay"
	"github.com/coderefinery-dev/coderefinery/internal/report"
)

// Command is the command name in headers and --json.
const Command = "store merge"

// WriteJSON prints the --json document: sections merge, gates (with
// --gate) and not_run; the findings are the ratchet's, classified.
func (r *Result) WriteJSON(w io.Writer) error {
	doc := report.NewDoc(Command, r.Snapshot)
	doc.Sections["merge"] = r
	if r.Gates != nil {
		doc.Sections["gates"] = r.Gates
		doc.Findings = r.Gates.Ratchet.Findings()
	}
	if len(r.NotRun) > 0 {
		doc.Sections[assay.NotRunSection] = r.NotRun
	}
	return doc.Write(w)
}

// WriteText prints the text report.
func (r *Result) WriteText(w io.Writer, verbose, quiet bool) {
	projects := map[string]bool{}
	for _, s := range r.Suites {
		projects[s.Project] = true
	}
	header := report.Header(Command, r.Snapshot) + " · into " + r.Into
	sec := report.Section{Name: "merge", Title: "Merged", Summary: fmt.Sprintf("%d %s of %d %s from %d %s", len(r.Suites),
		plural(len(r.Suites), "suite", "suites"), len(projects), plural(len(projects), "project", "projects"), len(r.Inputs),
		plural(len(r.Inputs), "store", "stores"))}
	tb := report.NewTable("Project", "Suite", "Kind", "From", "Layers", "")
	for _, s := range r.Suites {
		from := s.From
		if s.Carried {
			from += " (carried from the baseline)"
		}
		status := ""
		if s.Status != "ok" {
			status = s.Status
		}
		tb.Add(s.Project, s.Suite, s.Kind, from, strings.Join(s.Layers, " "), status)
	}
	sec.Table = tb
	for _, n := range r.Notes {
		sec.Lines = append(sec.Lines, "note: "+n)
	}
	t := report.Text{Header: header, Sections: []report.Section{sec}, Quiet: quiet}
	t.Write(w)
	if r.Gates != nil {
		fmt.Fprintln(w)
		r.Gates.WriteText(w, verbose)
	}
	if len(r.NotRun) > 0 {
		fmt.Fprintln(w)
		report.Text{Sections: []report.Section{assay.NotRunText(r.NotRun)}, Quiet: quiet}.Write(w)
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
