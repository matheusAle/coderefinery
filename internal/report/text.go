package report

import (
	"fmt"
	"io"
	"strings"
)

// Section is one section of a command's text output (an --only name of
// assay or refine, a part of the gates block).
//
// Conventions every command follows: the first column of a findings table
// is "ID" (the finding's Short, what `decide` accepts), rows are added
// worst first (findings.Sort order), numbers are right-aligned with Fixed
// at the places the section defines, locations are Loc(file, line), and a
// value that cannot be computed prints NA.
type Section struct {
	Name    string // the --only name; NotJudged.Section entries of this name print under it
	Title   string // heading word: "CRAP", "Duplicates"
	Summary string // after the heading: "3 of 120 functions at CRAP ≥ 10", "none at score ≥ 0.80"
	Table   *Table // nil or empty: the heading and summary only
	// Lines are printed after the table, each indented by two spaces
	// ("Not rendered by the tests: A, B"); --quiet keeps them only when
	// the section has rows.
	Lines []string
}

// Text is a command's whole text output on stdout.
type Text struct {
	Header    string // first line: Header(...) or the command's own; "" for none
	Sections  []Section
	NotJudged []NotJudged
	// Quiet (--quiet) prints only what is found: no header, no section
	// without rows, but every not-judged line (they are why nothing is found).
	Quiet bool
}

// Write prints t on w: the header and a blank line, then each section
// (heading "Title: Summary", its table, its not-judged lines indented as
// "  not judged: <reason>") separated by blank lines, then a "Not judged"
// block listing the not-judged entries no section names.
func (t Text) Write(w io.Writer) {
	printed := false
	gap := func() {
		if printed {
			fmt.Fprintln(w)
		}
		printed = true
	}
	if t.Header != "" && !t.Quiet {
		fmt.Fprintln(w, t.Header)
		printed = true
	}
	named := map[string]bool{}
	for _, s := range t.Sections {
		named[s.Name] = true
		var njs []NotJudged
		for _, nj := range t.NotJudged {
			if nj.Section == s.Name {
				njs = append(njs, nj)
			}
		}
		rows := s.Table != nil && s.Table.Len() > 0
		if t.Quiet && !rows && len(njs) == 0 {
			continue
		}
		gap()
		heading := s.Title
		if s.Summary != "" {
			heading += ": " + s.Summary
		}
		fmt.Fprintln(w, heading)
		for _, nj := range njs {
			fmt.Fprintf(w, "  not judged: %s\n", nj.Reason)
		}
		if rows {
			s.Table.Write(w)
		}
		for _, l := range s.Lines {
			fmt.Fprintf(w, "  %s\n", l)
		}
	}
	var rest []NotJudged
	for _, nj := range t.NotJudged {
		if !named[nj.Section] {
			rest = append(rest, nj)
		}
	}
	if len(rest) > 0 {
		SortNotJudged(rest)
		gap()
		fmt.Fprintln(w, "Not judged")
		for _, nj := range rest {
			fmt.Fprintf(w, "  %s\n", nj)
		}
	}
}

// Header is the first line of a command's text output:
// "assay · snapshot 3 · tree 4f1c2a9b0e1d (dirty)", "assay · no snapshot"
// when snap is nil.
func Header(command string, snap *Snapshot) string {
	if snap == nil {
		return command + " · no snapshot"
	}
	parts := []string{command}
	if snap.ID != 0 {
		parts = append(parts, fmt.Sprintf("snapshot %d", snap.ID))
	}
	tree := "tree " + ShortHash(snap.Tree)
	if snap.Dirty {
		tree += " (dirty)"
	}
	parts = append(parts, tree)
	return strings.Join(parts, " · ")
}
