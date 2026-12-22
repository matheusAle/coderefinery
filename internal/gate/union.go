package gate

// The merged gate (design-monorepo §9.2, §11.3, §13.3 G3, G5; design-cli
// §4.5): `store merge … --base REF --gate` judges the union of the suites
// a merge put into one head snapshot, the verdicts no single call can
// give.
//
//   - Metrics per project over the union of every suite (coverage of the
//     project's files by any suite that is not e2e; the kill rate of
//     the project's sites, a site killed when any suite killed it; CRAP and
//     duplicate counts of its files), then the repository's totals.
//   - The finding ratchet over every finding of the union (assay and
//     refine read the union, so a survivor another suite kills is no
//     finding), with no deferral: the merge is where deferred items end.
//   - The deferred items, each with its verdict: a survivor of one suite
//     in a function the baseline shows another suite covering (killed by a
//     suite, or surviving every suite), and an uncovered changed line of
//     one suite another suite covered in the baseline (covered by a suite
//     in the head, or by none).

import (
	"context"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/matheusAle/coderefinery/internal/assay"
	"github.com/matheusAle/coderefinery/internal/change"
	"github.com/matheusAle/coderefinery/internal/config"
	"github.com/matheusAle/coderefinery/internal/decisions"
	"github.com/matheusAle/coderefinery/internal/findings"
	"github.com/matheusAle/coderefinery/internal/history"
	"github.com/matheusAle/coderefinery/internal/refine"
	"github.com/matheusAle/coderefinery/internal/report"
	"github.com/matheusAle/coderefinery/internal/store"
)

// Repo is the scope name of the repository's totals.
const Repo = "repo"

// Scope is one project's union metrics, or the repository's (Repo).
type Scope struct {
	Project string           `json:"project"` // a project dir, or Repo
	Suites  []string         `json:"suites"`  // "project suite" of the union that are not e2e
	Rules   config.GateRules `json:"rules"`
	Metrics []Metric         `json:"metrics"`
}

// Deferred item kinds.
const (
	DeferredKindSurvivor = "survivor"
	DeferredKindLine     = "line"
)

// DeferredVerdict is an item a per-call gate deferred, judged over the
// union.
type DeferredVerdict struct {
	Kind    string `json:"kind"` // DeferredKindSurvivor or DeferredKindLine
	Project string `json:"project"`
	Suite   string `json:"suite"` // the suite whose call deferred it
	File    string `json:"file"`
	Line    int    `json:"line"`
	Mutant  string `json:"mutant,omitempty"` // "original → replacement" of a survivor
	Reason  string `json:"reason"`           // why the call deferred it: "covered by apps/web unit in the baseline"
	// By is the suites of the union that kill the survivor or cover the
	// line ("apps/web unit"); empty: none does.
	By []string `json:"by"`
	// Resolved: killed or covered by a suite of the union. An unresolved
	// survivor is a finding of the ratchet; an unresolved line counts
	// against its project's changed-lines rule.
	Resolved bool `json:"resolved"`
}

// UnionVerdict is a judged merge.
type UnionVerdict struct {
	Baseline Baseline          `json:"baseline"`
	Rules    config.GateRules  `json:"rules"` // the top level's: the ratchet's and the repository's
	Scopes   []Scope           `json:"scopes"`
	Ratchet  *Outcome          `json:"ratchet"`
	Pragmas  []Pragma          `json:"coverage_ignore"`
	Deferred []DeferredVerdict `json:"deferred"`
	Missing  []string          `json:"missing_layers"` // gates.require layers no suite of the union holds
	Exit     int               `json:"exit"`
}

// JudgeUnion assays and refines the merged head snapshot, then judges the
// union against the baseline (o.Project and o.Suite are unused).
func JudgeUnion(ctx context.Context, o Options) (*UnionVerdict, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Stderr == nil {
		o.Stderr = io.Discard
	}
	o.Project, o.Suite = "", ""
	rules, err := Resolve(o.Config.Gates, "", "", o.Overrides)
	if err != nil {
		return nil, err
	}
	if _, err := assay.Run(ctx, assay.Options{Root: o.Root, Config: o.Config, Tool: o.Tool, Store: o.Store, Now: o.Now,
		Stderr: o.Stderr}); err != nil {
		return nil, fmt.Errorf("gates: assay: %w", err)
	}
	if _, err := refine.Run(ctx, refine.Options{Root: o.Root, Config: o.Config, Tool: o.Tool, Store: o.Store, Now: o.Now,
		Stderr: o.Stderr}); err != nil {
		return nil, fmt.Errorf("gates: refine: %w", err)
	}
	s, err := store.Open(ctx, o.Root, store.Options{Tool: o.Tool, Now: o.Now, Path: o.Store})
	if err != nil {
		return nil, err
	}
	defer s.Close()
	j := &judgement{o: o, s: s, rules: rules, cov: map[int64]map[string]store.FileCoverage{}, fns: map[string][]span{}}
	if err := j.read(ctx); err != nil {
		return nil, err
	}
	u := &union{j: j}
	if u.head, err = readUnion(ctx, s, j.headRuns, j.changes); err != nil {
		return nil, err
	}
	if j.base != nil {
		if u.base, err = readUnion(ctx, s, j.baseRuns, nil); err != nil {
			return nil, err
		}
	}
	v := &UnionVerdict{Baseline: j.baseline, Rules: rules, Pragmas: j.pragmas(), Deferred: []DeferredVerdict{}, Missing: []string{}}
	if v.Ratchet, err = u.ratchet(ctx); err != nil {
		return nil, err
	}
	if v.Scopes, err = u.scopes(); err != nil {
		return nil, err
	}
	if v.Deferred, err = u.deferred(ctx); err != nil {
		return nil, err
	}
	for _, l := range rules.Require {
		if !slices.Contains(u.head.layers, l) {
			v.Missing = append(v.Missing, l)
		}
	}
	v.Exit = v.exit()
	return v, nil
}

// union is one JudgeUnion's state: the per-call judgement of the whole
// snapshot (project "", every path in scope) and both sides' unions.
type union struct {
	j    *judgement
	head unionSide
	base unionSide // empty without a baseline snapshot
}

// unionSide is one snapshot's union over its suites.
type unionSide struct {
	cov      map[string]*unionLines // by path: suites that are not e2e
	sites    []*unionSite           // one per mutation site
	suites   []string               // "project suite" of the coverage, results and mutants runs that are not e2e
	projects []string               // project dirs of every run
	layers   []string               // layers some usable run holds
}

// unionLines is one file's lines over the suites.
type unionLines struct {
	exec, hit store.Bits
	by        map[string]store.Bits // "project suite" -> its hit lines
}

// unionSite is one mutation site over the suites' mutants runs.
type unionSite struct {
	path, mutation string
	ref            string // its function (findings.Ref)
	line           int    // in the snapshot's tree when a run of it mutated the file
	own            bool   // line is the tree's
	killed, ran    bool
	killers        []string // "project suite" that killed it
}

func label(r store.Run) string { return r.Module.Dir + " " + r.Suite.Name }

// readUnion reads the union of a snapshot's usable runs (an error run is
// left out, as refine leaves it out). A run carried from an earlier tree
// counts where it still describes the snapshot's (store.Current): its
// coverage of a file the snapshot's own runs covered at another version
// is left out, as assay and refine leave it out, its mutants are the sites
// of the forms that did not change, and its rows of a file the tree
// deleted are left out (ch, the change since the carried tree; a renamed
// file's rows are the renamed path's; nil: the tree is the carried one).
func readUnion(ctx context.Context, s *store.Store, runs []store.Run, ch *change.Changes) (unionSide, error) {
	side := unionSide{cov: map[string]*unionLines{}}
	cur, err := currentTree(ctx, s, runs, ch)
	if err != nil {
		return side, err
	}
	at := map[string]*unionSite{}
	for _, r := range runs {
		if !slices.Contains(side.projects, r.Module.Dir) {
			side.projects = append(side.projects, r.Module.Dir)
		}
		if r.Status == store.RunError {
			continue
		}
		if !slices.Contains(side.layers, string(r.Key.Layer)) {
			side.layers = append(side.layers, string(r.Key.Layer))
		}
		e2e := r.Suite.Kind == store.KindE2E
		if !e2e && r.Key.Layer != store.Renders && !slices.Contains(side.suites, label(r)) {
			side.suites = append(side.suites, label(r))
		}
		switch {
		case r.Key.Layer == store.Coverage && !e2e:
			rows, err := s.Coverage(ctx, r.ID)
			if err != nil {
				return side, err
			}
			for _, c := range rows {
				path, ok := cur.Covered(r.Carried, c.Path, c.FileVersion)
				if !ok {
					continue
				}
				u := side.cov[path]
				if u == nil {
					u = &unionLines{by: map[string]store.Bits{}}
					side.cov[path] = u
				}
				u.exec, u.hit = store.Or(u.exec, c.Exec), store.Or(u.hit, c.Hit)
				u.by[label(r)] = store.Or(u.by[label(r)], c.Hit)
			}
		case r.Key.Layer == store.Mutants:
			if err := addSites(ctx, s, r, cur, at, &side.sites); err != nil {
				return side, err
			}
		}
	}
	sort.Strings(side.suites)
	sort.Strings(side.projects)
	sort.Strings(side.layers)
	return side, nil
}

// currentTree is the snapshot's tree as its runs measured it, following
// the change set (ch may be nil) for the paths of carried runs.
func currentTree(ctx context.Context, s *store.Store, runs []store.Run, ch *change.Changes) (*store.Current, error) {
	cur, err := s.CurrentVersions(ctx, runs)
	if err != nil {
		return nil, err
	}
	if ch != nil {
		cur.Follow(ch.Deleted, ch.Renames)
	}
	return cur, nil
}

// addSites adds a mutants run's sites of the tree to sites, once each
// (at: by store.SiteKey): a site is killed when any run killed it.
func addSites(ctx context.Context, s *store.Store, r store.Run, cur *store.Current, at map[string]*unionSite, sites *[]*unionSite) error {
	ms, err := s.Mutants(ctx, r.ID)
	if err != nil {
		return err
	}
	funcs, err := s.MutantFuncs(ctx, r.ID)
	if err != nil {
		return err
	}
	for _, m := range ms {
		f, ok := funcs[m.Func]
		if !ok {
			continue
		}
		if f, ok = cur.Site(r.Carried, f); !ok {
			continue
		}
		k := store.SiteKey(f, m)
		site := at[k]
		if site == nil {
			site = &unionSite{path: f.Path, ref: findings.Ref(f.Path, f.Namespace, f.Form), mutation: m.Original + " → " + m.Replacement}
			at[k] = site
			*sites = append(*sites, site)
		}
		if !site.own {
			site.line, site.own = m.Line, cur.Own(f)
		}
		site.ran = site.ran || m.Outcome != store.Uncovered
		if m.Outcome == store.Killed {
			site.killed = true
			if !slices.Contains(site.killers, label(r)) {
				site.killers = append(site.killers, label(r))
			}
		}
	}
	return nil
}

// numbers is the union's numbers of a project's files ("" every file):
// coverage, the kill rate (killed / (killed + survived)) and, when
// assayed, the CRAP and duplicate counts of its findings.
func (side unionSide) numbers(fs []findings.Finding, assayed bool, project string) map[string]float64 {
	out := map[string]float64{}
	exec, hit := 0, 0
	for p, u := range side.cov {
		if history.InProject(p, project) {
			exec, hit = exec+u.exec.Count(), hit+store.And(u.exec, u.hit).Count()
		}
	}
	if exec > 0 {
		out[history.MetricCoverage] = round1(100 * float64(hit) / float64(exec))
	}
	killed, judged := 0, 0
	for _, site := range side.sites {
		if !history.InProject(site.path, project) || !site.ran {
			continue
		}
		judged++
		if site.killed {
			killed++
		}
	}
	if judged > 0 {
		out[store.TotalKillRate] = round1(100 * float64(killed) / float64(judged))
	}
	if assayed {
		out[store.TotalCrapOver], out[store.TotalDupPairs] = 0, 0
		for _, f := range fs {
			if f.Over && (f.Kind == findings.Crap || f.Kind == findings.Dup) && history.InProject(f.File, project) {
				out[history.TotalKey(f.Kind)]++
			}
		}
	}
	return out
}

// scoresOf is each function's mutation counts (findings.Ref) over sites,
// the ratchet's per-function scores: a site counts once, killed when any
// suite killed it.
func scoresOf(sites []*unionSite) map[string]Score {
	out := map[string]Score{}
	for _, site := range sites {
		sc := out[site.ref]
		sc.Total++
		if site.killed {
			sc.Killed++
		}
		out[site.ref] = sc
	}
	return out
}

// ratchet classifies every finding of the union against the baseline's,
// with the union's per-function scores and no deferral.
func (u *union) ratchet(ctx context.Context) (*Outcome, error) {
	j := u.j
	head, err := ReadSide(ctx, j.s, j.head, j.changes)
	if err != nil {
		return nil, err
	}
	base := Side{}
	switch {
	case j.base == nil:
		base.NotJudged = notJudged("no baseline snapshot in the store (store cache missing)", GateSections...)
	default:
		if base, err = ReadSide(ctx, j.s, *j.base, nil); err != nil {
			return nil, err
		}
		if !j.assayed {
			base.NotJudged = append(base.NotJudged, notJudged("the baseline snapshot was never assayed", "crap", "dry", "jsx", "react")...)
		}
		if !j.refined {
			base.NotJudged = append(base.NotJudged, notJudged("the baseline snapshot was never refined", "gaps", "kills", "dups")...)
		}
	}
	set, err := decisions.Load(ctx, j.s, j.o.Now())
	if err != nil {
		return nil, err
	}
	th := j.o.Config.Thresholds
	o := Classify(Input{Base: base, Head: head, Changes: j.changes, Decisions: set, Rules: j.rules.Findings,
		Require: j.rules.Require, Lenient: true, Labels: DefaultLabels(th.Crap, th.Dry, th.JSX)})
	if j.base != nil {
		unjudged, err := unmutatedTests(ctx, j.s, j.baseRuns)
		if err != nil {
			return nil, err
		}
		firstJudgedTests(o, unjudged, j.changes, set)
	}
	return o, nil
}

// unmutatedTests is the test ids of a snapshot's suites that ran no
// mutants run there (refine leaves them out of the kills: "not judged"),
// each as stored and as read with its suite (" @<suite>", design-monorepo
// §7).
func unmutatedTests(ctx context.Context, s *store.Store, runs []store.Run) (map[string]bool, error) {
	mutated := map[string]bool{}
	for _, r := range runs {
		if r.Key.Layer == store.Mutants && r.Status != store.RunError {
			mutated[label(r)] = true
		}
	}
	out := map[string]bool{}
	for _, r := range runs {
		if r.Key.Layer != store.Results || mutated[label(r)] {
			continue
		}
		tests, err := s.Tests(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		for _, t := range tests {
			out[t.Key], out[store.TestIDWithSuite(t.Key, r.Suite.Name)] = true, true
		}
	}
	return out, nil
}

// firstJudgedTests reclassifies a new zero-kill or shadowed test whose
// suite ran no mutants in the baseline: the baseline never judged it, so
// it is newly judged (gates.findings.newly-judged), as a survivor of a
// function the baseline never mutated is, unless its test file changed.
func firstJudgedTests(o *Outcome, unjudged map[string]bool, changes *change.Changes, set *decisions.Set) {
	changed := false
	for i := range o.Entries {
		e := &o.Entries[i]
		if e.Class != findings.New || e.Kind != findings.ZeroKill && e.Kind != findings.Shadowed || !unjudged[e.Key.Subject()] ||
			e.Head != nil && inChangedCode(*e.Head, changes) {
			continue
		}
		e.Class, e.Note, e.Gates, e.Accepted = findings.NewlyJudged, "its suite ran no mutants on the base", false, nil
		finish(e, set, o.Rules)
		changed = true
	}
	if !changed {
		return
	}
	o.Regressions = 0
	for _, e := range o.Entries {
		if e.Gates {
			o.Regressions++
		}
	}
	sortEntries(o.Entries)
	if o.Regressions == 0 && o.Exit == report.ExitGate {
		o.Exit = report.ExitOK
		if blocks(o.NotJudged) {
			o.Exit = report.ExitNotJudged
		}
	}
}

// scopes judges each project's union metrics with its rules, then the
// repository's totals with the top level's; a single project is the
// repository and is judged once.
func (u *union) scopes() ([]Scope, error) {
	j := u.j
	projects := u.head.projects
	var out []Scope
	if len(projects) > 1 {
		for _, p := range projects {
			rules, err := Resolve(j.o.Config.Gates, p, "", j.o.Overrides)
			if err != nil {
				return nil, err
			}
			out = append(out, u.scope(p, p, rules))
		}
	}
	name, project, rules := Repo, "", j.rules
	if len(projects) == 1 {
		name, project = projects[0], projects[0]
		var err error
		if rules, err = Resolve(j.o.Config.Gates, project, "", j.o.Overrides); err != nil {
			return nil, err
		}
	}
	return append(out, u.scope(name, project, rules)), nil
}

// scope judges one scope's rules (project "": every file).
func (u *union) scope(name, project string, g config.GateRules) Scope {
	j := u.j
	sc := Scope{Project: name, Rules: g, Metrics: []Metric{}}
	for _, l := range u.head.suites {
		if project == "" || strings.HasPrefix(l, project+" ") {
			sc.Suites = append(sc.Suites, l)
		}
	}
	after := u.head.numbers(j.headFs, true, project)
	before, beforeWhy := map[string]float64{}, "no baseline snapshot in the store: the merge's no-drop needs it (history lines hold one suite's numbers, not the union's)"
	if j.base != nil {
		before = u.base.numbers(j.baseFs, j.assayed, project)
		beforeWhy = "the baseline snapshot has no %s of " + name
	}
	pct := []struct {
		gate, key, layer string
		rule             config.MetricGate
	}{{"coverage", history.MetricCoverage, string(store.Coverage), g.Coverage}, {KillRateGate, store.TotalKillRate, string(store.Mutants), g.Mutation}}
	for _, m := range pct {
		a, hasA := after[m.key]
		b, hasB := before[m.key]
		missing := !slices.Contains(u.head.layers, m.layer)
		if m.rule.NoDrop != nil && *m.rule.NoDrop {
			tol := opt(m.rule.Tolerance)
			r := Metric{Gate: m.gate, Rule: "no-drop", Limit: tol, layer: m.layer}
			r.judgeUnion(hasA, hasB, a, b, missing, beforeWhy, func() bool { return a >= round1(b-tol)-1e-9 })
			sc.Metrics = append(sc.Metrics, r)
		}
		if m.rule.Min != nil {
			r := Metric{Gate: m.gate, Rule: "min", Limit: *m.rule.Min, layer: m.layer}
			r.judgeUnion(hasA, true, a, 0, missing, "", func() bool { return a >= *m.rule.Min-1e-9 })
			sc.Metrics = append(sc.Metrics, r)
		}
		if m.rule.ChangedLines != nil {
			r := Metric{Gate: m.gate, Rule: "changed-lines", Limit: *m.rule.ChangedLines, layer: m.layer}
			if m.gate == "coverage" {
				r.Hit, r.Of = u.changedLines(project)
			} else {
				r.Hit, r.Of = u.changedSites(project)
			}
			switch {
			case missing:
				r.Status, r.Reason = NotJudged, "no merged suite stored "+m.layer
			case r.Of == 0:
				r.Status, r.Reason = Pass, "no changed executable line"
				if m.gate == KillRateGate {
					r.Reason = "no judged mutant on a changed line"
				}
			default:
				p := 100 * float64(r.Hit) / float64(r.Of)
				r.After, r.Status = &p, Pass
				if p < r.Limit-1e-9 {
					r.Status = Failed
				}
			}
			sc.Metrics = append(sc.Metrics, r)
		}
	}
	counts := []struct {
		gate, key string
		rule      config.CountGate
	}{{"crap", store.TotalCrapOver, g.Crap}, {"duplication", store.TotalDupPairs, g.Duplication}}
	for _, m := range counts {
		a, hasA := after[m.key]
		b, hasB := before[m.key]
		if m.rule.NoDrop != nil && *m.rule.NoDrop {
			tol := opt(m.rule.Tolerance)
			r := Metric{Gate: m.gate, Rule: "no-drop", Limit: tol}
			r.judgeUnion(hasA, hasB, a, b, false, beforeWhy, func() bool { return a <= b+tol+1e-9 })
			if m.gate == "crap" {
				r.layer = string(store.Coverage)
			}
			sc.Metrics = append(sc.Metrics, r)
		}
		if m.rule.Max != nil {
			r := Metric{Gate: m.gate, Rule: "max", Limit: float64(*m.rule.Max)}
			r.judgeUnion(hasA, true, a, 0, false, "", func() bool { return a <= float64(*m.rule.Max) })
			sc.Metrics = append(sc.Metrics, r)
		}
	}
	return sc
}

// judgeUnion is judge for a merged scope: missing says no merged suite
// stored the rule's layer.
func (r *Metric) judgeUnion(hasA, hasB bool, a, b float64, missing bool, beforeWhy string, ok func() bool) {
	if hasA {
		r.After = &a
	}
	if hasB && beforeWhy != "" {
		r.Before = &b
	}
	switch {
	case !hasA && missing:
		r.Status, r.Reason = NotJudged, "no merged suite stored "+r.layer
	case !hasA:
		r.Status, r.Reason = NotJudged, "the union has no "+r.Gate+" number"
	case !hasB:
		r.Status, r.Reason = NotJudged, strings.Replace(beforeWhy, "%s", r.Gate, 1)
	case ok():
		r.Status = Pass
	default:
		r.Status = Failed
	}
}

// changedLines counts the executable lines of the project's files the
// change added or edited and those any suite of the union ran.
func (u *union) changedLines(project string) (hit, of int) {
	for p, lines := range u.head.cov {
		f := u.j.changes.Changed(p)
		if f == nil || !history.InProject(p, project) {
			continue
		}
		for _, l := range lines.exec.Ints() {
			if f.Touches(l, l) {
				of++
				if lines.hit.Has(l) {
					hit++
				}
			}
		}
	}
	return hit, of
}

// changedSites counts the union's judged sites on changed lines of the
// project's files and the killed ones.
func (u *union) changedSites(project string) (hit, of int) {
	for _, site := range u.head.sites {
		f := u.j.changes.Changed(site.path)
		if !site.ran || f == nil || !history.InProject(site.path, project) || !f.Touches(site.line, site.line) {
			continue
		}
		of++
		if site.killed {
			hit++
		}
	}
	return hit, of
}

// deferred is every item a per-call gate of the union's suites deferred,
// with its verdict over the union. Deferral needs the baseline snapshot.
func (u *union) deferred(ctx context.Context) ([]DeferredVerdict, error) {
	out := []DeferredVerdict{}
	j := u.j
	if j.base == nil {
		return out, nil
	}
	for _, r := range j.headRuns {
		if r.Key.Suite == 0 || r.Suite.Kind == store.KindE2E || r.Status == store.RunError {
			continue
		}
		call := *j
		call.o.Project, call.o.Suite = r.Module.Dir, r.Suite.Name
		switch r.Key.Layer {
		case store.Mutants:
			items, err := u.deferredSurvivors(ctx, &call, r)
			if err != nil {
				return nil, err
			}
			out = append(out, items...)
		case store.Coverage:
			rules, err := Resolve(j.o.Config.Gates, r.Module.Dir, r.Suite.Name, j.o.Overrides)
			if err != nil {
				return nil, err
			}
			if rules.Coverage.ChangedLines == nil {
				continue // the call judged no changed line, so it deferred none
			}
			items, err := u.deferredLines(&call, r)
			if err != nil {
				return nil, err
			}
			out = append(out, items...)
		}
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].File != out[b].File {
			return out[a].File < out[b].File
		}
		return out[a].Line < out[b].Line
	})
	return out, nil
}

// deferredSurvivors are the survivors of a suite's mutants run in its
// project's functions that the baseline shows another suite covering and
// that are no survivor finding of the baseline (the call deferred only
// new ones).
func (u *union) deferredSurvivors(ctx context.Context, call *judgement, r store.Run) ([]DeferredVerdict, error) {
	old := map[findings.Key]bool{}
	for _, f := range call.baseFs {
		if f.Kind == findings.Survivor && f.Over {
			old[Rekey(f.Key, call.changes.Renames)] = true
		}
	}
	ms, err := call.s.Mutants(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	funcs, err := call.s.MutantFuncs(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	var out []DeferredVerdict
	for _, m := range ms {
		f, ok := funcs[m.Func]
		if !ok || m.Outcome != store.Survived || !call.inProject(f.Path) {
			continue
		}
		if old[findings.MutantKey(findings.Survivor, f.Path, f.Namespace, f.Form, m.Op, m.Original, m.Replacement, max(m.Nth-1, 0))] {
			continue
		}
		why := call.killableElsewhere(f.Path, f.StartLine, f.EndLine)
		if why == "" {
			continue
		}
		d := DeferredVerdict{Kind: DeferredKindSurvivor, Project: r.Module.Dir, Suite: r.Suite.Name, File: f.Path, Line: m.Line,
			Mutant: m.Original + " → " + m.Replacement, Reason: why, By: []string{}}
		for _, site := range u.head.sites {
			if site.path == f.Path && site.line == m.Line && site.mutation == d.Mutant && site.killed {
				d.By, d.Resolved = site.killers, true
				break
			}
		}
		out = append(out, d)
	}
	return out, nil
}

// deferredLines are the changed executable lines of a suite's project
// files its coverage run left unrun, in functions the baseline shows
// another suite covering.
func (u *union) deferredLines(call *judgement, r store.Run) ([]DeferredVerdict, error) {
	rows, err := call.coverage(r.ID)
	if err != nil {
		return nil, err
	}
	var out []DeferredVerdict
	for p, row := range rows {
		f := call.changes.Changed(p)
		if f == nil || !call.inProject(p) {
			continue
		}
		for _, l := range row.Exec.Ints() {
			if !f.Touches(l, l) || row.Hit.Has(l) {
				continue
			}
			fn, ok := call.functionAt(p, l)
			if !ok {
				continue
			}
			why := call.coveredElsewhere(p, fn.lo, fn.hi)
			if why == "" {
				continue
			}
			d := DeferredVerdict{Kind: DeferredKindLine, Project: r.Module.Dir, Suite: r.Suite.Name, File: p, Line: l, Reason: why, By: []string{}}
			if lines := u.head.cov[p]; lines != nil {
				for _, s := range sortedSuites(lines.by) {
					if lines.by[s].Has(l) {
						d.By = append(d.By, s)
					}
				}
			}
			d.Resolved = len(d.By) > 0
			out = append(out, d)
		}
	}
	return out, nil
}

func sortedSuites(m map[string]store.Bits) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// exit is 3 when a rule fails, else 4 when a required layer is missing or
// not judged, else 0.
func (v *UnionVerdict) exit() int {
	fails := v.Ratchet.Regressions > 0
	blocked := len(v.Missing) > 0 || v.Ratchet.Exit == report.ExitNotJudged
	for _, sc := range v.Scopes {
		for _, m := range sc.Metrics {
			fails = fails || m.Status == Failed
			blocked = blocked || m.Status == NotJudged && m.layer != "" && contains(v.Rules.Require, m.layer)
		}
	}
	for _, p := range v.Pragmas {
		fails = fails || p.Gates
	}
	switch {
	case fails:
		return report.ExitGate
	case blocked:
		return report.ExitNotJudged
	}
	return report.ExitOK
}

// WriteText prints the merged gates block: the verdict and baseline, the
// metric rules of each project and the repository, the ratchet's line,
// each deferred item's verdict, then the ratchet's tables.
func (v *UnionVerdict) WriteText(w io.Writer, verbose bool) {
	word := map[int]string{report.ExitOK: "PASS", report.ExitGate: "FAIL", report.ExitNotJudged: "NOT JUDGED"}[v.Exit]
	fmt.Fprintf(w, "gates: %s · store merge · %s\n", word, v.Baseline)
	tb := report.NewTable("", "", "", "", "")
	for _, sc := range v.Scopes {
		for _, m := range sc.Metrics {
			tb.Add("  "+sc.Project, m.Gate, m.value(), m.rule(), m.verdict())
		}
	}
	tb.Add("  findings", "", v.Ratchet.Summary(), "", ratchetWord(v.Ratchet))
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
		tb.Add("  coverage-ignore", "", fmt.Sprintf("%d %s on changed lines", len(v.Pragmas), plural(len(v.Pragmas), "pragma", "pragmas")),
			strings.Join(where, ", "), word)
	}
	for _, d := range v.Deferred {
		what := "uncovered line " + report.Loc(d.File, d.Line)
		if d.Kind == DeferredKindSurvivor {
			what = "survivor " + d.Mutant + " in " + report.Loc(d.File, d.Line)
		}
		verdict := "covered by " + strings.Join(d.By, ", ")
		switch {
		case d.Kind == DeferredKindSurvivor && d.Resolved:
			verdict = "killed by " + strings.Join(d.By, ", ")
		case d.Kind == DeferredKindSurvivor:
			verdict = "survives every suite: judged by the findings"
		case !d.Resolved:
			verdict = "no suite covers it: judged by changed-lines"
		}
		tb.Add("  deferred", d.Project+" "+d.Suite, what, "("+d.Reason+")", verdict)
	}
	for _, l := range v.Missing {
		tb.Add("  require", "", l+" not stored by any merged suite", "gates.require", "NOT JUDGED")
	}
	writeRows(w, tb)
	v.Ratchet.WriteTables(w, verbose)
}
