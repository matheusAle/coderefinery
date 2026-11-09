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
  coderefinery measure   # run each module's tests once: results, coverage, per-test footprints, mutants
  coderefinery assay     # judge the code: CRAP, duplicates, duplicate JSX, React metrics
  coderefinery refine    # judge the tests: gaps, kills, footprints, duplicated tests, levels
  ```

  CRAP, duplicate scores and mutant outcomes are the values of Uncle Bob's
  [crapper](https://github.com/unclebob/crapper),
  [dryer](https://github.com/unclebob/dryer) and
  [mutator](https://github.com/unclebob/mutator), checked case by case by a
  value oracle ([Value oracle](#value-oracle)). It needs no Python and no
  tree-sitter.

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
  [Releases](https://github.com/matheusAle/coderefinery/releases), check it against
  `SHA256SUMS`, and put `coderefinery` on your `PATH`.
- **go install** (Go 1.26+):
  `go install github.com/matheusAle/coderefinery/cmd/coderefinery@latest`
- **From source**: `make build`, which writes `bin/coderefinery`.
  The Makefile sources `harness/env.sh` (see [Development](#development)).

`coderefinery --version` prints the version.

## Usage

Run from the project root (or pass `--root`). Each command takes `--help`.

```bash
coderefinery measure --per-test --mutants   # once per change: results, coverage, footprints, kill matrix
coderefinery assay                          # code quality; exit 3 when a finding is over its threshold
coderefinery refine                         # test relevance; exit 3 on a survivor, a useless or shadowed test
coderefinery diff                           # the ratchet: fail only on what this change made worse than its base
coderefinery history                        # how the totals evolved, one row per snapshot
coderefinery decide accept <id> --why "..." # accept a finding on the record: it no longer gates
```

`measure` is the only command that runs tests. `assay` and `refine` read the
store and never run anything; a section whose data was not measured says so
(`not judged: ... run coderefinery measure --mutants`) instead of guessing.

| command | does | writes |
|---|---|---|
| `measure` | runs each module's tests once (plus per-test, mutants, React renders on request) | the store's layers |
| `assay` | CRAP per function, duplicate functions, duplicate JSX, React component and hook metrics | findings |
| `refine` | survivors and untested arms, tests that kill nothing or are shadowed, footprint advice, duplicated tests, test levels | findings |
| `diff` | the ratchet: compares the working tree's findings with the base snapshot's, finding by finding (`--base REF`, `--base-bundle FILE\|URL`, `--no-measure`) | a history line |
| `history` | one row per snapshot, newest first, and the trend of the totals (`--metric`, `--since`, `--limit`) | – |
| `decide` | `accept` / `revoke` a finding with who and why (and `--expires`), `list [--stale]`, `prune` | `.coderefinery/decisions/decisions.jsonl` |
| `export` | the snapshot as JSON (`--json [FILE\|-]`), a SQLite copy (`--sqlite FILE`), a single-snapshot bundle (`--bundle FILE\|URL`) | the export |
| `update` | replaces this binary with the latest release (`--check`: only say whether there is one) | the binary |
| `version` | prints the version (also `--version`) | – |

Global flags: `--root PATH`, `--config FILE`, `--set key=value` (repeatable),
`--json` (stdout is one JSON document, `{"schema":1,"command","snapshot","sections","findings","not_judged"}`),
`--verbose`, `--quiet`. Text goes to stdout, test output and progress to stderr.

| exit | meaning (every command) |
|---|---|
| 0 | ok; no unaccepted finding at or over a threshold |
| 1 | usage, config, git or internal error (one line `coderefinery: <msg>`) |
| 2 | cannot measure: a test or build failed, the runner wrote no results, or a tool is missing (one line names what to install); other modules are still stored |
| 3 | gate failed: an unaccepted finding at or over its threshold (`diff`: a regression against the base) |
| 4 | not judged: a section named in `--only`, or a layer `gate.require` lists, is missing (`diff`: a section judged on one side only) |

`--report-only` (assay, refine, diff) exits 0 even with findings.

Everything coderefinery writes lives in `.coderefinery/` at the root:
`coderefinery.db` (the store: SQLite, a rebuildable cache, never committed),
`work/` (raw reports, generated collector files, mutation workers, cleared per
run; diff's base checkout and the base snapshot it keeps), the optional, committed `config.json`, and the committed text record:
`history/<YYYY-MM>.jsonl` and `decisions/decisions.jsonl` (one JSON line per
event; the store indexes them and re-imports a file whenever it changed, after
a checkout, a merge or a hand edit). Ignore the store in git with exactly this
block (a plain `.coderefinery/` line could not re-include the config):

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
key is an error), for example `{"thresholds": {"crap": 8}, "measure":
{"test-command": {"svc": "make test-ci"}}}`. `--set` addresses the same dotted
keys (`--set thresholds.crap=8`, `--set react.props=null`). Defaults:
`thresholds.crap` 10 (a function offends at ≥), `thresholds.dry` and
`thresholds.jsx` 0.8, `dry.min-lines`/`min-nodes` 4/20, `jsx.min-elements`/`min-nodes`
4/40, `react.<metric>` (below), `refine.own-coverage`/`own-score`/`same-path`
0.8/0.8/0.9, `gate.require` `[]` (e.g. `["coverage","mutants"]` turns "not
judged" into exit 4), `diff.base` `origin/main`, `ratchet.worsened` `"warn"`
(or `"fail"`). Every key: `docs/design-cli.md` §2.8.

Supported languages: Python, TypeScript/TSX/JavaScript, Go, Java, Rust and
Clojure (measure runs Kaocha with kaocha-junit-xml and kaocha-cloverage; that
plan is tested with a stand-in, not yet against a live Clojure toolchain). How the skill acts on each
result: [skills/coderefinery/SKILL.md](skills/coderefinery/SKILL.md).

## Measure

`coderefinery measure` runs each module's tests once and stores what they do
in `.coderefinery/coderefinery.db`:

```bash
coderefinery measure                 # results (JUnit / go test -json) + line and branch coverage
coderefinery measure --per-test      # + per-test footprints: lines, arms and direct targets of each test
coderefinery measure --mutants       # + the kill matrix (=changed, the default, or =all)
coderefinery measure --renders       # + React render counts (Vitest/Jest modules that depend on react)
coderefinery measure --plan          # print modules, commands and reuse decisions; run nothing
coderefinery measure --changed       # only modules with added, modified or untracked files
coderefinery measure --base main     # impact mode: only the tests the change can affect; the rest carried
```

A module is the nearest project marker above its files (`pyproject.toml`,
`go.mod`, `package.json`, `pom.xml`/`build.gradle`, the cargo workspace). A
module whose inputs are unchanged (its files, root lockfiles, the toolchain
versions) reuses its stored runs instead of re-running (`python .: reused
4f1c…`); `--fresh` re-runs. Other flags: `--repeat N` (status changes mark
tests flaky), `--test-command CMD` (writes JUnit or `go test -json` to
`$CODEREFINERY_RESULTS`, coverage to `$CODEREFINERY_COVERAGE_DIR`; also per
module dir with the config key `measure.test-command`), `--no-coverage`,
`--keep-raw` (raw reports, generated files and the per-test
`footprints.json` under `.coderefinery/work/raw/`).

`--mutants[=changed|all]` stores the kill matrix. Every mutant runs in a copy
of the project under `.coderefinery/work/workers/` (sources and tests copied,
dependency dirs linked; removed when measure ends), after a canary run of the
unmutated copy whose failing tests are reported and never credited with a
kill. Every kill is credited to the tests that failed (`<timeout>` and
`<build>` when none did). With `--per-test` each mutant runs only the tests
that execute it, and survivors are confirmed with the full suite, so the
outcomes equal a full-suite run. `changed` keeps the outcomes of functions
unchanged since the last mutants run (a kill is kept only while its killer
test still exists); `all` re-runs every site. `--lines N,...` limits the
sites, `--include-uncovered` also runs sites no test covers, `--max-workers`,
`--timeout-factor` and `--min-timeout` tune the runs. Files that import
`react` also get the React operators ([below](#react-mutation-operators)).
Tools that watch the tree (tsc, eslint, IDE indexers) should exclude
`.coderefinery/`.

| language | what measure runs | per-test footprints | coverage granularity |
|---|---|---|---|
| Python | pytest (one `--cov` per top-level package, pytest-cov contexts), or `coverage run -m pytest` | pytest-cov 2.8+ with coverage.py 5+ (branch arms from 6.5) | branch (coverage.py arcs) |
| Go | `go test -json` per module, import paths mapped to files through `go.mod` | each test in its own process through `go test -exec` | block |
| TypeScript/JavaScript | `npm test` with Vitest, Jest (jest-junit) or Mocha (mocha-junit-reporter + c8); node:test with its junit and lcov reporters | Vitest and Jest | branch (Istanbul arms) |
| Java | Maven Surefire + JaCoCo (the project's own `prepare-agent` reused); Gradle `test jacocoTestReport` | Maven + JUnit Platform | branch-count (JaCoCo) |
| Rust | cargo nextest under cargo llvm-cov, one module per cargo workspace | a profile per test through a generated target runner | region |

### Impact mode (`--base`)

`measure --base REF` measures the working tree against the snapshot of
`git merge-base HEAD REF` (the store's, or `--base-bundle FILE|URL`, a bundle
of that commit or of an older ancestor). A module with unchanged inputs is
reused; in a changed one only these tests run, and `--plan` lists each with
why:

- every test of a new or changed test file;
- tests whose stored footprint runs a function the change edits (an inserted
  line counts for its enclosing function);
- tests with no footprint, and tests using a deleted file;
- when only a source file's coverage is needed (a new file no test runs, a
  rename), the cheapest test.

Every other test's result, footprint, targets and coverage is carried from the
base onto the head (renamed paths, lines shifted through the diff, arms
matched by their place), so assay and refine see a complete snapshot: on the
footprints fixtures it equals a full run, layer by layer and finding by
finding. With `--mutants`, only the functions the change edits are mutated;
other sites keep the base's outcome unless a new or changed test covers them.
The whole module runs when a build or test-config file changed
(`impact.full-run-on`), a non-source file changed (a test may read it), a test
helper without tests changed, the base has no per-test footprints for it, or a
carried row cannot be mapped exactly (the note says which). Files matching
`impact.ignore` (`**/*.md`, `docs/**`) never count. `diff` measures the head
this way.

coderefinery never installs a runner or plugin: when one is missing the
module is listed as `cannot measure` with one line naming what to install,
and measure exits 2 (other modules are still stored). coverage.py before 5.0
has no `coverage json`: the results are stored without coverage.

## Assay

`coderefinery assay` judges the code from its source and what `measure`
stored; it never runs tests:

```bash
coderefinery measure && coderefinery assay   # CRAP, duplicates, duplicate JSX, React metrics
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
snapshot (else the newest measured one) and is read the way crapper reads
its reports, so CRAP values are upstream's for the same coverage. Without
coverage (no `measure`, `--no-coverage`, an unmeasured module) CRAP is N/A
and a function offends at CC ≥ `thresholds.crap`; a file changed since
measure is N/A until it is measured again. Findings carry an 8-character id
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
coderefinery measure --per-test --mutants   # once: results, coverage, footprints, kill matrix
coderefinery refine                         # every section
coderefinery refine --only kills,dups       # some sections; a named one whose layer is missing exits 4
coderefinery refine --group                 # one row per parametrized test
coderefinery refine --changed               # list findings in changed files only (the math covers every test)
```

| section | what it judges | layers | gates |
|---|---|---|---|
| `gaps` | surviving mutants; uncovered mutants and untested arms of decisions a test reached (`if total >= 100 · false arm never taken`, `block 13-15 never executed`) | coverage, mutants | survivors |
| `kills` | kills, unique kills, the greedy covering set; tests that kill nothing and tests shadowed by the ones the suite keeps | results, mutants | zero-kill, shadowed |
| `footprints` | re-tested dependency, only guard, same path, same assertion (`docs/design-footprints.md`) | footprints (+ mutants) | advice |
| `dups` | test functions with the same structure (empty and `@Disabled`/`#[ignore]`/skipped stubs left out) | none | pairs at `thresholds.dry` |
| `levels` | the same function killed at several test levels: keep the lower one, or push a test down | results, mutants | advice |

Go fuzz seeds fold onto their fuzz target (one row per target); tests the
mutation canary found worker-unstable, failing or skipped tests are listed
apart and left out of the math. Code a test's pytest fixtures ran in setup
is not a dependency the test re-tests. On `fixtures/python-footprints` after
`measure --per-test --mutants`:

```
Kills: 8 tests, 6 killed mutants (6 attributed) · 1 kills nothing, 4 shadowed
ID        Test                                                           Kills  Unique  Fns  Level         Shadowed by
4e7df873  tests/test_quote.py::test_vip_quote_total                          3       0    3  integration~  tests/test_quote.py::test_shipping_is_free_from_100, tests/unit/test_pricing.py::test_vip_customers_get_their_rate
...
31aeafc6  tests/unit/test_pricing.py::test_negative_totals_are_rejected      0       0    0  unit          (no kills; runs 2 fns)
```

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
after `measure --no-coverage --renders`:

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

`measure --renders` runs the Vitest or Jest tests once more, without
coverage, with a React DevTools-hook profiler as the first setup file; the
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

## Diff and the ratchet

A ratchet turns one way. `coderefinery diff` does not ask "is this codebase
good enough?", an absolute target a legacy codebase fails on day one. It asks
"does this change make it worse than its base branch?":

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

The same holds for every gate kind: a new duplicate pair, a new surviving
mutant, a new test that kills nothing or is shadowed. A change that makes an
existing finding worse without adding one (`parse()` from CRAP 12 to 30, a
function's mutation score from 90% to 60%, a test the base had now shadowed by
a new one) is **worsened**: reported and passing by default
(`ratchet.worsened` `"warn"`). With `--set ratchet.worsened=fail` (or in the
config) it fails like a new offender. Accepted findings (`decide accept`) never
fail and are listed with who and why.

A function the base never mutation-tested (CI mutates only the functions a
change edits) is mutated in full the first time a change edits it, and the
base has no verdict on its survivors. A survivor on a line the change added or
modified is **new** and fails; one on a line it did not touch is **newly
judged**: listed (`ratchet: PASS · 2 newly judged · 1 fixed`, then a `Newly
judged` table) and never failing, whatever `ratchet.worsened` says. Once the
base has mutated that function the usual rules apply: the same survivor is
unchanged, a new one fails wherever it is.

```
$ coderefinery diff --base main
diff · base main (merge base 19725ec8ed, from store) → head tree b16a131c574f (dirty)
ratchet: FAIL · 1 new · 1 worsened · 2 fixed · 1 unchanged

Totals (base → head)
  CRAP ≥ 10 functions     3 → 3
  duplicate pairs ≥ 0.80  1 → 0  (-1)

New: fails the ratchet (1)
ID        Where       Finding                               Before  After  Note
58068d81  calc.go:66  crap:calc.go#example.com/proj/Parse2       -  182.0

Worsened: reported, passes (ratchet.worsened=warn) (1)
ID        Where      Finding                              Before  After  Note
4751cf80  calc.go:6  crap:calc.go#example.com/proj/Parse   110.0  156.0

Fixed: the floor moves when this merges (2)
…
Unchanged: old debt, not this change's (1)
  --verbose lists them
```

How it compares: the base is `git merge-base HEAD <ref>` (`--base REF`, default
`diff.base`, `origin/main`, falling back to `main`). Finding keys hold no line
numbers, so edits around a finding keep it. Renamed files keep their findings
(`git diff -M` maps base paths onto head paths), and so does a function moved to
another file when it is the only candidate. The working tree is measured at the
levels the base holds (`--no-measure` runs no test), then assayed and refined.

The base snapshot is the baseline: there is no baseline file. It comes from
the first of these:
1. the store, when it holds a judged snapshot of the base commit;
2. `--base-bundle FILE|URL`, a snapshot CI exported with `export --bundle`;
3. the last diff's measurement of the same base;
4. a temporary `git worktree` of the base commit under
   `.coderefinery/work/base`, measured there and removed afterwards (slow).

A gate section judged on one side only (e.g. the base has mutants, the working
tree was not measured with `--mutants`) cannot be compared: exit 4 with the
command that adds the layer. When it is the base that lacks the section,
findings in the lines the change wrote still count as new. `--json` gives the
envelope with every entry, the totals and the not-judged sections under
`sections.ratchet`. Each run appends a `diff` line to the history (totals,
`regressions`, and the count of each class).

### The ratchet in CI

coderefinery talks to no server: the contract is a file or a URL. Your base
branch exports its snapshot as a bundle, your CI's own storage (an artifact, a
cache, a bucket) keeps it under the commit, and a pull request diffs against
the bundle of its merge base.

On every push to the base branch:

```bash
coderefinery measure --per-test           # the levels pull requests are judged at
coderefinery assay --report-only          # the base's debt is the floor, not a failure
coderefinery refine --report-only
coderefinery export --bundle store.bundle # or an HTTP PUT URL (e.g. presigned)
# keep store.bundle under $(git rev-parse HEAD)
```

On every pull request (checked out with full history):

```bash
base=$(git merge-base HEAD origin/main)
# fetch the bundle kept under $base into store.bundle (or pass a GET URL)
code=0
coderefinery diff --base "$base" --base-bundle store.bundle > ratchet.txt || code=$?
cat ratchet.txt >> "$GITHUB_STEP_SUMMARY"
exit $code                                # 3 new (fails), 4 not judged, 0 pass (worsened is reported)
```

How `--base` saves time: diff measures the pull request at the base's
levels in impact mode, so a change runs the tests whose footprint reaches
what it edits, plus its new and changed tests, and (with `--mutants`) mutates
only the functions it edits; everything else is carried from the bundle. On
the footprints fixtures a one-function change runs 7 of 8 tests, a test-only
change 4, a new uncovered file 1. To keep mutants cheap on the base branch
too, measure each push against the previous push's bundle:

```bash
coderefinery measure --per-test --mutants --base "$previous" --base-bundle previous.bundle
```

Without a previous bundle (the first push) leave `--mutants` out: with no
outcomes to carry, every site would run.

In GitHub Actions, `actions/cache` is enough: save `store.bundle` on the base
branch with key `coderefinery-${{ github.sha }}`, restore it in the pull
request with key `coderefinery-<merge base>` (a pull request can read its base
branch's caches). The bundle must hold the merge-base commit, else diff stops
with exit 1. With no bundle for it, drop `--base-bundle`: diff measures the
base in a temporary checkout (slower, and only results and coverage on a fresh
runner), or pass `--base` an older base-branch commit that has a bundle and is
an ancestor of HEAD. A bundle is the gzipped single-snapshot store, ~3 MB for
this repository at `--per-test`; it holds your measurements, so keep it private.

coderefinery runs this on itself: the `ratchet` job of
[`.github/workflows/ci.yml`](.github/workflows/ci.yml) publishes main's bundle
to a private R2 prefix and gates every pull request with it
([docs/release.md](docs/release.md#store-bundles-ci)).

## History

Every `measure`, `assay` and `refine` run appends one line to
`.coderefinery/history/<YYYY-MM>.jsonl`:

```
{"schema":1,"at":"2026-11-08T21:57:37Z","commit":"7b0fc6c9…","tree":"b12fb348…","branch":"main","event":"assay","tool":"v0.3.0","layers":["coverage","footprints","mutants","results"],"totals":{"crap_over":0,"dup_pairs":0,"functions":5,"jsx_pairs":0,"react_violations":0}}
```

measure totals `tests`, `suite_s`, `mutants`, `killed`, `survived`,
`uncovered` and `score` (killed / mutants, %); assay and refine count the
findings over threshold of every kind they judged (`crap_over`, `dup_pairs`,
`jsx_pairs`, `react_violations`, `survived`, `uncovered`, `untested_arms`,
`zero_kill`, `shadowed`, `dup_test_pairs`, advice kinds), so a line also says
what was judged. `coderefinery history` folds the lines into one row per
snapshot (commit and tree), newest first, and prints the trend from the
oldest row shown to the newest:

```
When              Commit        Branch  CRAP≥  Dups  JSX  React  Score%  Survived  Zero-kill  Shadowed  Dup tests  Tests  Suite s  Layers
2026-11-08 21:57  7b0fc6c95a0a  main        0     0    0      0     100         0          1         4          0      9     0.43  coverage,footprints,mutants,results
2026-11-08 21:57  94d8f04118ee  main        0     0    0      0    85.7         1          1         4          0      8     7.39  coverage,footprints,mutants,results

trend 94d8f04118ee → 7b0fc6c95a0a: Score% 85.7 → 100 (+14.3) · Survived 1 → 0 (-1) · Tests 8 → 9 (+1) · Suite s 7.39 → 0.43 (-6.96)
```

(fixtures/python-footprints, then a test that kills its survivor.)

`--metric NAME` prints one total per snapshot with its change, `--since
YYYY-MM-DD` and `--limit N` (default 20) narrow, `--json` gives the rows and
the lines.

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
`"status": "accepted"`, and never fails assay, refine or diff; from the day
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
writes the snapshot alone as a gzipped SQLite file or HTTP PUT (a CI cache).
`--snapshot ID` picks another snapshot.

## Value oracle

coderefinery does not reproduce upstream's CLI, output or `.metrics/` files;
it reproduces its values. `harness/` runs the value oracle
([harness/README.md](harness/README.md)): on the fixture projects, `measure`,
`assay` and `export --json` against values recorded from the pinned upstream
crapper, dryer and mutator: per function CC, coverage and CRAP; per duplicate
pair the score; per mutation site the outcome. Today: 92 cases, 82 identical
and 10 listed deviations, each with its reason
([docs/DEVIATIONS.md](docs/DEVIATIONS.md)): upstream bugs (mutator finds no Go
coverage when the module path does not mirror the directories), measure
running a module's whole suite where mutator runs one package, JS/TS
coverage collected by measure's own instrumentation (the CRAP formula is
proven on crapper's own coverage report), and a fixture with no
`package.json`, which measure leaves unmeasured where crapper scores 0 %.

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
go.mod, Makefile    Go module github.com/matheusAle/coderefinery
cmd/coderefinery    the binary: dispatch, the hidden __go-exec route, end-to-end tests
internal/cli        the command surface: global flags, flag parser, exit codes, commands
internal/measure    measure: modules, language plans, input hashing, reuse, the run loop
internal/store      the SQLite store (schema, layers, bitsets, history/decision text, GC)
internal/history    history lines (totals per run) and their fold; internal/decisions the
                    decision state (accept, revoke, expiry, stale) every gate reads
internal/assay      assay; internal/refine refine; internal/report text tables and JSON;
                    internal/findings finding kinds and keys; internal/export export
internal/diff       diff: the change set from git (hunks, line map, renames), the base
                    snapshot (store, bundle, checkout) and the ratchet's classification
internal/...        crap (complexity, CRAP), dry (duplicates), mutate (sites, workers,
                    attribution), footprint (per-test collectors), react, lang/* (parsers)
tools/, testdata/   parser-parity tools (treediff, oracles) and their corpus
harness/            value oracle: run.sh, oracle.txt, values/, cmd/oracle, fetch-upstream.sh
fixtures/           the fixture projects the oracle and the end-to-end tests run on,
                    plus setup.sh and setup-tests.sh
bench/              coderefinery vs upstream timings (bench/RESULTS.md)
docs/               design-cli (the CLI and the store), ARCHITECTURE, DEVIATIONS (oracle
                    deviations), PARSERS, PARSER-BUGS, design-tests, design-footprints,
                    design-react, benchmarks, product-direction; spec-* (upstream reference)
site/               coderefinery.dev (Vite, Cloudflare Pages): public/install.sh, functions/dl (R2 downloads)
tests/              launcher_test.sh (the skill's launcher), install_test.sh (site/public/install.sh),
                    dl_test.mjs (functions/dl never serves stores/)
tools/release/      signs SHA256SUMS, writes latest.json, generates the signing key
.github/workflows/  ci.yml (tests, signing key, Python footprints matrix, value oracle, ratchet:
                    coderefinery on itself with store bundles in R2, via .github/stores.sh),
                    release.yml (tag vX.Y.Z → R2 + GitHub release), site.yml (site/ → Cloudflare Pages)
.coderefinery/      config.json: what the ratchet job measures (the root Go module)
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
