package refine

// Gaps across suites and projects (docs/design-monorepo.md §8.4, §12.4,
// §13.4), read from the coverage layer alone:
//
//   - only covered by e2e: a function an e2e suite runs and no other suite
//     does (the missing lower-level tests);
//   - tested by dependents only: a function of a project whose own suites
//     run none of it while another project's suites do;
//   - coverage-ignore: a pragma that makes the tool drop lines.
//
// A function "runs" when a line of its body ran: the lines after its first
// (a Python def or a JS declaration line runs when the module loads), or
// its only line.

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/crap"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/model"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/source"
	"github.com/coderefinery-dev/coderefinery/internal/stats"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// fnLines is a function and its body's executable lines.
type fnLines struct {
	fn   model.Function
	body store.Bits
}

// functionsOf is a file's functions with their body lines in exec (nil
// when the file has no reader or does not parse).
func (j *judge) functionsOf(path string, exec store.Bits) []fnLines {
	text, err := source.Read(filepath.Join(j.root, filepath.FromSlash(path)))
	if err != nil {
		return nil
	}
	fns, err := crap.FunctionsInFile(discover.LanguageOf(path), text, path, j.root)
	if err != nil {
		return nil
	}
	out := make([]fnLines, 0, len(fns))
	for _, fn := range fns {
		body := store.And(exec, store.BitsRange(fn.StartLine+1, fn.EndLine))
		if len(body) == 0 {
			body = store.And(exec, store.BitsRange(fn.StartLine, fn.EndLine))
		}
		out = append(out, fnLines{fn, body})
	}
	return out
}

// crossRows is the gaps rows of the e2e-only and dependents-only advice.
func (j *judge) crossRows() (rows []gapRow, e2eOnly, depOnly int) {
	exec, hit := map[string]store.Bits{}, map[string]store.Bits{} // path -> over every non-e2e run
	e2eHit, e2eBy := map[string]store.Bits{}, map[string][]string{}
	type side struct {
		hit    store.Bits
		suites []string              // the project's suites that hit the file, in run order
		bySuit map[string]store.Bits // suite label -> its hits in the file
	}
	byProject := map[string]map[string]*side{} // path -> project -> its suites' hits
	for _, rc := range j.d.covRuns {
		for p, c := range rc.files {
			exec[p] = store.Or(exec[p], c.exec)
			if rc.e2e() {
				if c.hit.Count() > 0 {
					e2eHit[p] = store.Or(e2eHit[p], c.hit)
					e2eBy[p] = appendOnce(e2eBy[p], rc.label())
				}
				continue
			}
			hit[p] = store.Or(hit[p], c.hit)
			if byProject[p] == nil {
				byProject[p] = map[string]*side{}
			}
			s := byProject[p][rc.run.Module.Dir]
			if s == nil {
				s = &side{}
				byProject[p][rc.run.Module.Dir] = s
			}
			s.hit = store.Or(s.hit, c.hit)
			if c.hit.Count() > 0 {
				if s.bySuit == nil {
					s.bySuit = map[string]store.Bits{}
				}
				s.suites = appendOnce(s.suites, rc.label())
				s.bySuit[rc.label()] = store.Or(s.bySuit[rc.label()], c.hit)
			}
		}
	}
	for _, p := range sortedKeys(exec) {
		if j.d.stale[p] && len(hit[p]) == 0 && len(e2eHit[p]) == 0 {
			continue
		}
		project := stats.ProjectOf(p, j.d.projects)
		var fns []fnLines
		lazy := func() []fnLines {
			if fns == nil {
				fns = j.functionsOf(p, exec[p])
			}
			return fns
		}
		if len(e2eHit[p]) > 0 {
			for _, f := range lazy() {
				if store.Any(f.body, e2eHit[p]) && !store.Any(f.body, hit[p]) {
					e2eOnly++
					rows = append(rows, e2eRow(p, f.fn, e2eBy[p]))
				}
			}
		}
		own := byProject[p][project]
		if !contains(j.d.projects, project) || own == nil && !j.hasCoverage(project) {
			continue // the file's project has no suite of its own to judge
		}
		var ownHit store.Bits
		if own != nil {
			ownHit = own.hit
		}
		for _, f := range lazy() {
			if store.Any(f.body, ownHit) {
				continue
			}
			var dependents []string
			for _, other := range sortedKeys(byProject[p]) {
				if other == project {
					continue
				}
				s := byProject[p][other]
				for _, suite := range s.suites { // the suites that run the function, not only its file
					if store.Any(f.body, s.bySuit[suite]) {
						dependents = append(dependents, suite)
					}
				}
			}
			if len(dependents) > 0 {
				depOnly++
				rows = append(rows, dependentsRow(p, project, f.fn, dependents))
			}
		}
	}
	return rows, e2eOnly, depOnly
}

// hasCoverage is whether a suite of project stored coverage that is not e2e.
func (j *judge) hasCoverage(project string) bool {
	for _, rc := range j.d.covRuns {
		if rc.run.Module.Dir == project && !rc.e2e() {
			return true
		}
	}
	return false
}

func e2eRow(path string, fn model.Function, suites []string) gapRow {
	key := findings.AdviceKey(findings.E2EOnly, findings.Ref(path, fn.Namespace, fn.Name))
	return gapRow{f: findings.Finding{Key: key, File: path, Line: fn.StartLine, Over: true,
		Detail: detail(map[string]any{"function": fn.Namespace + "/" + fn.Name, "e2e": suites})},
		where: report.Loc(path, fn.StartLine), fn: fn.Namespace + "/" + fn.Name,
		text: "only covered by e2e (" + strings.Join(suites, ", ") + "): add a unit or integration test"}
}

// dependentsRow names both projects: "tested by dependents only:
// packages/core clamp ← apps/web unit".
func dependentsRow(path, project string, fn model.Function, dependents []string) gapRow {
	sort.Strings(dependents)
	key := findings.AdviceKey(findings.DependentsOnly, findings.Ref(path, fn.Namespace, fn.Name))
	return gapRow{f: findings.Finding{Key: key, File: path, Line: fn.StartLine, Over: true,
		Detail: detail(map[string]any{"function": fn.Namespace + "/" + fn.Name, "project": project, "dependents": dependents})},
		where: report.Loc(path, fn.StartLine), fn: fn.Namespace + "/" + fn.Name,
		text: fmt.Sprintf("tested by dependents only: %s %s ← %s: push a test down into %s", project, fn.Name,
			strings.Join(dependents, ", "), project)}
}

// ignoreRows is a coverage-ignore row per pragma of the covered files.
func (j *judge) ignoreRows() []gapRow {
	var rows []gapRow
	for _, c := range j.d.coverage {
		if j.d.stale[c.path] {
			continue
		}
		for _, p := range measure.PragmasOf(filepath.Join(j.root, filepath.FromSlash(c.path))) {
			key := findings.CoverageIgnoreKey(c.path, p.Line)
			rows = append(rows, gapRow{f: findings.Finding{Key: key, File: c.path, Line: p.Line, Over: true,
				Detail: detail(map[string]any{"pragma": p.Token, "lines": len(p.Lines)})},
				where: report.Loc(c.path, p.Line), text: fmt.Sprintf("coverage ignored: %s (%d %s)", p.Token, len(p.Lines), plural(len(p.Lines), "line", "lines"))})
		}
	}
	return rows
}

func appendOnce(list []string, s string) []string {
	if contains(list, s) {
		return list
	}
	return append(list, s)
}

// across names both projects of a footprint finding whose test and
// dependency belong to different projects (design-monorepo §8.4): "only
// guard: packages/core clamp ← apps/web test/price.test.js", and adds
// "projects" (the dependency's, the test's) to its detail. Within one
// project the finding is unchanged.
func (j *judge) across(what, file, function, test string, finding any) (string, any) {
	testFile := j.caseFile(test)
	dep, own := stats.ProjectOf(file, j.d.projects), stats.ProjectOf(testFile, j.d.projects)
	if dep == own || testFile == "" {
		return what, finding
	}
	name := function
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	var d map[string]any
	if err := json.Unmarshal(detail(finding), &d); err != nil {
		panic(err) // detail is a JSON object of plain fields
	}
	d["projects"] = []string{dep, own}
	return fmt.Sprintf("%s: %s %s ← %s %s", what, dep, name, own, strings.TrimPrefix(testFile, own+"/")), d
}
