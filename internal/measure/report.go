package measure

// measure's output: one progress line per module on stderr, a table (or,
// with --plan, the plan) on stdout, or the JSON document of §2.7.

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/impact"
	"github.com/coderefinery-dev/coderefinery/internal/report"
)

// summary is the stderr line after a module or a call.
func summary(mr ModuleReport) string {
	line := fmt.Sprintf("%s: %s", mr.label(), mr.Tool)
	switch {
	case mr.Suite != "":
		line = fmt.Sprintf("%s: %s", mr.label(), mr.Runner)
	case mr.Tool == "":
		line = fmt.Sprintf("%s: tests", mr.label())
	}
	line += " " + mr.Tests.String()
	var layers []string
	for _, l := range mr.Layers {
		s := string(l.Layer)
		if l.Status != "ok" {
			s += " " + string(l.Status)
		}
		if l.Carried {
			s += " (carried)"
		}
		layers = append(layers, s)
	}
	if len(layers) > 0 {
		line += " [" + strings.Join(layers, ", ") + "]"
	}
	for _, n := range notes(mr) {
		line += "\n  " + n
	}
	return line
}

// label names the line: "lang dir" for a module, "project suite" for a
// call.
func (mr ModuleReport) label() string {
	if mr.Suite != "" {
		return mr.Dir + " " + mr.Suite
	}
	return mr.Lang + " " + mr.Dir
}

// notes are the module's and its runs' notes, each once.
func notes(mr ModuleReport) []string {
	var out []string
	seen := map[string]bool{}
	add := func(prefix, n string) {
		if n != "" && !seen[n] {
			seen[n] = true
			out = append(out, prefix+n)
		}
	}
	add("", mr.Note)
	for _, l := range mr.Layers {
		add(string(l.Layer)+": ", l.Note)
	}
	if mr.Ignored != nil {
		add("coverage: ", mr.Ignored.String())
	}
	return out
}

func (c Counts) String() string {
	s := fmt.Sprintf("%d passed, %d failed, %d skipped", c.Pass, c.Fail+c.Error, c.Skip)
	if c.Flaky > 0 {
		s += fmt.Sprintf(", %d flaky", c.Flaky)
	}
	return s
}

// WriteText prints the report's table (or plan) on w.
func (r *Report) WriteText(w io.Writer) {
	if r.Plan {
		r.writePlan(w)
		return
	}
	dirty := ""
	if r.Snapshot.Dirty {
		dirty = " (dirty)"
	}
	fmt.Fprintf(w, "Measured snapshot %d, tree %s%s\n", r.Snapshot.ID, report.ShortHash(r.Snapshot.Tree), dirty)
	if len(r.Modules) == 0 {
		r.writeNotes(w)
		return
	}
	fmt.Fprintln(w)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "Project\tSuite\tRunner\tAction\tTests\tLayers")
	for _, m := range r.Modules {
		var layers []string
		for _, l := range m.Layers {
			s := string(l.Layer)
			if l.Status != "ok" {
				s += ":" + string(l.Status)
			}
			layers = append(layers, s)
		}
		tests := m.Tests.String()
		if len(m.Layers) == 0 {
			tests = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", m.Dir, m.Suite, m.Runner, m.Action, tests, dash(strings.Join(layers, " ")))
	}
	tw.Flush()
	for _, m := range r.Modules {
		if m.Logged != nil {
			fmt.Fprintf(w, "%s: %s\n", m.label(), m.Logged)
		}
	}
	if len(r.Carried) > 0 {
		fmt.Fprintf(w, "\nCarried into the snapshot: %s\n", strings.Join(r.Carried, ", "))
	}
	r.writeNotes(w)
}

func (r *Report) writePlan(w io.Writer) {
	fmt.Fprintf(w, "Plan for tree %s (nothing runs)\n", report.ShortHash(r.Snapshot.Tree))
	for _, m := range r.Modules {
		// design-monorepo §5.1: what was recognised, then the full wrapped steps
		fmt.Fprintf(w, "\n%s: %s: %s, inputs %s\n", m.label(), m.Runner, m.Action, report.ShortHash(m.InputHash))
		if m.Impact != nil {
			writeSelection(w, m.Impact, r.Verbose)
		}
		if m.Action != ActionCannot {
			for _, c := range m.Commands {
				fmt.Fprintf(w, "  $ %s\n", c)
			}
		}
		if m.Note != "" {
			fmt.Fprintf(w, "  note: %s\n", m.Note)
		}
		if m.Mutants != nil {
			r.writeSites(w, m.Mutants)
		}
	}
	r.writeNotes(w)
}

// writeSelection prints a call's impact selection: what runs and why, and
// how many tests carry (every selected test; --verbose adds the changed
// files).
func writeSelection(w io.Writer, im *ImpactReport, verbose bool) {
	vs, whole := "affected vs "+impact.Short(im.Base), "the suite runs whole"
	switch {
	case im.Whole != "":
		fmt.Fprintf(w, "  %s: %s: %s\n", vs, whole, im.Whole)
		return
	case len(im.Selected) == 0 && len(im.Files) == 0:
		fmt.Fprintf(w, "  %s: nothing runs; %d %s carried\n", vs, im.Total, plural(im.Total, "test", "tests"))
		return
	}
	fmt.Fprintf(w, "  %s: %d of %d %s selected", vs, len(im.Selected), im.Total, plural(im.Total, "test", "tests"))
	if len(im.Files) > 0 {
		fmt.Fprintf(w, ", plus every test of %d changed test %s", len(im.Files), plural(len(im.Files), "file", "files"))
	}
	fmt.Fprintln(w)
	for _, f := range im.Files {
		fmt.Fprintf(w, "    run  %s (new or changed test file)\n", f)
	}
	for _, p := range im.Selected {
		fmt.Fprintf(w, "    run  %s: %s\n", p.Key, p.Why)
	}
	if verbose {
		for _, c := range im.Changed {
			fmt.Fprintf(w, "    changed  %s\n", c)
		}
	}
}

// writeSites prints a module's mutation sites: the total, one line per
// file with its functions' counts, and with --verbose each site.
func (r *Report) writeSites(w io.Writer, sp *SitesPlan) {
	fmt.Fprintf(w, "  mutant scope: %s\n", sp.scopeText())
	fmt.Fprintf(w, "  mutant sites: %d in %d %s (coverage decides which run; --include-uncovered runs them all)\n",
		sp.Sites, len(sp.Files), plural(len(sp.Files), "file", "files"))
	for _, f := range sp.Files {
		counts := make([]string, len(f.Functions))
		for i, fn := range f.Functions {
			counts[i] = fmt.Sprintf("%s %d", fn.Function, len(fn.Sites))
		}
		fmt.Fprintf(w, "    %s: %d (%s)\n", f.File, f.Sites, strings.Join(counts, ", "))
		if !r.Verbose {
			continue
		}
		for _, fn := range f.Functions {
			for _, s := range fn.Sites {
				fmt.Fprintf(w, "      %d  %s  %s: %s\n", s.Line, fn.Function, s.Op, s.Mutation)
			}
		}
	}
}

// scopeText is the plan's scope line (docs/design-monorepo.md §13.12):
// "project: crates/cli's files; 1,869 covered sites of other projects
// skipped (--mutants-scope covered mutates them)".
func (sp *SitesPlan) scopeText() string {
	what := sp.Project + "'s files"
	switch {
	case sp.Named && sp.Project != ".":
		what = "the paths named (one outside " + sp.Project + " brings in the files under it its coverage ran)"
	case sp.Named:
		what = "the paths named"
	case sp.Project == ".":
		what = "the whole repo (the root project)"
	case sp.Scope == config.ScopeCovered:
		what += " and every other project's file its coverage ran"
	}
	if sp.Skipped > 0 {
		what += fmt.Sprintf("; %s covered %s of other projects skipped (--mutants-scope covered mutates them)", grouped(sp.Skipped),
			plural(sp.Skipped, "site", "sites"))
	}
	return sp.Scope + ": " + what
}

func (r *Report) writeNotes(w io.Writer) {
	lines := append([]string(nil), r.Notes...) // run-wide: the baseline, raised levels
	for _, m := range r.Modules {
		if r.Plan {
			break
		}
		for _, n := range notes(m) {
			lines = append(lines, fmt.Sprintf("%s: %s", m.label(), n))
		}
	}
	if len(lines) > 0 {
		fmt.Fprintln(w)
		for _, l := range lines {
			fmt.Fprintln(w, l)
		}
	}
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// Doc is the machine document of design-cli §2.7: the shared envelope,
// sections {modules, and carried for a call's head snapshot}; measure
// judges nothing, so findings and not_judged are empty.
func (r *Report) Doc() *report.Doc {
	command := "measure"
	if r.Plan {
		command = "measure --plan"
	}
	snap := r.Snapshot
	doc := report.NewDoc(command, &snap)
	modules := r.Modules
	if modules == nil {
		modules = []ModuleReport{}
	}
	doc.Sections["modules"] = modules
	if r.Carried != nil {
		doc.Sections["carried"] = r.Carried
	}
	return doc
}
