package cli

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/gate"
	"github.com/coderefinery-dev/coderefinery/internal/measure"
)

func init() {
	register(&command{name: "measure", usage: measureUsage, run: runMeasure, takesCommand: true, flags: []Flag{
		{Name: "per-test", Kind: Bool}, {Name: "mutants", Kind: Optional, Default: measure.MutantsChanged},
		{Name: "lines", Kind: Value}, {Name: "include-uncovered", Kind: Bool}, {Name: "renders", Kind: Bool},
		{Name: "repeat", Kind: Value}, {Name: "base", Kind: Value},
		{Name: "fresh", Kind: Bool}, {Name: "plan", Kind: Bool}, {Name: "no-coverage", Kind: Bool},
		{Name: "max-workers", Kind: Value}, {Name: "timeout-factor", Kind: Value}, {Name: "min-timeout", Kind: Value},
		{Name: "memory-factor", Kind: Value}, {Name: "min-memory-mb", Kind: Value}, {Name: "limits", Kind: Value}, {Name: "mutants-scope", Kind: Value},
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
(docs/design-monorepo.md §4). Every call also keeps what its passing tests
logged (errors, warnings, swallowed failures) and prints one count line;
refine --only logs lists them.

  --project DIR          the project dir, relative to the root (default .): the
                         command's working directory
  --suite NAME           the suite's name, [a-z0-9][a-z0-9_.-]* (required)
  --kind K               unit, integration or e2e for every test of the suite
                         (default: inferred per file); e2e is never mutated
  --base REF             the baseline: the head snapshot carries the other suites'
                         runs from the store's snapshot of merge-base(HEAD, REF);
                         without --gate it only reports
  --affected             run only the tests the change since --base can affect, by
                         the baseline's per-test footprints, and carry the others
  --gate [KEY=VALUE]     judge this (project, suite) against the baseline with the
                         gates.* config (needs --base): prints the gates block and
                         exits 3 when a gate fails, 4 when a gates.require layer
                         was not measured (2 wins over 3, 3 over 4). KEY=VALUE
                         (repeatable) beats every gates level: coverage.min=80,
                         findings.worsened=fail, projects.apps/web.mutation.min=85.
                         Without a baseline snapshot in the store, no-drop falls
                         back to the newest history line of the base branch
  --record               append this call's history line: every metric stats prints, the suite's
                         and the repository's (the only writer of history)

Recognised runners (also behind npx, pnpm exec, yarn, bunx, uv run, poetry run,
python -m and K=V assignments): vitest, jest, mocha, node --test, pytest, go test,
mvn/./mvnw, gradle/./gradlew, cargo test, cargo nextest, kaocha. Any other command
runs as given and must write JUnit or go test -json to $CODEREFINERY_RESULTS; it may
write coverage.json, coverage.out, lcov.info, Istanbul coverage-final.json or JaCoCo
XML (*.xml) to $CODEREFINERY_COVERAGE_DIR.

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
  --mutants-scope S      project: mutate the files under --project only (the root
                         project's are the whole repo); covered: also every other
                         project's file the suite's coverage ran (default:
                         projects.<dir>.mutants.scope, else mutants.scope, project)
  path|filter ...        restrict mutants to these source files; a path outside the
                         project brings in its covered files whatever the scope
  --repeat N             run the tests N times; a test whose status changes is flaky
  --fresh                ignore stored runs: re-run the suite
  --plan                 print the recognised runner, the wrapped commands and the reuse
                         decision (with --mutants, the mutation sites per file and
                         function; --verbose lists each); run nothing
  --no-coverage          results only
  --max-workers N        parallel mutant workers per file (default: cores; fewer when
                         their memory limits do not fit 0.6 × RAM)
  --timeout-factor X     mutant timeout = max(min-timeout, X × baseline) (default 10)
  --min-timeout S        (default 2)
  --memory-factor X      a mutant run's process tree may hold max(min-memory-mb, X ×
                         the baseline's peak), capped by 0.6 × RAM / workers, or the
                         mutant is a <memory> kill (default: mutants.memory-factor, 4)
  --min-memory-mb N      (default: mutants.min-memory-mb, 1024)
  --limits per-test|suite
                         per-test: a mutant run narrowed to its covering tests gets a
                         timeout of max(min-timeout, X × their durations + 3 × the
                         canary's time beyond its tests) and a memory limit of
                         max(min-memory-mb, X × their largest peak + the canary's
                         peak beyond it), never above the suite's; a test with no
                         stored duration or peak keeps the suite's. suite: every
                         run gets the whole suite's, as before per-test limits
                         (default: mutants.limits, per-test)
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
	var v *gate.Verdict
	if call := opts.Call; call.Gate != nil && !opts.PlanOnly && rep.Snapshot.ID != 0 {
		o := gate.Options{Root: opts.Root, Config: c.Config, Overrides: call.Gate.Overrides, Project: call.Project,
			Suite: call.Suite, Base: call.Base, Snapshot: rep.Snapshot.ID, Tool: c.Env.Version, Store: c.Store, Stderr: c.Stderr}
		if b := rep.Baseline; b != nil { // the baseline the call selected and carried with (--gate needs --base)
			o.MergeBase = b.MergeBase
			if b.Base != nil {
				o.BaseSnapshot = b.Base.Snap.ID
			}
		}
		v, err = gate.Judge(ctx, o)
		if err != nil {
			return fail(c.Stderr, err, nil)
		}
	}
	if c.JSON {
		doc := rep.Doc()
		if v != nil {
			doc.Sections["gates"] = v
			doc.Findings = v.Ratchet.Findings()
		}
		if err := doc.Write(c.Stdout); err != nil {
			return fail(c.Stderr, err, nil)
		}
	} else {
		rep.WriteText(c.Stdout)
		if v != nil {
			fmt.Fprintln(c.Stdout)
			v.WriteText(c.Stdout, c.Verbose)
		}
	}
	return gate.Exit(rep.Exit, v)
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
		Mutants: f["mutants"], Renders: f["renders"] == "true", IncludeUncovered: f["include-uncovered"] == "true",
		Fresh: f["fresh"] == "true", PlanOnly: f["plan"] == "true", NoCoverage: f["no-coverage"] == "true",
		KeepRaw: f["keep-raw"] == "true", Verbose: c.Verbose, Quiet: c.Quiet, Tool: c.Env.Version, Store: c.Store, Stderr: c.Stderr,
		Mutator: c.Env.Mutator, Sites: c.Env.Sites, Repeat: 1, TimeoutFactor: 10, MinTimeout: 2,
		MemoryFactor: c.Config.Mutants.MemoryFactor, MinMemoryMB: c.Config.Mutants.MinMemoryMB, Limits: c.Config.Mutants.Limits}
	call, err := measureCall(c)
	if err != nil {
		return opts, err
	}
	if v, ok := f["base"]; ok {
		if v == "" {
			return opts, &usageError{"--base needs a ref"}
		}
		call.Base = v
	}
	opts.Call = call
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
	if x, ok, e := floatFlag(c, "memory-factor"); e != nil || ok && x < 1 {
		return opts, &usageError{fmt.Sprintf("--memory-factor needs a number ≥ 1, got %q", f["memory-factor"])}
	} else if ok {
		opts.MemoryFactor = x
	}
	if v, ok := f["mutants-scope"]; ok {
		if v != config.ScopeProject && v != config.ScopeCovered {
			return opts, &usageError{fmt.Sprintf("--mutants-scope needs %s or %s, got %q", config.ScopeProject, config.ScopeCovered, v)}
		}
		opts.MutantsScope = v
	}
	if n, ok, e := intFlag(c, "min-memory-mb", 1); e != nil {
		return opts, e
	} else if ok {
		opts.MinMemoryMB = n
	}
	if v, ok := f["limits"]; ok {
		if v != config.LimitsPerTest && v != config.LimitsSuite {
			return opts, &usageError{fmt.Sprintf("--limits needs %s or %s, got %q", config.LimitsPerTest, config.LimitsSuite, v)}
		}
		opts.Limits = v
	}
	return opts, nil
}
