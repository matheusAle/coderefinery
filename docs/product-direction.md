# coderefinery: product direction

Status: agreed with the owner on 2026-11-08. The technical design is `docs/design-cli.md`. This
document says what changes and why, in plain language. Use it as the source for the website
redesign: positioning, story, terms, and what is going away. Phase 2 removed the old commands on
2026-11-08: §1 and §9 describe the product before that cut.

## 1. Where we are

coderefinery started as a byte-for-byte Go port of Uncle Bob's three quality gates: crapper (the
CRAP score), dryer (structural duplication) and mutator (mutation testing). Then it grew: a test
runner (`test`), a test-relevance report (`tests`), per-test footprints, React metrics (`react`),
JSX duplication, React mutation operators and a self-updater. Each addition was bolted on beside the
port, behind hidden flags, so the port could keep matching upstream byte for byte.

The result works, but it has three problems:

- **The tests run again and again.** Up to six commands each run the test suite: `crap` and
  `mutate` run the same coverage command, `test` runs it again with more detail, `react` runs
  coverage and a profiler run. On a real project that is minutes, sometimes hours, spent re-measuring
  the same code.
- **The data cannot be reused.** Each command writes its own files in its own format.
  `mutate --use-existing-coverage` cannot read the coverage `test` just wrote. Our benchmark of
  2026-11-07 hit this, and seven other tool bugs, most of them caused by having several runners for
  one job.
- **The surface is scattered.** React lives in three commands. Fixes for upstream bugs hide behind
  flags (`--fix-overlay`, `--fix-go-coverage`) that everyone should use. The help text is upstream's,
  so our own features are invisible.

## 2. The new direction in one paragraph

coderefinery becomes a refinery: **measure** the code once, **assay** its quality, **refine** its
tests. All three read and write one shared store, so the suite runs once per change and every
answer comes from the same data. On a pull request it measures only what the change touches, runs
only the tests that execute changed lines, mutates only changed functions, and fails only when the
change makes things worse. Humans can accept a finding on the record, with a reason, and the gate
respects it.

## 3. The three layers

| layer | question it answers | what it does |
|---|---|---|
| **measure** | What do the tests actually do? | Runs each project's tests once. Records every result, line and branch coverage. Deeper on request: which lines and branches each test executes (per-test footprints), and which tests kill which mutants (the kill matrix). Mutation is measurement: it measures what the tests notice. |
| **assay** | How good is the code? | Complexity and CRAP per function, duplicated functions, duplicated JSX, React component and hook metrics (props, state, effects, render cost, re-renders). |
| **refine** | Which tests earn their keep, and which are missing? | Survivors and untested branches (tests to write), tests that kill nothing, tests shadowed by others, tests that re-test a dependency, copied tests, tests at the wrong level (keep the lower one). |

The order is the story: measure the ore, assay it, refine it. Assay and refine never run tests;
when a measurement is missing they say exactly what they could not judge and which measure level
would let them.

## 4. What changes for users

- **One run, many answers.** `coderefinery measure`, then `assay` and `refine` as often as you like.
  Re-running `measure` on unchanged projects reuses the stored runs.
- **Gates that ratchet.** `coderefinery diff` compares the change with its base: new problems fail,
  old debt does not, and every improvement becomes the new floor (§5).
- **Decisions on the record.** `coderefinery decide accept <finding> --why "..."` records who
  accepted a finding and why. The gate skips it. The file is plain text, reviewed in the pull request
  like code. Decisions can expire.
- **History.** Every run adds a line to a plain-text history: CRAP offenders, duplicates, mutation
  score, redundant tests, suite time. `coderefinery history` shows the trend.
- **CI that does less work.** In CI the base branch's measurements come from a cache (for this
  project, the `stores/` folder of its Cloudflare R2 bucket, never served publicly). A pull request runs only the tests whose recorded footprint touches a changed
  line, and mutates only the functions it changed. When in doubt (a build file changed, a language
  has no per-test data) it runs the whole project: correctness first.
- **The fixes are just on.** The overlay fixes, Go coverage mapping, kill attribution and React
  mutation operators are the default behaviour, not flags.

## 5. The ratchet

**What it is.** A ratchet turns one way. The gate does not ask "is this codebase good enough?" (an
absolute target a legacy codebase fails on day one). It asks "does this change make it worse than its
base branch?" Three consequences:

- Existing debt never blocks adoption: you can turn the gate on today, on any codebase.
- New debt fails: a pull request cannot add a risky function, a copy, an unnoticed bug or a useless test.
- Every improvement becomes the new floor: once a fix merges, the base is better, and the next pull
  request is held to that.

**The three outcomes** (example: main has 290 functions at CRAP 10 or more):

| the pull request… | count on main → in the PR | result |
|---|---|---|
| adds a function at CRAP 14, or pushes one from 8 to 11 | 290 → 291 | **fail**: a new offender |
| splits two offenders and tests a third | 290 → 288 | **pass**, and 288 becomes the floor once it merges |
| touches nothing risky | 290 → 290 | **pass**: old debt is not this change's fault |

The same holds for every kind of finding: a new duplicate pair, a new surviving mutant, a new test that
kills nothing or is shadowed by others.

**Worsened, but not new.** Some changes make an existing problem worse without adding a new one:

- `parse()` is at CRAP 12 on main and at 30 in the pull request;
- a function's mutation score drops from 90% to 60% (tests that used to catch bugs were weakened);
- a test that earned its keep is now shadowed by a new one.

By default these are **reported in the pull request and pass** (`warn`): the ratchet never blocks a
change for debt it inherited, and the reviewer sees exactly what got worse. A project that wants a
stricter rule sets `ratchet.worsened` to `fail`, and then any worsening fails like a new offender.

**Newly judged: old code seen for the first time.** Main may never have judged part of the code for a
kind of finding. The common case is mutation testing: CI mutates only the functions a change edits,
so most functions on main were never mutated. When a pull request edits one of them, the whole
function is mutated for the first time, and main has no verdict on its surviving mutants. Each one is
judged by its line:

- on a line the pull request added or changed: **new**, it fails like any new offender;
- on a line the pull request did not touch: **newly judged**, listed in the pull request and never
  failing (whatever `ratchet.worsened` says). The change did not write that code; it only brought it
  into view.

Example: `parseVersion()` was never mutated on main. A pull request raises its limit on line 12
(`minor < 10` becomes `minor < 100`). The mutation run finds two surviving mutants: `||` → `&&` on
line 8, and `<` → `<=` on line 12. Line 12's is new and fails the pull request; line 8's is newly
judged: `FAIL · 1 new · 1 newly judged`. Without the line 12 change it would be `PASS · 1 newly
judged`. Once the change merges, main has judged `parseVersion()`, and the usual rules apply: the
next pull request sees that survivor as unchanged old debt, and a new survivor there fails even on a
line it did not touch. The cheap fix, while you are in that function anyway, is the missing assertion
that kills the newly judged mutant.

**Decisions.** Sometimes a finding is the right call: a parser that is complex by nature, a seam test
that deliberately repeats a check. Someone runs `coderefinery decide accept <finding> --why "..."`.
The decision records who accepted it, why, and optionally until when. The ratchet skips accepted
findings, the decision file is reviewed in the pull request like code, and an expired decision gates
again.

**What runs in CI on the diff.** The base branch's measurements are reused from a cache, not
re-measured. The change is measured incrementally: only the tests whose recorded footprint touches a
changed line run (plus new and changed tests), and only the functions the change edits are mutated.
When the tool cannot be sure (a build file changed, a language without per-test data) it runs the
whole project. Then the findings of the change are compared with the base's, finding by finding.

**Why it makes adoption realistic.** A legacy codebase with hundreds of offenders cannot be fixed
before the gate goes on, and an absolute gate that is always red gets switched off. The ratchet is
green on day one, stops the bleeding with the first pull request, and turns every cleanup into
permanent progress, while CI stays fast because a change only pays for what it touches.

Example block for the site:

```
before  main          290 functions at CRAP ≥ 10 · 41 duplicates · 73 surviving mutants
PR #1   adds parse2() CRAP 14                     → FAIL  new offender (291)
PR #2   splits load(), tests save()               → PASS  floor moves: 288
PR #3   parse() CRAP 12 → 30                      → PASS  worsened: reported in the PR (warn)
PR #4   accepts render() CRAP 11 "layout table"   → PASS  decision recorded: who, why, until
PR #5   edits parseVersion(), never mutated       → PASS  newly judged: a survivor on a line it did not touch
after   main          288 functions at CRAP ≥ 10 · the next PR is held to 288
```

## 6. What we keep from Uncle Bob's tools

The numbers. The CRAP formula and its scores, dryer's similarity scores, mutator's mutation sites
and their outcomes stay exactly as upstream computes them. Upstream becomes our **value oracle**:
the harness runs the original Python tools on the same fixtures and checks that the values match.
We no longer match their command lines, help text, printed output or file formats. The skill keeps
Uncle Bob's ub-mode principles word for word.

## 7. Storage, plainly

- Everything coderefinery writes lives in one folder, `.coderefinery/` (it replaces `.metrics/`).
- The store is a **SQLite** database in `.coderefinery/coderefinery.db`. It is a cache: delete it and
  the next `measure` rebuilds it. SQLite gives fast questions over lots of data (which tests touch
  line 42? which mutants did this test kill?) without a server. It is compiled into the binary
  (pure Go, no C toolchain), the one exception to "standard library only".
- **History and decisions are text files** in `.coderefinery/history/` and `.coderefinery/decisions/`,
  one JSON line per event. The configuration is `.coderefinery/config.json` (optional). The folder is
  ignored by git except what a team wants to version (the skill prescribes exactly this):
  ```
  /.coderefinery/*
  !/.coderefinery/config.json
  !/.coderefinery/history/
  !/.coderefinery/decisions/
  ```
  `.gitattributes` adds `merge=union` for the history and decision files, so two branches that both
  appended lines merge cleanly. The database imports the text files; the text files are the truth.
- Mutation testing works in throw-away copies under `.coderefinery/work/`, hidden from test runners
  and removed at the end of every run.

## 8. Glossary (use these words on the site and in docs)

| term | meaning |
|---|---|
| measure / assay / refine | the three layers (§3); also the three commands |
| store | the shared SQLite database every layer reads; a cache |
| snapshot | everything measured for one state of the code (a commit, plus uncommitted changes) |
| level | how deep `measure` goes: suite (results + coverage), per-test (footprints), mutants (kill matrix) |
| footprint | the lines and branches one test executes, and the functions it calls directly |
| kill matrix | which tests fail on which mutants |
| mutant / survivor | a small deliberate bug / a mutant no test noticed |
| CRAP | change risk: complexity × lack of coverage; offends at 10 or more |
| duplicate | two functions (or JSX trees) with the same structure, scored 0 to 1 |
| zero-kill test | a test that notices no mutant |
| shadowed test | a test whose every kill is also made by the tests the suite keeps |
| finding | one thing assay or refine reports, with a stable key and a short id |
| decision | a human's recorded acceptance of a finding, with who, why and an optional expiry |
| ratchet | the gate that fails only on regressions against the base and moves forward as things improve |
| floor | the base's findings: what a change may not go below; every merged improvement raises it |
| worsened | an existing finding that got worse in a change (reported; fails only if the project sets `fail`) |
| newly judged | a finding in code the base never judged (e.g. a function never mutated), on a line the change did not touch (reported; never fails) |
| base | the commit a change is compared with (the merge base with main) |
| test impact selection | running only the tests whose footprint touches the changed lines |
| value oracle | the upstream tools, used to check our numbers, not our output |

## 9. What is dropped

- The commands `crap`, `dry`, `mutate`, `test`, `tests` and `react`. Their work moves into
  `measure`, `assay` and `refine` (mapping: `docs/design-cli.md` §5).
- Byte compatibility with crapper, dryer and mutator: their flags, help text, output and EDN files,
  and with uml-viewer, which read those EDN files (no export for it).
- The `.metrics/` folder: its `*.edn` files and `tests/`, `mutate/` trees (replaced by the store in
  `.coderefinery/`; `export --json` gives one machine-readable document).
- Hidden flags and parity-only behaviour: `--attribute`, `--fix-overlay`, `--fix-go-coverage`,
  `--react`, `--branches`, `--tests`, `--jsx*`, `--use-existing-coverage`, `--coverage-command`,
  `--scan`, the `9.9999` threshold idiom.
- The harness's byte comparison of stdout, stderr and files.

## 10. Website: the story to tell

1. **Pain**: your tests run six times, the reports disagree, and the gate fails on debt nobody
   wrote today.
2. **Measure once**: one run records everything the tests do.
3. **Assay**: the code's quality, from one store: CRAP, duplication, React.
4. **Refine**: which tests to write, which to merge, which to delete, with proof.
5. **Ratchet**: on a pull request, only what changed is measured; new problems fail, old debt never
   blocks, every improvement becomes the floor (§5, with the example block).
6. **On the record**: accepted findings carry a name and a reason.
7. **Same numbers as Uncle Bob's tools**: checked against the originals.

Pages that name commands today and must change: the home page sections and dives, the in-progress
/tests page, and its data file (§11, site rows).

## 11. Cleanup inventory: old docs and files, action and timing

Rule: when a phase lands, every doc that describes code that phase removed is updated or deleted in
the same change. Phases are those of `docs/design-cli.md` §8 (P1 store + measure, P2 assay + refine
and the removal of the old commands, released as **v0.2.0**, P3 history/decide/diff/export, P4 CI
impact selection).
"Keep" = still true. "Reference" = kept as a record of upstream or of the past, with a one-line
header saying so.

| path | action | when |
|---|---|---|
| `docs/spec-crapper.md`, `spec-dryer.md`, `spec-mutator.md` | reference: they specify upstream values the oracle checks; add a header, drop the CLI/stdout/exit/`.metrics` parity sections | P2 |
| `docs/DEVIATIONS.md` | rewrite as "oracle deviations": keep parser rows (A2, P*, J*, G*, R*, T*), delete A1, A3, C*, D1–D2, M1–M9, X1–X12, `--min-timeout` | P2 |
| `docs/ARCHITECTURE.md` | rewrite: store and measure packages | P1 |
| | rewrite: parity policy → value oracle, package table, data flow | P2, P3, P4 |
| `docs/design-tests.md` | rewrite: keep the data model, runner table, cover/level definitions; delete the `test`/`tests` CLI, text report and `.metrics` layout (§2 flags, §4 report, §5) | P1 (runner, layout), P2 (report) |
| `docs/design-footprints.md` | rewrite: §3 file format and §4–5 outputs/CLI become store tables and `measure --per-test`; keep findings and collectors | P1 |
| `docs/design-react.md` | rewrite: §6 command/EDN, §11 command, §12 `dry --jsx` surface, §13 `mutate --react` flag; keep metrics, thresholds, calibration | P2 |
| `docs/benchmarks.md` | keep dated entries (they record the old CLI by design); rewrite §2 method and §7 reproduce for the new runner | P2 |
| `docs/self-audit.md` | reference (dated); replace with a fresh self-audit using the new commands | P2 |
| `docs/PARSERS.md`, `docs/PARSER-BUGS.md` | keep | – |
| `docs/research/coverage-*.md` | reference (tool facts); fix lines that prescribe our old commands | P1 |
| `docs/release.md` | keep; add the store bundle bucket layout | P4 |
| `docs/skills-manager.md` | keep | – |
| `README.md` intro, Usage, Test relevance, React metrics, Duplicate JSX, React mutation operators, Parity status, Layout, Development | rewrite (Usage gets a Measure section in P1); Install, Credits, License keep | P1, P2; ratchet/decide P3; CI P4 |
| `harness/README.md` | rewrite: value oracle, no stdout/stderr/raw columns or normalisation | P1 (mutate), P2 |
| `harness/UPSTREAM.md` | reference; drop notes that only mattered for output normalisation | P2 |
| `harness/cmd/compare`, `harness/internal/textdiff` | delete (replaced by `harness/cmd/oracle`) | P2 |
| `harness/internal/edn` | keep (reads upstream EDN when recording) | – |
| `harness/golden/**` | re-record as `values.json`; delete stdout/stderr goldens | P2 |
| `harness/matrix.txt`, `harness/run.sh` | rewrite for the oracle variants | P2 |
| `skills/coderefinery/SKILL.md` | rewrite Quality Gates, Crapper, Dryer, React, Mutator, Test Runner, Test Relevance as Measure / Assay / Refine; add the gitignore block; principles unchanged | P2; decide/diff rules P3 |
| `skills/coderefinery/references/{python,typescript-javascript,go,java,rust,clojure}.md` | rewrite command lines and flags; keep install hints and granularity facts | P2 |
| `skills/coderefinery/references/testing.md`, `react.md` | rewrite for refine / assay | P2 |
| `skills/coderefinery/references/install.md`, `scripts/coderefinery` | keep; bump the pinned version with the release | P2 |
| `site/src/sections/{common,helps,setup,stream,tests}.ts`, `site/src/dive/states.ts`, `site/src/tests/{dive,sections}.ts`, `site/data/tests-elimination.ts`, `site/tests.html` | rewrite copy and commands (story §10) | P2 (with the site redesign) |
| `designs/motion-spec.md`, `designs/reference/tests-reference.md`, `designs/exports/*` | rewrite / re-export with the site redesign | P2 |
| `site/IMPLEMENTATION.md` | keep (no command names); update if the page set changes | P2 |
| `bench/README.md`, `bench/cmd/bench` | rewrite: value parity and the new commands | P2 |
| `bench/RESULTS.md`, `bench/results/tests-elimination.json` | reference (dated results) | – |
| `cmd/coderefinery/*_e2e_test.go` | rewrite per layer | P1 (measure), P2 (assay, refine) |
| `.github/workflows/ci.yml` | parity job → oracle job | P2; store bundles P4 |
| `fixtures/`, `testdata/`, `tools/treediff`, `tools/oracle`, `tools/dryoracle`, `tools/release`, `tests/*.sh` | keep | – |
| internal packages and code | delete / reuse lists in `docs/design-cli.md` §5 | P2 (after the cut) |
| uml-viewer support: the join notes in `internal/crap/cli.go` (crap help) and `internal/mutate/help.go`, the EDN writers they describe (`crap.RenderEDN`, mutate snapshot EDN), their assertions in `internal/crap/cli_test.go`, `score_test.go`, `internal/mutate/run_test.go`, the "EDN for uml-viewer" line in `skills/coderefinery/SKILL.md` | delete (no uml-viewer export) | P2 |
| uml-viewer mentions in `docs/spec-crapper.md`, `docs/spec-mutator.md` | keep (they describe upstream), under the reference header | P2 |
| `.metrics/` as our output folder: `.gitignore` lines `/fixtures/*/.metrics/`, README and skill mentions, e2e tests reading `.metrics/` | rewrite to `.coderefinery/` (harness keeps reading upstream's `.metrics/`) | P1 (fixtures, tests), P2 (docs) |
| `site/functions/dl/[[path]].ts` | keep; add the header note that `stores/` is never served and a 404 test for `/dl/stores/…` | P4 |
