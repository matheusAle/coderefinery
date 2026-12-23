# design-footprints: per-test footprints crossed with the kill matrix

Status: core (`internal/footprint`), the Python collector (§6), the Go collector (§6b), the
JS/TS collector for Jest and Vitest (§6c), the Java collector for Maven (§6d) and the Rust collector (§6e) are built; Gradle, Mocha and node:test collectors are later waves (§8).
Each `coderefinery measure --suite NAME --per-test -- <command>` call collects them into the store's
footprints layer of its (project, suite) (level 1, `docs/design-cli.md` §2.2; `docs/design-monorepo.md`
§4); `coderefinery refine --only footprints` reports the findings (§2) and `measure --mutants` narrows
each mutant to the tests whose footprint covers it. Since the monorepo phases footprints are repo-wide:
a test's footprint names every source file it executes, whichever project holds it, and targets resolve
through workspace imports (design-monorepo §8.3), so the findings cross projects (`only guard:
packages/core toCents ← apps/web test/price.test.js`). Where this doc says "module", read the call's
(project, suite): the collectors run once per call. Test results and
the kill matrix: `docs/design-tests.md`. Research and measurements:
`docs/research/coverage-{python,go,js,java,rust}.md`.

## 1. What is computed

Per test T (a case of the results, `internal/testresult` id):

- **covered(T)**: the lines and units T executes. A unit is a branch arm, block, region or probe,
  labelled with the granularity the tool really has (§3).
- **targets(T)**: the functions T's body calls directly (Python: measured at run time; Go: read
  statically from the test body, §6b; JS/TS: read from the test's callback, §6c; Java: read from the
  `@Test` method, §6d; Rust: read from the `#[test]` fn body, §6e; other languages: §8).
- **deps(T)** = functions covered by T that are not targets. A function is covered by T when T
  executes one of its units, or a line of its body (its first line is left out: a Python `def` line
  runs at import).
- **own(f)** = the tests that have f as a target. **kills(T, f)** = the mutants of f (mutate's
  namespace + form) that T kills; **kills(own(f), f)** is their union over own(f).

Functions are crap's (`crap.FunctionsInFile`), named `namespace/name`
(`shop.pricing.PricingService/price`), the same functions mutate names its forms after. A unit maps
onto a function by its line (innermost span), and onto the decision and arm crap counts by the
rules of design-tests §6 (`internal/branch`; arcs via `branch.ArcArm`).

## 2. Findings (`refine --only footprints`)

| finding | rule | action |
|---|---|---|
| **Re-tested dependency** | f ∈ deps(T); kills(T, f) ≠ ∅ and ⊆ kills(own(f), f); own(f) ≠ ∅, own coverage of f ≥ `refine.own-coverage` (0.8) and own mutation score of f ≥ `refine.own-score` (0.8) | T re-checks what f's own tests already check: assert T's own behaviour, or stub f |
| **Only guard of a dependency** | f ∈ deps(T); kills(T, f) − kills(own(f), f) ≠ ∅ (no threshold; own(f) may be empty) | move the check down into f's unit tests (keep-lower), then T may stop asserting it |
| **Same path, same checks** | A, B with different bases (parametrized cases are already one test), equal non-empty kill sets, a shared weighty target, Jaccard over covered units ≥ `refine.same-path` (0.9); over lines when neither covers a unit | merge or parametrize. Same path with different kills is fine |
| **Same assertion** | an assertion fingerprint present in ≥ 2 test bases that share a weighty target | parametrize, or keep one |

- **Own coverage of f**: the share of f's units covered by the union of own(f); a function with no
  unit uses its body lines. **Own mutation score**: mutants of f killed by own(f) / all recorded
  mutants of f (killed or survived).
- **Weighty target**: a function with at least one unit or one mutant. Sharing a plain constructor
  or accessor (`__init__`) is not sharing behaviour. A Go block counts only inside a decision arm:
  every Go function has an entry block, so straight-line code (a `New` constructor) is not weighty.
- **Assertion fingerprint**: the assertion node normalized by `dry.Normalize` (names → `:symbol`,
  literals → `:literal`, called names kept) and printed by `dry.Pr`; no forked normalizer. An
  assertion that calls nothing (`assert total == 5`) says nothing about the code it checks and is
  skipped. Python: `assert` statements holding a call, and `assert*` method call statements
  (`self.assertEqual`, `mock.assert_called_with`) whose arguments hold a call, in the test
  function's body (nested `def`/`class` excluded; the function is found by name without `[params]`
  inside the classes of its suite). Go: in the test function (`TestX` of `TestX/sub`, closures
  included), every `if` whose then block reports a failure (`t.Error*`, `t.Fatal*`, `t.Fail*`) and
  whose initializer or condition holds a call, and every testify `assert.`/`require.` call
  statement whose arguments after `t` hold a call. JS/TS: in the test's `it`/`test` callback (found as for the
  targets, §6c), expression statements `expect(<args holding a call>)…` (the whole chain,
  `await` allowed), `assert(…)`/`assert.x(…)` and `t.x(…)` whose arguments hold a call. Java: in
  the `@Test` method (found by its class chain and name; lambdas included), expression statements
  whose call chain starts with `assert*` (unqualified or on a class): JUnit `assertEquals`/
  `assertTrue`/`assertThrows`… with an argument holding a call, AssertJ `assertThat(<call>).isX(…)`
  (the whole chain), Hamcrest `assertThat([reason,] <actual holding a call>, matcher)`. Rust: in
  the `#[test]` fn (nested fn items excluded), `assert!`/`assert_eq!`/`assert_ne!`/`debug_assert*!`
  whose token tree holds a call (`assert!(matches!(parse(x), Ok(_)))` too; a capitalized callee,
  `Ok(..)`, is a constructor); a unit test's file, which the results do not name, is found from its
  id (§6e). Other languages register a finder in `assertionFinders`.
- Only passing tests count: flaky, failing, skipped and worker-unstable tests and ids missing from
  the results are left out. Code a test reached only in
  pytest fixture setup is not one of its dependencies (§6). **Setup code** is a function the fixtures run for at
  least half of the tests that run it (`Report.Setup`): a test that runs it in its body (flask's
  `app = Flask(__name__)`) reaches it as the fixtures do, so it is no re-tested dependency, two tests
  whose shared targets and kills are all setup code are no same-path pair, and refine's levels leave
  it out (2026-11-09: 103 of flask's 109
  re-tested rows were `get_debug_flag` reached this way). Same-label targets (Rust `impl From<A> for
  T` and `impl From<B> for T`, both `T/from`) are narrowed to the ones the test's footprint ran. Everything is per case over the whole
  matrix; `--changed` only narrows what is shown (a finding stays when one of its tests is shown),
  `--group` does not regroup the footprint section. A file changed since measure is left out with a
  note.

**Advice, never a gate.** The findings have legitimate exceptions (a seam test that must assert
through a dependency, a deliberately duplicated smoke check), so they never count towards exit 3,
which stays "a test kills nothing or is shadowed" (design-tests §4). Keys: `retested:…`,
`only-guard:…`, `same-path:…`, `same-assertion:…` (design-cli §4.3). The section needs the
footprints layer; without the mutants layer only same assertion is judged (and naming the section
in `--only` exits 4, unless a gate finding makes it 3). A section not judged names the command that
adds every missing layer, e.g. `missing footprints+mutants: run coderefinery measure --per-test
--mutants`.

## 3. The footprint doc and its store tables

Every collector builds one `footprint.Doc` per module (`internal/footprint/model.go`). Paths are
repo-relative POSIX; test ids are the canonical `testresult` ids (the JUnit model id, with the module
prefix `Rebase` adds); test files never appear in `files`. measure writes the doc, as JSON, to
`.coderefinery/work/raw/<lang>[/<slug>]/footprints.json` (format 1, kept only with `--keep-raw`):

```json
{"format": 1, "language": "python", "module": ".", "tool": "coverage.py 7.17.1 (pytest-cov contexts)",
 "granularity": "branch", "targets": "function",
 "files": {"src/shop/pricing.py": {
    "lines": [4, 5, 6, 8, 9, 10],
    "units": [{"id": "9>10", "kind": "arc", "line": 9, "to": 10}, {"id": "9>11", "kind": "arc", "line": 9, "to": 11}]}},
 "tests": {"tests/test_quote.py::test_vip_quote_total": {
    "covered": {"src/shop/pricing.py": {"lines": [6, 9, 11, 12], "units": ["9>11", "11>12"]}},
    "targets": [{"file": "src/shop/quote.py", "line": 8, "name": "quote"}]}}}
```

| field | meaning |
|---|---|
| `granularity` | `branch` (an arm of a decision) · `block` · `region` · `probe` · `branch-count` · `line` (lines only, no unit: a degraded Python collector, §6); `files[f].granularity` overrides it per file (Rust: `region` and `branch` in one crate) |
| `targets` | `function` (a target names a function by a line inside it; Python gives the code object's first line, the decorator line of a decorated function, and `name`) or `file` (a target without `line` = every function of the file) |
| `files[f].lines` | executable lines (coverage.py: executed ∪ missing) |
| `files[f].units[]` | `id` (unique in the file, stable while the file is unchanged), `kind` (`arc`, `block`, `else`, `region`, `branch`, `probe`), `line` (1-based; an arc's from line), optional `col`, `end_line`, `end_col`, `to` (arc target; negative = leaves the code object starting at -to), `arm`/`of` (typed branch arm k of n, 1-based), `type` (the tool's decision type: Istanbul `if`, `cond-expr`, `binary-expr`, `switch`, `default-arg`) |
| `tests[t].covered[f]` | the lines and unit ids t executed in f (sparse: files it did not touch are absent); `setup_lines`/`setup_units`: the part only pytest fixture setup/teardown ran (§6) |

Unit id conventions: Python arc `from>to` (`9>11`, `13>-8`); Go block `l.c-l.c` and derived implicit
else `l.c!else` (the `if`'s position); Istanbul `<type>@<line>#<rank>.<k>` (the decision's mapped line,
its rank among that type's decisions on the line, the arm); JaCoCo `<classId>:<probe>`; llvm-cov region
`l1:c1-l2:c2` (kind `region`), branch outcome `l1:c1-l2:c2#t|f` (kind `branch`, type `condition`, arm 1
true / 2 false of 2).

**In the store** (`docs/design-cli.md` §3.4), one footprints run per module (layer `footprints`,
producer 2), written in the same transaction as its tests:

| doc part | table |
|---|---|
| `files[f].units` | `unit` rows of the file version (`uid` = the unit id, ordinals append-only per file version) |
| `tests[t]` | `test` rows of the footprints run (a footprint id the results lack is added as a passing test) |
| `tests[t].covered[f]` | `footprint(test_id, fv_id, lines, units, setup_lines, setup_units)`: little-endian bitsets over line numbers and unit ordinals |
| `tests[t].targets` | `target(test_id, fv_id, line, name, func_id)`: line 0 = the whole file |

The universe (lines and units of each file) is also the coverage layer's `cov` row when the plan's
coverage reader shares the collector's unit ids, which every built plan does, so coverage and
footprints name a unit alike. Files under `.coderefinery/` are dropped.

## 4. What measure --per-test prints

`--per-test` replaces the plain run with the collecting one (one run: the results and coverage
come from it too). Per module, measure's summary adds a line `<lang> <module>: <note>` when the
collector degraded; the run's exit status never changes for it:

- a language or runner without a collector: `no per-test footprints for <lang> yet: level 0 data
  only`, `<runner> has no per-test collector (Jest and Vitest have one): level 0 data only`,
  `node:test has no per-test collector: level 0 data only`, `Gradle has no per-test collector yet
  (Maven has one): level 0 data only`, `no per-test footprints with a test command`;
- a collector that ran but could not build the doc: `no footprints: <why>` (the footprints run is
  stored with status `error`), e.g. Python `no footprints: no per-test contexts (they need coverage.py
  5+ and pytest-cov 2.8+): run <py> -m pip install -U coverage pytest-cov`; Mocha `no footprints:
  mocha has no per-test collector yet (Jest and Vitest have one)`; the JS/TS safety net (§6c) `no
  footprints: per-test counters do not add up to the coverage report (<n> arms differ; first: …)`;
  Java `no footprints: no per-test sessions: the JaCoCo agent or the listener did not run (a pom
  <argLine> without @{argLine}, or a provider other than the JUnit Platform)`; Rust `no footprints:
  the coverage report maps no source file under <dir> (were the test binaries built from another
  copy of the crate?)`;
- degraded Python footprints: one `line footprints only, no branch arms: …` note (§6, tiers).

A collector that cannot be set up keeps the call at level 0 with a note and the footprints layer
`error` (exit 0): JS/TS `cannot set up per-test footprints: Vitest <v> has no ast-v8-to-istanbul: npm i -D
@vitest/coverage-istanbul@<v> (level 0 data only)` (Vitest < 3.2 with coverage-v8 only); Rust `cannot set up
per-test footprints: cargo llvm-cov show-env: <error>` and `… no llvm-cov in <sysroot bin>: rustup component
add llvm-tools-preview`. Java without a JDK is "cannot measure" (exit 2, one line): `per-test footprints need
javac (a JDK): set JAVA_HOME or put javac on PATH`; a Jest setup that cannot be read fails the same way
(`cannot set up per-test footprints: …`). An opaque command (one measure does not recognise) has no
collector: `an opaque command has no per-test footprints: level 0 data only`.

Usage error (exit 1): `--per-test needs coverage: drop --no-coverage`. (`--test-command`, which ran level
0 and `--mutants` only, is removed.)

## 5. What reads them

- `refine --only footprints` (§2): one `Footprints` table (ID, Finding, Detail), summary
  `<granularity>: <n> tests, <m> findings`:
  ```
  re-tested dependency  <T> re-tests <f> · 1 kill there, all also made by its own tests (<own…>; 100% covered, 3/3 mutants killed)
  only guard            <T> is the only guard of <f> for 1 mutant: >= -> > · its own tests: <own…>
  same path             <A> ~ <B> · footprint 1.00 · same 1 kill · target <f>
  same assertion        <assertion text, 60 runes> · <file>:<line> <name>, <file>:<line> <name> · target <f>
  ```
  Lists show 2 items then `+N` (mutants: 3); own tests by leaf name; "no test targets it" when
  own(f) = ∅. Thresholds: `--set refine.own-coverage=x`, `refine.own-score`, `refine.same-path` (0 < x
  ≤ 1). `--json` puts the counts and thresholds under `sections.footprints` and each finding's detail
  under `findings`.
- `refine --only gaps` builds the arm → tests index (`footprint.Arms`) over the coverage layer to
  name each untested arm by its decision (design-tests §6).
- `measure --mutants` narrows each mutant to the tests whose footprint lines hold the site's line
  (design-tests §3).
- `export --json` lists the layer's rows (`sections.layers.footprints`, `targets`).

## 6. Python collector (built)

```
COVERAGE_CORE=ctrace COVERAGE_FILE=D CODEREFINERY_TARGETS_DIR=<out>/coverage/targets PYTHONPATH=<out>/footprints[:$PYTHONPATH] \
  <py> -m pytest --cov=S --cov-branch --cov-context=test --cov-report= <junit args> -p coderefinery_targets
<py> -m coverage json --show-contexts --data-file=D -o coverage.json       # the coverage layer; the branch universe
<py> -I <out>/footprints/coderefinery_footprints.py D <module dir> <out>/coverage/contexts.json
```

- **ctrace**: `sys.monitoring` (3.12: no branches; 3.14: drops contexts, 367 of 590 survived in the
  research) must not be used with contexts.
- **Helper** (`internal/footprint/python/coderefinery_footprints.py`, stdlib, embedded, run by the
  project's interpreter with `-I`): merges `|setup|run|teardown` per node id (fixture-reached code
  belongs to the test's footprint, so mutant narrowing keeps it); what only `|setup`/`|teardown`
  ran is also listed as `setup_lines`/`setup_arcs` (`Covered.SetupLines`/`SetupUnits`, store schema
  2), and the analysis (§2) leaves it out of the test's dependencies and same-path Jaccard: a
  function only a fixture reaches is not re-tested by the test (flask's app fixtures,
  `docs/design-cli.md` §6); drops context `""` (import time). Readers, first that works: `sqlite`
  reads `arc`/`file`/`context`/`meta` (or `line_bits` numbits without arcs) when
  `coverage_schema.version` is 7 (every coverage.py from 5.0 to 7.17 writes 7); `api` uses the
  public `CoverageData` API (`set_query_context`, exact). Neither: `contexts.json` is
  `{"helper":1,"reader":"none","error":"<each reader's failure>"}`, never a traceback.
  `CODEREFINERY_FOOTPRINT_READER=sqlite|api|json` forces one reader (`json`: none, so the line
  tier) and exists for tests and debugging; `contexts.json` records the reader used.
- **Plugin** (`coderefinery_targets.py`): during the call phase only, a `sys.setprofile` hook records
  each Python function called from the test function's frame; frames of helpers defined in the
  test's own file are transparent. Fixtures are not the body. Each pytest process (xdist workers
  too) writes `targets-<pid>.json`.
- **Go side** (`footprint.BuildPython`): the universe is `coverage json` (executed ∪ missing lines
  and branches, test files dropped); raw per-test arcs are only intersected with it (entry/exit
  pseudo-arcs and 3.12 comprehension self-arcs `(n,n)` are never branches); targets outside the
  module, in test files, unmeasured, or `<lambda>`/`<genexpr>` are dropped.
- **What coverage.py cannot see** (research §4, corrected in design-tests §2.1): no arcs for
  `try/except`, `with`, `a and b`, ternaries or comprehension `if`s. Mutation covers those.
- **Cost** (fixture, 8 tests, measured 2026-11 with the old `test` command, which ran the same
  collector): plain run 0.80 s vs footprints 0.86 s; footprints.json 3.5 KB.
  Research on 590 tests: contexts +15% over branch coverage, data file ×2, helper 0.13 s (fast
  path) vs 11.6 s (API path).

**Tiers.** What the module gets, from best to none; a degraded tier prints one note (§4) and
the run's exit status never changes.

| tier | when | footprints | note |
|---|---|---|---|
| branch | a reader read the per-test arcs and the report lists branch arcs | `granularity "branch"`, arc units | — |
| line (report) | the arcs were read but `coverage json` lists no `executed_branches`/`missing_branches` (coverage.py < 6.5) | `granularity "line"`: the helper's lines, no unit | `python <m>: line footprints only, no branch arms: coverage.py <v>'s JSON report lists no branch arcs (6.5+ does): run <py> -m pip install -U coverage pytest-cov` |
| line (contexts) | no reader worked (`reader: none`, or no `contexts.json`): an unknown schema and a missing or failing API | `granularity "line"`: the lines of `coverage json --show-contexts`' per-line contexts, no unit | `python <m>: line footprints only, no branch arms: the per-test arcs are unreadable (<why>), the lines come from coverage json --show-contexts` |
| none | no per-test context: no pytest-cov, coverage.py < 5, pytest-cov < 2.8 (then `--cov-context` is not passed, so the tests still run), or a report without test contexts | a footprints run with status `error`, no rows | `python <m>: no footprints: no per-test contexts (they need coverage.py 5+ and pytest-cov 2.8+): run <py> -m pip install -U coverage pytest-cov` |

A line footprint covers exactly the lines the arcs gave (verified on the fixture) and keeps its
targets. It claims no arm: `files[f].units` is empty, so the arm index lists none of its lines;
the analysis (§2) then uses lines, as it already does for a function without units (own
coverage over body lines, same-path Jaccard over lines; a function is weighty only through its
mutants), and refine's footprints summary says `python line` (`branch+line` when modules of
one language differ). On the fixture the four findings are the same as with branches.

**Version compatibility** (measure's Python plan, footprints or not): `--cov-context=test` is
passed only when coverage.py ≥ 5.0 and pytest-cov ≥ 2.8 (older ones reject it and the whole run
failed); `coverage run/json` get `--data-file` from coverage.py 6.3, `COVERAGE_FILE` before (5.x
had no such option and lost its coverage report). Versions are probed with the project's
interpreter (`import coverage` / `import pytest_cov` plus the version; an unknown version counts as
recent) and are part of the module's input hash. coverage.py < 5.0 has no `coverage json`: the
plan runs plain pytest, the results are stored, and coverage (and with `--per-test` footprints) is
missing (`Plan.Missing`: an error run whose note is ``coverage.py <v> has no `coverage json` (5.0+
does): run <py> -m pip install -U coverage pytest-cov``; assay's CRAP is not judged with that
line). A missing layer does not fail the module: exit 0 (before: exit 2).

**Version matrix** (`TestPythonFootprintsVersionMatrix`: the fixture under each venv in
`PY_FOOTPRINTS_VENVS`; CI job `python-footprints`, ubuntu, Python 3.12.3, pytest 9.2.0; local
run 2026-11-07, macOS, Python 3.12.3; time = one run of the old `test --footprints` with its 8
tests, on a quiet machine; under load the same runs took 10-20 s; the test now runs
`measure --per-test` and checks the layers and the kept `footprints.json`):

| coverage.py / pytest-cov | reader | granularity | identical to 7.17.1? | time |
|---|---|---|---|---|
| 4.5.4 / 2.10.1 | — (no contexts) | none: tests run, install line; coverage missing with the upgrade line (no `coverage json`), exit 0 | — | 1.49 s |
| 5.2.1 / 2.12.0 (oldest pair with contexts) | sqlite; api identical | line (report has no branch arcs) | lines plus each called function's `def` line (5.x's Python tracer on 3.12; the analysis never counts a function's first line); same findings | 1.66 s |
| 5.5 / 2.12.1 | sqlite; api identical | line | as 5.2.1 | 1.28 s |
| 6.5.0 / 4.0.0 | sqlite; api identical | branch | tests and units identical; the universe adds line 1 (module docstring) | 1.47 s |
| 7.0.0 / 4.0.0 | sqlite; api identical | branch | as 6.5.0 | 1.39 s |
| 7.17.1 / 7.0.0 (fixture pins, golden) | sqlite; api identical | branch | byte-identical (`cmd/coderefinery/testdata/python-footprints.json`) | 1.42 s |
| 7.17.2 / 7.1.0 (latest) | sqlite; api identical | branch | identical | 1.55 s |

Each row also forces the contexts line tier (`CODEREFINERY_FOOTPRINT_READER=json`), which gives
the same covered lines.

- **Child processes** (§6f): a Python child a test starts is measured under the test's context
  (`COVERAGE_PROCESS_CONFIG`, coverage.py 7.10+).

## 6b. Go collector (built)

```
go test -json -count=1 -covermode=count -coverprofile=<out>/coverage/coverage.out -coverpkg=./... \
  -exec <out>/footprints/go-exec.sh ./...
# go-exec.sh: exec '<coderefinery>' __go-exec <out>/coverage/tests <module dir> "$@"
```

- **One process per test** (research §2.1, §9): go test compiles each coverage test binary once
  and hands it to the wrapper, generated under the raw dir (never in the project), which calls this
  binary back through the hidden command `coderefinery __go-exec <tests dir> <module dir> <binary>
  <flags>` (`footprint.GoExec`; not in the usage). It lists the binary's tests
  (`-test.list`; `Test`, `Example`, `Fuzz` names, not benchmarks) and runs each alone with
  `-test.run '^T$'`, its own `-test.coverprofile` and its own covdata dir (deleted after the run);
  the process's peak resident size (`getrusage` `ru_maxrss`) follows the test's name in its
  package's `.prof` file (`peak <bytes>`) and is stored on the footprints run's test row.
  The top-level runs' output is the normal `go test -json` stream (results.json keeps its ids);
  a test with subtests is run again per leaf subtest (`^T$/^sub$`, each level quoted), silently,
  so each leaf case has its own footprint, parent setup included. Parents get none: they are not
  cases. The profile go test asked for is the sum of the top-level runs, so `coverage.out` stays;
  with `--per-test` it is the `-coverpkg` profile (cross-package blocks, one section per test
  binary). Each test binary writes `<package dir below the module, / -> __>.prof`: `dir <package
  dir>`, then per test `test <name>` and its executed blocks.
- **Universe** (`footprint.BuildGo`): the merged profile's blocks keyed by repo path, summed per
  block; `nstmt == 0` blocks (an empty `default:` or `else {}`) are unknown, never untaken; files
  outside the module and test files are left out. Lines are the lines the blocks span.
- **Units**: blocks (`block`, `l.c-l.c`), located on crap's decision arms by the
  design-tests §6 rule (the innermost arm holding the block start, `branch.BlockArm`), and the
  derived implicit else of an `if` without one (`else`, `l.c!else`, arm `false`): the test ran
  the block holding the condition more often than the then block (count mode; both blocks must be
  measured). `&&`/`||` operands are not blocks and are never units.
- **Test ids**: go test -json's, `<import path>::TestX` or `::TestX/sub` (`Package` from the
  package dir below the module path in `go.mod`).
- **Targets** (`golang_targets.go`, static, `targets: "function"`): the calls in the test
  function's body (closures passed to `t.Run` included; a call to a helper declared in the
  package's test files is followed into the helper), resolved to crap's functions: `pkg.F` through
  the file's imports (aliases included), `F` in the test's own package (internal tests), `x.M` to
  every method `M` of the test's package and of the module packages the file imports. A subtest's
  targets are its test function's.
- **Mutation data**: measure maps the profile's import-path keys to files through `go.mod`, so
  coverage gates every site whatever the module path. `measure --mutants` runs a mutant against the
  module's packages, narrowed to the top-level tests whose footprint covers the site (`go test -json
  -count=1 -run '^(TestA|TestB)$' <their packages>`); a survivor is confirmed with `./...`. A test in
  another package kills a mutant like any other, so the cross-package findings (re-tested
  dependency, only guard) need no test command.
- **Cost** (warm build cache, macOS arm64, measured with the old `test` command): `fixtures/go-footprints`
  (8 tests, 2 packages) plain 0.52 s vs footprints 0.60 s (0.84 s on the first run with `-coverpkg`),
  footprints.json 5.4 KB; this repo's `internal/edn` (2 tests, since deleted) 0.37 s vs 0.43 s,
  `internal/coverage` (28 tests) 0.46 s vs 1.09 s with a 140 KB `.prof`. Tests run serially, one
  process each.
- **Limits**: a test that fails or panics alone is recorded as it ran alone (an order-dependent
  test fails in the results too); a run that writes no profile (a panic before exit) has no
  footprint. Method calls are resolved by name, so a common name (`String`) may name several
  targets. The wrapper is a POSIX shell script (no Windows build exists).

- **Child processes** (§6f): each test process gets `GOCOVERDIR`; a `-cover` binary it runs
  is read with `go tool covdata textfmt` into the test's profile.

## 6c. JS/TS collector (built)

Everything generated lives under `.coderefinery/work/raw/typescript[/<slug>]/footprints/`; the
project is never edited (the `design-react.md` §11 pattern, sharing its config/`--showConfig` helpers).

| runner | mechanism | runs |
|---|---|---|
| Jest (babel-plugin-istanbul, the default provider) | `setup.jest.cjs` in `setupFilesAfterEnv` (the user's entries from `jest --showConfig` first, ours last: the CLI list replaces the config's) snapshots `globalThis.__coverage__` in `beforeEach`/`afterEach` and keeps the sparse difference; the test id is the jest-circus suite chain (read from the state symbol `JEST_STATE_SYMBOL`) | the normal `npm test -- … --coverageProvider=babel --setupFilesAfterEnv …` |
| Vitest + `@vitest/coverage-istanbul` | `setup.vitest.mjs` (first in `test.setupFiles` of a generated `vitest.config.mjs` that imports the user's) diffs `globalThis.__VITEST_COVERAGE__`; raw maps are in esbuild coordinates and are moved back with the file's `inputSourceMap` by a stdlib VLQ decoder (greatest lower bound on the generated line) | one: `vitest run --config <generated> --root <pkg>` with the JUnit reporter and `--coverage.provider=istanbul` |
| Vitest + `@vitest/coverage-v8` only (≥ 3.2) | the setup file takes V8 precise coverage (`node:inspector`, `takePreciseCoverage` resets the counters, so each take is a delta) of the scripts under the package; `v8_convert.mjs` converts every (test, script) take with the `ast-v8-to-istanbul` inside the project's `@vitest/coverage-v8` and Vitest's `parseAstAsync`, parsing again for every conversion (a reused AST silently loses the `&&`/`||`/`??` arms), with Vitest's own SSR-plumbing filter; wrapper length from the `=>{{` marker (fails loudly if absent), map from the inline `sourceMappingURL` | two: the normal run (Vitest's own report would be starved by our takes), then `vitest run --config <generated> --coverage.enabled=false --reporter=dot` and the converter (both optional steps: the exit code is the normal run's) |
| Mocha + c8, node:test | not built (`no footprints: mocha has no per-test collector yet (Jest and Vitest have one)`; node:test: `node:test has no per-test collector: level 0 data only`) | — |

- **Units**: every Istanbul branch arm, `<type>@<line>#<rank>.<k>` (`if@6#0.1`: named by its mapped
  location, not Istanbul's counter id, which differs between a hook's transpiled maps and a report
  istanbul-lib-source-maps renumbered; every copy of a file's maps goes through one mapping function
  and a view onto the first copy's universe, design-cli §6 bug 6), kind `branch`, `arm`/`of`, `type`;
  `line`/`col` are the branch's start in the original source (a `switch` arm: its `case`). Lines are
  statement start lines. `sourceFile.locate` names the decision and arm with `branch.IstanbulArm`
  (design-tests §6: same type, same line, nearest column). Files outside the package,
  under `node_modules` or test files are left out.
- **Ids**: Vitest `ctx.task.file.filepath` and the suite chain up to the file; Jest `testPath` and
  the circus parents of the running test (`expect.getState().currentTestName` only when the symbol
  is missing). Both equal the JUnit ids (`file::suite…::title`).
- **Targets** (`function`): the test's callback is found in the parsed test file by its describe
  chain and title (`it.each` printf/`$` templates match); every call in it (nested functions
  included, helpers declared in the test file followed) resolves through relative ESM imports and
  `require`: `f()` an imported function, `new C()` C's `constructor`, `ns.f()` a function of a
  namespace import or required module, `x.m()` method `m` of a class the test file imports. Calls
  into packages and aliases are not targets.
- **Concurrent tests**: Vitest flags them (`ctx.task.concurrent`); Jest runs `test.concurrent`
  outside `beforeEach`/`afterEach`, so they are the results' tests the hook never saw. Each is rerun
  alone (`-t "(^| )<suite… title>$"` on its file): Vitest through the hook; Jest as the
  `coverage-final.json` of the test alone minus that of its file with no test selected (module load
  time). On the fixtures, copies with `it.concurrent`/`test.concurrent` give footprints identical to
  the sequential run.
- **Safety net**: per file, the per-test deltas plus what ran outside any test (module load, between
  tests) must add up to the run's `coverage-final.json`, arm by arm keyed `(type, line, arm)` in
  original coordinates; otherwise no footprints and one note (§4). For V8 the report is the first run's
  (`experimentalAstAwareRemapping`), so the check also proves the two runs and the conversion agree.
  It held on every fixture and on the concurrent copies.
- **What differs from the research**: targets are functions (parsed), not the file heuristic of §8.
  V8 counts a `default-arg` arm as taken whenever the function runs (Istanbul only when the default
  is used); everything else gave identical arm sets: on `fixtures/ts-footprints` the Istanbul and V8
  routes write identical `files` and `tests`. Module top-level code belongs to no test.
- **Cost** (fixtures, 8 tests, best of 3, the old `test` vs `test --footprints`): Jest 1.17 s vs 1.09 s
  (noise); Vitest + coverage-istanbul 1.33 s vs 1.47 s; Vitest + coverage-v8 1.34 s vs 2.88 s (the
  second run and the conversion). `footprints.json` 3.4 KB. Research on 2000 tests: Istanbul hook
  +17 %, V8 collection +70 % plus a conversion that grows with tests × touched scripts.

- **Child processes** (§6f): a limit; a `node` child is not measured.

## 6d. Java collector (built: Maven + JUnit Platform)

```
mvn -q org.jacoco:jacoco-maven-plugin:0.8.12:prepare-agent test org.jacoco:jacoco-maven-plugin:0.8.12:report \
  -Dmaven.test.failure.ignore=true -Dsurefire.skipAfterFailureCount=0 \
  -Djacoco.propertyName=coderefineryAgent \
  '-DargLine=@{coderefineryAgent},includes=<pkg>.*:… "-Dcoderefinery.footprints.dir=<out>/coverage" -Djunit.jupiter.execution.parallel.enabled=false' \
  -Dmaven.test.additionalClasspath=<out>/footprints/classes \
  -Djacoco.destFile=<out>/coverage/jacoco.exec -Djacoco.dataFile=<out>/coverage/jacoco.exec
<java.home>/bin/java -cp <out>/footprints/classes:<org.jacoco.core 0.8.12 + ASM 9.7 of the local repository> \
  coderefinery.footprints.ProbeMap <out>/coverage/probes.txt <module>/**/target/classes
```

- **Delivery (decision)**: the Java side is **source** embedded in the binary
  (`internal/footprint/java/`), compiled on demand with the project's `javac` (`JAVA_HOME`, else
  `PATH`) into `.coderefinery/work/raw/java[/<slug>]/footprints/classes` (the raw dir is cleared
  per measure, so each `measure --per-test` compiles it again). No jar in the repository, no build
  step, the Go side stays stdlib. The
  listener compiles with `--release 8` (else the JDK's default) against three stubs of the JUnit
  Platform types with `-implicit:none`, so only its class is emitted and no JUnit or JaCoCo jar is
  needed at compile time (JaCoCo's `RT`/`IAgent` and `TestIdentifier.getSource` are reached by
  reflection). `META-INF/services` registers it (JUnit Platform auto-registration) and
  `-Dmaven.test.additionalClasspath` puts the directory on the test classpath: the pom is not edited.
- **Listener** (`PerTestListener`): before each test it dumps and resets the agent as session
  `coderefinery-outside`; after it, as `<class>\t<legacy reporting name>\t<unique id>`, then names
  the agent's session `coderefinery-outside` again. Dumps are appended under a file lock to the
  agent's own destfile, which also gets the agent's end-of-JVM dump. The exec therefore holds the
  whole run: the `report` goal reads it and `jacoco.xml` equals a plain run's (verified on the
  fixture: every `<line>` and counter identical, only `<sessioninfo>` rows differ), so the coverage
  layer needs no second run (research §8.1 solved by merging the sessions). It also records the
  test JVM's `localRepository` (Surefire sets it) and `java.home` in `coverage/runtime.txt`.
- **Probe map** (`ProbeMap`, run once after the tests by the test JVM's `java`, on
  `org.jacoco.core` and ASM from the local repository the report goal just resolved): per class with
  code (CRC64 id, VM name, package, `SourceFile`) its executable lines, and per probe, numbered as
  the instrumenter numbers them (JaCoCo's `ClassProbesAdapter`), the control-flow edge it sits on
  (the line it leaves, the line it enters, 0 for a method exit) and the lines JaCoCo's public
  `Analyzer` credits when that probe alone is set (its chain back to the nearest merge point). One
  analysis per probe: cost grows with the number of probes of the module.
- **Go side** (`footprint.BuildJava`): the exec is parsed with `encoding/binary` (blocks `0x01`
  header, `0x10` session, `0x11` class data; modified UTF-8; varint length and LSB-first bits);
  only test sessions count. A class maps onto its source by package + `SourceFile` among the
  module's main sources (test classes, generated or ambiguous sources are left out). A test's units
  are its hit probes; its lines are the union of what they credit alone, which is exactly JaCoCo's
  line coverage.
- **Units**: kind `probe`, id `<16 hex digits of the class id>:<probe index>`, located by
  `locateProbe` on an edge `line → to` that the collector anchors: a probe leaving a decision's line
  for another line keeps its edge (a jump: the arm holding `to`, else the decision's spanless arm,
  `false`/`exit`); a probe staying on a decision's line but crediting lines below (a `for` update
  and back jump) is the edge into the deepest of them (`body`); any other probe whose chain passes a
  decision above it in its function is the edge from the nearest such decision into the probe's
  line (`return total` after `if (vip) {…}` is `if (vip)`'s `false`); else its own edge, in the
  innermost arm holding its line (a loop's entry, staying on the loop's line, is in none).
  **Exact** for if/else, switch cases and loops (each outcome has its own edge). **Approximate**:
  compound conditions (`a && b` compiles to several jumps, all from the `if` line: they land on the
  `if`'s arms, never on the operand arms), synthetic branches (string `switch`, try-with-resources,
  which JaCoCo partly filters), two arms on one line (lines only), and one arm per unit: an arm
  entered through a single-predecessor edge has no probe of its own, its tests show on the next
  probe downstream, located on the nearest decision (on the fixture `if (total < 0)`'s false arm has
  no unit; its tests are on `if (vip)`'s arms). A probe outside every arm (straight-line code,
  constructors) is not weighty, like a Go block.
- **Test ids**: Surefire's. The class is the test's `MethodSource`/`ClassSource` (else the unique
  id's `[class:]`, `[nested-class:]` with `$`, or Vintage `[runner:]`), the name its legacy
  reporting name; the pair goes through `testresult`'s Surefire parser and `Rebase`, so `vip()` is
  `…::QuoteServiceTest::vip` and `tiers(String)[1]` keeps its index, as in the results.
- **Targets** (`java_targets.go`, static, `function`): the calls of the `@Test` method (lambdas and
  anonymous classes included; helper methods of the test class followed): `foo()` through the
  file's static imports, `Type.foo()` to the module class `Type` the file sees (its package,
  single-type and on-demand imports), `x.foo()` on anything else to every method `foo` of those
  classes (receivers are not typed). Constructors are not crap functions, so `new T()` names none.
- **Mutation data**: `measure --mutants` runs `mvn -q test -Dsurefire.skipAfterFailureCount=0
  -Djacoco.skip=true` per mutant (the whole module suite; Maven is never narrowed), Surefire reports
  per mutant: kills are credited per test case, across packages and reactor modules, so every finding
  works with a plain `mvn` call. (Since the monorepo phases the mutant runs the call's own Maven command,
  narrowed with `-Dtest=` / `-Dit.test=` when the suite has footprints; workers run `-pl <owner> -am`.)
- **Limits**: Maven with the JUnit Platform provider (JUnit 5; JUnit 4 through Vintage). JUnit 4
  on the classic provider, TestNG, a pom `<argLine>` without `@{argLine}` or a pom
  `additionalClasspathElements` leave no session: `no footprints: no per-test sessions …` (the
  research's per-class `-Dtest=` fallback is not built). Jupiter parallelism is forced off; Surefire
  forks are fine (each appends under the lock). What runs outside tests (`@BeforeAll`, static
  initializers on first load) belongs to no test. Gradle: one note, level 0 data only (an init
  script could inject the same listener; not built).
- **Cost** (`fixtures/java-footprints`, 8 tests, Maven 3.9.9, Temurin 21, warm, best of 3, the old
  `test` command): plain 3.5 s vs footprints 3.1 s (Maven dominates; noise); the first run in a project adds ~2 s
  (javac of the listener and the helper). `jacoco.exec` 3.0 KB, `probes.txt` 0.6 KB,
  `footprints.json` 5.6 KB. Research: the listener costs ~0 on 3000 tests (6.3 s vs 6.7 s).

- **Child processes** (§6f): a limit; a JVM the test starts has no agent.

## 6e. Rust collector (built)

```
cargo llvm-cov show-env --branch                       # parsed in Go: RUSTC_WRAPPER and its instrument flags
CARGO_TARGET_DIR=<target>/coderefinery-footprints RUSTC_BOOTSTRAP=1 \
CARGO_TARGET_<HOST>_RUNNER=<out>/footprints/runner.sh \
  cargo nextest run --no-fail-fast --config-file <out>/coverage/nextest.toml --profile coderefinery
# runner.sh: LLVM_PROFILE_FILE=<out>/coverage/prof/$NEXTEST_BINARY_ID/$NEXTEST_TEST_NAME-%p.profraw,
#            the binary ($1) in <test>.bin; exec '<coderefinery>' __peak <test>.peak [the project's runner] "$@"
llvm-profdata merge -sparse (every profile) + llvm-cov export -format=text|lcov (every binary)
                                                       # coverage/llvm-cov.json and lcov.info
llvm-profdata merge -sparse + llvm-cov export <its binary>   # per test, NumCPU workers, decoded from the pipe
                     [-object <each bin target>]       # when a child process of the test wrote a profile (§6f)
```

- **One process per test** (research §3): nextest runs every test alone; a cargo target runner
  (stable, no nextest experiment, no Cargo.toml edit) gives each process its own profile. The
  list phase (no `NEXTEST_TEST_NAME`) writes to `/dev/null`. Each test runs through the hidden
  `coderefinery __peak <file> <command>` (`footprint.Peak`): it waits for the test, writes its
  peak resident size (`getrusage` `ru_maxrss`) to `<test>.peak` and exits as the test did (128+N
  for a signal N), so the footprints run's test row stores the peak (`test.peak`, schema 10; the
  mutants engine sizes per-test memory limits from it, design-cli §2.2). The run replaces `cargo llvm-cov
  nextest`; the coverage report is the merge of every test's profile, exported over every test
  binary (`-ignore-filename-regex` for `rustc/`, registry/git, `.rustup`, `tests|examples|benches`).
- **Build dir**: `--branch` instrumentation reaches rustc through `RUSTC_WRAPPER`'s environment,
  which cargo's fingerprints do not see, so the collector builds in its own
  `<crate>/target/coderefinery-footprints` (under `CARGO_TARGET_DIR`:
  `coderefinery-footprints/<crc32 of the crate dir>`, because cargo names a crate's artifacts the
  same in every copy of it). `RUSTC_BOOTSTRAP=1` lets a stable rustc take
  `-Zcoverage-options=branch` (rustc 1.99.1); MC/DC is not used (rustc dropped `mcdc`).
- **Runner**: the project's own runner for the host (`CARGO_TARGET_<HOST>_RUNNER`, else
  `[target.<host>] runner` in `.cargo/config[.toml]` from the crate dir up, then `$CARGO_HOME`) is
  chained: `exec <runner> "$@"`. A `[target.'cfg(..)'] runner` (cfg expressions are not evaluated)
  falls back **per binary**: no runner, `LLVM_PROFILE_FILE=<prof>/binaries/%m.profraw` (one
  profile per binary, merged online by the LLVM runtime); `cargo nextest list` names the binaries
  and their tests, each binary run alone with `--list` names its `%m` signature, and each test
  gets its binary's footprint. `tool` then says `(a profile per test binary: the cargo config sets
  a runner in [...])`: "same path" findings between tests of one binary mean nothing there.
- **Universe** (`footprint.BuildRust`): the merged report through `coverage.ReadLlvmUnits`, which
  keeps a file's regions beside its branch records (`ParseLlvmCov`, crap's reader, keeps only the
  branches of such a file). Code regions are `region` units; each branch record gives two `branch`
  units (`#t`, `#f`, type `condition`): `if`/`while` conditions and each `&&`/`||` operand. `match`
  arms and `?` have regions only. Files outside the crate, test files and test code (`#[cfg(test)]`
  items, test functions, `mod tests`: `testcode.RustTestCode`) are left out; instantiations of a
  generic add up; a stale binary's records (a crate instance the run did not execute whose
  functions start where neither a run instance's nor the current source's do) are not read. The doc's granularity is `region`; a file with branch records is
  `branch`, and the arm index labels its region units `region`. Lines are llvm-cov's own (its LCOV
  `DA` lines, from the segments: `coverage.llvmLines`), not every line a region spans. A test's
  footprint is its export's regions with a count, outcomes taken and lines with a count.
- **Location** (`sourceFile.locateRust`): a region by `branch.BlockArm` (the arm holding its
  start), except the one-column region on the closing brace of an `if` without else, which llvm
  counts when the condition is false (arm `false`); a branch outcome by `branch.LlvmArm`, the
  design-tests §6 rule (an operand's arm gets the outcome: `operand 2 false`). A region outside
  every arm is straight-line code and does not make a function weighty (as Go blocks).
- **Test ids**: nextest's `<binary id>::<test name>`, an integration test by its file
  (`tests/quote.rs::vip_quote_total`), exactly as `internal/testresult` names them.
- **Targets** (`rust_targets.go`, static, `targets: "function"`): the test fn is found from the
  binary id (`<pkg>` → `src/lib.rs`/`src/main.rs`, `<pkg>::bin/<x>`, `<pkg>::<x>` → `tests/<x>.rs`;
  conventional layouts only) and the name's module path, through inline `mod m { }` and `mod m;`
  files. Every call of its body, in macro token trees too (a path before `(`, `.m(` a method), is
  resolved to crap's namespaces: `crate::`/`self::`/`super::`, the crate's own name, and the `use`
  declarations of the test's module and body (aliases, lists, globs). `x.m()` names every method `m`
  of the types imported there or defined in the test's module and its glob imports (receiver types
  are not inferred). Helpers declared in the test's module are followed.
- **Mutation data**: `measure --mutants` runs the whole workspace with `cargo nextest run` and the
  generated profile per mutant (never narrowed), so cross-binary findings need nothing more. Every
  worker builds with `CARGO_TARGET_DIR=<worker module dir>/target`: a shared target dir would let
  parallel workers run each other's mutant.
- **Cost** (`fixtures/rust-footprints`, 8 tests, 2 binaries, warm, best of 3, macOS arm64, rust
  1.99.1, nextest 0.9.151, cargo-llvm-cov 0.9.1; the old `test` command): plain 0.86 s (nextest +
  two `cargo llvm-cov report`) vs footprints 0.74 s (one nextest run, the merge and 8 exports in Go); the
  first footprint run builds once more (1.9 s, 2.5 MB build dir); `footprints.json` 9.9 KB. Per
  test, profiles are ~1 KB and nothing else stays on disk. Research on 600 tests: ~15 ms CPU per
  export, 9 s on 8 workers; it grows with the binary's size, not the test's.
- **Child processes**: §6f (a spawned bin target's profile is the test's).
- **Limits**: doctests (nextest does not run them) have no footprint; a test killed before exit
  (abort, timeout) writes no profile and has none; a torn profile is skipped. Custom target paths
  (`[lib] path`, `#[path]`) and examples/benches are not followed for targets. Methods are
  resolved by name. Foreign `macro_rules!` expansions map to the call site and carry no branch
  records. Only macOS arm64 was run; Windows has no build.

## 6f. Child processes

A test that runs a program of the repo in a child process (an integration test running the built
binary) executes that program's code in another process. The footprint credits it to the test where
the child inherits the measuring environment and the collector reads what it wrote:

| lang | what the child inherits | the footprint |
|---|---|---|
| Rust | `LLVM_PROFILE_FILE` of the runner: `<binary id>/<test>-%p.profraw`, so an instrumented child (`CARGO_BIN_EXE_<name>`, any workspace bin) writes its own profile beside the test's | **credited.** A test with more than one profile (a child, or a retry) is exported with the bin targets as objects too: the instrumented executables of each profile dir above a test binary's `deps/` (`footprint.rustBins`, a Mach-O or ELF `__llvm_covmap` section). The run's report takes them as objects when any test did, so the bin's files join the universe. |
| Go | `GOCOVERDIR` = the test process's own covdata dir (the wrapper sets it): a binary built with `go build -cover` writes its pod there | **credited.** The test binary's profile reads only its own pods (go issue 57924), so `__go-exec` reads the others: the pods with counters whose hash the test process (its pid) wrote none for go through `go tool covdata textfmt`, and their counts join the test's blocks that its profile lists (the `-coverpkg` packages: the universe stays the run's). Pods of the test binary itself are in its profile already. |
| Python | `COVERAGE_PROCESS_CONFIG`, set by the targets plugin during each phase of a test: the running coverage's config with the static context `<nodeid>\|<phase>` and a parallel data file | **credited** with coverage.py 7.10+, whose `.pth` starts coverage in any Python child; pytest-cov combines the child's data file, and the helper reads its context like the test's own. |
| JS/TS | nothing the collector reads: the per-test hooks snapshot Istanbul counters or take V8 coverage inside the test's process | **a limit.** A `node child.js` is neither instrumented nor profiled; level 0 (Jest, Vitest) does not count it either. |
| Java | nothing: the JaCoCo agent is a `-javaagent` of the Surefire JVM, not inherited by a JVM the test starts | **a limit**, as at level 0. A child JVM would need its own agent and a per-test session the listener cannot hand it (a JVM's environment is fixed). |

Where the footprint credits a child, mutants of its code run narrowed to the tests that started it
(the mutant reaches the child: the Rust and Go engines rebuild what the tests run, Python children
read the mutated tree). The limits: a child the test gives its own environment (`env_clear`, an
explicit `GOCOVERDIR`, `env=` without the variable) writes elsewhere or nothing; a child that
outlives the test is not waited for; under the Rust per-binary fallback (a `cfg(..)` runner) a
child's `%m` profile matches no test binary and is not read; a Go child whose pods clash in
counter mode with another child's is dropped; Go's level-0 run (`go test -coverprofile`) does not
count child pods.

## 7. Seams for collectors

A collector is a plan hook that adds its run arguments/env/steps and a function returning a
`*footprint.Doc`: `Plan.Footprints` of the language's `internal/measure/plan_<lang>.go` (Python), or
`plan.footprints` in `internal/testrun/plan.go`, which reaches measure through
`testrun.ModulePlan.Footprints` (Go, JS/TS, Java, Rust). Setup writes (plugins, wrappers, generated
configs) go in `Prepare`, never in `Plan` (`measure --plan` must write nothing). measure writes the doc
to the store (§3). Generated files go under `.coderefinery/work/raw/<lang>[/<slug>]/`, never into the
project; files a run leaves behind elsewhere are listed for removal before the next run. If a unit
kind is new, extend `sourceFile.locate` (`internal/footprint/index.go`) with the matching
`internal/branch` rule so the arm index names the decision and arm; add an assertion finder to
`assertionFinders` (`assertions.go`). The analysis and refine need no change.

## 8. Collector plan for later waves

| lang | mechanism (research) | units / granularity | targets | cost (research) |
|---|---|---|---|---|
| Go | **built (§6b)**: compile once, one process per test through the `go test -exec` wrapper (hidden `__go-exec`): `-covermode=count -coverpkg=./... -count=1 -json`, each test `-test.run '^T$'` with its own `-test.coverprofile`; sparsified to count>0 | `block` (`l.c-l.c`) and derived `else`; `nstmt == 0` blocks are unknown, never untaken; no `&&`/`||` | `function`, static: the calls of the test body | ~1.1–2.4× the plain run (§6b) |
| JS/TS | built for Jest and Vitest (§6c); Mocha + c8 and node:test: a V8 `--require`/`--import` preload, plain JS offsets map straight to the source | `branch` (Istanbul arms; V8 block ranges for Mocha) | `function` (§6c) | §6c |
| Java | **built for Maven (§6d)**: one Maven run, JaCoCo agent + an embedded JUnit Platform listener dumping/resetting a session per test, exec parsed in Go, probes mapped by a one-shot probe-map helper; Gradle (an init script) and the per-class `-Dtest=` fallback are not built | `probe` (`<classId>:<probe>`, edge + single-probe line credit) | `function`, static: the calls of the `@Test` method | ≈0 over a normal run (§6d) |
| Rust | **built (§6e)**: `cargo llvm-cov show-env --branch` + `cargo nextest run` with `CARGO_TARGET_<HOST>_RUNNER` = a generated runner giving each test process its own profraw (chained to the project's runner; per binary under a `cfg(..)` runner); `llvm-profdata merge` + `llvm-cov export` per test in a worker pool | `region` (`l1:c1-l2:c2`) and, with `--branch` (`RUSTC_BOOTSTRAP=1` on stable), `branch` (`#t`/`#f`) for `if`/`&&`/`||`; `match`/`?` stay regions in the same file | `function`, static: the calls of the `#[test]` body (§6e) | ~15 ms CPU per test export; the fixture is faster than the plain run (§6e) |

Test ids per language follow design-tests §1.1 (Go `pkg::TestX/sub`, nextest `binary::path`, Surefire
FQCN resolved to the file); each collector keys `tests` by exactly those ids.
