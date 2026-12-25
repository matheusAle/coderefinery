package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/refine"
	"github.com/coderefinery-dev/coderefinery/internal/report"
)

func init() {
	register(&command{name: "refine", usage: refineUsage, run: runRefine, flags: []Flag{
		{Name: "only", Kind: Value}, {Name: "group", Kind: Bool}, {Name: "changed", Kind: Bool}, {Name: "base", Kind: Value},
		{Name: "report-only", Kind: Bool}}})
}

const refineUsage = `Usage: coderefinery refine [flags] [path|filter ...]

Judge the tests from what coderefinery measure stored (it runs no test):

  gaps        surviving and uncovered mutants, lost guards (--base),
              untested branch arms                                       (coverage, mutants)
  kills       tests that kill no mutant, tests shadowed by the ones the
              suite keeps (greedy covering set over the kill matrix)     (results, mutants)
  footprints  re-tested dependency, only guard, same path, same
              assertion (advice)                                         (measure --per-test)
  dups        duplicated test functions (empty and disabled stubs skipped)
  levels      the same function killed at several test levels (advice)
  logs        logged errors: the errors, warnings and swallowed failures
              (unhandled rejections, caught panics, logged exceptions,
              leaks) passing tests logged, by signature, with their tests
              and source location                                        (results)

A section whose layer was not measured is "not judged", with the measure command that
would add it. Go fuzz seeds are one row per fuzz target; worker-unstable and flaky tests (they
fail in an unmutated mutation worker, or at random within a mutants run) are listed apart and left out of the math.
Findings are stored on the working tree's snapshot. Thresholds: refine.own-coverage,
refine.own-score, refine.same-path, thresholds.dry (--set KEY=VALUE).

Flags:
  --only S,...      sections to judge (default: all); a named section whose layer is
                    missing makes the exit 4, unless a gate finding already makes it 3
  --group           one row per parametrized test (cases fold onto their base)
  --changed         list only findings in added, modified or untracked files (a test
                    also when it kills a mutant in one); the math covers every test
  --base REF        the same for the files changed since the merge base with REF, and
                    judge lost guards against its stored baseline: a mutant the base
                    killed on a line no test runs now (listed whatever its file)
  --report-only     exit 0 even with findings

Exit status: 0 no unaccepted gate finding; 3 a survivor, a lost guard, a zero-kill or
shadowed test, a duplicated test pair, or a logged error or swallowed failure (a kind whose
gates.findings.<kind> is "warn", logged-warning by default, never makes it 3); 4 (when nothing
gates) a section named in --only or a gates.require layer was not judged.
`

func runRefine(ctx context.Context, c *Context) int {
	opts := refine.Options{Root: c.Root, Config: c.Config, Positionals: c.Positionals, Group: c.Flags["group"] == "true",
		Changed: c.Flags["changed"] == "true", ReportOnly: c.Flags["report-only"] == "true", Tool: c.Env.Version, Store: c.Store, Stderr: c.Stderr}
	if v, ok := c.Flags["base"]; ok {
		if v == "" {
			return fail(c.Stderr, &usageError{"--base needs a ref"}, registry["refine"])
		}
		if opts.Changed {
			return fail(c.Stderr, &usageError{"--changed and --base exclude each other"}, registry["refine"])
		}
		opts.Base = v
	}
	if v, ok := c.Flags["only"]; ok {
		opts.Only = map[string]bool{}
		for _, name := range strings.Split(v, ",") {
			name = strings.TrimSpace(name)
			if !known(name) {
				return fail(c.Stderr, &usageError{fmt.Sprintf("--only %s: want %s", name, strings.Join(refine.SectionNames, ","))}, registry["refine"])
			}
			opts.Only[name] = true
		}
	}
	res, err := refine.Run(ctx, opts)
	if err != nil {
		return fail(c.Stderr, err, nil)
	}
	for _, n := range res.Notes {
		fmt.Fprintln(c.Stderr, n)
	}
	if c.JSON {
		doc := report.NewDoc("refine", res.Snapshot)
		doc.Sections, doc.Findings, doc.NotJudged = res.Sections, res.Shown, res.NotJudged
		if err := doc.Write(c.Stdout); err != nil {
			return fail(c.Stderr, err, nil)
		}
		return res.Exit
	}
	report.Text{Header: report.Header("refine", res.Snapshot), Sections: res.Text, NotJudged: res.NotJudged, Quiet: c.Quiet}.Write(c.Stdout)
	return res.Exit
}

func known(name string) bool {
	for _, s := range refine.SectionNames {
		if s == name {
			return true
		}
	}
	return false
}
