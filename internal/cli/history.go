package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/history"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

func init() {
	register(&command{name: "history", usage: historyUsage, run: runHistory, flags: []Flag{
		{Name: "limit", Kind: Value}, {Name: "metric", Kind: Value}, {Name: "since", Kind: Value}, {Name: "suite", Kind: Value}}})
}

const historyUsage = `Usage: coderefinery history [--limit N] [--metric NAME] [--since YYYY-MM-DD] [--suite PROJECT/SUITE]

How the project evolved: "measure --record" appends one line per (commit, project, suite)
to .coderefinery/history/<YYYY-MM>.jsonl (commit, tree, branch, tool version, measured
layers, the suite's metrics, the repository's totals: every metric "coderefinery stats"
prints, schema 4). Nothing else records. history folds them into one row per snapshot
(commit and tree), newest first: CRAP offenders, duplicate pairs, mutation score (killed /
all sites), kill rate (killed / (killed + survived)), survivors, zero-kill and shadowed
tests, tests, suite seconds; then the trend from the oldest row shown to the newest. The
files are the record (commit them; merge=union); the store indexes them.

Flags:
  --limit N          print at most N snapshots (default 20; 0 = all)
  --metric NAME      print one total per snapshot with its change: any metric stats prints
                     (coverage, arm_coverage, functions, crap_max, uncovered, flaky, ...),
                     e.g. crap_over, dup_pairs, mutation_score, survived, zero_kill, shadowed,
                     tests, suite_s
  --since DATE       only lines on or after DATE (YYYY-MM-DD, UTC)
  --suite P/S        one suite's own numbers (project dir, slash, suite name: apps/web/dom;
                     a root project is just the suite name) with its kill_rate; schema 1
                     lines drop out
  --json             {"sections": {"history": {"rows": [...], "lines": [...]}}}: the
                     folded rows and the lines they fold, newest first
`

func runHistory(ctx context.Context, c *Context) int {
	usage := func(msg string) int { return fail(c.Stderr, &usageError{msg}, registry["history"]) }
	if len(c.Positionals) > 0 {
		return usage(fmt.Sprintf("unexpected arguments %q", c.Positionals))
	}
	limit, given, err := intFlag(c, "limit", 0)
	if err != nil {
		return fail(c.Stderr, err, registry["history"])
	}
	if !given {
		limit = 20
	}
	since, ok := c.Flags["since"]
	if ok {
		if _, err := time.Parse(time.DateOnly, since); err != nil {
			return usage(fmt.Sprintf("--since %q: want YYYY-MM-DD", since))
		}
	}
	s, err := store.Open(ctx, c.Root, store.Options{Tool: c.Env.Version, Path: c.Store})
	if err != nil {
		return fail(c.Stderr, err, nil)
	}
	defer s.Close()
	all, err := s.History(ctx)
	if err != nil {
		return fail(c.Stderr, err, nil)
	}
	var lines []store.HistoryLine
	for _, l := range all {
		if l.At >= since {
			lines = append(lines, l)
		}
	}
	if spec := c.Flags["suite"]; spec != "" {
		lines = history.OfSuite(lines, spec)
	}
	rows := history.Fold(lines)
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	if c.JSON {
		return writeHistoryJSON(c, rows, lines)
	}
	if metric := c.Flags["metric"]; metric != "" {
		if err := history.WriteSeries(c.Stdout, rows, metric); err != nil {
			return fail(c.Stderr, err, nil)
		}
		return report.ExitOK
	}
	history.WriteTable(c.Stdout, rows)
	return report.ExitOK
}

// writeHistoryJSON prints the rows and the lines of the snapshots shown,
// newest first.
func writeHistoryJSON(c *Context, rows []history.Row, lines []store.HistoryLine) int {
	shown := map[[2]string]bool{}
	for _, r := range rows {
		shown[[2]string{r.Commit, r.Tree}] = true
	}
	out := []store.HistoryLine{}
	for i := len(lines) - 1; i >= 0; i-- {
		if shown[[2]string{lines[i].Commit, lines[i].Tree}] {
			out = append(out, lines[i])
		}
	}
	if rows == nil {
		rows = []history.Row{}
	}
	doc := report.NewDoc("history", nil)
	doc.Sections["history"] = map[string]any{"rows": rows, "lines": out}
	if err := doc.Write(c.Stdout); err != nil {
		return fail(c.Stderr, err, nil)
	}
	return report.ExitOK
}
