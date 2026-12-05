# coderefinery benchmarks

Times `coderefinery` (`measure` → `assay` → `refine` over the store in
`.coderefinery/`) against Uncle Bob's Python originals (crapper, dryer,
mutator) on pinned open-source repos: wall time, CPU time (user+sys), peak
memory (max RSS), and whether both sides still compute the same **values**
(CRAP rows, duplicate pairs, mutant outcomes). It also runs the
test-elimination workflow (`measure --per-test --mutants`, `refine`) on the
`#tests` repos. Results and analysis: [RESULTS.md](RESULTS.md) (written with
the old command surface; see docs/benchmarks.md, History).

Everything stays inside `/Users/matheusale/workspaces/ub-mode` (or the
`REPO_ROOT` you export): repos are cloned under `.local/bench/repos`, work
copies live in `.local/bench/work`, results in `.local/bench/results/<name>`,
the `#tests` clones in `.local/bench-tests/repos` (all gitignored), and every
script sources `harness/env.sh`.

```
bench/
  repos.txt        corpus: name, URL, pinned SHA, language, size class, sparse subtree
                   (+ the commented #tests lines: sample and scope columns)
  fetch.sh         shallow, pinned clones (partial + sparse for giant repos); --tests for the #tests lines
  run.sh           matrix driver (phases below)
  cmd/bench/       stdlib-only Go runner: run / report / tests / count
  RESULTS.md       the write-up of the last full run (old command surface)
```

## Rerun

Prerequisites: the upstream tools and their venvs (`harness/fetch-upstream.sh`
if `upstream/` is missing) and `fixtures/setup.sh` (for measure-mutants).

```bash
cd /Users/matheusale/workspaces/ub-mode
OUT=.local/bench/results/$(date +%Y%m%d) bench/run.sh                 # the comparison matrix
bench/run.sh build assay-crap parity report                            # one workload into .local/bench/results/latest
REPOS="flask fzf" RUNS=5 bench/run.sh assay-crap assay-dry parity report
CODEREFINERY_SRC=worktree bench/run.sh build assay-dry parity report  # uncommitted changes
PROFILE_CASE="assay-dry typescript" bench/run.sh profile              # CPU + heap profile of coderefinery
bench/run.sh build tests-fetch tests-deps tests                        # test elimination on the #tests repos
```

Phases, in default order: `fetch build env help assay-crap assay-dry
measure-mutants assay-cover parity report`. Not in the default set:
`measure-plan`, `profile`, `tests-fetch`, `tests-deps`, `tests`. Each timing
phase appends to `$OUT/results.jsonl`; rerunning a case appends a new batch
and the report keeps the latest batch per case.

| phase (workload label) | coderefinery | upstream | what is timed |
|---|---|---|---|
| `help` (`help`) | `assay --help`, `measure --help` | `crapper`/`dryer`/`mutator --help` | startup cost, 2 warm-ups + 10 runs |
| `assay-crap` | `assay --only crap --report-only --set thresholds.crap=1 --set react.split=false`, no store | `crapper --no-coverage` | discovery, parsing, complexity, report; no test suite (assay without a store scores CC only, as crapper without coverage) |
| `assay-dry` | `assay --only dry --report-only --set thresholds.dry=0.8` | `dryer --threshold 0.8` | the duplicate pipeline at coderefinery's default threshold (dryer's own default is 0.82) |
| `measure-mutants` | `measure --no-coverage --mutants=all --include-uncovered` | `mutator --no-coverage` | a full mutation run on `fixtures/python` and `fixtures/go`: the tool's overhead around the fixtures' own tests |
| `assay-cover` | `measure --test-command <copy a Go profile and its go test -json>` + `assay --only crap` (one `/bin/sh` script) | `crapper --use-existing-coverage` | the coverage-reading path on fzf; the profile and results are produced once, untimed |
| `measure-plan` | `measure --mutants=all --plan` | `mutator --scan` | **not equivalent yet**: `--plan` prints modules and commands but does not enumerate mutant sites, so it is out of the default set and has no value parity |

`--set thresholds.crap=1` makes every function a CRAP finding, so the store
holds every row, as crapper prints every row; `react.split=false` keeps one row
per function, as crapper. Both are what the value oracle passes too.

Knobs (environment variables): `RUNS=3`, `WARMUP=1`, `TIMEOUT=30m`,
`SLOW=120s` (a warm-up slower than this becomes the single measured run),
`MAX_LOAD=4` / `LOAD_WAIT=3m` (wait for the 1-minute load average before
each case, then run anyway and record it), `REPOS`, `IMPLS`, `OUT`,
`CODEREFINERY_SRC=worktree` (benchmark the working tree instead of a `git
archive` of `HEAD`), `PROFILE_CASE` (`<workload> <repo>`), and for the tests
phases `TESTS_REPOS`, `TESTS_SAMPLE`, `TESTS_SCOPE`, `TESTS_PATHS`,
`TESTS_MUTANT_ARGS`, `TESTS_MUTANTS_TIMEOUT`, `TESTS_MUTANTS` (see below).

Outputs in `$OUT`: `results.jsonl` (one line per run), `parity.jsonl`,
`summary.md`, `summary.csv`, `env.txt`, `counts.jsonl`, and
`out/<workload>/<repo>/{upstream,coderefinery}.{stdout,stderr,root,exit}`
from the last run of each case, plus for cases with value parity
`upstream.metrics.<stamp>/` (a copy of the last run's `.metrics/`,
`upstream.metricsdir` points at it) and `coderefinery.export.<stamp>.json`
(`export --json` of the last run's store, `coderefinery.exportfile` points
at it). The tests phase adds `tests/<repo>/{refine,refine-group,refine-dups}.json`,
`tests-summary.json` and `summary-tests.md`.

## How a run is measured

`bench run` starts the command in its own process group, waits for it with
`wait4` (Go's `ProcessState.SysUsage()`), and records:

* **wall**: `time.Now` around start/wait.
* **CPU**: `ru_utime + ru_stime` from the child's rusage. On macOS and Linux
  this includes every descendant the child waited for (pytest, `go test`,
  the `/bin/sh` of assay-cover and both coderefinery commands it runs), so
  it is the CPU of the whole process tree. Orphaned grandchildren that are
  never waited for are not counted. The runner's own `RUSAGE_CHILDREN` delta
  is recorded as `children_cpu_s` as a cross-check.
* **max RSS**: `ru_maxrss`, bytes on macOS and KiB on Linux, normalised to
  bytes. This is the peak of the **single largest process** in the tree, not
  a sum: rusage merges children with `max`, not `+`. For assay and dry that
  is exactly the tool's peak; for measure it is the largest of coderefinery
  and the test processes.
* **load**: 1- and 5-minute load average just before the run.

Each case gets a warm-up run that is recorded but excluded from the stats
(it warms the OS page cache and Python's `__pycache__`), then `RUNS`
measured runs; the report shows the median and min–max. Inputs are restored
before every run (untimed), and nothing is deleted by a variable path:

* **Every coderefinery run starts without a store.** `measure` reuses a
  stored run whose inputs are unchanged and `assay` stores its findings, so a
  second run would time a reuse. The untimed `-pre` step `cd`s into the
  project and removes `.coderefinery/coderefinery.db{,-wal,-shm}` (`rm -f`)
  and `.coderefinery/work`, `.coderefinery/history` (`rm -rf` of those
  literal relative paths), plus upstream's `.metrics/crap.edn` and
  `.metrics/dry.edn` (`rm -f`); `mutator --scan` writes nothing. What is
  measured is therefore a cold store (the OS page cache is warm), never
  `measure --fresh` on an existing store.
* assay-crap, assay-dry, assay-cover, measure-plan run in a persistent
  per-implementation APFS clone (`.local/bench/work/<impl>/<repo>`).
* measure-mutants uses `bench run -fresh fixtures/<fx>`: the runner clones
  the pristine fixture into `.local/bench/runs/<batch>/run-<n>/<fx>` before
  every run, so neither mutator's snapshots nor a store carry over. The
  runner never deletes anything; `run.sh` clears `.local/bench/runs` with one
  literal `rm -rf` at the start of the phase.
* After the runs of a case with value parity, the last run's values are
  kept, untimed: upstream's `.metrics/` copied, coderefinery's store exported
  with `coderefinery --root <last run> export --json <file>`. A new file or
  directory per batch; nothing is overwritten.
* The only recursive deletes in `bench/` are literal paths under
  `.local/bench/` (`work`, `src`, `runs`, `cover/fzf`, `profile/src`,
  `profile/work`), run after `cd` to the repo root, and the store's
  `.coderefinery/work` / `.coderefinery/history` after `cd` into a project.
  `fetch.sh` updates existing checkouts in place.

Each implementation runs on its own copy, upstream first, then coderefinery,
never at the same time. The load wait happens once per case (`-wait-each`
makes it wait before every run).

## Parity (values, not bytes)

The command surfaces no longer share an output format (EDN files vs one
SQLite store), so the parity phase compares **values** with the value
oracle's projection (`harness/cmd/oracle`, docs/design-cli.md §7):
`oracle -pair -tool crap|dry|mutate -metrics <upstream .metrics copy>
-export <coderefinery export --json>` projects both sides onto the same rows
and judges them exactly as the fixture oracle does:

* **CRAP** (assay-crap, assay-cover): `(namespace, name) → (CC, coverage,
  CRAP)` at upstream's 4 decimals; crap findings of the export (every
  function, `thresholds.crap=1`) against `crap.edn`.
* **duplicates** (assay-dry): `{span a | span b} → score` at 12 decimals; dup
  findings against `dry.edn`.
* **mutants** (measure-mutants): `(file, namespace, form, byte span,
  original, replacement) → killed | survived`, React operators left out;
  the export's mutants layer against `.metrics/mutate/**.edn`. A kill by
  `<timeout>` on one side vs a survivor on the other is excused and counted
  as a flake (`-timeout-flakes`): a timeout under load is not a value.

Each verdict (PASS, FAIL with the number of differing rows and the first
diffs, ERROR when a side could not be read) is one line of
`parity.jsonl`; the report's parity column shows it. The fixture parity gate
remains `harness/run.sh oracle`.

## Test elimination (`#tests` repos)

The `#tests` lines of `repos.txt` (commented, so `fetch.sh` and the timing
phases skip them) drive a scripted workflow of the test gates on real repos:

```bash
cd /Users/matheusale/workspaces/ub-mode
bench/run.sh build tests-fetch tests-deps                      # clone + install, once
OUT=.local/bench/results/$(date +%Y%m%d)-tests bench/run.sh tests
TESTS_REPOS=flask TESTS_SAMPLE=src/flask/json/tag.py TESTS_SCOPE=json_tag RUNS=1 bench/run.sh tests   # a quick one
```

* `tests-fetch`: `fetch.sh --tests` clones each repo whole, pinned, into
  `.local/bench-tests/repos/<name>`.
* `tests-deps`: per repo, inside its clone: flask a `.venv` with `pip
  install -e . asgiref pytest python-dotenv pytest-cov coverage`;
  ts-pattern `npm ci --ignore-scripts` + `jest-junit`; fzf `go mod download`;
  bytes `cargo fetch`; commons-cli `mvn dependency:resolve`. Toolchains:
  Python 3.12 (asdf), Temurin 21 + `.local/tools/maven`, Rust 1.99.1 with
  `CARGO_HOME=.local/cargo-home` (cargo-nextest and cargo-llvm-cov installed
  there), Node from the PATH; an environment that already sets
  `JAVA_HOME`/`CARGO_HOME`/`MAVEN_OPTS` wins.
* `tests`, per repo, in its clone, coderefinery only:
  1. `tests-measure`: `measure [paths]` (results + coverage), `RUNS` times,
     each from an empty store. `paths` (`TESTS_PATHS`) is `src` for flask,
     whose `examples/` are separate pytest projects measure would treat as
     modules (they need their own installs; exit 2), and the whole repo
     otherwise;
  2. `tests-per-test`: `measure --per-test` (footprints), likewise. The
     footprint overhead is median(per-test) / median(plain) − 1 (the old
     method paired the runs back to back; now each case's runs are
     consecutive, with the load recorded);
  3. `tests-mutants`: `measure --per-test --mutants=all $TESTS_MUTANT_ARGS
     <sample files>`, once, from an empty store, time-boxed by
     `TESTS_MUTANTS_TIMEOUT` (default 60m). Its wall includes the per-test
     run. Attribution is always on. A run killed by the time box stores no
     mutants: shrink the sample instead;
  4. `tests-refine`, `tests-refine-group`, `tests-refine-dups`: `refine
     --json --report-only`, `refine --group …`, `refine --only dups …` over
     that store (timed; the JSON is kept as `tests/<repo>/*.json`);
  5. `bench tests` reads those documents and the timings and writes
     `tests-summary.json` and `summary-tests.md`: tests, mutants (killed /
     attributed / survived / uncovered / `<timeout>` / `<build>`), zero-kill,
     shadowed and offenders over the **tests in scope**, the unique-kill
     distribution, the covering set, the `--group` view, the footprint
     findings (re-tested, only guard, same path, same assertion, with
     distinct tests and functions), untested arms, levels, duplicated test
     pairs, suite and offender seconds, and the per-step wall times.
* **Sample and scope.** Mutation is sampled (the `sample` column: files or
  directories passed to `measure` as positionals). A test whose file is
  about an unsampled module kills nothing by construction, so zero-kill and
  shadowed are counted over the tests in scope: the `scope` column (test-file
  stems: `test_x.py`, `x_test.go`, `XTest.java`, `x.rs` → `x`), by default
  all tests when the sample holds a directory, else the sample files' stems.
  refine's own counts over every row are kept as `whole_suite`.
  `TESTS_SAMPLE` / `TESTS_SCOPE` replace both columns for a run (written to
  `tests/<repo>/sample.txt` / `scope.txt`).

What changed from the 2026-11-07 manual recipe: no `--fix-go-coverage`,
`--attribute`, `MAVEN_ARGS='-P!jacoco'` or `src/main` filter (all fixed in the
new surface: docs/design-cli.md §6; flask keeps `src` for its examples); the worker-only failures
summarize.py excluded by hand (flask `test_run_cert_path`) are now refine's
"left out" rows (the canary); skipped and failing tests are left out by
refine too. Still manual: choosing the sample (a whole `src/` of a large repo
runs for hours) and reading the tests for false positives (the verdicts in
`scripts/tests-elimination/examples.json`). The website numbers
(`bench/results/tests-elimination.json`) are assembled by
`scripts/tests-elimination/assemble.py` (next section).

### Scripts (`bench/scripts/tests-elimination/`)

What a full test-elimination run adds around the `tests` phase, committed so
the website JSON is rebuildable from the repo (the raw outputs stay in the
run directory, `.local/bench-tests/runs-final/` by default, `TESTS_RUN`):

```bash
cd /Users/matheusale/workspaces/ub-mode
bench/run.sh build                                              # .local/bench/bin/coderefinery from HEAD
export TESTS_RUN=$PWD/.local/bench-tests/runs-$(date +%F)
bench/scripts/tests-elimination/lane.sh flask commons-cli ts-pattern bytes fzf
NEXTEST_TEST_THREADS=1 bench/scripts/tests-elimination/lane.sh ripgrep   # its ignore tests race in parallel
NEXTEST_TEST_THREADS=1 bench/scripts/tests-elimination/engine.sh ripgrep # mirrors vs schemata, same scope
TESTS_SAMPLE=src/util/chars.go,src/tokenizer.go,src/merger.go,src/history.go bench/scripts/tests-elimination/engine.sh fzf
source bench/scripts/tests-elimination/env.sh
python3 -I bench/scripts/tests-elimination/engine_compare.py fzf ripgrep   # verdict parity and cost per engine
python3 -I bench/scripts/tests-elimination/check_examples.py    # each hand-checked example: present / left out / GONE
python3 -I bench/scripts/tests-elimination/assemble.py "$(date -u +%FT%TZ)" "2026-12-05: v0.2.0 release candidate"
```

* `env.sh`: toolchains inside the repo folder (Python 3.12.3, Temurin 21 +
  `.local/tools/maven`, Rust 1.99.1 with `CARGO_HOME=.local/cargo-home`),
  `CR` (the bench-built binary), `BT`, `TESTS_RUN`.
* `lane.sh <repo>...`, serially, per repo in its clone: `bench/run.sh tests`
  (`RUNS=1 WARMUP=0` by default, `TESTS_MUTANTS_TIMEOUT=120m` (45m before v0.2.0, whose
  kill confirmation doubles the mutation wall: fzf took 60 min),
  `TESTS_MUTANT_ARGS="--min-timeout 300 --max-workers 3"`, `MAX_LOAD=10`,
  `LOAD_WAIT=60s`), `--json assay --report-only` (timed), `export --json`, the
  **impact demo** (`impact_change.py` renames one local variable in one
  sampled function on a fixed line range of the pinned SHA, the replacement
  count checked, and commits it; then `measure --per-test --mutants --base
  HEAD~1 --affected --plan --verbose <sample> <call>` and the same without `--plan`, timed,
  `--json`; `refine`; the clone is reset to the pinned SHA), a copy of the
  store (`<repo>/store/`), and `pairs.py $PAIRS <repo>` (default 3). After
  every step it lists and kills, by pid, test processes a run left behind
  (PPID 1 under the clone's `.coderefinery/work/workers/`: `lane.log`,
  `orphans.txt`). ripgrep is measured as `crates` (its root workspace): the
  separate `fuzz/` workspace has no tests, and cargo would rewrite upstream's
  stale `fuzz/Cargo.lock`, which dirties the snapshot impact mode needs.
* `engine.sh <repo> [engine...]`: the same mutants scope under each engine
  (`mirrors`, then `schemata`; docs/design-mutants-engine.md). From an empty
  store, `measure --per-test <sample> <call>` once and a copy of that store;
  per engine the copy is restored, a new `TMPDIR`/`GOTMPDIR` made under
  `.local/bench-tests/engine-tmp/`, and `--set mutants.engine=<engine> measure
  --per-test --mutants=all $TESTS_MUTANT_ARGS <sample> <call>` timed once by
  `bench run` (it carries the stored layers and runs only the mutants); peak
  disk = max over 1 s samples of `du` of `.coderefinery/work` plus the temp
  dir; builds are counted by a logging `go` first on `PATH` (every `go test`,
  `-c` builds apart) and a logging `RUSTC_WRAPPER` (rustc runs and the cargo
  processes that ran them; under schemata the engine runs it below its own);
  then `export --json`, and leftovers (work dir, temp dir, `git status`, PPID-1
  test processes). `TESTS_SAMPLE` replaces the sample. Outputs:
  `$TESTS_RUN/engine/<repo>/`.
* `engine_compare.py <repo>...`: every mutation site of the mirrors run
  against the schemata run (outcome, sentinel, narrowing, killers) and each
  run's cost → `$TESTS_RUN/engine/<repo>/compare.json`, which `assemble.py`
  adds as `engine_comparison`.
* `pairs.py N <repo>...`: footprint overhead as back-to-back pairs
  (`measure`, then `measure --per-test`, each from an empty store; one warm-up
  pair), wall and rusage CPU → `$TESTS_RUN/pairs.jsonl`. It replaces the
  store, so it runs last.
* `check_examples.py [repo...]`: looks up every example of `examples.json` in
  the run's refine outputs by short id; for a missing one it prints the
  findings that now name the same test.
* `assemble.py <generated_at> <run label>`: writes
  `bench/results/tests-elimination.json` from `tests-summary.json`,
  `results.jsonl`, the impact outputs, `pairs.jsonl`, `examples.json`,
  `extra.json` (runner, status, caveats, false-positive classes per repo; the
  headline note; optionally `run_dir`, a repo's outputs from another run
  directory, `scope_id_prefix`, the scope as a test-id prefix for Rust in-file
  unit tests, which carry no file, and `mutation_runs`) and `definitions.json`; `compared_to` (per repo and in the
  summary) is read from `tests-elimination-2026-11-07.json`,
  `tests-elimination-2026-11-09.json` and `tests-elimination-2026-11-09-final.json`
  (keys `2026-11-07`, `2026-11-09`, `2026-11-09-final`; examples carry
  `status_vs_2026_11_09_final`, `vs_final` in examples.json). Each example's `detail` is the tool's
  own finding, looked up by short id; verdict `fixed` marks an earlier false
  positive the tool no longer reports.
* `find.py refine.json SUBSTR [kind]`: the findings and kill-matrix row that
  mention a test or function (for the hand checks).

### Rerun notes (2026-11-08 run)

The 2026-11-08 rerun (docs/benchmarks.md, History) used the `tests` phase
unchanged, one repo per invocation (`TESTS_REPOS=<name> OUT=<dir>`, two
lanes in parallel), and added around it, from
`.local/bench-tests/scripts-2026-11-08/` (gitignored, with the run; the
committed successors are `scripts/tests-elimination/` above):

* `lane.sh <repo>...`: `bench/run.sh tests` with `MAX_LOAD=10 LOAD_WAIT=60s
  RUNS=3 WARMUP=1 TESTS_MUTANTS_TIMEOUT=90m TESTS_MUTANT_ARGS="--min-timeout
  300 --max-workers 3"`, then `--json assay --report-only` (timed once), `export
  --json`, and the **impact demo**: `impact_change.py` renames one local
  variable in one sampled function (fixed line range of the pinned SHA, the
  replacement count checked), commits it in the clone, runs `measure --per-test
  --mutants --base HEAD~1 --plan --verbose <sample>` and then the same without
  `--plan` (timed, `--json`), `refine`, and resets the clone to the pinned SHA.
* `pairs.py 3 <repo>...`: the footprint overhead as back-to-back pairs
  (`measure`, then `measure --per-test`, each from an empty store; one warm-up
  pair), wall and rusage CPU, after every mutation run (it replaces the store).
* `assemble.py <generated_at>`: writes `bench/results/tests-elimination.json`
  from `tests-summary.json`, `results.jsonl`, the impact outputs, `pairs.jsonl`
  and the hand-checked `examples.json` / `extra.json` (each example is looked
  up by its finding's short id, so its `detail` is the tool's own data).

Repo specifics: `ripgrep` has a `#tests` line now (sample
`crates/globset/src/glob.rs`) but no `tests-deps` recipe (`cargo fetch` in the
clone by hand). Measuring the ripgrep root also measures `fuzz/`, which has no
tests (exit 2), and cargo rewrites upstream's stale `fuzz/Cargo.lock`: restore
it (`git checkout -- fuzz/Cargo.lock`) before a run whose snapshot must be
clean (impact mode needs a clean base). Old tool outputs left in a clone
(`.metrics/`, `target/mutation-workers`, `target/coverage`) were moved out
before the run: Jest would collect old worker copies. After a mutation run,
check for leftover test processes (`ps -Ao ppid,args | grep
'.coderefinery/work/workers'`, PPID 1): a mutant that hangs is reported as
`<timeout>` but its test binary keeps running (docs/benchmarks.md, bugs).

## Profile

`bench/run.sh profile` (`PROFILE_CASE="<workload> <repo>"`, default
`"assay-dry typescript"`) extracts the root Go module (`git archive HEAD`) to
`.local/bench/profile/src`, wraps `main` in a pprof harness
(`CODEREFINERY_CPUPROFILE`, `CODEREFINERY_MEMPROFILE`,
`CODEREFINERY_HEAPPROFILE`) and runs the workload's coderefinery command on a
fresh copy of the repo; `go tool pprof -top` output lands in
`.local/bench/profile/<workload>-<repo>/`.
