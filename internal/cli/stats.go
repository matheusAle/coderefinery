package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/change"
	"github.com/coderefinery-dev/coderefinery/internal/gate"
	"github.com/coderefinery-dev/coderefinery/internal/impact"
	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/stats"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

func init() {
	register(&command{name: "stats", usage: statsUsage, run: runStats, flags: []Flag{
		{Name: "by", Kind: Value}, {Name: "project", Kind: Value}, {Name: "suite", Kind: Value}, {Name: "base", Kind: Value},
		{Name: "changed", Kind: Bool}, {Name: "sort", Kind: Value}, {Name: "top", Kind: Value}}})
}

const statsUsage = `Usage: coderefinery stats [--by repo|project|suite|file|function] [--project DIR] [--suite PROJECT/SUITE]
                         [--base REF] [--changed] [--sort METRIC] [--top N] [path ...]

The numbers of the latest measured snapshot (the working tree's when measure stored it, else
the newest), read from the store: line and arm coverage, functions, CRAP max and offenders,
duplicate pairs, mutants by outcome with the mutation score and the kill rate, tests,
zero-kill, shadowed and flaky tests, suite seconds, and when each scope was last measured.
stats is read-only: it runs no tests and writes no snapshot, finding or history line
(measure --record is the only writer of history). A number whose layer is missing prints –
with a footnote naming the call that adds it, never 0.

Project, repository, file and function rows count the union over suites (a line covered or a
site killed when any suite did; e2e coverage apart); suite rows count each suite's own runs.

Flags:
  --by G             repo, project, suite, file or function (default: project, or repo for a
                     single-project repository; suite with --suite)
  --project DIR      that project's rows, or the files of it
  --suite P/S        that suite's own numbers (project dir, slash, suite name; a root project's
                     suite is its name); with --by file or function, rows from its own runs
  --base REF         add the baseline's numbers and the change (base and Δ): the snapshot the
                     gate picks (merge-base(HEAD, REF), else its newest stored ancestor)
  --changed          only the files and functions the change touched (and the projects,
                     suites holding them): since the baseline with --base, else since HEAD
  --sort METRIC      worst first by a metric, e.g. coverage, crap_max, survived, kill_rate
  --top N            print the first N rows (default: all; 40 for file and function; 0 = all)
  path ...           keep the numbers to these repo-relative files or directories
  --json             {"sections": {"stats": {"by", "numbers", "rows": [{"key", "metrics",
                     "not_judged", "base", "delta", "measured"}], "summary", "metrics", ...}}}

Exit status: 0 on success (stats never gates); 1 on a usage error, no store or no measured
snapshot in it.
`

func runStats(ctx context.Context, c *Context) int {
	usage := func(msg string) int { return fail(c.Stderr, &usageError{msg}, registry["stats"]) }
	by, byGiven := c.Flags["by"]
	if byGiven && !slices.Contains(stats.Bys, by) {
		return usage(fmt.Sprintf("--by %q: want %s", by, strings.Join(stats.Bys, ", ")))
	}
	suite := c.Flags["suite"]
	if suite != "" && (by == stats.ByRepo || by == stats.ByProject) {
		return usage("--suite takes --by suite, file or function")
	}
	sortBy := c.Flags["sort"]
	if _, ok := stats.DefOf(sortBy); sortBy != "" && !ok {
		var keys []string
		for _, d := range stats.Defs {
			keys = append(keys, d.Key)
		}
		return usage(fmt.Sprintf("--sort %q: want one of %s", sortBy, strings.Join(keys, ", ")))
	}
	top, topGiven, err := intFlag(c, "top", 0)
	if err != nil {
		return fail(c.Stderr, err, registry["stats"])
	}
	paths, err := repoPaths(c.Root, c.Positionals)
	if err != nil {
		return usage(err.Error())
	}
	if _, err := os.Stat(c.Store); errors.Is(err, os.ErrNotExist) {
		return fail(c.Stderr, fmt.Errorf("no store at %s: run coderefinery measure first", c.Store), nil)
	}
	s, err := store.Open(ctx, c.Root, store.Options{Tool: c.Env.Version, Path: c.Store})
	if err != nil {
		return fail(c.Stderr, err, nil)
	}
	defer s.Close()
	snap, ok, err := latest(ctx, s, c.Root)
	if err != nil {
		return fail(c.Stderr, err, nil)
	}
	if !ok {
		return fail(c.Stderr, errors.New("the store holds no measured snapshot: run coderefinery measure first"), nil)
	}
	sn, err := stats.Load(ctx, s, snap)
	if err != nil {
		return fail(c.Stderr, err, nil)
	}
	u, err := sn.Union(ctx, s)
	if err != nil {
		return fail(c.Stderr, err, nil)
	}
	if !byGiven {
		switch {
		case suite != "":
			by = stats.BySuite
		case len(u.Projects) > 1:
			by = stats.ByProject
		default:
			by = stats.ByRepo
		}
	}
	now := time.Now()
	o := stats.Options{By: by, Project: c.Flags["project"], Suite: suite, Paths: paths, Now: now}
	rep := &stats.Report{By: by, Numbers: "union", Project: o.Project, Suite: suite, Paths: nonNilStrings(paths), Changed: c.Flags["changed"] == "true",
		Metrics: stats.Applies(by), Notes: []string{}}
	if by == stats.BySuite || suite != "" {
		rep.Numbers = "suite"
	}
	rep.Suites = nonNilStrings(u.Suites)
	rep.E2E = e2eSuites(sn)
	if rep.Rows, err = stats.Rows(ctx, s, sn, o); err != nil {
		return fail(c.Stderr, err, nil)
	}
	summary, err := stats.Rows(ctx, s, sn, stats.Options{By: stats.ByRepo, Now: now})
	if err != nil {
		return fail(c.Stderr, err, nil)
	}
	rep.Summary = summary[0]
	since := "HEAD"
	if ref := c.Flags["base"]; ref != "" {
		b, mergeBase, err := impact.Baseline(ctx, s, c.Root, ref)
		if err != nil {
			return fail(c.Stderr, err, nil)
		}
		since = mergeBase
		gb := gate.Baseline{From: gate.FromStore, Ref: ref, MergeBase: mergeBase}
		rep.Baseline = &stats.Baseline{Ref: ref, MergeBase: mergeBase,
			Text: "baseline: none · no baseline snapshot in the store (store cache missing): merge base " + report.ShortHash(mergeBase)}
		if b != nil {
			since, gb.Commit, gb.Snapshot = b.Commit, b.Commit, b.Snap.ID
			rep.Baseline.Commit, rep.Baseline.Snapshot, rep.Baseline.Text = b.Commit, b.Snap.ID, gb.String()
			if rep.Rows, rep.Summary, err = compare(ctx, s, c.Root, b, o, rep.Rows, rep.Summary); err != nil {
				return fail(c.Stderr, err, nil)
			}
		}
	}
	if rep.Changed {
		ch, err := change.ReadChanges(c.Root, since)
		if err != nil {
			return fail(c.Stderr, err, nil)
		}
		rep.Rows = stats.Touched(rep.Rows, ch, by)
	}
	if by == stats.ByFunction && len(sn.Crap) == 0 {
		rep.Notes = append(rep.Notes, "function rows are assay's scored functions: run coderefinery assay")
	}
	if sortBy != "" {
		stats.Sort(rep.Rows, sortBy)
	}
	if !topGiven && (by == stats.ByFile || by == stats.ByFunction) && !c.JSON {
		top = 40
	}
	rep.Shown = len(rep.Rows)
	if top > 0 && top < rep.Shown {
		rep.Shown = top
	}
	if rep.Rows == nil {
		rep.Rows = []stats.Row{}
	}
	if c.JSON {
		rep.Rows = rep.Rows[:rep.Shown]
		doc := report.NewDoc("stats", report.SnapshotOf(snap))
		doc.Sections["stats"] = rep
		if err := doc.Write(c.Stdout); err != nil {
			return fail(c.Stderr, err, nil)
		}
		return report.ExitOK
	}
	stats.WriteText(c.Stdout, rep, report.ShortHash(snap.Commit)+" ("+stats.Age(int64(now.Sub(snap.Created).Seconds()))+")")
	return report.ExitOK
}

// compare adds the baseline snapshot's numbers to rows and the summary.
func compare(ctx context.Context, s *store.Store, root string, b *impact.Base, o stats.Options, rows []stats.Row,
	summary stats.Row) ([]stats.Row, stats.Row, error) {
	bsn, err := stats.Load(ctx, s, b.Snap)
	if err != nil {
		return nil, summary, err
	}
	ch, err := change.ReadChanges(root, b.Commit)
	if err != nil {
		return nil, summary, err
	}
	base, err := stats.Rows(ctx, s, bsn, o)
	if err != nil {
		return nil, summary, err
	}
	baseSummary, err := stats.Rows(ctx, s, bsn, stats.Options{By: stats.ByRepo, Now: o.Now})
	if err != nil {
		return nil, summary, err
	}
	return stats.Compare(rows, base, ch.Renames), stats.Compare([]stats.Row{summary}, baseSummary, nil)[0], nil
}

// latest is the snapshot stats reads: the working tree's when it holds
// complete runs, else the newest complete snapshot that does.
func latest(ctx context.Context, s *store.Store, root string) (store.Snapshot, bool, error) {
	has := func(snap store.Snapshot) (bool, error) {
		runs, err := s.Runs(ctx, snap.ID)
		return len(runs) > 0, err
	}
	if tree, err := measure.ReadTree(root); err == nil {
		if cur, ok, err := s.FindSnapshot(ctx, tree.Commit, tree.Hash); err != nil {
			return cur, false, err
		} else if ok {
			if yes, err := has(cur); err != nil || yes {
				return cur, yes, err
			}
		}
	}
	snaps, err := s.Snapshots(ctx)
	if err != nil {
		return store.Snapshot{}, false, err
	}
	for _, snap := range snaps {
		if !snap.Complete {
			continue
		}
		if yes, err := has(snap); err != nil || yes {
			return snap, yes, err
		}
	}
	return store.Snapshot{}, false, nil
}

// e2eSuites is the snapshot's e2e suites ("project suite"), sorted.
func e2eSuites(sn *stats.Snap) []string {
	out := []string{}
	for _, r := range sn.Runs {
		if l := stats.Label(r); r.Suite.Kind == store.KindE2E && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	slices.Sort(out)
	return out
}

// repoPaths is the positional paths relative to the root, slash-separated.
func repoPaths(root string, args []string) ([]string, error) {
	var out []string
	for _, a := range args {
		p := a
		if filepath.IsAbs(p) {
			rel, err := filepath.Rel(root, p)
			if err != nil || strings.HasPrefix(rel, "..") {
				return nil, fmt.Errorf("path %q is outside the root %s", a, root)
			}
			p = rel
		}
		p = filepath.ToSlash(filepath.Clean(p))
		if strings.HasPrefix(p, "../") || p == ".." {
			return nil, fmt.Errorf("path %q is outside the root %s", a, root)
		}
		out = append(out, p)
	}
	return out, nil
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
