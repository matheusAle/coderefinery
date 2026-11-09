---
name: coderefinery
description: >
  Follow the reduced principles when writing or changing code. Every change
  follows First Make it Work, then Then Make it Right, then Follow Practice.
  Use when the user runs /coderefinery or asks for the reduced principles. Ships a
  launcher for coderefinery, whose quality gates run in three steps: measure runs
  the tests once and stores coverage, per-test footprints and mutation results;
  assay scores CRAP, duplication, duplicate JSX and React components and hooks;
  refine reports surviving mutants, untested branches, tests that kill nothing or
  are shadowed by others, and duplicated tests.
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
* Run from the project root, in this order: measure, then assay, then refine; before a pull request, `diff` (see Diff). `measure` is the only command that runs tests; it stores what they do in `.coderefinery/coderefinery.db`. `assay` judges the code and `refine` judges the tests from that store. After every fix, re-run all three until assay and refine are clean.
* In Claude Code the first step is `"${CLAUDE_SKILL_DIR}/scripts/coderefinery" measure --per-test --mutants`. For the code alone, plain `measure` then `assay` is enough.
* Once per project, add this block to `.gitignore`:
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
  Until the store is ignored, every command prints `coderefinery: .coderefinery/coderefinery.db is not git-ignored; add to .gitignore:` and the block on stderr. Never commit `coderefinery.db`: it is a cache that `measure` rebuilds.
* Thresholds come from `.coderefinery/config.json` (optional, committed; an unknown key is exit 1) or from `--set key=value` (repeatable): `coderefinery assay --set thresholds.crap=8`. Defaults: `thresholds.crap` 10 (a function offends at CRAP ≥ 10), `thresholds.dry` and `thresholds.jsx` 0.8 (a pair offends at score ≥ 0.8), `react.<metric>` as in `references/react.md`. Keep the defaults unless the project agreed on others.
* `--changed` (all three commands) narrows to added, modified and untracked files from `git status`; `assay --base <ref>` to the files changed since the merge base with `<ref>`. In assay and refine it only narrows what is listed: CRAP inputs, the covering set and unique kills still use the whole tree. In measure it runs only the modules that hold a changed file; the others keep their stored runs. Outside a git repository `--changed` exits 1 with git's message.
* Every finding has an 8-character ID in the first column (`6b38cb2a`), stable across edits. Quote it when you report or discuss a finding.
* A section that lacks a measured layer is not judged and says which command adds it: `not judged: missing results+mutants: run coderefinery measure --mutants`. Run that command; never read a not-judged section as clean.
* Exit codes, every command: 0 nothing at or over a threshold. 1 usage, config, git or internal error (one line `coderefinery: <message>`). 2 cannot measure: a test or the build failed, the runner wrote no results, or a tool is missing (the line names what to install; other modules are still stored). 3 a gate failed: a finding at or over its threshold that no decision accepts (see Decisions). 4 not judged: a section named with `--only`, or a layer listed in config `gate.require`, has no measured data. `--report-only` (assay, refine) exits 0 even with findings.
* `--json` (a global flag: `coderefinery assay --json`) prints one JSON document instead of text: `{"schema":1,"command","snapshot","sections","findings","not_judged"}`. `coderefinery export --json` prints everything the snapshot holds (runs, layers, findings); give it a file outside the project, or under `.coderefinery/`, to write one.

### Reference files

Paths are relative to this skill's directory (`${CLAUDE_SKILL_DIR}` in Claude Code). Open a file when its trigger applies; do not load them all.

* `references/python.md`, `references/typescript-javascript.md`, `references/go.md`, `references/java.md`, `references/rust.md`, `references/clojure.md`: the first time you run measure in a project, for each language it contains; and whenever measure exits 2, a layer shows `error` or `failed`, a file is `not measured`, or a result looks wrong. Each covers the commands measure runs, coverage and per-test tools with install hints, the mutant test command, arm granularity, and what is approximate.
* `references/testing.md`: before `measure --per-test` or `--mutants`, before acting on refine output, before deleting or merging a test, and when mutants time out or are killed by `<build>` for no visible reason.
* `references/react.md`: before acting on assay's `React` or `Duplicate JSX` sections, `Runtime renders` (`measure --renders`), or React operators in refine's gaps (`drop render`, `noop onClick`, `drop dep`, ...).
* `references/diff.md`: before acting on `coderefinery diff` output, when it exits 4, and when a base is measured in a temporary checkout or read from a bundle.
* `references/install.md`: the launcher exits 127, the version is not the expected one, or a command finds no files.

## Measure

* Run `coderefinery measure --per-test --mutants`. Per module (the nearest `pyproject.toml`, `go.mod`, `package.json`, `pom.xml`, Cargo workspace, ...) it runs the tests once with a JUnit reporter and line and branch coverage; `--per-test` also records what each test executes; `--mutants` runs the mutants and records which tests kill each one.
* Read: stderr streams the test output and ends each module with a line such as `python .: pytest 8 passed, 0 failed, 0 skipped [results, coverage, footprints]`. stdout ends with the module table, then notes:
  ```
  Module  Language  Tool    Action  Tests                          Layers
  .       python    pytest  ran     8 passed, 0 failed, 0 skipped  results coverage footprints mutants

  python .: mutants: 6 killed, 1 survived, 0 uncovered (7 run, 0 carried)
  ```
* A module whose inputs did not change is not run again: `reused <hash> (inputs unchanged)`. `--fresh` re-runs it. `--plan` prints the modules and commands and runs nothing.
* A layer that failed is listed as `results:failed` or `coverage:error`, and a note says why (`python .: coverage: no coverage: ...`). A file no plan measures is `not measured: <file>: <why>`. Fix these first: assay and refine cannot judge what was not measured.
* Exit 2 means a test failed, the build failed, or a tool is missing: `python .: pytest is not installed for <py>: run <py> -m pip install pytest`. Fix the tests, or install what the line names; coderefinery never installs anything. Exit 0 with only `not measured` files means nothing ran: read the language reference.
* Mutants run in copies of the project under `.coderefinery/work/workers/` (dependency directories such as `node_modules` and `.venv` are linked), removed when measure ends. Tools that watch the tree (tsc, eslint, IDE indexers) should exclude `.coderefinery/`.
* `--mutants` alone means `--mutants=changed`: only functions changed since the last mutants run are mutated, the other outcomes are carried. `--mutants=all` re-runs every site, `--lines <n,...>` limits the lines, `--include-uncovered` also runs sites no test covers.
* With `--per-test`, a mutant runs only the tests that execute its line, and a survivor is confirmed with the full suite: the same verdicts, faster.
* If kills turn into `<timeout>` only on a loaded machine, add `--min-timeout <seconds>` (for example 300). The timeout is `max(--min-timeout, --timeout-factor × the unmutated run)`, defaults 2 s and 10.
* `--test-command <cmd>` replaces every plan with your command (`/bin/sh -c`, in the root, as one module). It must write JUnit XML or `go test -json` to `$CODEREFINERY_RESULTS` and may write `coverage.json`, `coverage.out` or `lcov.info` to `$CODEREFINERY_COVERAGE_DIR`. For one module only, set `measure.test-command` in the config (`{"measure": {"test-command": {"svc": "make test-ci"}}}`).
* Other flags: `--renders` (React render counts, see `references/react.md`), `--repeat <n>` (a test whose status changes is flaky), `--no-coverage` (results only), `--max-workers <n>`, `--keep-raw` (keep the tool reports under `.coderefinery/work/raw/`), `--verbose` (print each command).

## Assay

* Run `coderefinery assay`. It never runs tests: it scores the source, with the coverage `measure` stored. Sections: `CRAP`, `Duplicates`, `Duplicate JSX`, `React` (`--only crap,dry,jsx,react`).
* Read: each section's summary line, then one row per finding, worst first. `--top <n>` shortens the tables, never the findings.
  ```
  CRAP: 1 of 30 functions at CRAP ≥ 10.0
  ID        CRAP  CC  Cov%  Function                     Location
  bd19b6be  13.1  10  68.8  Cart#useEffect#1 (callback)  src/Cart.tsx:22
  ```
* CRAP = CC² × (1 − coverage)³ + CC. Reduce each listed function under the threshold by splitting it, by testing it, or both. CC 10 or more can never pass by testing alone (at full coverage CRAP equals CC): split the function. Below that, testing it may be enough.
* Consider whether case statements are worth reducing.
* Without coverage the summary says `CRAP: 0 of 5 functions at CC (no coverage) ≥ 10.0`, then `not judged: missing results+coverage: run coderefinery measure`: CRAP is N/A and a function offends at CC ≥ the threshold. A file edited after measure is N/A too (`not judged: stale coverage (1 file changed since measure): run coderefinery measure`). Run measure before you trust a clean CRAP section.
* `Duplicates: 1 pairs at score ≥ 0.80`, one row per pair: `f3cdba0d   1.00  src/shop/reports.py:4-12  src/shop/reports.py:15-23`. Eliminate every listed pair. Candidates are functions of at least 4 lines and 20 normalized nodes (`dry.min-lines`, `dry.min-nodes`); plain JavaScript (`.js`, `.mjs`, `.cjs`, `.jsx`) is not compared, TypeScript is. A pair of two test functions is refine's.
* `Duplicate JSX`: repeated JSX subtrees, `src/ProfileCard.tsx:6-17 <section> 7 elements` against `src/TeamCard.tsx:5-16 <section> 7 elements`. Extract each pair into one component whose props carry what differs.
* `React: 7 over a limit in 14 components and 1 hooks`, then one row per metric over its limit (Metric, Value, Limit, Unit, Location): `SettingsPanel` has 9 `props`, limit 7. Each metric's action is in `references/react.md`.
* Exit 0: nothing at or over a threshold. Exit 3: at least one finding. Exit 4: a section named with `--only` was not judged (`assay --only crap` before any measure).

## Refine

* Run `coderefinery refine` after `measure --per-test --mutants`. It runs no test. Sections: `Gaps`, `Kills`, `Footprints`, `Duplicated tests`, `Same function, different levels` (`--only gaps,kills,footprints,dups,levels`).
* Gaps, one row per gap: `survived: + -> -`, `uncovered: 0 -> 1 · line never executed`, or an untested arm of a branch point some test reached (`if not items · true arm never taken`, Go `block 21-23 never executed`).
* Cover the uncovered: an `uncovered:` row is code no test executes. Write a test for it.
* Kill the survivors: a `survived:` row is a change the tests did not notice. Add or sharpen the assertion that would fail.
* Delete dead code: a survivor that no honest test can kill marks code that does nothing. Remove it.
* For an untested arm, write the test that takes that arm. If no honest input can reach it, delete the dead arm. How precise an arm is depends on the language: see `references/testing.md`.
* Kills, one row per test: Kills (mutants the test fails on), Unique (kills no other test has), Fns, Level (`unit`, `integration`, `api`, `e2e`; `unit~` means guessed from fan-out) and Shadowed by.
* Kills 0, shown as `(no kills)` or `(no kills; runs 2 fns)` under Shadowed by: the test notices no change to the code. Delete the test.
* Unique 0 with tests under Shadowed by: read those tests. If they are at the same or a lower level, delete this test. If this test guards a seam (an integration boundary the lower tests stub out), keep it and say why in the commit message.
* Unique 0 with `-` under Shadowed by: the covering set needs it. It is not an offender; keep it.
* `Same function, different levels`: `keep unit; integration adds no kills here` means keep the lower-level test; keep the higher one only if it has unique kills elsewhere. `keep both; integration kills 1 here that unit tests miss: push a unit test down` means write that lower-level test, then apply this rule again.
* `Footprints` (advice, never gated): a test that re-tests a dependency, the only guard of a function, two tests on the same path, the same assertion in several tests. The action per finding is in `references/testing.md`.
* `Duplicated tests`: a pair of test functions with the same structure. Parametrize them (one test over a table of cases), or extract the shared setup into a fixture or helper.
* `Left out of the math` lists worker-unstable tests (they fail in an unmutated copy of the project), failing and skipped tests; the Kills table marks flaky ones `(flaky; left out)`. Fix those tests; do not delete them.
* `refine: unattributed kills: N <timeout>, M <build>` on stderr counts kills credited to no test. They are not offenders.
* Deleting every shadowed test keeps every killed mutant killed. Prove it: after deleting, re-run `coderefinery measure --per-test --mutants=all`, then `refine`; no mutant that was killed may now survive.
* `--group` gives one row per parametrized test instead of one per case.
* Exit 0: no gate finding. Exit 3: a survivor, a test that kills nothing or is shadowed, or a duplicated test pair. Exit 4: a section named with `--only` was not judged (`refine --only kills` before `measure --mutants`).

## Diff

* Before you open or update a pull request, run `coderefinery diff` (base: config `diff.base`, `origin/main`, else `main`; `--base <ref>` names another). It measures the working tree at the levels the base snapshot holds, assays and refines it, and compares it with the base snapshot, finding by finding. It fails only on what this change made worse: old debt never blocks, and every fix becomes the floor.
* Read: `ratchet: FAIL · 1 new · 1 worsened · 2 fixed · 1 unchanged`, then `Totals (base → head)` (`CRAP ≥ 10 functions  290 → 291  (+1)`), then one table per class with the ID, the key, the value before and after.
* `New` (exit 3): a finding over its threshold that the base did not have. Fix every one before you push; the actions per kind are in Assay and Refine.
* `Worsened`: over on both sides, worse here (CRAP up, a function's mutation score down, a test the base had now shadowed). It passes by default; `ratchet.worsened=fail` makes it fail. Fix it when the change touched that code; otherwise report it to the user.
* `Newly judged` (warns, never fails): a finding in a function the base never judged (e.g. never mutation-tested), on a line this change did not touch — old debt seen for the first time. A survivor on a line the change did touch is `New` instead. When you are already working in that function, add the missing assertion; otherwise report it to the user.
* `Fixed` and `Improved`: the change paid down debt. Report them; once merged, the base holds the floor.
* `Unchanged`: old debt, not this change's. Do not fix it inside an unrelated change unless the user asks.
* `Accepted`: a decision covers it (see Decisions). It never fails.
* Exit 4 (`ratchet: NOT JUDGED`): a section was judged on one side only, or no judged base was found. Run the command the `Not judged` line names, then `diff` again; never read it as a pass. `references/diff.md` covers where the base comes from.
* Renamed files and moved functions keep their findings: a rename is never new + fixed. `--json` gives every entry under `sections.ratchet`.

## Decisions

* Never run `coderefinery decide accept` without the user's explicit say-so for that finding. Fix the finding instead; propose an acceptance only when the user says the finding is the right call (a parser complex by nature, a seam test that repeats a check on purpose).
* Always record who decided and why: `coderefinery decide accept <id> --why "<the user's reason>" --who <the user>`. `--why` is required. `--who` defaults to `git config user.email`; pass the person who decided. Add `--expires YYYY-MM-DD` when the acceptance should be reconsidered.
* An accepted finding is still listed, its row ending `accepted (who: why)`, with `"status": "accepted"` in `--json`; it never fails a gate. From the day after `--expires` it gates again.
* The ID, the full key (`crap:src/cart.py#cart.Cart/total`) or a pattern with `*` (`dup:src/legacy/*`, every matching gate finding) names what to decide. A pattern accepts many findings at once: only with the user's say-so for all of them.
* `decide revoke <id> --why "..."` ends an acceptance. `decide list` shows every decided key and its state (accepted, expired, revoked); `decide list --stale` the acceptances no current finding matches; `decide prune` revokes those. Run assay and refine first: prune only counts the kinds they judged on the working tree.
* Decisions are lines in `.coderefinery/decisions/decisions.jsonl`. Commit the file with the change: the pull request review is where an acceptance is approved. Never edit its lines to change a decision; append one with `decide`.

## History

* Every measure, assay and refine run appends one line to `.coderefinery/history/<YYYY-MM>.jsonl`: commit, branch, tool version, measured layers and totals. Commit these files.
* `coderefinery history` prints one row per snapshot, newest first, then the trend, e.g. `trend 1a2b3c4d5e6f → 9f8e7d6c5b4a: CRAP≥ 290 → 288 (-2)`. `--metric crap_over` (or `dup_pairs`, `score`, `survived`, `zero_kill`, `shadowed`, `tests`, `suite_s`) prints one total per snapshot with its change; `--since YYYY-MM-DD`, `--limit N`, `--json`.
* Report the trend of the totals your change moved.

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
