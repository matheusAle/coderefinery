# Judging the tests: measure --per-test --mutants, then refine

Open this before you run `measure --per-test` or `--mutants`, before acting on
refine output, and before you delete or merge a test.

## Contents

- Layers and order
- Suites and kinds
- measure --per-test (footprints)
- measure --mutants (workers, canary, sites, narrowing, flaky, timeout and memory kills, attribution)
- refine: sections and not judged
- Gaps
- Kills: columns and math
- Per-row actions
- Footprints
- Duplicated tests
- Same function, different levels
- Logged errors
- Left out of the math, stderr notes
- Proving a deletion
- Exit codes

## Layers and order

Each call `coderefinery measure --suite NAME --per-test --mutants -- <command>`
stores, for its (project, suite), four layers on the working tree's snapshot
in the store (`.coderefinery/coderefinery.db` unless `--store` says
otherwise): `results` (each
test's status, from a JUnit reporter or `go test -json`), `coverage` (lines and
branch units), `footprints` (what each test executed, `--per-test`) and
`mutants` (each mutant's outcome and the tests that killed it, `--mutants`).
`coderefinery refine` reads them and runs nothing. Each section needs layers:

| section | needs | gates (exit 3) |
|---|---|---|
| `gaps` | coverage, mutants | survivors |
| `kills` | results, mutants | zero-kill, shadowed |
| `footprints` | footprints, mutants | never (advice) |
| `dups` | nothing (static) | pairs at score ≥ `thresholds.dry` |
| `levels` | results, mutants | never (advice) |

A section whose layers are missing prints its reason and the flag that adds
them: `not judged: missing results+mutants: run coderefinery measure --mutants`.
Add that flag to every suite's call (the hint leaves out `--suite` and the
command, which are yours). A section with some layers is judged with what it
has (gaps without mutants lists untested arms only).

refine reads the working tree's snapshot; when the tree changed since measure
it reads the last measured one and says so on stderr:
`refine: reading snapshot 2 (tree fe06e75eb893): the working tree was not measured; files changed since are left out`
and `refine: 1 file changed since measure: their arms and footprints are left out`.
Re-run the suites' calls before you act.

## Suites and kinds

The snapshot holds every suite's runs: the calls made on this tree, plus the
runs carried from earlier calls (`Carried into the snapshot: ...`). refine
reads them as one repository:

- Coverage and footprints name every source file a suite executes, whichever
  project holds it, so a package's dependents' tests count for it. A file's
  coverage is the union of the non-e2e suites; a mutant is killed when any
  suite that ran it killed it.
- Test ids are `<file>::<describe path>::<name>`. The same id in two suites of
  one project (one file run by Vitest projects `unit` and `dom`) gets
  ` @<suite>` appended: `apps/web/test/price.test.js::price applies a discount @dom`.
  Each is its own row; they kill the same mutants, so one usually shadows the
  other. Keep both when each environment is meant to be tested.
- Level: a suite's `--kind` (`unit`, `integration`, `e2e`) is every test's
  level, shown without `~`. Without `--kind` the level is inferred per test
  file (below).
- **Only suites that ran mutants are judged.** The tests of a suite with no
  mutants run in the snapshot are listed under `Tests of suites without
  mutants` with the call that adds them (`apps/web dom ran no mutants:
  coderefinery measure --project apps/web --suite dom --mutants -- <command>`);
  they are never zero-kill or shadowed. Tests of e2e suites (never mutated)
  are listed under `E2E tests`. A test of a suite that mutated its own
  project only (`mutants.scope: project`) and kills nothing there but runs
  other projects' code is listed under `Tests judged only within their
  project`, with the `--mutants-scope covered` call.
- `--kind e2e`: its coverage is stored and shown apart (assay's `e2e reported
  apart: ...`), never lowers CRAP and never makes a gap. Gaps lists
  `only covered by e2e (<suites>): add a unit or integration test` for a
  function only an e2e suite runs.
- `tested by dependents only: packages/core toCents ← apps/web dom, apps/web
  unit: push a test down into packages/core`: a function only other projects'
  suites run. Write the package's own test of it.
- `Not run by any suite` (assay, refine, `store merge`): test files no stored
  suite's results name. Advice, never gating: a suite with no call, or a file
  no runner picks up. Add the call, or tell the user.

## measure --per-test (footprints)

- Records, per test, the lines and branch units it executes and the functions
  its body calls directly (its targets). Python with pytest-cov, Go, Jest and
  Vitest, Java on Maven, and Rust with cargo-nextest and cargo-llvm-cov. The
  language reference says how each collector works and degrades.
- No collector for the call (Mocha, node:test, Gradle, kaocha, an
  unrecognised command): the plain run is stored with a note such as
  `node:test has no per-test collector: level 0 data only` or `an opaque
  command has no per-test footprints: level 0 data only`; a collector that
  ran but read nothing is `footprints:error` with a `no footprints: ...` note.
  Neither changes the exit status. A collector that cannot be set up (no
  `llvm-cov`, Vitest without `ast-v8-to-istanbul`) stores level 0 data with
  `cannot set up per-test footprints: ... (level 0 data only)`, exit 0; Maven
  without a JDK `javac` is exit 2 with `per-test footprints need javac (a JDK):
  set JAVA_HOME or put javac on PATH`.
- `--per-test` with `--no-coverage` is a usage error (exit 1:
  `--per-test needs coverage: drop --no-coverage`).
- A test that runs a program of the repo in a child process (an integration
  test running the built binary) gets the child's lines in its footprint in
  Rust (an instrumented bin target), Go (a binary built with `-cover`) and
  Python (a Python child, coverage.py 7.10+); mutants of that code then run
  narrowed to the test. JS/TS and Java children are not measured, at level 0
  either. A child started with its own environment is never measured. The
  language reference says what each child needs.

## measure --mutants (workers, canary, sites, narrowing, flaky, timeout and memory kills, attribution)

- Workers: each mutant runs in a copy of the repository root under
  `.coderefinery/work/workers/<n>/`, with the call's own command run from the
  project dir inside it: source and test files are real copies, dependency
  directories (`node_modules`, `.venv`, `venv`) and dot-directories are links;
  build output (`target`, `dist`, `build`, `out`, `coverage`, caches) is left
  out unless it holds source files. Workspace links inside `node_modules` are
  recreated to point at the copy, and Python runs get the copy's source roots
  on `PYTHONPATH`, so a dependent's tests run the mutated package. The workers
  are removed when measure ends. `--max-workers <n>` (default: cores).
- Canary: before the mutants, the suite runs once in an unmutated worker. Tests
  that fail there but pass in the real tree are worker-unstable: they are never
  credited with a kill, measure prints
  `coderefinery: <n> test(s) fail in an unmutated worker and are not credited with kills: <ids>`,
  and refine lists them under `Left out of the math`. A worker where every test
  fails stops that call's mutants (`canary (...): every test fails in an
  unmutated worker`, exit 2).
- Attribution is always on: a killed mutant records the tests that failed on
  it. A kill credited to no test is `<timeout>` (the mutant timed out),
  `<memory>` (its tests' processes outgrew their memory limit) or `<build>`
  (compile or collection error, no report). Many `<build>` kills mean
  mutants that do not compile, not good tests.
- Sites (`mutants.scope`, also `projects.<dir>.mutants.scope` and
  `--mutants-scope`): `project` (default) mutates the functions of the
  call's own project only; the root project (`--project .`) is the whole
  repository. `covered` also mutates the functions of any project this
  suite's coverage executes, so web's call mutates core's functions its
  tests run. Paths after the flags and `--lines <n,...>` narrow either; a
  path outside the project is mutated whatever the scope (an explicit path
  wins), its files the suite's coverage ran. When a call without paths
  leaves covered sites of other projects out, measure says how many and
  where:
  `mutants: 1,869 covered sites outside crates/cli skipped (crates/raw 900, crates/core 665, crates/render 304): pass --mutants-scope covered to mutate them too`.
  Under `covered` it says how many of its sites are outside, and how to
  narrow it:
  `mutants: 1,934 sites, 1,869 outside crates/cli (crates/raw 900, crates/core 665, crates/render 304): pass crates/cli to mutate this project's files only`.
  `--mutants --plan` prints the scope above the sites
  (`mutant scope: project: crates/cli's files; 1,869 covered sites of other projects skipped (--mutants-scope covered mutates them)`).
  Pick `covered` for a dependent suite when it is the only one that tests
  an internal package; otherwise measure each project's own suite. A survivor
  is deferred to another suite (Gates) only when that suite mutates its file:
  its own project's, or a `covered` one. Under `project`, refine lists a test
  that kills nothing in its project but runs other projects' code under
  `Tests judged only within their project` with the `--mutants-scope covered`
  call, never as killing nothing, and says that unique, shadowed, levels,
  re-tested dependency and only guard across projects need `covered`.
- Narrowing: with footprints, a mutant runs the call's command narrowed by the
  runner's own selection (pytest node ids, `go test -run`, Jest and Vitest test
  files, Maven `-Dtest=` / `-Dit.test=`, Gradle `--tests`, nextest filters,
  kaocha `--focus`) to the tests whose footprint executes its line (at most
  200; more runs the whole suite). Mocha, node:test and an unrecognised
  command always run the whole suite. A survivor is re-run with the whole
  suite, so killed and survived equal a full-suite run (config
  `mutants.confirm-survivors: false` skips that re-run: faster, but a kill
  only a test outside the footprint makes is missed).
- Engine (config `mutants.engine`, also `projects.<dir>.mutants.engine`):
  `mirrors` (default) runs each mutant in a copy of the repository.
  `schemata` (Go and Rust only) builds once with every mutant behind a
  switch and turns one on per run, with no copy: a Go call builds one test
  binary per package with `-overlay`; a Rust call compiles from a sparse copy
  of the mutated files in the system temp. Mutants that cannot sit behind a
  switch (constants in declarations, patterns, macro arguments, a switch the
  compiler rejects) run alone the old way. Calls with coverage flags stay on
  mirrors, and measure's note says why. The run note counts switched and
  fallback sites. Verdicts match mirrors' except for tests that are random
  themselves.
- Flaky tests are not credited (`mutants.confirm-kills`, on by default): the
  suite runs once more on unmutated code beside the canary
  (`mutants.canary-repeats`, default 1) and the credited killers run on
  unmutated code once per worker after the mutants; a test that fails on
  unmutated code there fails at random: it is credited with no kill, stored as
  flaky and listed by refine as `flaky` under `Left out of the math`, and
  measure notes `<n> flaky test(s) not credited: <ids>`. A kill runs again
  with its killers only when it is doubtful (no killer's footprint runs the
  site, or its only killer was flaky before in the store or is unknown to the
  results); a killer that passes then loses that kill only (`<n> kill(s) not
  confirmed`), as a mutant with undefined behaviour fails its killers at
  random. `mutants.confirm-kills: false` skips all this: faster, but a random
  failure is credited as a kill.
- Timeout kills are confirmed (always): each `<timeout>` mutant runs once
  more after the parallel runs, with a longer timeout; only one that times
  out again is a kill by timeout. When the timeout cannot get longer (a
  `--min-timeout` far above the mutants' runs) the kill stands as it is.
- Attribution across projects (config `mutants.attribution`; it acts only on
  calls that mutate other projects' sites, under `mutants.scope: covered`):
  `complete` (default) runs every site with every suite that covers it, so a dependent's
  test that kills a package's mutant is credited, and unique, shadowed and
  levels compare honestly across projects. `own-project-first` (opt-in, with
  `--base`): a call skips the sites of another project's functions that the
  baseline shows that project's own suites killing, when the function is
  unchanged; they keep the baseline's outcome (`own-project-first: N site(s)
  other projects' own suites kill in the baseline kept their outcome, not
  re-run`). Sites in changed functions always run. Under it a test is credited
  only with its own project's mutants: refine lists a test whose kills are all
  other projects' under `Tests judged only across projects`, and says that
  unique, shadowed and levels across projects are judged only under
  `complete`.
- Modes: `--mutants` (`changed`) mutates functions whose text changed since the
  suite's last mutants run, and re-runs a carried kill whose killing tests are
  gone; everything else is carried (`(7 run, 0 carried)`). `--mutants=all`
  re-runs every site. `--lines <n,...>` limits the lines (implies `--mutants`).
  Sites on lines no test covers are `uncovered` and not run unless
  `--include-uncovered`.
- Timeouts: a mutant's timeout is `max(--min-timeout, --timeout-factor × the
  canary's seconds)`, defaults 2 s and 10. A cached or tiny suite makes that a
  few seconds. `<timeout>` kills that come and go between runs are load, not
  tests: add `--min-timeout <seconds>` (for example 300). Raise
  `--timeout-factor` when a slow suite times out on mutants that should
  survive.
- Memory: every test run's process tree (the runner and every process it
  starts) is watched about every 200 ms. A mutant whose tree outgrows
  `max(--min-memory-mb, --memory-factor × the canary's peak)`, defaults
  1024 MB and 4 (config `mutants.min-memory-mb`, `mutants.memory-factor`),
  capped by 0.6 × RAM / workers, is killed as `<memory>`: it changed what the
  tests allocate (a loop bound or a size turned unbounded). Workers are cut to
  as many runs of that limit as 0.6 × RAM holds (`memory: <n> worker(s), not
  <m>: ...` in the run's note). When the machine's available memory falls
  under 10% of RAM, new runs wait and the largest run is killed and run again
  alone; only its own limit can make it `<memory>` then (`memory: available
  memory fell under 10% of RAM: ...`). Raise `--memory-factor` or
  `--min-memory-mb` when a suite whose mutants legitimately use more memory
  than its canary gets `<memory>` kills; close other programs, or lower
  `--max-workers`, when runs keep waiting.
- Limits: a run narrowed to a mutant's covering tests gets limits sized from
  those tests (`mutants.limits`, default `per-test`): a timeout of
  `max(--min-timeout, --timeout-factor × their stored durations + 3 × the
  canary's time beyond its tests)` and, where the runner gave each test its own
  process (the Go and cargo nextest footprints store each test's peak), a
  memory limit of `max(--min-memory-mb, --memory-factor × their largest peak +
  the canary's peak beyond it)`; never above the suite's limits above. A test
  with no stored duration or peak keeps the suite's (`suite for <n> (no
  durations)`, `memory: suite for <n> (no per-test peaks)` in the run's note).
  A mutant that loops forever is killed at its per-test timeout, seconds,
  instead of 10 × the whole suite's time. A kill at a per-test limit is
  confirmed before it counts: a `<memory>` kill runs again with the suite's
  limits; a `<timeout>` kill too, unless the same tests on unmutated code, and
  the call's other narrowed runs, take at most half its limit. So the verdicts
  are the suite's. `--limits suite` (or `mutants.limits: "suite"`) gives
  every run the suite's limits, as before per-test limits; use it to compare.
  `mutants.timeout-overhead-s` and `mutants.memory-overhead-mb` replace the
  measured overheads (seconds, MB) when the canary misjudges them, for example
  a runner that builds more for a mutant than for the canary.
- Exit 2: the suite's tests fail before mutation, its canary could not run, its
  canary alone outgrew 0.6 × RAM, or a tool is missing. Fix the tests first.

## refine: sections and not judged

`coderefinery refine` prints, in order: `Gaps`, `Kills`, `Footprints`,
`Duplicated tests`, `Same function, different levels`, `Logged errors`, and
`Left out of the math` when some tests are. `--only
gaps,kills,footprints,dups,levels,logs` picks
sections; a named section whose layers are missing exits 4. Unique kills, the
covering set and shadowing are always computed over every test, whatever
`--changed`, `--only` or the path filters list.

- `--group`: one row per parametrized test instead of one per case (cases fold
  onto their base name).
- `--changed`: rows only for findings in added, modified or untracked files; a
  test also when it kills a mutant in one.
- `--report-only`: exit 0 even with findings. `--json`: the same as one
  document.

## Gaps

```
Gaps: 1 survivor, 0 uncovered, 1 untested arm (python branch)
ID        Where                 Function                       Gap
6b38cb2a  src/shop/quote.py:12  shop.quote.QuoteService/quote  survived: + -> -
6b6666ee  src/shop/quote.py:9   shop.quote.QuoteService/quote  if not items · true arm never taken
```

- `survived: <change>`: the tests ran the mutant and none failed. Add or
  sharpen the assertion that would fail. If no honest test can kill it, the
  code does nothing: delete it.
- `uncovered: <change> · line never executed`: no test runs that line. Write
  the test.
- An untested arm: a branch point some test reached, with an arm no test took.
  Write the test that takes it; if no honest input reaches it, delete the dead
  arm. A branch point on a line that never ran is plain uncovered code and is not
  listed as an arm. The text depends on the language's granularity:

| granularity | languages | text | precision |
|---|---|---|---|
| `branch` | Python (coverage.py arcs), TS/JS (Istanbul) | `true arm never taken`, `false arm never taken`, `body never entered`, `exit never taken`, `handler never entered`, `case 2 never matched`, `default never matched`, `operand 2 never evaluated` | names the arm |
| `branch-count` | Java (JaCoCo) | `if (x) · 1 of 2 branches never taken` (one row per branch point) | read the line to find the arm |
| `block` | Go (coverprofile) | `block 21-23 never executed` | unexecuted code inside an executed branch point; never called a branch |
| `region` | Rust (llvm-cov) | `region 13:5-15:6 never executed` | as block |
| `line` | node:test, Clojure (Cloverage), LCOV from an unrecognised command | counts per line | as branch-count |

## Kills: columns and math

```
Kills: 8 tests, 6 killed mutants (6 attributed) · 1 kills nothing, 4 shadowed
ID        Test                                                           Kills  Unique  Fns  Level         Shadowed by
b774b56d  tests/test_quote.py::test_three_items_are_counted                  1       0    1  integration~  tests/test_quote.py::test_shipping_is_free_from_100
31aeafc6  tests/unit/test_pricing.py::test_negative_totals_are_rejected      0       0    0  unit          (no kills; runs 2 fns)
          tests/unit/test_pricing.py::test_price_of_nothing_is_zero          2       2    1  unit          -
```

- **Kills**: mutants the test fails on. **Unique**: kills no other test has.
  **Fns**: distinct functions among the kills. Rows without an ID are not
  findings.
- **Covering set**: greedy; each step takes the test with the most uncovered
  kills, ties to the lower level, then a clearly shorter duration (over 2x and
  over 50 ms shorter; close durations never decide), then the id. Tests
  with Unique > 0 are always in it.
- **Shadowed by**: for a test outside the covering set with kills, the cover
  tests that already kill all its mutants (up to 2 ids, then `+N`). Deleting
  every shadowed test keeps every killed mutant killed.
- **Level**: the suite's `--kind`, else from the test file's path segments,
  then its name. e2e: `e2e`,
  `end2end`, `end-to-end`, `cypress`, `playwright`, `acceptance`, `*.e2e.*`,
  `*_e2e*`. api (directories only): `api`, `contract(s)`, `http`, `rest`,
  `graphql`, also `*.api.*`, `test_api_*`, `*_api_test.*`. integration:
  `integration`, `integration_tests`, `integration-tests`, `it`, `functional`,
  `*IT.java`, `*ITCase.java`, `*.int.*`, `*.integration.*`, `test_integration_*`,
  `*_integration_test.*`, Rust `<crate>/tests/*.rs`. unit: `unit`, `unit_tests`,
  `unittest`, `*.unit.*`. Otherwise guessed from fan-out (namespaces among the
  killed functions): ≤2 is `unit~`, ≥3 is `integration~`. A `~` is a guess.
- Offenders (exit 3): tests with no kills, and shadowed tests. A Unique-0 test
  in the covering set (`-` under Shadowed by) is not an offender.

## Per-row actions

| row | do |
|---|---|
| Kills 0, `(no kills)` or `(no kills; runs N fns)` | The test notices no change to the code. Delete it, or rewrite it to assert the behaviour it claims to test. |
| Unique 0, tests under Shadowed by | Read those tests. If they are at the same or a lower level, delete this one. If this test guards a seam (an integration boundary the lower tests stub out), keep it and say why in the commit message; to stop it gating, ask the user, then `coderefinery decide accept <id> --why "seam: ..." --who <the user>`. |
| Unique 0, `-` under Shadowed by | The covering set needs it. Not an offender; keep it. |
| Shadowed by a self-checking oracle | When most shadowing comes from one test that compares two implementations with each other (an equivalence oracle), deleting the shadowed tests leaves the code guarded by that one oracle. Keep the specific tests; note it. |
| `(flaky; left out)` | Fix the test; do not delete it. |

## Footprints

Advice: reported, never gated. Needs `--per-test` (and `--mutants` for the
kill-based findings).

```
Footprints: python branch: 8 tests, 4 findings
ID        Finding               Detail
287cd09c  re-tested dependency  tests/test_quote.py::test_vip_quote_total re-tests shop.pricing.PricingService/price · 1 kill there, all also made by its own tests (test_negative_totals_are_rejected, test_price_of_nothing_is_zero +1; 100% covered, 3/3 mutants killed)
51a69769  only guard            tests/test_quote.py::test_shipping_is_free_from_100 is the only guard of shop.pricing.PricingService/shipping for 1 mutant: src/shop/pricing.py:16 >= -> > · its own tests: test_big_orders_ship_free
4b201e22  same path             tests/test_quote.py::test_three_items_are_counted ~ tests/test_quote.py::test_two_items_are_counted · footprint 1.00 · same 1 kill · target shop.quote.QuoteService/quote
```

| finding | what it means | do |
|---|---|---|
| `re-tested dependency` | T runs f (a dependency it does not call directly) and every mutant of f that T kills, f's own tests kill too; those tests cover ≥ `refine.own-coverage` of f's arms and kill ≥ `refine.own-score` of its mutants | Make T assert its own behaviour (what its target does with f's result), or stub f. Keep T's check only if T is the test of a seam. |
| `only guard` | T kills mutants of a dependency f that no test of f kills (`its own tests: ...`, or `no test targets it`) | Write the missing unit test of f (the listed mutants say which boundary), then let T stop re-checking it. |
| `same path` | A and B call the same function, take (almost) the same arms (footprint ≥ `refine.same-path`) and kill exactly the same mutants | Merge them, or parametrize one test over both inputs. Same path with different kills is fine. |
| `same assertion` | the same assertion shape (literals ignored, called names kept) in several tests of the same function | Parametrize the tests over the data, or keep one. |

Thresholds: `refine.own-coverage` 0.8, `refine.own-score` 0.8,
`refine.same-path` 0.9 (`--set refine.same-path=0.95`). Arms exist only where
the tool reports them (coverage.py has none for `and`/`or`, ternaries and
comprehension `if`s); mutation still covers those.

## Duplicated tests

`Duplicated tests: 0 pairs at score ≥ 0.80`, one row per pair of test functions
with the same structure (empty and disabled stubs, such as `@Disabled`,
`#[ignore]` or skipped tests, left out). Static: it needs no measure. A pair is
a copied test: parametrize it (one test over a table of cases), or extract the
shared setup into a fixture or helper.

## Same function, different levels

```
Same function, different levels: 2 functions tested at several levels
ID        Function                                   Levels                                                                                                            Advice
83fcef39  shop.pricing.PricingService defn/price     unit 3 (test_price_of_nothing_is_zero, test_vip_customers_get_their_rate) · integration 1 (test_vip_quote_total)  keep unit; integration adds no kills here
3cee6f07  shop.pricing.PricingService defn/shipping  unit 1 (test_big_orders_ship_free) · integration 2 (test_shipping_is_free_from_100, test_vip_quote_total)         keep both; integration kills 1 here that unit tests miss: push a unit test down
```

- `keep <lower>; <higher> adds no kills here`: keep the lower-level test for
  that function. Keep the higher one only if it has unique kills elsewhere.
- `keep both; <higher> kills N here that <lower> tests miss: push a <lower> test down`:
  write that lower-level test, then apply the rule above again.

## Logged errors

What passing tests logged, kept by every measure call (never by a mutants run)
and grouped by refine per project, kind and signature:

```
Logged errors: 3 signatures in passing tests: 1 error, 1 swallowed, 1 warning (3 messages)
ID        Kind       Count  Message                                    Where                      Tests
5cf160b9  error      1      ERROR ledger:accounts.py:11 withdrawal …   src/ledger/accounts.py:11  tests/test_accounts.py::test_withdraw_past_balance_keeps_it
e3a62806  swallowed  1      ERROR ledger:accounts.py:25 bad amount …   src/ledger/accounts.py:25  tests/test_accounts.py::TestParse::test_bad_amount_is_zero
0af6cdfb  warning    1      DeprecationWarning: legacy_rate() is …     tests/test_accounts.py:13  tests/test_accounts.py::test_legacy_rate
```

- Kinds: `error` (stderr, ERROR/FATAL/SEVERE lines), `warning` (console.warn,
  Python warnings, deprecations, WARN lines), `swallowed` (an unhandled
  rejection, a caught panic, an exception logged with its stack trace, a leak
  the runner reports). INFO and DEBUG lines, and plain stdout, are left out.
- The signature strips numbers, paths, temp dirs, hex, UUIDs and timestamps:
  `cannot reserve 7 items` and `cannot reserve 9 items` are one row, Count 2.
  `Where` is the first project frame the output names (`-`: none); the
  Tests column the first two tests (`+N more`), `(suite)` for output no single
  test owns (suite setup, a module's top level, the runner's own report).
- Do, per row: fix the code that logs it; or, when the test provokes it on
  purpose, assert on the log and silence it in the test; or, with the user's
  say-so, `decide accept <id> --why "<reason>"`.
- What each runner captures, and what it cannot:

| runner | per test | limits |
|---|---|---|
| pytest | captured log records, stdout and stderr (`-o junit_logging=all`), recorded warnings with file and line (a plugin) | pytest 6.0+ |
| go test | the test's `go test -json` output | stdout and stderr interleave: only `log` lines (timestamped), level-tagged and warning-like lines count; `log` lines name no file unless `Lshortfile` |
| Jest | each `console.error`/`console.warn` with the running test and its stack (a setup hook) | an unhandled rejection crashes the worker: the run fails |
| Vitest | each test's console output (its JUnit reporter); unhandled errors from the run's output, on the test it names, else `(suite)` | warn and error both reach stderr: the text decides; console calls carry no location; an unhandled error fails the run (exit 2) |
| nextest, cargo test | each test's stdout and stderr (`store-success-output`) | – |
| Maven Surefire | each test's `<system-out>`/`<system-err>` | JUL lines carry no file; a stack trace does |
| node --test | – (Node's process warnings only) | no per-test output |

- Not judged (`stale results (measured before log capture)`): the suite was
  measured by an earlier version; run its call again.

## Left out of the math, stderr notes

- `Left out of the math: N tests; fix them, do not delete them`: worker-unstable
  tests (`worker-unstable: fails in an unmutated mutation worker (...)`),
  flaky-in-mutation tests (`flaky: fails at random, credited with no kill`),
  failing tests and skipped tests. They are in no row and no covering set. Fix
  them; then measure again.
- Flaky tests (`measure --repeat <n>`, a status that changes between runs) show
  `(flaky; left out)` and are left out of the math.
- `refine: unattributed kills: N <timeout>, M <build>` (`, K <memory>` when
  there are any): kills credited to no test; not offenders.
- `refine: stale test id <id> (it kills a mutant but is not in the results): dropped`:
  re-run `measure --mutants=all` on its files.

## Proving a deletion

Deleting every shadowed test keeps every killed mutant killed. Prove it after
deleting: re-run each affected suite's call with `--per-test --mutants=all`
(path filters limit it to the files those tests covered), then
`coderefinery refine`. No mutant that was killed may now survive.

## Exit codes

refine: 0 no unaccepted gate finding; 3 a survivor, a zero-kill or shadowed
test, a duplicated test pair, or a logged error or swallowed failure (a logged
warning only with `gates.findings.logged-warning: fail`); 4 a section named with `--only`, or a layer in
config `gates.require`, was not judged; 1 usage or store error. measure: 0 ok,
2 a test, build or tool failed (the call's data is still stored), 1 usage;
with `--gate`, 3 and 4 as in `gates.md`.
