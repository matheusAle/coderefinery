# coderefinery

Formerly ubgate / ub-mode-port, renamed 2026-11-03.

This repo has two parts:

- **The `coderefinery` agent skill** (`skills/coderefinery/`). It is Robert C.
  Martin's [ub-mode](https://github.com/unclebob/ub-mode) principles, with the
  quality-gate steps rewritten to run `coderefinery`, plus a launcher that
  finds or installs the binary.
- **`coderefinery`** (the Go module at the repo root). One static Go binary
  (stdlib plus a pure-Go SQLite driver) that measures a project's tests once
  and judges its code and its tests from what it stored:

  ```
  coderefinery measure --suite NAME -- <command>  # run one suite once: results, coverage, per-test footprints, mutants
  coderefinery assay                              # judge the code: CRAP, duplicates, duplicate JSX, React metrics
  coderefinery refine                             # judge the tests: gaps, kills, footprints, duplicated tests, levels, logged errors
  ```

  CRAP, duplicate scores and mutant outcomes are the values of Uncle Bob's
  [crapper](https://github.com/unclebob/crapper),
  [dryer](https://github.com/unclebob/dryer) and
  [mutator](https://github.com/unclebob/mutator), checked case by case by a
  value oracle ([Value oracle](#value-oracle)). It needs no Python and no
  tree-sitter.

## Install the skill

```bash
npx skills add coderefinery-dev/coderefinery                    # pick agents interactively
npx skills add coderefinery-dev/coderefinery -a claude-code -y  # this project, Claude Code
npx skills add coderefinery-dev/coderefinery -g -a claude-code  # every project
```

This uses the [`skills`](https://github.com/vercel-labs/skills) CLI
(Node.js 22.20+). It copies `skills/coderefinery/` (`SKILL.md`, `LICENSE`,
`references/`, `scripts/coderefinery`) into each agent's skills directory, for example
`.claude/skills/coderefinery/`. Then run `/coderefinery`. To install by hand, copy
`skills/coderefinery/` to `~/.claude/skills/coderefinery/` (or your agent's skills
directory). How discovery and installation work: [docs/skills-manager.md](docs/skills-manager.md).

The skill calls `scripts/coderefinery`, a POSIX `sh` launcher. Claude Code reaches
it as `${CLAUDE_SKILL_DIR}/scripts/coderefinery`. The launcher uses the first of:

1. `$CODEREFINERY_BIN`
2. `coderefinery` on `PATH`
3. `${XDG_CACHE_HOME:-$HOME/.cache}/coderefinery/<version>/coderefinery`
4. the release archive for this OS and arch from `https://coderefinery.dev/dl`
   (else from the GitHub release), checked against the release's `SHA256SUMS`
   and cached (needs curl or wget, and sha256sum or shasum)
5. `go install github.com/coderefinery-dev/coderefinery/cmd/coderefinery@<version>` into
   that cache directory

The version is pinned once, in `CODEREFINERY_VERSION` at the top of the launcher.
When nothing works, the launcher exits 127 with a message.

## Install coderefinery

Release builds exist for macOS and Linux on amd64 and arm64. There is no
Windows build: mutation workers kill test processes through Unix process groups.

```bash
curl -fsSL https://coderefinery.dev/install.sh | sh
```

The installer reads the latest version from `https://coderefinery.dev/dl/latest.json`,
downloads the archive for your OS and CPU, checks it against the release's
`SHA256SUMS` and installs `coderefinery` into `~/.local/bin` (it prints a
`PATH` line when that directory is not on your `PATH`). Pin a version with
`CODEREFINERY_VERSION=v1.2.3`, choose the directory with
`CODEREFINERY_INSTALL_DIR=/usr/local/bin`, use a mirror with
`CODEREFINERY_DOWNLOAD_URL=<url>`; put them after the pipe: `... | CODEREFINERY_INSTALL_DIR=/opt/bin sh`.

Then keep it current:

```bash
coderefinery update           # download, verify (signature + sha256), replace this binary
coderefinery update --check   # only say whether a newer release exists
```

`update` checks `SHA256SUMS` against the ed25519 key built into coderefinery
and the archive against `SHA256SUMS`, test-runs the new binary, then swaps it
in atomically; on any failure the old binary stays. A binary from `go install`
is updated with `go install ...@latest`, and a checkout build is not updated.
In an interactive terminal coderefinery checks for a new release at most once
a day, in the background, and prints one line on stderr after a command when
there is one. It never does so under `CI`, when stderr is not a terminal, or
with `CODEREFINERY_NO_UPDATE_CHECK=1`, and never changes stdout or the exit
code. Release layout and signing: [docs/release.md](docs/release.md).

Other ways:

- **Release binary by hand**: download `coderefinery_<version>_<os>_<arch>.tar.gz` from
  `https://coderefinery.dev/dl/<version>/` or
  [Releases](https://github.com/coderefinery-dev/coderefinery/releases), check it against
  `SHA256SUMS`, and put `coderefinery` on your `PATH`.
- **go install** (Go 1.26+):
  `go install github.com/coderefinery-dev/coderefinery/cmd/coderefinery@latest`
- **From source**: `make build`, which writes `bin/coderefinery`.
  The Makefile sources `harness/env.sh` (see [Development](#development)).

`coderefinery --version` prints the version.

## Usage

Run every command from the repository root (or pass `--root`). Each command
takes `--help`.

```bash
coderefinery measure --suite unit --per-test --mutants -- npx vitest run   # one call per suite: results, coverage, footprints, kill matrix
coderefinery assay                          # code quality; exit 3 when a finding is over its threshold
coderefinery refine                         # test relevance; exit 3 on a survivor, a useless or shadowed test, an error a passing test logged
coderefinery measure --suite unit --base origin/main --affected --gate -- npx vitest run   # the gates: fail only on what this change made worse
coderefinery stats --base origin/main --changed   # what this change moved: coverage, CRAP, mutants, tests (read-only)
coderefinery history                        # how the totals evolved, one row per snapshot
coderefinery decide accept <id> --why "..." # accept a finding on the record: it no longer gates
```

`measure` is the only command that runs tests, and it runs exactly the calls
you give it: one per suite, each with the suite's own test command after
`--`. `assay` and `refine` read the store and never run anything; a section
whose data was not measured says so (`not judged: ... run coderefinery
measure --mutants`) instead of guessing.

| command | does | writes |
|---|---|---|
| `measure` | runs one suite of one project once (`[--project DIR] --suite NAME [--kind unit\|integration\|e2e] -- <command>`), plus per-test footprints, mutants and React renders on request; with `--base REF --gate`, judges the suite against its baseline | the store's layers; a history line with `--record` |
| `assay` | CRAP per function, duplicate functions, duplicate JSX, React component and hook metrics | findings |
| `refine` | survivors and untested arms, tests that kill nothing or are shadowed, footprint advice, duplicated tests, test levels, what passing tests logged | findings |
| `store merge` | unions the stores of parallel jobs that measured one commit (`STORE... --into STORE`); `--base REF --gate` judges the union | the merged store |
| `stats` | the latest snapshot's numbers by repo, project, suite, file or function (coverage, arms, CRAP, duplicates, mutants, tests, suite seconds, logged errors, warnings and swallowed failures per suite); `--base REF` adds the baseline's and Δ, `--changed` keeps what the change touched; never gates | – |
| `history` | one row per snapshot, newest first, and the trend of the totals (`--metric`, `--since`, `--limit`, `--suite PROJECT/SUITE`) | – |
| `decide` | `accept` / `revoke` a finding with who and why (and `--expires`), `list [--stale]`, `prune` | `.coderefinery/decisions/decisions.jsonl` |
| `export` | the snapshot as JSON (`--json [FILE\|-]`), a SQLite copy (`--sqlite FILE`), a single-snapshot bundle (`--bundle FILE\|URL`) | the export |
| `update` | replaces this binary with the latest release (`--check`: only say whether there is one) | the binary |
| `version` | prints the version (also `--version`) | – |

Global flags: `--root PATH`, `--config FILE`, `--store PATH`, `--set
key=value` (repeatable), `--json` (stdout is one JSON document,
`{"schema":1,"command","snapshot","sections","findings","not_judged"}`),
`--verbose`, `--quiet`. Text goes to stdout, test output and progress to
stderr.

| exit | meaning (every command) |
|---|---|
| 0 | ok; no unaccepted finding at or over a threshold |
| 1 | usage, config, git or internal error (one line `coderefinery: <msg>`) |
| 2 | cannot measure: a test or build failed, the runner wrote no results, or a tool is missing (one line names what to install) |
| 3 | gate failed: an unaccepted finding at or over its threshold; with `--gate`, a metric gate or the finding ratchet |
| 4 | not judged: a section named in `--only`, or a layer `gates.require` lists, is missing |

2 wins over 3, 3 over 4. `--report-only` (assay, refine) exits 0 even with
findings.

Everything coderefinery writes lives in `.coderefinery/` at the root: the
store `coderefinery.db` (SQLite, a rebuildable cache, never committed; `--store
PATH`, then `$CODEREFINERY_STORE`, then config `store.path` put it elsewhere),
`work/` (raw reports, generated collector files, mutation workers, cleared per
run), the optional, committed `config.json`, and the committed text record:
`history/<YYYY-MM>.jsonl` and `decisions/decisions.jsonl` (one JSON line per
event; the store indexes them and re-imports a file whenever it changed, after
a checkout, a merge or a hand edit). Ignore the store in git with exactly this
block (a plain `.coderefinery/` line could not re-include the config; a
`store.path` outside `.coderefinery/` needs its own line):

```
/.coderefinery/*
!/.coderefinery/config.json
!/.coderefinery/history/
!/.coderefinery/decisions/
```

and add to `.gitattributes`:

```
/.coderefinery/history/*.jsonl merge=union
/.coderefinery/decisions/*.jsonl merge=union
```

Config is `.coderefinery/config.json` (optional, committed; JSON; an unknown
key is an error, and a removed key names its replacement), for example
`{"thresholds": {"crap": 8}, "gates": {"coverage": {"no-drop": true}}}`.
`--set` addresses the same dotted keys (`--set thresholds.crap=8`, `--set
react.props=null`). Defaults: `thresholds.crap` 10 (a function offends at ≥),
`thresholds.dry` and `thresholds.jsx` 0.8, `dry.min-lines`/`min-nodes` 4/20,
`jsx.min-elements`/`min-nodes` 4/40, `react.<metric>` (below),
`refine.own-coverage`/`own-score`/`same-path` 0.8/0.8/0.9,
`mutants.attribution` `"complete"` (or `"own-project-first"`),
`mutants.engine` `"mirrors"` (or `"schemata"`), `mutants.scope` `"project"`
(or `"covered"`), `mutants.confirm-kills` true,
`mutants.canary-repeats` 1,
`gates.findings.new`/`worsened`/`newly-judged` `"fail"`/`"warn"`/`"warn"`,
`gates.findings.logged-error`/`swallowed`/`logged-warning` `"fail"`/`"fail"`/`"warn"`,
`gates.require` `[]` (e.g. `["coverage","mutants"]` turns "not judged" into
exit 4), metric gates off ([Gates](#gates)). Every key:
`docs/design-cli.md` §2.8.

Supported languages: Python, TypeScript/TSX/JavaScript, Go, Java, Rust and
Clojure (measure wraps Kaocha with kaocha-junit-xml and kaocha-cloverage; that
wrapping is checked by its command line, not yet against a live Clojure
toolchain). How the skill acts on each result:
[skills/coderefinery/SKILL.md](skills/coderefinery/SKILL.md).

## Measure

`coderefinery measure` runs one suite of one project once and stores what its
tests do in the store. Every call names the suite and its test command; one
call per suite, run from the repository root:

```bash
coderefinery measure --suite unit -- npx vitest run                     # results (JUnit / go test -json) + line and branch coverage
coderefinery measure --suite unit --per-test -- npx vitest run          # + per-test footprints: lines, arms and direct targets of each test
coderefinery measure --suite unit --mutants -- npx vitest run           # + the kill matrix (=changed, the default, or =all)
coderefinery measure --suite unit --renders -- npx vitest run           # + React render counts (Vitest/Jest projects that depend on react)
coderefinery measure --suite unit --plan -- npx vitest run              # print the recognised runner, the full command and the reuse decision; run nothing
coderefinery measure --project apps/web --suite dom --kind unit -- npx vitest run --project dom   # a project dir, and the suite's kind
```

`--project DIR` (default `.`) is the project's dir, relative to the root: its
name and the dir its command runs from. `--suite NAME` names the suite
(`[a-z0-9][a-z0-9_.-]*`). The command after `--` is required and never stored
(the run key holds its sha256); a call without `--suite` or a command exits 1
with the form. `--kind unit|integration|e2e` declares what the suite's tests
are, for refine's levels (without it the level is inferred per test file); an
e2e suite's coverage is shown apart, never lowers CRAP, and is never mutated.
Nothing discovers suites: the skill teaches an agent to read the repository's
setup and pick the calls ([Monorepos](#monorepos)).

measure recognises the runner in the command, also behind `npx`, `pnpm exec`,
`yarn`, `bunx`, `uv run`, `poetry run`, `python -m` and leading `K=V`
assignments, keeps your arguments and adds its own:

| runner | what measure adds | per-test footprints | coverage granularity |
|---|---|---|---|
| `vitest` | JUnit reporter; v8 or istanbul coverage with `allowExternal` and an include of every JS/TS source of the repo; `--exclude=.coderefinery/**` | yes (the hook in every Vitest project) | branch (Istanbul arms) |
| `jest` | jest-junit; `--coverage` with repo-wide `collectCoverageFrom` through a generated config wrapping yours | yes | branch |
| `mocha`, `node --test` | mocha-junit-reporter under c8; node's junit and lcov reporters | – | branch / line |
| `pytest` | `--junitxml` (xunit1), a fail-fast `-x` cancelled, one `--cov` per source root of the repo with contexts (or `coverage run`) | pytest-cov 2.8+ with coverage.py 5+ (branch arms from 6.5) | branch (coverage.py arcs) |
| `go test` | `-json -count=1`, `-coverprofile` with `-coverpkg` over every module the build takes from the working tree | each test in its own process through `go test -exec` | block |
| `mvn`, `./mvnw` | JaCoCo `prepare-agent` (+ `-integration` at `verify`; the project's own agent reused), Surefire and Failsafe reports, a report over every module of the reactor | Maven + JUnit Platform | branch-count (JaCoCo) |
| `gradle`, `./gradlew` | a JaCoCo init script for each test task the command names, their `build/test-results/<task>` | – | branch-count |
| `cargo test`, `cargo nextest run` | run as `cargo llvm-cov nextest` with a generated nextest profile (fail-fast off, JUnit) | a profile per test through a generated target runner | region |
| `kaocha`, `bin/kaocha` | the kaocha-junit-xml and Cloverage plugins | – | line |

Any other command (`npm test`, `make test`, a script) runs as given, without
a shell, and must write JUnit XML or `go test -json` to
`$CODEREFINERY_RESULTS`; it may write `coverage.json` (coverage.py),
`coverage.out` (a Go coverprofile) or `lcov.info` to
`$CODEREFINERY_COVERAGE_DIR`. It gets no footprints and each mutant runs it
whole. `$CODEREFINERY_TESTS` holds the selected test ids when the call
narrows; a command may ignore it.

Coverage is repository-wide: a suite's coverage and footprints name every
source file it executes, whichever project holds it, so a package's
dependents' tests count for it. A source file the runner never loaded counts
at 0 %, with executable lines from coderefinery's parser; runner config files
(`vitest.config.*`, `jest.config.*`, ...) are not source. One call stores
runs for its (project, suite) and its snapshot carries every other suite's
stored runs (`Carried into the snapshot: ...`), so assay and refine see the
whole repository after any call. A call whose command and inputs (its
project's files, the files its last run covered, lockfiles, toolchain
versions) are unchanged reuses its stored runs (Action `reused`); `--fresh`
re-runs. Other flags: `--repeat N` (status changes mark tests flaky),
`--no-coverage`, `--keep-raw` (raw reports, generated files and the per-test
`footprints.json` under `.coderefinery/work/raw/`).

`--mutants[=changed|all]` stores the kill matrix: sites in every function of
the call's project (the root project's are the whole repository). With
`--mutants-scope covered` (or `mutants.scope: "covered"`, also
`projects.<dir>.mutants.scope`) it also mutates every file of another project
the suite's coverage executes; under the default, `project`, the run note says
how many such covered sites it skipped. `--plan` prints the scope. Every mutant runs in a copy of the
repository under `.coderefinery/work/workers/` (sources and tests copied,
dependency dirs linked, workspace links pointed at the copy; removed when
measure ends), after a canary run of the unmutated copy whose failing tests
are reported and never credited with a kill. A mutant runs the call's own
command; every kill is credited to the tests that failed (`<timeout>`,
`<memory>` and `<build>` when none did). With `--per-test` each mutant runs only the tests
that execute it, and survivors are confirmed with the whole suite, so the
outcomes equal a full-suite run. A test that fails at random is credited with
no kill (`mutants.confirm-kills`), and a `<timeout>` kill is confirmed with a
longer timeout. `changed` keeps the outcomes of functions unchanged since the
suite's last mutants run (a kill is kept only while its killer test still
exists); `all` re-runs every site. `--lines N,...` and paths limit the sites
(a path outside the project is mutated whatever the scope: an explicit path
wins),
`--include-uncovered` also runs sites no test covers, `--max-workers`,
`--timeout-factor` and `--min-timeout` tune the runs. Before the mutants the
suite runs once more on unmutated code (`mutants.canary-repeats`, default 1)
to catch tests that fail at random. Every test run's memory is watched: a
mutant whose process tree outgrows max(`mutants.min-memory-mb` 1024,
`mutants.memory-factor` 4 × the canary's peak), capped by 0.6 × RAM / workers,
is killed as `<memory>` (`--memory-factor`, `--min-memory-mb`); the workers
are cut to what 0.6 × RAM holds, and when the system's available memory falls
under 10% of RAM new runs wait and the largest is killed and run again alone.
A canary over 0.6 × RAM stops the call (exit 2). A run narrowed to a mutant's
covering tests gets limits sized from those tests (`mutants.limits`
`per-test`, the default): a timeout of max(`--min-timeout`, factor × their
stored durations + 3 × the canary's time beyond its tests), and, where each
test ran in a process of its own (the Go and cargo nextest footprints store
its peak), a memory limit of max(`min-memory-mb`, factor × their largest peak
+ the canary's peak beyond it), never above the suite's; so a mutant that
loops forever is killed in seconds, not at 10 × the whole suite's time. A
kill at a per-test limit is confirmed before it counts, and the verdicts are
the suite's. `--limits suite` (or `mutants.limits: "suite"`) gives every run
the whole suite's limits, as before; `mutants.timeout-overhead-s` and
`mutants.memory-overhead-mb` replace the measured overheads.

For Go and Rust, `mutants.engine: "schemata"` (opt-in; also
`projects.<dir>.mutants.engine`) replaces the copies: one build holds every
mutant behind a switch, and each run turns one on. The verdicts match (except tests that
are random themselves); in the benchmark fzf took 114 s against 609 s and
ripgrep 394 s against 568 s, with 17 cargo builds against 122. It covers `go test`, `cargo test` and `cargo nextest` calls without
coverage flags; other runners, calls with coverage flags and sites a switch
cannot hold use the copies. Keep the default `mirrors` for a project whose
tests write into the tree. Files that import
`react` also get the React operators ([below](#react-mutation-operators)).
Tools that watch the tree (tsc, eslint, IDE indexers) should exclude
`.coderefinery/`.

coderefinery never installs a runner or plugin: when one is missing the call
exits 2 with one line naming what to install. coverage.py before 5.0 has no
`coverage json`: the results are stored without coverage.

## Monorepos

A monorepo is measured as projects and suites: one call per suite, each from
the repository root with the project's dir. measure reads no workspace
manifest; you (or the agent, taught by the skill) pick the calls from the
repository's setup: workspace members, `package.json` scripts, Vitest
`test.projects` and Jest `projects`, pytest `testpaths`, markers and extra
ini files, Go build tags, Maven Failsafe, Gradle test tasks, Cargo
`#[ignore]` and features. The language references in `skills/coderefinery/references/`
list where suites hide per ecosystem.

An npm workspace with an internal package `packages/core` and an app
`apps/web` that imports it, whose `vitest.config.js` has two projects (`unit`
in node, `dom` in jsdom), has three suites:

```bash
coderefinery measure --project packages/core --suite unit --per-test --mutants -- npx vitest run
coderefinery measure --project apps/web --suite unit --per-test --mutants -- npx vitest run --project unit
coderefinery measure --project apps/web --suite dom --per-test --mutants -- npx vitest run --project dom
coderefinery assay
coderefinery refine
```

- Coverage crosses projects: web's tests count for core's files (assay prints
  `coverage: apps/web dom, apps/web unit, packages/core unit`). A file's
  coverage is the union of every non-e2e suite; a mutant is killed when any
  suite killed it.
- Mutation stays in the project: web's call mutates web's files only and notes
  `mutants: 10 covered sites outside apps/web skipped (packages/core 10): pass
  --mutants-scope covered to mutate them too`. With `--mutants-scope covered`
  (or `projects.apps/web.mutants.scope: "covered"`) it also mutates the core
  functions its tests run, so a core mutant only web's tests kill counts as
  killed.
- refine names the package a dependent covers: `tested by dependents only:
  packages/core toCents ← apps/web dom, apps/web unit: push a test down into
  packages/core` (coverage alone, in every scope), and, when web's suite
  mutates core (`covered`), `only guard: packages/core toCents ← apps/web
  test/price.test.js`. Under `project`, a web test that kills nothing in web
  but runs core's code is listed as not judged with the `--mutants-scope
  covered` call, never as killing nothing.
- `apps/web/test/price.test.js` runs in both web suites, so its ids get the
  suite: `apps/web/test/price.test.js::price applies a discount @dom`.
- Only suites that ran mutants are judged in the kills table; the tests of a
  suite without them are listed apart with the call that adds them.
- assay, refine and `store merge` list `Not run by any suite`: test files no
  stored suite ran. It is advice and never gates.
- Jest instruments only files under the dir it runs from: a Jest suite that
  tests other packages runs from the workspace root with `--selectProjects`
  (`measure --suite web-unit -- npx jest --selectProjects web`); a call from a
  package dir prints a note saying so.
- `mutants.attribution: "own-project-first"` (opt-in, with `--base`) skips a
  dependent's mutants of another project's unchanged functions that project's
  own suites already kill in the baseline: it matters only under `covered`.

The fixtures `fixtures/monorepo-*` hold one small workspace per ecosystem
(JS with Vitest, Jest, Python, Go, Java, Rust).

## Assay

`coderefinery assay` judges the code from its source and what `measure`
stored; it never runs tests:

```bash
coderefinery assay                           # CRAP, duplicates, duplicate JSX, React metrics
coderefinery assay --only crap,dry           # some sections: crap, dry, jsx, react
coderefinery assay --changed                 # list only findings in changed files (--base REF: since the merge base)
coderefinery assay --set thresholds.crap=8 --top 20
```

| section | finding | offends at | key |
|---|---|---|---|
| `crap` | CRAP = CC² × (1 − cov)³ + CC per function; React components and hooks split into their callbacks and handlers (`react.split`, default true) | `thresholds.crap` (10) | `crap:<file>#<ns>/<name>` |
| `dry` | two functions with the same structure (source files; test pairs are refine's) | score ≥ `thresholds.dry` (0.8) | `dup:<file>#<ns>/<name>\|<…>` |
| `jsx` | two JSX subtrees with the same structure | score ≥ `thresholds.jsx` (0.8) | `jsx:<file>#<unit>><tag path>\|<…>` |
| `react` | a component or hook metric over its `react.<metric>` limit (`null` = off) | > the limit | `react:<file>#<unit>#<metric>` |

Coverage comes from the store's coverage layer of the working tree's
snapshot (else the newest measured one): per file, the union of every stored
suite that is not `e2e` (the `coverage:` line under the CRAP summary names
them), read the way crapper reads its reports, so CRAP values are upstream's
for the same coverage. Without coverage (no call, `--no-coverage`, a file no
suite covers: `not measured (no suite covers it)`) CRAP is N/A and a function
offends at CC ≥ `thresholds.crap`; a file changed since measure is N/A until
it is measured again. Test files no stored suite ran are listed under `Not
run by any suite` (advice). Findings carry an 8-character id
and a line-free key (they survive edits) and are written to the store;
`--changed`/`--base` only narrow what is listed (the math uses the whole
tree).

```
assay · snapshot 1 · tree ec30e5240029

CRAP: 3 of 5 functions at CRAP ≥ 2.0
ID        CRAP  CC   Cov%  Function  Location
ec808c83   3.0   3  100.0  price     src/shop/pricing.py:8
a94c361d   2.0   2   83.3  quote     src/shop/quote.py:8
20943358   2.0   2  100.0  shipping  src/shop/pricing.py:15
```

## Refine

`coderefinery refine` judges the tests from what `measure` stored; it runs no
test:

```bash
coderefinery measure --suite unit --per-test --mutants -- npx vitest run   # once per suite: results, coverage, footprints, kill matrix
coderefinery refine                         # every section
coderefinery refine --only kills,dups       # some sections; a named one whose layer is missing exits 4
coderefinery refine --group                 # one row per parametrized test
coderefinery refine --changed               # list findings in changed files only (the math covers every test)
```

| section | what it judges | layers | gates |
|---|---|---|---|
| `gaps` | surviving mutants; lost guards (with `--base REF`: mutants the base killed on lines no test runs now); uncovered mutants and untested arms of decisions a test reached (`if total >= 100 · false arm never taken`, `block 13-15 never executed`) | coverage, mutants | survivors, lost guards |
| `kills` | kills, unique kills, the greedy covering set; tests that kill nothing and tests shadowed by the ones the suite keeps | results, mutants | zero-kill, shadowed |
| `footprints` | re-tested dependency, only guard, same path, same assertion (`docs/design-footprints.md`) | footprints (+ mutants) | advice |
| `dups` | test functions with the same structure (empty and `@Disabled`/`#[ignore]`/skipped stubs left out) | none | pairs at `thresholds.dry` |
| `levels` | the same function killed at several test levels: keep the lower one, or push a test down | results, mutants | advice |
| `logs` | logged errors: what passing tests logged, by signature, with the tests and the source location | results | errors, swallowed failures (warnings warn) |

Go fuzz seeds fold onto their fuzz target (one row per target); tests the
mutation canary found worker-unstable, tests that failed at random while
mutants ran, failing or skipped tests are listed apart and left out of the
math. Only suites that ran mutants are judged in `kills`: the tests of a
suite without them, and of e2e suites, are listed apart. A test's level is
its suite's `--kind`, else inferred from its file. Code a test's pytest fixtures ran in setup
is not a dependency the test re-tests. On `fixtures/python-footprints` after
`measure --suite test --per-test --mutants -- .venv/bin/python -m pytest`:

```
Kills: 8 tests, 6 killed mutants (6 attributed) · 1 kills nothing, 4 shadowed
ID        Test                                                           Kills  Unique  Fns  Level         Shadowed by
4e7df873  tests/test_quote.py::test_vip_quote_total                          3       0    3  integration~  tests/test_quote.py::test_shipping_is_free_from_100, tests/unit/test_pricing.py::test_vip_customers_get_their_rate
...
31aeafc6  tests/unit/test_pricing.py::test_negative_totals_are_rejected      0       0    0  unit          (no kills; runs 2 fns)
```

### Logged errors

A green test can still hide a problem: the code under test logged an error,
a warning, or swallowed a failure, and the test never asserted on it. Every
`measure` call keeps what each passing test logged (a mutants run never does)
and prints one line per call:

```
. unit: logged in passing tests: 1 error, 1 warning, 1 swallowed (3 messages)
```

- **error**: anything a test wrote to stderr, and log lines at ERROR or
  FATAL (`console.error`, `logging.error`, Go's `log`, Rust's `eprintln!`
  or `error!`, Java's `SEVERE`);
- **warning**: `console.warn`, Python warnings (`DeprecationWarning`,
  `ResourceWarning`, ...), React `act()` and key warnings, WARN lines;
- **swallowed**: a failure that did not fail the test: an unhandled
  rejection, a caught panic, an exception logged with its stack trace and
  ignored, a leaked handle or worker the runner reports.

`refine` groups them by signature (the message with numbers, paths, hex and
timestamps stripped), with the tests that logged each and the source
location the output names. On `fixtures/logged-jest` after
`measure --suite unit -- npx jest`:

```
Logged errors: 3 signatures in passing tests: 1 error, 1 swallowed, 1 warning (3 messages)
ID        Kind       Count  Message                                                                             Where                Tests
217d14fa  error      1      cannot reserve 7 items: only 3 left                                                 lib/inventory.js:5   __tests__/inventory.test.js::reserve::gives nothing past the stock
eb13e62e  swallowed  1      SyntaxError: Expected property name or '}' in JSON at position 1 (line 1 column 2)  lib/inventory.js:18  __tests__/inventory.test.js::restore falls back to an empty cart
dda34ab7  warning    1      legacyTotal is deprecated: use total()                                              lib/inventory.js:12  __tests__/inventory.test.js::legacy total sums
```

Fix the code that logs; or, when the test means it, assert on the log and
silence it in the test; or accept it on the record (`decide accept <id>
--why ...`). Capture per runner: pytest (JUnit `junit_logging=all` and its
recorded warnings), `go test -json`, Jest (a console hook), Vitest (its JUnit
console output and unhandled errors), nextest (`store-success-output`),
Maven Surefire; what each cannot see: `docs/design-cli.md` §2.4.

Design and contract of the test sections: [docs/design-tests.md](docs/design-tests.md),
[docs/design-footprints.md](docs/design-footprints.md).

## React metrics

`assay --only react` scores each function component and custom hook with the
numbers a CC score for the whole component hides. Design and exact
definitions: [docs/design-react.md](docs/design-react.md).

- **CRAP per callback.** Each hook callback (`Cart#useEffect#1`) and handler
  (`Cart.onSubmit`, inline `Cart.onClick`) is its own `crap` row, and its
  decisions are not charged to the component (`react.split=false` gives one
  row per function, as crapper).
- **Render vs logic.** Render counts the decisions in the returned JSX and in
  early returns, plus `.map` lists. Logic counts the rest of the body.
- **Props**: count, boolean flags, optional, callbacks (`on*`), rest spread,
  and pass-through props (props only forwarded unchanged to a child
  component, which signals prop drilling). The props type is followed
  across the project's modules (imports, re-exports, index files, tsconfig
  `paths`) and through `extends`, `&`, `|`, `Omit`, `Pick`, `Partial`,
  `Required`, `Readonly` and generic defaults. A type that cannot be read
  makes the props "open": only known props count.
- **Hooks**: `useState` count, effects, largest dependency array, and effects
  that only call state setters (the derived-state smell).
- **Render cost**: JSX depth, element count, inline function and
  object/array props, and components defined inside components.

Limits (`react.<metric>`, `null` = off): `props` 7, `bool-props` 2,
`pass-through` 3, `state` 5, `effects` 3, `deps` 6, `setter-effects` 0,
`jsx-depth` 6, `nested` 0; `elements`, `inline-functions` and
`inline-objects` are reported but not gated by default. On `fixtures/react`
after `measure --suite test --no-coverage --renders -- npx vitest run`:

```
React: 7 over a limit in 14 components and 1 hooks
ID        Metric             Value  Limit  Unit           Location
f5f846f3  props                  9      7  SettingsPanel  src/SettingsPanel.tsx:13
f981058b  props                  8      7  Toolbar        src/Toolbar.tsx:12
75958a92  pass-through           5      3  Dashboard      src/Dashboard.tsx:14
5a7fc6fd  bool-props             5      2  SettingsPanel  src/SettingsPanel.tsx:13
83041eaa  pass-through           4      3  Layout         src/Dashboard.tsx:20
de4e1ded  setter-effects         1      0  Cart           src/Cart.tsx:16
bd254ce1  nested                 1      0  TodoList       src/TodoList.tsx:9

Runtime renders: 11 components rendered by the tests
Component         Renders  Mounts  Updates  Upd/Mount  TotalMs  MaxMs  Flag
Clicker                 4       1        3        3.0     10.5   10.0  re-renders with inline props
Label                   4       1        3        3.0      3.1    3.0
...
```

`measure --renders` runs the project's Vitest or Jest tests once more (the
runner's own profiled command from the project dir, not the call's
arguments), without coverage, with a React DevTools-hook profiler as the
first setup file; the
generated setup and config live under `.coderefinery/work/raw/` and the
project is not edited. assay then adds `Runtime renders`: per component the
renders in the test run, mounts, updates (re-renders), updates per mount and
React's `actualDuration` (total and max, ms). A component with updates ≥ 3×
mounts that passes inline props is flagged: the run confirms the static
render-cost risk. Counts are exact and repeatable; durations are noisy
test-run numbers from a development build.

### Duplicate JSX

`assay --only jsx` compares JSX element subtrees in `.tsx`, `.jsx` and `.js`
files, inside and across components: the "extract a component" signal. Tag
and attribute names count; text, attribute values, `key` and SVG-only
subtrees (icons) do not. The largest enclosing pair is reported, not each pair
of children under it. Tune with `thresholds.jsx`, `jsx.min-elements` and
`jsx.min-nodes`. Design and calibration: [docs/design-react.md §12](docs/design-react.md).

### React mutation operators

Under `measure --mutants`, files that import `react` also get React operators:
`drop render <X/>` / `always render <X/>` for `cond && <X/>`, `swap ternary`
for JSX ternaries, `drop prop <name> from <X/>` (not `key`, `className`,
`style`, handlers or spreads), `noop onClick` (`onX={() => {}}`) and `drop dep
<dep> from useEffect` (one entry of a hook dependency array, also in `.ts`
hooks). They run in the same workers, with the same attribution, as every
other site. Details:
[docs/design-react.md §13](docs/design-react.md).

## Gates

A gate turns one way. It does not ask "is this codebase good enough?", an
absolute target a legacy codebase fails on day one. It asks "does this change
make it worse than its base branch?":

- existing debt never blocks adoption: turn the gate on today, on any codebase;
- new debt fails: a change cannot add a risky function, a copy, an unnoticed
  bug or a useless test;
- every improvement becomes the new floor: once a fix merges, the base is
  better, and the next change is held to that.

| the change… | count on main → in the change | result |
|---|---|---|
| adds a function at CRAP 14, or pushes one from 8 to 11 | 290 → 291 | **fail** (exit 3): a new offender |
| splits two offenders and tests a third | 290 → 288 | **pass**, and 288 is the floor once it merges |
| touches nothing risky | 290 → 290 | **pass**: old debt is not this change's fault |

(An illustration; the counts are not from a run.)

Each suite's call judges itself with `--base REF --gate`; `--affected` runs
only the tests the change can affect:

```bash
coderefinery measure --project packages/core --suite unit --base origin/main --affected --gate --mutants -- npx vitest run
```

- **The baseline** is the store's snapshot of `git merge-base HEAD REF`, else
  the newest stored ancestor of it. Build it by running the same calls on the
  base commit into the same store. `--gate` needs `--base`; `--base` alone
  carries the baseline's other suites and judges nothing.
- **`--affected`** runs the tests whose baseline footprint touches a changed
  line, in any project, plus new and changed tests and tests with no
  footprint, and carries the others (results, footprints and coverage remapped
  through the diff). With `--mutants` only the functions the change edits are
  mutated. The suite runs whole when the baseline has no footprints for it, a
  root `measure.inputs` or `impact.full-run-on` file changed (lockfiles,
  build and test config), a runner config changed, or the command changed.
  Files matching `impact.ignore` (`**/*.md`, `docs/**`) never count.
- **Metric gates** (`gates.coverage`, `gates.mutation`, `gates.crap`,
  `gates.duplication`: `no-drop` with `tolerance`, `min` / `max`,
  `changed-lines`) are off until configured. A call judges the suite's own
  numbers: coverage of its project's files, the score of the mutants it ran,
  the CRAP and duplicate counts of its project's files.
- **The finding ratchet** (`gates.findings`) compares findings by key. A
  **new** finding (over a threshold here, absent or under on the base) fails;
  **worsened** (over on both, worse here: CRAP up, a function's mutation score
  down, a test the base had now shadowed) warns unless `worsened: fail`; a
  survivor in a function the base never mutation-tested is **newly judged**
  (warns) on a line the change did not touch and new on one it did;
  fixed, improved and unchanged findings pass, and accepted findings never
  gate. Renamed files and moved functions keep their findings.
- **Lost guards**: a mutant the base killed on a line no test runs now (the
  change deleted the only test that ran it) is a new `lost-guard` finding and
  fails like a new survivor: `lost-guard:calc.go#…#arithmetic:+→-#0 · killed
  on the base by example.com/proj::TestAdd; no test runs this line now`. Only
  sites the base killed count, so old uncovered code never blocks; a renamed
  file keeps its guards, a deleted file has none. Restore a test that runs the
  line, or accept it on the record (`decide accept <id> --why ...`; the id
  resolves after a gate run or `refine --base REF`).
- **Logged errors**: a signature the project's passing tests log that the
  base's did not is a new `logged-error`, `logged-warning` or `swallowed`
  finding. A new error or swallowed failure fails like a new survivor (the
  call and `store merge --gate`); a new warning warns, since dependency
  upgrades bring deprecations a change does not control
  (`gates.findings.logged-warning: "fail"` makes them fail;
  `gates.findings.logged-error` and `.swallowed` take `"warn"`). A signature
  the base already logged never blocks, whatever its count.
- **Deferred**: a survivor, or an uncovered changed line, in a function the
  baseline shows another suite covering is listed and never fails the call;
  so is a lost guard another suite kills or covers in the baseline.
  `store merge --gate` judges them over the union of the suites.
- Overrides per project and per suite: `gates.projects.<dir>` and
  `gates.projects.<dir>.suites.<name>`; `--gate KEY=VALUE` beats every level
  (`--gate coverage.min=80`).

```json
{
  "gates": {
    "coverage": { "no-drop": true, "tolerance": 0.5, "changed-lines": 80 },
    "mutation": { "no-drop": true, "tolerance": 1.0 },
    "findings": { "new": "fail", "worsened": "warn", "newly-judged": "warn" },
    "projects": { "packages/core": { "coverage": { "no-drop": false } } }
  }
}
```

A call on a branch that changed core's `toCents`, with that config, on
a git copy of `fixtures/monorepo-js`:

```
gates: PASS · packages/core unit · baseline: store (main 6bfa39f41a26)
  coverage  -                                             changed-lines 80 %                         pass (every uncovered changed line deferred)
  mutation  50.0 % → 50.0 %                               no-drop (tolerance 1)                      pass
  findings  5 unchanged                                                                              pass
  deferred  uncovered line packages/core/src/index.js:16  (covered by apps/web dom in the baseline)  judged by store merge

Totals (base → head)
  CRAP ≥ 10 functions        0 → 0
  surviving mutants          2 → 2
  zero-kill tests            2 → 2
  shadowed tests             1 → 1
  mutation score %     26.7 → 26.7

Unchanged: old debt, not this change's (5)
  --verbose lists them
```

`store merge` judges what one suite cannot see alone: each project's metrics
over all its suites, the repository's totals, mutants killed by any suite,
and every deferred item.

```bash
coderefinery store merge core.db web-unit.db web-dom.db --into head.db --base origin/main --gate   # parallel jobs' stores
coderefinery store merge --into .coderefinery/coderefinery.db --base origin/main --gate          # one store every call wrote
```

Each (project, suite) is taken from the store that measured it; stores of
different commits are refused, and the checkout must be at the commit they
measured; an input may be a gzipped bundle (`export --bundle`), by path or
URL. Without `--gate` it only merges: a base branch's parallel jobs build one
baseline that way. It writes no history.

**No baseline in the store** (a fresh clone, an evicted cache): the suite
runs whole, `no-drop` gates compare with the newest committed history line of
the base branch for that suite (`baseline: history (store cache missing)`),
`min`, `max` and `changed-lines` gates work as usual, and every finding is
judged for the first time, so only findings on lines the change wrote fail.

Exit codes of `--gate`: 0 pass (worsened, newly judged and deferred items are
listed), 2 a test or the build failed (it wins), 3 a gate failed, 4 a layer
`gates.require` lists was not measured. `--json` gives every entry under
`sections`. The gates replaced the `diff` command and the `ratchet.*`,
`gate.require` and `diff.base` keys, which now exit 1 naming their
replacement. Reading a gates block, per class:
[skills/coderefinery/references/gates.md](skills/coderefinery/references/gates.md).

## CI

coderefinery talks to no server: CI keeps one file, the store, in its own
cache, and the exit code is the gate.

- **Base branch**, on every push: each suite's call (full suite, at the levels
  pull requests are judged at, with `--mutants` once a previous store exists
  so only changed functions are mutated) into the store restored from the
  cache; parallel jobs then `store merge` without `--gate`; save the store
  under the commit.
- **Pull request**: restore the base branch's store, run each call with
  `--base origin/<base> --affected --gate`, then `store merge ... --base
  origin/<base> --gate` over the jobs' stores. Pull requests never save the
  store. Check out with full history: the merge base needs it.
- With no store to restore, leave `--mutants` out: every site would run.
- `--set mutants.confirm-survivors=false` keeps a narrowed run's survivor
  without re-running the whole suite: faster, at the cost of a kill only a
  test outside the footprint makes. A scheduled run with it on catches those.
- CI never records history and never pushes; `--record` is a local action.
- The store holds your measurements: keep the cache private.

GitHub Actions for the workspace above (three suites, one job each):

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
        with: { fetch-depth: 0 }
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
          if [ -f "$RUNNER_TEMP/store.db" ]; then flags+=(--mutants); fi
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

A repository with one suite needs one job and no merge. Any storage that keeps
a file by key works in place of `actions/cache`: `export --bundle FILE|URL`
writes the snapshot as a gzipped single-snapshot store (an HTTP `PUT` URL
works, e.g. presigned), and gunzipped it is a store for `--store`.

coderefinery runs this on itself: the `ratchet` job of
[`.github/workflows/ci.yml`](.github/workflows/ci.yml). Main measures its one
suite (`--project . --suite test -- go test ./...`, `--per-test`, `--mutants`
against the previous main store), assays and refines with `--report-only`,
and publishes the store as a bundle to a private R2 prefix
([docs/release.md](docs/release.md#store-bundles-ci)). Each pull request
restores the bundle of its merge base (else main's latest, when it is an
ancestor), gunzips it into the store, and runs `measure --base origin/<base>
--affected --gate` with `--mutants` when a baseline was restored; the exit
code is the job's.

## Stats

`coderefinery stats` prints the numbers of the latest measured snapshot,
read from the store: it runs no tests, writes nothing and always exits 0
(1 on a usage error or no store). Use it before a change to see where the
code stands and after it to see what the change moved:

```
$ coderefinery stats --base main
stats: 1 project · snapshot 5669b4fe1068 (14m) · coverage 62.8% ▲10.2 · CRAP≥ 2 ▼1 · dups 1 = · mutation score 30.6% ▲6.1 · kill rate 41.7% ▲1.7 · survived 21 ▲3 · tests 6 ▲1
numbers: union over suites: coverage and mutants of 1 suite (. test)
baseline: store (main b9644ca03068)

.
Metric                  Value  Base      Δ
  Cov%                   62.8  52.6  ▲10.2
  Arms%                    –¹     –      –
  Fns                       9     9      =
  CRAP max               12.0  12.0      =
  CRAP≥                     2     3     ▼1
  ...
  Kill%                  41.7  40.0   ▲1.7
  Tests                     6     5     ▲1
  Suite s                0.69  1.52  ▼0.83
  Measured   5669b4fe1068 14m

–¹ its coverage reports no branch arms (Go blocks, JaCoCo probes, llvm-cov regions or lines only)
```

- `--by repo|project|suite|file|function` (default: project, or repo for a
  single-project repository). Project, repository, file and function rows
  count the union over suites (a line covered or a site killed when any suite
  did; e2e coverage apart); suite rows count each suite's own runs, the
  numbers the per-call gate judges. The `numbers:` line says which.
- Metrics: line and arm coverage, functions, CRAP max, CRAP offenders,
  duplicate pairs, mutants (killed, survived, uncovered, `<timeout>`,
  `<memory>`, `<build>`), mutation score (killed ÷ all), kill rate (killed ÷
  (killed + survived)), tests, failed, flaky, zero-kill, shadowed, suite
  seconds, and when each scope was last measured (commit, age).
- A `–` is a number whose layer was not measured, with a footnote naming the
  call or command that adds it; never 0.
- `--base REF` adds base and Δ columns (▲ up, ▼ down) from the snapshot the
  gates use (the merge base's, else its newest stored ancestor), or says
  `baseline: none` when the store has none. `--changed` keeps the files and
  functions the change touched (and the projects and suites holding them).
- `--project DIR`, `--suite PROJECT/SUITE`, paths, `--sort METRIC` (worst
  first), `--top N`; `--json` gives every row with `metrics`, `not_judged`,
  `base`, `delta` and `measured` (docs/design-cli.md §2.6).

## History

History is written only on purpose: `measure ... --record` appends one line
per call to `.coderefinery/history/<YYYY-MM>.jsonl` (commit, branch, project,
suite, kind, layers, the suite's own numbers and the repository's totals),
and nothing else does: every metric `stats` prints, the suite's row as
`metrics` and the repository's as `totals` (schema 4). Record locally, typically on the base branch after a
full run of every suite, and commit the lines with a change of your own; CI
never records or pushes. The `no-drop` gates read the committed lines when the
store has no baseline. Run assay before `--record` so a line carries the CRAP
and duplicate counts.

```
{"schema":4,"at":"2026-11-15T17:36:38Z","commit":"6bfa39f4…","tree":"7ae0375c…","branch":"main","event":"record","tool":"…","project":"apps/web","suite":"dom","layers":["coverage","footprints","mutants","results"],"metrics":{"coverage":100,"crap_over":0,"dup_pairs":0,"failed":0,…},"totals":{…}}
```

`coderefinery history` folds the lines into one row per snapshot (commit and
tree), newest first, and prints the trend from the oldest row shown to the
newest:

```
history: 1 snapshot, newest first

When              Commit        Branch  Mutation score%  Survived  Tests  Suite s  Layers
2026-12-07 00:38  df8a6fcd6cd7  main               24.5        18      5     0.99  coverage,footprints,mutants,results
```

`--suite apps/web/dom` (project dir, slash, suite name; a root project's suite
is just its name) prints one suite's own numbers; `--metric NAME` one value per
snapshot with its change: any metric `stats` prints (`coverage`, `crap_max`,
`mutation_score`, `survived`, `tests`, `suite_s`, `crap_over`, `dup_pairs`, ...), the
repository's, or with `--suite` the suite's. `mutation_score` is killed ÷ all sites
(uncovered included); `kill_rate` is killed ÷ (killed + survived), the number
the `gates.mutation.*` rules judge. `--metric score` still reads as
`mutation_score`; an unknown name exits 1 listing
the recorded ones; `--since YYYY-MM-DD` and `--limit N`
(default 20) narrow; `--json` gives the rows and the lines. Schema 1 lines,
written by every measure, assay and refine before, stay readable (totals
only), and so do schema 2 and 3 lines (their suite seconds `seconds` read as
`suite_s`).

## Decisions

Some findings are the right call: a parser complex by nature, a seam test
that repeats a check on purpose. Accept them on the record:

```bash
coderefinery decide accept f3cdba0d --why "two report shapes on purpose" [--who ana@x.io] [--expires 2027-01-31]
```

The argument is the 8-character ID printed next to every finding (or 4+ of
its digits), the full key, or a pattern with `*` over the current gate
findings (`dup:src/legacy/*`). `--why` is required; `--who` defaults to
`git config user.email`. The event is appended to
`.coderefinery/decisions/decisions.jsonl` (committed, reviewed in the pull
request like code, `merge=union`); the last event per key wins. An accepted
finding is still reported, its row ending `accepted (who: why)` and its JSON
`"status": "accepted"`, and never fails assay, refine or a gate; from the day
after `--expires` it gates again. `decide revoke <id> --why "..."` ends an
acceptance; `decide list [--stale]` shows every decided key (accepted,
expired, revoked) or only those no current finding matches; `decide prune`
revokes the stale ones, counting only the finding kinds the latest assay and
refine of the working tree judged. The skill never accepts a finding without
the user's say-so.

## Export

`coderefinery export --json` prints the working tree's snapshot (runs,
layers, findings, not-judged sections) as one JSON document; `--sqlite FILE`
writes a compacted copy of the whole store for ad-hoc SQL; `--bundle FILE|URL`
writes the snapshot alone as a gzipped SQLite file or HTTP PUT (a CI cache;
gunzipped, it is a store for `--store`, and `store merge` takes it as an
input). `--snapshot ID` picks another snapshot.

## Value oracle

coderefinery does not reproduce upstream's CLI, output or `.metrics/` files;
it reproduces its values. `harness/` runs the value oracle
([harness/README.md](harness/README.md)): on the fixture projects, one
`measure` call per fixture (`harness/suites.txt`), `assay` and `export --json`
against values recorded from the pinned upstream
crapper, dryer and mutator: per function CC, coverage and CRAP; per duplicate
pair the score; per mutation site the outcome. Today: 92 cases, 81 identical
and 11 listed deviations, each with its reason
([docs/DEVIATIONS.md](docs/DEVIATIONS.md)): upstream bugs (mutator finds no Go
coverage when the module path does not mirror the directories), measure
running a suite's whole command where mutator runs one package, JS/TS
coverage collected by measure's own instrumentation (the CRAP formula is
proven on crapper's own coverage report), and a fixture with no
`package.json` (no test runner to call), which no call measures where crapper
scores 0 %.

coderefinery parses source with hand-written parsers that emit
tree-sitter-shaped trees. `treediff` compares them with the pinned
tree-sitter grammars ([docs/PARSERS.md](docs/PARSERS.md)):

- Python: 23 213 / 23 253 files identical (CPython 3.12 stdlib and tests,
  pip, pygments, pytest, coverage).
- Java: 15 759 / 15 759 (JDK 21 `src.zip`).
- Go: 7 647 / 7 702 (`$GOROOT/src`). The rest are deliberately invalid
  test inputs, or files where tree-sitter itself builds ERROR nodes.
- Rust: 10 162 / 10 216 (410 crates). The 54 others all have tree-sitter
  ERROR nodes.
- TypeScript/TSX/JavaScript: 100% of the files tree-sitter parses cleanly
  (about 14 000).

## Layout

```
skills/coderefinery/ the skill: SKILL.md, LICENSE (upstream MIT), references/ (per-language,
                    testing, react, install details), scripts/coderefinery (launcher)
go.mod, Makefile    Go module github.com/coderefinery-dev/coderefinery
cmd/coderefinery    the binary: dispatch, the hidden __go-exec and __peak routes, end-to-end tests
internal/cli        the command surface: global flags, flag parser, exit codes, commands
internal/runner     runner recognition, the env contract, the command hash
internal/measure    measure: the call, runner families (wrap_*.go), input hashing, reuse, --affected
internal/store      the SQLite store (schema, layers, bitsets, history/decision text, GC)
internal/stats      every number once (coverage, CRAP, mutants, tests ...): the union over
                    suites, a suite's own numbers, the stats command's rows; the gates and
                    history read it
internal/history    history lines (totals per run) and their fold; internal/decisions the
                    decision state (accept, revoke, expiry, stale) every gate reads
internal/assay      assay; internal/refine refine; internal/report text tables and JSON;
                    internal/findings finding kinds and keys; internal/export export
internal/change     the change set from git (hunks, line map, renames)
internal/impact     --affected: test selection and carry from the baseline
internal/gate       the gates: metric gates, the finding ratchet, deferral, the union's judgement
internal/merge      store merge
internal/...        crap (complexity, CRAP), dry (duplicates), mutate (sites, workers,
                    attribution), footprint (per-test collectors), react, lang/* (parsers)
tools/, testdata/   parser-parity tools (treediff, oracles) and their corpus
harness/            value oracle: run.sh, oracle.txt, values/, cmd/oracle, fetch-upstream.sh
fixtures/           the fixture projects the oracle and the end-to-end tests run on,
                    plus setup.sh and setup-tests.sh
bench/              coderefinery vs upstream timings (bench/RESULTS.md)
docs/               design-cli (the CLI and the store), design-monorepo (projects, suites,
                    gates), ARCHITECTURE, DEVIATIONS (oracle deviations), PARSERS, PARSER-BUGS,
                    design-tests, design-footprints, design-react, benchmarks,
                    product-direction; spec-* (upstream reference)
site/               coderefinery.dev (Vite, Cloudflare Pages): public/install.sh, functions/dl (R2 downloads)
tests/              launcher_test.sh (the skill's launcher), install_test.sh (site/public/install.sh),
                    dl_test.mjs (functions/dl never serves stores/)
tools/release/      signs SHA256SUMS, writes latest.json, generates the signing key
.github/workflows/  ci.yml (tests, signing key, Python footprints matrix, value oracle, ratchet:
                    coderefinery's gates on itself with store bundles in R2, via .github/stores.sh),
                    release.yml (tag vX.Y.Z → R2 + GitHub release), site.yml (site/ → Cloudflare Pages)
.coderefinery/      config.json: the paths the ratchet job judges (the root Go module)
upstream/           gitignored: upstream checkouts made by harness/fetch-upstream.sh
```

## Development

Every script sources `harness/env.sh`, which keeps Go, npm and pip caches and
venvs under `.local/`. Its default `REPO_ROOT` is the author's checkout path, so
elsewhere export `REPO_ROOT=$PWD`, and `REPO_GOROOT_BIN=$(go env GOROOT)/bin`
when Go doesn't come from asdf, before running anything.

```bash
make ci                    # gofmt, go vet, go mod verify, go test ./..., build
tests/launcher_test.sh     # the skill launcher's resolution order, download and checksum paths
tests/install_test.sh      # site/public/install.sh against a file:// release

fixtures/setup.sh          # once: fixture venv (pytest, coverage), node_modules
fixtures/setup-tests.sh    # once: the test fixtures' dependencies (end-to-end tests skip without them)
harness/run.sh             # value oracle vs harness/values: expect SUMMARY ... FAIL=0 ERROR=0
```

The oracle's golden mode needs only the fixtures. `record`, `live` and
`selftest` run the Python originals, so fetch them first:

```bash
harness/fetch-upstream.sh  # clones crapper/dryer/mutator at the pinned commits into upstream/, with venvs
harness/run.sh live        # coderefinery and upstream side by side
harness/run.sh record      # re-record harness/values from upstream
```

Releasing: set `CODEREFINERY_VERSION` in `skills/coderefinery/scripts/coderefinery`, then push
the matching tag `vX.Y.Z`. `release.yml` checks that the two agree, runs the
tests, builds with `make dist VERSION=vX.Y.Z`, signs `SHA256SUMS`, uploads the
release to the R2 bucket behind `coderefinery.dev/dl` and to a GitHub release
(the module sits at the repo root, so `go install` uses the same tag), moves
`latest.json` last, deploys the site, then installs the release through
`install.sh` and the launcher on Linux and macOS. Secrets, signing key
rotation and the one-time Cloudflare setup: [docs/release.md](docs/release.md).

## Credits

- [ub-mode](https://github.com/unclebob/ub-mode) by Robert C. Martin, MIT.
  The skill's principles are his text; see [skills/coderefinery/LICENSE](skills/coderefinery/LICENSE).
- [crapper](https://github.com/unclebob/crapper), [dryer](https://github.com/unclebob/dryer)
  and [mutator](https://github.com/unclebob/mutator) by Robert C. Martin, 0BSD.
  `coderefinery` is a port of their behaviour; the specs are in `docs/spec-*.md`.

## License

TODO: the owner has not chosen a license for this repository yet (coderefinery,
the launcher, the harness). Until one is added, only `skills/coderefinery/LICENSE`
(the upstream MIT notice for the adapted skill text) grants any rights.
