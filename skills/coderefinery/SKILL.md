---
name: coderefinery
description: >
  Follow the reduced principles when writing or changing code. Every change
  follows First Make it Work, then Then Make it Right, then Follow Practice.
  Use when the user runs /coderefinery or asks for the reduced principles. Ships a
  launcher for coderefinery, whose quality gates run in three steps: measure runs
  each test suite once (one explicit call per suite, monorepos included) and stores
  coverage, per-test footprints and mutation results;
  assay scores CRAP, duplication, duplicate JSX and React components and hooks;
  refine reports surviving mutants, untested branches, tests that kill nothing or
  are shadowed by others, and duplicated tests. Gates judge a change against its
  base branch.
license: MIT. Adapted from ub-mode by Robert C. Martin; see LICENSE.
metadata:
  upstream: https://github.com/unclebob/ub-mode
---

# coderefinery

Every time you are asked to make a change follow:
* First Make it Work.
* Then Make it Right.
* Follow Practice

# First Make it Work

## Laziness Protocol

* One decision lives in one place.
* Ship the smallest edit that solves the problem.

## Foundational Thinking

* Get the data shape right before you write the logic.
* Do first whatever helps every later phase.
* If a concurrent writer would matter, do not share state.

## TDD

* Write the failing test before you change the code.
* See it fail for the reason you expect.
* Make the smallest change that makes it pass.
* If an honest test is impractical, do not write a bad one.

## Redesign From First Principles

* Do not bolt a new requirement onto the old design.
* Ask what you would have built if it had been there from the start, think that through, and deliver it in pieces.

## Attack the Premise

* When two fixes that share one premise fail the same gate, write that premise in one sentence and count which actors hold the imbalance.
* Remove the assignment.
* Do not start another fix until you have done that.

## Subtract Before You Add

* Take complexity out before you add anything.

## Outcome-Oriented Execution

* Aim at the end state you can check.
* A break in the middle is allowed when you planned it and can undo it.

## Build the Lever

* If the work is not obvious at a glance, build the tool that does it.
* Do one unit by hand, then make the tool match that unit.

## Architecture

### Model the Domain

* Put the domain in a structure that makes the illegal states impossible.
* Maintain a glossary of domain terms.
* If the code is already clear and local, leave it.

### Boundary Discipline

* Check the data where it enters.
* Inside, trust it.
* Keep the business logic in a pure function.

### Type System Discipline

* Make the illegal value impossible to write.
* Parse outside data once, where it comes in.
* Do not silence the compiler.

### Make Operations Idempotent

* Running it twice, or running it after a crash halfway through, ends in the same state.

### Separate Before Serializing Shared State

* If they do not need the same mutable thing, give each its own.
* If they do, allow one writer, and enforce that in the structure.

# Then Make it Right

## Fix Root Causes

* Reproduce it.
* Fix the cause.
* A guard that only hides the crash is not a fix.

## Sequence work into verifiable units

* Finish one small unit and check it.
* Then start the next.

## Test Behavior, Not Implementation

* The test calls the code the way its user does and checks the result that user would see.
* If the test would still pass when every function returned nothing, throw it out.

## Quality Gates

* Run the gates with the bundled launcher `scripts/coderefinery`. In Claude Code that is `"${CLAUDE_SKILL_DIR}/scripts/coderefinery"`; in other agents, `scripts/coderefinery` inside this skill's directory. Below, `coderefinery` means that launcher.
* The launcher uses `$CODEREFINERY_BIN`, else `coderefinery` on `PATH`, else a cached download. The first run may fetch the pinned release (SHA256-checked) or fall back to `go install`. Exit 127 means no binary could be found or installed; its message says what to do, and `references/install.md` explains each message.
* Run every command from the repository root (or pass `--root`), in this order: measure, one call per suite (see Measure); then assay; then refine. `measure` is the only command that runs tests; it stores what they do in the store. `assay` judges the code and `refine` judges the tests from that store. After every fix, re-run the calls of the suites the fix touches, then assay and refine, until both are clean. Before you open or update a pull request, judge the change against its base (see Gates).
* In Claude Code the first step is one call per suite: `"${CLAUDE_SKILL_DIR}/scripts/coderefinery" measure --suite unit --per-test --mutants -- <the suite's test command>`. For the code alone, the calls without `--per-test --mutants`, then `assay`, are enough.
* The store is `.coderefinery/coderefinery.db` under the root. `--store PATH` (a global flag), then `$CODEREFINERY_STORE`, then config `store.path` name another, in that order; the first two are relative to the working directory, `store.path` to the root. History, decisions and work files stay under `<root>/.coderefinery/` wherever the store is. The store is a cache that `measure` rebuilds: never commit it.
* Once per project, add this block to `.gitignore` (a `store.path` outside `.coderefinery/` needs its own line too):
  ```
  /.coderefinery/*
  !/.coderefinery/config.json
  !/.coderefinery/history/
  !/.coderefinery/decisions/
  ```
  and these two lines to `.gitattributes`:
  ```
  /.coderefinery/history/*.jsonl merge=union
  /.coderefinery/decisions/*.jsonl merge=union
  ```
  Until the store is ignored, every command prints `coderefinery: .coderefinery/coderefinery.db is not git-ignored; add to .gitignore:` and the block on stderr.
* Thresholds and gates come from `.coderefinery/config.json` (optional, committed; an unknown or removed key is exit 1 and names its replacement) or from `--set key=value` (repeatable): `coderefinery assay --set thresholds.crap=8`. Defaults: `thresholds.crap` 10 (a function offends at CRAP ≥ 10), `thresholds.dry` and `thresholds.jsx` 0.8 (a pair offends at score ≥ 0.8), `react.<metric>` as in `references/react.md`. Keep the defaults unless the project agreed on others. The `gates.*` keys are in `references/gates.md`.
* `assay --changed` and `refine --changed` list only findings in added, modified and untracked files (`git status`); `--base <ref>` in the files changed since the merge base with `<ref>`. They only narrow what is listed: CRAP inputs, the covering set and unique kills still use the whole tree. Outside a git repository `--changed` exits 1 with git's message. measure has no `--changed`: `measure --base <ref> --affected` runs only the tests a change can affect (see Gates).
* Every finding has an 8-character ID in the first column (`6b38cb2a`), stable across edits. Quote it when you report or discuss a finding.
* A section that lacks a measured layer is not judged and says which command adds it: `not judged: missing mutants: run coderefinery measure --mutants`. Add the flag to the suite's call and run it again; never read a not-judged section as clean.
* Exit codes, every command: 0 nothing at or over a threshold. 1 usage, config, git or internal error (one line `coderefinery: <message>`). 2 cannot measure: a test or the build failed, the runner wrote no results, or a tool is missing (the line names what to install). 3 a gate failed: a finding at or over its threshold that no decision accepts (see Decisions), or, with `--gate`, a gate of `gates.*`. 4 not judged: a section named with `--only`, or a layer listed in `gates.require`, has no measured data. 2 wins over 3, 3 over 4. `--report-only` (assay, refine) exits 0 even with findings.
* `--json` (a global flag: `coderefinery assay --json`) prints one JSON document instead of text: `{"schema":1,"command","snapshot","sections","findings","not_judged"}`. `coderefinery export --json` prints everything the snapshot holds (runs, layers, findings); give it a file outside the project, or under `.coderefinery/`, to write one.

### Reference files

Paths are relative to this skill's directory (`${CLAUDE_SKILL_DIR}` in Claude Code). Open a file when its trigger applies; do not load them all.

* `references/python.md`, `references/typescript-javascript.md`, `references/go.md`, `references/java.md`, `references/rust.md`, `references/clojure.md`: before you pick the calls for a project, for each language it contains; and whenever measure exits 2, a layer shows `error` or `failed`, a file is not measured, or a result looks wrong. Each covers where suites hide in that ecosystem, the commands you pass and what measure adds, coverage and per-test tools with install hints, how mutants run, arm granularity, and what is approximate.
* `references/testing.md`: before `measure --per-test` or `--mutants`, before acting on refine output (logged errors included), before deleting or merging a test, and when mutants time out or are killed by `<build>` for no visible reason.
* `references/react.md`: before acting on assay's `React` or `Duplicate JSX` sections, `Runtime renders` (`measure --renders`), or React operators in refine's gaps (`drop render`, `noop onClick`, `drop dep`, ...).
* `references/gates.md`: before acting on a gates block (`measure --gate`, `store merge --gate`), when one exits 3 or 4, when an item is deferred, when you set `gates.*`, and when you set up CI.
* `references/install.md`: the launcher exits 127, the version is not the expected one, or a command finds no files.
* `references/errors.md`: a message you don't understand. One row per error and note the CLI prints, by command: what it means, its exit code, what to do.

## The loop

The loop tells you what to fix. It gives no verdict: the gate is the verdict.

Local loop, run many times while you work (expect many runs):

1. Run each suite your change touches with its call, plus `--base HEAD~1 --affected --per-test --mutants`: `coderefinery measure --project packages/core --suite unit --base HEAD~1 --affected --per-test --mutants -- npx vitest run`. It runs only the tests the change since `HEAD~1` can affect and mutates only the functions it changed. With no stored snapshot of `HEAD~1` or an ancestor the suite runs whole (`affected: no snapshot of <commit> or of an ancestor in the store: the suite runs whole`): still right, only slower.
2. Exit 2, or a layer shown as `results:failed`, `coverage:error`, ...: fix that first (see Measure). Nothing else is judged from a failed layer.
3. `coderefinery refine --only gaps`.
4. Fix the gaps your change made (see Refine), one at a time. Go back to 1.

The verdict, once, before you open or update a pull request:

5. The base needs a baseline in the store: on the base commit, each suite's call (without `--base`), then `coderefinery assay` and `coderefinery refine`. A base never assayed or refined is judged leniently (`the baseline snapshot was never assayed; head findings first-judged: ...`).
6. Back on the branch, each suite's call with `--base origin/<target> --affected --gate`: `coderefinery measure --project packages/core --suite unit --per-test --mutants --base origin/main --affected --gate -- npx vitest run`. With several suites, then `coderefinery store merge --into .coderefinery/coderefinery.db --base origin/main --gate`.
7. Exit 0 from every call and the merge means done. 3: fix the `New` rows, then back to the loop. 2: tests or the build failed. 4: a required layer is missing; never read it as a pass (see Gates).

## Measure

* Every call measures one suite of one project: `coderefinery measure [--project DIR] --suite NAME [--kind unit|integration|e2e] [--per-test] [--mutants] -- <command>`. Run it from the repository root, one call per suite. `--project` is the project dir, relative to the root (default `.`): its name, and the dir the command runs from. `--suite` is the suite's name (`[a-z0-9][a-z0-9_.-]*`). The test command after `--` is required; it is never stored (the run key holds its sha256). A call without `--suite` or a command exits 1: `coderefinery: measure needs --suite NAME and the test command after --, e.g. coderefinery measure --suite unit -- npx vitest run (see the skill's Measure section)`.
* A single-project repository needs one call per suite too: `coderefinery measure --suite unit --per-test --mutants -- npx vitest run`.
* measure recognises the runner in the command, also behind `npx`, `pnpm exec`, `yarn`, `bunx`, `uv run`, `poetry run`, `python -m` and leading `K=V` assignments: vitest, jest, mocha, node --test, pytest, go test, mvn and `./mvnw`, gradle and `./gradlew`, cargo test, cargo nextest, kaocha. It keeps your arguments and adds what it needs: the JUnit reporter, coverage of every source file of the repository the suite executes (so a package's dependents' tests count for it), the per-test hook, and test selection for mutants and `--affected`. The language reference says what it adds per runner. `--plan` prints the recognised runner and the full command, and runs nothing.
* An unrecognised command (`npm test`, `make test`, a script) runs as given, without a shell, and gets the env contract: it must write JUnit XML or `go test -json` to `$CODEREFINERY_RESULTS` and may write `coverage.json` (coverage.py), `coverage.out` (a Go coverprofile) or `lcov.info` to `$CODEREFINERY_COVERAGE_DIR`. Use `sh -c '...'` when the command must expand those variables. It gets no per-test footprints (`--per-test` stores level 0 data with a note), `--affected` runs it whole, and each mutant runs it whole. Prefer passing the runner itself (`npx vitest run`, not `npm test`).
* `--kind unit|integration|e2e` declares what the suite's tests are, for refine's levels; without it the level is inferred per test file. Declare a kind only when every test of the call is that kind. An `e2e` suite's coverage is shown apart and never lowers CRAP, and an e2e suite is never mutated (`--kind e2e --mutants` exits 1).
* Read: stderr streams the test output. stdout has one row per call, then notes:
  ```
  Project        Suite  Runner               Action  Tests                          Layers
  packages/core  unit   vitest (behind npx)  ran     3 passed, 0 failed, 0 skipped  results coverage footprints mutants

  packages/core unit: mutants: 2 killed, 2 survived, 6 uncovered (4 run, 0 carried)
  ```
  `Carried into the snapshot: apps/web dom, apps/web unit` names the other suites whose stored runs the snapshot keeps, so assay and refine judge the whole repository after one call.
* A call whose command and inputs (the project's files, the files its last run covered, lockfiles, toolchain versions) are unchanged reuses its stored run: Action `reused`. `--fresh` runs it again.
* A layer that failed is listed as `results:failed` or `coverage:error`, and a note says why. Fix these first: assay and refine cannot judge what was not measured.
* Exit 2 means a test failed, the build failed, the runner wrote no results, or a tool is missing: the note names what to install. Fix the tests, or install what the line names; coderefinery never installs anything.
* `--per-test` records what each test executes (its footprint). `--mutants` alone means `--mutants=changed`: only functions changed since the last mutants run are mutated. In the others a kill is carried while its killing tests still exist; a survivor is carried only with per-test footprints and when no test that runs its line changed, otherwise it runs again. `--mutants=all` re-runs every site, `--lines <n,...>` limits the lines, `--include-uncovered` also runs sites no test covers, and paths after the flags limit the mutated files. A call mutates its own project's files only (`--project .` is the whole repository); `--mutants-scope covered` (or config `mutants.scope`, per project `projects.<dir>.mutants.scope`) also mutates the other projects' functions its suite's coverage runs, and a path outside the project is mutated whatever the scope. A mutant runs the call's own command, narrowed to the tests that execute its line when the suite has footprints; a survivor is confirmed with the whole suite: the same verdicts, faster.
* Mutants run in copies of the repository under `.coderefinery/work/workers/` (dependency directories such as `node_modules` and `.venv` are linked, workspace links point at the copy), removed when measure ends. Tools that watch the tree (tsc, eslint, IDE indexers) should exclude `.coderefinery/`.
* For Go and Rust, set `mutants.engine` to `schemata` (config, or `--set mutants.engine=schemata`; per project: `projects.<dir>.mutants.engine`) to skip the copies: one build holds every mutant behind a switch, and each run turns one on. The verdicts match (except tests that are random themselves); in the benchmark it ran 1.4× (ripgrep) to 5× (fzf) faster with far fewer builds. It covers `go test`, `cargo test` and `cargo nextest` calls without coverage flags; other runners, and sites a switch cannot hold, use the copies. Keep `mirrors` (the default) for a project whose tests write into the tree.
* If kills turn into `<timeout>` only on a loaded machine, add `--min-timeout <seconds>` (for example 300). The timeout is `max(--min-timeout, --timeout-factor × the unmutated run)`, defaults 2 s and 10.
* Other flags: `--renders` (React render counts, see `references/react.md`), `--repeat <n>` (a test whose status changes is flaky), `--no-coverage` (results only), `--max-workers <n>`, `--keep-raw` (keep the tool reports under `.coderefinery/work/raw/`), `--verbose` (print each command). `--base`, `--affected`, `--gate` and `--record` are in Gates and History.

## Picking the calls

Nothing discovers suites: measure runs exactly the calls you give it. Before the first measure in a repository, read its setup and write down one call per suite:

* Projects: the workspace members (`package.json` `workspaces`, `pnpm-workspace.yaml`, `go.work`, Cargo `[workspace]`, Maven `<modules>`, Gradle `settings.gradle`, uv `[tool.uv.workspace]`). A project is the dir its suite's command must run from; it may be the root.
* Suites: each distinct way the project's tests run. Read `package.json` scripts (`test`, `test:unit`, `test:e2e`), Vitest `test.projects` and Jest `projects` (one call per project: `vitest run --project dom`, `jest --selectProjects unit`), pytest `testpaths`, markers in `addopts` and extra ini files (`-m integration`, `-c pytest-integration.ini`), Go build tags (`-tags integration`), Maven Failsafe ITs (`verify`), Gradle test tasks (`integrationTest`), Cargo `#[ignore]` tests and `required-features` (`--run-ignored all`, `--features`). The language references list the places per ecosystem.
* Name each suite for what it is (`unit`, `dom`, `integration`, `e2e`) and pass `--kind` when the whole suite is one kind.
* Jest instruments only files under the dir it runs from: a Jest suite that tests other packages runs from the workspace root with `--selectProjects` (`measure --suite web-unit -- npx jest --selectProjects web`). A call from a package dir prints `jest covers only files under <dir>: run it from the workspace root with --selectProjects to cover other projects`.
* assay, refine and `store merge` list the test files no stored suite ran, under `Not run by any suite` (advice, never gating). Each entry is a suite you missed, or a file no runner picks up: add the call, or tell the user.
* Keep each suite's command the same from run to run (write the calls down for the user): a changed command is a new run of the suite, its old run leaves the snapshot, and switching back runs it again.

## Assay

* Run `coderefinery assay`. It never runs tests: it scores the source, with the coverage the calls stored. Sections: `CRAP`, `Duplicates`, `Duplicate JSX`, `React` (`--only crap,dry,jsx,react`).
* Read: each section's summary line, then one row per finding, worst first. `--top <n>` shortens the tables, never the findings.
  ```
  CRAP: 1 of 30 functions at CRAP ≥ 10.0
    coverage: apps/web dom, apps/web unit, packages/core unit
  ID        CRAP  CC  Cov%  Function                     Location
  bd19b6be  13.1  10  68.8  Cart#useEffect#1 (callback)  src/Cart.tsx:22
  ```
  With more than one suite, the `coverage:` line names the suites whose coverage CRAP uses: a file's coverage is the union of every stored suite that is not `e2e`, whichever project the suite belongs to. e2e suites are listed apart (`e2e reported apart: ...`) and never lower CRAP.
* CRAP = CC² × (1 − coverage)³ + CC. Reduce each listed function under the threshold by splitting it, by testing it, or both. CC 10 or more can never pass by testing alone (at full coverage CRAP equals CC): split the function. Below that, testing it may be enough.
* Consider whether case statements are worth reducing.
* Without coverage the summary says `CRAP: 0 of 5 functions at CC (no coverage) ≥ 10.0`, then `not judged: missing results+coverage: run coderefinery measure`: CRAP is N/A and a function offends at CC ≥ the threshold. A file edited after measure is N/A too (`not judged: stale coverage (1 file changed since measure): run coderefinery measure`). Run the suites' calls again before you trust a clean CRAP section.
* `Duplicates: 1 pairs at score ≥ 0.80`, one row per pair: `f3cdba0d   1.00  src/shop/reports.py:4-12  src/shop/reports.py:15-23`. Eliminate every listed pair. Candidates are functions of at least 4 lines and 20 normalized nodes (`dry.min-lines`, `dry.min-nodes`); plain JavaScript (`.js`, `.mjs`, `.cjs`, `.jsx`) is not compared, TypeScript is. A pair of two test functions is refine's.
* `Duplicate JSX`: repeated JSX subtrees, `src/ProfileCard.tsx:6-17 <section> 7 elements` against `src/TeamCard.tsx:5-16 <section> 7 elements`. Extract each pair into one component whose props carry what differs.
* `React: 7 over a limit in 14 components and 1 hooks`, then one row per metric over its limit (Metric, Value, Limit, Unit, Location): `SettingsPanel` has 9 `props`, limit 7. Each metric's action is in `references/react.md`.
* `not measured (no suite covers it): <files>; add a measure call for it: ...` names source files no stored suite covers: a project with no call. `Not run by any suite` lists test files no stored suite ran. Add the missing calls (see Picking the calls).
* Exit 0: nothing at or over a threshold. Exit 3: at least one finding. Exit 4: a section named with `--only` was not judged (`assay --only crap` before any measure).

## Refine

* Run `coderefinery refine` after every suite's call with `--per-test --mutants`. It runs no test. Sections: `Gaps`, `Kills`, `Footprints`, `Duplicated tests`, `Same function, different levels`, `Logged errors` (`--only gaps,kills,footprints,dups,levels,logs`).
* Gaps, one row per gap: `survived: + -> -`, `uncovered: 0 -> 1 · line never executed`, or an untested arm of a branch point some test reached (`if not items · true arm never taken`, Go `block 21-23 never executed`). A row is a gap only when every suite misses it: a mutant any suite kills is killed.
* Cover the uncovered: an `uncovered:` row is code no test executes. Write a test for it.
* Kill the survivors: a `survived:` row is a change the tests did not notice. Add or sharpen the assertion that would fail.
* Delete dead code: a survivor that no honest test can kill marks code that does nothing. Remove it.
* For an untested arm, write the test that takes that arm. If no honest input can reach it, delete the dead arm. How precise an arm is depends on the language: see `references/testing.md`.
* `tested by dependents only: packages/core toCents ← apps/web dom, apps/web unit: push a test down into packages/core`: only another project's tests run that function. Write the package's own test. `only covered by e2e (...)`: only an e2e suite runs it; add a unit or integration test.
* Kills, one row per test: Kills (mutants the test fails on), Unique (kills no other test has), Fns, Level (`unit`, `integration`, `api`, `e2e`: the suite's `--kind`, else from the file's path; `unit~` means guessed from fan-out) and Shadowed by. A test file two suites of one project run gets one row per suite: `apps/web/test/price.test.js::price applies a discount @dom`.
* Kills 0, shown as `(no kills)` or `(no kills; runs 2 fns)` under Shadowed by: the test notices no change to the code. Delete the test.
* Unique 0 with tests under Shadowed by: read those tests. If they are at the same or a lower level, delete this test. If this test guards a seam (an integration boundary the lower tests stub out), keep it and say why in the commit message. The same file run by two suites (`@unit`, `@dom`) shadows itself: keep the file if each environment is meant to be tested; otherwise narrow one suite's include.
* Unique 0 with `-` under Shadowed by: the covering set needs it. It is not an offender; keep it.
* Only suites that ran mutants are judged: the tests of a suite with no mutants run are listed apart under `Tests of suites without mutants`, with the call to run (`... --mutants -- <command>`); tests of e2e suites under `E2E tests`. Neither is ever zero-kill or shadowed.
* `Same function, different levels`: `keep unit; integration adds no kills here` means keep the lower-level test; keep the higher one only if it has unique kills elsewhere. `keep both; integration kills 1 here that unit tests miss: push a unit test down` means write that lower-level test, then apply this rule again.
* `Footprints` (advice, never gated): a test that re-tests a dependency, the only guard of a function, two tests on the same path, the same assertion in several tests. Across projects the finding names both (`only guard: packages/core toCents ← apps/web test/price.test.js`): push the test down into the package. The action per finding is in `references/testing.md`.
* `Duplicated tests`: a pair of test functions with the same structure. Parametrize them (one test over a table of cases), or extract the shared setup into a fixture or helper.
* `Left out of the math` lists worker-unstable tests (they fail in an unmutated copy of the project), tests that failed at random while mutants ran (flaky: credited with no kill), failing and skipped tests; the Kills table marks flaky ones `(flaky; left out)`. Fix those tests; do not delete them.
* `refine: unattributed kills: N <timeout>, M <build>` on stderr counts kills credited to no test. They are not offenders.
* Deleting every shadowed test keeps every killed mutant killed. Prove it: after deleting, re-run each affected suite's call with `--per-test --mutants=all`, then `refine`; no mutant that was killed may now survive.
* `--group` gives one row per parametrized test instead of one per case.
* Exit 0: no gate finding. Exit 3: a survivor, a test that kills nothing or is shadowed, a duplicated test pair, or a logged error or swallowed failure. Exit 4: a section named with `--only` was not judged (`refine --only kills` before any call with `--mutants`).

## Logged errors

* A green test can hide a problem: the code it runs logged an error, a warning, or swallowed a failure, and the test asserted nothing about it. Every measure call keeps what its passing tests logged and prints `. unit: logged in passing tests: 1 error, 1 warning, 1 swallowed (3 messages)`. `refine --only logs` lists them by signature (the message with its numbers, paths and ids stripped): kind, count, the message as logged, where the output says it was raised (`lib/inventory.js:5`, `-` when it names no place), and the tests that logged it (`(suite)` for output no single test owns).
* `error`: anything a test wrote to stderr, and ERROR/FATAL log lines. `warning`: `console.warn`, Python warnings, deprecations, WARN lines. `swallowed`: an unhandled rejection, a caught panic, an exception logged with its stack trace and ignored, a leaked handle.
* For each row, in this order: fix the code that logs it (the test exercised an error path: a refused input, a rejection nobody awaits, an exception dropped); or, when the test means to provoke it, assert on the log in the test and silence it there (capture the logger or stderr, `expect(console.error).toHaveBeenCalledWith(...)`, `caplog`, `pytest.warns`, `#[should_panic]` or a checked `catch_unwind`); or, only with the user's say-so, accept it with the reason: `coderefinery decide accept <id> --why "..."` (see Decisions).
* A new error or swallowed signature fails the gates like a new survivor; a new warning warns (`gates.findings.logged-warning: fail` makes it fail). A signature the base already logged never fails. `references/testing.md` has what each runner can and cannot capture.

## Prove a test catches a break

A test can be too weak and still pass. Break the code it targets on purpose: the test must fail. After you write or change a test:

1. Mutate exactly the lines it targets: `coderefinery measure [--project DIR] --suite S --per-test --mutants=all --lines <n,...> [<file>] -- <command>`. `<file>` (relative to the root) keeps the same line numbers of other files out: `coderefinery measure --project packages/core --suite unit --per-test --mutants=all --lines 23,24 packages/core/src/index.js -- npx vitest run`. Use `=all`: plain `--mutants` carries the earlier kills of a function whose code did not change, so the new test is never credited with them.
2. `coderefinery refine --only gaps,kills`.
3. Read it:

| you see | it means | do |
|---|---|---|
| no `survived:` row on those lines, and the test's Kills equals measure's `<n> killed` | this test fails on every break there | done |
| a `survived:` row on those lines | the test is too weak | Strengthen the assertion: the exact value, the boundary, the other arm. Run 1 again. |
| a survivor no honest test can kill (`if (rate <= 0) return total;` before `total - total * rate`: `<=` → `<` changes nothing) | an equivalent mutant, or dead code | Remove the code. Or, only when the user agrees, `decide accept <id> --why "..."` (see Decisions). |
| the test's row says `(no kills)` | it notices no break on those lines | Rewrite it to assert the behaviour it claims to test. |

4. `--mutants=all --lines` narrows the suite's stored mutants to those lines, so refine's Kills now undercounts every other test. Run the suite's full call (`--per-test --mutants`) again before you judge the whole suite.

## Gates

* Before you open or update a pull request, judge the change against its base: run each suite's call with `--base <ref> --affected --gate` (base: the branch the pull request targets, e.g. `origin/main`). `--affected` runs only the tests whose stored footprints touch the change, plus new and changed tests, and carries the others; with `--mutants`, only changed functions are mutated. A call fails only on what this change made worse: old debt never blocks, and every fix becomes the floor.
* The baseline is the store's snapshot of `merge-base(HEAD, <ref>)`, else the newest stored ancestor of it. Build it by running the same calls (without `--affected`, with the levels you will judge at) on the base commit into the same store. `--gate` needs `--base`; `--base` without `--gate` only carries the baseline's other suites and judges nothing.
* Read the gates block, then the findings tables:
  ```
  gates: FAIL · apps/web unit · baseline: store (main 6bfa39f41a26)
    coverage  75.0 % → 75.0 %      no-drop (tolerance 0.5)  pass
    kill-rate  81.8 % → 81.8 %     no-drop (tolerance 1)    pass
    findings  1 new · 1 unchanged                           FAIL (new)
  ```
  A metric gate compares the suite's own numbers with the baseline's: coverage of its project's files by this suite, the kill rate of the mutants it ran (`kill-rate`: killed / (killed + survived); the totals' `mutation_score` is killed / all sites, uncovered included), CRAP and duplicate counts of the project's files. `findings` is the finding ratchet over the project's files and the suite's tests. Repository-wide and per-project numbers over every suite come only from `store merge`.
* `New` (exit 3): over a threshold here, absent or under on the base. Fix every one before you push; the actions per kind are in Assay and Refine.
* `Worsened`: over on both sides, worse here. It warns by default (`gates.findings.worsened: fail` makes it fail). Fix it when the change touched that code; otherwise report it to the user.
* `Newly judged` (warns): a finding in a function the base never judged (never mutation-tested), on a line this change did not touch. On a line it did touch it is `New`. When you are already in that function, add the missing assertion; otherwise report it.
* `Fixed`, `Improved`: report them. `Unchanged`: old debt; do not fix it inside an unrelated change unless the user asks. `Accepted`: a decision covers it; it never fails.
* `deferred`: a survivor, or an uncovered changed line, in a function the baseline shows another suite covering: `deferred  uncovered line packages/core/src/index.js:16  (covered by apps/web dom in the baseline)  judged by store merge`. It never fails the call. Judge the union: `coderefinery store merge --into <store> --base <ref> --gate` with no input stores judges one store that every call wrote; parallel jobs merge their stores (`store merge a.db b.db c.db --into head.db --base <ref> --gate`). Never report a change as passing while a deferred item is unjudged.
* Exit codes of `--gate`: 0 pass (worsened, newly judged and deferred items are listed); 2 a test or the build failed (2 wins); 3 a gate failed; 4 a layer `gates.require` lists was not measured (3 wins over 4). Never read 4 as a pass: add the layer to the calls and run again.
* With no baseline snapshot in the store (a fresh clone, an evicted CI cache) the suite runs whole, `no-drop` gates compare with the newest committed history line of the base branch (`baseline: history (store cache missing)`), and every finding is judged for the first time: only those on lines the change wrote fail.
* Renamed files and moved functions keep their findings: a rename is never new + fixed. Metric gates (`no-drop`, `min`, `max`, `changed-lines`) are off until `gates.*` sets them. `references/gates.md` has the config, `store merge`, the no-cache rules and a CI workflow.

## Don't game the gates

A gate passes when the code and the tests are right, never by changing what is measured. Never pass a gate by:

* deleting or weakening a test that kills mutants no other test kills (Unique > 0 in Kills): the gates now fail on it, a `lost-guard` finding when no test runs the line any more, a new survivor when another test still runs it;
* adding a coverage-ignore pragma (`# pragma: no cover`, `/* istanbul ignore ... */`, `/* v8 ignore ... */`, `/* c8 ignore ... */`): on a changed line it is a `coverage-ignore` finding;
* `decide accept` without the user asking for that finding (see Decisions);
* widening `paths.exclude`, or declaring `--kind e2e`, to keep code out of CRAP or mutants;
* lowering thresholds or gates in `.coderefinery/config.json` (`thresholds.*`, `react.*`, `gates.*`), or with `--set` or `--gate KEY=VALUE`;
* `--set mutants.confirm-kills=false`, `--set mutants.confirm-survivors=false`, `--report-only` or any other switch that makes the numbers look better without changing the code or the tests.

If a finding cannot be fixed honestly, leave it open and tell the user its ID, what it is and why.

## Decisions

* Never run `coderefinery decide accept` without the user's explicit say-so for that finding. Fix the finding instead; propose an acceptance only when the user says the finding is the right call (a parser complex by nature, a seam test that repeats a check on purpose).
* Always record who decided and why: `coderefinery decide accept <id> --why "<the user's reason>" --who <the user>`. `--why` is required. `--who` defaults to `git config user.email`; pass the person who decided. Add `--expires YYYY-MM-DD` when the acceptance should be reconsidered.
* An accepted finding is still listed, its row ending `accepted (who: why)`, with `"status": "accepted"` in `--json`; it never fails a gate. From the day after `--expires` it gates again.
* The ID, the full key (`crap:src/cart.py#cart.Cart/total`) or a pattern with `*` (`dup:src/legacy/*`, every matching gate finding) names what to decide. A pattern accepts many findings at once: only with the user's say-so for all of them.
* `decide revoke <id> --why "..."` ends an acceptance. `decide list` shows every decided key and its state (accepted, expired, revoked); `decide list --stale` the acceptances no current finding matches; `decide prune` revokes those. Run assay and refine first: prune only counts the kinds they judged on the working tree.
* Decisions are lines in `.coderefinery/decisions/decisions.jsonl`. Commit the file with the change: the pull request review is where an acceptance is approved. Never edit its lines to change a decision; append one with `decide`.

## Stats

* `coderefinery stats` prints the numbers of the latest measured snapshot from the store: line and arm coverage, functions, CRAP max and offenders, duplicate pairs, mutants by outcome with the mutation score and the kill rate, tests, zero-kill, shadowed and flaky tests, suite seconds, logged errors, warnings and swallowed failures (signatures), and when each was last measured. It is read-only: it runs no tests, writes nothing, never gates (exit 0; 1 on a usage error or no store).
* Use it before a change, to see where the code stands, and after, to see what the change moved: `coderefinery stats --base origin/main --changed` (base and Δ columns against the snapshot the gates use; `--changed` keeps the projects, files or functions the change touched). Add `--by file` or `--by function` for detail, `--sort crap_max` or `--sort coverage` with `--top 10` to find the worst first. Run each touched suite's call (and assay, refine) before it: stats only reads what was measured.
* `--by repo|project|suite|file|function` (default project, or repo for one project). Project, repository, file and function rows count the union over suites (a line covered or a site killed by any suite; e2e coverage apart); suite rows each suite's own runs. The header says which.
* A `–` is a number whose layer was not measured; its footnote names the call or command that adds it (`no mutants layer: run coderefinery measure --project apps/web --suite dom --mutants -- <command>`, `not assayed: run coderefinery assay`). Never read a `–` as 0. Without a baseline snapshot, `--base` says `baseline: none · no baseline snapshot in the store (store cache missing)` and prints no Δ.
* Report the numbers your change moved with their Δ; `--json` gives every row with `metrics`, `base`, `delta` and `not_judged`.

## History

* History is written only on purpose. `measure ... --record` appends one line per call to `.coderefinery/history/<YYYY-MM>.jsonl` (commit, branch, project, suite, kind, layers, the suite's own numbers and the repository's totals); `decide` writes `.coderefinery/decisions/`. Calls without `--record`, assay, refine and `store merge` write no history.
* Record only when the user asks, locally: typically on the base branch after every suite's call has run, `--record` on each call (run assay first, so the lines carry the CRAP and duplicate counts). The user commits the lines with a change of their own. CI never records or pushes history. The `no-drop` gates read the committed lines when the store has no baseline.
* `coderefinery history` prints one row per snapshot, newest first, then the trend from the oldest row shown to the newest. `--suite apps/web/dom` (project dir, slash, suite name; a root project's suite is just its name) prints one suite's own numbers; `--metric mutation_score` (or any metric `stats` prints: `coverage`, `crap_max`, `survived`, `tests`, `suite_s`, ...; `--metric score` still reads as `mutation_score`) one value per snapshot with its change, and an unknown name exits 1 listing the recorded ones; `--since YYYY-MM-DD`, `--limit N`, `--json`.
* Report the trend of the totals your change moved.

## Example: a JavaScript workspace

npm workspaces with `packages/core` (an internal package) and `apps/web` (imports `@m/core`; its `vitest.config.js` has `test.projects` `unit` and `dom`). Three suites, three calls, from the root:

```
coderefinery measure --project packages/core --suite unit --per-test --mutants -- npx vitest run
coderefinery measure --project apps/web --suite unit --per-test --mutants -- npx vitest run --project unit
coderefinery measure --project apps/web --suite dom --per-test --mutants -- npx vitest run --project dom
coderefinery assay
coderefinery refine
```

* assay's `coverage: apps/web dom, apps/web unit, packages/core unit`: web's tests count for core's files.
* refine: `tested by dependents only: packages/core toCents ← apps/web dom, apps/web unit: push a test down into packages/core`: write core's own test of `toCents`. Web's calls mutate web's files only (`mutants: 10 covered sites outside apps/web skipped (packages/core 10): ...`); with `--mutants-scope covered` on them, refine also shows `only guard: packages/core toCents ← apps/web test/price.test.js`. `apps/web/test/price.test.js` runs in both web suites, so its rows end in `@unit` and `@dom`.
* On a branch, each call again with `--base origin/main --affected --gate`, then the union:
  ```
  coderefinery measure --project packages/core --suite unit --base origin/main --affected --gate --mutants -- npx vitest run
  coderefinery measure --project apps/web --suite unit --base origin/main --affected --gate --mutants -- npx vitest run --project unit
  coderefinery measure --project apps/web --suite dom --base origin/main --affected --gate --mutants -- npx vitest run --project dom
  coderefinery store merge --into .coderefinery/coderefinery.db --base origin/main --gate
  ```
  A change to `toCents` leaves core's call with `deferred  uncovered line packages/core/src/index.js:16  (covered by apps/web dom in the baseline)`; the merge judges it `covered by apps/web dom, apps/web unit`.

## Refactoring

* Pin what the code does.
* Change the structure.
* Prove the behavior did not change.

# Practice

## Keep a Log

* Keep a log of every action you take and the reason you took it.
* Report that log upon completion.

## Guard the Context Window

* Keep the main thread small.
* Send the bulk elsewhere, and keep the summary.

## Worktree Cleanup

* Find what is safe to remove, confirm nothing still in use needs it, then reclaim the disk.
* Uncommitted work waits for a decision.

## Commit and Push

* Commit often, in small ordered commits.
* Each commit says why, what changed, and how you proved it.
* Push to the main line at the end.

# Credits

Adapted from [ub-mode](https://github.com/unclebob/ub-mode) by Robert C. Martin (MIT, see `LICENSE`). The principles are his text, unchanged. The quality gates run `coderefinery` (measure, assay, refine), whose CRAP scores, duplicate pairs and mutation outcomes are checked against his [crapper](https://github.com/unclebob/crapper), [dryer](https://github.com/unclebob/dryer) and [mutator](https://github.com/unclebob/mutator).
