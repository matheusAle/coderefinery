package refine

// The sections over the kill matrix, the coverage universe and the
// footprints: their findings, JSON data and text tables.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/branch"
	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testreport"
)

func detail(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err) // plain maps and structs of strings and numbers
	}
	return raw
}

// notJudged records a section the snapshot cannot judge and prints its heading.
func (j *judge) notJudged(name, title string) bool {
	l := j.lacks(name)
	if len(l) == 0 {
		return false
	}
	j.missing(name, l...)
	j.res.Text = append(j.res.Text, report.Section{Name: name, Title: title})
	return true
}

// ---- kills -----------------------------------------------------------------

// killRow is a kills row in JSON.
type killRow struct {
	ID            string   `json:"id"`
	File          string   `json:"file"`
	Level         string   `json:"level"`
	LevelInferred bool     `json:"level_inferred"`
	Kills         int      `json:"kills"`
	Unique        int      `json:"unique"`
	Fns           int      `json:"fns"`
	Runs          int      `json:"runs"` // functions its body executes (footprints); -1 when unknown
	Cases         int      `json:"cases"`
	InCover       bool     `json:"in_cover"`
	ShadowedBy    []string `json:"shadowed_by"`
	Copies        []string `json:"copies,omitempty"` // its ids in the project's other suites: one test to the math
	Flaky         bool     `json:"flaky"`
	Duration      *float64 `json:"duration"`
}

func levelText(r testreport.Row) string {
	if r.LevelInferred {
		return string(r.Level) + "~"
	}
	return string(r.Level)
}

func shadowText(r testreport.Row) string {
	switch {
	case r.Flaky:
		return "(flaky; left out)"
	case r.ZeroKill() && r.Runs >= 0:
		return fmt.Sprintf("(no kills; runs %d %s)", r.Runs, plural(r.Runs, "fn", "fns"))
	case r.ZeroKill():
		return "(no kills)"
	case len(r.ShadowedBy) == 0 && r.Kills == 0: // its copies in other suites kill
		return "(kills as " + strings.Join(r.Copies, ", ") + ")"
	case len(r.ShadowedBy) == 0:
		return "-"
	}
	shown := r.ShadowedBy
	if len(shown) > 2 {
		shown = shown[:2]
	}
	text := strings.Join(shown, ", ")
	if extra := len(r.ShadowedBy) - len(shown); extra > 0 {
		text += fmt.Sprintf(" +%d", extra)
	}
	return text
}

func (j *judge) kills() error {
	if j.notJudged(Kills, "Kills") {
		return nil
	}
	rows := append([]testreport.Row(nil), j.rows...)
	keys := map[string]findings.Key{}
	zero, shadowed := 0, 0
	data := []killRow{}
	for _, r := range rows {
		kr := killRow{ID: r.ID, File: r.File, Level: string(r.Level), LevelInferred: r.LevelInferred, Kills: r.Kills, Unique: r.Unique,
			Fns: r.Fns, Runs: r.Runs, Cases: r.Cases, InCover: r.InCover, ShadowedBy: append([]string{}, r.ShadowedBy...), Copies: r.Copies, Flaky: r.Flaky}
		if !math.IsInf(r.Duration, 1) {
			d := r.Duration
			kr.Duration = &d
		}
		data = append(data, kr)
		if !r.Offender() {
			continue
		}
		f := findings.Finding{File: r.File, Over: true}
		if r.ZeroKill() {
			zero++
			f.Key = findings.TestKey(findings.ZeroKill, r.ID)
			f.Detail = detail(map[string]any{"level": r.Level, "runs": r.Runs, "cases": r.Cases})
		} else {
			shadowed++
			f.Key = findings.TestKey(findings.Shadowed, r.ID)
			f.Detail = detail(map[string]any{"level": r.Level, "kills": r.Kills, "shadowed_by": r.ShadowedBy, "cases": r.Cases})
		}
		if err := j.add(f); err != nil {
			return err
		}
		keys[r.ID] = f.Key
	}
	// offenders first (by id), then the tests the suite keeps: most unique kills first
	sort.SliceStable(rows, func(a, b int) bool {
		x, y := rows[a], rows[b]
		if x.Flaky != y.Flaky {
			return !x.Flaky
		}
		if x.Offender() != y.Offender() {
			return x.Offender()
		}
		if x.Unique != y.Unique {
			return x.Unique > y.Unique
		}
		if x.Kills != y.Kills {
			return x.Kills > y.Kills
		}
		return x.ID < y.ID
	})
	tb := report.NewTable("ID", "Test", "Kills", "Unique", "Fns", "Level", "Shadowed by")
	for _, i := range []int{2, 3, 4} {
		tb.Columns[i].Right = true
	}
	for _, r := range rows {
		files := []string{j.testFile[r.ID]}
		for _, k := range r.KillIndices() {
			files = append(files, j.view.Mutants[k].File)
		}
		id := ""
		if k, ok := keys[r.ID]; ok {
			id = string(k.Short())
		}
		j.row(tb, "", files, id, r.ID, strconv.Itoa(r.Kills), strconv.Itoa(r.Unique), strconv.Itoa(r.Fns), levelText(r), shadowText(r))
		j.tableRows[tb][len(j.tableRows[tb])-1].finding = keys[r.ID] // narrowed by files, noted by key
	}
	killed, attributed := 0, 0
	for _, mu := range j.view.Mutants {
		if mu.Killed {
			killed++
			if len(mu.KilledBy) > 0 {
				attributed++
			}
		}
	}
	summary := fmt.Sprintf("%d %s, %d killed %s (%d attributed)", len(rows), plural(len(rows), "test", "tests"), killed,
		plural(killed, "mutant", "mutants"), attributed)
	if zero+shadowed > 0 {
		summary += fmt.Sprintf(" · %d %s nothing, %d shadowed", zero, plural(zero, "kills", "kill"), shadowed)
	}
	rowsKind := "case"
	if j.opts.Group {
		rowsKind = "test"
	}
	leftOut := map[string][]string{}
	for why, ids := range j.leftOut {
		leftOut[why] = ids
	}
	j.res.Sections[Kills] = map[string]any{"rows": rowsKind, "tests": data, "killed": killed, "attributed": attributed,
		"zero_kill": zero, "shadowed": shadowed, "unattributed": map[string]int{"timeout": j.view.Unattributed[store.SentinelTimeout],
			"memory": j.view.Unattributed[store.SentinelMemory], "build": j.view.Unattributed[store.SentinelBuild]}, "left_out": leftOut}
	sec := report.Section{Name: Kills, Title: "Kills", Summary: summary, Table: tb}
	if j.opts.Config.Mutants.Attribution == config.AttributionOwnProjectFirst {
		sec.Lines = append(sec.Lines, "mutants.attribution own-project-first: a test is credited only with its own project's mutants; "+
			"unique, shadowed and levels across projects are judged only under complete")
	}
	if line := j.scopeLine("unique, shadowed and levels"); line != "" {
		sec.Lines = append(sec.Lines, line)
	}
	j.res.Text = append(j.res.Text, sec)
	if t, m, b := j.view.Unattributed[store.SentinelTimeout], j.view.Unattributed[store.SentinelMemory], j.view.Unattributed[store.SentinelBuild]; t+m+b > 0 {
		line := fmt.Sprintf("refine: unattributed kills: %d <timeout>, %d <build>", t, b)
		if m > 0 {
			line += fmt.Sprintf(", %d <memory>", m)
		}
		j.res.Notes = append(j.res.Notes, line)
	}
	j.leftOutSection()
	return nil
}

// leftOutSection lists the tests left out of the math: worker-unstable
// (they fail in an unmutated mutation worker, so mutate credited them with
// nothing; docs/design-cli.md §6 bug 5), flaky (they failed at random within
// the mutants run: mutants.confirm-kills), failing, skipped. Fix them, do
// not delete them. Type-only tests are listed in their own section: not
// judged by mutation, nothing to fix.
func (j *judge) leftOutSection() {
	tb := report.NewTable("ID", "Test", "Left out")
	n := 0
	for _, why := range []string{unstableWhy, flakyWhy, "failing", "skipped"} {
		for _, id := range j.leftOut[why] {
			text := why
			switch why {
			case unstableWhy:
				text = "worker-unstable: fails in an unmutated mutation worker (" + firstLine(j.d.apart[id].Failure) + ")"
			case flakyWhy:
				text = "flaky: fails at random, credited with no kill (" + firstLine(j.d.apart[id].Failure) + ")"
			}
			j.row(tb, "", []string{j.caseFile(id)}, "", id, text)
			n++
		}
	}
	if n > 0 {
		j.res.Text = append(j.res.Text, report.Section{Name: "left-out", Title: "Left out of the math",
			Summary: fmt.Sprintf("%d %s; fix %s, do not delete %s", n, plural(n, "test", "tests"), plural(n, "it", "them"), plural(n, "it", "them")), Table: tb})
	}
	if e2e := j.leftOut[e2eWhy]; len(e2e) > 0 {
		tb := report.NewTable("ID", "Test", "Not judged")
		for _, id := range e2e {
			j.row(tb, "", []string{j.caseFile(id)}, "", id, "e2e suite: never mutated")
		}
		n := len(e2e)
		j.res.Text = append(j.res.Text, report.Section{Name: "e2e-tests", Title: "E2E tests",
			Summary: fmt.Sprintf("%d %s of e2e suites; never mutated, so kills cannot judge %s", n, plural(n, "test", "tests"),
				plural(n, "it", "them")), Table: tb})
	}
	if ids := j.leftOut[notMutatedWhy]; len(ids) > 0 {
		tb := report.NewTable("ID", "Test", "Not judged")
		suites := map[suiteRef]int{}
		for _, id := range ids {
			ref := j.d.noMutants[id]
			suites[ref]++
			j.row(tb, "", []string{j.caseFile(id)}, "", id, fmt.Sprintf("%s %s ran no mutants: coderefinery measure --project %s --suite %s --mutants -- <command>",
				ref.project, ref.suite, ref.project, ref.suite))
		}
		n := len(ids)
		j.res.Text = append(j.res.Text, report.Section{Name: notMutatedWhy, Title: "Tests of suites without mutants",
			Summary: fmt.Sprintf("%d %s of %d %s with no mutants run; not judged until they run (the command is yours: commands are never stored)",
				n, plural(n, "test", "tests"), len(suites), plural(len(suites), "suite", "suites")), Table: tb})
	}
	if ids := j.leftOut[crossOnlyWhy]; len(ids) > 0 {
		tb := report.NewTable("ID", "Test", "Not judged")
		for _, id := range ids {
			j.row(tb, "", []string{j.caseFile(id)}, "", id, "kills only other projects' mutants")
		}
		n := len(ids)
		j.res.Text = append(j.res.Text, report.Section{Name: crossOnlyWhy, Title: "Tests judged only across projects",
			Summary: fmt.Sprintf("%d %s %s only other projects' mutants; under mutants.attribution own-project-first kills across "+
				"projects are not judged (complete judges them)", n, plural(n, "test", "tests"), plural(n, "kills", "kill")), Table: tb})
	}
	j.scopedSection()
	if types := j.leftOut[typeOnlyWhy]; len(types) > 0 {
		tb := report.NewTable("ID", "Test", "Not judged")
		for _, id := range types {
			j.row(tb, "", []string{j.caseFile(id)}, "", id, "asserts types only")
		}
		n := len(types)
		j.res.Text = append(j.res.Text, report.Section{Name: typeOnlyWhy, Title: "Type-only tests",
			Summary: fmt.Sprintf("%d %s %s types only; mutation cannot judge %s (the type checker does)", n, plural(n, "test", "tests"),
				plural(n, "asserts", "assert"), plural(n, "it", "them")), Table: tb})
	}
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return report.Elide(line, 80)
}

// ---- levels ----------------------------------------------------------------

// withoutSetupCode drops the groups of setup code (footprint.Report.Setup,
// "file#namespace/name"): flask's get_debug_flag is killed by 434
// integration tests because every app construction runs it, so "keep the
// unit tests" says nothing about those tests (2026-11-09 re-benchmark).
func withoutSetupCode(groups []testreport.LevelGroup, fileOf map[string]string, setup []string) ([]testreport.LevelGroup, int) {
	if len(setup) == 0 {
		return groups, 0
	}
	set := map[string]bool{}
	for _, s := range setup {
		set[s] = true
	}
	var out []testreport.LevelGroup
	for _, g := range groups {
		name := strings.TrimPrefix(strings.TrimPrefix(g.Form, "defn-/"), "defn/")
		if set[findings.Ref(fileOf[g.Namespace+"\x00"+g.Form], g.Namespace, name)] {
			continue
		}
		out = append(out, g)
	}
	return out, len(groups) - len(out)
}

func (j *judge) levels() error {
	if j.notJudged(Levels, "Levels") {
		return nil
	}
	fileOf := map[string]string{}
	for _, mu := range j.view.Mutants {
		if k := mu.Namespace + "\x00" + mu.Form; fileOf[k] == "" {
			fileOf[k] = mu.File
		}
	}
	var setup []string
	if j.fp != nil {
		setup = j.fp.Setup
	}
	groups, dropped := withoutSetupCode(testreport.SameFunction(j.view, j.rows), fileOf, setup)
	if dropped > 0 {
		j.res.Notes = append(j.res.Notes, fmt.Sprintf("refine: levels: %d setup %s left out (fixtures run %s for most of %s tests)",
			dropped, plural(dropped, "function", "functions"), plural(dropped, "it", "them"), plural(dropped, "its", "their")))
	}
	tb := report.NewTable("ID", "Function", "Levels", "Advice")
	data := []map[string]any{}
	for _, g := range groups {
		file := fileOf[g.Namespace+"\x00"+g.Form]
		var parts []string
		byLevel := map[string][]string{}
		for _, l := range []testreport.Level{testreport.Unit, testreport.Integration, testreport.API, testreport.E2E} {
			ids, ok := g.ByLevel[l]
			if !ok {
				continue
			}
			byLevel[string(l)] = ids
			names := []string{}
			for _, id := range ids[:min(2, len(ids))] {
				names = append(names, leaf(id))
			}
			text := strings.Join(names, ", ")
			if len(ids) > 2 {
				text += fmt.Sprintf(" +%d", len(ids)-2)
			}
			parts = append(parts, fmt.Sprintf("%s %d (%s)", l, g.KillsAt[l], text))
		}
		advice := fmt.Sprintf("keep %s; %s adds no kills here", g.Lower, g.Higher)
		if g.Extra > 0 {
			advice = fmt.Sprintf("keep both; %s kills %d here that %s tests miss: push a %s test down", g.Higher, g.Extra, g.Lower, g.Lower)
		}
		f := findings.Finding{Key: findings.AdviceKey(findings.Level, findings.Ref(file, g.Namespace, g.Form)), File: file, Over: true,
			Detail: detail(map[string]any{"namespace": g.Namespace, "form": g.Form, "by_level": byLevel, "recommendation": g.Recommendation(),
				"extra": g.Extra})}
		if err := j.add(f); err != nil {
			return err
		}
		for _, ids := range byLevel {
			j.extraFiles[f.Key] = append(j.extraFiles[f.Key], j.filesOfTests(ids)...)
		}
		j.row(tb, f.Key, nil, string(f.Key.Short()), g.Namespace+" "+g.Form, strings.Join(parts, " · "), advice)
		data = append(data, map[string]any{"key": f.Key, "namespace": g.Namespace, "form": g.Form, "recommendation": g.Recommendation()})
	}
	summary := "none"
	if len(groups) > 0 {
		summary = fmt.Sprintf("%d %s tested at several levels", len(groups), plural(len(groups), "function", "functions"))
	}
	j.res.Sections[Levels] = map[string]any{"functions": len(groups), "groups": data}
	j.res.Text = append(j.res.Text, report.Section{Name: Levels, Title: "Same function, different levels", Summary: summary, Table: tb})
	return nil
}

func (j *judge) filesOfTests(ids []string) []string {
	var out []string
	for _, id := range ids {
		if f := j.testFile[id]; f != "" {
			out = append(out, f)
		}
	}
	return out
}

// leaf is a test id's last "::" part.
func leaf(id string) string {
	if i := strings.LastIndex(id, "::"); i >= 0 {
		return id[i+2:]
	}
	return id
}

// ---- gaps ------------------------------------------------------------------

func (j *judge) gaps() error {
	lacks := j.lacks(Gaps)
	if len(lacks) == len(needs[Gaps]) {
		j.notJudged(Gaps, "Gaps")
		return nil
	}
	if len(lacks) > 0 {
		j.missing(Gaps, lacks...)
	}
	tb := report.NewTable("ID", "Where", "Function", "Gap")
	survived, uncovered, lost, arms := 0, 0, 0, 0
	var rows []gapRow
	if j.d.has[store.Mutants] {
		cov := j.coveringTests()
		ord := map[string]int{}
		ms := append([]mutant(nil), j.d.mutants...)
		sort.SliceStable(ms, func(a, b int) bool {
			if ms[a].Path != ms[b].Path {
				return ms[a].Path < ms[b].Path
			}
			return ms[a].StartByte < ms[b].StartByte
		})
		for _, mu := range ms {
			id := strings.Join([]string{mu.Path, mu.Namespace, mu.Form, mu.Op, mu.Original, mu.Replacement}, "\x00")
			n := ord[id]
			ord[id]++
			if mu.Nth > 0 { // numbered over every site, not just those this run stored
				n = mu.Nth - 1
			}
			var kind findings.Kind
			kill := j.lost[mu.key]
			switch {
			case mu.Outcome == store.Survived:
				kind = findings.Survivor
				survived++
			case mu.Outcome == store.Uncovered && kill != nil:
				kind = findings.LostGuard
				lost++
			case mu.Outcome == store.Uncovered:
				kind = findings.Uncovered
				uncovered++
			default:
				continue
			}
			d := map[string]any{"function": mu.Namespace + "/" + mu.Name, "op": mu.Op, "original": mu.Original,
				"replacement": mu.Replacement, "label": mu.Label}
			r := gapRow{where: report.Loc(mu.Path, mu.Line), fn: mu.Namespace + "/" + mu.Name, text: "survived: " + change(mu)}
			switch kind {
			case findings.Survivor:
				ids, ok := cov.of(mu.Path, mu.Line)
				h := hint(mu)
				d["covered_by"], d["hint"] = ids, h // covered_by null: no footprint names the file
				r.notes = []string{coveringText(ids, ok, mu.Line), "hint: " + h}
			case findings.LostGuard:
				ids, _ := cov.of(mu.Path, mu.Line)
				h := hint(mu)
				d["killed_by"], d["covered_by"], d["hint"] = kill.Tests, ids, h
				r.text = lostText(mu, kill.Tests)
				if len(ids) > 0 { // a per-test footprint runs the line though no coverage run did
					r.notes = append(r.notes, coveringText(ids, true, mu.Line))
				}
				r.notes = append(r.notes, "hint: "+h)
			default:
				r.text = "uncovered: " + change(mu) + " · line never executed"
			}
			r.f = findings.Finding{Key: findings.MutantKey(kind, mu.Path, mu.Namespace, mu.Form, mu.Op, mu.Original, mu.Replacement, n),
				File: mu.Path, Line: mu.Line, Over: true, Detail: detail(d)}
			rows = append(rows, r)
		}
	}
	gran := map[string]string{}
	e2eOnly, depOnly, ignores := 0, 0, 0
	if j.d.has[store.Coverage] {
		for _, a := range j.untestedArms(gran) {
			arms++
			rows = append(rows, a.row())
		}
		var cross []gapRow
		cross, e2eOnly, depOnly = j.crossRows()
		pragmas := j.ignoreRows()
		ignores = len(pragmas)
		rows = append(append(rows, cross...), pragmas...)
	}
	for _, r := range rows {
		if err := j.add(r.f); err != nil {
			return err
		}
	}
	// gate first (survivors, lost guards), then advice; by file and line within each
	sort.SliceStable(rows, func(a, b int) bool {
		x, y := rows[a].f, rows[b].f
		if gx, gy := x.Key.Kind().Severity() == findings.Gate, y.Key.Kind().Severity() == findings.Gate; gx != gy {
			return gx
		}
		if x.File != y.File {
			return x.File < y.File
		}
		return x.Line < y.Line
	})
	for _, r := range rows {
		j.row(tb, r.f.Key, nil, string(r.f.Key.Short()), r.where, r.fn, r.text)
		if len(r.notes) > 0 {
			tb.Note(r.notes...)
		}
	}
	var parts []string
	if j.d.has[store.Mutants] {
		parts = append(parts, fmt.Sprintf("%d %s", survived, plural(survived, "survivor", "survivors")))
		if lost > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", lost, plural(lost, "lost guard", "lost guards")))
		}
		parts = append(parts, fmt.Sprintf("%d uncovered", uncovered))
	}
	if j.d.has[store.Coverage] {
		parts = append(parts, fmt.Sprintf("%d untested %s (%s)", arms, plural(arms, "arm", "arms"), granText(gran)))
		for _, c := range []struct {
			n    int
			what string
		}{{e2eOnly, "only covered by e2e"}, {depOnly, "tested by dependents only"}, {ignores, "coverage-ignore " + plural(ignores, "pragma", "pragmas")}} {
			if c.n > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", c.n, c.what))
			}
		}
	}
	j.res.Sections[Gaps] = map[string]any{"survived": survived, "lost_guards": lost, "uncovered": uncovered, "arms": arms, "granularity": gran,
		"e2e_only": e2eOnly, "dependents_only": depOnly, "coverage_ignore": ignores}
	sec := report.Section{Name: Gaps, Title: "Gaps", Summary: strings.Join(parts, ", "), Table: tb}
	if survived > 0 {
		sec.Lines = []string{equivalentNote}
	}
	if lost > 0 {
		sec.Lines = append(sec.Lines, lostNote)
	}
	j.res.Text = append(j.res.Text, sec)
	return nil
}

// equivalentNote closes a gaps section with survivors: a mutant no test can
// tell apart from the code is recorded with decide, not chased with tests.
const equivalentNote = `equivalent mutant (no test can observe the change): coderefinery decide accept ID --why "equivalent: <reason>"`

func change(mu mutant) string {
	if mu.Label != "" {
		return mu.Label
	}
	if mu.Replacement == "" {
		return "delete " + oneLine(mu.Original)
	}
	return oneLine(mu.Original) + " -> " + oneLine(mu.Replacement)
}

func oneLine(s string) string { return report.Elide(strings.Join(strings.Fields(s), " "), 40) }

func granText(g map[string]string) string {
	var parts []string
	for l, v := range g {
		parts = append(parts, l+" "+v)
	}
	sort.Strings(parts)
	if len(parts) == 0 {
		return "no units"
	}
	return strings.Join(parts, ", ")
}

// untested is one arm no test executed, of a branch point some test reached.
// A branch-count branch point (JaCoCo) is one row for all its missed branches:
// missed of of.
type untested struct {
	arm        footprint.Arm
	unit       store.Unit
	n          int
	missed, of int
}

// gapRow is one gaps finding and its table cells.
type gapRow struct {
	f               findings.Finding
	where, fn, text string
	notes           []string // lines under the row: a survivor's covering tests and hint
}

func (u untested) row() (r gapRow) {
	a := u.arm
	subject := a.File + "#" + a.Function + "#" + a.BranchPoint + "#" + a.Arm + "#" + strconv.Itoa(u.n)
	r.f = findings.Finding{Key: findings.AdviceKey(findings.Arm, subject), File: a.File, Line: a.Line, Over: true,
		Detail: detail(map[string]any{"function": a.Function, "decision": a.BranchPoint, "arm": a.Arm, "granularity": a.Granularity, "unit": a.Unit})}
	r.where, r.fn = report.Loc(a.File, a.Line), a.Function
	r.text = a.BranchPoint + " · " + armText(a, u.unit)
	if a.Arm == footprint.ArmCounted {
		r.text = fmt.Sprintf("%s · %d of %d branches never taken", a.BranchPoint, u.missed, u.of)
	}
	return r
}

// armText is design-tests §6's text per granularity (block and region are
// never called a branch).
func armText(a footprint.Arm, u store.Unit) string {
	switch a.Granularity {
	case footprint.GranBlock:
		if u.EndLine > u.Line {
			return fmt.Sprintf("block %d-%d never executed", u.Line, u.EndLine)
		}
		return fmt.Sprintf("block %d never executed", u.Line)
	case footprint.GranRegion:
		return fmt.Sprintf("region %d:%d-%d:%d never executed", u.Line, u.Column, u.EndLine, u.EndColumn)
	}
	return branch.ArmText(branch.Arm{Label: a.Arm})
}

// untestedArms is every unit of the coverage layer located on a branch point
// arm that no test executed, when another arm of the same branch point ran
// (only executed branch points are reported; a branch point on a line that never
// ran is plain uncovered code).
func (j *judge) untestedArms(gran map[string]string) []untested {
	var out []untested
	byLang := map[string][]fileCov{}
	for _, c := range j.d.coverage {
		byLang[c.lang] = append(byLang[c.lang], c)
	}
	langs := make([]string, 0, len(byLang))
	for l := range byLang {
		langs = append(langs, l)
	}
	sort.Strings(langs)
	for _, lang := range langs {
		doc := &footprint.Doc{Language: lang, Files: map[string]*footprint.File{}, Tests: map[string]*footprint.Test{}}
		run := &footprint.Test{Covered: map[string]*footprint.Covered{}}
		doc.Tests["coverage"] = run
		units := map[string]map[string]store.Unit{}
		for _, c := range byLang[lang] {
			if len(c.units) == 0 {
				continue
			}
			f := &footprint.File{Granularity: c.gran, Lines: c.exec.Ints()}
			units[c.path] = map[string]store.Unit{}
			cov := &footprint.Covered{}
			for _, u := range c.units {
				f.Units = append(f.Units, footprint.Unit{ID: u.UID, Kind: u.Kind, Line: u.Line, Column: u.Column, EndLine: u.EndLine,
					EndColumn: u.EndColumn, To: u.To, Arm: u.Arm, Of: u.Of, Type: u.Type})
				units[c.path][u.UID] = u
				if c.taken.Has(u.Ord) {
					cov.Units = append(cov.Units, u.UID)
				}
			}
			doc.Files[c.path] = f
			run.Covered[c.path] = cov
			gran[lang] = joinGran(gran[lang], c.gran)
		}
		all := footprint.Arms(j.root, []*footprint.Doc{doc})
		reached := map[string]bool{}
		branchPoint := func(a footprint.Arm) string { return a.File + "\x00" + a.Function + "\x00" + a.BranchPoint }
		for _, a := range all {
			if a.BranchPoint != "" && len(a.Tests) > 0 {
				reached[branchPoint(a)] = true
			}
		}
		ord := map[string]int{}
		counted := map[string]int{} // branch-count branch point -> its row in out
		for _, a := range all {
			if a.BranchPoint == "" || len(a.Tests) > 0 || !reached[branchPoint(a)] {
				continue
			}
			k := branchPoint(a) + "\x00" + a.Arm
			if a.Arm == footprint.ArmCounted {
				if i, ok := counted[k]; ok {
					out[i].missed++
					continue
				}
				counted[k] = len(out)
				out = append(out, untested{arm: a, unit: units[a.File][a.Unit], missed: 1, of: units[a.File][a.Unit].Of})
				continue
			}
			out = append(out, untested{arm: a, unit: units[a.File][a.Unit], n: ord[k]})
			ord[k]++
		}
	}
	return out
}

func joinGran(have, add string) string {
	if have == "" || have == add {
		return add
	}
	parts := strings.Split(have, "+")
	for _, p := range parts {
		if p == add {
			return have
		}
	}
	parts = append(parts, add)
	sort.Strings(parts)
	return strings.Join(parts, "+")
}

// ---- footprints ------------------------------------------------------------

func (j *judge) footprints() error {
	lacks := j.lacks(Footprints)
	if j.d == nil || !j.d.has[store.Footprints] {
		j.notJudged(Footprints, "Footprints")
		return nil
	}
	if len(lacks) > 0 { // footprints without mutants: only same assertion can be judged
		j.missing(Footprints, lacks...)
	}
	rep := j.fp
	if rep == nil {
		in := footprint.Input{Root: j.root, Docs: j.d.docs, Cases: []footprint.Case{}, Kills: map[string][]int{},
			Thresholds: footprint.Thresholds{OwnCoverage: j.opts.Config.Refine.OwnCoverage, OwnScore: j.opts.Config.Refine.OwnScore,
				SamePath: j.opts.Config.Refine.SamePath}}
		for _, t := range j.d.tests {
			if t.Status == store.TestPass && !t.Flaky && j.d.apart[t.Key].Key == "" {
				in.Cases = append(in.Cases, footprint.Case{ID: t.Key, Base: t.Base, File: t.File, Suite: t.Suite, Name: t.Name})
			}
		}
		rep = footprint.Analyze(in)
	}
	tb := report.NewTable("ID", "Finding", "Detail")
	add := func(key findings.Key, file string, tests []string, what string, line string, d any) error {
		f := findings.Finding{Key: key, File: file, Over: true, Detail: detail(d)}
		if err := j.add(f); err != nil {
			return err
		}
		j.extraFiles[key] = append(j.extraFiles[key], j.caseFiles(tests)...)
		j.row(tb, key, nil, string(key.Short()), what, line)
		return nil
	}
	for _, f := range rep.Retested {
		what, d := j.across("re-tested dependency", f.File, f.Function, f.Test, f)
		if err := add(findings.AdviceKey(findings.Retested, f.Test+"|"+f.File+"#"+f.Function), f.File, []string{f.Test},
			what, f.Line(), d); err != nil {
			return err
		}
	}
	for _, f := range rep.OnlyGuard {
		what, d := j.across("only guard", f.File, f.Function, f.Test, f)
		if err := add(findings.AdviceKey(findings.OnlyGuard, f.Test+"|"+f.File+"#"+f.Function), f.File, []string{f.Test},
			what, f.Line(), d); err != nil {
			return err
		}
	}
	for _, f := range rep.SamePath {
		a, b := f.A, f.B
		if b < a {
			a, b = b, a
		}
		if err := add(findings.AdviceKey(findings.SamePath, a+"|"+b), j.caseFile(f.A), []string{f.A, f.B}, "same path", f.Line(), f); err != nil {
			return err
		}
	}
	for _, f := range rep.SameAssertion {
		sum := sha256.Sum256([]byte(f.Fingerprint))
		target := ""
		if len(f.Targets) > 0 {
			target = f.Targets[0]
		}
		var tests []string
		file := ""
		for _, s := range f.Sites {
			tests = append(tests, s.Test)
			if file == "" {
				file = s.File
			}
		}
		if err := add(findings.AdviceKey(findings.SameAssertion, target+"#"+hex.EncodeToString(sum[:4])), file, tests, "same assertion",
			f.Line(), f); err != nil {
			return err
		}
	}
	summary := fmt.Sprintf("%s: %d %s, %d %s", rep.GranularityText(), rep.Tests, plural(rep.Tests, "test", "tests"), rep.Findings(),
		plural(rep.Findings(), "finding", "findings"))
	j.res.Sections[Footprints] = map[string]any{"granularity": rep.Granularity, "tests": rep.Tests, "thresholds": map[string]float64{
		"own-coverage": rep.Thresholds.OwnCoverage, "own-score": rep.Thresholds.OwnScore, "same-path": rep.Thresholds.SamePath},
		"retested": len(rep.Retested), "only_guard": len(rep.OnlyGuard), "same_path": len(rep.SamePath), "same_assertion": len(rep.SameAssertion), "setup_code": rep.Setup}
	sec := report.Section{Name: Footprints, Title: "Footprints", Summary: summary, Table: tb}
	if j.d.has[store.Mutants] {
		if line := j.scopeLine("re-tested dependency and only guard"); line != "" {
			sec.Lines = append(sec.Lines, line)
		}
	}
	j.res.Text = append(j.res.Text, sec)
	return nil
}

func (j *judge) caseFile(id string) string {
	if f := j.testFile[id]; f != "" {
		return f
	}
	for _, t := range j.d.tests {
		if t.Key == id {
			if t.File != "" {
				return t.File
			}
			return t.Locator
		}
	}
	return ""
}

func (j *judge) caseFiles(ids []string) []string {
	var out []string
	for _, id := range ids {
		if f := j.caseFile(id); f != "" {
			out = append(out, f)
		}
	}
	return out
}
