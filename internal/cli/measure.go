package cli

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/matheusAle/coderefinery/internal/export"
	"github.com/matheusAle/coderefinery/internal/measure"
)

func init() {
	register(&command{name: "measure", usage: measureUsage, run: runMeasure, flags: []Flag{
		{Name: "per-test", Kind: Bool}, {Name: "mutants", Kind: Optional, Default: measure.MutantsChanged},
		{Name: "lines", Kind: Value}, {Name: "include-uncovered", Kind: Bool}, {Name: "renders", Kind: Bool},
		{Name: "repeat", Kind: Value}, {Name: "changed", Kind: Bool}, {Name: "base", Kind: Value}, {Name: "base-bundle", Kind: Value},
		{Name: "fresh", Kind: Bool}, {Name: "plan", Kind: Bool}, {Name: "test-command", Kind: Value}, {Name: "no-coverage", Kind: Bool},
		{Name: "max-workers", Kind: Value}, {Name: "timeout-factor", Kind: Value}, {Name: "min-timeout", Kind: Value},
		{Name: "keep-raw", Kind: Bool}}})
}

const measureUsage = `Usage: coderefinery measure [flags] [path|filter ...]

Run each module's tests once and store what they do in .coderefinery/coderefinery.db.
A module whose inputs (its files, lockfiles, toolchain versions) are unchanged since a
stored run is reused, not re-run. Levels are cumulative data:

  (none)                 level 0: the results (JUnit / go test -json) and line + branch coverage
  --per-test             level 1: per-test footprints (lines, arms, direct targets) instead of
                         the plain run (Python with pytest-cov, Go, Jest, Vitest, Maven, Rust)
  --mutants[=MODE]       level 2: the kill matrix; MODE changed (default: functions changed
                         since the last mutants run) or all

Flags:
  --renders              React render profile: one more Vitest or Jest run per module that
                         depends on react, without coverage (read by assay --only react)
  --lines N,...          restrict mutants to these lines (implies --mutants)
  --include-uncovered    also mutate lines no test covers
  --repeat N             run the tests N times; a test whose status changes is flaky
  --changed              measure only modules with added, modified or untracked files;
                         unchanged modules keep their stored runs
  --base REF             impact mode: against the snapshot of merge-base(HEAD, REF) in
                         the store, run only the tests the change can affect (their
                         footprint touches a changed function, they live in a new or
                         changed test file, or they have no footprint); carry every
                         other test's results, coverage and footprints onto the head;
                         with --mutants, mutate only changed functions. A module whose
                         base has no footprints, or where a build file changed
                         (impact.full-run-on), runs whole. --plan lists the selection
  --base-bundle F|URL    the base snapshot from a bundle (coderefinery export --bundle,
                         e.g. CI's cache) when the store has none
  --fresh                ignore stored runs: re-run every measured module
  --plan                 print the modules, commands and reuse decisions (with --mutants,
                         the mutation sites per file and function; --verbose lists each); run nothing
  --test-command CMD     run CMD (/bin/sh -c, in the root) instead of the plans; it must
                         write JUnit or go test -json to $CODEREFINERY_RESULTS and may write
                         coverage.json, coverage.out or lcov.info to $CODEREFINERY_COVERAGE_DIR
  --no-coverage          results only
  --max-workers N        parallel mutant workers per file (default: cores)
  --timeout-factor X     mutant timeout = max(min-timeout, X × baseline) (default 10)
  --min-timeout S        (default 2)
  --keep-raw             keep the raw tool reports under .coderefinery/work/raw/
`

func runMeasure(ctx context.Context, c *Context) int {
	opts, err := measureOptions(c)
	if err != nil {
		return fail(c.Stderr, err, registry["measure"])
	}
	rep, err := measure.Run(ctx, opts)
	if err != nil {
		var ue *measure.UsageError
		if errors.As(err, &ue) {
			return fail(c.Stderr, &usageError{ue.Msg}, registry["measure"])
		}
		return fail(c.Stderr, err, nil)
	}
	if c.JSON {
		if err := rep.Doc().Write(c.Stdout); err != nil {
			return fail(c.Stderr, err, nil)
		}
	} else {
		rep.WriteText(c.Stdout)
	}
	return rep.Exit
}

// measureOptions turns the parsed flags into measure.Options.
func measureOptions(c *Context) (measure.Options, error) {
	f := c.Flags
	opts := measure.Options{Root: c.Root, Config: c.Config, Positionals: c.Positionals, PerTest: f["per-test"] == "true",
		Mutants: f["mutants"], Renders: f["renders"] == "true", IncludeUncovered: f["include-uncovered"] == "true", Changed: f["changed"] == "true",
		Fresh: f["fresh"] == "true", PlanOnly: f["plan"] == "true", TestCommand: f["test-command"], NoCoverage: f["no-coverage"] == "true",
		KeepRaw: f["keep-raw"] == "true", Verbose: c.Verbose, Quiet: c.Quiet, Tool: c.Env.Version, Store: c.Store, Stderr: c.Stderr,
		Mutator: c.Env.Mutator, Sites: c.Env.Sites, Repeat: 1, TimeoutFactor: 10, MinTimeout: 2}
	if v, ok := f["base"]; ok {
		if v == "" {
			return opts, &usageError{"--base needs a ref"}
		}
		opts.Base = v
	}
	if v, ok := f["base-bundle"]; ok {
		if v == "" {
			return opts, &usageError{"--base-bundle needs a file or URL"}
		}
		opts.BaseBundle = v
		opts.FetchBundle = func(ctx context.Context, dst string) error { return export.ReadBundle(ctx, v, dst, nil) }
	}
	if opts.TestCommand == "" {
		if _, given := f["test-command"]; given {
			return opts, &usageError{"--test-command needs a command"}
		}
	}
	if v, ok := f["lines"]; ok {
		for _, part := range strings.Split(v, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(part))
			if err != nil || n < 1 {
				return opts, &usageError{fmt.Sprintf("--lines needs line numbers, got %q", v)}
			}
			opts.Lines = append(opts.Lines, n)
		}
		if opts.Mutants == "" {
			opts.Mutants = measure.MutantsChanged
		}
	}
	var err error
	if n, ok, e := intFlag(c, "repeat", 1); e != nil {
		return opts, e
	} else if ok {
		opts.Repeat = n
	}
	if opts.MaxWorkers, _, err = intFlag(c, "max-workers", 1); err != nil {
		return opts, err
	}
	if x, ok, e := floatFlag(c, "timeout-factor"); e != nil {
		return opts, e
	} else if ok {
		opts.TimeoutFactor = x
	}
	if x, ok, e := floatFlag(c, "min-timeout"); e != nil {
		return opts, e
	} else if ok {
		opts.MinTimeout = x
	}
	return opts, nil
}
