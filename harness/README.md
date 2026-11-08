# coderefinery verification harness

This harness runs coderefinery and the upstream Python tools (crapper, dryer,
mutator) on the same fixture projects and compares what they produce. It has
two programs:

* **`cmd/oracle`, the value oracle** (the redesign's check, docs/design-cli.md §7):
  compares only the numbers: per function complexity, coverage and CRAP; per
  duplicate pair the score; per mutation site the outcome. See
  [Value oracle](#value-oracle-cmdoracle).
* **`cmd/compare`, byte parity** (until Phase 2 deletes it): exit code,
  stdout, every file under `.metrics/`, and (for information) stderr.

Everything lives inside `/Users/matheusale/workspaces/ub-mode`.

```
harness/
  env.sh            source first: isolates every cache, venv and toolchain path
  run.sh            matrix runner (wraps cmd/compare; `run.sh oracle ...` wraps cmd/oracle)
  matrix.txt        the byte-parity variant matrix
  oracle.txt        the value-oracle matrix
  cmd/oracle/       the value oracle (stdlib-only Go, module coderefinery/harness)
  cmd/compare/      the byte-parity comparison program
  internal/matrix/  matrix files and command templates (both programs)
  internal/fixture/ fixture copies and command runs (both programs)
  internal/edn/     EDN parser + structural comparison
  internal/textdiff unified line diff (cmd/compare only)
  values/<tool>/<fixture>/<variant>.json   recorded upstream VALUES (oracle golden mode)
  golden/<tool>/<fixture>/<variant>/   recorded upstream outputs (byte parity)
  UPSTREAM.md       upstream commits, test-suite results, quirks, nondeterminism
  logs/             upstream pytest logs, record/selftest logs
fixtures/           pristine fixture projects (never run in place) + setup.sh
.local/             venvs, caches, GOPATH, scratch copies, go wrapper
```

## Quick start

```bash
cd /Users/matheusale/workspaces/ub-mode
fixtures/setup.sh                # once: fixture venv, .venv symlink, node_modules
harness/run.sh test              # harness unit tests
harness/run.sh selftest          # upstream vs golden: must be 36/36 PASS
harness/run.sh check             # coderefinery vs golden (bin/coderefinery)
harness/run.sh live              # coderefinery vs upstream, both running at the same time
harness/run.sh oracle            # value oracle: coderefinery (measure/assay/export) vs harness/values
```

`run.sh` modes:

| mode       | what runs                                                               |
|------------|-------------------------------------------------------------------------|
| `record`   | upstream on every case. Rewrites `golden/`. Do this only after changing fixtures, the matrix or upstream. |
| `check`    | ours, diffed against golden (default)                                   |
| `live`     | upstream and ours at the same time on separate fixture copies           |
| `selftest` | `-ours upstream` against golden: checks the harness and nondeterminism  |
| `selflive` | upstream against upstream, live                                         |
| `test`     | `go test ./...` for the harness                                         |

Extra arguments go to `cmd/compare`. The useful ones:

```
-tool crap,dry,mutate     -fixture python,go     -variant default,full     (filters; default all)
-ours '<template>'        default: /Users/matheusale/workspaces/ub-mode/bin/coderefinery {tool} {args}
                          'upstream' = the upstream tool itself
-upstream '<template>'    default: {upstream}/{upstream_tool}/{upstream_tool} {args}
-ours-mutate-args '...'   appended to ours on mutate cases (default --min-timeout 300; see "Mutant timeouts")
-upstream-mutate-args '...'  same for upstream (default --timeout-factor 1000)
-live [-serial]           live mode. -serial runs upstream, then ours (no CPU contention)
-float-tol 1e-4           absolute tolerance for EDN floats (default 0 = exact)
-ignore-keys tested-at    EDN map keys ignored at any depth (comma list)
-strict-stderr            a stderr mismatch fails the case (default: shown in the table only)
-show-stderr              print stderr diffs too
-max-diffs 5 -diff-lines 60   how much detail to print
-no-normalize             turn off the duration/clock masking (paths are always masked)
-keep                     keep the scratch copies under .local/scratch/<run-id>/
-list                     print the selected cases and exit
-v                        print each command
```

Template placeholders: `{tool}` (crap|dry|mutate), `{upstream_tool}`
(crapper|dryer|mutator), `{upstream}`, `{repo_root}`, `{fixture}`, `{variant}`,
and `{args}`, which must be a word of its own and expands to the case's
arguments. Examples:

```bash
harness/run.sh check -ours 'go run ./cmd/coderefinery {tool} {args}' -tool crap
harness/run.sh live -fixture go -variant full -max-diffs 20
```

The exit status is 0 when every selected case passes, 1 when any fails or
errors, and 2 on a usage error.

## Value oracle (`cmd/oracle`)

```bash
harness/run.sh oracle                      # golden: ours (store adapter) vs harness/values/ (CI; upstream not needed)
harness/run.sh oracle live [-serial]       # upstream and ours on separate copies of each fixture
harness/run.sh oracle record               # run upstream, rewrite harness/values/
harness/run.sh oracle selftest             # upstream vs harness/values/: nondeterminism check
harness/run.sh oracle -tool mutate -fixture go,python -max-diffs 30
harness/run.sh oracle -adapter metrics -ours '<tmpl>'  # read ours from .metrics/ EDN like upstream
```

Each case copies the fixture to `.local/scratch/oracle/<side>/<case>/<fixture>`
(the only directory the oracle ever removes; one oracle run at a time per
checkout, a second one refuses to start), runs the tool, and **projects** what
it wrote onto rows. Only the rows are judged:

| tool | row key | values | from upstream / `-adapter metrics` |
|---|---|---|---|
| crap | (namespace, name); a repeated key is a multiset | complexity, coverage %, CRAP (coverage and CRAP `nil` without coverage) | `.metrics/crap.edn` `:entries` |
| dry | the pair of spans (file, start line, end line), sides sorted | score | `.metrics/dry.edn` `:candidates`; no file after exit 0 = no candidates (dryer has no `.js`) |
| mutate | site: file, namespace, form, byte span, original, replacement | outcome: killed, survived or uncovered | `.metrics/mutate/**.edn` `:outcomes`, plus uncovered sites (below) |

Formats, stdout, stderr and exit codes are not compared. An exit code that
means "no valid values" (crapper/dryer ≠ 0, mutator ∉ {0, 3}, a timeout, a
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
unrounded store value passes when it rounds to upstream's number and a change
in the last printed digit fails. `-float-tol X` replaces this with
|want − got| ≤ X (never for complexity or outcomes).

**Mutant timeouts.** A timeout counts as killed (upstream has no timeout
status), and a slow mutant under CPU load can flip from survived to killed.
The metrics adapter cannot see timeouts, so they are kept out of play: ours
runs with `--min-timeout 300` (`-ours-mutate-args`, store adapter
`-min-timeout`) and upstream with `--timeout-factor 1000`
(`-upstream-mutate-args`, used by `record` too). No fixture mutant hangs, so
neither value changes an outcome. The store records timeouts (`mutant.sentinel
= '<timeout>'`): with `-adapter store -timeout-flakes`, a site killed by a
timeout on one side and survived on the other is printed as `flake` and does
not fail the case. Default off: a flake is a mismatch.

**Report.** One row per case (`WANT`/`GOT` row counts, `DIFFS`, `PASS`/`FAIL`/
`ERROR`), then for each case that did not pass its error or its first
`-max-diffs` (10) value diffs. With a copy of `values/` seeded with three
changes (a CRAP, an outcome, a deleted uncovered row) and `-values <copy>`:

```
=== FAIL crap/python/coverage  args=[]
  value    shop.reports _grade crap: want 32.2441, got 32.244

=== FAIL mutate/python/full  args=[]
  value    src/shop/pricing.py shop.pricing.Cart defn/add [223,224) "1"->"0" outcome: want survived, got killed
  extra    src/shop/pricing.py shop.pricing.Cart defn/expensive [564,565) ">"->">="  got outcome=uncovered

SUMMARY mode=golden adapter=metrics cases=86 PASS=84 FAIL=2 ERROR=0 | crap 29/30 dry 32/32 mutate 23/24 | rows=802 diffs=3 flakes=0
```

`missing`/`extra` name a row only one side has; `(#n)` marks the n-th row of
a repeated key.

Exit 0 when every case passes, 1 on any FAIL or ERROR, 2 on a usage error.

### Oracle deviations (`oracle-deviations.txt`)

A case where coderefinery differs from upstream on purpose (an upstream bug
we fix) is listed, per adapter, as `<adapter> <case> <rule> <reason>`. A
listed case is `DEVIATION` (it does not fail the run) only when it has at
least one diff and every diff is one its rule allows; a diff outside the rule
fails as usual, and so does a listed case with **no** diff (the fix stopped
working, or the entry is stale). Rules:

| rule | allows |
|---|---|
| `want-uncovered` | an outcome diff where upstream says `uncovered` and ours ran the site (`killed` or `survived`) |
| `want-survived` | an outcome diff where upstream says `survived` and ours says `killed` |
| `coverage-values` | a CRAP row's `coverage`/`crap` diff (the rows and complexities still match) |

The summary counts them apart (`PASS=21 DEVIATION=3 FAIL=0 …`); the per-tool
counts include them. `-deviations FILE` reads another list; self-test
(`-ours upstream`) applies none.

### Oracle matrix (`oracle.txt`)

Only variants that change values. Args are upstream's.

| tool | variant | args | fixtures |
|---|---|---|---|
| crap | `coverage` | (none) | the 12 below + `react`, `react-jsx` |
| crap | `upstream-coverage` | (none; the store adapter's measure runs crapper's own coverage command) | `typescript ts-footprints react javascript js-footprints js-jest-tests` |
| crap | `no-coverage` | `--no-coverage` | the 12 + `react`, `react-jsx`, `rust-footprints`, `java-footprints` |
| dry | `default` | `--threshold 0.8` (the new default; upstream's own is 0.82) | as crap `no-coverage` |
| dry | `loose` | `--min-lines 3 --min-nodes 5 --threshold 0.8` | as crap `no-coverage` |
| mutate | `include-uncovered` | `--no-coverage` (the universe) | the 12 |
| mutate | `full` | (none) | the 12 |

The 12: `python typescript javascript go python-footprints go-footprints
ts-footprints js-footprints python-tests go-tests ts-tests js-jest-tests`.
Left out: Rust and Java coverage (upstream needs `cargo llvm-cov` from a
`.tool-versions`-pinned toolchain and `mvn`; without them it scores 0 %, an
environment value, not a tool value) and their mutants (no coverage, a cargo
or Maven build per mutant); `react` mutants (2 × 2.5 min, React operators are
coderefinery-only anyway). `mutate/go*/full` pins upstream bug #3 (every site
uncovered): the store adapter, which measures Go coverage, differs there by
design, and `oracle-deviations.txt` lists those cases (below).

### Adapters

`-adapter store` (the default) runs `-bin` (`{repo_root}/bin/coderefinery`)
once per step in the same fixture copy and reads the last step's stdout.
`-adapter metrics` runs `-ours` (a command template) and reads `.metrics/`
exactly as for upstream; it is how upstream is always read, and the self-test
(`-ours upstream`) uses it without being asked.

| case | steps (each also gets `--set react.split=false`) |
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

**Phase 2 flip**:
1. Done: `export --json` emits the envelope above (mutants moved under
   `sections.layers`; `thresholds.crap=1`).
2. Done: `harness/run.sh oracle -adapter store` passes, with the Go
   deviations listed in `oracle-deviations.txt`.
3. Done: `store` is the default of `-adapter`; the metrics adapter stays
   (upstream, the self-test, `-ours` templates).
4. Delete `cmd/compare`, `matrix.txt`, `golden/`, `internal/textdiff` and the
   byte-parity sections of this README; `run.sh` keeps only the oracle modes.

### Tests

`harness/run.sh test` runs the oracle's unit tests (rounding and tolerance,
multisets, pair order, outcomes, timeout flakes, both adapters, the universe
checks, the store step translation) and smoke tests that run the whole program
on `cmd/oracle/testdata/repo` with fake tools: clean output passes, a seeded
change in one value per tool (CRAP 32.244 → 32.2441, score …429 → …428, one
outcome killed → survived) fails with exactly that diff, live mode, the store
adapter, timeout flakes, and `record` reproducing the golden files byte for
byte.

## Byte parity (`cmd/compare`)

The pre-redesign check; Phase 2 deletes it with the old commands.

### What a case compares

Each case copies `fixtures/<fixture>` to a fresh scratch directory
`.local/scratch/<run-id>/<side>/<tool>__<fixture>__<variant>/<fixture>`. On
macOS the copy is an APFS clone, so node_modules costs nothing. The command
runs there with the environment from env.sh. The last path component is
always the fixture name, so tool output that includes the root's basename
matches. The pristine fixtures are never written to.

| column  | rule |
|---------|------|
| EXIT    | exit codes equal |
| STDOUT  | equal after normalisation (below) |
| STDERR  | equal after normalisation. Informational unless `-strict-stderr` |
| METRICS | every file under `.metrics/` exists on both sides, and each `.edn` is structurally equal: maps compared without regard to key order, vectors and lists by position, ints and floats are different types (`1` ≠ `1.0`), floats exact unless `-float-tol` is set, `-ignore-keys` skipped. Non-EDN files are compared byte for byte. `ok n/m` counts the equal files. |
| RAW     | byte-identical `.metrics` files out of the total, after masking only `:tested-at "..."` |
| RESULT  | PASS = EXIT, STDOUT and METRICS all ok (and STDERR with `-strict-stderr`). ERROR = something could not run, e.g. coderefinery is missing |

After the table, the first `-max-diffs` failing cases are printed: exit codes,
a unified diff of stdout, and EDN differences with paths such as
`$ :entries[0] :crap: want 32.244, got 32.2441`. A summary line comes last:

```
SUMMARY mode=golden cases=36 PASS=36 FAIL=0 ERROR=0 | metrics files=55 semantic-equal=55 raw-equal=55 | stderr-equal=36/36
```

#### Normalisation (applied to both sides)

* The scratch root (plus its `/private` and symlink-resolved forms) becomes
  `<ROOT>`, and the repo root becomes `<REPO_ROOT>`.
* Test-runner timings become `<DUR>` / `<TIME>`: vitest `Start at` and
  `Duration`, node `--test` `(1.2ms)` and `duration_ms`, `go test`
  `ok pkg 0.8s` / `(cached)`, pytest ` in 0.02s`, and any other `<n>ms` or
  `<n.n>s`.
* vitest prints each test file's result line in completion order, which
  varies run to run, so each contiguous block of `✓ <file>.test.ts (...)`
  lines is sorted.
* `.metrics`: the `:tested-at` value is ignored for semantic equality and
  masked for raw equality.

`UPSTREAM.md` explains why each rule is needed. Mutator's timeouts are not
masked; they are kept out of play instead (next section).

#### Mutant timeouts

A mutant's timeout is `max(2 s, 10 × baseline)`, from one baseline run. Under
heavy CPU load a slow mutant used to flip from survived to killed. Every
mutate case therefore gets extra arguments on top of its matrix row:

| side | flag | default |
|---|---|---|
| ours (`check`, `live`) | `-ours-mutate-args` | `--min-timeout 300` (hidden coderefinery flag, DEVIATIONS.md "mutate --min-timeout") |
| upstream (`record`, `live`, `selftest`, `selflive`) | `-upstream-mutate-args` | `--timeout-factor 1000` |

Neither value reaches stdout, stderr or `.metrics`: they only decide when a
run is cut off, and no fixture mutant hangs (the longest case runs under a
minute at load 170). Pass `-ours-mutate-args ''` to run the bare matrix row.
`argv.txt` records the arguments the next `record` actually used.

### Variant matrix (`matrix.txt`)

`*` means every fixture: python, typescript, javascript, go. That makes 36
cases.

| tool     | variant       | args |
|----------|---------------|------|
| crap     | `default`     | (none): runs the coverage tools |
| crap     | `no-coverage` | `--no-coverage` |
| crap     | `threshold`   | `--threshold 10`: exits 2 with `CRAP threshold exceeded` on stderr |
| dry      | `default`     | (none) |
| dry      | `loose`       | `--min-lines 3 --min-nodes 5` |
| dry      | `edn-loose`   | `--edn --min-lines 3 --min-nodes 5 --threshold 0.7` |
| mutate   | `scan`        | `--scan` (fresh copy, so no coverage report exists) |
| mutate   | `full`        | (none): coverage, baseline, every covered mutant |
| mutate   | `no-coverage` | `--no-coverage`: every site, which is the only way Go mutants run (see UPSTREAM.md #3) |

To add a case, add a line `<tool> <fixture|*> <variant> [shell-quoted args]`,
then run `harness/run.sh record -tool <tool> -variant <variant>` to record its
golden output.

## Fixtures

All four test suites pass. Each full mutator run takes under 30 s.

| fixture      | contents | tests |
|--------------|----------|-------|
| `python`     | `src/shop/` package: `Cart` class with methods and private `_discount`, a nested function, comprehensions with filters, conditional expressions, `match/case` with an or-pattern, `and`/`or` chains, `try/except` with two handlers, an untested `_grade` with `elif`/`while`, and the near-duplicates `summarize_orders`/`summarize_refunds`. `.venv` is a symlink to `.local/venvs/fixture-python` (pytest + coverage). | pytest, partial coverage |
| `typescript` | `Inventory` class with `private` and `#private` members, `??`, `?.`, a ternary, a top-level arrow function, `switch` with fallthrough, an Express-style `routes.ts` (two `GET /users` callbacks, `POST`, `DELETE /users/:id`) on a local `Router` stub (no express install needed, and the handlers are callable from tests), `badge.tsx` with JSX `&&`, and the near-duplicates in `stats.ts`. | vitest 3 with @vitest/coverage-v8 preinstalled (crapper uses vitest's own coverage) |
| `javascript` | `lib/queue.js` (CommonJS class, `#private` field and method, getter, `??`, `?.`) and `lib/format.mjs` (ESM, arrow function, `switch`, near-duplicates `totals`/`weights`) | `node --test`. crapper wraps it in `npx c8`, and c8 is a devDependency, so it never touches the network |
| `go`         | module `example.com/ubfix`: package functions, an unexported `clampIndex`, `switch` with `&&`/`\|\|` cases, near-duplicates `SumPositive`/`SumWeights`. `geometry/`: value and pointer receivers, an unexported method, `select` | `go test`, partial coverage |

`fixtures/setup.sh` recreates the dependencies: the fixture venv, the `.venv`
symlink, and `npm ci` for both node fixtures. It also removes caches (such as
`__pycache__` or the vitest results cache) that could change test order or
coverage. Re-record golden after editing any fixture.

## Environment isolation (`env.sh`)

Every script sources `harness/env.sh`. Nothing is installed or cached outside
`/Users/matheusale/workspaces/ub-mode`:

| what | where |
|------|-------|
| upstream tool venvs | `upstream/<tool>/.venv` (where the wrappers expect them) |
| fixture Python (pytest, coverage) | `.local/venvs/fixture-python`, first `python3` on PATH |
| pip cache | `PIP_CACHE_DIR=.local/cache/pip`. `PIP_REQUIRE_VIRTUALENV=1` blocks installs outside a venv, which matters because crapper pip-installs coverage into `python3` when it is missing |
| npm | `npm_config_cache=.local/cache/npm` (npx included), `npm_config_prefix=.local/npm-global` |
| Go | `GOPATH=.local/go`, `GOMODCACHE=.local/go/pkg/mod`, `GOCACHE=.local/cache/go-build`, `GOENV=.local/go/env`, `GOTOOLCHAIN=local`. `go` on PATH is `.local/bin/go`, a wrapper around asdf's Go 1.26.1 that sets `HOME=.local/home` for the go process only, because Go writes telemetry counters to `~/Library/Application Support/go` and no env var redirects that |
| other caches | `XDG_CACHE_HOME=.local/cache/xdg` |
| scratch copies | `.local/scratch/<run-id>/`, removed after each run unless `-keep` |
| determinism | `TZ=UTC`, `NO_COLOR=1`, `FORCE_COLOR=0`, `CI=1`, `LC_ALL=en_US.UTF-8` |
