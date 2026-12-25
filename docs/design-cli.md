# design-cli: measure → assay → refine over one store

Status: **built as of `261dea9`** (2026-11-15). Phases 1–4 built the store, `measure`, `assay`, `refine`,
`export`, `history`, `decide` and impact selection; Phase 2 removed the old crap / dry / mutate / test /
tests / react commands. The monorepo phases (`docs/design-monorepo.md` §14, all done) then replaced module
discovery and the `diff` command with explicit calls and gates: `measure [--project DIR] --suite NAME
[--kind K] [--base REF] [--affected] [--gate [KEY=VALUE]] [--record] -- <command>`, one suite per call,
runner-aware wrapping, repo-wide coverage, a `gates` config section, `store merge` for parallel jobs, a
configurable store path (`--store`), and history written only by `--record` and decisions. Story and
doc-cleanup schedule: `docs/product-direction.md`. Owner decisions (fixed): three layers over one store,
greenfield (upstream is a **value oracle** only), SQLite store, text history and decisions, CI gates on the
change.

Sections below that carried **(2026-11-10)** marks describe what is now built; where the design planned
more than was built, the text says **not built**. Text marked **removed** describes the surface before
the monorepo phases, kept for history. The command list, flags, config keys and exit codes in §2 match the
binary's `--help` at `261dea9`.

## 1. Goals and non-goals

Goals: (1) each suite runs **once** per input state and every analysis reads what `measure` stored
(before Phase 2, up to six commands re-ran it); (2) one test plan per language, one coverage model, one finding
model, one exit-code table, one machine format; (3) incremental: unchanged modules and functions are not
re-measured, a change runs only impacted tests and mutates only changed functions; (4) gates (metric
thresholds and the finding ratchet) with human-recorded decisions; (5) upstream-exact values (CRAP, similarity, mutant sites and outcomes).
Non-goals: byte parity with upstream's CLI, output or `.metrics/` files; uml-viewer output (dropped);
Windows; installing runners (still a one-line hint); a server or hosted store (CI moves a file or URL).

## 2. Command surface

Built surface (`coderefinery <command> --help` at `261dea9`; design-monorepo §4):
```
coderefinery measure [--project DIR] --suite NAME [--kind unit|integration|e2e]
                     [--base REF] [--affected] [--gate [KEY=VALUE]] [--record]
                     [--per-test] [--mutants[=changed|all]] [--renders] [--repeat N] [--fresh] [--plan]
                     [--no-coverage] [--include-uncovered] [--lines N,...] [--mutants-scope project|covered]
                     [--max-workers N] [--timeout-factor X] [--min-timeout S] [--memory-factor X] [--min-memory-mb N]
                     [--limits per-test|suite] [--keep-raw] [path|filter ...]
                     -- <command> [args...]
coderefinery assay   [--only crap,dry,jsx,react] [--changed | --base REF] [--top N] [--report-only] [path|filter ...]
coderefinery refine  [--only gaps,kills,footprints,dups,levels] [--group] [--changed | --base REF] [--report-only] [path|filter ...]
coderefinery store   merge [STORE ...] --into STORE [--base REF --gate [KEY=VALUE]]
coderefinery stats   [--by repo|project|suite|file|function] [--project DIR] [--suite PROJECT/SUITE]
                     [--base REF] [--changed] [--sort METRIC] [--top N] [path ...]
coderefinery history [--limit N] [--metric NAME] [--since DATE] [--suite PROJECT/SUITE]
coderefinery decide  accept KEY... --why TEXT [--who NAME] [--expires DATE] | revoke KEY... --why TEXT [--who NAME] | list [--stale] | prune [--who NAME]
coderefinery export  --json [FILE|-] | --sqlite FILE | --bundle FILE|URL   [--snapshot ID]
coderefinery update  [--check]
coderefinery version
global: --root PATH  --config FILE  --store PATH  --set KEY=VALUE (repeatable)  --json  --verbose  --quiet  -h/--help
```
Not built from the 2026-11-10 target: `assay --project DIR`, `refine --project DIR --suite NAME` (filters;
design-monorepo §11.5). `store merge --record` was dropped by design (history is local, design-monorepo
§13.3 G6). The top-level `coderefinery --help` still lists only `--root --config --set --json --verbose
--quiet` as global flags and describes measure as running "each module's tests"; each command's help names
`--store`.

Removed: the `diff` command (`measure --base REF --gate` and `store merge --gate` replace it; `coderefinery
diff` is an unknown command, exit 1), measure's `--test-command` (an unrecognised command after `--` gets
the same env contract), `--changed` (`--base HEAD --affected`) and `--base-bundle` (`--store` at a store
restored from the CI cache; a bundle gunzipped is a store). History is never written in CI; `--record` is a
local action (design-monorepo §13.3, G6). The surface before (one `measure` per repo with module
discovery, `diff [--base REF] [--base-bundle FILE|URL] [--no-measure] [--report-only]`): §5.1.

### 2.1 Global flags

| flag | default | meaning |
|---|---|---|
| `--root` | cwd | repository root; every output goes to `<root>/.coderefinery/`; `--project` dirs are relative to it |
| `--config` | `<root>/.coderefinery/config.json` | config file (§2.8); absent = defaults |
| `--store` | `$CODEREFINERY_STORE`, else `store.path`, else `<root>/.coderefinery/coderefinery.db` | the store every command reads and writes; CI points it at a store restored from its cache (§3.2). `--store` and the environment are relative to the working directory, `store.path` to the root; history, decisions and work files stay under the root |
| `--set k=v` | – | override one config key (`--set thresholds.crap=8`); the only way to tune a threshold on the CLI |
| `--json` | off | stdout is one JSON document (§2.7) instead of text |
| `--verbose` / `--quiet` | off | print each command and mutant / print only findings and errors |

Positional `path|filter`: crapper's rule (a path, else a substring filter); on measure it narrows the
mutation sites. `--changed` (assay, refine) lists only findings in files changed in the working tree (added,
modified, untracked); their `--base REF` uses `git merge-base HEAD REF`. measure has no `--changed`; its
`--base REF` names the baseline (§2.2).

### 2.2 measure (writes the store; the only command that runs tests)

One call measures one (project, suite) with the command the caller gives; measure finds no modules and
picks no command (design-monorepo §4–§6, §10, §11).

| flag | default | meaning |
|---|---|---|
| `-- <command>` | required | the test command; measure recognises the runner (vitest, jest, mocha, node --test, pytest, go test, mvn/./mvnw, gradle/./gradlew, cargo test, cargo nextest, kaocha; behind npx, pnpm exec, yarn, bunx, uv run, poetry run, python -m and `K=V` assignments) and appends its reporter, repo-wide coverage, per-test hook and selection flags; anything else runs as given (no shell) with the env contract (`$CODEREFINERY_RESULTS`: JUnit or `go test -json`; `$CODEREFINERY_COVERAGE_DIR`: `coverage.json`, `coverage.out` or `lcov.info`; `$CODEREFINERY_TESTS` when narrowed), no footprints, no trimming. Never stored; the run key holds its sha256 |
| `--suite NAME` | required | the suite's name, `[a-z0-9][a-z0-9_.-]*`; a call without it or without a command exits 1 with the call's form |
| `--project DIR` | `.` | the project dir, relative to the root (its name) and the command's working directory; not a dir under the root: exit 1 |
| `--kind K` | inferred per file | `unit`, `integration` or `e2e`; overrides refine's level inference; `e2e` coverage is stored apart, never lowers CRAP, never mutated (`--kind e2e --mutants`: exit 1) |
| (none) | – | level 0: the command, wrapped, once: results (JUnit / `go test -json`) and line + branch coverage |
| `--per-test` | off | level 1: per-test footprints (lines, units, direct targets) instead of the plain run (pytest-cov, go test, Jest, Vitest, Maven, cargo; others: a note, level 0 data) |
| `--mutants[=MODE]` | off; MODE `changed` | level 2: kill matrix, each mutant run with the call's own command narrowed to its covering tests. `changed`: sites in functions whose digest differs from the suite's last snapshot with mutants, plus carried outcomes whose killers changed (§3.5). `all`: every site. Sites are in the call's project's files; under `--mutants-scope covered`, also in any project the suite's coverage executes |
| `--lines N,...` | all | restrict mutants to these lines (implies `--mutants`) |
| `--include-uncovered` | off | run sites on lines no test covers (old `mutate --no-coverage`) |
| `--mutants-scope S` | `projects.<dir>.mutants.scope`, else `mutants.scope` (`project`) | `project`: mutate the files under `--project` only (the root project's are the whole repo); the run note counts the covered sites of other projects it skipped. `covered`: also every file of another project the suite's coverage ran (before 2026-12-22, the only behaviour; design-monorepo §13.12). Positionals narrow either; a positional outside the project brings in the covered files under it whatever the scope (an explicit path wins). `--plan` prints the scope |
| `--renders` | off | React render profile: one extra Vitest/Jest run without coverage when the project depends on react (design-react §11); it runs its own profiled command from the project dir, not the call's arguments |
| `--repeat N` | 1 | run level 0 N times; status changes mark tests flaky |
| `--base REF` | off | the baseline: the store's snapshot of `merge-base(HEAD, REF)`, else its newest stored ancestor, else committed history; the head snapshot carries the other suites' runs from it. Alone it only carries |
| `--affected` | off | with `--base`: run only the tests whose baseline footprints touch changed lines, new and changed tests and tests with no footprint (§4.4 step 3); a baseline with footprints raises the call to `--per-test`. Off = the full suite (how main builds a baseline). Without `--base`: exit 1 |
| `--gate [KEY=VALUE]` | off | with `--base`: judge this (project, suite) against `gates` (§4.5); exit 3 / 4 as §2.7. Without `--base`: exit 1 |
| `--record` | off | append this call's history line (§4.1); nothing else in measure writes history |
| `--fresh` | off | ignore reusable runs (input-hash reuse, carried mutants) |
| `--plan` | off | print the recognised runner, the wrapped argv and the reuse decision; with `--mutants`, the mutation sites per file and function (counts; `--verbose` lists each site, `--json` every site with its byte span; `--lines` applies), before coverage picks which run; run nothing, write no store (old `mutate --scan`) |
| `--no-coverage` | off | results only (then `--mutants` needs `--include-uncovered`; `--per-test` exits 1) |
| `--max-workers N` | cores | parallel mutant workers per file; fewer when their memory limits do not fit 0.6 × RAM (noted) |
| `--timeout-factor X` / `--min-timeout S` | 10 / 2 | mutant timeout = max(S, X × baseline) |
| `--memory-factor X` / `--min-memory-mb N` | `mutants.memory-factor` / `mutants.min-memory-mb` (4 / 1024) | a mutant run's process tree may hold max(N MB, X × the canary's peak), capped by 0.6 × RAM / workers, or the mutant is a `<memory>` kill |
| `--limits per-test\|suite` | `mutants.limits` (per-test) | per-test: a mutant run narrowed to its covering tests gets limits sized from those tests (below); suite: every run gets the whole suite's, as before per-test limits |
| `--keep-raw` | off | keep raw tool reports under `.coderefinery/work/raw/` |
| `--test-command`, `--changed`, `--base-bundle` | – | **removed** (unknown flags, exit 1): `-- <command>` replaces `--test-command`, `--base HEAD --affected` replaces `--changed`, `--store` replaces the bundle |

Every call, at any level, also keeps what its passing tests logged on its results run (the reporters keep passing
tests' output; §2.4, "Logged errors") and prints one count line per call; a mutants run never records any.

Levels are cumulative data, not modes: a snapshot holds whatever layers were measured; `--per-test`
and `--mutants` may be combined (mutants then run only the tests whose footprint covers the site,
survivors are confirmed with the whole suite, so killed/survived equals a full-suite run).
Kills are confirmed too (`mutants.confirm-kills`): a test that also fails on unmutated code within the run is
never credited; it is stored as a flaky row of the mutants run and `assay`/`refine` list it as "flaky"
(Left out of the math), not as a killer. Unmutated code runs in the canary, in `mutants.canary-repeats`
(default 1) more runs beside it (a test whose status differs between them is flaky before any mutant), and,
after the mutants, the credited killers once per worker at the same time. A kill runs again with its killers
only when there is a reason to doubt it: no killer's footprint executes the site, or its only killer is a
suspect (a flaky row for the suite anywhere in the store, or a test the measured results lack). A killer that
passes there loses that one kill ("not confirmed" in the run's note) and is not flaky: a mutant with undefined
behaviour fails a random subset of its killers (benchmark v0.2.0: bytes' pointer-tag mutants). Cost: one more
suite run beside the canary, the killers once per worker, one run per doubted kill (a few tests), one or two
runs per mutant left with no killer (v0.2.0 re-ran every kill: one more run per kill).
A `<timeout>` kill is confirmed (always): the timeout is a multiple of the canary (one unmutated run, alone), so
under load a mutant whose tests end can outlast it. Each one runs again once after the parallel runs, with the timeout
raised to `--timeout-factor` × the median mutant run of its test command (never below the first); only a mutant that
times out again is a kill by timeout. When that raised timeout is no longer than the first (a `--min-timeout` far above
the mutants' runs, as the benchmarks' 300 s), the kills stand as they are: a second run would wait for the same timeout,
and a hanging mutant cost a whole second timeout round (v0.2.0: +300 s on flask and on bytes). A killers' run the
timeout cuts short confirms nothing either way.
A `<memory>` kill is a mutant whose test run's process tree outgrew its memory limit (2026-12-20: mutants that
turned a loop bound or a size into an unbounded allocation grew five Rust test binaries to 15-40 GB each on a 32 GB
Mac, and the kernel panicked twice; the timeout fires far too late, and macOS enforces neither `RLIMIT_AS` nor
`RLIMIT_DATA`). One sampler lists the process table about every 200 ms (one `ps`, or `/proc`, per tick for every
run) and sums each run's resident memory over its tree (descendants, session and group: what the timeout kills); a
tree over its limit is killed like a timed-out one. The limit is max(`mutants.min-memory-mb`,
`mutants.memory-factor` × the canary's peak; a schemata fallback run, which builds, takes the instrumented build's
peak too), capped by 0.6 × RAM / workers, and the workers are first capped to as many runs of that limit as 0.6 ×
RAM holds (noted in the run's note). The canary and its repeats may hold 0.6 × RAM: over it the run stops, an error
run (exit 2), with no mutant run. Before each run starts and on every tick the system's available memory is read
(Linux `MemAvailable`; macOS free, speculative, purgeable and file-backed pages): under 10% of RAM new runs wait, and
the largest run is killed and run again alone (never the last run alive), where only its own limit can make it a
`<memory>` kill (noted). Not confirmed otherwise: memory does not depend on load as time does. Resident memory
leaves out what the compressor or swap took; the system guard is the backstop.
**Per-test limits** (`mutants.limits`, `--limits`, default `per-test`; 2026-12-23): a run narrowed to a mutant's
covering tests is often one to three tests of a few milliseconds, yet the limits above are the whole suite's, so a
runaway mutant (an endless loop, an unbounded allocation) ran for up to 10 × the full suite's time, or grew to 4 × its
memory, before it was killed. A narrowed run's timeout is max(`--min-timeout`, `--timeout-factor` × the sum of its
tests' stored durations (the results run's JUnit `time` / `go test -json` elapsed) + 3 × the overhead), the overhead
being what the canary took beyond its tests (its wall time minus the sum of its tests' durations, parents left out, at
least 0: the runner starting, collecting, building), or `mutants.timeout-overhead-s` as given. Its memory limit is
max(`mutants.min-memory-mb`, `mutants.memory-factor` × the largest stored peak of its tests + the runner's baseline),
the baseline being the canary's peak minus the largest test's (at least 0), or `mutants.memory-overhead-mb`. Neither
is ever above the suite's (the 0.6 × RAM / workers cap and the system guard stay). Peaks are stored where each test
runs in a process of its own: the per-test footprint pass of `go test -exec` (`__go-exec`) and of cargo nextest (the
runner runs each test through `coderefinery __peak`), as `getrusage`'s peak resident size of the test's process, on
the footprints run's test rows (`test.peak`, schema 10); pytest, Jest, Vitest, Maven and kaocha run their tests in
one process and store none. A selected test with no stored duration (peak) gives that run the suite's timeout (memory
limit). Whole-suite runs (no footprints, an opaque command, a survivor's confirmation, the killers' runs of
`confirm-kills`) keep the suite's limits. A kill at a per-test limit is confirmed: a `<memory>` kill runs again with the
suite's limits and counts only if it outgrows them too; a `<timeout>` kill runs again with the suite's (raised) timeout
unless its limit held 2 × what its run takes, both by the narrowed runs of the test command that ended (their time
over their prediction: the load and the rebuilds they saw) and by its tests run once more on unmutated code with that
timeout (their own time now, which a stored duration may under-report). A runaway thus costs its per-test timeout and
one short unmutated run; a run the limit cut short for want of time is judged with the suite's limits. The run's note
counts them: `limits: per-test for 381 narrowed run(s) (median 1.8s, 1200 MB), suite for 26 (no durations); memory:
suite for 107 (no per-test peaks); kills at a per-test limit: …`. On go-footprints, python-footprints,
rust-footprints and monorepo-js both settings store the same verdicts (`TestPerTestLimitsJudgeLikeTheSuites*`); on
python-footprints with a 2 s test beside the mutated code and one endless-loop mutant, `--mutants=all --max-workers
2` took 26.7 s under `suite` and 8.0 s under `per-test`.
A suite whose per-test collector cannot be set up (a missing llvm-tools, Vitest without
`ast-v8-to-istanbul`) is measured with the plain run instead, with one note; its footprints run is stored as
an error carrying that reason (`Plan.Missing`), refine prints the reason where it cannot judge, and the call
does not fail (exit 0). A missing JDK `javac` for Maven's listener is a hint instead (exit 2).
Attribution (`:killed-by`) is always on; `--fix-overlay`, `--fix-go-coverage`, `--react` behaviour
is always on (React operators apply to files that import `react`).
Incremental: a call whose **input hash** (§3.3) equals a stored run of the same (project, suite), layer and
producer version is reused (`apps/web dom: reused 4f1c…`), not re-run; the hash holds the command's
sha256 and the files the stored run covered (design-monorepo §6.3). The head snapshot carries the other
suites' runs (`Carried into the snapshot: …`): with `--base`, the baseline's; without it, each suite's newest
run whose files still match. A changed command unlinks the suite's old run from the head.

### 2.3 assay (code quality; static + coverage layer)

`--only` sections, default all: `crap` (CRAP per function; React components/hooks split into
callback and handler entries, design-react §3), `dry` (function pairs), `jsx` (JSX subtree pairs),
`react` (unit metrics + renders when measured). `--top N` (0 = all) limits table rows; findings
are never truncated. `--report-only` exits 0 even with findings. `--changed/--base` lists only
findings in changed files (math still uses the whole tree). A section named with `--only` requires
its layers: missing, it exits 4 like `gates.require` (as refine). JS/TS coverage is measure's own
instrumentation, not crapper's runner, so those CRAP values are oracle deviations ("coverage
collection differs by design"); the formula is proven on crapper's own report (§7).

### 2.4 refine (test relevance; results + footprints + mutants layers)

`--only` sections, default all: `gaps` (survivors, lost guards, uncovered mutants, untested branch arms
with the arm text of design-tests §6), `kills` (zero-kill, shadowed, unique, covering set), `footprints`
(re-tested dependency, only guard, same path, same assertion), `dups` (dryer pairs where both sides
are test files), `levels` (same function at several levels, keep-lower), `logs` (logged errors, below). `--group`
= one row per parametrized test. Covering set, unique and shadowing are always computed over the whole matrix.

A survivor row hands over the next action with no model. Under it, `covered by:` names the tests
whose per-test footprint runs the site's line: they ran the change and missed it. Up to 3 are
shown, smallest footprint first, then `+N more`. Without footprints the line reads `no per-test
footprints: run with --per-test`. `hint:` is what a killing test must observe, one line per
mutation operator (`internal/refine/hints.go`): the boundary for `<`/`<=`, both cases for
`==`/`!=`, and so on. `--json` puts the same data in the survivor's detail. `covered_by` holds
every covering test id, with ` @<suite>` when two suites share the key, and is null without
footprints. `hint` holds the hint text. Whether a mutant is equivalent cannot be known
statically, so no row claims it. Instead the section ends once with the way to record one:
`coderefinery decide accept ID --why "equivalent: <reason>"`.

A **lost guard** (kind `lost-guard`, a gate finding, 2026-12-23) is a mutation site the baseline killed
that no test runs now: the change deleted (or stopped running) the only tests that ran its line, so the
mutant is uncovered on the head, which alone is advice. Refine judges it when it has a baseline: the
gates' (`measure --base REF --gate`, `store merge --gate`) or `refine --base REF`'s (`impact.Baseline`: the
merge base's snapshot, else the newest stored ancestor). The site is the same site (`store.SiteKey`, the
union's identity: file, form, form digest, mutation, its place in the form), killed by any suite of the
baseline (`stats.Kills`). A renamed file's sites follow the rename (`store.Current.Follow`), so a rename
cannot escape the check; a deleted file has no guard to lose; only sites the baseline killed count, so
old uncovered code never blocks. The row reads `lost guard: <op> · killed on the base by <tests>, no test
runs this line now`, with the survivor's `hint:` under it (and `covered by:` when a per-test footprint
still runs the line); `--json` detail: `killed_by` (the base's killers, or the sentinel of a kill no test
made), `covered_by`, `hint`. The section ends with what fixes one: restore a test that runs the line and
kills it, or `decide accept ID --why "<reason>"`. A lost guard is listed whatever file `--base` or
`--changed` keep (the tests it lost are elsewhere). Without a baseline refine judges none and stores a
`not_judged` row `lost-guards` (never printed) instead, so `decide prune` keeps lost-guard decisions and
`stats` has no `lost_guards` number.

**Logged errors** (section `logs`, "Logged errors"; owner decision 2026-12-25) are the problems green tests hide:
what a test logged while it **passed**. measure captures it on every call (never in a mutants run: mutated code logs
nonsense; only the call's own results run holds it) and stores it on the results run (`log`, schema 11), so a carried
run carries it and `--affected` carries the logs of the tests it carries. Three kinds:

- **error**: anything a test wrote to stderr, and log lines at ERROR, FATAL, CRITICAL or SEVERE (`console.error`,
  Python `logging.error`, Go's `log` package (timestamped lines, which go to stderr), Rust `eprintln!` or
  `tracing`/`log` `error!`, Java `SEVERE`/`ERROR`); a line on stdout counts only when it says what it is (a level, an
  `error:` prefix, an `XError:`);
- **warning**: `console.warn`, Python warnings (`DeprecationWarning`, `ResourceWarning`, ...), React `act()`/key/prop
  warnings, a Go `t.Log` line that reads as a warning, any line at WARN/WARNING, any message that reads as a warning
  (`warning`, `deprecated`, `XWarning`); INFO, DEBUG and TRACE are left out;
- **swallowed**: a failure that did not fail its test: an unhandled promise rejection or error (Vitest's "Unhandled
  Errors"), a caught panic (Rust `panicked at`, a Go `panic:`/`recovered`), an error logged with its stack trace (an
  exception caught, logged and ignored: Python `logging.exception`, a JS `console.error(err)`, a Java stack trace),
  pytest's `PytestUnraisableExceptionWarning` and `PytestUnhandledThreadExceptionWarning`, leaks the runner reports
  (Jest's open handles, `Cannot log after tests are done`, a worker that failed to exit, nextest's `LEAK`), Node's
  `UnhandledPromiseRejectionWarning`.

Capture, one implementation per family (`internal/logged` reads the text; the family plans feed it):

| runner | per test | the suite's | limits |
|---|---|---|---|
| pytest | JUnit `<system-out>`/`<system-err>` with `-o junit_logging=all -o junit_log_passing_tests=true` (captured log records, stdout, stderr); a plugin (`coderefinery_logs`, `pytest_warning_recorded`) writes each recorded warning with its node id, file and line | warnings raised while collecting | pytest 6.0+ (older: a note, nothing captured) |
| go test | `go test -json` output events of the test (the per-test `-exec` wrapper keeps the test's stderr on its stdout so they stay ordered) | package output (`TestMain`, `init`) | stdout and stderr arrive interleaved: only the log package's timestamped lines, level-tagged lines and warning-like lines count; `log` lines name no file unless `Lshortfile` |
| Jest | a `setupFilesAfterEnv` hook (generated, under a `node_modules` dir so Jest's code frames skip it) records each `console.error`/`console.warn` with `expect.getState()`'s test and the call's stack | a call outside a test; open handles, logs after the tests, workers that did not exit (the run's output) | an unhandled rejection crashes Jest's worker on Node 15+: the run fails, nothing is swallowed |
| Vitest | its JUnit reporter's `<system-out>`/`<system-err>` per test (`includeConsoleOutput`, on by default) | "Unhandled Errors" sections of the run's output, on the test the section names ("latest test"), else the suite | `console.warn` and `console.error` both reach stderr: the text decides (a warning reads as one); console calls carry no location; an unhandled error fails the run (exit 2) |
| Mocha | mocha-junit-reporter `outputs=true` | – | not run end to end here (no mocha fixture) |
| node --test | – | Node's process warnings | the junit reporter keeps no output per test |
| nextest (and `cargo test`, run as nextest) | JUnit with `store-success-output` and `store-failure-output` in the generated profile | `LEAK` lines of the run | – |
| Maven Surefire | the report's per-test `<system-out>`/`<system-err>` (3.x writes them for passing tests) | a class's `<system-out>`/`<system-err>` | JUL lines name no file; a stack trace does |
| Gradle, Kaocha, test2junit, an opaque command | whatever `<system-out>`/`<system-err>` the JUnit holds | the `<testsuite>`'s | – |

Output no single test owns (suite setup, a module's top level, the runner's own report) is the test `(suite)`
(` @<suite>` when the project has several suites). Each message is folded per (test, kind, **signature**): the
message with timestamps, the level and logger prefix, absolute and relative paths, temp dirs, UUIDs, hex and every
number stripped (`cannot reserve <n> items: only <n> left`), at most 200 characters; a Rust panic's signature is its
message. Each entry keeps a sample as logged (240 bytes; 8 KiB of samples per test, past it entries keep their
counts with no sample; 100 entries per test, the rest counted in the run's note; 64 KiB of each stream scanned per
test) and the source location the output names in the project: a stack frame (innermost first; Python tracebacks
innermost last), a Python warning's `filename:lineno` or a log record's `file.py:12`, a Rust `panicked at file:line`,
a Go `file.go:12:` prefix, a JVM frame (its package and file). Dependencies, the runtime and files outside the tree
are never a location.

`measure` prints one line per call, `<project> <suite>: logged in passing tests: 2 errors, 1 warning, 1 swallowed
(5 messages)` (signatures per kind, every message), and `--json` puts `{"errors", "warnings", "swallowed",
"messages"}` in the call's `logged` (null when the results run captured none). refine's section groups the
entries by project, kind and signature, errors first, then swallowed, then warnings, each by count: `ID  Kind  Count
Message  Where  Tests` (the first two tests, `+N more`), and ends with what to do: fix the code that logs, or assert
on the log in the test and silence it there, or `decide accept ID --why "<reason>"`. `--json`: `sections.logs` =
`{"signatures", "errors", "warnings", "swallowed", "messages", "entries": [{"key", "id", "kind", "project",
"signature", "sample", "count", "location": {"file", "line"} | null, "tests", "suites"}]}`. Each entry is a gate
finding of kind `logged-error`, `logged-warning` or `swallowed` (§4.3; detail = the entry), so `decide` and the gates
see it; refine alone exits 3 on one whose kind's `gates.findings.<kind>` is `fail` (errors and swallowed failures by
default, warnings warn). A snapshot whose results runs captured nothing (measured before log capture: results
producer 1) is not judged: `stale results (measured before log capture): run coderefinery measure …`.

### 2.5 Degradation: what cannot be judged without a layer

| missing layer | assay | refine |
|---|---|---|
| no store at all | CRAP N/A; a function offends at CC ≥ `thresholds.crap` (CC is CRAP's floor); dry, jsx, react static metrics complete | `dups` only; every other section prints `not judged: run coderefinery measure[ --per-test\| --mutants]` |
| coverage (`--no-coverage`, a failed suite, or a file no suite covers: `not measured (no suite covers it)`) | as "no store" for those files | no untested arms; no uncovered mutants |
| coverage stale for a file (blob hash differs from the measured one) | CRAP N/A for that file, reason `changed since measure` | that file's arms and footprints left out |
| footprints | – | no `footprints` section; mutants were not narrowed (slower, same values) |
| mutants | – | no survivors, zero-kill, shadowed, unique, levels |
| renders | react table without `Runtime renders` | – |

When measure stored why a layer is missing (an error run's note: a collector that could not be set
up, coverage.py too old for `coverage json`), the reason names it instead of a measure command:
`missing footprints: java .: per-test footprints need javac (a JDK): … (level 0 data only)`.
A section that is not judged is printed with its reason and never counts as clean in the gates (§4.5).
`gates.require` (config) turns "not judged" into exit 4; so does naming the section in `--only` (its
layers join `gates.require`: `refine --only kills` on a store without mutants exits 4, plain `refine`
prints the reason and exits 0 or 3). The hints name the flag to add (`run coderefinery measure
--mutants`), not the call: the suite and its command are the caller's. assay, refine and `store merge`
also list the test files no stored suite ran (`Not run by any suite`, advice; design-monorepo §13.3 G1).

### 2.6 store merge, stats, history, decide, export, update, version (diff removed)

- `diff`: **removed** (design-monorepo R3, §13.11). It measured the head in impact mode against a base
  snapshot from the store, a bundle, a cache or a temporary checkout, then classified findings (§4.4).
  `measure --base REF --gate` per (project, suite) and `store merge --gate` for the union replace it;
  `coderefinery diff` is an unknown command (exit 1).
- `store merge [STORE ...] --into STORE [--base REF --gate [KEY=VALUE]]`: unions the head runs of
  parallel jobs' stores of one commit (each restored from the same baseline) into one store and one
  snapshot. Each (project, suite) comes from the store that measured it; two stores that measured it: the
  newest run wins, with a note; stores of different commits, or of a commit the checkout is not at, are
  refused. An absent `--into` starts as a copy of the first input; an input may be a gzipped bundle (path
  or URL). With `--gate`, it judges the union: each project's metrics over every suite, repo-wide totals,
  the finding ratchet over the union (cross-suite kills) and every item a per-call gate deferred (§4.5).
  Without `--gate`, it is how main's parallel jobs build one baseline store. With no input stores it judges
  `--into` as it is. It writes no history and lists the test files no merged suite ran.
- `stats` (owner decision 2026-12-22): the numbers of the latest measured snapshot (the working tree's when
  measure stored it, else the newest complete one with runs), read from the store. **Read-only**: it runs no
  tests and writes no snapshot, finding or history line (`measure --record` stays the only writer of history;
  opening the store indexes the history files, as every command's open does). Every metric is defined once in
  `internal/stats`, which the per-call gate (`stats.Own`), the merged gate (`stats.ReadUnion`,
  `stats.TallyUnion`) and record lines read, so the three agree for one snapshot:

  | key | text | what | layer |
  |---|---|---|---|
  | `coverage` | Cov% | hit ÷ executable lines, % | coverage |
  | `arm_coverage` | Arms% | taken ÷ reported branch arms, % (granularity `branch` or `branch-count` only: Istanbul, coverage.py arcs, llvm-cov `--branch`, JaCoCo counts; Go blocks, JaCoCo probes, llvm regions and line-only reports have none) | coverage |
  | `e2e_coverage` | E2E cov% | the e2e suites' line coverage, kept apart | coverage |
  | `functions` | Fns | functions assay scored (React entries one each) | assay |
  | `crap_max` | CRAP max | the highest CRAP of a function whose coverage was judged | assay |
  | `crap_over` | CRAP≥ | functions at or over `thresholds.crap` (assay's findings) | assay |
  | `dup_pairs` | Dups | duplicate pairs at or over `thresholds.dry`, counted at the pair's first file (file and function rows: at both) | assay |
  | `mutants`, `killed`, `survived`, `uncovered` | Mutants, Killed, Survived, Uncov | sites by outcome; `killed` includes the sentinel kills | mutants |
  | `timeout`, `memory`, `build` | `<timeout>`, `<memory>`, `<build>` | killed by that sentinel, no test (printed when some row has one) | mutants |
  | `mutation_score` | Score% | killed ÷ every site, % | mutants |
  | `kill_rate` | Kill% | killed ÷ (killed + survived), % | mutants |
  | `tests`, `failed`, `flaky` | Tests, Failed, Flaky | test cases (no parents); failed printed when some row has one | results |
  | `zero_kill`, `shadowed` | Zero-kill, Shadowed | refine's test findings | refine |
  | `lost_guards` | Lost guards | refine's lost guards (§2.4): sites the baseline killed that no test runs now, in the scope's files; only once refine judged them against a baseline (printed when some row has one) | refine |
  | `suite_s` | Suite s | the suites' results seconds | results |
  | `logged_errors`, `logged_warnings`, `swallowed` | Logged err, Logged warn, Swallowed | the signatures of each kind passing tests logged (§2.4, "Logged errors"), a signature two tests or suites of a project logged counted once; absent when a results run in scope captured none | results |

  Rows (`--by`, default `project`, or `repo` for a single-project repository, `suite` with `--suite`):
  `repo`, `project`, `file` and `function` rows count the **union over suites** (a line covered, an arm taken or a
  site killed when any suite that is not e2e did; sites named by `store.SiteKey`; e2e coverage apart in
  `e2e_coverage`); `suite` rows count **each suite's own runs** (`stats.Own`: the coverage of its project's files,
  every site its mutants run ran). The header says which. A project's tests, seconds and test findings are its
  suites'; file and function rows have no test metrics; a function row is one of assay's scored functions (its
  `crap_max` is its CRAP). Each row of `repo`, `project` and `suite` says when it was last measured: the commit and
  age of its newest run. Filters: `--project DIR`, `--suite PROJECT/SUITE` (file and function rows from that suite's
  own runs), positional repo-relative paths (the numbers keep to those files). `--sort METRIC` puts the worst first
  (lowest coverage, highest CRAP; a size largest first); `--top N` prints N rows (default all; 40 for file and
  function text). **Not judged**: a metric whose layer the scope lacks prints `–` with a footnote naming the
  measure call (`run coderefinery measure --project apps/web --suite dom --mutants -- <command>`) or the command
  (`not assayed: run coderefinery assay`) that adds it, never 0.
  `--base REF` adds base and Δ columns (▲ up, ▼ down, `=` none) from the snapshot the gates use
  (`impact.Baseline`: the merge base's, else the newest complete ancestor of it); base paths follow renames; a
  function or file only the baseline has prints `(gone)`. Without a baseline snapshot it says so the gate's way:
  `baseline: none · no baseline snapshot in the store (store cache missing): merge base <sha>`, and prints no base
  columns. `--changed` keeps the files the change touched, the functions with a changed line and the projects,
  suites or repository holding one (`internal/change`: since the baseline with `--base`, else since `HEAD`).
  Text: a one-line summary of the repository's numbers, the numbers' label, the baseline, an aligned table (one
  metric per line when there is one row), the footnotes. `--json`: `sections.stats` =
  `{"by", "numbers": "union"|"suite", "suites": ["project suite"], "e2e_suites", "project", "suite", "paths",
  "changed", "baseline": {"ref", "merge_base", "commit", "snapshot", "text"} | null, "summary": <row>, "metrics":
  [{"key", "title", "unit", "better", "layer"}], "rows": [<row>], "shown", "notes"}`, a row being `{"key",
  "project", "suite", "file", "namespace", "function", "line", "end_line", "metrics": {key: number}, "not_judged":
  {key: reason}, "base": {…}, "delta": {…}, "base_only", "measured": {"commit", "at", "age_s"}}` (empty fields
  left out; `findings` and `not_judged` of the envelope stay empty: stats judges nothing). Exit 0 on success
  (stats never gates), 1 on a usage error, no store at the store path, or no measured snapshot in it.
- `history`: one row per snapshot, newest first: commit, date, functions ≥ CRAP, dup pairs, mutation
  score (`mutation_score`: killed ÷ all sites), kill rate (`kill_rate`: killed ÷ (killed + survived)), survivors, offenders, suite seconds, layers. `--metric` prints one series; `--json` the lines;
  `--suite PROJECT/SUITE` prints one suite's own metrics (history schema 2, §4.1; a root project's suite is
  just its name). `--metric` plots any metric `stats` prints (schema 4 lines carry them all).
- `decide`: appends events to `.coderefinery/decisions/decisions.jsonl` (§4.2). KEY = a finding key, its
  8-char short id printed next to every finding (or 4+ leading digits), or a `*` pattern over the working
  tree's gate findings. A short id resolves among the findings stored on the working tree's snapshot: a
  lost guard's only after a run that judged it against a baseline (a gate run, or `refine --base REF`);
  after a plain `refine` take its full key (`lost-guard:<file>#…`). `--why` is required; `--who` defaults
  to `git config user.email`. `list --stale` shows decisions whose key matches no current finding; `prune`
  revokes them (only kinds assay or refine judged on the working tree count: a refine with no baseline
  judged no lost guard, so it never prunes a lost-guard decision).
- `export`: `--json` the snapshot (runs with their project, suite, runner and kind; layers; findings) as one
  document; `--sqlite` a compacted copy (`VACUUM INTO`) for ad-hoc SQL; `--bundle` a single-snapshot SQLite
  file, gzip, to a path or an HTTP `PUT` URL (the users' contract: any file or URL their CI moves;
  gunzipped, it is a store for `--store`). Default snapshot: the working tree's.
- `update [--check]`: unchanged (selfupdate). `version`/`--version`: tool, Go, SQLite and schema versions.

### 2.7 Exit codes and output

| exit | meaning (every command) |
|---|---|
| 0 | ok; no unaccepted finding at or over a threshold |
| 1 | usage, config, git or internal error (one line `coderefinery: <msg>`) |
| 2 | cannot measure: a test or build failed, the runner wrote no results, or a required tool/plugin is missing (one line names what to install). The call's data is still stored. `store merge --gate`: a merged suite failed |
| 3 | gate failed: an unaccepted finding at/over threshold; `measure --gate` / `store merge --gate`: a metric gate or the finding ratchet failed |
| 4 | not judged: a layer listed in `gates.require` is missing or stale, or a section named in `--only` |

`stats` exits 0 or 1 only: it never gates. The codes do not change with gates. Precedence when several apply: 2 over 3 (a failing suite is fixed
first; its data is still stored and judged), 3 over 4. A deferred item (§4.5) never changes the code of
the call that deferred it. The help of each command still says "other modules are still stored" on exit
2; the call's runs are what is stored.

Text on stdout (tables, worst first, each finding with its short id); progress and test output on stderr.
Machine format **JSON** (`--json`: `{"schema":1,"command","snapshot","sections","findings","not_judged"}`), not
EDN: encoding/json reads and writes it, jq/CI/the site read it, and config, history, decisions share it.

### 2.8 Config: `.coderefinery/config.json` (committed, optional)

JSON, decoded with `DisallowUnknownFields` so a typo is an error (exit 1). Rejected: TOML/YAML (no
stdlib parser; a hand parser is a second grammar to maintain), EDN (same), INI-like `k = v` (no
nesting for per-metric React limits). JSON has no comments; `"why"` strings on decisions carry
rationale instead. `--set` addresses the same dotted keys. Keys and defaults:

| key | default | key | default |
|---|---|---|---|
| `thresholds.crap` | 10 (offends at ≥) | `thresholds.dry`, `thresholds.jsx` | 0.8 (≥; upstream's 0.82 only in the oracle) |
| `dry.min-lines` / `min-nodes` | 4 / 20 | `jsx.min-elements` / `min-nodes` | 4 / 40 |
| `react.<metric>` | design-react §5 (props 7 … nested 0; elements, inline-* off) | `refine.own-coverage` / `own-score` / `same-path` | 0.8 / 0.8 / 0.9 |
| `mutants.confirm-survivors` / `mutants.confirm-kills` | true / true | `mutants.react` | true |
| `mutants.canary-repeats` | 1 (0–10: unmutated runs beside the canary; with confirm-kills) | `mutants.memory-factor` / `mutants.min-memory-mb` | 4 (≥ 1) / 1024 (≥ 1): a mutant run's process tree may hold max(min-memory-mb, factor × the canary's peak) MB, capped by 0.6 × RAM / workers, else `<memory>` (§2.2) |
| `mutants.limits` | `"per-test"` (or `"suite"`: every run the whole suite's limits, the behaviour before per-test limits; `--limits` beats it; §2.2) | `mutants.timeout-overhead-s` / `mutants.memory-overhead-mb` | null / null (measured; ≥ 0 when set): the seconds a narrowed run's timeout adds to factor × its tests' durations (else 3 × the canary's time beyond its tests), the MB its memory limit adds to factor × its tests' largest peak (else the canary's peak beyond the largest test's) |
| `react.split` | true (callbacks own CRAP rows) | | |
| `measure.inputs` | root lock/build files (§3.3) | `impact.ignore` | `["**/*.md","docs/**"]` |
| `impact.full-run-on` | build files, lockfiles, test config, fixtures dirs | `paths.include` / `exclude` | `[]` / crapper's skip list |
| `store.keep` | 20 snapshots | `store.max-mb` / `work.max-mb` | 1024 / 4096 |
| `store.path` | `.coderefinery/coderefinery.db` (§3.2; relative to the root) | `mutants.attribution` | `"complete"` (or `"own-project-first"`; design-monorepo §9.2). Top level only: the per-project form is not built |
| `mutants.scope` | `"project"` (or `"covered"`: also mutate the other projects' files the suite's coverage ran; `--mutants-scope` beats it; design-monorepo §13.12) | `projects.<dir>.mutants.scope` | the same, for one project's calls; beats `mutants.scope` |
| `mutants.engine` | `"mirrors"` (or `"schemata"`: Go `go test` calls only, one build with every mutant behind a switch and `-overlay`, no mirrors; other runners and calls with coverage flags stay on mirrors; docs/design-mutants-engine.md) | `projects.<dir>.mutants.engine` | the same, for one project's calls (e.g. a project whose tests write into the tree keeps `mirrors`) |
| `gates.*` | see below | | |

**Removed keys** exit 1 and name their replacement: `measure.test-command` (pass the test command after
`--`), `ratchet.worsened` (`gates.findings.worsened`), `gate.require` (`gates.require`), `diff` and
`diff.base` (`coderefinery measure --base REF --gate`).

**`gates`**, one section for every gate (design-monorepo §11.3).

| key | default | meaning |
|---|---|---|
| `gates.coverage.no-drop` / `.tolerance` / `.min` / `.changed-lines` | off / `0` / off / off | line coverage %: not below the baseline by more than `tolerance` points; at least `min`; at least `changed-lines` % of the executable lines the change adds or edits |
| `gates.mutation.no-drop` / `.tolerance` / `.min` / `.changed-lines` | off / `0` / off / off | kill rate % (killed ÷ (killed + survived); the gate row is `kill-rate`), same rules; `changed-lines` = the kill rate of mutants on added or edited lines |
| `gates.crap.no-drop` / `.tolerance` / `.max` | off / `0` / off | count of functions at or over `thresholds.crap` |
| `gates.duplication.no-drop` / `.tolerance` / `.max` | off / `0` / off | count of duplicate pairs at or over `thresholds.dry` |
| `gates.findings.new` / `.worsened` / `.newly-judged` | `"fail"` / `"warn"` / `"warn"` | the finding ratchet (§4.4 step 5); a first-judged finding fails only on a changed line |
| `gates.findings.coverage-ignore` | `"warn"` | an ignore pragma added on a changed line (design-monorepo §13.4) |
| `gates.findings.logged-error` / `.swallowed` / `.logged-warning` | `"fail"` / `"fail"` / `"warn"` | what passing tests logged (§2.4): a new signature of a kind gates only when `new` and its kind's rule both fail; `warn` lists it (refine alone does not exit 3 on it either) |
| `gates.require` | `[]` | layers that must be judged (exit 4): `results`, `coverage`, `footprints`, `mutants`, `renders` |
| `gates.projects.<dir>` / `gates.projects.<dir>.suites.<name>` | – | overrides of any key above; suite beats project beats top level; `--gate KEY=VALUE` beats all |

`thresholds.*` still decide what a finding is; `gates.*` decide what fails. The defaults keep today's
behaviour: only new findings fail, and no metric gate is on until the config (or `--gate KEY=VALUE`) sets one.

Gates per kind: CRAP ≥ threshold; dup/jsx score ≥ threshold; react metric > limit; every survivor;
every zero-kill or shadowed test; every dup-test pair ≥ `thresholds.dry`; every signature passing tests logged
(error and swallowed; warning when `gates.findings.logged-warning` is `fail`). Footprint findings, levels and
untested arms are advice (reported, never gated), as today.

## 3. The store

### 3.1 Decision: SQLite through `modernc.org/sqlite`

The one exception to stdlib-only: `modernc.org/sqlite` (v1.62.0, SQLite 3.54.1, C transpiled to Go,
runs SQLite's own test suite). Only `internal/store` imports `database/sql` and the driver
(`internal/store/imports_test.go` parses every import of the module and checks go.mod's require list);
harness/ and bench/ stay stdlib-only. Probe
(`.local/scratch/sqlite-probe`, not in the repo): `CGO_ENABLED=0` builds and cross-compiles to
linux/amd64, linux/arm64, darwin/amd64 (darwin/arm64 native); compiled in and working: WAL, STRICT
(type errors rejected), expression and partial indexes, generated columns, JSON1 + JSONB, FTS5 (incl.
trigram tokenizer), R*Tree incl. `rtree_i32`, STAT4 + `ANALYZE` + `PRAGMA optimize`, DBSTAT, math and
window functions, UPSERT/RETURNING, `VACUUM INTO`, ATTACH (10), Go scalar functions
(`RegisterDeterministicScalarFunction`). Cost: +3.0 MB stripped (minimal program 3.41 → 6.40 MB; today's
stripped binary 9.78 MB → ≈12.8 MB), 9 transitive modules (modernc libc/mathutil/memory, x/sys,
google/uuid, go-humanize, go-isatty, go-strftime, bigfft), pinned by go.sum, `go mod verify` in CI.
Speed: 1 M rows inserted in one transaction in 0.54 s; an R*Tree + bitset query over 100 k
(test, file) footprint rows in 10 ms; those rows take 4.8 MB.
Rejected: mattn/go-sqlite3 (cgo breaks the static cross-compiled releases), ncruces/go-sqlite3 (SQLite in
a wasm runtime: another VM in the binary), versioned JSON files (no indexes, hand-written overlap queries,
whole-file rewrites), bbolt/badger (KV, no planner), git notes or a committed store (bloat, conflicts).

### 3.2 Layout and git

Every CLI output lives in `.coderefinery/` (upstream's `.metrics/` name is gone):
```
.coderefinery/config.json                       config (§2.8), committed
.coderefinery/coderefinery.db (+ -wal, -shm)    the store: a rebuildable cache, never committed
.coderefinery/history/<YYYY-MM>.jsonl           append-only history (§4.1), source of truth, may be versioned
.coderefinery/decisions/decisions.jsonl         append-only decision events (§4.2), source of truth, may be versioned
.coderefinery/work/                             collector files, raw reports (--keep-raw); cleared per run
.coderefinery/work/raw/<lang>/<project>/<suite>/ one call's raw reports and generated files
.coderefinery/work/workers/<n>/                 mutation workers (§3.7), removed when the run ends
```
The store's path is configurable: `--store PATH` > `$CODEREFINERY_STORE` > `store.path` >
`.coderefinery/coderefinery.db` (the first two relative to the working directory, `store.path` to the root;
history, decisions and work files always stay under the root). Locally the default stays gitignored. CI restores a store from its cache
and points `--store` at it; only CI runs on the baseline branch save the store that becomes the next
baseline; pull-request jobs never save it. The baseline of `--base REF` is the store's snapshot of the
merge base (else the newest stored ancestor of HEAD), never a checkout measured on the fly. SQLite stays:
DuckDB was considered and rejected, because its Go driver needs cgo and the release cross-compiles every
target from one machine with `CGO_ENABLED=0`.
`.gitignore` (the skill prescribes exactly this; verified in a scratch repo: a plain `.coderefinery/`
line cannot be re-included, git never descends into an excluded directory):
```
/.coderefinery/*
!/.coderefinery/config.json
!/.coderefinery/history/
!/.coderefinery/decisions/
```
plus `.gitattributes`: `/.coderefinery/history/*.jsonl merge=union` and `/.coderefinery/decisions/*.jsonl
merge=union` (appends from two branches merge without conflict). When `.coderefinery/coderefinery.db` is not
ignored, every command prints that block once on stderr. Config stays inside the folder: one place for
everything coderefinery owns; the only cost, a root file being easier to spot, does not outweigh it.

### 3.3 Keys

- **snapshot** = (commit, tree hash): sha256 over sorted `(path, blob sha)` of tracked and untracked-not-ignored
  files (`git ls-files`, `git hash-object` for modified ones; outside git a sha256 walk); deterministic per clean commit.
- **run** = one layer measured for one module (since schema 5: for one (project, suite), below): (module, layer, input hash, producer version, options hash).
  Input hash = sha256 over the module dir's files, `measure.inputs` (root `go.work`, lockfiles,
  `package.json` of a workspace root, parent `pom.xml`), and local path dependencies the manifest
  names (`go.mod replace ../x`, `file:`/`workspace:` deps, Cargo `path =`), plus the toolchain line
  (`go version`, python + coverage + pytest-cov versions, node + runner version, JDK, rustc).
- Producer version: a per-layer integer bumped when a collector's semantics change; the tool version is recorded, not a key.
- A run belongs to (project, suite): schema 5 adds `suite(id, module_id, name, runner, kind)`
  and `run.suite_id` (design-monorepo §11.1). The suite name and the **sha256 of the command** go into the
  canonical options (the command text is never stored). The input hash folds the project dir's files, every
  repo file the stored run's results or coverage name (coverage is repo-wide), `measure.inputs` and the
  runner's toolchain line; the manifest-named local path dependencies above are no longer needed.

### 3.4 Schema (STRICT tables; `PRAGMA user_version` = schema version, 11 since logged errors)

Frozen on Day 0 in `internal/store/migrations/001_schema.sql` (summary and Go API: `internal/store/README.md`).
Columns as built; `NOT NULL` defaults and CHECKs omitted here:
```sql
meta(key TEXT PRIMARY KEY, value TEXT)                                -- created_by, migrated_by, schema
snapshot(id INTEGER PRIMARY KEY, commit_sha TEXT /*'' outside git*/, tree_hash TEXT, dirty INT, tool TEXT, created TEXT, complete INT, UNIQUE(commit_sha, tree_hash))
module(id INTEGER PRIMARY KEY, dir TEXT, lang TEXT, tool TEXT, UNIQUE(dir, lang))
run(id INTEGER PRIMARY KEY, module_id INT REFERENCES module, layer TEXT CHECK(layer IN ('results','coverage','footprints',
    'mutants','renders')), input_hash TEXT, producer INT, options TEXT /*canonical json*/, tool TEXT, status TEXT /*ok|failed|error*/,
    note TEXT, seconds REAL, created TEXT, complete INT, UNIQUE(module_id, layer, input_hash, producer, options))
snapshot_run(snapshot_id INT REFERENCES snapshot ON DELETE CASCADE, run_id INT REFERENCES run ON DELETE CASCADE, carried INT, PRIMARY KEY(snapshot_id, run_id)) WITHOUT ROWID
file(id INTEGER PRIMARY KEY, path TEXT UNIQUE)
file_version(id INTEGER PRIMARY KEY, file_id INT, blob TEXT, lines INT, UNIQUE(file_id, blob))
func(id INTEGER PRIMARY KEY, fv_id INT, ns TEXT, name TEXT, form TEXT, start_line INT, end_line INT, start_byte INT, end_byte INT,
     cc INT, digest TEXT, UNIQUE(fv_id, ns, name, start_line))
func_span USING rtree_i32(id, fv_lo, fv_hi, line_lo, line_hi)        -- changed line -> enclosing function (trigger-maintained)
unit(id INTEGER PRIMARY KEY, fv_id INT, ord INT, uid TEXT, kind TEXT, line INT, col INT, end_line INT, end_col INT, to_line INT,
     arm INT, arms INT, type TEXT, UNIQUE(fv_id, ord), UNIQUE(fv_id, uid))   -- ord append-only per file version
unit_span USING rtree_i32(id, fv_lo, fv_hi, line_lo, line_hi)        -- line range -> units (trigger-maintained)
test(id INTEGER PRIMARY KEY, run_id INT, key TEXT /*testresult id*/, locator TEXT, file TEXT, suite TEXT /*json*/, name TEXT, base TEXT,
     parent INT, status TEXT, duration REAL, flaky INT, failure TEXT, peak INT /*schema 10: resident bytes, 0 = not measured*/, UNIQUE(run_id, key))
cov(run_id INT, fv_id INT, granularity TEXT, exec BLOB, hit BLOB, units BLOB, taken BLOB, parsed INT /*schema 9: exec is our parser's*/, PRIMARY KEY(run_id, fv_id)) WITHOUT ROWID
cov_method(run_id INT, fv_id INT, name TEXT, line INT, covered INT, missed INT)            -- JaCoCo instr.; Cloverage forms alike
footprint(test_id INT, fv_id INT, lines BLOB, units BLOB, setup_lines BLOB, setup_units BLOB /*schema 2*/, PRIMARY KEY(test_id, fv_id)) WITHOUT ROWID
target(test_id INT, fv_id INT, line INT /*0 = whole file*/, name TEXT, func_id INT NULL, PRIMARY KEY(test_id, fv_id, line)) WITHOUT ROWID
mutant(id INTEGER PRIMARY KEY, run_id INT, func_id INT, site TEXT, line INT, start_byte INT, end_byte INT,
       op TEXT, original TEXT, replacement TEXT, label TEXT, outcome TEXT CHECK(outcome IN ('killed','survived','uncovered')),
       sentinel TEXT, narrowed INT, carried_from INT, nth INT /*schema 4*/, UNIQUE(run_id, func_id, site))   -- sentinel ''|'<timeout>'|'<memory>' /*schema 7*/|'<build>'
kill(mutant_id INT, test_key TEXT, PRIMARY KEY(mutant_id, test_key)) WITHOUT ROWID
render(run_id INT, path TEXT, ns TEXT, component TEXT, renders INT, mounts INT, updates INT, total_ms REAL, max_ms REAL, PRIMARY KEY(run_id, path, component))
log(run_id INT, test TEXT /*testresult id, '(suite)'*/, kind TEXT CHECK(kind IN ('error','warning','swallowed')), signature TEXT, sample TEXT,
    file TEXT, line INT, count INT, PRIMARY KEY(run_id, test, kind, signature))   -- schema 11: what a results run's passing tests logged
finding(id INTEGER PRIMARY KEY, snapshot_id INT, layer TEXT, kind TEXT, key TEXT, short TEXT, severity TEXT, file TEXT, line INT,
        value REAL, threshold REAL, over INT, detail TEXT /*json*/, UNIQUE(snapshot_id, key))
not_judged(snapshot_id INT, layer TEXT, section TEXT, reason TEXT, PRIMARY KEY(snapshot_id, section))
crap_row(snapshot_id INT, path TEXT, ns TEXT, name TEXT, start_line INT, end_line INT, cc INT, coverage REAL NULL, crap REAL NULL,
         kind TEXT, PRIMARY KEY(snapshot_id, path, ns, name)) WITHOUT ROWID   -- schema 8: every function assay scored
decision(seq INTEGER PRIMARY KEY, key TEXT, verdict TEXT, who TEXT, why TEXT, at TEXT, expires TEXT, commit_sha TEXT, src TEXT, line INT, UNIQUE(src, line))
history(seq INTEGER PRIMARY KEY, at TEXT, commit_sha TEXT, tree_hash TEXT, branch TEXT, event TEXT, tool TEXT /*schema 3*/, layers TEXT, totals TEXT /*json*/,
        src TEXT, line INT, UNIQUE(src, line))
text_import(path TEXT PRIMARY KEY, size INT, sha256 TEXT, lines INT)
search_doc(id INTEGER PRIMARY KEY, kind TEXT /*test|finding|decision*/, key TEXT, text TEXT, UNIQUE(kind, key))
search USING fts5(key, text, content='search_doc', content_rowid='id', tokenize='trigram')  -- triggers on test, finding, decision
```
Indexes: `test(key)`, `kill(test_key)`, `mutant(func_id, site)`, `footprint(fv_id)`, `cov(fv_id)`, `finding(kind, key)`,
`finding(short)`, `decision(key, at)`, expression indexes `history(json_extract(totals,'$.crap_over'))` and the other
history totals `history` prints. Bitsets are little-endian, bit k = line k or unit ordinal k, trailing zero bytes
trimmed; Go scalar functions `bits_any(a,b)`, `bits_count(a)`, `bits_and_count(a,b)`, `bits_has(a,k)`, `bits_or_count(a,b)`,
`bits_jaccard(a,b)`, `bits_and(a,b)`, `bits_or(a,b)` and the aggregate `bits_union(a)` do overlap, Jaccard (same path),
union and own-coverage in SQL. `ANALYZE` when the first snapshot completes; `PRAGMA optimize` on close after a write.

Day 0 changes to the first draft, each forced by building it: `snapshot.commit_sha` is `''` outside git (a NULL
never conflicts, so UNIQUE would not dedupe); `run` records `tool` and a one-line `note` (degradation, cannot-measure
reason); `cov_unit` merged into `cov`, which now also stores the unit **universe** the tool reported (coverage.py with
and without arcs, Go blocks and Istanbul arms differ per run, not per file); `unit.uid` keeps the collector's unit id
(footprints name units by it) and ordinals are append-only per file version so stored bitsets stay valid; `unit.of`
is `arms` (OF is an SQL keyword); `test` keeps `locator`, `suite`, `name` so `testresult.Case` round-trips; `target`
keeps file-level targets (line 0) and lines not yet resolved to a function; `kill` joins on the canonical test id,
because a mutants run is carried independently of the results run whose test rows it would name; `mutant.label`
(React operators); `func` keeps byte spans (mutate needs them); `finding.severity`; `not_judged.layer` (assay and refine
each replace their own rows); `history.branch`/`layers` (they are in the line); the FTS table is external-content over
`search_doc`, kept by triggers, so a key is indexed once however many runs hold it.

### 3.5 Writes, atomicity, invalidation, size

- Open: `journal_mode=WAL`, `foreign_keys=1`, `busy_timeout=5000`, `auto_vacuum=INCREMENTAL` at creation (plus a
  `VACUUM` of the empty file: the WAL switch already wrote page 1). Writes go through one connection that begins
  `IMMEDIATE`; reads through a `query_only` pool. A process that only reads never takes the write lock: text is
  re-imported only when a file changed, and `PRAGMA optimize` runs on close only after a write.
  Tests run with **no** transaction open; each module's layer is parsed in memory, then written in one
  `BEGIN IMMEDIATE` transaction with `run.complete=1` last. The snapshot gets `complete=1` when measure
  ends. Readers use only complete runs, so a crash leaves the previous state; WAL lets assay read during a measure.
- Carrying = a `snapshot_run` row pointing at an existing run (`carried=1`): zero copy.
- Mutants carry per site when the function digest is unchanged **and** every killer test's key still
  exists with an unchanged test-file blob; survivors carry only when no test whose footprint covers the
  site (no footprints: no test file of the module) changed. Everything else re-runs. A site is matched
  to its previous row by its function (path, namespace, form, rank among the form's functions), its line
  counted from the function's first line and its mutation, numbered only among equal ones on that line;
  never by which other sites the previous run stored (an impact run stores only those it judged). Equal
  mutations on one line the previous run stored only some of match none.
- Invalidation: different input hash or producer ⇒ new run; schema older ⇒ embedded migrations
  (`internal/store/migrations/NNN_name.sql`, one transaction, `user_version` bumped); schema newer ⇒ exit 1
  `store built by a newer coderefinery`; a migration script failing on the data, or a file that is not a database or
  is corrupt, renames the DB to `coderefinery.db.broken-<ts>` and rebuilds (it is a cache; history and decisions
  re-import from text). Busy, locked and I/O errors never do: renaming a store another process uses would lose it.
- Size: after measure, drop snapshots beyond `store.keep` (newest kept; the current base kept), delete
  unreferenced runs and file versions, `PRAGMA incremental_vacuum` when freelist > 25 %, `VACUUM` when
  `page_count × page_size` exceeds `store.max-mb` (the same number DBSTAT sums, without the scan).
  Raw reports are never stored (normalized only) unless `--keep-raw`, and then only in `work/`.

### 3.6 DB ↔ text consistency (history, decisions)

Text is the source of truth; the tables are an index. Write: append the JSON line to the file
(`O_APPEND`, one `write`, fsync), then insert the row and update `text_import` in one transaction.
Open: for each `history/*.jsonl` and `decisions/*.jsonl`, compare (size, sha256) with `text_import`;
when only appended (stored prefix hash still matches) import the new lines, otherwise re-import that
file. A crash between the two steps, a `git checkout`, a union merge or a hand edit all converge on the
next open. Deleting the DB loses only measured data.

### 3.7 Mutation workers inside the project (`.coderefinery/work/workers/`)

- Shape: a worker mirrors the root (Cargo finds the mirrored workspace root first; `../x` resolves), copies
  source and test dirs (`cp -c` / `--reflink=auto`, else a copy), links only dependency dirs (`node_modules`,
  `.venv`, build caches) and never mirrors `.coderefinery/`, so workers do not nest. The canary stays (§6 bug 5).
- Discovery in the real tree: Go `./...` skips dot dirs; Cargo, Maven, Gradle list members; pytest's default
  `norecursedirs` has `.*` and measure adds `--ignore=.coderefinery` (a project's own list replaces the
  default); Vitest `--exclude '.coderefinery/**'` (appends) and the same in the generated configs'
  `coverage.exclude`; Jest its resolved `testPathIgnorePatterns` (`--showConfig`) plus `/\.coderefinery/`;
  Mocha `--ignore '.coderefinery/**'`; node:test explicit globs. Every real-tree run (suite, per-test,
  renders) happens **before** workers exist, and a result whose file is under `.coderefinery/` is dropped
  with a note. tsc, eslint and IDE watchers are the user's to exclude (README note).
- Size and cleanup: ≤ `--max-workers` workers, fewer when copies would pass `work.max-mb`; each is deleted when
  its file is done. Cleanup removes exactly `<root>/.coderefinery/work/workers`, a path built from constants
  and checked to lie inside the root (never from config or input), at the start and end of every run:
  `store.ClearWork(root, store.Workers)` (also `store.Raw`, `store.Work`), which refuses a relative root and any
  symlink on the way, `.coderefinery` included.
- Isolation: each worker's runs get `TMPDIR`, `TMP` and `TEMP` = `<system temp>/coderefinery-worker-<hash of
  the worker path>`, so two workers' tests writing one temp path cannot fail each other (benchmarks 2026-11-09
  bug 2). Not inside the worker: a test's temp project would then sit in the user's git repository and under
  `.coderefinery/` (the ratchet's own canary failed that way). Emptied when the worker is made and after a
  killed run, removed with the workers; entries are removed through an `os.Root` on the dir. A run is its
  own session; on timeout, over its memory limit, for the system's memory (§2.2 `<memory>`) or on
  interruption (SIGINT/SIGTERM cancel measure's context) its whole process tree is stopped, walked by parent
  pid and killed group by group, since a runner such as nextest gives each test its own process group (bug 1).

## 4. History, decisions, gates

### 4.1 History line (schema 4; schemas 1 to 3 still read)

**Who writes history.** Only explicit actions: `measure … --record` (one line per call) and the decision
commands (`decide accept` etc., which write `.coderefinery/decisions/`). measure without `--record`,
assay, refine and `store merge` write none, and CI never records (design-monorepo §13.3 G6): the user
records locally and commits the lines. The readers that used history lines moved to the store: `decide
list --stale` / `prune` read the store's findings and `not_judged` rows. History serves the trend and the
no-cache fallback of the `no-drop` gates (§4.5).

A schema 2 line (design-monorepo §11.4), appended to `<YYYY-MM>.jsonl`:
`{"schema":2,"at":"…","commit":"…","tree":"…","branch":"main","event":"record","tool":"…","project":"apps/web",
"suite":"dom","layers":["coverage","footprints","mutants","results"],"metrics":{"coverage":…,"crap_over":…,
"dup_pairs":…,"failed":…,"killed":…,"mutants":…,"score":…,"seconds":…,"survived":…,"tests":…,"uncovered":…},
"totals":{"failed":…,"killed":…,"mutants":…,"score":…,"suite_s":…,"survived":…,"tests":…,"uncovered":…}}` (`kind` is
present when the suite declared one). `metrics` are the suite's own
numbers (coverage of the project's files, score = killed / (killed + survived)); `crap_over` and
`dup_pairs` are present only when assay ran before the call. `totals` are the repository's.

**Schema 4** (2026-12-22, with `stats`): `metrics` and `totals` carry every metric `stats` defines (§2.6) that
its layer measured: `metrics` are the suite's own row of `stats --by suite`, `totals` the repository's row of
`stats --by repo` (the union over suites: a site two suites mutate counts once, and coverage is the union's;
before schema 4 totals summed the runs and left coverage out). The suite's seconds are `suite_s` (`seconds`
before); `crap_over` and `dup_pairs` are present once assay judged the snapshot, `functions` and `crap_max` once
it stored its scored functions, `zero_kill` and `shadowed` once refine judged the kills. `history --metric NAME`
plots any of them; older lines read as before (`seconds` reads as `suite_s` under `--suite`).

Schema 1 lines (`"event":"measure|assay|refine|diff"`, `totals` only), which every measure, assay, refine
and diff appended before R2, stay readable: `history` folds them with schema 2 lines to the latest line
per (commit, tree); they cannot serve a per-suite `no-drop`. `tool` (schema 3 of the store,
`003_history_tool.sql`) is the version that wrote the line.

### 4.2 Decisions
Events: `{"schema":1,"key":"crap:src/shop/cart.py#shop.cart.Cart/total","verdict":"accept|revoke","who":"…","why":"…",
"at":"…","expires":"2027-01-31"|null,"commit":"…"}`; state = last event per key. Accepted findings print
`accepted (who: why)` and never gate; expired ones gate again. Only `decide` writes; review is the PR diff.

### 4.3 Finding keys (line-number-free, so they survive edits)

| kind | key |
|---|---|
| `crap` | `crap:<file>#<ns>/<name>` (React entries: `<unit>#useEffect#1`, `<unit>.onX`) |
| `dup`, `jsx`, `dup-test` | `<kind>:<a>|<b>`, a/b = `<file>#<ns>/<name>` (jsx: `<file>#<unit>>tag path`), sorted |
| `react` | `react:<file>#<unit>#<metric>` |
| `survivor`, `uncovered`, `lost-guard` | `<kind>:<file>#<ns>/<form>#<op>:<original>→<replacement>#<n>` (n = ordinal among identical sites in the form, every site of the file counted: `mutant.nth` - 1, schema 4; rows before it are numbered from the stored ones) |
| `zero-kill`, `shadowed` | `<kind>:<test key>` |
| `logged-error`, `logged-warning`, `swallowed` | `<kind>:<project>#<signature>` (§2.4, "Logged errors": the project's dir, `.` the root; one key whichever tests and suites logged it) |
| advice kinds | `retested:…`, `only-guard:…`, `same-path:…`, `same-assertion:…`, `arm:…`, `level:…` |

Renames: `git diff -M` maps base paths to head paths before keys are compared.

### 4.4 The gates' algorithm (built as `diff`, now `internal/gate`)

`diff` is removed (design-monorepo R3); its algorithm lives in the gates (§4.5), as built: step 1's base
snapshot comes only from the store at `--store` (the merge base's snapshot, else the newest stored
ancestor of the merge base, else committed history for the `no-drop` gates); `--base-bundle`,
`work/basestore` and the temporary checkout are deleted. Step 3 runs per (project, suite) and only with
`--affected` (design-monorepo §10). Steps 2, 4 and 5 stay: the change set (`internal/change`), assay +
refine on the head, and the classification (`internal/gate`). Step 6's exit codes stay. The steps below
are diff's as built in Phase 3–4, kept for the algorithm; their base-resolution and module wording is
history, `ratchet.worsened` reads `gates.findings.worsened` and `gate.require` reads `gates.require`.

1. B = merge-base(HEAD, base). Base snapshot S_B: a clean snapshot of B in the local store that assay
   and refine judged (their history lines, or stored rows), else `--base-bundle`, else the last diff's
   `work/basestore` for the same B, tool and config, else measure B in a `git worktree` under
   `.coderefinery/work/base` (slow; printed), seeded with the store's unjudged snapshot of B so
   measure carries its runs, assayed and refined with the head's config, kept in `work/basestore`.
2. Change set: `git diff -M -U0 B` (plus working tree) → per file the head-side changed lines, the
   base-side deleted/modified lines and a base→head line map from the hunks.
3. Impact (Phase 4): run tests that (a) are new or in changed test files, (b) have a base footprint
   touching a base-side changed line (`unit_span`/`func_span` R*Tree + `bits_any`; a pure insertion
   uses its enclosing base function), (c) have no footprint in S_B. Run the **whole module** when a
   changed file matches `impact.full-run-on`, is not a source file and not in `impact.ignore`, or the
   module's language has no per-test collector. Unselected tests' results and footprints are carried,
   remapped through the line map. Mutants: sites in functions whose digest changed, plus the carry rules of §3.5.
   Built (`internal/impact`, `measure/impact.go`), with what building it forced: (b) widens a hunk to
   every base function enclosing it (crap's readers on `git show B:path`), so a carried test never ran a
   changed function and its lines map; lines outside functions match line by line (`TestsTouching`).
   Added: (d) tests using a deleted file; a changed test helper no test lives in runs the whole module
   (which tests import it is not recorded); a changed, added or renamed source file whose coverage only
   a run can tell gets one anchor test (the cheapest), JS/TS one that loads each changed file (Istanbul
   reports loaded files only). Python selection is a deselect plugin, so collection (import-time
   coverage) is whole. Carried coverage = run ∪ carried footprints ∪ what S_B ran outside every test;
   units map by structure at the mapped lines; JaCoCo method counters only when they cannot mix; any
   row that does not map exactly runs the whole module (the note names it). A bundle of an ancestor of
   HEAD is a valid base. Mutants in impact mode: only functions the change touches run; a kill carries
   while its killers exist and none is new or in a changed test file, a survivor while no such test
   covers it; a site S_B never judged is left out (a base without mutants mutates changed functions
   only). Proven: `TestImpactSelectionIsEquivalentToAFullRun` (§7); against a base that is itself an
   impact run (CI's chain): `TestImpactChainMutatesOnlyTheChangedFunctionAgainstAnImpactBase`.
4. assay + refine on the head snapshot (whole tree, carried data included).
5. Classify each head finding over threshold against S_B's findings by key: **new** (absent or under
   threshold in base) → regression; **worsened** (both over, head worse; also a lower mutation score of a
   function, a test newly shadowed) → `ratchet.worsened`: `warn` (default) reports it and passes, `fail` exits 3;
   **fixed** (base over, head not) → improvement; **improved** (both over, head better) and
   **unchanged** are listed; accepted keys (the head key or its base key before a rename) never gate
   and are listed. **newly judged** (owner decision 2026-11-09): a head survivor that would be new, in a
   function S_B has no mutant of (never mutation-tested there; the function is the longest head
   mutation-score Ref its key starts with, S_B's refs moved through the rename map), is new only on a
   line the change added or modified (the hunks); on any other line it is newly judged: listed (text
   section, the `newly judged` count, class `newly-judged` in `--json` and the history line), never
   gating, whatever `ratchet.worsened`. Once S_B has mutants of the function the rules above apply. Only
   survivors need it: a file S_B has no coverage for leaves S_B's crap section not judged (assay), which
   is the one-sided section rule below; the static kinds are judged everywhere; a test the base never
   saw kill anything is already zero-kill there. A function moved to another file keeps its finding
   when it is the only candidate (same kind and subject). A gate section not judged in head but judged in base is not judged
   (exit 4, with the measure command; built so: the head is measured at the base's levels, so a
   missing head layer means `--no-measure` or a failed collector, and the hint is the fix); not
   judged in base ⇒ head findings of that kind in changed code count as new, the others are not
   judged (exit 4); not judged on both sides blocks only through `gate.require`.
6. Exit 3 on any regression, else 4 on a section not judged as above. No separate baseline file: the base snapshot **is** the baseline, so main's
   published snapshot tightens it as improvements merge.

CI (coderefinery's own, built: `ci.yml` job `ratchet`, docs/release.md "Store bundles"; since R3,
design-monorepo §13.11): main runs its one suite, `measure --store $STORE --per-test --project . --suite test
-- go test ./...` (with main's previous bundle gunzipped into `$STORE` first; no mutants on a push), then `assay` and `refine` with `--report-only`, and `export --bundle`; wrangler (API
token) uploads it to `coderefinery-releases` at `stores/<commit>.bundle` (+ `stores/main/latest`,
`stores/main/index`, last 30 kept). A pull request gunzips the bundle of its merge base (else
`main/latest` when it is an ancestor of HEAD) into its store and runs `measure --store $STORE --base
origin/<base> --affected --gate` on the same call, adding `--mutants` when a baseline was restored; its
exit is the job's. Without a bundle the suite runs whole and `no-drop` falls back to committed history.
Pull requests never upload. A push runs no mutants (mutating everything changed since the last published
bundle outran the job limit and, unpublished, only grew); a pull request mutates its own changed functions,
with `mutants.confirm-survivors=false`. The weekly schedule restores the bundle of `main/weekly` (the last
mutants run; else once the oldest kept main bundle) and runs `measure --per-test --mutants --base <it>
--affected` with survivors confirmed, so only functions changed since then are mutated, then publishes with
the mutants and moves `main/weekly`; a push bundle holds no mutants run to carry from. The planned weekly
`--fresh --mutants=all` does not fit GitHub's 6 h job limit (14,340 sites × ~35 s on 4 workers ≈ 35 h). The users' shape (a job per suite, a cache instead of R2, `store merge --gate`):
product-direction §13.
**Guard**: the public Pages Function `site/functions/dl/[[path]].ts` serves that bucket; an explicit
`stores/` check and its `KEY` allowlist (`latest.json`, `vX.Y.Z/<file>`) 404 `stores/…` without a bucket
read; `tests/dl_test.mjs` checks `GET`/`HEAD /dl/stores/<x>`. Users' CI keeps the plain file/URL contract.

### 4.5 Gates (built, P5 and P7)

One concept replaces the ratchet config and `diff`: the `gates` section (§2.8) holds metric thresholds
(coverage, CRAP, duplication, mutation score: `no-drop` with `tolerance`, `min`/`max`, `changed-lines`)
and the finding ratchet of §4.4 step 5 (new fails; worsened warns or fails; newly judged warns;
first-judged findings fail only on changed lines; accepted findings never gate). Full design:
design-monorepo §11.3.

- **Per call**: `measure --base REF --gate` judges its own (project, suite) in a view = the baseline
  snapshot with this suite's runs replaced by the call's. Metric gates use the suite's own numbers
  (coverage of the project's files by this suite, the score of the mutants it ran; CRAP and duplicate
  counts of the project's files); the finding ratchet covers the project's files and the suite's tests.
- **Deferred**: a survivor, or an uncovered changed line, in a function the baseline shows another suite
  covering, is listed and never fails the call; `store merge --gate` judges it over the union of suites
  (a core mutant core's unit suite misses and web's suite kills).
- **Lost guards** (§2.4): a site the baseline killed that the head has uncovered is a **new** gate
  finding, kind `lost-guard`, under `gates.findings.new` (no config of its own): it fails like a new
  survivor, even when the baseline was never refined (it is judged against the baseline's kills, not its
  findings). The row: `new  <id>  calc.go:4  lost-guard:calc.go#…#arithmetic:+→-#0 … killed on the base by
  <tests>; no test runs this line now`; the totals line `lost guards (killed on the base, no test runs them
  now)`. Per call it is deferred when another suite of the baseline killed the site (`killed by svc unit in
  the baseline`) or covers its line and can kill it (`covered by svc unit in the baseline`; the mutants-scope
  rule of a deferred survivor: a suite of another project counts only when it mutates covered files).
  `store merge --gate` judges it on the union: a lost guard there is one no suite of the union runs, and it
  fails. The key is stable (line-free), so `decide accept` accepts it; restoring a test that runs the line
  ends it.
- **Logged errors** (§2.4): a signature a project's passing tests logged that the baseline's did not is a
  **new** gate finding of its kind (`logged-error`, `logged-warning`, `swallowed`); it gates when
  `gates.findings.new` and its kind's rule (`gates.findings.logged-error`, `.logged-warning`, `.swallowed`) both
  fail: by default a new error or swallowed failure fails the call and `store merge --gate` like a new survivor,
  a new warning is listed and warns. A signature the baseline logged never gates, whatever its count or tests
  (there is no "worsened"); one the head no longer logs is `fixed`. Per call the ratchet compares the project's
  signatures, whichever suite logged them (the other suites are carried from the baseline). Totals lines:
  `errors logged in passing tests (signatures)`, `failures swallowed …`, `warnings logged …`. A baseline whose
  results runs captured no logs (measured before log capture) judges none: its logs section is not judged, the
  head's signatures are first-judged (new on a line the change wrote when they name one, newly judged
  elsewhere) and the section never blocks. Defaults, and why: an error or a swallowed failure behind a green
  test is a defect the test exercised and did not assert (a refused withdrawal, a rejection nobody awaits, an
  exception logged and dropped); a warning is often a dependency's deprecation the team does not control, and
  dependency upgrades bring new ones, so failing on them would block unrelated changes: they warn until a team
  sets `logged-warning: fail`. `decide accept ID --why` accepts a signature (its key is line-free).
- **Merged**: `store merge … --into head.db --base REF --gate` judges repo-wide totals, per-project union
  metrics, cross-suite kills and the deferred items (each with its verdict: covered or killed by which
  suite, or by none); the finding ratchet over the union defers nothing.
- `--gate` needs `--base` (exit 1 without it); `--base` alone carries the baseline and judges nothing.
- **No cache**: the suite runs whole; `no-drop` compares with the newest history line of the (project,
  suite) on the base branch that is an ancestor of the merge base; absolute and `changed-lines` gates need
  only git; every finding is first-judged, so only those on changed lines fail. The output says
  `baseline: history (store cache missing)`.
- Exit codes: §2.7, unchanged.

## 5. Mapping from the old surface (removed in Phase 2)

| old | new |
|---|---|
| `crap` | `measure` + `assay --only crap` |
| `crap --no-coverage` | `assay` with no store (CC-only gate) |
| `crap --use-existing-coverage`, `mutate --use-existing-coverage/--reuse-coverage`, `react --use-existing-coverage` | gone: every analysis reads the store |
| `crap/mutate/react --coverage-command` | `measure --test-command` (since the monorepo phases: an unrecognised command after `--`, the env contract) |
| `crap --threshold N` (9.9999 idiom) | `thresholds.crap` (offends at ≥; default 10) |
| `crap --branches`, `mutate --branches` | `refine --only gaps` (arm reasons always shown) |
| `-s/--source-root` | `paths.include` or positional paths |
| `dry`, `dry --min-lines/--min-nodes/--threshold`, `--format/--edn/--text` | `assay --only dry`, config keys, `--json` |
| `dry --jsx*` | `assay --only jsx` (always on for TSX/JSX), `jsx.*` keys |
| `dry --tests` | `refine --only dups` |
| `mutate` / `--mutate-all` / `--since-last-run` / `--lines` | `measure --mutants` / `=all` / default / `--lines` |
| `mutate --scan` | `measure --mutants --plan` |
| `mutate --no-coverage` | `measure --mutants --include-uncovered` |
| `mutate --attribute`, `--fix-overlay`, `--fix-go-coverage`, `--react` | always on |
| `mutate --test-command/--timeout-factor/--min-timeout/--max-workers/--verbose` | same flags on `measure` / global |
| `mutate --mutation-warning` | dropped (`--plan` shows the count) |
| `test`, `--repeat`, `--no-coverage`, `--test-command`, `--changed` | `measure` with the same flags (`--test-command` and `--changed` were removed later: §5.1) |
| `test --footprints` / hidden `--go-exec` | `measure --per-test` / hidden `__go-exec` |
| `tests`, `--group`, `--changed`, `--own-coverage/--own-score/--same-path` | `refine`, same flags, `refine.*` keys |
| `react`, `--crap`, `--max-*`, `--profile` | `assay --only react`, `thresholds.crap`, `react.*`, `measure --renders` |
| `.metrics/*.edn`, `.metrics/tests/`, `.metrics/mutate/`, `react-profile/` | `.coderefinery/coderefinery.db`; `export --json` |

**Delete** (dead after the Phase 2 cut; confirm each with `go vet` + an unused-symbol pass):
`internal/cliutil` (argparse emulation), every `ParseArgs/Main` and help text in crap, dry, mutate
(`help.go` with its sha256 header), testrun, testreport, react; the upstream-format writers
`crap.FormatReport/RenderEDN`, `dry.FormatText/RenderEDN/RenderJSXEDN`, `mutate/report.go`,
`mutate/metrics.go` + `mutate/edn.go` (snapshot EDN), `testrun/runs.go` (runs.edn), `testreport`
`FormatReport/RenderEDN`, `react` `RenderEDN/WithRenders`, `branch/report.go`, `footprint` arms.edn
writer, `internal/edn`, `internal/pyjson` (json.dumps ids), the `pyfmt` printing helpers (keep
`Round`), `coverage.LoadBundle`'s report globbing and `coverage/runners.go` crapper runners (merged
into the measure plan), the upstream-quirk paths kept only for parity (C1 errno emulation, M1/M8/M9
default-off branches, `target/mutator-backup` restore), and in harness/ `internal/textdiff`, stdout/stderr
normalisation and raw-equality.
**Reuse unchanged**: `syntax`, `lang/*`, `source`, `discover` (selection, `Select`), `model`, crap
readers + `Complexity/Score/RoundMetric` + `branchpoints.go`, coverage parsers and key matching
(`ParseLcov/GoProfile/Jacoco/Istanbul/LlvmCov/CoveragePyJSON`, `SelectKey`; run once at measure time),
`branch` mapping, dry engine (`Normalize/Fingerprints/FindDuplicates/JSXInFiles`), mutate engine (sites,
`react_sites`, workers, runner, `functions.go` digests, attribute), `testplan`, `testresult`, testrun plans
and reporters, all `footprint` collectors + `Analyze` + assertion finders, `testreport.Analyze/Matrix`
(cover, levels), react analysis/props/types/profile hook, `selfupdate`, `treediff`, `tools/*oracle`.

### 5.1 Mapping from the 2026-11-09 surface (removed by design-monorepo §14, done)

| 2026-11-09 surface (removed) | now |
|---|---|
| `measure` (modules found by marker files, a default command per language) | `measure --project DIR --suite NAME -- <command>`, one call per suite |
| `measure --test-command CMD`, config `measure.test-command` | `measure --suite NAME -- <command>`; an unrecognised command gets the same env contract |
| `measure --changed` | `measure --base HEAD --affected` |
| `measure --base REF` (always trims) | `measure --base REF --affected` (trims); `--base` alone names the baseline |
| `measure --base-bundle F` | `--store PATH` at a store restored from the CI cache |
| `diff`, `diff --base REF` | `measure --base REF --gate` per (project, suite), then `store merge … --gate` |
| `diff --no-measure` | `store merge --into <store> --base REF --gate` with no inputs (judges the store as it is) |
| `diff --report-only` | `measure --base REF` without `--gate` (carries the baseline, judges nothing, exit 0 unless 2) |
| `ratchet.worsened`, `gate.require`, `diff.base` | `gates.findings.worsened`, `gates.require`, an explicit `--base` |
| history appended by measure, assay, refine, diff | `measure … --record` and decision commands only |

The delete list for this mapping is design-monorepo §14 (R1, R2, R3), all done.

## 6. The eight tool bugs of the 2026-11-07 benchmark

| # | bug | fixed by | Phase 1 status |
|---|---|---|---|
| 1 | flask: unfiltered `test` passes `--cov=docs,src`, coverage empty | the single Python plan emits one `--cov=<root>` per source root; regression fixture with two roots | fixed (`plan_python.go`, `PythonSourceRoots`). flask `measure` at the root: 494 results, coverage for 25 files (before: "no coverage") |
| 2 | a stray `.js` without `package.json` fails `test` for the whole repo | a source file with no project marker is recorded as unmeasured (note + `not_judged`), never a module failure; module failures are isolated (exit 2 names the module, others stored) | fixed: the JS/TS plan's `ModuleOf` returns no module for a file with no `package.json` above it (`TestTypescriptModuleOfLeavesAFileWithoutPackageJSONUnmeasured`). commons-cli `measure` at the root: exit 0, the two `src/site` scripts are listed as not measured (before: exit 1 for the whole repo) |
| 3 | the project's own JaCoCo `prepare-agent` doubles the agent | the Java plan detects `jacoco-maven-plugin` `prepare-agent` in the reactor poms and reuses that agent (its `destFile` via `-Djacoco.destFile`), composing the footprint listener into the same `argLine` | fixed: when the POM chain names the plugin, `mvn help:effective-pom` decides; a bound, unskipped `prepare-agent` is reused (no agent of ours, report at its version, the listener in its `argLine`, its explicit `propertyName` honoured; `TestJavaPlanReusesTheProjectsOwnJacocoAgent`). commons-cli without `-P!jacoco`: 1002 results, 34 covered files, footprints for every case (before: two agents, `duplicate class definition for java.lang.$JaCoCo`, 0 results) |
| 4 | Rust workspace members miss nextest's JUnit file | the Rust module is the workspace (`cargo metadata` → `workspace_root`, `target_directory`); results split per package by test binary id | fixed without `cargo metadata`: `testrun.RustWorkspaceRoot` reads the nearest `[workspace]` manifest that does not exclude the crate; integration tests are named by their member file (`crates/x/tests/y.rs`) and targets resolve in the member crate (`TestRustPlanMeasuresAWorkspaceFromItsRoot`). One module per workspace; per-package splitting is not needed for the store. ripgrep `measure` at the root: 437 results and 67 covered files from one run (before: `crates/globset` recorded 0 results); `fuzz/`, a separate workspace, is its own module |
| 5 | mutate's overlay breaks path-resolving tests (flask) and Jest collects worker copies (ts-pattern) | workers copy source and test dirs, link only dependency dirs, and are excluded from every runner's discovery (§3.7); and a **canary**: the baseline runs in an unmutated worker and is diffed against the stored results, any worker-only failure is excluded from attribution and reported, instead of crediting every mutant | mutate owner. The plans exclude `.coderefinery` from discovery: pytest `--ignore`, Vitest `--exclude`, Jest resolved `testPathIgnorePatterns` + `/\.coderefinery/`, Mocha `--ignore`; generated hook files under `.coderefinery/` are never coverage sources |
| 6 | the JS footprint fallback compares mapped with unmapped statics | the hook's statics are source-mapped (one mapping function) before comparison with the rerun's `coverage-final.json` | fixed: every statics copy goes through one mapping function and an Istanbul arm's id is its mapped location (`type@line#rank.arm`), so hooks, reruns and the coverage layer name an arm alike; an arm only a rerun has is left out with a note. Also on ts-pattern: repeated describe+title cases stay distinct (`title #2`, Base = the first), and Jest titles holding `$'`/`$&` are kept (a generated wrapper around jest-junit, which fills its templates with `String.replace`). ts-pattern `measure --per-test`: 467 results (Jest's count; before 456), 467 footprints (before: none, "two test files saw different instrumentation") |
| 7 | the Rust target reader does not follow `pub use` re-exports | targets resolve through the crate's re-export table built from crap's Rust module reader | fixed: a table of each module file's top-level `pub use` (chains, aliases; trait default methods by their module). bytes `measure --per-test`: targets for 180 of 1057 tests (before: 2; most of the rest are the 876 cases a macro generates in `tests/test_buf.rs`, whose bodies the reader does not expand). The same gap in JS barrels (`export { f } from`, `export *`, a re-exported namespace) is fixed too: ts-pattern targets resolve for 331 of 467 tests (before: 0) |
| 8 | `mutate --use-existing-coverage` after `test` finds no coverage | gone by construction: mutants read the coverage layer of the store | measure side done: every plan's `Coverage` writes the coverage layer with the footprint collector's unit ids (Go blocks keyed by repo path through `go.mod`, the old opt-in `--fix-go-coverage` being the only behaviour; Istanbul arms; llvm-cov regions; JaCoCo lines, branch counts and method counters). Reading it for mutants is the mutate owner's |

Measurement noise classes of the benchmark, and where they go: **Go fuzz seeds** (fzf: 85 of 90
shadowed cases) are stored as cases whose `base` is their fuzz target (`FuzzX/seed#N`, corpus file
names; `TestGoJSONFuzzSeedsShareTheirTargetAsBase`): folding them by default is **refine's (Phase
2)**, measure keeps one row per seed so kills stay per seed. **pytest fixture setup** (flask: 797 of
803 re-tested rows are `get_debug_flag` and `Flask.__init__`, run by every app fixture): the
footprint must keep setup lines (a mutant there is killed by the test, and narrowing needs it), and
coverage.py contexts already split `|setup` from `|run`; telling setup-only functions apart needs a
setup bitset per footprint (a schema migration) and the refine rule that a function reached only in
setup is not "re-tested". **Phase 2 (refine)**, together with the schema change.

Phase 2 status (refine, `internal/refine`):

| noise class | fix | proof |
|---|---|---|
| Go fuzz seeds | refine folds a case whose base is a `Fuzz*` target onto that target by default (one row, kills = union, `cases` = seeds); `--group` folds every case | `TestFuzzSeedsAreOneRowPerFuzzTarget` (three seeds: one shadowed `FuzzMatch` row, no seed row) |
| pytest fixture setup (flask re-tested / only-guard rows) | schema 2 (`002_footprint_setup.sql`): `footprint.setup_lines`/`setup_units`, what only `\|setup`/`\|teardown` contexts ran; the Python helper and `BuildPython` fill them (`ProducerFootprints` 2); the footprint analysis leaves setup-only code out of a test's dependencies and its same-path Jaccard | `TestFixtureOnlyCodeIsNotADependencyOfTheTest`; `fixtures/python-setup` e2e (`TestRefineLeavesFixtureSetupOutOfReTests`): 0 re-tested rows, 2 with the setup bitsets cleared |
| flask "same path through a constructor" | the same rule: two tests sharing an app fixture no longer share its setup units in the Jaccard | as above (the analysis' Jaccard reads run-phase units only) |
| commons-cli empty `@Disabled` overrides in dup tests | refine's `dups` drops empty bodies and disabled tests (`@Disabled`, `@Ignore`, `#[ignore]`, pytest/unittest skip) before pairing | `TestDupsSkipEmptyAndDisabledStubs`, `TestIsStubShapes` |
| flaky kills (final benchmark bug 2) | `mutants.confirm-kills`: a canary repeat, then killers re-run unmutated in every worker at once; a flaky test loses its kills and is listed as "flaky"; a doubted kill (outside every footprint, or a suspect sole killer) runs again and a killer that passes loses that kill only | `internal/mutate` confirmKills tests |
| worker-only failures (bug 5) | the canary's worker-unstable tests, and failing or skipped tests, are listed apart ("Left out of the math") and are no row | `TestWorkerUnstableTestsAreListedApartAndLeftOutOfTheMath` |

Still open: a kill that reached the mutant only through a fixture still counts in `kills` (on
`fixtures/python-setup` the route's own unit test is shadowed by a request test whose fixture
routes `/`); excluding fixture-only kills from the covering set changes what "shadowed" means and
needs per-test phase data in the kill matrix (Phase 4 narrowing knows the footprints, not the
phase that ran the site).

## 7. Testing

- **Value oracle (harness/, built)**: `harness/cmd/oracle` (`harness/run.sh`; `cmd/compare` and the
  stdout goldens are deleted). `record` runs upstream (pinned) and projects its `.metrics` EDN to
  `harness/values/<tool>/<fixture>/<variant>.json`, case by case from `harness/oracle.txt`; the default
  check runs, through the store adapter, `measure [--mutants=all] [--include-uncovered]`, `assay --only
  crap|dry` and `export --json`, and projects to the same sets (cases listed in
  `harness/oracle-deviations.txt` pass as DEVIATION):
  CRAP `(ns, name) → (cc, coverage, crap)` at 4 dp over non-React-split rows (oracle passes
  `--set react.split=false`); dryer `{a|b} → score` at the variant's threshold/min-lines/min-nodes;
  mutator `(file, form, start, end, original, replacement) → outcome`, React operators filtered out
  (`measure --mutants --plan --json` names exactly the sites of upstream's `--no-coverage` values on
  fixtures/python and fixtures/go: `TestMeasureMutantsPlanListsUpstreamsSites`). Exit/stdout/stderr/raw-bytes
  columns, normalisation and `textdiff` are deleted; `-float-tol`, `-live`, timeouts (`--min-timeout 300` /
  `--timeout-factor 1000`) stay. Variants are those that change values (crap coverage, upstream-coverage and
  no-coverage, dry default and loose, mutate full and include-uncovered) over the fixtures `oracle.txt`
  lists; the bench parity check (benchmarks §5) uses the same projection.
- **Store**: crash between run write and snapshot completion, concurrent reader during measure, migration
  N-1→N, newer-schema refusal, GC, deterministic keys (same tree ⇒ same snapshot), text re-import after
  append, rewrite, union merge and DB deletion.
- **e2e per layer** (cmd/coderefinery, existing fixtures): measure on `fixtures/*-tests`,
  `*-footprints`, `react`, `react-jsx`; assay on `fixtures/react` reusing today's exact rows; refine
  reusing `tests_e2e` and footprints e2e expectations as JSON assertions; one regression fixture per
  bug in §6.
- **Equivalence (the ratchet's safety net)**: on a scripted git repo (`testutil.InitRepo`), `measure
  --base` (impact + carry) and `measure --fresh` must yield identical findings; diff cases: new CRAP, new
  dup, new survivor, new shadowed test, improvement, accepted, expired, rename. Built as
  `cmd/coderefinery/impact_e2e_test.go`: per footprints fixture (python, go with `--mutants`; ts, java,
  rust) a shared-dependency change, a test-only change, a rename and a new uncovered file; the stored
  layers (results, coverage, methods, footprints, targets, mutants) and the assay/refine findings equal
  a full run's on an empty store, the base read from a bundle; which of two tests killing the same
  mutants is shadowed is compared by count only (the covering set breaks that tie by a clearly shorter
  duration, which a fixture's tiny tests rarely have, and by id otherwise).
- Tests assert named values (fluent expectations on rows and keys), not counts alone, plus a smoke run of the binary.
- Since design-monorepo P2, every measure step in the oracle, the e2e tests and bench names `--suite` and
  the command after `--` (the oracle reads a per-fixture table, `harness/suites.txt`; the
  `upstream-coverage` variant's command is an opaque `sh -c`). Values did not move: the commands are what
  the deleted defaults ran (92 cases, 81 PASS, 11 DEVIATION). The diff cases above moved to
  `gate_e2e_test.go` (P5) with `measure --base --gate`; the equivalence test runs `--affected` calls
  (`affected_e2e_test.go`); `merge_e2e_test.go` and `ownfirst_e2e_test.go` cover `store merge`, deferral
  and `own-project-first`.

## 8. Build plan (package ownership; freeze the interfaces first)

Day 0, one owner freezes `internal/store` schema v1 + types and `internal/findings` (Finding, Key, Kind, Short).

| phase | packages (one owner each) | done when | docs/skill/site |
|---|---|---|---|
| 1 store + measure | `internal/store` (DB, migrations, bitsets, text import, GC); `internal/measure` (absorbs testrun run loop, coverage runners, levels, input hashing, `--plan`); per-language plan owners for bugs 1–4, 6, 7 (`internal/measure/plan_<lang>.go`, `internal/footprint/*`); `internal/mutate` reads coverage/footprints from the store, writes the mutants layer, overlay bug 5; `internal/cli` + `internal/config` + `cmd/coderefinery` (new dispatch beside the old commands); harness `cmd/oracle` (mutate values first) | measure writes every layer on all fixtures; oracle mutate values pass | ARCHITECTURE (packages, store), README "Measure" section, design-tests/footprints CLI sections pointing at measure; old commands still documented |
| 2 assay + refine, **the cut** | `internal/assay` (crap, dry, jsx, react over the store); `internal/refine` (testreport + footprint analysis + gaps + dup tests); `internal/report` (text tables, JSON); harness crap/dry oracle; delete §5 list and old commands | oracle values pass for crap/dry/mutate; e2e green; dead-code pass clean | README usage, DEVIATIONS→oracle deviations, skill SKILL.md + references (gate order measure → assay → refine, the gitignore block), site copy, bench runner; release **v0.2.0** with the launcher pin |
| 3 history, decide, diff, export | `internal/history`, `internal/decisions` (name clash: crap's branch "decisions" become `branch points` in code), `internal/diff` (git hunks, line map, rename map, classification), `internal/export` (json, sqlite, bundle + HTTP PUT/GET) | diff cases of §7 pass | README ratchet/decide, skill rule: never `decide accept` without the user's say-so |
| 4 CI impact | `internal/impact` (selection, carry + remap), measure `--base/--base-bundle`, per-test mutant narrowing for every collector, `.github/workflows/ci.yml` dogfooding (R2 `stores/` via wrangler), `/dl` 404 test for `stores/` | equivalence test passes; CI on a PR runs < full suite | CI guide in README, release.md (bucket layout), site "CI" copy |

Status (2026-11-09): Phase 4 is built: impact selection, carry and remap, `measure --base/--base-bundle`,
diff measuring the head in impact mode (its base checkout linking the head's dependency dirs), Maven
and nextest mutant narrowing; the equivalence test passes on the python, go, ts, java and rust
footprints fixtures with fewer tests run. Phases 1 and 2 are built and the cut is done: the old commands, their help texts,
EDN writers and stdout formats, and the byte-parity harness are deleted (§5 delete list). The oracle
(`harness/run.sh`) gives 92 cases: 81 PASS, 11 listed DEVIATION, 0 FAIL (2026-11-12; the eleventh is Go's repo-wide `-coverpkg`). Phase 3 is built: `export`
(bundle write and read), `history`, `decide` and `diff` (its §7 cases are `cmd/coderefinery/diff_e2e_test.go`
and `internal/diff`'s tests). v0.2.0 is not released yet.

**Then (2026-11-10 to 2026-11-15):** the phases of design-monorepo §14, all built as of `261dea9`: Day 0,
P1 runner wrapping, P2 the call model, R1 delete discovery and default commands, P3 repo-wide coverage, P4
kinds, R2 history only on explicit actions, P5 gates, R3 remove `diff`, P6 `--affected` across projects, P7
`store merge`, P8 docs and skill (the site copy is separate).

## 9. Owner answers (2026-11-08; no open questions)

uml-viewer dropped; React split on, oracle with `react.split=false`; dup threshold 0.8; bundles in
`coderefinery-releases/stores/` behind the `/dl` guard; workers inside `.coderefinery/`; `ratchet.worsened`
defaults to `warn` (only new findings fail; projects may set `fail`); the new surface ships as v0.2.0.

**2026-11-10** (the monorepo interview; full list in design-monorepo §13.1): explicit calls, one suite
per call, with `--suite` and the command always required; no module or suite discovery and no default
commands; runner-aware wrapping; repo-wide coverage; `--affected`; `--kind`; gates replace the ratchet
config and `diff`; `store merge` for parallel jobs; SQLite stays (DuckDB rejected: cgo); a configurable
store path; history only on `--record` and decisions. `ratchet.worsened`'s default (`warn`) carries over
as `gates.findings.worsened`.
