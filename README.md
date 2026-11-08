# coderefinery

Formerly ubgate / ub-mode-port, renamed 2026-11-03.

This repo has two parts:

- **The `coderefinery` agent skill** (`skills/coderefinery/`). It is Robert C.
  Martin's [ub-mode](https://github.com/unclebob/ub-mode) principles, with
  the Crapper, Dryer and Mutator steps rewritten to run `coderefinery`, plus a
  launcher that finds or installs the binary.
- **`coderefinery`** (the Go module at the repo root). One static, stdlib-only
  Go binary that ports Uncle Bob's three quality-gate tools:
  [crapper](https://github.com/unclebob/crapper) (`coderefinery crap`),
  [dryer](https://github.com/unclebob/dryer) (`coderefinery dry`) and
  [mutator](https://github.com/unclebob/mutator) (`coderefinery mutate`). The flags,
  stdout, exit codes and `.metrics/` files match the Python originals byte
  for byte. It needs no Python and no tree-sitter.
  On top of that it adds two opt-in commands, `test` and `tests`, and a few
  hidden flags that report which tests earn their keep and which branches no
  test takes ([Test relevance](#test-relevance-and-untested-branches)), and
  `react`, quality metrics for React function components and hooks
  ([React metrics](#react-metrics)).

## Install the skill

```bash
npx skills add matheusAle/coderefinery                    # pick agents interactively
npx skills add matheusAle/coderefinery -a claude-code -y  # this project, Claude Code
npx skills add matheusAle/coderefinery -g -a claude-code  # every project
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
5. `go install github.com/matheusAle/coderefinery/cmd/coderefinery@<version>` into
   that cache directory

The version is pinned once, in `CODEREFINERY_VERSION` at the top of the launcher.
When nothing works, the launcher exits 127 with a message.

## Install coderefinery

Release builds exist for macOS and Linux on amd64 and arm64. There is no
Windows build: mutate kills test processes through Unix process groups.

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
  [Releases](https://github.com/matheusAle/coderefinery/releases), check it against
  `SHA256SUMS`, and put `coderefinery` on your `PATH`.
- **go install** (Go 1.26+):
  `go install github.com/matheusAle/coderefinery/cmd/coderefinery@latest`
- **From source**: `make build`, which writes `bin/coderefinery`.
  The Makefile sources `harness/env.sh` (see [Development](#development)).

`coderefinery --version` prints the version.

## Measure

`coderefinery measure` is the first command of the new surface
(measure → assay → refine over one store, `docs/design-cli.md`; the
commands below retire in v0.2.0). It runs each
module's tests once and stores what they do in `.coderefinery/coderefinery.db`
(SQLite, a rebuildable cache):

```bash
coderefinery measure                 # results (JUnit / go test -json) + line and branch coverage
coderefinery measure --per-test      # + per-test footprints: lines, arms and direct targets of each test
coderefinery measure --plan          # print modules, commands and reuse decisions; run nothing
coderefinery measure --changed       # only modules with added, modified or untracked files
coderefinery --json measure          # one JSON document on stdout ({"schema":1,"command","snapshot","sections",...})
```

A module whose inputs are unchanged (its files, root lockfiles, the
toolchain versions) reuses its stored runs instead of re-running (`python .:
reused 4f1c…`); `--fresh` re-runs. Other flags: `--repeat N` (status changes
mark tests flaky), `--test-command CMD` (writes JUnit or `go test -json` to
`$CODEREFINERY_RESULTS`, coverage to `$CODEREFINERY_COVERAGE_DIR`),
`--no-coverage`, `--keep-raw` (raw reports under `.coderefinery/work/raw/`).
`--mutants[=changed|all]` stores the kill matrix: every mutant runs in a copy
of the project under `.coderefinery/work/workers/` (removed when measure
ends), after a canary run of the unmutated copy whose failing tests are
reported and never credited with a kill; with `--per-test` each mutant runs
only the tests that execute it (survivors are confirmed with the full
suite). `changed` (the default) keeps the kills of functions unchanged since
the last mutants run; `all` re-runs every site. Tools that watch the tree
(tsc, eslint, IDE indexers) should exclude `.coderefinery/`. Global flags: `--root`, `--config FILE`, `--set key=value`
(repeatable), `--json`, `--verbose`, `--quiet`. Exit status: 0 ok, 1 usage /
config / git / internal error, 2 cannot measure (a test or build failed, no
results, a tool missing; the other modules are still stored).

Config is `.coderefinery/config.json` (optional, committed; unknown keys are
an error), for example `{"thresholds": {"crap": 8}, "measure": {"test-command":
{"svc": "make test-ci"}}}`; every key and default is in `docs/design-cli.md`
§2.8. Ignore the store in git:

```
/.coderefinery/*
!/.coderefinery/config.json
!/.coderefinery/history/
!/.coderefinery/decisions/
```

Plans per language live in `internal/measure/plan_<lang>.go` (Python today;
the other languages are being ported from `coderefinery test`, which keeps
working meanwhile, as do every command below).

## Assay

`coderefinery assay` judges the code from its source and what `measure`
stored; it never runs tests. It replaces `crap`, `dry`, `dry --jsx` and
`react` (they keep working until the v0.2.0 cut):

```bash
coderefinery measure && coderefinery assay   # CRAP, duplicates, duplicate JSX, React metrics
coderefinery assay --only crap,dry           # some sections: crap, dry, jsx, react
coderefinery assay --changed                 # list only findings in changed files (--base REF: since the merge base)
coderefinery assay --set thresholds.crap=8 --top 20
coderefinery --json assay                    # {"schema":1,"command":"assay","snapshot","sections","findings","not_judged"}
```

| section | finding | offends at | key |
|---|---|---|---|
| `crap` | CRAP = CC² × (1 − cov)³ + CC per function; React components and hooks split into their callbacks and handlers (`react.split`, default true) | `thresholds.crap` (10) | `crap:<file>#<ns>/<name>` |
| `dry` | two functions with the same structure (source files; test pairs are refine's) | score ≥ `thresholds.dry` (0.8) | `dup:<file>#<ns>/<name>\|<…>` |
| `jsx` | two JSX subtrees with the same structure | score ≥ `thresholds.jsx` (0.8) | `jsx:<file>#<unit>><tag path>\|<…>` |
| `react` | a component or hook metric over its `react.<metric>` limit (`null` = off) | > the limit | `react:<file>#<unit>#<metric>` |

Coverage comes from the store's coverage layer of the working tree's
snapshot (else the newest measured one) and is read the way crapper reads
its reports, so CRAP values are upstream's for the same coverage. What
cannot be judged is printed with its reason and the measure command that
adds it: without coverage (no `measure`, `--no-coverage`, an unmeasured
module) CRAP is N/A and a function offends at CC ≥ `thresholds.crap`; a file
changed since measure is N/A until it is measured again. Findings carry an
8-character id and a line-free key (they survive edits) and are written to
the store; `--changed`/`--base` only narrow what is listed (the math uses the
whole tree). Exit status: 0 nothing over a threshold, 3 a finding over (an
accepted decision never gates), 4 a section not judged whose layer
`gate.require` lists or that `--only` names; `--report-only` exits 0.

## Refine

`coderefinery refine` judges the tests from what `measure` stored; it runs
no test (it replaces `tests` and `dry --tests`, which keep working until the
v0.2.0 cut):

```bash
coderefinery measure --per-test --mutants   # once: results, coverage, footprints, kill matrix
coderefinery refine                         # every section
coderefinery refine --only kills,dups       # some sections; a named one whose layer is missing exits 4
coderefinery refine --group                 # one row per parametrized test
coderefinery refine --changed               # list findings in changed files only (the math covers every test)
coderefinery --json refine                  # {"schema":1,"command":"refine","snapshot","sections","findings","not_judged"}
```

| section | what it judges | layers | gates |
|---|---|---|---|
| `gaps` | surviving mutants; uncovered mutants and untested arms of decisions a test reached (`if total >= 100 · false arm never taken`, `block 13-15 never executed`) | coverage, mutants | survivors |
| `kills` | kills, unique kills, the greedy covering set; tests that kill nothing and tests shadowed by the ones the suite keeps | results, mutants | zero-kill, shadowed |
| `footprints` | re-tested dependency, only guard, same path, same assertion (`docs/design-footprints.md`) | footprints (+ mutants) | advice |
| `dups` | test functions with the same structure (dry over test files; empty and `@Disabled`/`#[ignore]`/skipped stubs left out) | none | pairs at `thresholds.dry` |
| `levels` | the same function killed at several test levels: keep the lower one, or push a test down | results, mutants | advice |

A section whose layer was not measured prints `not judged: missing mutants:
run coderefinery measure --mutants`. Go fuzz seeds fold onto their fuzz target
(one row per target); tests the mutation canary found worker-unstable,
failing or skipped tests are listed apart and left out of the math. Code a
test's pytest fixtures ran in setup is not a dependency the test re-tests.
Every finding has a stable key and an 8-character id; findings are stored on
the working tree's snapshot. Thresholds: `refine.own-coverage`,
`refine.own-score`, `refine.same-path` (0.8 / 0.8 / 0.9), `thresholds.dry`
(0.8), set with `--set`. Exit status: 0 clean, 3 an unaccepted gate finding,
4 a section named in `--only` (or a `gate.require` layer) was not judged;
`--report-only` exits 0.

## Usage

Run from the project root. Each command takes `--help`.

```bash
coderefinery crap --changed --threshold 9.9999   # CRAP < 10 on changed files; exit 2 when one is at 10 or more
coderefinery dry --threshold 0.8                 # duplicates scoring 0.8 or more (the default is 0.82)
coderefinery mutate --changed --use-existing-coverage   # exit 3 when a mutant survives
```

| command | writes | exit codes |
|---|---|---|
| `crap` | `.metrics/crap.edn` | 0 ok · 1 usage/error · 2 `--threshold` exceeded |
| `dry` | `.metrics/dry.edn` | 0 report written (read it) · 1 usage · 2 unknown format |
| `mutate` | `.metrics/mutate/<namespace>.edn` | 0 all killed · 1 usage/error · 2 baseline tests failed · 3 survivors |
| `test` | `.metrics/tests/` (`runs.edn`, results, coverage) | 0 all passed or skipped · 1 usage / missing tool or plugin · 2 a test failed, build failed or no results |
| `tests` | `.metrics/tests.edn` | 0 no offenders · 1 usage / no attribution data · 2 latest results have failures · 3 a test kills nothing or is shadowed |
| `react` | `.metrics/react.edn` | 0 no violations · 1 usage/error · 2 the coverage (or `--profile` test) run failed · 3 a threshold is exceeded |

With `--changed`, a git failure exits with git's own code. Supported
languages: Python, TypeScript/TSX/JavaScript, Go, Java, Rust, Clojure (dry
skips plain JavaScript, as upstream does). Coverage comes from each
language's usual tool (coverage.py, Vitest/c8, `go test`, JaCoCo, cargo
llvm-cov or tarpaulin, Cloverage). How the skill acts on each result:
[skills/coderefinery/SKILL.md](skills/coderefinery/SKILL.md).

### Test relevance and untested branches

These are coderefinery additions, not upstream behaviour. `test` and `tests`
appear in `coderefinery --help`; the flags on crap, dry and mutate are hidden
from their `--help`, which stays byte-identical to upstream. Design and
contract: [docs/design-tests.md](docs/design-tests.md); the list of additions:
[docs/DEVIATIONS.md](docs/DEVIATIONS.md#additions-opt-in).

```bash
coderefinery test                     # run the tests once: JUnit results + branch coverage in .metrics/tests/
coderefinery test --repeat 3          # tests whose status changes between runs are marked flaky
coderefinery test --changed           # only the projects of changed files (test files included)
coderefinery test --test-command 'pytest --junitxml="$CODEREFINERY_RESULTS"'   # your own runner
coderefinery test --no-coverage       # results only
coderefinery test --footprints        # also per-test footprints (lines, arms, direct targets) and arms.edn (Python, Go, Jest, Vitest, Maven, Rust)
coderefinery mutate --changed --use-existing-coverage --attribute   # record which tests kill each mutant (:killed-by)
coderefinery tests                    # Kills / Unique / Shadowed by per test case; exit 3 on offenders
coderefinery tests --group            # one row per parametrized test instead of per case
coderefinery tests --changed          # rows for changed tests and tests that kill mutants in changed files
coderefinery tests --own-coverage 0.9 # footprint thresholds (also --own-score, --same-path); see below
coderefinery crap --branches          # adds "Untested branches" after the report, writes .metrics/branches.edn
coderefinery mutate --branches        # UNCOVERED lines say which arm was never taken
coderefinery dry --tests --threshold 0.8   # compare test files too (copied tests)
```

Order: `crap` (optionally `--branches`), `dry` (then `dry --tests`), `test`,
`mutate --attribute`, `tests`. A test with no kills, or one shadowed by tests
that kill the same mutants, is an offender (exit 3).

With footprints ([docs/design-footprints.md](docs/design-footprints.md)),
`tests` adds four advisory sections that cross what each test executes with
what it kills: a test that **re-tests a dependency** its own tests already
guard, a test that is the **only guard of a dependency** (move the check
down), tests that take the **same path with the same kills** (merge), and the
**same assertion** in tests sharing a target (parametrize). They never change
the exit status. `.metrics/tests/arms.edn` maps every branch arm to the tests
that take it. Collectors: Python (pytest-cov), Go, TypeScript/JavaScript (Jest,
Vitest), Java (Maven + JUnit Platform) and Rust (cargo-nextest + cargo-llvm-cov);
other languages, Gradle and Mocha run their tests without footprints.

| language | runner `test` drives | status | branch granularity |
|---|---|---|---|
| Python | pytest + coverage.py (pytest-cov adds per-test contexts, which narrow `mutate --attribute`) | live-tested | branch (coverage.py arcs) |
| Go | `go test -json` (`--footprints`: `-coverpkg=./...`, one process per test through `-exec`) | live-tested, footprints too | block (coverprofile blocks; never called a branch) |
| TypeScript/JavaScript | Vitest, Jest (jest-junit) | live-tested; `--footprints` live-tested (Jest; Vitest with coverage-istanbul, or coverage-v8 ≥ 3.2 at the cost of a second run) | branch via Istanbul JSON; branch-count from V8 block ranges and LCOV `BRDA` |
| TypeScript/JavaScript | Mocha (mocha-junit-reporter, c8) | parser-only | as Vitest/Jest |
| Java | Maven Surefire + JaCoCo; Gradle `test` | sample-only; `--footprints` live-tested on Maven + JUnit 5 (JaCoCo session per test from a listener compiled into `.metrics`) | branch-count (JaCoCo `mb`/`cb`); footprints: probe |
| Rust | cargo nextest + cargo llvm-cov (`--footprints`: `cargo nextest run` under `cargo llvm-cov show-env --branch`, a profile per test through a generated target runner) | sample-only; `--footprints` live-tested | region (branch only with llvm-cov `--branch`, nightly; `--footprints` adds branch outcomes for `if`/`&&`/`||` with `RUSTC_BOOTSTRAP=1`) |
| Clojure | Kaocha (kaocha-junit-xml, kaocha-cloverage); lein test2junit | sample-only | form (Cloverage) |

Live-tested: run end to end on the fixture projects under `fixtures/*-tests/`.
Sample-only: the result parser and branch loader are tested on checked-in
sample reports; the runner command is not run in CI. Parser-only: only the
JUnit results parser is tested. `coderefinery` never installs a runner or
plugin; when one is missing it prints one line naming what to install and
exits 1.

## React metrics

`coderefinery react` is a coderefinery addition (no upstream counterpart). It
reads the same TSX/JSX tree as `crap` and reports, for each function
component and custom hook, the numbers a CC score for the whole component
hides. Design and exact definitions: [docs/design-react.md](docs/design-react.md).

- **CRAP per callback.** Each hook callback (`Cart#useEffect#1`) and handler
  (`Cart.onSubmit`, inline `Cart.onClick`) is its own entry, and its decisions
  are not charged to the component. The rule is the same one `crap` applies
  to Express route callbacks. Coverage comes from the TypeScript coverage
  runner, as in `crap`.
- **Render vs logic.** Render counts the decisions in the returned JSX and in
  early returns, plus `.map` lists. Logic counts the rest of the body.
- **Props**: count, boolean flags, optional, callbacks (`on*`), rest spread,
  and pass-through props (props only forwarded unchanged to a child
  component, which signals prop drilling). The props type is followed
  across the project's modules (imports, re-exports, index files, tsconfig
  `paths`) and through `extends`, `&`, `|`, `Omit`, `Pick`, `Partial`,
  `Required`, `Readonly` and generic defaults. A type that cannot be read
  (React's DOM attributes, library, mapped or conditional types) makes the
  props "open": only known props count, shown as `2+`.
- **Hooks**: `useState` count, effects, largest dependency array, and effects
  that only call state setters (the derived-state smell).
- **Render cost**: JSX depth, element count, inline function and
  object/array props, and components defined inside components.

```bash
coderefinery react                      # coverage via the TS runner; exit 3 on a violation
coderefinery react --no-coverage src    # complexity only: an entry offends at CC >= 10 (CRAP's floor)
coderefinery react --changed --max-props 9 --max-inline-objects 4
```

Default limits: CRAP >= 10 per entry. A unit offends above props 7,
boolean props 2, pass-through 3, state 5, effects 3, deps 6, setter-effects 0,
JSX depth 6 or nested components 0. Elements, inline functions and inline
objects are reported but not gated by default. Every limit is a
`--max-<name> <n|off>` flag. On `fixtures/react` with `--no-coverage`:

```
React Report
============

Entry                          Kind      Namespace                            Line   CC    Cov%     CRAP
--------------------------------------------------------------------------------------------------------
Cart#useEffect#1               callback  Cart                                   22   10     N/A      N/A
SettingsPanel                  component SettingsPanel                          13    6     N/A      N/A
Cart                           component Cart                                   16    4     N/A      N/A
Badge                          component Badge                                   6    2     N/A      N/A
Cart.handleCheckout            handler   Cart                                   46    2     N/A      N/A
Toggle                         component Clicker                                20    2     N/A      N/A
Sidebar                        component Dashboard                              28    2     N/A      N/A
TodoList                       component TodoList                                9    2     N/A      N/A
TodoList.TodoRow               component TodoList                               12    2     N/A      N/A
useCounter#useCallback#1       callback  useCounter                              7    2     N/A      N/A
useCounter#useEffect#1         callback  useCounter                             15    2     N/A      N/A
useCounter#useMemo#1           callback  useCounter                             13    2     N/A      N/A
Cart#useEffect#2               callback  Cart                                   42    1     N/A      N/A
Cart.handleClear               handler   Cart                                   50    1     N/A      N/A
Clicker                        component Clicker                                28    1     N/A      N/A
Clicker.onClick                handler   Clicker                                32    1     N/A      N/A
Clicker.onSelect               handler   Clicker                                33    1     N/A      N/A
Label                          component Clicker                                11    1     N/A      N/A
Toggle.flip                    handler   Clicker                                22    1     N/A      N/A
Dashboard                      component Dashboard                              14    1     N/A      N/A
Layout                         component Dashboard                              20    1     N/A      N/A
IconButton                     component IconButton                              9    1     N/A      N/A
TodoList.TodoRow.onClick       handler   TodoList                               14    1     N/A      N/A
TodoList.onChange              handler   TodoList                               23    1     N/A      N/A
TodoList.onClick               handler   TodoList                               32    1     N/A      N/A
Toolbar                        component Toolbar                                12    1     N/A      N/A
Toolbar.onClick                handler   Toolbar                                16    1     N/A      N/A
ToolbarGroup                   component Toolbar                                25    1     N/A      N/A
useCounter                     hook      useCounter                              3    1     N/A      N/A
useCounter.reset               handler   useCounter                             11    1     N/A      N/A

Components and hooks

Component                      Namespace                           Render Logic Props Bool Opt On Rest Pass State Eff Deps SetFx Depth Elems InFn InObj Nest
------------------------------------------------------------------------------------------------------------------------------------------------------------
SettingsPanel                  SettingsPanel                            6     1     9    5   5  2    -    0     0   0    0     0     2     5    0     0    0
Cart                           Cart                                     5     1     4    0   1  1    -    0     4   2    2     1     3     9    0     0    0
TodoList                       TodoList                                 2     2     2    0   0  1    -    0     1   0    0     0     3     7    2     2    1
Toolbar                        Toolbar                                  2     1     8    2   3  2  yes    0     0   0    0     0     2     2    1     0    0
Dashboard                      Dashboard                                1     1     5    0   0  1    -    5     0   0    0     0     1     1    0     0    0
Layout                         Dashboard                                1     1     5    0   0  1    -    4     0   0    0     0     2     2    0     0    0
Badge                          Badge                                    2     1     2    0   0  0    -    0     0   0    0     0     1     1    0     0    0
Toggle                         Clicker                                  2     1     0    0   0  0    -    0     1   0    0     0     1     1    0     0    0
Sidebar                        Dashboard                                2     1     4    0   0  1    -    0     0   0    0     0     2     4    0     0    0
TodoList.TodoRow               TodoList                                 2     1     1    0   0  0    -    0     0   0    0     0     1     1    1     1    0
Clicker                        Clicker                                  1     1     0    0   0  0    -    0     1   0    0     0     2     5    2     1    0
Label                          Clicker                                  1     1     3    0   0  1    -    0     0   0    0     0     1     1    0     0    0
IconButton                     IconButton                               1     1     3    1   1  0  yes    0     0   0    0     0     1     1    0     0    0
ToolbarGroup                   Toolbar                                  1     1    2+    0   0  0  yes    0     0   0    0     0     2     2    0     0    0
useCounter                     useCounter                               1     1     -    -   -  -    -    -     2   1    2     0     0     0    0     0    0

Threshold violations

Name                           Namespace                           Exceeded
---------------------------------------------------------------------------
Cart#useEffect#1               Cart                                complexity 10 >= 10.0 (no coverage)
SettingsPanel                  SettingsPanel                       props 9 > 7
SettingsPanel                  SettingsPanel                       boolean-props 5 > 2
Cart                           Cart                                setter-effects 1 > 0
TodoList                       TodoList                            nested-components 1 > 0
Toolbar                        Toolbar                             props 8 > 7
Dashboard                      Dashboard                           pass-through 5 > 3
Layout                         Dashboard                           pass-through 4 > 3
```

`--profile` (opt-in) also runs the Vitest or Jest tests with a render
profiler and appends `Runtime renders`: per component, the renders in the
test run, mounts, updates (re-renders), updates per mount, React's
`actualDuration` (total and max, ms) and its inline function/object props.
A component with updates >= 3x mounts that passes inline props is flagged:
the run confirms the static render-cost risk. These are test-run numbers
from a development build, not production; counts are exact and repeatable,
durations are noisy. Nothing in the project is edited: the setup and config
files are generated under `.metrics/react-profile/`. On `fixtures/react`
(durations vary):

```
Runtime renders (vitest test run; durations are React actualDuration in ms, noisy)

Component                      Namespace                           Renders Mounts Updates Upd/Mount TotalMs MaxMs Inline Flag
-----------------------------------------------------------------------------------------------------------------------------
Clicker                        Clicker                                   4      1       3       3.0   138.3 135.5      3 re-renders with inline props
Label                          Clicker                                   4      1       3       3.0    91.2  91.0      0
Cart                           Cart                                      4      2       2       1.0    46.1  42.4      0
TodoList                       TodoList                                  2      1       1       1.0   109.6 109.1      4
Toggle                         Clicker                                   2      1       1       1.0     1.0   1.0      0
TodoList.TodoRow               TodoList                                  3      3       0       0.0    56.9  55.8      2
Badge                          Badge                                     2      2       0       0.0    38.6  37.9      0
Dashboard                      Dashboard                                 1      1       0       0.0    79.6  79.6      0
Layout                         Dashboard                                 1      1       0       0.0     9.8   9.8      0
SettingsPanel                  SettingsPanel                             1      1       0       0.0    53.2  53.2      0
Sidebar                        Dashboard                                 1      1       0       0.0     7.2   7.2      0

Not rendered by the tests: Toolbar, IconButton, ToolbarGroup
```

### Duplicate JSX

`dry --jsx` (hidden flag) also compares JSX element subtrees in `.tsx`,
`.jsx` and `.js` files, inside and across components: the "extract a
component" signal. Tag and attribute names count; text, attribute values,
`key` and SVG-only subtrees (icons) do not. The largest enclosing pair is
reported, not each pair of children under it. The function report and
`dry.edn` stay as they are. The pairs come after them and go to
`.metrics/dry-jsx.edn`. Design and calibration:
[docs/design-react.md §12](docs/design-react.md#12-duplicate-jsx-dry---jsx).

```bash
coderefinery dry --jsx                                  # >= 4 elements, >= 40 nodes, score >= 0.82
coderefinery dry --jsx-min-elements 3 --jsx-min-nodes 30 --jsx-threshold 0.75 src   # looser
```

### React mutation operators

`coderefinery mutate --react` (hidden flag, a coderefinery addition) adds
React operators to the usual mutation sites: `drop render <X/>` /
`always render <X/>` for `cond && <X/>`, `swap ternary` for JSX ternaries,
`drop prop <name> from <X/>` (not `key`, `className`, `style`, handlers or
spreads), `noop onClick` (`onX={() => {}}`) and `drop dep <dep> from
useEffect` (one entry of a React hook dependency array, also in `.ts` hooks).
Sites keep crapper's form ids, so snapshots, differential reruns,
`--attribute` and `tests` work unchanged; plain `mutate` is unaffected.
On a Vitest project with `environment: "jsdom"` add `--fix-overlay`
(`--attribute` turns it on), or every mutant is reported KILLED
([DEVIATIONS.md](docs/DEVIATIONS.md) M9). Details: [docs/design-react.md §13](docs/design-react.md#13-mutation-operators-mutate---react).

```bash
coderefinery mutate --react --fix-overlay --changed --use-existing-coverage   # jsdom: --fix-overlay
coderefinery mutate --react --scan --no-coverage src/components
```

## Parity status

- **Harness**: 36 of 36 cases byte-identical to upstream (crap, dry and
  mutate × the Python, TypeScript, JavaScript and Go fixtures × 3 variants
  each). That covers exit code, stdout and all 55 `.metrics` files raw-equal;
  stderr matches in 36 of 36. CI runs this in golden mode.
- **Parsers**: coderefinery parses source with hand-written parsers that emit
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
- **Deviations**: every known difference from upstream is listed in
  [docs/DEVIATIONS.md](docs/DEVIATIONS.md), mostly input that
  tree-sitter would recover with ERROR nodes. Each opt-in fix sits behind a
  flag, such as `mutate --fix-go-coverage` and `mutate --fix-overlay`.
- **Additions**: `test`, `tests`, `crap --branches`, `dry --tests`,
  `dry --jsx`, `mutate --attribute`, `mutate --branches`, `mutate --react`
  and `mutate --min-timeout` are additive and opt-in. The
  flags are hidden from the upstream `--help` text (only the top-level
  `coderefinery --help` lists `test`, `tests` and `react`), and the default `crap`,
  `dry` and `mutate` output, exit codes and `.metrics` files stay
  byte-identical (the harness still passes 36 of 36). `react` is a separate
  subcommand that changes nothing in the other three.

## Layout

```
skills/coderefinery/ the skill: SKILL.md, LICENSE (upstream MIT), references/ (per-language,
                    testing, react, install details), scripts/coderefinery (launcher)
go.mod, Makefile    Go module github.com/matheusAle/coderefinery
cmd/, internal/     the binary (cmd/coderefinery) and its packages
tools/, testdata/   parser-parity tools (treediff, oracles) and their corpus
harness/            parity harness: run.sh, matrix.txt, golden/, cmd/compare, fetch-upstream.sh
fixtures/           the four fixture projects the harness runs on, plus setup.sh
                    and the test-ingestion fixtures (*-tests/, react/, setup-tests.sh)
bench/              coderefinery vs upstream timings (bench/RESULTS.md)
docs/               specs of the three upstream tools; ARCHITECTURE, DEVIATIONS, PARSERS,
                    PARSER-BUGS; benchmarks.md; skills-manager.md; design-tests.md;
                    design-react.md
site/               coderefinery.dev (Vite, Cloudflare Pages): public/install.sh, functions/dl (R2 downloads)
tests/              launcher_test.sh (the skill's launcher), install_test.sh (site/public/install.sh)
tools/release/      signs SHA256SUMS, writes latest.json, generates the signing key
.github/workflows/  ci.yml (tests, signing key, parity), release.yml (tag vX.Y.Z → R2 + GitHub
                    release), site.yml (site/ → Cloudflare Pages)
upstream/           gitignored: upstream checkouts made by harness/fetch-upstream.sh
```

## Development

Every script sources `harness/env.sh`, which keeps Go, npm and pip caches and
venvs under `.local/`. Its default `REPO_ROOT` is the author's checkout path, so
elsewhere export `REPO_ROOT=$PWD`, and `REPO_GOROOT_BIN=$(go env GOROOT)/bin`
when Go doesn't come from asdf, before running anything.

```bash
make ci                    # gofmt, go vet, go test ./..., build
tests/launcher_test.sh     # the skill launcher's resolution order, download and checksum paths
tests/install_test.sh      # site/public/install.sh against a file:// release

fixtures/setup.sh          # once: fixture venv (pytest, coverage), node_modules
harness/run.sh check       # coderefinery vs golden: expect SUMMARY ... cases=36 PASS=36
```

Golden mode needs only the fixtures. Pytest prints its platform and Python
version in the recorded stdout, so a check matches on macOS with Python
3.12.3 (the CI parity job pins it). The `live`, `record` and `selftest` modes
run the Python originals, so fetch them first:

```bash
harness/fetch-upstream.sh  # clones crapper/dryer/mutator at the pinned commits into upstream/, with venvs
harness/run.sh live        # coderefinery and upstream side by side
```

See [harness/README.md](harness/README.md) for the matrix, the flags and the
normalisation rules.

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
