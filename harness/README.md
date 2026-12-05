# coderefinery value oracle

This harness checks coderefinery's **values** against the upstream Python
tools (crapper, dryer, mutator) on the same fixture projects: per function
complexity, coverage and CRAP; per duplicate pair the similarity score; per
mutation site the outcome (docs/design-cli.md §7). Formats, stdout, stderr,
exit codes and files are not compared: coderefinery has its own CLI
(`measure`, `assay`, `refine`) and its own store, and upstream is a value
oracle only.

Everything lives inside `/Users/matheusale/workspaces/ub-mode`.

```
harness/
  env.sh                  source first: isolates every cache, venv and toolchain path
  run.sh                  runs cmd/oracle (modes below)
  fetch-upstream.sh       clones upstream/ at the pinned commits (record, live, selftest only)
  oracle.txt              the case matrix: tool, fixtures, variant, upstream args
  oracle-deviations.txt   cases that differ from upstream on purpose (read by cmd/oracle)
  values/<tool>/<fixture>/<variant>.json   the values recorded from upstream
  cmd/oracle/             the oracle (stdlib-only Go, module coderefinery/harness)
  internal/matrix/        matrix file and command templates
  internal/fixture/       fixture copies and command runs
  internal/edn/           EDN parser (reads upstream's .metrics/ when recording)
  UPSTREAM.md             upstream commits, test-suite results, known upstream bugs
fixtures/                 pristine fixture projects (never run in place), setup.sh, setup-tests.sh
.local/                   venvs, caches, GOPATH, scratch copies, go wrapper
```

## Quick start

```bash
cd /Users/matheusale/workspaces/ub-mode
fixtures/setup.sh && fixtures/setup-tests.sh   # once: fixture venvs, .venv symlinks, node_modules
make build                                     # bin/coderefinery, what the oracle runs
harness/run.sh                                 # = harness/run.sh oracle: ours vs harness/values
harness/run.sh test                            # unit tests of the harness itself
```

`run.sh` modes (`harness/run.sh [oracle] <mode> [oracle flags]`; no mode is
`check`):

| mode       | what runs | needs `upstream/` |
|------------|-----------|---|
| `check`    | ours (store adapter) against `values/` (golden mode; CI's `oracle` job) | no |
| `record`   | upstream on every case; rewrites `values/`. Only after changing fixtures, `oracle.txt` or upstream | yes |
| `live`     | upstream and ours side by side, on separate fixture copies | yes |
| `selftest` | upstream (`-ours upstream`) against `values/`: checks the harness and upstream's determinism | yes |
| `selflive` | upstream against upstream, side by side | yes |
| `test`     | `go test ./...` in `harness/` | no |

`record`, `live`, `selftest` and `selflive` run the upstream tools from
`upstream/<tool>/`; `harness/fetch-upstream.sh` recreates that directory at the
commits in `UPSTREAM.md`, with the pinned tree-sitter versions.

Flags go to `cmd/oracle`. The useful ones:

```
-tool crap,dry,mutate  -fixture python,go  -variant coverage,full   (filters; default all)
-bin PATH                 store adapter: the coderefinery binary (default {repo_root}/bin/coderefinery)
-adapter store|metrics    how ours is read (default store; below)
-ours '<template>'        metrics adapter: a crapper/dryer/mutator-style command; 'upstream' = the self-test
-upstream '<template>'    default {upstream}/{upstream_tool}/{upstream_tool} {args}
-live [-serial]           side by side; -serial runs upstream, then ours (no CPU contention)
-float-tol 1e-4           absolute tolerance for numbers (default 0: exact at upstream's rounding)
-timeout-flakes           store adapter: a timeout kill vs a survivor is a flake, not a diff
-min-timeout 300          store adapter: measure --min-timeout on mutate cases ('' = the default)
-upstream-mutate-args '--timeout-factor 1000'   appended to upstream on mutate cases, record included
-deviations FILE          another deviations list (default harness/oracle-deviations.txt)
-values DIR               another values directory (default harness/values)
-max-diffs 10  -timeout 10m  -keep  -list  -v
```

Template placeholders: `{tool}` (crap|dry|mutate), `{upstream_tool}`
(crapper|dryer|mutator), `{upstream}`, `{repo_root}`, `{fixture}`, `{variant}`,
and `{args}`, which must be a word of its own and expands to the case's
arguments.

## What a case does

Each case copies `fixtures/<fixture>` to
`.local/scratch/oracle/<side>/<case>/<fixture>` (on macOS an APFS clone, so
`node_modules` costs nothing). That directory is the only one the oracle ever
removes; one oracle run at a time per checkout, a second one refuses to start.
The pristine fixtures are never written to. The tool runs in the copy with the
environment of `env.sh`, and what it wrote is **projected** onto rows. Only the
rows are judged:

| tool | row key | values | read from upstream (and `-adapter metrics`) |
|---|---|---|---|
| crap | (namespace, name); a repeated key is a multiset | complexity, coverage %, CRAP (coverage and CRAP `nil` without coverage) | `.metrics/crap.edn` `:entries` |
| dry | the pair of spans (file, start line, end line), sides sorted | score | `.metrics/dry.edn` `:candidates`; no file after exit 0 = no candidates (dryer has no `.js`) |
| mutate | site: file, namespace, form, byte span, original, replacement | outcome: killed, survived or uncovered | `.metrics/mutate/**.edn` `:outcomes`, plus uncovered sites (below) |

An exit code that means "no valid values" (crapper or dryer ≠ 0, mutator ∉
{0, 3}; a `measure` or `assay` step ∉ {0, 3}, `export` ≠ 0; a timeout, a
crash) is an ERROR, never an empty set.

**Uncovered sites.** mutator's snapshots hold killed/survived per site but
only a per-form *count* of uncovered sites. Every mutate fixture therefore has
an `include-uncovered` case (`--no-coverage`: every site runs), and it is the
*universe* of that fixture: a `full` case's uncovered sites are the universe's
sites that did not run. The projection is refused unless the result matches
each form's `:uncovered` count and every site that ran is in the universe.
Selecting a `full` case selects its universe case too (it runs first).

**Tolerance.** Default: exact at upstream's rounding. Both sides are rounded
to the places upstream prints (crapper 4 for coverage and CRAP, dryer 12 for
scores) and must then be equal; complexity is an exact integer. So an
unrounded store value passes when it rounds to upstream's number, and a change
in the last printed digit fails. `-float-tol X` replaces this with
|want − got| ≤ X (never for complexity or outcomes).

**Mutant timeouts.** A timeout counts as killed (upstream has no timeout
status), and a slow mutant under CPU load can flip from survived to killed.
Timeouts are kept out of play: ours runs with `measure --min-timeout 300`
(`-min-timeout`) and upstream with `--timeout-factor 1000`
(`-upstream-mutate-args`, used by `record` too). No fixture mutant hangs, so
neither value changes an outcome. The store records timeouts (`mutant.sentinel
= '<timeout>'`): with `-timeout-flakes`, a site killed by a timeout on one side
and survived on the other is printed as `flake` and does not fail the case.
Default off: a flake is a mismatch.

## Report

One row per case (`WANT`/`GOT` row counts, `DIFFS`, `PASS`/`DEVIATION`/`FAIL`/
`ERROR`, time), then for each case that did not pass its error or its first
`-max-diffs` value diffs, then a summary. With a copy of `values/` seeded with
three changes (a CRAP, an outcome, a deleted uncovered row) and
`-values <copy>`:

```
=== FAIL crap/python/coverage  args=[]
  value    shop.reports _grade crap: want 32.2441, got 32.244

=== FAIL mutate/python/full  args=[]
  value    src/shop/pricing.py shop.pricing.Cart defn/add [223,224) "1"->"0" outcome: want survived, got killed
  extra    src/shop/pricing.py shop.pricing.Cart defn/expensive [564,565) ">"->">="  got outcome=uncovered
```

`missing`/`extra` name a row only one side has; `(#n)` marks the n-th row of
a repeated key. The summary line is
`SUMMARY mode=<mode> adapter=<adapter> cases=N PASS=N DEVIATION=N FAIL=N ERROR=N | <per tool> | rows=N diffs=N flakes=N`.
On 2026-11-12 the store adapter gives 92 cases: 81 PASS, 11 DEVIATION (the
listed ones below), 0 FAIL.

Exit 0 when every case passes or is a listed deviation, 1 on any FAIL or
ERROR, 2 on a usage error.

## The matrix (`oracle.txt`)

One line per case group: `<tool> <fixture|a,b|*> <variant> [upstream args...]`.
`*` is the `fixtures` line. Only variants that change values; the args are
upstream's, and the store adapter translates them into `measure` / `assay`
flags.

| tool | variant | args | fixtures |
|---|---|---|---|
| crap | `coverage` | (none) | the 12 below + `react`, `react-jsx` |
| crap | `upstream-coverage` | (none; the store adapter's measure runs crapper's own coverage command) | `typescript ts-footprints react javascript js-footprints js-jest-tests` |
| crap | `no-coverage` | `--no-coverage` | the 12 + `react`, `react-jsx`, `rust-footprints`, `java-footprints` |
| dry | `default` | `--threshold 0.8` (coderefinery's default; upstream's own is 0.82) | as crap `no-coverage` |
| dry | `loose` | `--min-lines 3 --min-nodes 5 --threshold 0.8` | as crap `no-coverage` |
| mutate | `include-uncovered` | `--no-coverage` (the universe) | the 12 |
| mutate | `full` | (none) | the 12 |

The 12: `python typescript javascript go python-footprints go-footprints
ts-footprints js-footprints python-tests go-tests ts-tests js-jest-tests`.
Left out: Rust and Java coverage (upstream needs `cargo llvm-cov` and `mvn`;
without them it scores 0 %, an environment value, not a tool value) and their
mutants (a cargo or Maven build per mutant); `react` mutants (2 × 2.5 min, and
React operators are coderefinery's own: the adapter drops them anyway).

To add a case, add a line to `oracle.txt`, then
`harness/run.sh record -tool <tool> -fixture <fixture> -variant <variant>`.

## Oracle deviations (`oracle-deviations.txt`)

A case where coderefinery differs from upstream on purpose is listed, per
adapter, as `<adapter> <case> <rule> <reason>`. cmd/oracle reads this file;
docs/DEVIATIONS.md explains each entry. A listed case is `DEVIATION` (it does
not fail the run) only when it has at least one diff and every diff is one its
rule allows; a diff outside the rule fails as usual, and so does a listed case
with **no** diff (the fix stopped working, or the entry is stale). Rules:

| rule | allows |
|---|---|
| `want-uncovered` | an outcome diff where upstream says `uncovered` and ours ran the site (`killed` or `survived`) |
| `want-survived` | an outcome diff where upstream says `survived` and ours says `killed` |
| `coverage-values` | a CRAP row's `coverage`/`crap` diff (the rows and complexities still match) |

The summary counts them apart; the per-tool counts include them. The
self-test (`-ours upstream`) applies none.

## Adapters

`-adapter store` (the default) runs `-bin` once per step in the same fixture
copy and reads the last step's stdout. `-adapter metrics` runs `-ours` (a
command template; required) and reads `.metrics/` exactly as for upstream; it
is how upstream is always read, and the self-test (`-ours upstream`) uses it
without being asked.

| case | store adapter steps (each also gets `--set react.split=false`) |
|---|---|
| crap | `measure` (no step with `--no-coverage`: assay scores CC only, as crapper does; `upstream-coverage`: `measure --test-command '<crapper's coverage command>'`), `assay --only crap --report-only --set thresholds.crap=1`, `export --json -` |
| dry | `assay --only dry --report-only --set dry.min-lines=N --set dry.min-nodes=N --set thresholds.dry=X`, `export --json -` |
| mutate | `measure --mutants=all [--include-uncovered] --min-timeout 300`, `export --json -` |

An upstream flag without a translation (`storeSteps` in `cmd/oracle/store.go`)
is an error. The export document the adapter reads is the shared `--json`
envelope (`internal/report.Doc`; the producer is `internal/export`, whose
golden `internal/export/testdata/export.golden.json` this adapter's tests
also project, so the two cannot drift). Keys the adapter reads (`schema` 1;
every other key is ignored):

```json
{"schema": 1, "command": "export", "snapshot": {"id": 1, "tree": "…", …},
 "findings": [
   {"kind": "crap", "key": "crap:<file>#<ns>/<name>", "value": 32.244,
    "detail": {"ns": "shop.reports", "name": "_grade", "cc": 6, "coverage": 10.0, "crap": 32.244}},
   {"kind": "dup", "key": "dup:<a>|<b>", "value": 1.0,
    "detail": {"a": {"file": "src/shop/reports.py", "start_line": 4, "end_line": 12},
               "b": {"file": "src/shop/reports.py", "start_line": 15, "end_line": 23}}}],
 "sections": {"runs": […], "layers": {"mutants": [
   {"run": 3, "file": "src/shop/pricing.py", "ns": "shop.pricing.Cart", "form": "defn/add", "line": 14,
    "start_byte": 244, "end_byte": 245, "op": "…", "original": "<", "replacement": "<=",
    "label": "", "outcome": "survived", "sentinel": "", "killed_by": [], …}]}},
 "not_judged": […]}
```

* crap rows are the `crap` findings, whatever their `over`;
  `thresholds.crap=1` (config requires > 0; CRAP and CC are never below 1)
  makes every function one. `detail.coverage` (a percentage) and
  `detail.crap` are `null` without coverage. ns and name come from
  `detail`, not the key (both may contain `/`; a repeated name gets a
  `#2` ordinal in the key only).
* dry pairs are the `dup` findings at `thresholds.dry`; `value` is the score.
* mutants are `sections.layers.mutants`, one per `mutant` row of the
  snapshot joined with its `func` (file, ns, form). `label` ≠ `""` (React
  operators) is dropped; `sentinel: "<timeout>"` marks a timeout kill.

## Pair mode (`-pair`, the benchmark's parity)

`oracle -pair -tool crap|dry|mutate -metrics DIR -export FILE [-case NAME]
[-jsonl FILE]` compares one upstream run with one coderefinery run that
another program made (`bench/run.sh` on the benchmark repos), with the same
projection and judgement as a fixture case: DIR is the upstream run's
`.metrics` directory (or a copy), FILE the `coderefinery export --json`
document. Nothing is run and no scratch directory is claimed; `-jsonl`
appends one verdict line per call (the benchmark's `parity.jsonl`). Exit 0
PASS, 1 FAIL or ERROR, 2 usage.

## Tests

`harness/run.sh test` runs the oracle's unit tests (rounding and tolerance,
multisets, pair order, outcomes, timeout flakes, deviations, both adapters,
the universe checks, the store step translation) and smoke tests that run the
whole program on `cmd/oracle/testdata/repo` with fake tools: clean output
passes, a seeded change in one value per tool (CRAP 32.244 → 32.2441, score
…429 → …428, one outcome killed → survived) fails with exactly that diff, live
mode, the store adapter, timeout flakes, and `record` reproducing the golden
files byte for byte.

## Fixtures

`fixtures/` holds the projects; `setup.sh` (the four base fixtures) and
`setup-tests.sh` (the `-tests`, `-footprints` and React fixtures) recreate
their dependencies and remove caches (such as `__pycache__` or the Vitest
results cache) that could change test order or coverage. Re-record `values/`
after editing a fixture the matrix uses.

| fixture      | contents | tests |
|--------------|----------|-------|
| `python`     | `src/shop/` package: `Cart` class with methods and private `_discount`, a nested function, comprehensions with filters, conditional expressions, `match/case` with an or-pattern, `and`/`or` chains, `try/except` with two handlers, an untested `_grade` with `elif`/`while`, and the near-duplicates `summarize_orders`/`summarize_refunds`. `.venv` is a symlink to `.local/venvs/fixture-python` (pytest + coverage). | pytest, partial coverage |
| `typescript` | `Inventory` class with `private` and `#private` members, `??`, `?.`, a ternary, a top-level arrow function, `switch` with fallthrough, an Express-style `routes.ts` on a local `Router` stub, `badge.tsx` with JSX `&&`, and the near-duplicates in `stats.ts`. | Vitest 3 with @vitest/coverage-v8 |
| `javascript` | `lib/queue.js` (CommonJS class, `#private` field and method, getter, `??`, `?.`) and `lib/format.mjs` (ESM, arrow function, `switch`, near-duplicates `totals`/`weights`) | `node --test`; crapper wraps it in `npx c8` (a devDependency) |
| `go`         | module `example.com/ubfix`: package functions, an unexported `clampIndex`, `switch` with `&&`/`\|\|` cases, near-duplicates `SumPositive`/`SumWeights`. `geometry/`: value and pointer receivers, an unexported method, `select` | `go test`, partial coverage |

The others (`*-tests`, `*-footprints`, `python-setup`, `react`, `react-jsx`)
are the test-relevance and React fixtures of docs/design-tests.md,
docs/design-footprints.md and docs/design-react.md.

## Environment isolation (`env.sh`)

Every script sources `harness/env.sh`. Nothing is installed or cached outside
`/Users/matheusale/workspaces/ub-mode`:

| what | where |
|------|-------|
| upstream tool venvs | `upstream/<tool>/.venv` (where the wrappers expect them) |
| fixture Python (pytest, coverage) | `.local/venvs/fixture-python`, first `python3` on PATH |
| pip cache | `PIP_CACHE_DIR=.local/cache/pip`. `PIP_REQUIRE_VIRTUALENV=1` blocks installs outside a venv, which matters because crapper pip-installs coverage into `python3` when it is missing |
| npm | `npm_config_cache=.local/cache/npm` (npx included), `npm_config_prefix=.local/npm-global` |
| Go | `GOPATH=.local/go`, `GOMODCACHE=.local/go/pkg/mod`, `GOCACHE=.local/cache/go-build`, `GOENV=.local/go/env`, `GOTOOLCHAIN=local`. `go` on PATH is `.local/bin/go`, a wrapper around asdf's Go that sets `HOME=.local/home` for the go process only, because Go writes telemetry counters to `~/Library/Application Support/go` and no env var redirects that |
| other caches | `XDG_CACHE_HOME=.local/cache/xdg` |
| scratch copies | `.local/scratch/oracle/`, removed after each run unless `-keep` |
| determinism | `TZ=UTC`, `NO_COLOR=1`, `FORCE_COLOR=0`, `CI=1`, `LC_ALL=en_US.UTF-8` |
