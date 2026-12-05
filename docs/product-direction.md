# coderefinery: product direction

Status: agreed with the owner on 2026-11-08. The technical design is `docs/design-cli.md`. This
document says what changes and why, in plain language. Use it as the source for the website
redesign: positioning, story, terms, and what is going away. Phase 2 removed the old commands on
2026-11-08: §1 and §9 describe the product before that cut.

Updated 2026-11-10 after the owner's monorepo interview (`docs/design-monorepo.md` §13): every test run
is an explicit call naming a project, a suite and the test command; gates (thresholds and the ratchet)
replace the `diff` command; the store's path is configurable; history is written only on request. §4,
§5, §7, §8 and §13 say what that changes. It is built as of `261dea9` (2026-11-15; design-monorepo §14,
all phases done); §13 says what is built and what is not.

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

- **One run, many answers.** One `coderefinery measure` call per suite, then `assay` and `refine` as often as you like.
  Re-running `measure` on unchanged code reuses the stored runs.
- **You say what to run.** Each `measure` call names a suite and the test command:
  `coderefinery measure --project apps/web --suite dom -- npx vitest run --project dom`. coderefinery
  recognises the runner (Vitest, Jest, Mocha, node --test, pytest, go test, Maven, Gradle, Cargo,
  Kaocha) and adds its own reporter, coverage and per-test hooks; any other command works through two
  environment variables. Nothing is guessed, so a monorepo's projects and suites are exactly the ones you
  run. Coverage is collected across the whole repository, so an internal package gets credit for the
  tests of the apps that use it.
- **Gates.** `coderefinery measure --suite unit --base main --gate -- npx vitest run` compares the change with main: new problems fail,
  old debt does not, every improvement becomes the new floor, and coverage or mutation score may not drop
  below the thresholds a team sets (§5). It replaces the `diff` command.
- **Decisions on the record.** `coderefinery decide accept <finding> --why "..."` records who
  accepted a finding and why. The gate skips it. The file is plain text, reviewed in the pull request
  like code. Decisions can expire.
- **History, when you ask.** `measure --record` adds a line to a plain-text history: coverage, CRAP
  offenders, duplicates, mutation score, tests, suite time, per suite. `coderefinery history` shows the
  trend. Ordinary runs no longer write it.
- **CI that does less work.** In CI the base branch's store comes from a cache. A pull request runs, per
  suite, only the tests whose recorded footprint touches a changed line (in any project), and mutates
  only the functions it changed. When in doubt (a build file changed, a suite has no per-test data) it
  runs the whole suite: correctness first. Parallel jobs' stores are merged to judge the repository as a
  whole (§13).
- **The fixes are just on.** The overlay fixes, Go coverage mapping, kill attribution and React
  mutation operators are the default behaviour, not flags.

## 5. Gates: thresholds and the ratchet

**One concept, two questions (2026-11-10).** A gate answers two questions about a change, both against
its base branch:

- **Did the numbers drop?** Metric gates on coverage, mutation score, CRAP offenders and duplicates: no
  drop against main beyond a tolerance (`no-drop`), an absolute floor or ceiling (`min` / `max`), and
  `changed-lines`: how well the lines the change wrote are covered, or their mutants killed. Off until a
  team sets them.
- **Did the change add a problem?** The ratchet, finding by finding, below. On by default.

Both live in one `gates` section of `.coderefinery/config.json`, with overrides per project and per
suite. `coderefinery measure --suite NAME --base main --gate -- <command>` applies them to one suite and exits non-zero when one
fails; `coderefinery store merge … --gate` applies them to the whole repository when suites run in
parallel (§13). The `diff` command is gone.

**What the ratchet is.** A ratchet turns one way. The gate does not ask "is this codebase good enough?" (an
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
stricter rule sets `gates.findings.worsened` to `fail` (it was `ratchet.worsened`), and then any
worsening fails like a new offender.

**Newly judged: old code seen for the first time.** Main may never have judged part of the code for a
kind of finding. The common case is mutation testing: CI mutates only the functions a change edits,
so most functions on main were never mutated. When a pull request edits one of them, the whole
function is mutated for the first time, and main has no verdict on its surviving mutants. Each one is
judged by its line:

- on a line the pull request added or changed: **new**, it fails like any new offender;
- on a line the pull request did not touch: **newly judged**, listed in the pull request and never
  failing (whatever `gates.findings.worsened` says). The change did not write that code; it only brought
  it into view.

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

**What runs in CI on a change.** The base branch's store is reused from a cache, not re-measured. Each
suite is measured incrementally (`--affected`): only the tests whose recorded footprint touches a
changed line run (plus new and changed tests), and only the functions the change edits are mutated.
When the tool cannot be sure (a build file changed, a suite without per-test data) it runs the whole
suite. Then the change's numbers and findings are compared with the base's. With no cache at all, the
`no-drop` gates compare with the base branch's last recorded history line, and the ratchet fails only
on findings on lines the change wrote (§13.6).

**Why it makes adoption realistic.** A legacy codebase with hundreds of offenders cannot be fixed
before the gate goes on, and an absolute gate that is always red gets switched off. That is why the
metric gates default to off and `no-drop` is the usual first one: like the ratchet, it is green on day
one. The ratchet is green on day one, stops the bleeding with the first pull request, and turns every cleanup into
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
- The store is a **SQLite** database, by default `.coderefinery/coderefinery.db`. It is a cache: delete
  it and the next `measure` rebuilds it. SQLite gives fast questions over lots of data (which tests touch
  line 42? which mutants did this test kill?) without a server. It is compiled into the binary
  (pure Go, no C toolchain), the one exception to "standard library only". DuckDB was considered on
  2026-11-10 and rejected: its Go driver needs a C toolchain (cgo), and every release is cross-compiled
  from one machine without one.
- **The store can live anywhere** (2026-11-10): `--store PATH`, the `CODEREFINERY_STORE` variable or
  `store.path` in the config. Locally the default stays ignored by git. In CI the base branch's job saves
  the store to the CI cache and pull requests restore it: that store is the baseline. Only the base
  branch's CI runs write it.
- **History and decisions are text files** in `.coderefinery/history/` and `.coderefinery/decisions/`,
  one JSON line per event, written only when someone asks: `measure --record` and the `decide`
  commands (2026-11-10; before, every command appended to the history). The configuration is `.coderefinery/config.json` (optional). The folder is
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
| level | how deep `measure` goes: level 0: results and coverage; level 1: per-test (footprints); level 2: mutants (kill matrix) |
| project | a directory whose tests one `measure` call runs (`--project`, default `.`); its name is the dir |
| suite | a named set of tests one command runs (`--suite unit -- npx vitest run`); one suite per `measure` call |
| kind | what a suite's tests are: unit, integration or e2e (`--kind`); e2e coverage is shown apart and never lowers CRAP. Not "level", which is data depth |
| internal package | a project whose code other projects' tests run; coverage is collected across the repository, so it gets credit for them |
| footprint | the lines and branches one test executes, and the functions it calls directly |
| kill matrix | which tests fail on which mutants |
| mutant / survivor | a small deliberate bug / a mutant no test noticed |
| CRAP | change risk: complexity × lack of coverage; offends at 10 or more |
| duplicate | two functions (or JSX trees) with the same structure, scored 0 to 1 |
| zero-kill test | a test that notices no mutant |
| shadowed test | a test whose every kill is also made by the tests the suite keeps |
| finding | one thing assay or refine reports, with a stable key and a short id |
| decision | a human's recorded acceptance of a finding, with who, why and an optional expiry |
| gate | a rule a change must pass: a metric threshold (coverage, mutation score, CRAP, duplicates: no drop, a floor, changed lines) or the ratchet; `measure --gate`, `store merge --gate` |
| ratchet | the finding gate: fails only on regressions against the base and moves forward as things improve |
| floor | the base's findings: what a change may not go below; every merged improvement raises it |
| worsened | an existing finding that got worse in a change (reported; fails only if the project sets `fail`) |
| newly judged | a finding in code the base never judged (e.g. a function never mutated), on a line the change did not touch (warns; fails only if the project sets `fail`) |
| base | the commit a change is compared with (the merge base with main) |
| baseline | the base's measurements a gate compares with: the base branch's store from the CI cache, else its last recorded history line |
| store merge | joining the stores of parallel CI jobs, one per suite, to judge the repository as a whole |
| deferred | a survivor or uncovered line one suite's job leaves to `store merge`, because another suite covers that code |
| bundle | one snapshot of the store, gzipped (`export --bundle`); gunzipped, it is a store for `--store`, and `store merge` takes it as an input. One way to keep the base's store in CI (this repository's R2 job); a CI cache of the store file is another |
| test impact selection | running only the tests whose footprint touches the changed lines (`measure --affected`) |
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
5. **Gates**: on a pull request, only what changed is measured; new problems fail, old debt never
   blocks, every improvement becomes the floor, and the numbers may not drop (§5, with the example block).
6. **On the record**: accepted findings carry a name and a reason.
7. **Same numbers as Uncle Bob's tools**: checked against the originals.

Pages that name commands today and must change: the home page sections and dives, the in-progress
/tests page, and its data file (§11, site rows).

Two more cards join the story, both written up with their numbers: **gates** (beat 5, the "ratchet"
card until 2026-11-10) and
**decisions on the record** (beat 6) draw on §13 ("Story for the site"). Every number on the site comes
from §12: current numbers for what the tool does today, reference numbers (a dated record) for the
comparison with Uncle Bob's tools.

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

## 12. Numbers: current, and the reference record

Two sets of numbers, kept apart on purpose. §12.1 is what the tool does today, on the released
surface (`measure` / `assay` / `refine`). §12.2 is a dated record of the comparison with Uncle Bob's
original tools, made on the old command surface; it is not re-measured and must be labelled as such
wherever the site shows it. Every figure names its source file and date. The benchmark method,
environment and caveats are in `docs/benchmarks.md`.

### 12.1 Current numbers: test elimination on the released surface

Source: `bench/results/tests-elimination.json` (run label "2026-11-09 (final)", generated
2026-11-09 12:11 UTC) and the last History entry of `docs/benchmarks.md`, "2026-11-09 (final): Test
elimination on the released surface". The binary was built from main at `b93f2ed`
(`v0.1.1-0.20261109094706-b93f2ed39a23+dirty`; the `+dirty` is the checkout's uncommitted `site/` and
`designs/` files, not Go code, and no code changed during the run). The results were recorded in
commit `902f23d`. Machine: shared Apple M4, 10 cores, 32 GiB, macOS 26.6.1; the 1-minute load during
the run was 3 to 26 (per-repo loads below). Six repos in five languages: flask (Python), commons-cli
(Java), fzf (Go), bytes and ripgrep (Rust), ts-pattern (TypeScript). The percentages count tests
"in scope": the tests that can kill a sampled mutant (`bench/README.md`, "Test elimination").

**Offenders per repo, three runs.** An offender is a test with zero kills or one shadowed by others
(the rows `coderefinery refine` flags). Sources: the "Three-way comparison" table of the final entry;
the final column is `offenders_pct` in the JSON.

| repo | tests in scope (final) | 2026-11-07 | 2026-11-09 | final (2026-11-09) | what moved |
|---|---:|---:|---:|---:|---|
| flask | 494 | 85.0% | 84.8% | **84.8%** | stable; kill matrix the same in all three runs |
| commons-cli | 227 | 90.7% | 90.7% | **90.7%** | identical kills in all three runs |
| fzf | 48 | 76.5% | 29.2% | **29.2%** | the test rows changed, not the tests: Go fuzz seeds are folded onto their target, so in scope went 153 → 48 (see caveats) |
| bytes | 1007 | 97.6% | 97.6% | **97.6%** | identical kills; sparse mutation sample (see caveats) |
| ts-pattern | 259 | no kill data | 92.9% | **87.3%** | 208 type-only tests now leave the math; zero-kill 177 → 19 |
| ripgrep | 272 | not measured | no in-scope figure | **89.0%** | first full figures: the whole 1208-test workspace, 272 in scope |

Across the six repos: 2307 tests in scope, 33.1% zero-kill, 57.5% shadowed, **90.6% offenders**;
per-repo median offenders 88.2% (88.15 in the JSON `summary.medians`). Pooled figures are dominated
by bytes (1007 of the 2307); quote the per-repo figures first (`headline_note` in the JSON says the
same).

**Mutation wall times** (`measure --per-test --mutants=all <sample>` from an empty store, 3 workers;
the sample is the same on every run, so the walls are comparable only up to load). Source: the
"Results" and "Three-way comparison" tables of the final entry; JSON key `mutate_minutes` per repo.

| repo | mutants run (killed / survived) | 2026-11-07 | 2026-11-09 | final (load) |
|---|---|---:|---:|---:|
| flask | 303 (231 / 72) | 43.9 min | 7.4 min | **6.2 min** (3.6) |
| commons-cli | 193 (174 / 19) | 67.3 min | 9.9 min | **7.9 min** (4.2) |
| fzf | 1096 (835 / 261) | 10.6 min | 55.8 min | **28.1 min** (7.7) |
| bytes | 107 (89 / 18) | 85.4 min | 13.6 min | **9.2 min** (9.1) |
| ts-pattern | 202 (165 / 37) | no kill data | 16.4 min | **8.6 min** (9.3) |
| ripgrep | 117 (99 / 18) | not measured | 18.0 min (97 mutants) | **9.2 min** (8.8), serialized; 6.6 min parallel |

Six repos, 2018 mutants, 69.2 minutes in total (`summary.mutate_minutes`). The five repos shared with
2026-11-09 took 60.0 minutes against 103.1; the four shared with 2026-11-07 took 51.4 against 207.2.
The fzf walls are load, not tool work: each mutant builds a Go test binary, 11-09's 55.8 minutes ran
next to orphaned test processes, and 11-07's 10.6 minutes ran at a load of 4 to 26 on a smaller
sample (fzf entry, "Why, per repo").

**Impact-mode cost.** After a full mutation run, a scripted behaviour-preserving one-function change
(a local variable renamed, `bench/scripts/tests-elimination/impact_change.py`) is committed, then
`measure --per-test --mutants --base HEAD~1 <sample>` re-measures only what the change touches.
Source: "Impact demo" of the final entry; JSON `repos[].impact`.

| repo | changed function | tests run of total (rest carried) | mutants run (carried) | impact run | full mutants run | share |
|---|---|---|---:|---:|---:|---:|
| flask | `helpers.get_flashed_messages` | 3 of 494 | 3 (300) | 2.7 s | 370.3 s | 0.7% |
| fzf | `(*History).append` | 1 of 286 | 6 (1090) | 12.3 s | 1683.4 s | 0.7% |
| ts-pattern | `isMatching` | 207 of 467 | 3 (199) | 14.8 s | 513.7 s | 2.9% |
| commons-cli | `CommandLine.getOptionValues(Option)` | 401 of 1002 | 4 (189) | 20.7 s | 473.8 s | 4.4% |
| bytes | `Bytes::slice` | 12 of 1057 | 2 (105) | 25.2 s | 553.4 s | 4.6% |
| ripgrep | `Glob::literal` | 722 of 1208 | 115 (2) | 554.3 s | 552.9 s | 100.2% |

On five repos the one-function change costs **0.7 to 4.6% of the full mutation run**. ripgrep is not
in that range: it hits a known bug (impact mode treats an edit below a file's first `#[cfg(test)]` as a
test change, so it re-runs the whole file; benchmarks.md, "Bugs found", bug 1, not fixed). Say so
wherever the range is shown; never fold ripgrep into it silently. Every head snapshot kept its base's
mutant counts, as it should for a rename.

**Hand-checked false positives.** Each finding in a sample was re-read in the test code. Source:
"False positives, re-checked" of the final entry; JSON `summary.false_positives`.

- Over the 34 examples carried from 2026-11-09: **6 false positives (17.6%)**; 2026-11-09 had 12 of 34
  (35%), 2026-11-07 had 8 of 22 (36%). Of the 34: 11 real, 10 plausible, 6 fixed (the finding is no
  longer made), 1 not judged.
- Over all 41 examples, including 7 new ones picked where findings changed (so not a random sample):
  11 false positives (26.8%).
- The classes that remain: a test whose path has no sampled mutation site, a teardown every test
  runs, assertion fingerprints that erase literals, type tests through a compiler API, private helpers
  reachable only through a public entry, deliberate duplicates, and kills by tests that fail at random.
  "Shadowed" still means "no sampled mutant needs it", not "the test checks nothing".

**Caveats to print next to the numbers.**

- **ripgrep ran single-threaded.** Its `ignore` crate tests race on a shared temp directory when
  nextest runs them in parallel, and the failures were credited as kills (17 of 117 mutants in the
  parallel run). The published ripgrep figures are from the serialized run (`NEXTEST_TEST_THREADS=1`),
  where all 1208 tests pass. The bug that credits a random-failing test with a kill is open (bugs
  list, bug 2).
- **fzf's scope changed between runs, so its drop from 76.5% to 29.2% is not an improvement in fzf's
  tests.** Fuzz seeds are now folded onto their Fuzz target (284 cases became 175 rows, 153 in scope
  became 48) and 4 more mutants ran (1092 to 1096, kills 824 to 835). Read the offender trend per repo
  only where the scope held (flask, commons-cli, bytes).
- bytes: 733 of its 1007 in-scope tests are zero-kill because the sample is 29 `buf_impl.rs` mutants
  against 876 macro-generated `Buf` tests. A sparse sample inflates the figure.
- The final run is one run, load 3 to 26, one lane (`RUNS=1`). Wall times compare across runs only
  where load was alike.
- Footprint overhead (`measure --per-test` over plain `measure`) is reported per repo, +14.3% to
  +68.8% by wall time, median +36.1% (`summary.medians.repo_footprint_overhead_pct`). ripgrep's is the
  parallel run's and `measure` exits 2 there (the same race).

### 12.2 Reference numbers: measured against Uncle Bob's ub-mode tools

**Label for the site: "measured against upstream ub-mode, 2026-11-03, `ubgate 12becbc`".** These
numbers compare the stdlib-only Go port (then called `ubgate`; renamed to `coderefinery` on
2026-11-03) with the original Python tools: crapper `6fd92c4`, dryer `66ff6d2`, mutator `a5a0cb8`
(Python 3.12.3, py-tree-sitter 0.26.0). They were taken on the old commands (`crap`, `dry`, `mutate`
and the byte-for-byte parity check) that Phase 2 removed. They are a record, not a promise about the
current surface: do not present them as the speed of `measure` / `assay` / `refine`, and do not
re-round them. Sources: `docs/benchmarks.md` §3 to §5 and History, and `bench/RESULTS.md`
(identical figures, "Run of 2026-11-03"). Environment: Apple M4, 10 cores, 32 GiB, macOS 26.6.1,
Go 1.26.1, load at start 11.77. Raw data `.local/bench/results/20261103/` (gitignored, so not
reproducible from the repository alone). 12 repos (django, flask, TypeScript, excalidraw, webpack,
axios, hugo, fzf, guava, gson, tokio, ripgrep), 1 warm-up and 3 timed runs each (startup: 2 and 10).

**Speed, CPU and memory, baseline of 2026-11-03** (`docs/benchmarks.md` §4.1; totals are sums of
per-case medians over the 12 repos; the middle column is the geometric mean of per-repo speedups):

| workload | upstream wall | port wall | speedup (total) | geomean (range) | upstream CPU → port CPU | max RSS upstream → port |
|---|---:|---:|---:|---:|---|---|
| startup (`--help`) | 46 to 83 ms | 3 to 5 ms | 10 to 30× | 10.1 to 29.7× | 36 to 56 ms → 2 to 4 ms | 17 to 23 MiB → 5 MiB |
| crap `--no-coverage` | 13.6 s | 3.9 s | 3.5× | 3.78× (2.05 to 8.13×) | 12.9 s → 4.7 s | 23 to 168 MiB → 12 to 125 MiB (guava 0.93×) |
| dry (default flags) | 313.5 s | 162.8 s | 1.9× | 2.89× (1.29 to 10.2×) | 296 s → 157 s | up to 1.3× **more** on five large repos (hugo 128 → 155 MiB) |
| mutate `--scan` | 136.2 s | 30.5 s | 4.5× | 5.03× (1.42 to 13.1×) | 131 s → 32 s | 29 to 172 MiB → 14 to 161 MiB |
| mutate full, fixtures | 17.3 s | 17.6 s | 0.98× | 0.95× (0.91 to 0.99×) | 29.8 s → 29.5 s | the peak is the test process |

Full mutation is a tie because each mutant runs the fixture's own `pytest` or `go test`. The port's
CPU time is often just above its wall time (garbage collection on other cores), so the CPU ratio is
slightly lower than the speedup and is the fairer measure of work.

**After the dry optimisation** (History, "2026-11-03: dry optimisation (`ubgate 26c7d9c` + working
tree)", `dry` only, same 12 repos, upstream calibrated on django and fzf: 61.78 s and 1.32 s against
64.30 s and 1.44 s in the baseline):

| repo | upstream dry | port dry, default workers | speedup vs upstream | RSS port (before → after) |
|---|---:|---:|---:|---|
| django | 61.78 s | 513 ms | **120×** | 124 → 31 MiB (upstream 99 MiB, baseline) |
| fzf | 1.32 s | 80 ms | **16.5×** | 59 → 36 MiB |

Sum of dry medians over the 12 repos: 143.1 s → 3.45 s (the port before and after the change, not
vs upstream). The 120× and 16.5× are the entry's own figures against the calibration runs of the same
day; they are the source of the site's "120× dry on django".

**Parity with upstream** (§5): **36 of 39 timed cases** gave byte-identical stdout and `.metrics/*`
files (65 of 70 compared artifacts, after masking root paths and `:tested-at`). Every Python, Go, Rust
and JavaScript repo matched on every workload, and so did both fixture mutation runs (stdout plus all 7
snapshot files). The three mismatches are parser differences, all recorded in `docs/PARSER-BUGS.md`,
"Found by benchmarks": crap and `mutate --scan` on TypeScript (two files dropped: a real bug on
`x as a.b.C[]`, and `<in out T>` variance annotations where tree-sitter itself reports an error node;
99.3% of lines matched) and dry on guava (99.99%, one extra pair). That is a byte comparison; the
current claim ("same values") is checked by the value oracle (§6).

Later History entries (2026-11-07, 2026-11-09, final) have no upstream comparison: they measure test
elimination only. No upstream numbers exist for `measure`, `assay` or `refine`.

**What the site's strip says today, and what backs it** (`site/data/intro.json`, `numbers`):

| shown | source | status |
|---|---|---|
| `3.8×` "CRAP, 12 repos" | geomean 3.78×, `docs/benchmarks.md` §4.1, 2026-11-03 | sourced; label it "vs upstream, 2026-11-03" |
| `120×` "dry on django" | dry optimisation entry, 2026-11-03 | sourced; label it the same way |
| `5.0×` "measure --mutants --plan" | geomean 5.03× is `mutate --scan` (§4.5). `measure --plan` is "not equivalent yet" to `mutator --scan` (`bench/README.md`) | **label is wrong**: say "`mutate --scan`, vs upstream, 2026-11-03" or drop |
| `36/36` "cases, same numbers" | `harness/run.sh` fixture check (`docs/benchmarks.md` History, dry optimisation, `docs/self-audit.md`) | not the 39 benchmark cases (36 of 39); say "36 fixture cases", or use "36 of 39 byte-identical on 12 repos, 2026-11-03" |

### 12.3 Homepage story numbers that could not be reproduced

The home dive (K1 to K4) shows a billing example. K1's output was captured from the real binary; three
numbers were not. `site/src/dive/states.ts` (comment above `CRAP_HEAD`) and `site/IMPLEMENTATION.md`
(Round 20, "Transposed") say the spec's number was kept inside the real line format because the scratch
example gave another one (the scratch directory `.local/scratch/r20/billing` no longer exists).

| card | shown | where it lives | what the scratch run gave |
|---|---|---|---|
| K2 | duplicate score `0.91`, "`20 of 22` shared" | `site/data/intro.json` (`dry.score`), `site/src/dive/states.ts`, `site/src/math/content.ts` (192, 194), `site/src/sections/stream.ts` (86), `site/src/agents/sections.ts` (99), `designs/motion-spec.md` (360, 393, 543, 831, 854, 1171) | closest variant 0.89; an exact rename 1.00 |
| K3 | "12 mutants", `10 killed, 2 survived`, then `12 killed, 0 survived (2 run, 10 carried)` | `site/data/intro.json` (`mutate`), `site/src/dive/states.ts`, `site/src/sections/stream.ts` (74, 81), `designs/motion-spec.md` (397, 1171) | 7 sites, 2 re-run |
| K4 | `Kills: 7 tests, 12 killed mutants (12 attributed) · 2 kill nothing, 0 shadowed`; copies at score `0.93`; after: `5 tests, 12 killed` | `site/data/intro.json` (`tests`), `site/src/dive/states.ts`, `site/src/math/content.ts` | `isinstance()` kills one mutant; short copies stay under `dry.min-lines` |

**Replacements.** Each is a number anyone can reproduce on a fixture in this repository. I ran them on
2026-11-09 with `bin/coderefinery` (`v0.1.1-0.20261109121223-902f23d77120+dirty`, main at `902f23d`),
`source harness/env.sh` first, on a clean checkout of the fixture.

| card | replacement | exact command and fixture | result |
|---|---|---|---|
| K2 | duplicate pair at **1.00** (an exact copy under another name; the story is "same body, new names") | `coderefinery assay --only dry` in `fixtures/python` | `Duplicates: 1 pairs at score ≥ 0.80`; `f3cdba0d  1.00  src/shop/reports.py:4-12  src/shop/reports.py:15-23`. A non-1.00 alternative: `fixtures/typescript`, `da8bfff1  0.82  src/stats.ts:1-11  src/stats.ts:13-23` |
| K3 | **7 mutants: 6 killed, 1 survived**, 0 uncovered | `coderefinery measure --per-test --mutants` then `coderefinery refine --only gaps` in `fixtures/python-footprints` | `mutants: 6 killed, 1 survived, 0 uncovered (7 run, 0 carried)`; the survivor `6b38cb2a  src/shop/quote.py:12  shop.quote.QuoteService/quote  survived: + -> -`, plus one untested arm (`6b6666ee`, quote.py:9). The "after" state (all killed, with re-run and carried counts) was **not** measured: it needs a test written, so it stays unsourced |
| K4 | **8 tests, 6 killed mutants (6 attributed): 1 kills nothing, 4 shadowed** | `coderefinery refine --only kills,dups` in `fixtures/python-footprints` (same store as K3) | `test_negative_totals_are_rejected` (`31aeafc6`) kills nothing; `test_vip_quote_total`, `test_three_items_are_counted`, `test_two_items_are_counted`, `test_big_orders_ship_free` are shadowed. `Duplicated tests: 0 pairs at score ≥ 0.80`, so the `0.93` copies have **no** reproducible replacement: drop the duplicate line from K4 |

The `/tests` page already uses `fixtures/python-footprints` captured verbatim (Round 20), so K3 and K4
can cite the same run and the same ids, and the home page and the `/tests` page will agree. If the
billing story is kept for its readability, the card must say it is an illustrative session, not a
captured one, and cite a named fixture run (this one) for the numbers; it must not print a score,
a mutant count or a kill count that no run produced. K1's `50.5` (CRAP of a nine-path function, a fifth
covered: `81 × 0.512 + 9`) is the formula's own result and is reproducible.

## 13. How we aim to use the CLI in CI

Status: **built as of `261dea9`** (2026-11-15), decided 2026-11-10. Every flag and command used here
(`--project`, `--suite`, `--kind`, `--affected`, `--gate`, `--store`, `--record`, `store merge`) exists;
`docs/design-monorepo.md` §13.5–§13.11 records what the code decided. **Built**: per-suite calls, `--affected`
across projects, the gates and their exit codes, deferral, `store merge` (also of bundles), the history
fallback, `own-project-first`. **Planned, not built**: nothing in this section's CI shape; the gaps of the
build are listed in design-monorepo's status table (no assay `Project` column, no refine `Suite` /
`Project` kill columns, approximate merged JaCoCo method counters, no JS test-name narrowing). This
repository's own `ratchet` job (`.github/workflows/ci.yml`) runs this shape with one suite: main publishes
its store as a bundle to R2, and each pull request restores it and runs `measure --base origin/<base>
--affected --gate` (design-cli §4.4). The contract stays small: coderefinery talks to no server; CI keeps
one file, the store, in its cache; the exit code is the gate.

### 13.1 The shape

Every test run is one explicit call: a project (a dir), a suite (a name) and the test command. The same
call runs locally and in CI.

| trigger | job | what runs | what it decides or keeps |
|---|---|---|---|
| pull request | one per (project, suite) | `measure --project P --suite S --base main --affected --gate -- <command>`, against the store restored from main's cache | its exit code; the gates block in the job summary |
| pull request | one after them | `store merge <each job's store> --into head.db --base main --gate` | the verdicts one suite cannot give alone (§13.5) |
| push to main | one per (project, suite) | the full suite, or `--affected --base <previous main>` (the team chooses, §13.4) | its store |
| push to main | one after them | `store merge … --into baseline.db`; then save `baseline.db` to the cache | the next pull requests' baseline (history is recorded locally, not here) |

A repository with one project and one suite needs one job: one call, no merge. A team that prefers one
job for everything runs the calls one after another into one store and then `store merge --into
<that store> --base main --gate` with no inputs, which judges what the calls deferred.

### 13.2 Pull requests: one job per suite

Each job runs only the tests that matter for the change (`--affected`):

- tests whose recorded footprint on main touches a changed line, in any project: a change to
  `packages/core` selects the `apps/web` tests that run that code, because coverage and footprints are
  collected repo-wide;
- new and changed tests, and tests main has no footprint for;
- with `--mutants`, only the functions the change edits that this suite runs.

The suite runs whole when it cannot be sure: main has no footprints for it (the first run, an
unrecognised command such as `npm test` or `make test`, a runner without a per-test collector), a build
file or lockfile changed (`impact.full-run-on`), or the command changed. The job then shows how coverage
and the other numbers move against main, and fails when a gate says so (§13.3).

**Cost.** The selection is the impact mode of 2026-11-09, per suite (`--affected`). §12.1's numbers were
measured with that `measure --base` on single-project repositories, before the calls existed: after a full mutation run, a one-function change
re-measures in 0.7 to 4.6% of the full run on five repos (flask 2.7 s against 370.3 s, fzf 12.3 s against
1683.4 s); ripgrep's was 100.2% because of a known impact-mode bug (not fixed). A full mutation run of this
repository is 14,340 sites at about 35 s each, about 35 hours on four workers, so a pull request could
never pay for it.

Pull-request jobs set `--set mutants.confirm-survivors=false`: a narrowed run's survivor is kept without
re-running the whole suite. The trade: a kill only a test outside the footprint would make is missed. A
scheduled run on main with confirmation on catches exactly that (§13.4).

### 13.3 What fails, what warns

One `gates` section in `.coderefinery/config.json` holds both kinds of gate, with overrides per project
and per suite, and `--gate KEY=VALUE` on the command line:

```json
{
  "gates": {
    "coverage": { "no-drop": true, "tolerance": 0.5, "changed-lines": 80 },
    "mutation": { "no-drop": true, "tolerance": 1.0, "changed-lines": 70 },
    "crap":     { "no-drop": true },
    "findings": { "new": "fail", "worsened": "warn", "newly-judged": "warn" },
    "projects": { "packages/core": { "mutation": { "min": 80 } } }
  }
}
```

| gate | result |
|---|---|
| a metric below its floor: coverage or mutation score dropped more than `tolerance` against main (`no-drop`), under `min`, or CRAP / duplicate counts over `max` or up against main | **fail** (exit 3) |
| `changed-lines`: the lines the change adds or edits are covered (or their mutants killed) below the set percentage | **fail** (exit 3) |
| a **new** finding: over a threshold here, absent or under on main | **fail** (exit 3) |
| **worsened**: over on both, worse here | **warn** by default; **fail** with `findings.worsened: fail` |
| **newly judged**: a survivor in a function main never mutation-tested, on a line the change did not touch (on a line it changed: new) | **warn**, whatever the setting |
| **deferred**: a survivor, or an uncovered changed line, in a function main shows another suite covering | listed by the suite's job, judged by `store merge` (§13.5) |
| fixed, improved, unchanged | pass; a fix becomes main's floor once it merges |
| accepted | pass; listed with who and why (§13.7) |
| not judged: a layer named in `gates.require` is missing | **fail** (exit 4) |

Exit codes stay: 0 pass, 1 usage or config error, 2 cannot measure (a test or the build failed; it wins),
3 a gate failed, 4 not judged. Not gated, only reported: footprint findings, untested arms, uncovered
mutants, levels. The default config fails only on new findings, as the ratchet does today; metric gates
are off until a team sets them.

### 13.4 Main: building the baseline

The main job measures every suite and saves the store, which becomes the baseline. The team chooses:

- **the full suite** (no `--affected`): every test runs; the baseline is as fresh as it can be; slow on a
  big repository;
- **only the changes since the last merge** (`--affected --base <previous main commit>`): cheap, and as
  correct as the pull requests (the same selection); a suite with no stored footprints runs whole.

With `--mutants`, only changed functions are mutated. On the very first run there is no previous store:
leave `--mutants` out, or every site runs. History is not recorded in CI (§13.7). Only main saves the
store to the cache; pull requests restore it and never save. A scheduled run on main (this repository:
weekly) re-measures with `mutants.confirm-survivors` on, re-judging the week's changed functions. It is not
a full mutation run of everything: 14,340 sites do not fit GitHub's 6-hour job limit.

### 13.5 Several suites in parallel: `store merge`

One suite's job cannot see what another suite does. A mutant in `packages/core` that core's unit suite
leaves alive may be killed by an `apps/web` test; `apps/web`'s job alone cannot tell whether core's
coverage dropped overall. So each job uploads its store, and a last job runs `coderefinery store merge
<stores> --into head.db --base main --gate`: it unions the jobs' runs and judges the repository as a
whole: repo totals, each project's numbers over all its suites, mutants killed by any suite, and every
item a suite's job deferred. On main, the same merge (without `--gate`) builds one baseline from the
parallel jobs.

`mutants.attribution: "own-project-first"` (opt-in) saves work on big monorepos: a suite skips mutants of
another project's unchanged functions that project's own suites already kill on main.

### 13.6 When the cache is missing

The cache can be evicted, and the first run has none (GitHub lets a pull request, a fork's included,
restore caches saved on the base branch). Then:

- the suite runs whole (nothing to select with);
- `no-drop` gates compare with the latest history line main recorded for that suite (§13.7);
- `min`, `max` and `changed-lines` gates work as usual (they need only git);
- the finding ratchet has no findings from main, so every finding counts as judged for the first time
  and fails only on a line the change added or edited;
- the output says `baseline: history (store cache missing)`.

### 13.7 Decisions, history, and what to commit

**Decisions on the record.** When a finding is the right call, someone runs `coderefinery decide accept
<id|key|pattern> --why "..." [--who NAME] [--expires YYYY-MM-DD]`. The line is appended to
`.coderefinery/decisions/decisions.jsonl`; this is a real line, from `fixtures/go` on 2026-11-09:

```
{"schema":1,"key":"crap:calc.go#example.com/ubfix/SumWeights","verdict":"accept","who":"matheus","why":"parser is complex by nature","at":"2026-11-09T13:05:30Z","expires":"2027-03-01","commit":""}
```

- The finding stays in every report, marked `accepted (matheus: parser is complex by nature)`, and
  never fails a gate.
- The file is committed, so the acceptance is a diff in the pull request: it is reviewed like code.
- `--expires` is the last day it holds (UTC); after that the finding gates again. `revoke` ends an
  acceptance (with a reason). `decide list --stale` shows decisions that match no current finding, and
  `decide prune` revokes them.
- `--who` defaults to `git config user.email`. An agent must not accept on its own: the skill says
  accept only with the user's say-so. CI never writes decisions.

**History, only on purpose.** `.coderefinery/history/<YYYY-MM>.jsonl` gets a line only from `measure …
--record` and from the decision commands, both run locally by a person. A line names the commit, branch,
project, suite and its numbers (coverage, mutation score, CRAP offenders, duplicates, tests, seconds),
plus the repository totals. `coderefinery history` prints the trend (`--suite apps/web/dom` for one
suite). Before R2 every `measure`, `assay`, `refine` and `diff` appended a line; that stopped, so a local
session no longer adds noise to a committed file. CI never writes history and never pushes: the user runs `--record` locally (typically on main after a
full run) and commits the line with their own change (design-monorepo §13.3, G6). The no-cache fallback
(§13.6) uses whatever history is committed; with none, the no-drop gates say "not judged". This
repository commits no history yet.

**What to commit and what to ignore.** The store is a cache; decisions and history are the record:

```
/.coderefinery/*
!/.coderefinery/config.json
!/.coderefinery/history/
!/.coderefinery/decisions/
```

plus, in `.gitattributes`, so two branches that both appended lines merge cleanly:

```
/.coderefinery/history/*.jsonl merge=union
/.coderefinery/decisions/*.jsonl merge=union
```

In CI the store usually lives outside the checkout (`--store "$RUNNER_TEMP/store.db"`, or
`CODEREFINERY_STORE`). The store holds the project's measurements: keep its cache private.

### 13.8 A minimal workflow

A monorepo with two projects and three suites: `packages/core` (unit), `apps/web` (unit and dom, two
Vitest projects). Every coderefinery command in it exists and was run on a git copy of
`fixtures/monorepo-js` (2026-11-15: the calls, `--base main --affected --gate` per suite, `store merge
... --gate` and `store merge` without `--gate`); the workflow file itself has not run on GitHub. GitHub's
cache holds the store; any place that keeps a file by key works. The same file is in the README ("CI")
and the skill's `references/gates.md`.

```yaml
name: gates
on:
  push: { branches: [main] }
  pull_request:

jobs:
  suite:
    runs-on: ubuntu-latest
    strategy:
      fail-fast: false
      matrix:
        include:
          - { project: packages/core, suite: unit, command: "npx vitest run" }
          - { project: apps/web,      suite: unit, command: "npx vitest run --project unit" }
          - { project: apps/web,      suite: dom,  command: "npx vitest run --project dom" }
    steps:
      - uses: actions/checkout@v4
        with: { fetch-depth: 0 }                  # merge bases need history
      - uses: actions/setup-node@v4
        with: { node-version: 22 }
      - run: npm ci
      - run: curl -fsSL https://coderefinery.dev/install.sh | sh && echo "$HOME/.local/bin" >> "$GITHUB_PATH"
      - uses: actions/cache/restore@v4            # the base branch's store
        with:
          path: ${{ runner.temp }}/store.db
          key: crstore-${{ github.sha }}
          restore-keys: crstore-
      - name: Measure ${{ matrix.project }} ${{ matrix.suite }}
        run: |
          flags=(--per-test --set mutants.confirm-survivors=false)
          if [ -f "$RUNNER_TEMP/store.db" ]; then flags+=(--mutants); fi   # no store: every site would run
          if [ "${{ github.event_name }}" = pull_request ]; then
            flags+=(--base "origin/${{ github.base_ref }}" --affected --gate)
          fi
          coderefinery measure --store "$RUNNER_TEMP/store.db" \
            --project "${{ matrix.project }}" --suite "${{ matrix.suite }}" "${flags[@]}" \
            -- ${{ matrix.command }}
      - uses: actions/upload-artifact@v4
        if: always()
        with: { name: "store-${{ strategy.job-index }}", path: "${{ runner.temp }}/store.db" }

  gates:
    needs: suite
    if: always()
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with: { fetch-depth: 0 }
      - run: curl -fsSL https://coderefinery.dev/install.sh | sh && echo "$HOME/.local/bin" >> "$GITHUB_PATH"
      - uses: actions/download-artifact@v4
        with: { pattern: "store-*", path: "${{ runner.temp }}/stores" }
      - name: Judge the union
        if: github.event_name == 'pull_request'
        run: |
          coderefinery store merge "$RUNNER_TEMP"/stores/*/store.db --into "$RUNNER_TEMP/head.db" \
            --base "origin/${{ github.base_ref }}" --gate
      - name: Build the baseline
        if: github.event_name == 'push' && needs.suite.result == 'success'
        run: coderefinery store merge "$RUNNER_TEMP"/stores/*/store.db --into "$RUNNER_TEMP/store.db"
      - if: github.event_name == 'push' && needs.suite.result == 'success'
        uses: actions/cache/save@v4
        with: { path: "${{ runner.temp }}/store.db", key: "crstore-${{ github.sha }}" }
```

What it leaves out: `--kind` (all three suites are unit tests, so inference is fine), a scheduled run
with survivors confirmed, a concurrency group per pull request, and the job summary (the gates block is on
stdout; `tee` it into `$GITHUB_STEP_SUMMARY` and keep the exit code). On main the calls run the full suite
(no `--base`); `--mutants` mutates only the functions changed since the store's last mutants run. History
is not recorded here: `measure … --record` is run locally and the line committed by its author
(design-monorepo §13.3, G6).

### 13.9 Story for the site

Two cards. The numbers are real and sourced; where something is only an illustration it says so. The
gates are built (design-monorepo §13.10–§13.11): a gates block on the site may be captured output, cited
with its run (the blocks below were captured on a git copy of `fixtures/monorepo-js` on 2026-11-15, the
README's Gates section), or an illustration labelled "example".

**Card "gates"** (story beat 5)

- Headline: **A pull request is judged against main, not against perfection.**
- Beat 1, each suite pays for what it touches. `measure --affected` runs only the tests whose footprint
  touches the change, in any project, and mutates only the functions it edited. Show: flask, one function
  changed, 2.7 s against 370.3 s for the full mutation run (0.7%); five repos, 0.7 to 4.6% (§12.1,
  `bench/results/tests-elimination.json`, 2026-11-09, measured with today's impact mode on single-project
  repos). If space allows, the honest exception in small type: ripgrep, 100.2%, a known bug.
- Beat 2, one gate, two questions: did the numbers drop, and did the change add a problem? Show a captured
  gates block, e.g. apps/web's call on the monorepo-js copy: `coverage 75.0 % → 75.0 %  no-drop (tolerance
  0.5)  pass` above `findings  1 new · 1 unchanged  FAIL (new)`; or the design's `coverage 81.2 % → 79.9 %`
  block labelled "example". The §5 block ("290 functions at CRAP ≥ 10 → 288") is an illustration; label it
  "example".
- Beat 3, every fix moves the floor. Fixed findings pass and become main's floor. Worsened warns, and a
  survivor in code main never mutated only warns ("newly judged"), unless it is on a line the change
  wrote. Show the outcomes table (§5) and the exit codes 0 / 3 / 4.
- Beat 4, a monorepo is judged as a whole. A change in `packages/core` that core's tests miss and web's
  tests cover is not a failure: core's call defers it (`deferred  uncovered line
  packages/core/src/index.js:16  (covered by apps/web dom in the baseline)  judged by store merge`) and
  `store merge --gate` judges it `covered by apps/web dom, apps/web unit`. Captured on the monorepo-js copy;
  cite it so.
- Footer facts to show: on this repository a full mutation run is 14,340 sites at about 35 s each, so a
  pull request could never run it; the scheduled run on main re-judges what changed that week. Do not
  show a store size until one is measured (the 3 MB figure is today's single-snapshot bundle).

**Card "decisions on the record"** (story beat 6)

- Headline: **Some findings are the right call. Say so, with your name.**
- Beat 1, the command: `coderefinery decide accept a7285647 --why "parser is complex by nature"
  --expires 2027-03-01`. Show the real line it writes (§13.7, from `fixtures/go`, 2026-11-09): who,
  why, when, until when.
- Beat 2, it is reviewed like code. The decision is a line in a committed file, so it appears in the
  pull request diff; the report still lists the finding as `accepted (matheus: parser is complex by
  nature)` and the gates skip it. Decisions and the history lines `--record` writes are the only things
  coderefinery adds to the repository, and only when someone asks.
- Beat 3, it expires. After the last day the finding gates again, and `decide list --stale` shows
  decisions whose finding is gone. Why the card exists, with a real number: of 34 findings re-read in
  the test code, 6 were false positives (17.6%; down from 12 of 34, 35%, two days earlier) and 11 were
  real (§12.1, `bench/results/tests-elimination.json`, 2026-11-09). A tool that is sometimes wrong
  needs a way to be overruled on the record.
- No real decision log from a real project exists yet; this repository has none committed. The card
  must not show a count of accepted decisions.
