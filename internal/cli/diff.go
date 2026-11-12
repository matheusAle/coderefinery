package cli

import (
	"context"
	"errors"

	"github.com/matheusAle/coderefinery/internal/diff"
)

func init() {
	register(&command{name: "diff", usage: diffUsage, run: runDiff, flags: []Flag{
		{Name: "base", Kind: Value}, {Name: "base-bundle", Kind: Value}, {Name: "no-measure", Kind: Bool},
		{Name: "report-only", Kind: Bool}}})
}

const diffUsage = `Usage: coderefinery diff [--base REF] [--base-bundle FILE|URL] [--no-measure] [--report-only]

The ratchet: compare the working tree with its base (the merge base of HEAD and
REF; default diff.base, origin/main, else main), finding by finding, and fail only
on what this change made worse. Old debt never blocks; every fix becomes the floor.

  new        over a threshold here, absent or under on the base    fails (exit 3)
  newly      a survivor in a function the base never mutation-     reported; never fails
  judged     tested, on a line this change did not touch (on a
             line it changed: new)
  worsened   over on both, worse here (CRAP up, mutation score of a
             function down, an existing test now shadowed)          reported; fails
                                                                    with gates.findings.worsened=fail
  fixed      over on the base, gone here                            passes; the floor moves
  improved   over on both, better here                              passes
  unchanged  over on both, the same                                 passes: old debt
  accepted   a decision (coderefinery decide accept) covers it      never fails; listed

Keys have no line numbers, so edits around a finding keep it; renamed files
(git -M) and functions moved to another file keep their findings.

The head is measured at the levels the base snapshot holds (results and coverage,
--per-test footprints, --mutants), then assayed and refined. The base snapshot is
the baseline (no baseline file), taken from the first of: the store (a clean
snapshot of the base commit that assay and refine judged); --base-bundle (a file or
URL written by coderefinery export --bundle); the last diff's checkout of the same
base; a temporary checkout of the base commit (git worktree under
.coderefinery/work/base, measured there, removed after; slow).

Flags:
  --base REF              the branch or commit to compare with
  --base-bundle FILE|URL  the base snapshot from a CI bundle (gzipped store)
  --no-measure            run no tests: use what the store holds (assay and refine
                          still judge the head); a base not in the store is not judged
  --report-only           exit 0 whatever the ratchet says

Exit status: 0 pass; 3 a new finding (or a worsened one with gates.findings.worsened=fail);
4 not judged: a gate section measured on one side only (the hint names the measure
command), or the base could not be found with --no-measure.
`

func runDiff(ctx context.Context, c *Context) int {
	base, given := c.Flags["base"]
	if given && base == "" {
		return fail(c.Stderr, &usageError{"--base needs a ref"}, registry["diff"])
	}
	if b, ok := c.Flags["base-bundle"]; ok && b == "" {
		return fail(c.Stderr, &usageError{"--base-bundle needs a file or URL"}, registry["diff"])
	}
	res, err := diff.Run(ctx, diff.Options{Root: c.Root, Config: c.Config, Base: base, BaseGiven: given,
		BaseBundle: c.Flags["base-bundle"], NoMeasure: c.Flags["no-measure"] == "true",
		ReportOnly: c.Flags["report-only"] == "true", Tool: c.Env.Version, Store: c.Store, Mutator: c.Env.Mutator,
		Verbose: c.Verbose, Quiet: c.Quiet, Stderr: c.Stderr})
	if err != nil {
		var ue *diff.UsageError
		if errors.As(err, &ue) {
			return fail(c.Stderr, &usageError{ue.Msg}, registry["diff"])
		}
		return fail(c.Stderr, err, nil)
	}
	if res.Outcome == nil && res.Hint == "" { // measure could not measure the head
		return res.Exit
	}
	if c.JSON {
		if err := res.Doc().Write(c.Stdout); err != nil {
			return fail(c.Stderr, err, nil)
		}
		return res.Exit
	}
	res.WriteText(c.Stdout, c.Verbose)
	return res.Exit
}
