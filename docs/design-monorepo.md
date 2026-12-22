# design-monorepo: projects and suites, one explicit call per suite

Status: **built as of `261dea9`** (2026-11-15). Every phase of §14 is merged: the call model, runner
wrapping, repo-wide coverage, kinds, gates, `--affected`, `store merge` and the removal of `diff`. The
design was rewritten on 2026-11-10 after the owner's interview (§13): the version of 2026-11-09 designed
automatic discovery of projects and suites, which the owner dropped. Every test run is an explicit call:
the user (or the agent, taught by the skill) names the project, the suite and the test command, and
measure wraps that command. Where this design and the code differ, the code is the truth; §13.5–§13.12
record what the code decided, and the table below lists what is built and what is not. This document
extends `docs/design-cli.md` (store, measure, impact, gates) and `docs/design-tests.md` /
`docs/design-footprints.md` (runners, collectors).

| built (as of `261dea9`) | not built |
|---|---|
| `measure [--project DIR] --suite NAME [--kind K] [--base REF] [--affected] [--gate [K=V]] [--record] -- <command>`; a call without `--suite` or a command exits 1 (§4) | assay's `Project` column and `--project` filter; refine's `Suite` / `Project` kill columns and `--project` / `--suite` filters (§11.5): the suite shows only in `@suite` ids and in the sections that name suites |
| runner recognition and wrapping for vitest, jest, mocha, node --test, pytest, go test, mvn, gradle, cargo test / nextest, kaocha; the env contract for anything else (§5) | exact JaCoCo method counters across suites: the suite with the most covered instructions is used and the row is marked `~` (§8.2, G11) |
| repo-wide coverage and cross-project footprints, mutation sites, worker relinking (§5.3, §8, §9.3) | Istanbul `coverage-final.json` and JaCoCo XML from an opaque command (§5.4): the contract reads `coverage.json`, `coverage.out` and `lcov.info` only |
| `--kind`: e2e coverage apart, never in CRAP, never mutated; `only covered by e2e` (§12.6) | `$CODEREFINERY_COVERAGE_DIR` for opaque mutation workers |
| reuse keyed by the command's sha256 and the files the stored run covered (§6.3); `@suite` ids on collision (§7) | Gradle and kaocha are checked by their command line only (neither is installed where this was built) |
| gates (§11.3): metric gates, the finding ratchet, overrides, `--gate KEY=VALUE`, deferral of survivors and uncovered changed lines, the history fallback | test-name narrowing for JS: Vitest and Jest select whole test files |
| `--affected` across projects (§10) | `--renders` runs its own Vitest or Jest command from the project dir, not the call's (it stores under the call's suite) |
| `store merge STORE... --into STORE [--base REF --gate]`, bundles as inputs (§11.3, §13.11) | §12's e2e collection (client and server coverage, per-test e2e footprints, mutation through e2e): design only, as planned |
| history only on `--record` and decisions, schema 2, `history --suite` (§11.4) | |
| `mutants.attribution: own-project-first` per call (§9.2) | |
| "Not run by any suite" in assay, refine and `store merge` (§13.3 G1) | |
| `diff`, `--test-command`, `measure.test-command`, `--changed` on measure, `--base-bundle`, `ratchet.*`, `gate.require`, `diff.base`: removed (old keys exit 1 naming the replacement) | |

Map: §1 is the audit of v0.2.0-pre (`902f23d`) on throwaway monorepos, kept as history, with what each
finding means now (§1.3). §2–§11 are the design: words, model, the call, runner-aware wrapping,
running a suite, test ids, internal packages, mutants, `--affected`, store and gates. §12 evaluates e2e
metrics (design only). §13 lists the decisions of 2026-11-10, the gaps they leave, the owner's answers and
what each phase built (§13.5–§13.11, current as of `261dea9`). §14 is the phase plan, all done.

The owner's request (2026-11-09): support monorepos with many projects, internal packages and several
test suites per project (unit and integration with different runners, Vitest/Jest projects, node /
jsdom / browser on the same product), document and surface it, and evaluate metrics from e2e runs.

## 1. Audit: what happened on 2026-11-09 (history)

Fixtures were built under `.local/monorepo-scratch/` (git repos, tiny), measured with `bin/coderefinery`
from `make build`. JS fixtures linked `node_modules` from `fixtures/react` (Vitest 3.2.7, coverage-v8, jsdom)
and `fixtures/js-jest-tests` (Jest 30.2.0, jest-junit 16); Python used `.local/venvs/fixture-python-tests`
(pytest 9.2.0, coverage 7.17.1, pytest-cov 7.0.0); Java Temurin 21 + `.local/tools/maven` offline against
`.local/m2`; Rust 1.99.1 with cargo-nextest and cargo-llvm-cov; Go 1.26.1.

### 1.1 Table

| # | scenario | discovered | runs | breaks | silently missed |
|---|---|---|---|---|---|
| A1 | npm/pnpm workspace, each package with `vitest run`; `apps/web` imports internal `@m/core` (`workspace:*`) | one module per `package.json`: `apps/web`, `packages/core`. The root `package.json` (`pnpm -r test`) owns no source and is not a module | each package's `npm test` in its dir, exit 0 | nothing visibly | web's tests run `clamp`'s `n > hi` arm and all of `round2`, but neither the coverage nor the footprints of the web run name `packages/core/*` (Vitest's `coverage.allowExternal` is off by default). refine reports `if (n > hi) · true arm never taken` and `round2` "line never executed": false gaps. assay scores `round2` at 0 % |
| A2 | same, then a change to `packages/core` that breaks web's test | – | `measure`: `apps/web: reused (inputs unchanged)`, 2 passed (carried); `measure --per-test --base main`: web "would reuse", 0 web tests selected | **correctness**: the stored "2 passed" is false (running Vitest by hand: 1 failed). The ratchet's impact mode passes a PR that breaks a dependent | the input hash includes lockfiles but not `workspace:` dependencies, although design-cli §3.3 says it does; footprints never cross packages, so impact cannot select web's tests |
| A3 | root-level Vitest `test.projects: ["packages/*", "apps/*"]`, packages without a `test` script | modules `.` (only because `vitest.config.js` counts as a root source file), `apps/web`, `packages/core` | the root run works: 4 tests, coverage of both packages (cross-package, since the root is Vitest's root) | `apps/web`, `packages/core`: `cannot add a JUnit reporter to npm test ("")`, **exit 2** | without a root config file there would be no root module at all and nothing would run |
| B1 | one package, Vitest `test.projects` unit (node) + dom (jsdom); `test/shared/*.test.js` in both | one module | one `npm test`, both projects | `--per-test`: `footprints error: the rerun of renders empty ran 0 tests` (the hook is injected at the root; Vitest 3/4 inline projects do not inherit root `setupFiles` without `extends: true`) | the project is lost: the shared test is stored as `many items` and `many items #2` (Vitest's JUnit has no project name; `vitest list --json` has `projectName`). `vitest.browser.config.js` is stored as a source file with coverage |
| B2 | same plus a `browser` project (Playwright provider not installed) | one module | Vitest fails at startup (`Cannot find package '@vitest/browser'`), exit 1, a JUnit with 0 tests | **measure exits 0**, results run `ok`, coverage note "no tests ran" | the whole package's unit and dom suites are lost because one browser project could not start. measure ignores a runner's non-zero exit when no case failed (`layerWrites`) |
| C1 | Jest `projects` unit + integration, the integration project ignores `/slow/` | one module | one `npm test` with all projects | measure passes `--testPathIgnorePatterns` from `configs[0]` only (Jest's CLI list replaces every project's), so the integration project runs `slow/huge.test.js` it excludes: **exit 2** on a green suite. `--per-test`: "Jest projects (2 configs) are not supported" (honest note) | `displayName` is not in the ids (jest-junit has `{displayName}`; Jest has `--selectProjects`) |
| D1 | Python, `testpaths = ["tests/unit"]`, `addopts = "-m 'not integration'"`, `tests/integration/` and `pytest-integration.ini` | one module | `pytest` with the default config: 1 passed, 1 deselected | nothing | the marked test (deselected) and the whole `tests/integration` suite are never run or listed; `store.py` (only integration-tested) scores 0 % coverage; exit 0, no note |
| D2 | uv workspace `packages/core`, `packages/api` (api imports core), `.venv` at the workspace root | one module per member `pyproject.toml` | each member with `python3` from PATH: the interpreter lookup checks only the member dir for `.venv` | footprints error with a hint to `pip install` into the wrong interpreter; with a real uv venv the imports would fail | api's run covers only api's roots (`--source`), so `core.money`'s `raise` line, run by api's test, is uncovered in core. A change to core reuses api's run (A2 again) |
| E1 | `go.work` with `lib` and `svc`; `svc/api` has an `//go:build integration` test | one module per `go.mod` | `go test ./...` per module | nothing | the integration test never runs and is never listed. svc's test runs `mathx.Clamp`'s `n > hi` arm, uncredited in `lib`. A change to `lib` reuses `svc`'s run (A2 again; the input hash has `go.work` but not the used modules) |
| E2 | the same module, plain vs `--per-test` | – | – | **CRAP depends on the level**: plain `measure` has no `-coverpkg` (per-package coverage: `svc/store/store.go` empty), `--per-test` adds `-coverpkg=./...` (`store.go` covered) | – |
| F1 | Maven reactor (`core`, `app` depends on `core`), surefire `CheckoutTest`, failsafe `CheckoutIT` | one module per `pom.xml` (`app`, `core`; the aggregator owns no source) | `mvn … test` in each module dir | `app`: `Could not resolve dependencies … ex:core:jar:1.0`, **exit 2** (siblings resolve only in a reactor; with `core` installed it would test against the stale installed jar, not the working tree) | failsafe ITs never run (`test` phase). Each module's JaCoCo report covers its own classes only |
| F2 | (by reading the code) Gradle multi-project, JVM Test Suites | one module per `build.gradle[.kts]` | `gradle test` in the subproject: the root `gradlew` is not found (`gradlew` is looked up in the module dir only) | `gradle is not installed` where only the wrapper exists | only `build/test-results/test` is read: every other test task (`integrationTest`) is missed |
| G1 | Cargo workspace `crates/core`, `crates/app` with `tests/limits.rs` | one module: the workspace | one `cargo llvm-cov nextest` | nothing | works: cross-crate coverage and footprints (`app`'s integration test → `crates/core/src/lib.rs`). Missing by design: doctests, `#[ignore]` tests, `required-features` targets |

Verified recipes (run in the same fixtures). They still hold: measure's wrapping uses them (§5, §8).
- Vitest per package: `coverage.allowExternal: true` puts `packages/core/src/index.js` in web's report. With
  absolute matching (Vitest 3/4) the default exclude `**/[.]**` drops every file under a dot directory of the
  absolute path (it dropped everything in `.local/…`), so measure must pass its own include/exclude.
- Python: `--cov=src --cov=../core/src` in api covers `core/money.py` (67 %, the `raise` line hit).
- Go: `go test -coverpkg=example.com/lib/...,./...` in `svc` reports `mathx.go` blocks hit by svc's test;
  `-tags integration` runs the tagged test.
- Maven: from the reactor root, `mvn -o -q jacoco:prepare-agent test failsafe:integration-test jacoco:report`
  runs both suites in every module (no `-am`/install needed, `target/failsafe-reports` written); then
  `mvn jacoco:report -Djacoco.dataFile=<abs>/app/target/jacoco.exec` reports **core's** classes from app's
  exec: `Money.java` line 6 covered, `cb=2`.
- Runner probes (no longer used for discovery): `vitest list --json` (3.2.7) lists every test with
  `projectName`; `vitest --project dom` runs one project; `jest --showConfig` returns one config per project
  (`displayName.name`, `testEnvironment`, `testMatch`); `jest --selectProjects unit` runs one.

### 1.2 What it meant on 2026-11-09

Three root causes, not eleven bugs:
1. **Module = nearest marker file.** Runner topology (a root Vitest config, a Maven reactor, a Gradle build,
   a Go/uv workspace) is ignored, so commands run in the wrong place (A3, F1, F2, D2).
2. **One run per module, covering only the module.** A test is assumed to cover its own module only, so
   coverage, footprints, kills and impact never cross a package boundary (A1, A2, D2, E1, F1), and a module
   has exactly one suite: whatever the default config runs (B1, B2, C1, D1, E1, F1, F2).
3. **What did not run is invisible.** Deselected tests, test dirs outside `testpaths`, tag-gated files,
   failsafe ITs, a project that failed to start: none is listed, and the exit code stays 0 (B2, D1, E1, F1).

### 1.3 What each finding means now (2026-11-10)

Root causes 1 and 3 came from measure guessing the command. With explicit calls the user names where a
suite runs and what it runs, so they are moot as tool bugs; what is left of 3 is a gap (§13.2, G1).
Root cause 2 stays and is fixed by repo-wide coverage (§8) and footprint-based selection (§10).

| # | status now | where it is handled |
|---|---|---|
| A1 | **still applies**: a suite's coverage must name every repo file it executes | repo-wide coverage (§5.3, §8), P3 |
| A2 | **still applies**, without a manifest graph: the reuse key folds the files the stored run covered (§6.3); `--affected` selects through repo-wide footprints (§10) | P2 (reuse), P6 (selection) |
| A3 | **moot**: no `npm test` default. The user calls `--project . --suite unit -- npx vitest run` at the root | the skill |
| B1 | ids: **moot** (one Vitest project per call, `vitest run --project dom`; the suite names it; shared files get `@suite` on collision, §7). Hook per project: **still applies** when the command runs inline projects | P1 (Vitest wrapping) |
| B1' | `vitest.browser.config.js` stored as a source file: **still applies** (runner config files are not sources) | P1 |
| B2 | **fixed in P0** (`a76b5c2`): a non-zero runner exit with no failing case is a failed run | – |
| C1 | ignore patterns: **fixed in P0** (`4bd3603`), still used when measure appends its own `.coderefinery` ignore. `displayName` in ids: **moot** (`--selectProjects unit` is the user's, one per call) | – |
| D1 | **moot**: the user picks the command (`pytest -m integration`, `pytest -c pytest-integration.ini`). Nothing lists tests no call ran | gap G1 |
| D2 | interpreter: **moot** (the command names it: `uv run pytest`); P0's `.venv` walk-up (`124f56c`) served only the default command and is deleted (R1). Cross-member coverage: **still applies** | P3 (`--cov` over the repo) |
| E1 | build-tag suite: **moot** (`go test -tags integration ./...` is the user's command). Cross-module coverage: **still applies**. Reuse: A2 | P3 (`-coverpkg` over every module) |
| E2 | **fixed in P0** (`2f2501e`); P3 widens `-coverpkg` to every module of the repo | P3 |
| F1 | reactor run and failsafe: **moot** (the user calls `./mvnw -pl app -am verify` from `--project .`). JaCoCo per module: **still applies** | P3 (report over every classes dir) |
| F2 | root wrapper: **moot** (the user calls `./gradlew :app:integrationTest`). Results of other test tasks: **still applies**: measure reads the results dir of each test task the command names | P1 (Gradle wrapping) |
| G1 | works; doctests, `#[ignore]` and `required-features` are now the user's command (`cargo nextest run --run-ignored all`) | – |

## 2. Vocabulary (docs, site, CLI output)

| term | meaning | examples |
|---|---|---|
| **workspace** | a repository holding several projects. A plain word now: measure reads no workspace manifest to build a project graph | a pnpm, npm, Go, Cargo, Maven, Gradle or uv workspace |
| **project** | a directory passed with `--project`; the dir is its name (`.` by default). It is where the suite's command runs. Replaces "module" in user-facing text (the store keeps the `module` table name) | `packages/core`, `apps/web`, `services/api`, `.` |
| **internal package** | a project whose code other projects' tests execute | `@m/core` (`workspace:*`), `example.com/lib` via `go.work`, a reactor `core` module |
| **suite** | a named set of tests one command runs, named with `--suite`; one suite per measure call. A suite belongs to its project and its coverage may name files of any project | `unit`, `integration`, `dom`, `e2e` |
| **command** | the test command after `--`. measure runs it from the project dir and never stores it | `npx vitest run --project dom`, `uv run pytest -m integration`, `./gradlew :app:integrationTest` |
| **runner** | the tool measure recognises in the command (§5); an unrecognised command is opaque | vitest, jest, mocha, node --test, pytest, go test, mvn, gradle, cargo test, nextest, kaocha |
| **kind** | what a suite's tests are, declared with `--kind unit\|integration\|e2e`; overrides refine's per-file level inference (design-tests §4). Without it, inference stays | `--kind integration` |
| **level 0 / 1 / 2** | how deep measure goes (data depth, unchanged): results and coverage / per-test footprints / mutants. This is why the test kind is not called "level" | `--per-test` is level 1 |
| **dependent** | a project whose tests execute another project's code, as its coverage shows (no manifest edge) | web is a dependent of core |
| **gate** | a rule `measure --gate` and `store merge --gate` apply: a metric threshold or the finding ratchet (§11.3) | `coverage.no-drop`, `mutation.changed-lines` |
| **baseline** | the base snapshot a gate compares with: from the store at `--store`, else the committed history (§11.4) | main's last stored snapshot |

Words to avoid: "module" for a project in new text; "package" for a workspace member except in "internal
package"; "suite" for a JUnit `<testsuite>` or a describe block (the store's `test.suite` column is the
**describe path**; docs call it that); "level" for the test kind. The glossary row "level: suite (results +
coverage)" is renamed "level 0: results and coverage".

## 3. The model

```
repo root (--root, where .coderefinery/ lives)
 ├─ project packages/core
 │    └─ suite unit                        -- npx vitest run
 ├─ project apps/web
 │    ├─ suite unit                        -- npx vitest run --project unit
 │    ├─ suite dom                         -- npx vitest run --project dom
 │    └─ suite e2e   --kind e2e            -- npx playwright test        (opaque; §12, design only)
 └─ project services/api
      ├─ suite unit                        -- uv run pytest -m "not integration"
      └─ suite integration --kind integration -- uv run pytest -c pytest-integration.ini
```

Each line is one call: `coderefinery measure --project apps/web --suite dom -- npx vitest run --project dom`.

Rules:
1. **One call, one (project, suite).** The call runs the command once from the project dir (plus the
   reruns its level needs) and stores one results set, one coverage set and, with `--per-test`,
   footprints, all under (project, suite).
2. **Coverage is repo-wide.** A suite's coverage and footprints name every source file of the repo it
   executes, whichever project dir holds it. No `covers` list.
3. A file's coverage is the **union over the snapshot's suites that are not `e2e`** (§8.2). Kills of a mutant
   are the union over the suites that ran it (§9).
4. **Which project a file belongs to**, for reports and per-project gates: the deepest project dir some
   stored suite names that holds the file, else `.`. A project exists once a call names it.
5. An internal package whose own suites cover nothing of a function its dependents cover is listed as
   `tested by dependents only` (advice, §8.4).
6. Single-project repos: one call, `--suite test -- <command>` (or any name). Ids, keys and output are
   unchanged, except that the call is now required (§4.3).

## 4. The measure call

### 4.1 Syntax

```
coderefinery measure [--project DIR] --suite NAME [--kind unit|integration|e2e]
                     [--base REF] [--affected] [--gate [KEY=VALUE]] [--store PATH] [--record]
                     [--per-test] [--mutants[=changed|all]] [level and mutant flags of design-cli §2.2]
                     -- <command> [args...]
```

| flag | default | meaning |
|---|---|---|
| `--project DIR` | `.` | the project dir, relative to `--root`; its name; the command's working directory |
| `--suite NAME` | required | the suite's name, `[a-z0-9][a-z0-9_.-]*` |
| `-- <command>` | required | the test command, argv after `--`. Never stored: the run key holds its sha256 (§6.3) |
| `--kind K` | inferred per file | `unit`, `integration` or `e2e` for every test of the suite (§2, §12) |
| `--base REF` | – | the baseline: the store's snapshot of `merge-base(HEAD, REF)` (§10.1). Needed by `--affected`, `no-drop`, `changed-lines` and the finding ratchet |
| `--affected` | off (full run) | run only the tests the change can affect (§10); needs `--base` |
| `--gate [KEY=VALUE]` | off | judge this (project, suite) against the gates (§11.3) and exit non-zero when one fails; needs `--base` (as built: exit 1 without it). Repeatable; each `KEY=VALUE` overrides one `gates.*` key (`--gate coverage.min=80`) |
| `--store PATH` | `$CODEREFINERY_STORE`, else `store.path`, else `.coderefinery/coderefinery.db` | the store to read the baseline from and write the run to (§11.2) |
| `--record` | off | append this call's history line (§11.4). Nothing else writes history |

Kept from design-cli §2.2 unchanged: `--per-test`, `--mutants[=MODE]`, `--lines`, `--include-uncovered`,
`--renders`, `--repeat`, `--fresh`, `--plan`, `--no-coverage`, `--max-workers`, `--timeout-factor`,
`--min-timeout`, `--keep-raw`. Removed: `--test-command` (the command after `--` replaces it), config
`measure.test-command`, `--changed` (use `--base HEAD --affected`), `--base-bundle` (the store at `--store`
replaces it, §11.2), and positional `path|filter` selecting modules (positionals now only narrow mutation
sites, as `--lines` does).

### 4.2 Examples

```
coderefinery measure --suite test -- go test ./...
coderefinery measure --project packages/core --suite unit -- npx vitest run
coderefinery measure --project apps/web --suite dom --per-test -- pnpm exec vitest run --project dom
coderefinery measure --project services/api --suite integration --kind integration -- uv run pytest -m integration
coderefinery measure --suite unit -- ./mvnw -pl app -am test          # a reactor from its root
coderefinery measure --project apps/web --suite e2e --kind e2e -- npm run e2e   # opaque (§5.4)
```

### 4.3 Errors

- A bare `coderefinery measure`, or one without `--suite` or without a command, exits 1:
  `coderefinery: measure needs --suite NAME and the test command after --, e.g. coderefinery measure --suite unit -- npx vitest run (see the skill's Measure section)`.
- `--project` that is not a dir under the root: exit 1. `--affected` without `--base`: exit 1.
- `--kind e2e` with `--mutants`: exit 1 (an e2e suite is never mutated).
- The command not found, or the runner failing with no failing case: exit 2, as today (P0's B2 rule).

### 4.4 What is deleted with discovery

No marker-file grouping into modules, no per-language default command (`npm test`, `go test ./...`,
`pytest`, `mvn test`, `gradle test`, `cargo llvm-cov nextest`, `clj -M:test`), no `.venv` lookup, no
`package.json` script parsing. The suite discovery of the 2026-11-09 design (`vitest list`, `jest
--showConfig` projects, pytest ini and marker scanning, Go build-tag suites, failsafe detection) was never
built, so nothing of it is deleted; it is dropped from the design. The knowledge it held (where suites
hide in each ecosystem) moves into the skill's language references, so an agent picks the calls from
the repo's setup (§14, P8).

## 5. Runner-aware wrapping

### 5.1 Recognition

measure strips known prefixes, then reads the runner from the first words of the command:

- prefixes: `npx`, `pnpm exec`, `pnpm` (a binary, not a script), `yarn` (a binary), `bunx`, `uv run`,
  `poetry run`, `python -m` / `python3 -m`, an env-var assignment `K=V`;
- runners: `vitest` (`vitest run`), `jest`, `mocha`, `node --test`, `pytest` / `py.test`, `go test`, `mvn` /
  `./mvnw`, `gradle` / `./gradlew`, `cargo test`, `cargo nextest run`, `kaocha` / `bin/kaocha`;
- anything else (`npm test`, `npm run e2e`, `make test`, `tox`, `just test`, a shell script) is
  **opaque** (§5.4). measure does not read `package.json` scripts or Makefiles to look inside.

`--plan` prints what was recognised and the full wrapped argv:
`apps/web dom: vitest (behind pnpm exec): pnpm exec vitest run --project dom --reporter=junit …`.

### 5.2 What measure appends

The user's arguments come first and are never removed; measure appends its own after them (where the
runner lets later flags win) or through a generated config that wraps the user's (as the Jest wrapper
and the Vitest per-test config do today). What each family gets is today's language plan, minus its
default command:

| runner | results | coverage (repo-wide, §5.3) | per-test footprints (`--per-test`) | selection (`--affected`, mutants) |
|---|---|---|---|---|
| Vitest | JUnit reporter to `$results` | v8 provider, `allowExternal`, include = the repo's source globs, an explicit exclude (tests, `node_modules`, `.coderefinery`) | the hook appended to **each project's** `setupFiles` through the generated config (B1) | test files as positionals |
| Jest | jest-junit through the wrapper | `--coverage`, `--collectCoverageFrom` over the repo, `rootDir`-independent | wrapper config with the hook, per project | test files (as path regexps, today's rule) |
| Mocha | mocha-junit-reporter | c8 around the command | – (no collector) | whole run (Mocha adds files to its spec) |
| node --test | `--test-reporter=junit` | `--experimental-test-coverage` lcov | – | files |
| pytest | `--junitxml`, xunit1, a fail-fast `-x` cancelled | `--cov=<repo root> --cov-branch` with a generated omit (venvs, `node_modules`, `.coderefinery`, tests) | the context plugin and target helper (design-footprints §6) | the deselect plugin |
| go test | `-json` | `-coverprofile`, `-coverpkg` = every package of every `go.mod` below the root (E2, E1) | the `-exec` wrapper | `-run` |
| mvn / mvnw | Surefire and Failsafe report dirs | `jacoco:prepare-agent` (+ `prepare-agent-integration` when the goals reach `verify`), report over every `target/classes` dir of the repo | the JUnit Platform listener | `-Dtest=` / `-Dit.test=` |
| gradle / gradlew | `build/test-results/<task>` of each test task the command names | a generated JaCoCo init script per test task | – (no collector yet) | `--tests` |
| cargo test / nextest | nextest JUnit | `cargo llvm-cov nextest` | the llvm-cov per-test collector | test filters |
| kaocha | kaocha-junit-xml | the Cloverage plugin | – | `--focus` |

`cargo test` has no stable JUnit: measure runs it as `cargo llvm-cov nextest` with the same package and
filter arguments (doctests do not run that way: listed in §13.2). A runner whose reporter or coverage
plugin is missing exits 2 with the one-line install hint, as today.

### 5.3 Repo-wide coverage

Every recognised runner collects coverage for **every source file of the repo the suite executes**:
`discover.IterSourceFiles(root)` (the existing walk, `paths.exclude` applied) gives the include set;
test files, dependency dirs and `.coderefinery/` are excluded. A file the suite never loads is absent
from its report (it counts as unexecuted only where the file's own project has a suite that could have
run it: §8.2). This is what makes an internal package credit its dependents' tests (A1, D2, E1, F1) and
what lets `--affected` find a dependent's tests when the package changes (§10). No `covers` config.

### 5.4 Opaque commands: the env contract

An unrecognised command runs as written (`/bin/sh -c` is not used: argv as given) with:
- `CODEREFINERY_RESULTS`: where it must write JUnit XML or `go test -json`;
- `CODEREFINERY_COVERAGE_DIR`: where it may write `coverage.json` (coverage.py), `coverage.out` (a Go
  coverprofile) or `lcov.info`, for any file of the repo. As built, the reader takes only these three:
  Istanbul `coverage-final.json` and a JaCoCo XML are not read (not built; the comment on
  `runner.EnvCoverageDir` still lists them);
- `CODEREFINERY_TESTS` (as built, §13.5): the selected canonical test ids, one per line, set only when the
  call narrows; advisory.

It gets no footprints (`--per-test` is a note, level 0 data), no trimming (`--affected` runs it whole,
with a note), and mutants run it whole per site. This is today's `--test-command` contract, per call.

### 5.5 Mutation workers

A worker re-runs **the same wrapped command**, narrowed by the runner's selection flags to the tests
covering the site, from the project dir inside the worker (design-cli §3.7 already mirrors the root). The
command lives only in the measure process; nothing is persisted, so a later call that re-judges carried
sites gets its command from its own `--`.

## 6. Running a suite

### 6.1 Order of a call

1. Resolve the store (§11.2), the baseline (`--base`), the project dir and the runner.
2. With `--affected`, select tests (§10); without it, the full suite.
3. Run, parse results, coverage and footprints; store them as runs of (project, suite).
4. With `--mutants`, mutate (§9).
5. Complete the head snapshot (keyed by commit and tree, as today, so several calls on one tree add to
   one snapshot): this call's runs; runs earlier calls on the same tree stored stay; for every other
   (project, suite), with `--base` the baseline's run is carried (`snapshot_run.carried = 1`), without it
   the newest stored run whose input hash (§6.3) still matches. assay and refine then see the whole repo;
   a suite with neither is absent, and what only it covered is `not judged`.
6. With `--gate`, judge (§11.3). With `--record`, append the history line (§11.4).

Raw outputs: `.coderefinery/work/raw/<project slug>/<suite>/`. A runner exiting non-zero with no failing
case is `failed` with the exit code and its last error line (P0).

### 6.2 What is still read from workspace files

No workspace manifest is read to build a project graph: footprints and repo-wide coverage replace the
graph for selection (§10) and attribution (§9). A few files are still read, for other reasons:

| what | why | read from |
|---|---|---|
| `go.mod` module paths below the root | Go coverage keys and `-coverpkg` are import paths; targets of `go.work` members | every `go.mod` (`footprint.GoModules`; `goModules` in `internal/measure/contract.go` for opaque commands) |
| `node_modules` entries that are symlinks into the repo | mutant workers must relink workspace packages to the worker's copy (§9.3); JS targets resolve `@m/core` through the link | the link targets, not `pnpm-workspace.yaml` / `workspaces` |
| Cargo `[package] name` of crates below the root | Rust targets name crates (re-export tables per crate) | each `Cargo.toml` |
| Python source roots | `--cov` omit list, and worker `PYTHONPATH` that shadows editable installs pointing into the real tree | the dirs the suite's coverage names, plus `pyproject.toml` `packages` / `src` layout |
| `measure.inputs` (lockfiles, `go.work`, `pnpm-workspace.yaml`) | the reuse key (§6.3) and `impact.full-run-on` | the files themselves, hashed, not parsed |

The `internal/workspace` package of the old plan (manifest readers for nine ecosystems) is not built.

### 6.3 Reuse

A call is reused (`apps/web dom: reused 4f1c…`) when a stored run of the same (project, suite, layer,
producer, options) has the same input hash. The input hash folds:
- the **sha256 of the command argv** after prefix normalisation (the text itself is never stored);
- the toolchain line of the recognised runner (versions);
- every file under the project dir;
- every file of the repo the stored run's results or coverage name (repo-wide: this is what makes a change
  to `packages/core` re-run web's suite, A2);
- `measure.inputs`.

A file the suite loads but never executes (a Go package holding only constants, a type-only TS import)
is not in its coverage, so a change there alone does not re-run it; `impact.full-run-on` patterns cover
build and config files. `--fresh` ignores reuse.

## 7. Test identity

A test id stays `Locator::describe path::name` (design-tests §1.1). The suite is a column of the test's
run, not part of the id, **except** when the same id occurs in two suites of the same project in one
snapshot (B1's shared file): then each gets ` @<suite>` appended
(`test/shared/both.test.js::many items @dom`). Collisions are decided when a snapshot is read (assay,
refine, gates, merge), not when a call writes, so parallel CI jobs that each see one suite still agree
after `store merge`. Finding keys of tests (`zero-kill:`, `shadowed:`) use the id, so a repo that adds a
second suite keeps its keys and decisions unless a file runs in both. The `#2` duplicate-title rule stays
for true duplicates within one suite.

**Copies of one test across suites** (built, `ca09c36`) count as one test in the kill matrix:
- their kills are unioned, and they take the lowest level and the shortest duration of the copies;
- they never shadow each other. A kill only the copies make is unique, and a copy with no kills of its own is not zero-kill when another copy kills;
- each copy keeps its own row; a copy with no kills of its own shows `(kills as <copy>)`.

Before this, the set cover broke the tie between the copies by duration, so a copy flipped to "shadowed" from run to run and failed gates with nothing wrong.

## 8. Internal packages: crossing project boundaries

### 8.1 Coverage and footprints

A suite's coverage and footprints name every covered file, whichever project owns it (stored as today: per
run, per file version). The collectors stop filtering to the project where they filter today: the Java
collector's `JavaIncludes(p.dir)` widens to every classes dir; the JS hook keeps external files
(`allowExternal`); Go's `-coverpkg`; Python's `--cov`.

### 8.2 Reading coverage (assay, refine gaps)

`internal/assay/coverage.go` reads "the deepest coverage module holding the file" today. It becomes: the
coverage of a file = the union of every coverage run of the snapshot whose suite is not `e2e` that names
the file (hit lines OR'ed, taken units OR'ed: unit ids are per file version and identical across runs, so
`bits_or` / `bits_union` work). A file is judged when any such suite stored coverage for it, or when the
file's own project has a suite with coverage (then an absent file is 0 %); otherwise it is `not judged`
(`no suite covers it`). Per granularity:
- JaCoCo `branch-count` units (the first k of a line's branches) union as a max, which can understate
  coverage when two suites took different branches of one line: noted. Method instruction counters (Java
  CRAP) do not union: with more than one coverage suite in a snapshot, assay asks for one `jacoco:report`
  over the merged exec files, which needs the exec files of every suite in one place; when they are not
  (parallel jobs), the counters of the suite with the most covered instructions are used and the row is
  marked `approx` (§13.2).
- Go blocks, Istanbul arms, coverage.py arcs, llvm regions: exact union.

### 8.3 Targets across projects

A footprint's direct targets must resolve imports of internal packages: JS bare specifiers through the
`node_modules` link to the package dir, then its `exports` / `module` / `main` and the existing barrel
reader; Python imports by the source roots of §6.2; Go import paths through the `go.mod` module paths;
Java FQCNs in any `src/main/java` of the repo; Rust crate names of the crates below the root (the re-export
table per crate). Without this, a web test calling `clamp` would have no target and every core function
it runs would look like a dependency.

### 8.4 refine across projects

The footprint findings already compare a test's dependencies with the dependency's own tests; with
cross-project footprints they produce the monorepo advice directly:
- **re-tested dependency** across projects: web's test re-checks what core's own tests check (stub core or
  assert web's behaviour);
- **only guard of a dependency**: a core mutant only web's tests kill: push a test down into core
  (keep-lower). Listed with both projects: `only guard: packages/core index/clamp ← apps/web price.test.js`;
- **tested by dependents only**: a project whose own suites cover nothing of a function its dependents
  cover (advice, never gated).

## 9. Mutation testing across suites and projects

### 9.1 Per call

1. **Sites.** `--mutants` (changed) or `=all`: sites in functions of **any project** that this suite's
   coverage executes (with footprints, the tests whose footprint covers the site; without, the suite's
   coverage run). Never for `--kind e2e`. Since 2026-12-22 only under `mutants.scope: "covered"`; the
   default, `project`, keeps a call to its own project's files (§13.12).
2. **Running.** Per site, the suite's wrapped command narrowed to its covering tests, in a worker
   mirroring the repo root, run from the project dir inside the worker. Survivors confirmed with the
   un-narrowed command (`mutants.confirm-survivors`); kills confirmed (`mutants.confirm-kills`).
3. **Store.** The mutants run belongs to (project, suite) of the call; a mutant row names its function
   (any project) and its outcome **for this suite**. `kill.test_key` names this suite's tests.

### 9.2 Across suites

A site's outcome in a snapshot is the union over the suites' mutants runs that hold it: killed when any
suite killed it. One call cannot know what another suite does with the same site, so a survivor of this
call in a function the baseline shows another suite covering is **deferred** (§11.3): listed, never
failing the call, judged by `store merge --gate` over the union (example: a `packages/core` mutant core's
unit suite leaves alive and `apps/web`'s unit suite kills).

**Attribution.** Complete by default: every suite that covers a site runs it, so a dependent's test that
kills a core mutant is credited, and refine's covering set, shadowing and levels compare unit with
integration honestly. `mutants.attribution: "own-project-first"` (opt-in, top level or per project),
reinterpreted for per-call suites: a call skips sites in **another** project's functions when the
baseline shows that project's own suites killing them, and the function is unchanged since the
baseline. Those sites keep the baseline's outcome (carried). Sites in changed functions always run (the
owner's own suite may be running in a parallel job, so the baseline has no verdict). Under
`own-project-first`, refine does not report a dependent's test as shadowed on a mutant it never ran
against; unique, shadowed and level findings across projects are judged only under `complete`, and the
output says so.

### 9.3 Workers must see mutated internal packages

Dependency dirs are linked whole today, and workspace links inside them resolve to the **real** tree
(`apps/web/node_modules/@m/core → ../../../packages/core` is relative to the real `node_modules`), so a
dependent's test would run the unmutated core and every such mutant would survive. Workspace-aware
mirror, with no manifest:
- JS: a `node_modules` dir is recreated as a dir whose entries link to the real ones, except entries that
  are symlinks resolving inside the repo (pnpm/npm/yarn workspace links, root-hoisted `@scope/x`), which
  are recreated relative to the worker; `.pnpm` and the rest stay linked.
- Python: the worker's run gets `PYTHONPATH` = the worker's source roots (§6.2), shadowing editable
  installs whose `.pth` points into the real tree.
- Maven: the user's command already decides (`-pl app -am` from the reactor root compiles the mutated
  `core`); a command run inside `app` alone resolves `core` from `~/.m2`, and measure warns once
  (`core is resolved from ~/.m2, not the working tree: run the reactor from its root`).
- Go (`go.work` relative `use`), Cargo (relative `path =`), Gradle (relative `includeBuild`): already
  correct once the root is mirrored; a test proves it per language.
- The canary (design-cli §3.7) runs per call.

### 9.4 Carry

Per site as today (design-cli §3.5); "a killer test changed" includes tests of other projects, and "a
covering test changed" uses cross-project footprints.

## 10. Impact selection: `--affected`

### 10.1 The baseline

`--base REF` names `merge-base(HEAD, REF)`. The baseline is that commit's snapshot in the store at
`--store`; when the store lacks it, the newest stored snapshot whose commit is an ancestor of HEAD, and
the change set is computed from that commit (printed: `baseline: 3f2a1c (ancestor of the merge base
9b8e7d)`). With no usable snapshot, see §11.4.

### 10.2 Selection (design-cli §4.4 step 3, per suite)

With `--affected`, the suite runs:
- (a) tests whose **baseline footprint** touches a changed line, in any project (repo-wide footprints);
- (b) new tests and tests in changed test files;
- (c) tests with no footprint in the baseline;
- (d) tests using a deleted file (as built).

The new coverage of the suite is the baseline's with the selected tests' footprints replaced by this
run's (carried coverage = run ∪ carried footprints ∪ what the baseline ran outside every test, as built).
Unselected tests' results and footprints are carried, remapped through the line map.

The suite runs **whole** (with the reason in the plan and on stderr) when:
- the baseline holds no footprints for this (project, suite) (first run, an opaque command, a runner
  without a collector, a level-0-only baseline);
- a changed file matches `impact.full-run-on` and lies in the project dir or in a dir the suite's
  coverage names; a root lockfile or workspace manifest (`measure.inputs`) changed;
- the command's hash differs from the baseline run's (a changed command is a new suite run).

Without `--affected`, the full suite runs: that is how main builds a baseline.

Mutants: functions the change edits, in any project, that this suite covers (§9.1).

`TestImpactSelectionIsEquivalentToAFullRun` gains the monorepo fixtures, with A2 (a change to an internal
package that breaks a dependent's test) as the first case.

## 11. Store, gates, history and output

### 11.1 Schema 5 (`005_suites.sql`, ALTER only, no table rebuild)

```sql
CREATE TABLE suite(
  id        INTEGER PRIMARY KEY,
  module_id INTEGER NOT NULL REFERENCES module(id) ON DELETE CASCADE,  -- the project (module.dir)
  name      TEXT NOT NULL,              -- 'test' for runs before schema 5
  runner    TEXT NOT NULL DEFAULT '',   -- vitest|jest|…|'command' (opaque)
  kind      TEXT NOT NULL DEFAULT '' CHECK(kind IN ('', 'unit', 'integration', 'e2e')),  -- '' = inferred per file
  UNIQUE(module_id, name)
) STRICT;
ALTER TABLE run ADD COLUMN suite_id INTEGER REFERENCES suite(id);   -- NULL: a run before schema 5 (suite 'test')
CREATE INDEX run_suite ON run(suite_id);
```

No `covers`, no `environment`, no `feeds` JSON, no `project_dep` table: coverage is repo-wide and the only
per-suite switch is the kind. `module` keeps `(dir, lang)`; the lang is the runner's language
(`command` for an opaque command), so a dir with a pytest suite and a Vitest suite has two module rows
and one project. The run key's uniqueness needs no rebuild: the suite name and the command's sha256 go
into the run's canonical `options`, which is already part of `UNIQUE(module_id, layer, input_hash,
producer, options)`. Old stores and old bundles read as one suite `test` per module.

### 11.2 Where the store lives

- Path: `--store PATH` > `$CODEREFINERY_STORE` > `store.path` (config) > `.coderefinery/coderefinery.db`
  (the environment beats the committed config, so CI can redirect it without editing the file).
  Every command takes `--store` (a global flag). The default path stays gitignored.
- CI restores a store from its cache and points `--store` at it; PR jobs never save it. Only CI runs on
  the baseline branch save the store that becomes the next baseline.
- SQLite stays (pure Go, `modernc.org/sqlite`). DuckDB was considered for analytics over many snapshots
  and rejected: its Go driver needs cgo, and the release cross-compiles every target from one machine
  with `CGO_ENABLED=0` (Makefile).

### 11.3 Gates

One `gates` section of `.coderefinery/config.json` replaces `ratchet.*`, `gate.require` and the separate
`diff` command:

```json
{
  "gates": {
    "coverage":    { "no-drop": true, "tolerance": 0.5, "min": 60, "changed-lines": 80 },
    "mutation":    { "no-drop": true, "tolerance": 1.0, "changed-lines": 70 },
    "crap":        { "no-drop": true, "max": 300 },
    "duplication": { "no-drop": true },
    "findings":    { "new": "fail", "worsened": "warn", "newly-judged": "warn" },
    "require":     ["coverage"],
    "projects": {
      "packages/core": { "mutation": { "min": 80 },
                         "suites": { "integration": { "coverage": { "no-drop": false } } } }
    }
  }
}
```

| gate | measures | rule |
|---|---|---|
| `coverage` | line coverage % | `no-drop`: not below the baseline by more than `tolerance` points; `min`: at least; `changed-lines`: % of the executable lines the change adds or edits that ran |
| `mutation` | mutation score % (killed / (killed + survived)) | `no-drop` with `tolerance`; `min`; `changed-lines`: score of the mutants on lines the change adds or edits |
| `crap` | functions at or over `thresholds.crap` | `no-drop` (count not above the baseline's + `tolerance`); `max` |
| `duplication` | duplicate pairs at or over `thresholds.dry` | `no-drop`; `max` |
| `findings` | the finding ratchet, finding by finding (design-cli §4.4 step 5) | **new** fails; **worsened** warns (or `fail`); **newly judged** warns; a first-judged finding fails only on a line the change added or edited; accepted findings never gate |
| `require` | layers that must be judged | a missing layer is exit 4 |

Precedence: `gates.projects.<dir>.suites.<name>` > `gates.projects.<dir>` > `gates`; `--gate KEY=VALUE`
overrides the result (`--gate projects.packages/core.mutation.min=85` is accepted; dotted keys as `--set`).
`thresholds.*` still decide what a finding is; `gates` decide what fails. Defaults: no metric gate is on
until configured; the findings rules are `new: fail`, `worsened: warn`, `newly-judged: warn` (today's
ratchet).

**Per call** (`measure --base REF --gate`): the view is the baseline snapshot with this (project, suite)'s
runs replaced by the call's. In that view the call judges its own (project, suite):
- metric gates on the suite's own numbers: coverage of the project's files by this suite; the mutation
  score of the mutants this suite ran; CRAP and duplication counts of the project's files (CRAP with the
  view's union coverage);
- the finding ratchet over the project's files and this suite's tests;
- **deferred**: a survivor, or an uncovered changed line, in a function the baseline shows another suite
  covering. Listed (`deferred: 2 · judged by store merge`), never failing the call.

**Merged** (`coderefinery store merge a.db b.db … --into head.db [--base REF --gate]`): unions the head
runs of parallel jobs' stores into one snapshot (the baseline snapshot is the same in each, restored from
one cache), then judges the union: repo-wide totals, each project's metrics over the union of its suites,
cross-suite mutant kills, and every deferred item. Main's parallel jobs use the same command, without
`--gate`, to build one baseline store.

Exit codes are unchanged (design-cli §2.7): 0 pass; 1 usage, config, git or internal error; 2 cannot
measure (2 wins: a failing suite is fixed first); 3 a gate failed; 4 not judged (3 wins over 4). Output:

```
gates: FAIL · apps/web dom · baseline: store (main 9b8e7d)
  coverage     81.2 % → 79.9 %   no-drop (tolerance 0.5)        FAIL
  mutation     74.0 % → 75.1 %   changed-lines 70 %: 6/8 75 %   pass
  findings     1 new · 1 worsened · 2 fixed · 1 newly judged    FAIL (new)
  deferred     1 survivor in packages/core clamp (covered by packages/core unit): judged by store merge
```

### 11.4 No cache, and history

**No cache** (evicted, a fork's pull request, the first run): the store has no baseline snapshot. The
suite runs whole (no footprints to select with). `no-drop` gates compare with the newest history line of
this (project, suite) recorded on the base branch whose commit is an ancestor of the merge base; absolute
and `changed-lines` gates work as usual (they need only git); the finding ratchet has no base findings,
so every finding is first-judged and fails only on changed lines. The output says `baseline: history
(store cache missing)`. With no such history line either, `no-drop` is not judged (listed; exit 4 only
when its layer is in `gates.require`).

**History** (`.coderefinery/history/<YYYY-MM>.jsonl`, committed, `merge=union`) is written only by
explicit actions: `measure … --record`, and the decision commands (which write `.coderefinery/decisions/`).
measure, assay and refine no longer append on every run. A line (schema 2):

```
{"schema":2,"at":"…","commit":"…","tree":"…","branch":"main","event":"record","tool":"v0.3.0",
 "project":"apps/web","suite":"dom","kind":"unit","layers":["results","coverage","footprints","mutants"],
 "metrics":{"coverage":81.2,"score":74.0,"crap_over":3,"dup_pairs":1,"tests":212,"seconds":41.3,"failed":0},
 "totals":{"functions":…,"crap_over":…,"dup_pairs":…,"score":…,"tests":…}}
```

`metrics` are the suite's own numbers (the per-call gate's); `totals` are the repo's, from the head
snapshot's view. `history` folds lines per (commit, tree) as today and shows a suite with
`--suite apps/web/dom`. Schema 1 lines stay readable (totals only; they cannot serve a per-suite `no-drop`).

### 11.5 Output

As built (`261dea9`): measure's table has `Project` and `Suite` columns and a `Carried into the snapshot`
line; assay prints the coverage line per CRAP table; refine's kills table has **no** `Suite` or `Project`
column and assay has **no** `Project` column or `--project` filter (not built: the suite shows in `@suite`
ids, in `Tests of suites without mutants` and in the cross-project advice); `store merge` prints the merged
suites, then the gates block; `export --json` has no `suites` section: each run of `sections.runs` carries
`module` (the project), `suite`, `runner` and `kind`, and each test row its `run`.

- **measure**: one block per call: `apps/web dom  vitest (pnpm exec)  kind unit  ran 12 of 212 (200 carried)
  results coverage footprints`, then the gates block (§11.3) with `--gate`.
- **assay**: a `Project` column when the snapshot has more than one project; a coverage line per table:
  `coverage: packages/core unit, apps/web unit, apps/web dom (e2e reported apart)`; `--project` filters rows
  (math unchanged).
- **refine**: the kills table gains `Suite` (and `Project` when > 1); levels use the suite's kind; cross-project
  footprint advice names both projects (§8.4); `only covered by e2e` when an e2e suite stored coverage.
- **store merge**: the merged gates block per (project, suite), then the repo totals and the deferred items' verdicts.
- **export --json**: `suites` (project, name, runner, kind, status) and each test row carries its suite.

## 12. E2E runs: what can be measured (design only)

Nothing in this section is built in this plan except what `--kind e2e` does (§12.6). An e2e suite is an
ordinary call with an opaque command today (`--kind e2e -- npx playwright test`), using the env contract
(§5.4).

### 12.1 Results

Playwright Test (`--reporter=junit`, `PLAYWRIGHT_JUNIT_OUTPUT_NAME`) and Cypress (Mocha reporters:
`--reporter junit` / `mocha-junit-reporter`) write JUnit: the user's command points them at
`$CODEREFINERY_RESULTS`. Value: e2e duration and flakiness (`--repeat`) in history, and e2e tests in
refine's tables. Cheap.

### 12.2 Client-side coverage

| source | per test? | how | cost and limits |
|---|---|---|---|
| Playwright V8 (`page.coverage.startJSCoverage`/`stopJSCoverage`) | yes: start/stop in a test fixture | V8 ranges → Istanbul via source maps (monocart-coverage-reports, or v8-to-istanbul as Vitest does); **Chromium only** | low runtime cost; needs source maps of the served bundle; branch arms only after AST-aware remapping, like Vitest's |
| Istanbul-instrumented build (`babel-plugin-istanbul`, `vite-plugin-istanbul`) read from `window.__coverage__` | yes: read and reset per test in `afterEach` | the same counters the JS footprint hook already diffs | every browser; needs an instrumented build of the app (a build flag the project adds); 10–30 % slower pages |
| Cypress `@cypress/code-coverage` | merged per run; per test with a custom `afterEach` reading `__coverage__` | Istanbul as above | as above |

### 12.3 Server-side coverage of the app under test

| server | whole run | per test |
|---|---|---|
| Node | `NODE_V8_COVERAGE=<dir>` (written at exit; the server must exit cleanly), `c8 report` | `v8.takeCoverage()` (Node ≥ 15.1 / 14.18) flushes counters on demand: a test-only endpoint or signal handler the project adds, called by a Playwright fixture after each test; diff consecutive dumps |
| Python | `coverage run` / `COVERAGE_PROCESS_START` for subprocess servers | dynamic contexts: `Coverage.current().switch_context(<test id>)` (coverage.py ≥ 5.0) from a middleware reading a test-id header the e2e fixture sends; contexts become footprints exactly as pytest-cov's do today |
| Go | `go build -cover` (Go ≥ 1.20) + `GOCOVERDIR` (written at exit) | `runtime/coverage.WriteCountersDir` + `ClearCounters` (Go ≥ 1.20, needs `-covermode=atomic`) behind a test-only endpoint |
| JVM | JaCoCo agent `output=file` | agent `output=tcpserver`, `jacococli dump --reset` after each test |
| Rust | `LLVM_PROFILE_FILE` on an instrumented binary | not practical (`__llvm_profile_write_file`/reset through FFI) |

All per-test server recipes need a hook in the app (an endpoint, a middleware, a signal) and sequential
tests (parallel e2e workers share one server and blur attribution; per-worker servers fix it at a cost).
That is why per-test e2e footprints are a later, opt-in feature.

### 12.4 What it adds

- **e2e-only coverage**: code no unit/integration suite runs but an e2e test does: the missing lower-level
  tests, by function (refine section `only covered by e2e`, advice). The highest-value e2e output.
- **Dead code**: functions no suite executes, e2e included, on a project whose e2e suite is representative:
  candidates for deletion (advice; listed with a caveat, since e2e never covers every path).
- **e2e tests whose every executed function is fully guarded below** (all their footprint's mutants killed
  by lower suites): candidates to trim from a slow e2e suite. Needs e2e footprints and mutants run by lower
  suites only (no e2e mutation).
- **CRAP**: e2e coverage is stored and shown apart and never lowers CRAP (decided, §13).

### 12.5 Mutation through e2e

Viable only as a narrow opt-in. Per site: rebuild or reload the app (client: Vite dev server HMR picks a
mutated file up in under a second; server: restart, 2–30 s), then run the covering e2e tests (5–30 s each).
Estimate with per-test footprints, 3 covering tests × 10 s + 5 s restart ≈ 35 s per site; without
footprints the whole e2e suite (3–20 min) per site. A 1,000-site project: ≈ 10 h narrowed, 2–14 days
whole; a pull request touching 20 sites: ≈ 12 min narrowed. Plus flakiness: an e2e failure must be
confirmed (re-run) before it counts as a kill, doubling the cost of kills. Not in this plan: `--kind e2e`
rejects `--mutants`. If wanted later, only on changed functions, with footprints, a canary per call and
`--repeat 2` confirmation.

### 12.6 Scope

| built in this plan (P4) | design only, later |
|---|---|
| `--kind e2e`: results stored; coverage the opaque command writes to `$CODEREFINERY_COVERAGE_DIR` stored, shown apart (`only covered by e2e`), never in CRAP or gaps; never mutated | client coverage collected by measure (V8 or Istanbul fixtures), server coverage hooks, per-test e2e footprints, a bundled Playwright fixture |
| docs: recipes for `NODE_V8_COVERAGE`, `coverage run`, `go build -cover`, JaCoCo agent inside the user's e2e command | e2e tests fully guarded below; e2e mutation on changed functions, opt-in |

## 13. Decisions (2026-11-10)

### 13.1 The decisions

The owner's interview of 2026-11-10. Where an older section of this or another doc disagrees, the docs change.

1. **The call.** `coderefinery measure [--project DIR] --suite NAME [--kind unit|integration|e2e] [--base
   REF] [--affected] [--gate [KEY=VALUE]] [--store PATH] [--record] [--per-test] [--mutants] -- <command>`.
   `--suite` and the command are always required, single-project repos included; a bare `measure` errors
   with guidance. `--project` is a dir, its name, default `.`, and the command runs from it. One suite per
   call. The command is never stored.
2. **No discovery.** Deleted: automatic suite and module discovery (marker files, `vitest list`, `jest
   --showConfig`, pytest ini and marker scanning, Go build-tag suites, failsafe detection) and the
   per-language default commands. The skill teaches agents to pick projects, suites and commands from the
   repo's setup. No workspace manifest graph (§6.2 lists what is still read, and why).
3. **Runner-aware wrapping.** measure recognises vitest, jest, mocha, node --test, pytest, go test,
   mvn/./mvnw, gradle/./gradlew, cargo test/nextest and kaocha, also behind npx, pnpm exec, yarn, bunx, uv
   run and poetry run, and appends its reporter, coverage, per-test footprint hook and test-selection flags.
   Anything else runs with the env contract (`$CODEREFINERY_RESULTS`, `$CODEREFINERY_COVERAGE_DIR`), no
   footprints, no trimming. Mutation workers re-run the same wrapped command, narrowed, in the same process;
   nothing is persisted.
4. **Repo-wide coverage**, always: every source file of the repo the suite executes. No `covers` config.
5. **`--affected`** trims to the tests whose baseline footprints touch changed lines, plus new and changed
   tests and tests with no footprint. Without it the full suite runs (how main builds a baseline). The
   new coverage is the baseline's with the selected tests' footprints replaced. A suite with no baseline
   footprints runs whole.
6. **`--kind`** declares the suite's test kind and overrides refine's per-file level inference; without it
   inference stays. `e2e`: coverage stored and shown apart, never lowers CRAP, never mutated. Named "kind"
   because "level 0/1/2" is data depth. The glossary's "level: suite" becomes "level 0: results and
   coverage".
7. **E2E collection** (client and server coverage, per-test e2e footprints, mutation through e2e) stays
   design only (§12).
8. **Test ids**: `@suite` is appended only when the same id occurs in two suites of the same project.
9. **Gates**, one concept replacing the ratchet's separate config and `diff`: one `gates` section with
   metric thresholds for coverage, CRAP, duplication and mutation score (`no-drop` with `tolerance`,
   `min`/`max`, `changed-lines`) and the finding ratchet (new fails; worsened warns; newly judged warns;
   first-judged findings fail only on changed lines), per-project and per-suite overrides, CLI
   `--gate KEY=VALUE`.
10. **`measure --base REF --gate`** judges its own (project, suite) and exits non-zero when a gate fails,
    with the existing exit codes. The `diff` command is removed.
11. **Cross-suite judgement**: the per-call gate defers a survivor when the baseline shows another suite
    covering that function; `coderefinery store merge a.db b.db … --into head.db [--base REF --gate]`
    merges parallel jobs' stores and judges the union (repo-wide totals, cross-suite kills). It also builds
    main's baseline from parallel jobs.
12. **`mutants.attribution: "own-project-first"`** (opt-in) skips re-running a dependent's suite on mutants
    the package's own suite already kills in the baseline; reinterpreted per call in §9.2.
13. **Store**: SQLite stays; DuckDB rejected (cgo breaks the `CGO_ENABLED=0` cross-compiled release). The
    path is configurable: `store.path`, `--store`, `CODEREFINERY_STORE`; locally gitignored; CI points
    `--store` at a store restored from its cache; only CI runs on the baseline branch write the baseline.
14. **No cache**: the suite runs whole; `no-drop` falls back to the latest baseline-branch history line;
    absolute and changed-lines gates work as usual; the output says `baseline: history (store cache missing)`.
15. **History** is written only on explicit actions: `measure … --record` and the decision commands. Today
    every measure, assay, refine and diff appends; that stops.
16. **CI**: a PR job per suite runs `measure --project P --suite S --base main --affected --gate -- <command>`;
    the main job runs the full suite or `--affected --base <previous main>`, then saves the store to the CI
    cache (the `--record` first planned here was dropped: CI never records history, §13.3 G6); matrix CI runs one job per (project, suite) then `store merge … --gate`
    (product-direction §13).

What survives of the 2026-11-09 questions: "suite" means a named set of tests (Q1); `@suite` only on
collision (Q2); complete attribution by default with an opt-in (Q3, now `own-project-first` per call); e2e
coverage apart (Q4); `-coverpkg` at every level (Q9, built in P0). Superseded: Q5 (each call mutates with
its own suite; `--kind e2e` never), Q6 (per-project gates are `gates.projects`), Q7 and Q10 (no
discovery), Q8 (browser suites are the user's call).

### 13.2 Trade-offs and gaps the owner should know

- **G1. Nothing lists tests no call ran.** The "Not run by any suite" safety net (deselected markers,
  `testpaths`, build tags, failsafe ITs) belonged to discovery and is gone. A forgotten integration suite
  is invisible again (D1, E1, F1's failure mode), now by the user's omission. Cheap partial check, if
  wanted: refine lists test files (`discover.IsTestFile`) no stored suite's results name, as advice.
  **Now:** built in P7 as "Not run by any suite" in assay, refine and `store merge` (§13.3, §13.11).
- **G2. Reuse without a graph** (§6.3) folds the files the stored run covered. A file the suite loads but
  never executes does not re-run it; `measure.inputs` and `impact.full-run-on` must cover build files.
  The command's sha256 is in the run key (the command text is not stored), so a changed command is a new run.
- **G3. Deferral is extended** beyond survivors to uncovered changed lines (`coverage.changed-lines`): a
  changed core function covered only by web's tests would otherwise fail core's own call. Confirm.
  **Now:** confirmed (§13.3) and built; changed lines themselves are deferred since `261dea9` (§13.11).
- **G4. Per-call metrics are the suite's own numbers.** An internal package covered mainly by its
  dependents fails a per-call `coverage.min` on its own suite. Set a per-project or per-suite override,
  or put those gates on the merge only. Repo-wide and per-project union numbers exist only after `store merge`.
- **G5. A pipeline without `store merge` never judges deferred items.** A single job that runs its suites
  one after another into one store can run `store merge --into <that store> --base REF --gate` with no
  inputs to judge it; otherwise deferred survivors pass silently (listed only).
- **G6. History in CI must be committed by someone.** `--record` appends to the checkout's
  `.coderefinery/history/`; for the no-cache fallback to work the line must reach the base branch, so the
  main job commits and pushes it (a bot commit, `[skip ci]`), which branch protection may forbid. In a
  matrix, parallel jobs cannot each push: the proposal is `store merge … --record`, writing one line per
  merged suite. That is an explicit action beyond the two named in decision 15. Confirm.
  **Now:** rejected (§13.3): CI never records; `store merge` has no `--record`.
- **G7. Without a baseline the finding ratchet sees every finding as first-judged**, so only findings on
  changed lines fail (derived from decision 9). The old `diff` instead measured the base in a temporary
  worktree; that path is deleted with `diff`, so a fork's pull request is judged less strictly than before.
- **G8. `own-project-first` saves little on pull requests**: changed functions always run, because the
  owner's suite runs in a parallel job and the baseline has no verdict on new mutants. Its savings are on
  main and on unchanged carried sites.
- **G9. `cargo test`** is wrapped as `cargo llvm-cov nextest` (no stable JUnit otherwise): doctests do not
  run in that call. A doctest suite stays an opaque command.
- **G10. `--kind` has no `api`.** design-tests §4's inferred level `api` stays for undeclared suites; a
  declared kind applies to every test of the call, so a mixed suite should not declare one.
- **G11. JaCoCo method counters across parallel suites** (§8.2) need every suite's exec file in one place
  for an exact union; after `store merge` the Java CRAP of a method covered by two suites is approximate.
- **G12. Bundles.** `measure --base-bundle` and `diff`'s base checkout are deleted; the store at `--store`
  is the baseline. `export --bundle` stays (one snapshot, gzipped) for repos that move a file rather than
  cache a whole store; whether `store merge` should accept bundles as inputs is open.
  **Now:** `--base-bundle` and diff are deleted (R3); `store merge` accepts gzipped bundles, by path or URL
  (P7); a bundle gunzipped is a store for `--store`.
- **G13. `--root` default stays the working directory.** Running a call from inside `apps/web` with the
  default root puts `.coderefinery/` there; the skill says to run from the repo root (or pass `--root`).
- **G14. A single-project repo now needs one more argument** on every call (`--suite test -- <command>`), and
  every caller changes at once: the oracle harness, the e2e tests, bench, this repo's CI and the skill (§14).

### 13.3 Owner answers on the gaps (2026-11-11)

- **G1: yes, an advisory list.**
  - `assay`, `refine` and `store merge` list test files (`discover.IsTestFile`) that no stored suite's results name, under "Not run by any suite".
  - It is advice only: it never gates and never changes an exit code. It uses no command discovery.
- **G3: yes, defer.**
  - A changed line that the call's own suite leaves uncovered is deferred when the baseline shows another suite covering it: "deferred: covered by apps/web unit in the baseline". The call does not fail.
  - `store merge … --gate` judges the union, exactly as for cross-suite survivors.
- **G6: the user commits history locally.**
  - CI never writes or pushes history: no bot commits, and no `store merge --record`.
  - `--record` is a local action. The user runs it, typically on the baseline branch after a full run, and commits the line with their own change.
  - The no-cache fallback uses whatever history the repo has committed; when there is none, the `no-drop` gates are not judged and say so.
  - Decision 15 stands as written: history is written only by `--record` and decisions.
- **G7: accepted.**
  - With no baseline store, the suite runs whole and the `no-drop` gates fall back to committed history. The finding ratchet fails only findings on changed lines.
  - No `--rebuild-base`: the old base checkout goes with `diff`.

### 13.4 Executable lines, unloaded files and ignore pragmas (2026-11-11)

What counts as a line of code is decided by the coverage tool, never guessed. Each `cov` row keeps `exec` (the lines the tool reports as holding code) and `hit`. Comments, blank lines and braces are in neither set, so they never count as covered or uncovered.
- **Changed-lines gate.** The denominator is the changed lines ∩ `exec`, so a changed comment does not count.
- **CRAP.** Function spans come from our parsers, with the coverage inside each function.
- **Mutation sites.** These are code tokens only.

Owner answers:
- **Unloaded files always count, at 0%.**
  - The wrapper always adds each runner's include-all flags, so every source file of the runner's language is in the denominator. Baseline and head therefore count the same files, and a `no-drop` gate cannot move just because a file was loaded or not. The flags are: Vitest `coverage.include` (also needed for Vitest 4's "never loaded = 0%"), Jest `collectCoverageFrom`, one `--cov` per source root, `-coverpkg=./...`, JaCoCo over the class dirs, and llvm-cov over the workspace crates.
  - A source file the tool still omits gets its executable lines from our own parser (statement nodes inside function and module bodies), stored with `hit` empty, the row marked `parsed` (schema 9) and a note. These lines also form the `exec` set the changed-lines gate uses for such a file.
  - Test files, generated files and excluded globs never count.
- **One set of executable lines per file version (2026-12-22).** A file version's `exec` is the same whichever suite reports it and whichever tree measured it:
  - The tools' lines are authoritative: every reader (assay's CRAP, refine's gaps, the union of `stats` and `store merge --gate`, a suite's own numbers and its per-call gates) reads a `parsed` row's lines only when no suite's tool reported that file version (`store.ExecOf`, `store.ToolExec`). A tool's lines and the parser's are never OR'ed: the parser's would add every line the tool does not count.
  - Rust lines are llvm-cov's own (`DA` of `llvm-cov export -format=lcov`: a line where a counted region starts or into which one wraps, read off the file's segments), never every line a region spans. A stale binary's records are not read: `cargo llvm-cov report` maps every instrumented binary left in the target dir, and one built from another version of a source (an earlier tree, another feature set) adds that version's regions at that version's lines with no count (pdfxray: 311 lines of a 243-line file, the old version's lines OR'ed in). A crate instance the run executed is current; another one is read in a file only where each of its functions starts where a run instance's does or the current source holds a function (`coverage.ReadLlvmUnits`). A binary the run did not execute but built from the current source still counts, with no hit, as before.
  - Test-only code is out of every denominator, on the tool and the parser path alike: a Rust file's `#[cfg(test)]` items, test functions and `mod tests` (`testcode.RustTestCode`), which crap does not score either. Go's `_test.go`, Python test modules and JS test files are test files, skipped whole.
  - Go lines are the lines the profile's blocks' statements start on (`coverage.GoBlockLines`), not every line a block spans (its blank and comment lines, its closing braces).
- **Ignore pragmas are honoured, shown and gated.**
  - Lines the tool drops because of `# pragma: no cover`, `/* istanbul ignore … */`, `/* v8 ignore … */`, `/* c8 ignore … */` or `//go:build ignore`-style exclusions leave the denominator, as the tool says.
  - measure reports how many lines each suite has ignored, both in total and per file.
  - An ignore pragma added on a changed line is a finding, `coverage-ignore:<file>:<line>`, under `gates.findings.coverage-ignore`. The default is warn, and it can be set to fail. Code cannot pass a coverage gate silently by being marked ignored.
  - Detecting a pragma needs the token per language, read from the source with our own parsers. It does not depend on the tool.

### 13.5 Day 0 as built (2026-11-11): resolutions of the spec

Day 0 is merged. Where this doc was silent or inconsistent, the code decided as follows. These answers are binding for later phases, and all still hold at `261dea9` unless marked.

**Recognising the command**
- `runner.Invocation{Runner, Argv, Root, Dir, Results, CoverageDir}` is the recognised call. A family that has no plan gets the env contract (`runner.Contract`). (Day 0's `Wrap` method and `runner.Register` gave way to P2's family plans in `internal/measure`, §13.7.)
- `$CODEREFINERY_TESTS` holds the selected canonical test ids, one per line. It is set only when the call narrows the run, and it is advisory: a command that ignores it runs whole.
- Leading `K=V` assignments move into the environment and show in `Prefix` (`jest (behind CI=1)`).
- `./mvnw` and `./gradlew` are the runners `mvn` and `gradle`, with an empty prefix.
- Runner names are stored exactly as typed: `vitest`, `jest`, `mocha`, `node --test`, `pytest`, `go test`, `mvn`, `gradle`, `cargo test`, `cargo nextest`, `kaocha`. An unrecognised command is stored as `command`.

**Configuration**
- `mutants.attribution` is a top-level key only, for now.
- `gates.duplication` has `no-drop`, `tolerance` and `max`, as design-cli §2.8 says. The §11 list was short.
- `--gate K=V` takes the next argument only when it contains `=` and does not start with `-`.
- **Store paths.** `--store` and `CODEREFINERY_STORE` are relative to the working directory; `store.path` is relative to the root. History, decisions and work files always stay under the root.
- `--project` is cleaned (`./apps/web/` becomes `apps/web`).

**Store**
- The run key holds the suite name and the command's sha256 in the run's options (written since P2).
- GC removes suites that have no runs left.

### 13.6 P1 as built (2026-11-11), and what P2 took over

P1 wrapped each family: JS (vitest, jest, mocha, node --test), Python (pytest), JVM (mvn, gradle), Go and Clojure (go test, kaocha), and Rust (cargo test, nextest). The old default-command path it shared builders with was deleted in R1.

**One argv per call was too narrow.** Every family hit the same limit of Day 0's `WrapFunc(inv, level, sel) (argv, env)`: no error, no set-up, no steps after the run, one argv. So P2 made the runner contract a family plan (built; §13.7):

- **Check.** It finds the tools and plugins, and on failure exits 2 with the install hint. The hint builders exist today: `NodePluginHint`, `KaochaReporter`, `rustToolsHint`, and the pytest and coverage probes.
- **Prepare.** It writes generated files (configs, wrappers, init scripts, plugins) and clears stale outputs (Go `tests/*.prof` and `coverage.out`). This used to be a side effect inside Wrap.
- **Steps.** One or more argv, each with its own env and stdout sink:
  - Vitest per-test on coverage-v8 is two runs, a coverage run and a hook run (`footprintRun(inv)`), then the converter;
  - `go test -json` writes results to stdout, which goes to `Results`.
- **Collect.** It runs after the steps:
  - Maven and Gradle copy every module's Surefire, Failsafe and Gradle report and every `jacoco.xml`;
  - JS collector fallback reruns;
  - Rust results are rebased from the project dir onto the repo root.

**Behaviour the code already has, and the doc now allows:**
- **The user's `--config` value is replaced** (Vitest, Jest) by a generated config that imports the user's. Arguments are otherwise only appended.
- **Some flags are inserted, not appended.** Node options go right after `node`. Jest's `--ci` goes before the selected files. Maven's `jacoco:prepare-agent` goes before the first goal, because an agent added after the tests is never used.
- **A selection may widen rather than narrow.**
  - A user `-run` is replaced.
  - Kaocha `--focus` and Vitest positionals union with the user's filters.
  - Mocha and node --test without per-file selection run whole.
  - Running more tests than selected is always safe.
- **Rust adds no `--workspace`.** The user's `-p` decides which crates run. Coverage is one `cargo llvm-cov nextest … --json` command, so there is no lcov outside per-test runs. `cargo test` without coverage runs plain `cargo nextest run`.
- **The Python wrap asks pytest-cov only for what its version has**: the JSON report from 4.1 (before, `coverage json` writes it), `--cov-context` from 2.8; coverage.py < 5 has no JSON report at all (coverage missing). The python-footprints CI job's version matrix runs them. Selection works at every level, and ids assume pytest's rootdir is the project dir.
- **Maven selection** goes to `-Dtest=` for Surefire and `-Dit.test=` for Failsafe names (`IT*`, `*IT`, `*ITCase`). A side with no selected tests runs nothing.
- **Gradle test tasks** are `test`, names ending in `Test`, and `check`/`build` (meaning `test`). Gradle and kaocha are tested by argv only (not installed here).

**P1's open items, all closed:**
- **Recognition** of node options that take a value (`node --import tsx --test`): fixed (`runner.Recognise` skips the value of `--import`, `-r`, `--require`, `--loader`, ...).
- **B1', runner configs not counted as sources:** built in P5/P6 (`discover.IsToolConfig`, §13.10), with the oracle deviation listed.
- **monorepo-python README:** the calls run from the project dir (`--project api -- python -m pytest -c pytest-integration.ini`).
- **Raw dirs:** one dir per call, `.coderefinery/work/raw/<lang>/<project slug>/<suite>/` (`typescript/packages__core/unit`); generated files beside the results, `CoverageDir` separate (Vitest empties its reports dir).
- **Cross-project coverage:** built in P3 (§13.9).

### 13.7 P2 as built (2026-11-12)

The call model is live. `measure` needs `--suite` and a command, `--test-command` is gone, and every caller (the oracle with `harness/suites.txt`, e2e tests, bench with `bench/calls.txt`, ci.yml) passes calls. The oracle is unchanged: 92 cases, 81 PASS, 11 DEVIATION, 0 FAIL.

**Shape of the code**
- The family plan lives in `internal/measure`, next to its readers, not in `internal/runner`. Each runner family is a function from (invocation, level, selection) to a `*Plan`, in four stages:
  - **Check:** probing tools only;
  - **Prepare:** writing files and clearing stale outputs;
  - **Steps:** each with its own env and stdout sink;
  - **Collect.**
  `internal/runner` keeps recognition, the invocation, the env contract, splitting off `K=V` assignments, and the command hash.

**Run identity, reuse and carry**
- **The run key** is the suite id. The run options hold the suite name and the command's sha256: the launcher prefix is dropped and `K=V` assignments are sorted first, so `npx vitest run` and `pnpm exec vitest run` are the same command.
- **The input hash** has two halves:
  - **files:** the project dir, `measure.inputs`, the family's lockfiles and manifests, and every repo file the stored run's results or coverage named;
  - **tool:** language, runner, toolchain and command sha.
- **Carry.** With `--base`, the baseline snapshot's other suites are carried. Without it, another suite's newest run is carried only when its files half still matches. A toolchain change is caught on that suite's own next call.
- **A changed command** unlinks the suite's old run from the head, and GC removes it. Switching back to the old command re-runs the suite.
- **`@suite`** is decided at read time, from the snapshot's results runs, and applied in export and refine. Stored keys never change.

**Per-family behaviour**
- **pytest** probes the interpreter the command uses: `X -m pytest` gives X; `uv run` and `poetry run` give their python; a `pytest` script gives its shebang.
  - Without pytest-cov it falls back to `coverage run`.
  - A per-test run, and any coverage run before pytest-cov 4.1, adds `coverage json --show-contexts`.
- **Mutation workers** drop Maven's `-Dmaven.test.failure.ignore=true`, because a verdict reads the exit code.
- **Kaocha** is recognised as `kaocha` or `bin/kaocha` only. `clojure -M:test` is opaque.

**What P2 left, and where it stands at `261dea9`**
- `--renders` stores its run under the suite, but it still runs its own Vitest or Jest command from the project dir, not the call's: **not built**.
- **Mutation sites** in other projects: built in P3 (`siteFiles`); positionals narrow them.
- **The old module path** (`legacyMeasure`, `diffpath.go`): deleted in R1 and R3.
- **CI on main** measures one call, the root suite `go test ./...` (`--project . --suite test`), into a store gunzipped from the previous main bundle, so `--mutants` only mutates changed functions. Pull requests gate with `measure --base origin/<base> --affected --gate` since R3 (§13.11). The fixtures', harness's and bench's nested Go modules are not measured in CI.

### 13.8 R1 as built (2026-11-12)

Discovery and the language plans are deleted: 5,503 lines out and 1,300 in, across 101 files.
- The language registry, the `ModuleOf`s, the default commands, `--changed`, `measure.test-command` (now exits 1 with a hint) and the old attribution are gone.
- `plan_*.go` now hold only readers and toolchain/input helpers for the families.
- Without a call, `measure.Run` returns the call guidance.

**diff's module path** (`internal/measure/diffpath.go`: `RunDiff`, `diffModules`, `diffCommand`) survived R1 only because diff never has a command (commands are never stored). R3 deleted it with `Options.BaseFrom`, `Options.BaseBundle` and the module `InputHash` (§13.11). `impact.go`'s selection and carry became P6's `--affected`.

**Other effects:**
- assay lists "not measured (no suite covers it)" files, with the measure-call hint. The `unmeasured` and `cannot` sections of measure's `--json` are gone (the README dropped them in P8).
- Go mutants run the call's command (`go test ./...`), so tests in other packages kill too. The oracle already lists this.
- The JS families narrow by whole files; test-name narrowing is **not built**.
- `TestImpactSelectionIsEquivalentToAFullRun` and `impact_chain_e2e_test.go` were deleted here; P6 rebuilt the selection's tests on calls (`affected_e2e_test.go`).

### 13.9 P3, P4 and R2 as built, and owner answers (2026-11-12)

**What is merged** (`e0e704a`):
- Coverage is read as a union over the snapshot's non-e2e suites. `FillUnloaded` is called once per call.
- Pragmas are counted. A pragma added on a changed line is a `coverage-ignore` finding of the gates (`gates.findings.coverage-ignore`, warn by default, P5).
- Cross-project mutation sites are `siteFiles`, which also serves `--mutants --plan`.
- `--kind`: e2e coverage is kept apart, and e2e tests are left out of the kill matrix.
- refine's "tested by dependents only" advice names the suites that run the function body.
- History is written only with `--record`, as schema 2 lines per suite. A `judged_layer` table records which layers were judged.

**Per-language results:**
- Go `-coverpkg` names the modules built from the working tree (go.work `use`, local `replace`), not every `go.mod`.
- A Rust run first runs `cargo llvm-cov clean --profraw-only`.
- Maven covers the whole reactor, and its workers run `-pl <owner> -am`.
- Python workers get the worker's source roots on `PYTHONPATH`.
- JS workers relink workspace packages.

**Owner answers:**
- **Jest across packages: accept it, and guide it in the skill.** Jest only instruments files under its working directory. A monorepo Jest suite runs from the workspace root with `--selectProjects` (`measure --suite web-unit -- npx jest --selectProjects web`). measure prints `jest covers only files under <dir>: run it from the workspace root with --selectProjects to cover other projects` when a Jest call runs from a package dir (P5/P6). There is no `--cwd` flag. The skill says so (P8).
- **Runner configs are not source.** vitest, jest, playwright, cypress, babel, eslint, prettier, webpack, vite, rollup, tsup and similar config files are never filled at 0%, CRAP-scored or mutated. The oracle values this moves on the typescript and react fixtures are listed as a deviation.
- **The kills table judges only suites that ran mutants.** Tests of a suite with no mutants run in the snapshot are "not judged" and listed apart with the call to run. They are never zero-kill or shadowed.

**Known limits, accepted for now:**
- The engine has no `return x` → `return y` operator, so "clamp's high arm is killed only by the dependent" cannot be shown; only the `to_cents` fact is reproducible.
- Python CRAP counts the `def` line, which runs on import, while refine judges body lines.
- Not built (still so at `261dea9`; the status table at the top lists them):
  - the assay `Project` column and refine's `Suite`/`Project` kill columns (§11.5);
  - exact merged JaCoCo method counters (the suite with the most covered instructions is used, marked `~`);
  - JaCoCo XML (and Istanbul JSON) for opaque commands;
  - `$CODEREFINERY_COVERAGE_DIR` for opaque mutation workers.
- Python footprint targets are direct calls only. Maven results are collected under the project dir only.

### 13.10 P5, P6 and the follow-ups as built (2026-11-12)

**What is merged** (`6a1449b`):
- `measure --base REF --gate` judges its own (project, suite). `internal/gate` holds the ratchet (moved from `internal/diff`), the metric gates, the overrides (suite > project > top; any non-project `--gate` key beats every level), deferral, the no-cache history fallback, and exit codes in the order 2 > 3 > 4.
- `measure --base REF --affected` selects tests per suite across projects.
- Runner configs are not source: one list, `discover.IsToolConfig` / `ToolConfigGlobs`, serves the walk, the coverage exclude and `--affected`.
- The kills table judges only the suites that ran mutants.
- The Jest note is printed.
- The CI ratchet job still ran `diff` here; R3 moved it to `measure --base --affected --gate` (§13.11).

**The baseline is picked once per call**, in `runCall`. It is the merge base's snapshot, otherwise the newest ancestor of the merge base (printed "ancestor of the merge base Y"), otherwise history. Selection, carry, the gate and GC all use it.

**Choices the code made, for the docs:**
- **Flags.** `--base` without `--gate` only selects and carries. `--gate` needs `--base`.
- **Gate scope.** Metrics count the project's files, except the mutation score, which covers the suite's whole mutants run. Deferral is decided per function, and there is none without a baseline snapshot. A baseline that was never assayed has no findings, so everything is first-judged.
- **Newly judged findings.** `gates.findings.newly-judged` defaults to warn and may be set to fail.
- **Record lines.** Coverage counts the project's files, and score is killed/(killed+survived). `crap_over` and `dup_pairs` appear only if assay ran first.
- **Comparing on main.** `--base main` while on main compares the head with its own snapshot.
- **The first comparison after this merge.** Baselines made before it counted `vitest.config.*` at 0%, so the first no-drop sees coverage rise. Tests of unmutated suites that were zero-kill or shadowed show as fixed once.
- **What `--affected` counts as a change.**
  - A root `measure.inputs` or `impact.full-run-on` file runs every suite whole.
  - A dir counts as named by a suite when it holds a file the suite executed.
  - A baseline with footprints raises the call to `--per-test`.
  - A test whose status changed counts as changed for mutant carry.
  - A changed tool config runs the suite whole.
- **Known gaps** (still open at `261dea9`):
  - A new test file of another suite in the same Vitest project, as the only selection, gives "No test files found".
  - No test-name narrowing for JS.
  - go, Maven and cargo run whole when a test file changes.
  - After an `--affected` call, refine can report never-taken arms that only a carried suite covered; running every suite, or `store merge`, resolves it.
- **Deferral of changed lines** was fixed after P7 (§13.11): a survivor or uncovered line on a line the change edited was never deferred before `261dea9`.

### 13.11 R3, P7 and the gate fixes as built (2026-11-13 to 2026-11-15)

**R3: `diff` removed** (`0fa237e`, `5c9d614`, `031c95f`).
- `coderefinery diff` is an unknown command (exit 1, no alias). Deleted with it: `internal/cli/diff.go`,
  `internal/diff` (the base checkout, the bundle path, the cache key, its history line,
  `LinkDependencies`), measure's module path (`diffpath.go`, `Options.BaseFrom` / `BaseBundle`,
  `--base-bundle`, the module `InputHash`), `store.Base` / `store.BaseStore` work dirs and every
  `job.call == nil` branch: each job is a call.
- Config `diff` and `diff.base` exit 1 naming `coderefinery measure --base REF --gate`, as `ratchet.*`
  and `gate.require` name `gates.findings.worsened` and `gates.require`.
- This repository's CI `ratchet` job: main measures its one suite (`--project . --suite test -- go test
  ./...`, `--per-test`, `--mutants` when the previous main bundle exists) into a store gunzipped from that
  bundle, assays and refines with `--report-only`, and exports the bundle to R2 as before. A pull request
  gunzips the bundle of its merge base (else `main/latest` when it is an ancestor) into its store and runs
  `measure --store $STORE --base origin/<base> --affected --gate`, adding `--mutants` when a baseline was
  restored; the exit is the job's. Without a bundle (a fork, an evicted key) the suite runs whole and
  `no-drop` falls back to committed history. Pull requests never upload. A bundle (one snapshot's store,
  gzipped) is the baseline store as is: no import command is needed.

**P7: `store merge`, "Not run by any suite", own-project-first** (`7f996a7`, `d0d99d6`, `eb175a6`,
`01466fa`, merged in `f303231`).
- `coderefinery store merge [STORE ...] --into STORE [--base REF --gate [KEY=VALUE]]`:
  - each (project, suite) is taken from the store that measured it (the others carried it from the
    baseline); when two stores measured it, the newest run wins, with a note;
  - stores of different commits, or of a commit the checkout is not at, are refused;
  - an absent `--into` starts as a copy of the first input, so the baseline the jobs restored comes with
    it; a gzipped bundle (`export --bundle`, by path or URL) is an input too (`export.ReadBundle`, deleted
    in R3, came back for this);
  - with no input, `--into`'s own head is judged: one job's calls in one store (G5);
  - `--gate` judges the union (`gate.JudgeUnion`): each project's coverage, mutation score (a site killed
    when any suite killed it), CRAP and duplicates over all its suites, then the repository's; the finding
    ratchet over the union, with no deferral; each item a call deferred, with its verdict (killed or
    covered by which suite, or by none). Exit 2 when a merged suite failed, then 3, then 4;
  - it writes no history (§13.3 G6) and lists the test files no merged suite ran.
- `store.Tx.CopyRun` copies a run between stores (unit ordinals remapped by collector id) or links one the
  target already holds; `Tx.UnlinkSnapshot` empties a snapshot for the merge to rebuild.
- **"Not run by any suite"** (§13.3 G1): assay, refine and `store merge` list the test files
  (`discover.IsTestFile`) no results run of the snapshot names, with the measure-call hint, under that
  title and the `not_run` JSON section. Advice only: never gates, never changes an exit code.
- **`mutants.attribution: own-project-first`** (§9.2), per call: with `--base` and a baseline snapshot,
  a call's mutants run skips the sites of another project's functions the baseline's own suite of that
  project kills, when the function's form is unchanged since; they keep that outcome, killers included
  (carried), and the run's note says `own-project-first: N site(s) other projects' own suites kill in the
  baseline kept their outcome, not re-run`. Sites in changed functions run. The attribution is part of the
  mutants run's key. refine credits a test only with its own project's mutants under it; a test whose only
  kills are another project's is listed apart (`Tests judged only across projects`), and the kills section
  says that unique, shadowed and levels across projects are judged only under `complete`. Still a
  top-level key only (§13.5).

**Gate fixes** (`261dea9`).
- `@suite` is stripped exactly (` @<suite>`, with its space) when a test id is matched to a suite's tests,
  so a colliding test's zero-kill and shadowed findings are judged in its suite's call.
- Deferral covers changed lines: a survivor or an uncovered line on a line the change edited is deferred
  when the baseline shows another suite covering that function (`change.File.MapSpan` maps the baseline's
  lines to their hunk's new lines). Before, only lines the change left untouched were deferred.

**Seen while documenting (P8, on a git copy of `fixtures/monorepo-js`, not fixed):** `price.test.js` runs
in web's `unit` and `dom` suites, so its two ids (`@unit`, `@dom`) kill the same mutants and one shadows
the other. Which one is in the covering set is a tie broken by duration, so it can flip between runs: a
pull request that touched only `packages/core` got `1 new` shadowed finding (`... @unit`) and `1 fixed`
(`... @dom`) from web's unit call and from `store merge --gate`, exit 3. The help texts also still say
"each module" (`coderefinery --help`: "measure  run each module's tests once"; measure's exit line "other
modules are still stored"), the top-level help's global flags omit `--store`, and the not-judged hints
name `coderefinery measure --mutants` without `--suite` or the command.

### 13.12 Mutation scope: a call mutates its own project (2026-12-22)

**Decision (owner).** A call mutates only the files under its `--project` dir by default. pdfxray's `cli`
unit suite, 2 tests, mutated 1,869 sites across other crates in 25 minutes: the covered-everywhere sites
of §9.1 cost more than they told.
- `mutants.scope: "project" | "covered"` (default `project`), per project as
  `projects.<dir>.mutants.scope` (beats the top level, as `mutants.engine` does), and
  `measure --mutants-scope project|covered` (beats both). `covered` is §9.1's behaviour before this.
- The root project (`--project .`) covers the whole repo, as before.
- Positionals narrow within the scope; one outside the project brings in the covered files under it
  whatever the scope: an explicit path wins.
- The run note: under `project`, `mutants: 1,869 covered sites outside crates/cli skipped (crates/raw
  900, crates/core 665, crates/render 304): pass --mutants-scope covered to mutate them too`; under
  `covered`, the note of `21bcf29` (`mutants: 1,934 sites, 1,869 outside crates/cli (...): pass crates/cli
  to mutate this project's files only`).
  `--plan` prints `mutant scope: project: crates/cli's files; ...` above the sites.
- The mutants run's key holds `"scope":"project"`; a `covered` run has none, as every run before.

**What depended on cross-project sites:**
- **refine.** "Tested by dependents only" reads coverage, which every scope stores whole: unchanged. A
  test of a project-scoped suite that kills nothing in its project but runs another project's code
  (its footprint, else its suite's coverage) is not judged: listed under "Tests judged only within
  their project" with the `--mutants-scope covered` call, never zero-kill. The kills and footprints
  sections say that unique, shadowed, levels, re-tested dependency and only guard across projects are
  judged only when the suite is measured with `--mutants-scope covered`.
- **Deferral and `store merge`.** A survivor is deferred only to a suite that can kill it: one of its own
  project, or one whose baseline mutants run (else its project's config) is `covered`. Uncovered changed
  lines still defer to any covering suite. The union still credits cross-suite kills; under `project`
  they come from the suites of the site's own project.
- **own-project-first** only acts when a call mutates other projects' sites: under `covered`, or with a
  positional outside the project.
- **Tests.** The monorepo e2e tests that show a dependent's call killing an internal package's mutant
  (`TestCoreMutantIsKilledByTheDependentsTestOnMonorepo*`, `TestCrossProjectFactsOnMonorepoGo`,
  own-project-first, the engine per project) pass `--mutants-scope covered` or set it in their config;
  the deferral tests set `projects.<dependent>.mutants.scope: "covered"`.

## 14. Implementation plan

P0 is merged: B2 (`a76b5c2`, non-zero runner exit = failed), C1 (`4bd3603`, Jest per-project ignores), E2
(`2f2501e`, Go `-coverpkg` at level 0), Python `.venv` walk-up (`124f56c`). B2, C1 and E2 stay useful. The
`.venv` walk-up (`testplan.ProjectInterpreter(dir, root)`) only served the default Python command and is
deleted in R1. Nothing of the old P1–P7 (manifest readers, suite discovery, `internal/workspace`) was built.

Rules for every phase: one owner sub-agent (Sonnet or Opus), a worktree, and green on all four gates before
merge: `make ci`, `harness/run.sh check`, `sh tests/launcher_test.sh`, `.local/go/bin/deadcode -test ./...`
(no new dead code; anything a phase replaces is deleted in it). Tests follow the repo rule: fluent
expectations on named rows and keys, plus a smoke run of the binary on the fixture. Docs, skill and site
wording change only in P8. Before deleting a symbol, the phase re-greps it (the lists below were checked
on 2026-11-10 at `ef48dab`).

New permanent fixtures (tiny, git-initialised by the e2e helpers; JS ones installed by `fixtures/setup.sh`
with `npm ci`, **npm workspaces**, so root `node_modules/@m/core` is a real workspace link). Each fixture's
calls live beside its tests, not in the fixture:

| fixture | content |
|---|---|
| `fixtures/monorepo-js` | `packages/core` (`clamp`, `round2`), `apps/web` (`price` using core), Vitest 3.2.7; web with `test.projects` unit (node) + dom (jsdom) and a shared test file |
| `fixtures/monorepo-jest` | exists (P0): Jest `projects` unit + integration, a project-only ignore pattern |
| `fixtures/monorepo-python` | uv workspace `core`, `api`; root `.venv` link; api with markers and `pytest-integration.ini` |
| `fixtures/monorepo-go` | `go.work` with `lib`, `svc`; an `integration` build tag |
| `fixtures/monorepo-java` | Maven reactor `core`, `app`; surefire + failsafe |
| `fixtures/monorepo-rust` | Cargo workspace `core_lib`, `app` with `tests/`; one killable cross-crate mutant |

**Day 0 (one owner, freezes the interfaces; done, §13.5).** `internal/runner` types (`Runner{Name, Lang, Prefix}`,
`Recognise(argv) (Runner, bool)`, `Wrap(level, selection) (argv, env)`); `measure.Call{Project, Suite,
Kind, Command, Base, Affected, Gate, Record}`; `005_suites.sql` and store API (`Tx.Suite`, `RunKey.Suite`);
config keys `gates` (parsed and validated, unused yet), `mutants.attribution`, `store.path`; `--store` /
`CODEREFINERY_STORE` resolution, built whole (small and self-contained). The new measure flags parse but
the old path still runs when `--suite` is absent, so every caller stays green. Tests: migration N-1→N,
old bundle reads one suite `test`, config validation, `TestStorePathPrecedence`.

| phase | scope | deletes (confirmed in code) | done when (new tests) | needs | status |
|---|---|---|---|---|---|
| **P1 runner wrapping** (one sub-agent per family: JS, Python, Go, JVM, Rust, Clojure) | recognition and prefixes (§5.1); per-runner appends (§5.2) built from today's reporters, coverage and collectors (`internal/testrun` reporters, `internal/measure/plan_*.go`); opaque env contract (§5.4); Gradle results of every named test task (F2); runner configs not sources (B1') | – (P1 adds; R1 deletes) | `TestRecognisesVitestBehindPnpmExec`, `TestRecognisesPytestBehindUvRun`, `TestUnrecognisedCommandGetsTheEnvContract`, `TestWrappedPytestKeepsTheUsersMarkers`, `TestGradleReadsEveryNamedTestTask`, `TestCargoTestRunsAsNextest` | Day 0 | done (§13.6) |
| **P2 the call model** | `--suite` and `--` required, bare measure errors (§4.3); `--project`; runs keyed by (project, suite); the head snapshot carries the base's other suites (§6.1); reuse key (§6.3); `@suite` on read (§7); `--plan` output; mutate always gets the call's wrapped command. **Every caller in the same phase**: `harness/cmd/oracle/store.go` `storeSteps` gets a per-fixture (suite, command) table (new `harness/suites.txt`); `cmd/coderefinery` e2e helpers; `bench/cmd/bench` per-repo commands; `.github/workflows/ci.yml` measure steps | the flag `--test-command` (`internal/cli/measure.go`), `TestCommand` in `measure.Options` (`measure.go`) | `TestBareMeasureExitsOneWithGuidance`, `TestCallStoresRunsUnderProjectAndSuite`, `TestSharedTestFileGetsOneIdPerSuite`, `TestADependentSuiteReRunsWhenAFileItCoveredChanged` (A2), `TestHeadSnapshotCarriesTheOtherSuites`; oracle values unchanged (81 PASS / 11 DEVIATION, as main before P2) | P1 | done (§13.7) |
| **R1 refactor: delete discovery and default commands** | measure no longer groups files into modules or builds a command | `internal/measure/modules.go`: `moduleOf`, `placeOf`, `group`, `addSources`, `changedModules`, `Unmeasurable` (and its use in `internal/assay/crap.go:181`, replaced by "no suite covers it"); `ModuleFinder` and `Language.Markers` (`plan.go`), `typescript.ModuleOf`, `rust.ModuleOf`; `plan_command.go` `commandPlan` (the opaque path replaces it; `LoadCoverageDir` and readers stay); `nodeMutate`'s `npm test --`, `npmTestScript` and `isNodeTest` (script parsing; `nodeTestPlan` keeps its reporter logic and takes the call's argv) (`plan_typescript.go`); `internal/testplan/testplan.go`: `Plan`, `Markers`, `NearestMarker`, `PythonCommand`, `UsesPytest`, `ProjectInterpreter` (P0's walk-up), `SelfPython`, `ClojureCommand`, `GoPackage`; `internal/testrun`: `testScript`, `NodeRunner`, the default argv of `goPlan`, `nodePlan` (`npm test --`), `javaPlan` (`mvn … test`, `gradle test`), `rustPlan`; `internal/mutate`: the per-file fallback in `measure.go` `planFor` (`testplan.Plan`) and `attribute.go` `newAttribution`; config `measure.test-command` (`internal/config/config.go`); measure `--changed`. `internal/discover` holds no module or suite discovery (it is the source walk, the test-file rule and git change sets, used by assay, refine, crap, dry): nothing in it is deleted by name; deadcode reports what R1 leaves unused there and in `testplan` (`Nearest`, `ReadOrEmpty` are candidates) | deadcode clean; `TestMeasureHasNoDefaultCommand` (a language without a call measures nothing); every P2 test still green | P2 | done (§13.8) |
| **P3 repo-wide coverage and cross-project targets** (per language) | §5.3 and §8: Vitest include/exclude + `allowExternal`, Jest `collectCoverageFrom`, pytest `--cov=<root>` with omit, Go `-coverpkg` over every `go.mod`, JaCoCo over every classes dir, llvm-cov; assay/refine union over non-e2e suites; JaCoCo merged method counters; targets through `node_modules` links, `go.mod` paths, Cargo names, Python roots (§8.3); worker relinking of workspace symlinks and `PYTHONPATH` (§9.3); Maven `~/.m2` warning; include-all coverage flags per runner and parser-derived `exec` for files the tool omits (§13.4); ignored-line counts per suite and the `coverage-ignore` finding (§13.4) | `JavaIncludes(p.dir)` project filter; `internal/assay/coverage.go` "deepest coverage module" rule | `TestDependentSuiteCoversTheInternalPackage` per language (A1, D2, E1, F1: core's `n > hi` arm taken), `TestCrapUsesTheUnionOfCoverageSuites`, `TestUntestedArmNeedsEverySuiteToMissIt`, `TestTargetsResolveWorkspaceImports`, `TestWorkerSeesTheMutatedInternalPackageThroughWorkspaceLinks`, `TestCoreMutantIsKilledByTheDependentsTest` | R1 | done (§13.9, `e0e704a`); exact merged JaCoCo method counters not built |
| **P4 kinds** | `--kind` stored on the suite; refine levels use it (inference otherwise); e2e coverage stored apart, never in CRAP or gaps, `only covered by e2e` listing; `--kind e2e --mutants` exits 1 | – | `TestKindOverridesInferredLevel`, `TestE2eKindFeedsNeitherCrapNorMutants`, `TestOnlyCoveredByE2eIsListed` | P2 (parallel with P3, R2) | done (§13.9, `e0e704a`) |
| **R2 refactor: history only on explicit actions** | history schema 2 (§11.4); `measure --record`; `history --suite`; `decide list --stale` / `prune` read the store's findings and `not_judged` rows | `history.Append` calls in `internal/assay/assay.go:322` and `internal/refine/refine.go:138`; the unconditional `history.Measured` in `internal/measure/measure.go:848` (kept behind `--record`); `history.Judged` (`internal/history/history.go`) and its use in `internal/cli/decide.go:321`; the history scan in `internal/diff/run.go` `assayedAndRefined` (with R3) | `TestMeasureWritesNoHistoryWithoutRecord`, `TestRecordWritesOneLinePerSuite`, `TestAssayAndRefineWriteNoHistory`, `TestDecidePruneReadsTheStoreNotHistory`, `TestSchemaOneLinesStillFold` | P2 (parallel with P3, P4) | done (§13.9, `e0e704a`) |
| **P5 gates** | new `internal/gate` from `internal/diff/classify.go` and `text.go` (moved with `git mv`, not copied); metric gates, finding ratchet, overrides, `--gate KEY=VALUE`; the per-call view; deferral (§9.2, G3); no-cache fallback to history (§11.4); exit codes; gates block. Config `ratchet.worsened` → `gates.findings.worsened`, `gate.require` → `gates.require` (old keys exit 1 naming the new one) | config keys `ratchet.*`, `gate.require` | `TestCoverageNoDropFailsBeyondTolerance`, `TestChangedLinesCoverageCountsOnlyAddedAndEditedLines`, `TestFirstJudgedSurvivorFailsOnlyOnAChangedLine`, `TestSurvivorCoveredByAnotherSuiteIsDeferred`, `TestNoCacheFallsBackToHistoryForNoDrop`, `TestSuiteOverrideBeatsProjectOverride`; every case of `cmd/coderefinery/diff_e2e_test.go` ported to `gate_e2e_test.go` | P2, R2 | done (§13.10, `6a1449b`) |
| **R3 refactor: remove `diff`** | the command, its base checkout and bundle path; this repo's CI ratchet job moves to `measure --gate` and a cached store | `internal/cli/diff.go`; `internal/diff/run.go` (`Run`, `resolveBase`, `locateBase`, `openBaseStore`, `checkout`, `keepBase`, `removeWorktree`, `cacheKey`, `appendHistory`, `assayedAndRefined`, `LinkDependencies`), `run_test.go`, `doc.go` (the package is empty after P5's move); `store.Base` / `store.BaseStore` work dirs (`work/base`, `work/basestore`); config `diff.base`; `measure --base-bundle` and `Options.BaseBundle` / `FetchBundle` (`internal/cli/measure.go`, `measure.go`); `cmd/coderefinery/diff_e2e_test.go`; the `diff` path of `.github/workflows/ci.yml` | `coderefinery diff` exits 1 `unknown command` (no alias); deadcode clean; CI ratchet job green on a PR | P5 | done (§13.11, `0fa237e`, `5c9d614`, `031c95f`) |
| **P6 `--affected` across projects** | §10 per suite: selection through repo-wide baseline footprints, coverage replacement, whole-run rules, ancestor baseline; mutants of changed functions in any project | `--changed` remnants in `internal/measure/impact.go` if any | `TestAffectedSelectsDependentTestsOfAChangedInternalPackage` (A2 under `--base`), `TestSuiteWithoutBaselineFootprintsRunsWhole`, `TestImpactSelectionIsEquivalentToAFullRun` extended to monorepo-js, -go, -python | P3 (parallel with P5) | done (§13.10, `6a1449b`); JS test-name narrowing not built |
| **P7 `store merge` and cross-suite judgement** | `coderefinery store merge a.db … --into head.db [--base REF --gate]` (no `--record`: history is local, §13.3 G6); the advisory "Not run by any suite" list of test files no stored suite ran, in assay, refine and store merge, never gating (§13.3 G1); union of head runs, repo-wide totals, per-project union metrics, cross-suite kills, deferred items judged; baseline building on main; `own-project-first` per call (§9.2) | – | `TestMergeJudgesACoreSurvivorKilledByWeb`, `TestMergeOfMainJobsIsOneBaseline`, `TestOwnProjectFirstSkipsUnchangedSitesTheOwnerKills`, `TestMergeWithNoInputsJudgesOneStore` (G5) | P5, P6 | done (§13.11, `f303231`) |
| **P8 docs, skill, site** | README "Monorepos" and "CI" sections; design-tests §4 (`--kind`), design-footprints CLI lines; site copy and glossary; product-direction §13 marked built where it is. Skill changes, listed below | `skills/coderefinery/references/diff.md` (replaced) | doc review; `tests/launcher_test.sh`; site build | all | docs and skill done (uncommitted on `261dea9`); site copy not in this pass |

Order: Day 0 → P1 → P2 → R1 → {P3, P4, R2} → {P5, P6} → R3 (after P5), P7 (after P5 and P6) → P8. P1 and
P3 split by language (one sub-agent per runner family), as the footprint collectors were built. R1 runs
alone because it touches every `plan_*.go` file P3 changes next.

Impact on the oracle harness: `harness/cmd/oracle` runs `measure` with no command on every fixture of
`harness/oracle.txt` (`storeSteps` in `store.go`); from P2 each step needs `--suite` and a command. The
`upstream-coverage` variant's `--test-command` becomes an opaque command after `--`. Values must not move:
the commands are what the deleted defaults ran (`go test ./...`, `npx vitest run`, `npx jest`, `python -m
pytest`, …), so a moved value is a P2 bug, not a deviation.

Skill changes for P8 (`skills/coderefinery/SKILL.md` and references), as planned. **Done** against the
built CLI: SKILL.md's Measure section (the call, the env contract, `--kind`, no `--test-command`,
`measure.test-command` or `--changed`), a new "Picking the calls" section (with the Jest rule and "Not
run by any suite"), a Gates section replacing Diff (`references/gates.md` replaces `references/diff.md`,
deleted), History (`--record` only; the store path), a JS-workspace example, the language references'
"Picking the calls" and "The command you pass and what measure adds", and `references/testing.md`'s
suites, kinds, attribution and flaky / timeout confirmation. The plan was:
- Measure section: every call names `--suite` and the command after `--`; one call per suite; `--project`
  for a monorepo; `--kind`; run from the repo root. Replace `--test-command` and `measure.test-command`
  with the env contract for opaque commands. Replace measure's `--changed` with `--base HEAD --affected`.
- A new "Picking the calls" part: how to read the repo's setup (workspace members, `package.json` scripts,
  Vitest / Jest projects, pytest `testpaths` / markers / extra ini files, Go build tags, failsafe, Gradle
  test tasks, Cargo `#[ignore]` / features), one call per suite, and a reminder that nothing lists a suite
  no call ran (G1). The old §4.2 discovery table moves here, per language, into each language reference.
- Diff section → Gates section: `measure --base REF --affected --gate`, the gates block, deferred items,
  `store merge`; exit codes 0 / 2 / 3 / 4 for gates; `references/diff.md` replaced by `references/gates.md`.
- History bullet: written only by `--record` and decide; the store path (`--store`, `store.path`,
  `CODEREFINERY_STORE`).
- Language references: "the commands measure runs" becomes "the commands you pass and what measure appends";
  install hints stay. `references/testing.md`: suites and kinds in refine; `only covered by e2e`.
