package stats

import (
	"context"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/change"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// Granularities of --by.
const (
	ByRepo     = "repo"
	ByProject  = "project"
	BySuite    = "suite"
	ByFile     = "file"
	ByFunction = "function"
)

// Bys is every granularity, coarse to fine.
var Bys = []string{ByRepo, ByProject, BySuite, ByFile, ByFunction}

// Options is what `coderefinery stats` asks of a snapshot.
type Options struct {
	By      string   // a granularity (Bys)
	Project string   // --project: that project's rows, or its files ("" every project)
	Suite   string   // --suite PROJECT/SUITE: that suite's rows; file and function rows from its own runs
	Paths   []string // positionals: repo-relative files or directories the numbers keep to
	Now     time.Time
}

// Row is one row of stats: a scope and its numbers.
type Row struct {
	Key       string             `json:"key"` // "repo", a project dir, "project suite", a path, a findings.Ref
	Project   string             `json:"project,omitempty"`
	Suite     string             `json:"suite,omitempty"`
	File      string             `json:"file,omitempty"`
	Namespace string             `json:"namespace,omitempty"`
	Function  string             `json:"function,omitempty"`
	Line      int                `json:"line,omitempty"`
	EndLine   int                `json:"end_line,omitempty"`
	Metrics   map[string]float64 `json:"metrics"`
	// NotJudged is why a metric of the row is absent: its layer was not
	// measured (the measure call, or the command, that adds it) or does not
	// reach the scope.
	NotJudged map[string]string  `json:"not_judged"`
	Base      map[string]float64 `json:"base,omitempty"`  // --base: the baseline snapshot's numbers
	Delta     map[string]float64 `json:"delta,omitempty"` // --base: metrics minus base, where both have it
	// BaseOnly: the scope is in the baseline only (a file or function the
	// change removed).
	BaseOnly bool      `json:"base_only,omitempty"`
	Measured *Measured `json:"measured,omitempty"`

	runs []store.Run // the runs Measured reads
}

// Measured is when a row's newest run was measured, and at which commit.
type Measured struct {
	Commit string `json:"commit"`
	At     string `json:"at"`    // RFC 3339 UTC
	AgeS   int64  `json:"age_s"` // seconds before the stats call
}

// Rows is the snapshot's rows for o, by key order.
func Rows(ctx context.Context, s *store.Store, sn *Snap, o Options) ([]Row, error) {
	keep := o.keep()
	var rows []Row
	switch o.By {
	case ByRepo:
		sc := Repo()
		if o.Project != "" || len(o.Paths) > 0 {
			sc.In = keep
			sc.Suites = func(r store.Run) bool { return o.Project == "" || r.Module.Dir == o.Project }
		}
		r, err := sn.row(ctx, s, Row{Key: ByRepo}, sc, report.Call{Project: o.Project})
		if err != nil {
			return nil, err
		}
		r.runs = sn.Runs
		rows = append(rows, r)
	case ByProject:
		u, err := sn.Union(ctx, s)
		if err != nil {
			return nil, err
		}
		for _, p := range u.Projects {
			if o.Project != "" && p != o.Project {
				continue
			}
			sc := Scope{In: func(path string) bool { return InProject(path, p) && keep(path) },
				Suites: func(r store.Run) bool { return r.Module.Dir == p }}
			r, err := sn.row(ctx, s, Row{Key: p, Project: p}, sc, report.Call{Project: p})
			if err != nil {
				return nil, err
			}
			r.runs = sn.runsOf(func(r store.Run) bool { return r.Module.Dir == p })
			rows = append(rows, r)
		}
	case BySuite:
		for _, su := range sn.suites() {
			if o.Project != "" && su.Project != o.Project || o.Suite != "" && su.Project+"/"+su.Suite != o.suiteSpec() {
				continue
			}
			t, err := sn.ownIn(ctx, s, su.Project, su.Suite, o.keepPaths())
			if err != nil {
				return nil, err
			}
			r := Row{Key: su.Project + " " + su.Suite, Project: su.Project, Suite: su.Suite, Metrics: t.Numbers()}
			r.NotJudged = sn.reasons(t, r.Metrics, report.Call{Project: su.Project, Suite: su.Suite}, BySuite)
			r.runs = sn.runsOf(func(r store.Run) bool { return OwnRun(r, su.Project, su.Suite) })
			rows = append(rows, r)
		}
	case ByFile, ByFunction:
		from := sn
		if o.Suite != "" {
			project, suite := SplitSuite(o.Suite)
			from = sn.only(func(r store.Run) bool { return OwnRun(r, project, suite) })
		}
		var err error
		if rows, err = from.fine(ctx, s, o, keep); err != nil {
			return nil, err
		}
	}
	if err := measured(ctx, s, rows, o.Now); err != nil {
		return nil, err
	}
	return rows, nil
}

// suiteSpec is --suite with a root project's suite as "./suite".
func (o Options) suiteSpec() string {
	p, su := SplitSuite(o.Suite)
	return p + "/" + su
}

// keep is whether a file is in the rows' reach: the --project dir and the
// positional paths.
func (o Options) keep() func(string) bool {
	paths := o.keepPaths()
	return func(path string) bool {
		return (o.Project == "" || InProject(path, o.Project)) && (paths == nil || paths(path))
	}
}

// keepPaths is the positional paths as a predicate (nil: none given).
func (o Options) keepPaths() func(string) bool {
	if len(o.Paths) == 0 {
		return nil
	}
	return func(path string) bool {
		return slices.ContainsFunc(o.Paths, func(p string) bool {
			p = strings.TrimSuffix(p, "/")
			return p == "." || p == "" || InProject(path, p)
		})
	}
}

// row fills r with the tally of sc and the reasons of what it lacks.
func (sn *Snap) row(ctx context.Context, s *store.Store, r Row, sc Scope, call report.Call) (Row, error) {
	t, err := sn.Tally(ctx, s, sc)
	if err != nil {
		return r, err
	}
	r.Metrics = t.Numbers()
	by := ByProject
	switch {
	case sc.Fn != nil:
		by = ByFunction
	case sc.Suites == nil:
		by = ByFile
	}
	r.NotJudged = sn.reasons(t, r.Metrics, call, by)
	return r, nil
}

// suiteOf is a (project, suite) of the snapshot.
type suiteOf struct{ Project, Suite string }

// suites is the snapshot's (project, suite) pairs, sorted.
func (sn *Snap) suites() []suiteOf {
	var out []suiteOf
	for _, r := range sn.Runs {
		su := suiteOf{r.Module.Dir, r.Suite.Name}
		if r.Key.Suite != 0 && !slices.Contains(out, su) {
			out = append(out, su)
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Project != out[b].Project {
			return out[a].Project < out[b].Project
		}
		return out[a].Suite < out[b].Suite
	})
	return out
}

func (sn *Snap) runsOf(keep func(store.Run) bool) []store.Run {
	var out []store.Run
	for _, r := range sn.Runs {
		if keep(r) {
			out = append(out, r)
		}
	}
	return out
}

// only is the snapshot narrowed to the runs keep accepts (its union read
// anew), with its findings and scored functions.
func (sn *Snap) only(keep func(store.Run) bool) *Snap {
	out := *sn
	out.Runs, out.union, out.tests = sn.runsOf(keep), nil, nil
	return &out
}

// fine is the file or function rows.
func (sn *Snap) fine(ctx context.Context, s *store.Store, o Options, keep func(string) bool) ([]Row, error) {
	u, err := sn.Union(ctx, s)
	if err != nil {
		return nil, err
	}
	var rows []Row
	if o.By == ByFunction {
		for _, c := range sn.Crap {
			if !keep(c.Path) {
				continue
			}
			fn := &Span{Path: c.Path, NS: c.NS, Name: c.Name, Lo: c.StartLine, Hi: c.EndLine}
			p := ProjectOf(c.Path, u.Projects)
			r, err := sn.row(ctx, s, Row{Key: fn.Ref(), Project: p, File: c.Path, Namespace: c.NS, Function: c.Name, Line: c.StartLine,
				EndLine: c.EndLine}, Scope{Fn: fn}, report.Call{Project: p})
			if err != nil {
				return nil, err
			}
			r.runs = sn.runsOf(func(r store.Run) bool { return r.Module.Dir == p })
			rows = append(rows, r)
		}
		return rows, nil
	}
	var paths []string
	add := func(p string) {
		if keep(p) && !slices.Contains(paths, p) {
			paths = append(paths, p)
		}
	}
	for p := range u.Cov {
		add(p)
	}
	for p := range u.E2E {
		add(p)
	}
	for _, site := range u.Sites {
		add(site.Path)
	}
	for _, c := range sn.Crap {
		add(c.Path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		p := ProjectOf(path, u.Projects)
		r, err := sn.row(ctx, s, Row{Key: path, Project: p, File: path}, Scope{In: func(f string) bool { return f == path }},
			report.Call{Project: p})
		if err != nil {
			return nil, err
		}
		r.runs = sn.runsOf(func(r store.Run) bool { return r.Module.Dir == p })
		rows = append(rows, r)
	}
	return rows, nil
}

// ownIn is Own's tally, its coverage, sites and assay numbers narrowed to
// paths when given.
func (sn *Snap) ownIn(ctx context.Context, s *store.Store, project, suite string, paths func(string) bool) (Tally, error) {
	if paths == nil {
		t, _, err := sn.own(ctx, s, project, suite)
		return t, err
	}
	narrow := sn.only(func(r store.Run) bool { return OwnRun(r, project, suite) })
	t, err := narrow.Tally(ctx, s, Scope{In: func(p string) bool { return InProject(p, project) && paths(p) },
		Suites: func(store.Run) bool { return true }})
	return t, err
}

// measured sets each row's Measured from its newest run.
func measured(ctx context.Context, s *store.Store, rows []Row, now time.Time) error {
	var ids []int64
	newest := make([]store.Run, len(rows))
	for i, r := range rows {
		for _, run := range r.runs {
			if run.Created.After(newest[i].Created) {
				newest[i] = run
			}
		}
		if newest[i].ID != 0 {
			ids = append(ids, newest[i].ID)
		}
	}
	commits, err := s.MeasuredIn(ctx, ids)
	if err != nil {
		return err
	}
	for i := range rows {
		run := newest[i]
		if run.ID == 0 {
			continue
		}
		rows[i].Measured = &Measured{Commit: commits[run.ID], At: run.Created.UTC().Format(time.RFC3339),
			AgeS: int64(now.Sub(run.Created).Seconds())}
	}
	return nil
}

// Hints for what a row lacks.
const (
	hintAssay   = "not assayed: run coderefinery assay"
	hintRescore = "assayed before scored functions were stored: run coderefinery assay"
	hintRefine  = "not refined: run coderefinery refine"
	hintNoArms  = "its coverage reports no branch arms (Go blocks, JaCoCo probes, llvm-cov regions or lines only)"
)

// applies is whether a metric has a meaning at a granularity: tests and
// suite numbers belong to suites, not to files or functions; a function's
// own count is one.
func applies(key, by string) bool {
	d, _ := DefOf(key)
	switch {
	case by == ByFile || by == ByFunction:
		return d.Layer != string(store.Results) && d.Layer != "refine" && !(by == ByFunction && key == Functions)
	case by == BySuite:
		return key != E2ECoverage
	}
	return true
}

// Applies is the metrics a granularity shows.
func Applies(by string) []Def {
	var out []Def
	for _, d := range Defs {
		if applies(d.Key, by) {
			out = append(out, d)
		}
	}
	return out
}

// reasons is why each metric that applies at by is absent from numbers.
func (sn *Snap) reasons(t Tally, numbers map[string]float64, call report.Call, by string) map[string]string {
	out := map[string]string{}
	coverage := ""
	switch {
	case !t.Covered || !sn.ran(store.Coverage, call):
		coverage = "no coverage layer: run " + call.Measure() + " without --no-coverage"
	case t.Exec == 0:
		coverage = "no suite's coverage names its files"
	}
	mutants := ""
	switch {
	case !t.Mutated || t.Mutants == 0 && !sn.ran(store.Mutants, call):
		mutants = "no mutants layer: run " + call.Measure("--mutants")
	case t.Mutants == 0:
		mutants = "no mutation site in it"
	}
	assay := ""
	if !t.Assayed {
		assay = hintAssay
	}
	scored := assay
	if t.Assayed && !t.Scored {
		scored = hintRescore
	}
	kills := ""
	switch {
	case !sn.Refined:
		kills = hintRefine
	case !sn.KillsJudged:
		kills = "refine did not judge the kills: " + sn.notJudged(findings.Refine, "kills")
	}
	lost := ""
	switch {
	case !sn.Refined:
		lost = hintRefine
	case !sn.mutated():
		lost = "no mutants layer: run " + call.Measure("--mutants")
	case sn.notJudged(findings.Refine, "gaps") != "":
		lost = "refine did not judge the gaps: " + sn.notJudged(findings.Refine, "gaps")
	case !sn.LostJudged:
		lost = "refine had no baseline: run coderefinery refine --base REF, or a gate"
	}
	for _, d := range Defs {
		if _, ok := numbers[d.Key]; ok || !applies(d.Key, by) {
			continue
		}
		why := ""
		switch d.Key {
		case Coverage:
			why = coverage
		case ArmCoverage:
			switch {
			case coverage != "":
				why = coverage
			case !t.Armed:
				why = hintNoArms
			default:
				why = "no branch arm in it"
			}
		case E2ECoverage:
			if sn.union != nil && len(sn.union.E2E) > 0 {
				why = "no e2e suite covers it"
			}
		case Functions:
			why = scored
		case CrapMax:
			switch {
			case scored != "":
				why = scored
			case t.Functions == 0:
				why = "no function in it"
			default:
				why = "CRAP needs the coverage of its functions"
				if coverage != "" {
					why += ": " + coverage
				}
			}
		case CrapOver, DupPairs:
			why = assay
		case KillRate:
			why = mutants
			if why == "" {
				why = "no site ran a test (every site uncovered)"
			}
		case Tests, Failed, Flaky, Seconds:
			why = "no results layer: run " + call.Measure()
		case LoggedErrors, LoggedWarnings, Swallowed:
			why = "no results layer: run " + call.Measure()
			if t.Ran {
				why = "results measured before log capture: run " + call.Measure()
			}
		case ZeroKill, Shadowed:
			why = kills
		case LostGuards:
			why = lost
		default:
			if d.Layer == string(store.Mutants) {
				why = mutants
			}
		}
		if why != "" {
			out[d.Key] = why
		}
	}
	return out
}

// ran is whether a usable run of the call's project (and suite, when it
// names one; any project when it names none) stored the layer: what a hint
// for the layer's absence is about.
func (sn *Snap) ran(l store.Layer, call report.Call) bool {
	return slices.ContainsFunc(sn.Runs, func(r store.Run) bool {
		return r.Key.Layer == l && r.Status != store.RunError && (call.Project == "" || r.Module.Dir == call.Project) &&
			(call.Suite == "" || r.Suite.Name == call.Suite)
	})
}

// Compare sets each head row's Base and Delta from the baseline's rows
// (keys of base paths moved through renames: base path -> head path) and
// appends the rows only the baseline has.
func Compare(head, base []Row, renames map[string]string) []Row {
	at := map[string]int{}
	for i, r := range head {
		at[r.Key] = i
	}
	for _, b := range base {
		if to, ok := renames[b.File]; ok && b.File != "" {
			b.Key = strings.Replace(b.Key, b.File, to, 1)
			b.File = to
		}
		i, ok := at[b.Key]
		if !ok {
			b.Base, b.Metrics, b.BaseOnly, b.NotJudged, b.Measured = b.Metrics, map[string]float64{}, true, map[string]string{}, nil
			head = append(head, b)
			continue
		}
		head[i].Base = b.Metrics
	}
	for i := range head {
		if head[i].Base == nil {
			head[i].Base = map[string]float64{}
		}
		head[i].Delta = map[string]float64{}
		for k, v := range head[i].Metrics {
			if was, ok := head[i].Base[k]; ok {
				head[i].Delta[k] = round4(v - was)
			}
		}
	}
	return head
}

// Touched keeps the rows the change set touched: files it changed (or
// deleted), functions with a changed line, and the projects, suites and
// repository that hold such a file.
func Touched(rows []Row, ch *change.Changes, by string) []Row {
	var files []string
	for p := range ch.Files {
		files = append(files, p)
	}
	for p := range ch.Deleted {
		files = append(files, p)
	}
	var out []Row
	for _, r := range rows {
		keep := false
		switch by {
		case ByFile:
			keep = ch.Changed(r.File) != nil || ch.Deleted[r.File]
		case ByFunction:
			f := ch.Changed(r.File)
			keep = f != nil && (r.BaseOnly || f.Touches(r.Line, r.EndLine)) || ch.Deleted[r.File]
		case ByRepo:
			keep = len(files) > 0
		default:
			keep = slices.ContainsFunc(files, func(p string) bool { return InProject(p, r.Project) })
		}
		if keep {
			out = append(out, r)
		}
	}
	return out
}

// Sort orders rows by a metric, worst first (Def.Better; a size, largest
// first), rows without it last, ties by key.
func Sort(rows []Row, key string) {
	d, _ := DefOf(key)
	sort.SliceStable(rows, func(a, b int) bool {
		va, oka := rows[a].Metrics[key]
		vb, okb := rows[b].Metrics[key]
		switch {
		case oka != okb:
			return oka
		case !oka || va == vb:
			return false
		case d.Better == "up":
			return va < vb
		}
		return va > vb
	})
}
