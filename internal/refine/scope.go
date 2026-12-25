package refine

// mutants.scope project (docs/design-monorepo.md §13.12): a suite's
// mutants run that mutated its own project's files only never ran the
// other projects' sites its coverage reaches, so its tests' kills across
// projects are unknown, not zero. refine does not judge what that data
// never held:
//
//   - a test of such a suite that kills nothing in its project but runs
//     another project's code is left out ("Tests judged only within their
//     project"), never zero-kill;
//   - the kills and footprints sections say that unique, shadowed, levels,
//     re-tested dependency and only guard across projects need the suite
//     measured with --mutants-scope covered.
//
// "tested by dependents only" reads coverage alone, which every scope
// stores whole, so it stays judged.

import (
	"fmt"
	"sort"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/testreport"
)

// scopeWhy is the left-out reason of the tests of a project-scoped suite
// that kill nothing in their project and run other projects' code.
const scopeWhy = "project-scope"

// crossScoped is the project-scoped suites whose coverage ran a file of
// another project, or one of whose tests' footprints did, in label order
// ("apps/web unit").
func (j *judge) crossScoped() []suiteRef {
	seen := map[suiteRef]bool{}
	for id, ref := range j.d.scoped {
		if !seen[ref] && (j.suiteRanOutside(ref) || j.footprintOutside(id, ref)) {
			seen[ref] = true
		}
	}
	out := make([]suiteRef, 0, len(seen))
	for ref := range seen {
		out = append(out, ref)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].label() < out[b].label() })
	return out
}

// suiteRanOutside is whether the suite's coverage hit a file outside its
// project.
func (j *judge) suiteRanOutside(ref suiteRef) bool {
	for _, rc := range j.d.covRuns {
		if rc.run.Module.Dir != ref.project || rc.run.Suite.Name != ref.suite {
			continue
		}
		for p, c := range rc.files {
			if c.hit.Count() > 0 && !inProject(p, ref.project) {
				return true
			}
		}
	}
	return false
}

// runsOutside is whether the test runs another project's code: its
// footprint names a function outside its project; without a footprint,
// its suite's coverage hit a file outside.
func (j *judge) runsOutside(id string, ref suiteRef) bool {
	if j.fp == nil || j.fp.Runs[id] == nil {
		return j.suiteRanOutside(ref)
	}
	return j.footprintOutside(id, ref)
}

// footprintOutside is whether the test's footprint names a function
// outside its project.
func (j *judge) footprintOutside(id string, ref suiteRef) bool {
	if j.fp == nil {
		return false
	}
	for _, fn := range j.fp.Runs[id] {
		file, _, _ := strings.Cut(fn, "#")
		if !inProject(file, ref.project) {
			return true
		}
	}
	return false
}

// leaveOutScoped takes out of m the tests of project-scoped suites that
// kill nothing and run other projects' code (scopeWhy).
func (j *judge) leaveOutScoped(m *testreport.Matrix) {
	kept := m.Tests[:0]
	for _, c := range m.Tests {
		ref, scoped := j.d.scoped[c.ID]
		if scoped && len(m.Kills[c.ID]) == 0 && !m.Flaky[c.ID] && j.runsOutside(c.ID, ref) {
			j.leftOut[scopeWhy] = append(j.leftOut[scopeWhy], c.ID)
			continue
		}
		kept = append(kept, c)
	}
	m.Tests = kept
	sort.Strings(j.leftOut[scopeWhy])
}

// scopeLine is the kills and footprints sections' line naming the
// project-scoped suites that reach other projects and what they leave
// unjudged; "" when there is none.
func (j *judge) scopeLine(what string) string {
	refs := j.crossScoped()
	if len(refs) == 0 {
		return ""
	}
	labels := make([]string, len(refs))
	for i, r := range refs {
		labels[i] = r.label()
	}
	return fmt.Sprintf("mutants.scope project: %s mutated %s own project's files only; %s across projects are judged only "+
		"when %s with --mutants-scope covered", strings.Join(labels, ", "), plural(len(refs), "its", "their"), what,
		plural(len(refs), "it is measured", "they are measured"))
}

// scopedSection lists the tests left out for scopeWhy, with the call that
// judges them.
func (j *judge) scopedSection() {
	ids := j.leftOut[scopeWhy]
	if len(ids) == 0 {
		return
	}
	tb := report.NewTable("ID", "Test", "Not judged")
	suites := map[suiteRef]bool{}
	for _, id := range ids {
		ref := j.d.scoped[id]
		suites[ref] = true
		j.row(tb, "", []string{j.caseFile(id)}, "", id, fmt.Sprintf("kills nothing in %s and runs other projects' code %s did not mutate: "+
			"coderefinery measure --project %s --suite %s --mutants --mutants-scope covered -- <command>", ref.project, ref.label(), ref.project, ref.suite))
	}
	n := len(ids)
	j.res.Text = append(j.res.Text, report.Section{Name: scopeWhy, Title: "Tests judged only within their project",
		Summary: fmt.Sprintf("%d %s of %d %s that mutated only %s own project (mutants.scope project) %s nothing there; "+
			"not judged until --mutants-scope covered runs the other projects' sites %s", n, plural(n, "test", "tests"),
			len(suites), plural(len(suites), "suite", "suites"), plural(len(suites), "its", "their"), plural(n, "kills", "kill"),
			plural(n, "it runs", "they run")), Table: tb})
}

func (r suiteRef) label() string { return r.project + " " + r.suite }
