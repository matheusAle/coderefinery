package cli

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/matheusAle/coderefinery/internal/export"
	"github.com/matheusAle/coderefinery/internal/measure"
)

func init() {
	register(&command{name: "measure", usage: measureUsage, run: runMeasure, takesCommand: true, flags: []Flag{
		{Name: "per-test", Kind: Bool}, {Name: "mutants", Kind: Optional, Default: measure.MutantsChanged},
		{Name: "lines", Kind: Value}, {Name: "include-uncovered", Kind: Bool}, {Name: "renders", Kind: Bool},
		{Name: "repeat", Kind: Value}, {Name: "changed", Kind: Bool}, {Name: "base", Kind: Value}, {Name: "base-bundle", Kind: Value},
		{Name: "fresh", Kind: Bool}, {Name: "plan", Kind: Bool}, {Name: "test-command", Kind: Value}, {Name: "no-coverage", Kind: Bool},
		{Name: "max-workers", Kind: Value}, {Name: "timeout-factor", Kind: Value}, {Name: "min-timeout", Kind: Value},
		{Name: "keep-raw", Kind: Bool},
		{Name: "project", Kind: Value}, {Name: "suite", Kind: Value}, {Name: "kind", Kind: Value}, {Name: "affected", Kind: Bool},
		{Name: "gate", Kind: OptionalList}, {Name: "record", Kind: Bool}}})
}

// callFlags are the flags of a (project, suite) call: they need --suite.
var callFlags = []string{"project", "kind", "affected", "gate", "record"}

const measureUsage = `Usage: coderefinery measure [--project DIR] --suite NAME [--kind unit|integration|e2e]
                            [--base REF] [--affected] [--gate [KEY=VALUE]] [--record]
                            [level and mutant flags] [path|filter ...] -- <command> [args...]

Measures one suite of one project: it runs the test command after -- from the
project dir, with what its runner needs appended (the JUnit reporter, coverage, the
per-test hook), and stores the results, coverage and footprints as runs of
(project, suite) in the store (.coderefinery/coderefinery.db unless --store says
otherwise). One call per suite; the head snapshot carries the project's and the
repo's other suites, so assay and refine see the whole repo
(docs/design-monorepo.md §4).

  --project DIR          the project dir, relative to the root (default .): the
                         command's working directory
  --suite NAME           the suite's name, [a-z0-9][a-z0-9_.-]* (required)
  --kind K               unit, integration or e2e for every test of the suite
                         (default: inferred per file); e2e is never mutated
  --base REF             the baseline: the head snapshot carries the other suites'
                         runs from the store's snapshot of merge-base(HEAD, REF)
  --affected             run only the tests the change since --base can affect
                         (not implemented yet: P6)
  --gate [KEY=VALUE]     judge the suite against the gates (not implemented yet: P5)
  --record               append this call's history line

Recognised runners (also behind npx, pnpm exec, yarn, bunx, uv run, poetry run,
python -m and K=V assignments): vitest, jest, mocha, node --test, pytest, go test,
mvn/./mvnw, gradle/./gradlew, cargo test, cargo nextest, kaocha. Any other command
runs as given and must write JUnit or go test -json to $CODEREFINERY_RESULTS; it may
write coverage.json, coverage.out or lcov.info to $CODEREFINERY_COVERAGE_DIR.

A call whose command and inputs (the project's files, the files its last run
covered, lockfiles, toolchain versions) are unchanged since a stored run is reused,
not re-run. Levels are cumulative data:

  (none)                 level 0: the results (JUnit / go test -json) and line + branch coverage
  --per-test             level 1: per-test footprints (lines, arms, direct targets) instead of
                         the plain run (pytest-cov, go test, Jest, Vitest, Maven, cargo)
  --mutants[=MODE]       level 2: the kill matrix, each mutant run with the call's own
                         command narrowed to its covering tests; MODE changed (default:
                         functions changed since the last mutants run) or all

Flags:
  --renders              React render profile: one more Vitest or Jest run, without
                         coverage, when the project depends on react (assay --only react)
  --lines N,...          restrict mutants to these lines (implies --mutants)
  --include-uncovered    also mutate lines no test covers
  path|filter ...        restrict mutants to these source files
  --repeat N             run the tests N times; a test whose status changes is flaky
  --fresh                ignore stored runs: re-run the suite
  --plan                 print the recognised runner, the wrapped commands and the reuse
                         decision (with --mutants, the mutation sites per file and
                         function; --verbose lists each); run nothing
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

// measureCall is the (project, suite) call of the flags. Every measure is
// a call: without --suite it is a usage error naming what is missing
// (design-monorepo §4.3); measure.Run validates the rest of the call.
func measureCall(c *Context) (*measure.Call, error) {
	f := c.Flags
	suite, ok := f["suite"]
	if !ok {
		for _, name := range callFlags {
			if _, given := f[name]; given {
				return nil, &usageError{"--" + name + " needs --suite: " + measure.NeedsCall}
			}
		}
		if len(c.Command) > 0 {
			return nil, &usageError{"a command after -- needs --suite: " + measure.NeedsCall}
		}
		return nil, &usageError{measure.NeedsCall}
	}
	call := &measure.Call{Project: ".", Suite: suite, Kind: f["kind"], Command: c.Command,
		Affected: f["affected"] == "true", Record: f["record"] == "true"}
	if v, given := f["project"]; given {
		call.Project = path.Clean(filepath.ToSlash(v)) // apps/web/ and ./apps/web name apps/web
	}
	if overrides, given := c.Lists["gate"]; given {
		call.Gate = &measure.Gate{}
		for _, kv := range overrides {
			if kv != "" {
				call.Gate.Overrides = append(call.Gate.Overrides, kv)
			}
		}
	}
	return call, nil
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
	call, err := measureCall(c)
	if err != nil {
		return opts, err
	}
	call.Base, opts.Base, opts.Call = opts.Base, "", call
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
