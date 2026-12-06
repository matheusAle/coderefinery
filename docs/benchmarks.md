# coderefinery benchmarks

This is the permanent record of how `coderefinery` was benchmarked against
Uncle Bob's Python originals and what each run found. `coderefinery` (the Go
module at the repo root) is the stdlib-only Go port. The originals are
`crapper`, `dryer` and `mutator` in `upstream/` (Python 3.12 + py-tree-sitter).

* Harness: [`bench/`](../bench/) ([README](../bench/README.md), corpus in
  [`repos.txt`](../bench/repos.txt), driver [`run.sh`](../bench/run.sh),
  clones via [`fetch.sh`](../bench/fetch.sh), runner in
  [`bench/cmd/bench/`](../bench/cmd/bench/)).
* Write-up of the last full run: [`bench/RESULTS.md`](../bench/RESULTS.md).
* Parser divergences found by the benchmarks:
  [`docs/PARSER-BUGS.md`, "Found by benchmarks"](PARSER-BUGS.md#found-by-benchmarks).
* Raw data: `.local/bench/results/<YYYYMMDD>/` (gitignored).

Sections 1–3 describe the method and change only when the harness changes.
Sections 4–6 hold the **current baseline** (the 2026-11-03 run). Every run,
including the baseline and any run after an optimisation, gets a dated entry
in [History](#8-history). New entries are appended there; earlier ones are
never overwritten.

The tool was called `ubgate` until it was renamed to `coderefinery` on
2026-11-03. Sections 3–6, the History entries and any measurement quoted from
runs before the rename call it `ubgate`; that data is kept as recorded.

---

## 1. Goal and questions answered

Before `coderefinery` replaces the Python tools, we want to know whether it is at
least as good on real, large codebases, not just on the parity fixtures:

1. **Speed**: wall time per workload, per repo, and at startup.
2. **CPU**: total work done (user+sys), which matters on shared machines and
   in CI.
3. **Memory**: peak resident set size (max RSS).
4. **Value parity at scale**: do both tools produce the same values (CRAP
   rows, duplicate scores, mutant outcomes) on large real repos? The value
   oracle (`harness/run.sh`) gates them on small, curated fixtures; this
   benchmark checks them on real ones with the oracle's projection
   (`oracle -pair`). Dated entries below that report byte parity measured the
   old CLI.
5. **Where the time goes** in coderefinery (profiling), so optimisation targets come
   from measurements rather than guesses.

## 2. Strategy and methodology

### 2.1 Repo selection

* **Language coverage.** Two repos for each language both tools support:
  Python, TypeScript, JavaScript, Go, Java and Rust. That makes 12 repos.
* **Medium vs large.** Each language gets one *medium* repo (roughly 10–50 k
  lines analysed: flask, axios, fzf, gson, ripgrep, excalidraw) and one *large*
  repo (130–380 k lines analysed: django, TypeScript, webpack, hugo, guava,
  tokio). The pair shows how each tool scales, which matters most for dry's
  O(n²) pair loop.
* **Subtrees for giants.** Monorepos are sparse-checked-out to the
  production source tree, so runs stay tractable and focused on real code:
  TypeScript `src/`, webpack `lib/`, guava `guava/src/`, gson `gson/src/main/`,
  axios `lib/`. Root files (`package.json`, `go.mod`, …) are always present.
  The tools' own `SKIP_DIRS` / `TEST_DIRS` / test-file rules then exclude
  tests, `node_modules`, `vendor`, `testdata`, etc.
* **Pinned commits.** Every repo is pinned to a full SHA in `bench/repos.txt`
  and fetched shallow (`git fetch --depth 1 origin <sha>`). Sparse repos use
  partial clones (`--filter=blob:none`). **TypeScript is pinned to tag
  v6.0.3** (`050880ce59e3`), the last release written in TypeScript: the
  `main` branch is now the Go port, so it would no longer be a TypeScript
  workload.
* **JavaScript and dry.** dryer has no `.js/.jsx/.mjs/.cjs` support, so dry on
  webpack and axios only walks the tree (0 and 1 dry files). Those cases
  measure startup and directory walking only, and they are kept on purpose.

### 2.2 Workloads, and why

Since the Phase 2 cut (2026-11-08) the product is `measure` → `assay` →
`refine` over one SQLite store; the old commands (`crap`, `dry`, `mutate`,
`test`, `tests`, `react`) are gone, and the workloads map onto the new
surface (docs/design-cli.md §5). Every History entry before that date used
the old surface and keeps its old phase names.

| phase | coderefinery | upstream | why |
|---|---|---|---|
| `help` | `assay --help`, `measure --help` | `crapper`/`dryer`/`mutator --help` | Startup cost: interpreter, imports, binary load. 2 warm-ups + 10 runs. |
| `assay-crap` | `assay --only crap --report-only --set thresholds.crap=1 --set react.split=false`, no store | `crapper --no-coverage` | Discovery + parse + complexity + report, with no test suite involved. assay without a store scores CC only, as crapper without coverage. |
| `assay-cover` | `measure --test-command <copy a Go profile + go test -json>` then `assay --only crap` (one `/bin/sh` script) | `crapper --use-existing-coverage` | The coverage-reading path on fzf. The profile and results are made once, untimed (`go test -json -covermode=count -coverprofile`); measure ingests them without running a test. |
| `assay-dry` | `assay --only dry --report-only --set thresholds.dry=0.8` | `dryer --threshold 0.8` | The full duplicate pipeline, including the pair loop, at coderefinery's default threshold (dryer's default is 0.82). |
| `measure-mutants` | `measure --no-coverage --mutants=all --include-uncovered` | `mutator --no-coverage` on `fixtures/python` and `fixtures/go` | One end-to-end mutation run to show the tool's overhead around the test runs. |
| `measure-plan` (not default) | `measure --mutants=all --plan` | `mutator --scan` | Meant to replace `mutate --scan`, but `--plan` does not enumerate mutant sites yet, so the two do different work; kept out of the default set until it does. |
| `tests` (coderefinery only) | `measure`, `measure --per-test`, `measure --per-test --mutants=all <sample>`, `refine` (`--group`, `--only dups`) | – | The test gates on real repos (§2.8). |

`thresholds.crap=1` makes every function a CRAP finding (crapper prints every
row) and `react.split=false` keeps one row per function, as crapper; both are
what the value oracle passes too.

**Excluded on purpose:**

* Coverage generation (`measure` on the big repos) and full mutation on the
  big repos in the comparison matrix. Both run the project's own test suite
  (once per mutant for mutation), so they would time pytest / `go test` /
  cargo / Maven rather than the tool. Full mutation only runs on the small
  fixtures, where it confirms that the tool adds no overhead; the `#tests`
  workflow times the suite runs on purpose, coderefinery only.
* `--changed` / `--base` (needs a git history setup per repo).

### 2.3 Runner design (`bench/cmd/bench`, stdlib-only Go)

* **Process isolation.** Each run starts the command in its own process group
  and waits for it with `wait4` (Go's `ProcessState.SysUsage()`).
* **wall** = monotonic clock around start/wait.
* **CPU** = `ru_utime + ru_stime` from the child's rusage. This includes every
  descendant the child waited for (pytest / `go test` in measure-mutants and
  the `#tests` workflow, the two coderefinery commands of assay-cover). The
  runner's own `RUSAGE_CHILDREN` delta is recorded as `children_cpu_s` for
  cross-checking, and it matched exactly in every run of the baseline.
  Orphaned grandchildren that are never waited for would not be counted.
* **max RSS** = `ru_maxrss`, normalised to bytes. macOS reports **bytes** and
  Linux reports **KiB**. This is the peak of the **single largest process** in
  the tree, not a sum, because rusage merges children with `max`. For the
  assay workloads that is the tool's own peak. For workloads that run tests
  (measure-mutants, the `#tests` workflow; mutate-full before 2026-11-08) it
  is the largest of the tool and its test processes, which in practice is the
  test process.
* **Warm-up + N runs.** Each case gets `WARMUP=1` run that is recorded but
  excluded (it warms the OS page cache and the upstream `__pycache__`),
  followed by `RUNS=3` measured runs. The report gives the **median** and the
  min–max. Startup uses 2 warm-ups + 10 runs. coderefinery's only persistent
  cache is its store, which is removed before every run (§2.4), so "warm"
  only refers to the OS page cache. A truly cold cache (`sudo purge`) was
  not tested.
* **Speedup** = upstream median wall / coderefinery median wall. **CPU ratio** and
  **mem ratio** are upstream / coderefinery, so values > 1 favour coderefinery. The
  per-workload summary is the **geometric mean** of the per-repo speedups,
  with min and max. "Total" speedups divide sums of per-case medians.
* **Ordering.** For each case, upstream runs first and coderefinery right after,
  never both at once, so both see similar machine conditions.
* **Timeouts.** `TIMEOUT=30m` per run (the process group is killed and the
  run is reported as `> timeout`). `SLOW=120s`: a warm-up slower than this
  becomes the single measured run (marked `1*`). In the baseline nothing
  timed out and no case hit `SLOW` (the slowest warm-up, upstream dry guava,
  took 85 s).
* **Load gating.** Before each case the runner waits while the 1-minute load
  average is above `MAX_LOAD=4`, up to `LOAD_WAIT`, then runs anyway. It
  records `load1` / `load5` / `load_waited_s` for every run. (The baseline
  used a 20 s wait, and the load never fell below 4.)
* **coderefinery build.** `git archive HEAD` of the root Go module (`go.mod`,
  `go.sum`, `cmd/`, `internal/`, `tools/`, `testdata/`) is extracted under
  `.local/bench/src` and built with `CGO_ENABLED=0 go build -trimpath` (as
  the release: the SQLite driver is pure Go), so concurrent edits in the
  working tree do not leak in. `CODEREFINERY_SRC=worktree` benchmarks the
  working tree instead and records the dirty-file count. The oracle used for
  parity (`harness/cmd/oracle`) is built from the working tree; it is a
  yardstick, not a measured binary.

### 2.4 Fresh inputs between runs

* Each implementation has its own APFS clone of every repo
  (`.local/bench/work/<impl>/<repo>`), recreated by the `fetch` phase.
* **No store carries over.** `measure` reuses a stored run whose input hash
  is unchanged, and `assay`/`refine` store their findings, so a second run in
  the same directory would time a reuse. An untimed `-pre` step before
  **every** run `cd`s into the project and removes
  `.coderefinery/coderefinery.db` with its `-wal`/`-shm` (`rm -f`), and
  `.coderefinery/work` and `.coderefinery/history` (`rm -rf` of those literal
  relative paths), plus upstream's `.metrics/crap.edn` and `.metrics/dry.edn`
  (`rm -f`, then `rmdir .metrics`). Every timed coderefinery run therefore
  starts with no store at all (the OS page cache is warm); `measure --fresh`
  on an existing store is not what is measured. `mutator --scan` writes
  nothing.
* measure-mutants uses `bench run -fresh`: before each run the runner clones
  the pristine fixture into `.local/bench/runs/<batch>/run-<n>/`, so neither
  mutator's snapshots and differential selection nor a store carry over.
* After the runs of a case, the last run's values are kept for the parity
  check, untimed: upstream's `.metrics/` is copied to
  `out/<workload>/<repo>/upstream.metrics.<stamp>/`, coderefinery's store is
  exported with `coderefinery --root <run dir> export --json
  out/<workload>/<repo>/coderefinery.export.<stamp>.json`.
* The only recursive deletes are of literal paths under `.local/bench/`, and
  of the store's `work`/`history` directories after `cd` into a project.

### 2.5 Shared-machine noise

The baseline ran on a shared developer machine. Other agents were building
and testing, and OrbStack, Chrome, Spotify and `mediaanalysisd` were active.

* The 1-minute load during the kept runs was **4.1–13.5**, above the target
  of 4.
* One **burst to load ≈ 130** (an Android emulator plus media analysis) hit
  the first `mutate --scan` pass for axios, hugo, fzf, guava, gson, tokio and
  ripgrep, and the first mutate-full python pass. Those cases were **rerun**
  once the load was back to 6–8, and the report keeps only the latest batch
  per case. The reruns waited 50–150 s for the load to drop.
* Every tool except mutate-full is single-threaded, so one of the 10 cores was
  usually free. But the M4 has only 4 performance cores, and the scheduler can
  move a run onto an efficiency core. That cannot be pinned from user space,
  and it shows up in the min–max ranges (for example ubgate crap tokio
  374–764 ms).
* **Expect about ±10% noise per case**, and more on sub-100 ms cases. Ratios
  hold up better than absolute times because both sides ran back to back.

### 2.6 Parity check

The two surfaces no longer share an output format (upstream writes EDN under
`.metrics/`, coderefinery one SQLite store), so parity is **value parity**
with the value oracle's projection (docs/design-cli.md §7), not byte parity
of stdout and `.metrics/`. `bench/run.sh parity` calls
`oracle -pair -tool crap|dry|mutate -metrics <upstream .metrics copy>
-export <coderefinery export --json>` for every case; the oracle projects both
sides onto the same rows and judges them like a fixture case:

* CRAP (assay-crap, assay-cover): `(namespace, name) → (CC, coverage, CRAP)`,
  exact at upstream's 4 decimals;
* duplicates (assay-dry): `{span a | span b} → score`, exact at 12 decimals;
* mutants (measure-mutants): `(file, namespace, form, byte span, original,
  replacement) → killed | survived`, React operators left out; a
  `<timeout>` kill against a survivor is excused as a flake
  (`-timeout-flakes`), since a timeout under load is not a value.

The verdict (PASS; FAIL with the differing rows and the first diffs; ERROR
when a side cannot be read, never an empty set) is a line of `parity.jsonl`
and the report's parity column. Mismatches are minimised to a small repro
and checked against tree-sitter with `go run ./tools/treediff FILE`, as
before. The fixture gate remains `harness/run.sh oracle`. Entries before
2026-11-08 used byte parity (masked root paths and `:tested-at`, a
line-level match rate on mismatch).

### 2.7 Profiling method

`bench/run.sh profile` (case chosen with `PROFILE_CASE="<workload> <repo>"`,
default `"assay-dry typescript"`; before 2026-11-08 `"dry typescript"`) extracts the root Go module (`git archive HEAD`) to
`.local/bench/profile/src` and adds a throwaway `zz_pprof.go` wrapper to its
`cmd/coderefinery`. The repo itself is not modified.
The wrapper is driven by `CODEREFINERY_CPUPROFILE`, `CODEREFINERY_MEMPROFILE` and
`CODEREFINERY_HEAPPROFILE`:

* a CPU profile for the whole run;
* an `allocs` profile (total allocation by site);
* a heap **inuse** snapshot taken whenever live heap objects reach a new
  peak, sampled every 100 ms. This gives a picture of what is live at peak
  memory.

`go tool pprof -top` / `-top -cum` / `-sample_index=alloc_space` /
`-sample_index=inuse_space` output and the raw profiles go to
`.local/bench/profile/<workload>-<repo>/`. The baseline profiled `dry-typescript`,
`dry-django`, `mutate-django`, `crap-typescript` and `crap-ripgrep`.

### 2.8 Test elimination workflow (`#tests` repos)

`bench/run.sh tests-fetch tests-deps tests` scripts what the 2026-11-07 entry
did by hand. The repos are the commented `#tests` lines of `bench/repos.txt`
(cloned whole into `.local/bench-tests/repos/<name>`, dependencies installed
inside each clone), with two more columns: `sample`, the files or
directories to mutate (passed to `measure` as positionals), and an optional
`scope`. Per repo, in its clone, coderefinery only:

1. `measure` and `measure --per-test`, `RUNS` times each after a warm-up,
   every run from an empty store (§2.4), on the whole repo except flask
   (`src`: its `examples/` are separate pytest projects; `TESTS_PATHS`). Footprint overhead = median(per-test)
   / median(plain) − 1. (The old method paired a plain and a footprints run
   back to back; the runs of one case are now consecutive, each with its load
   recorded.)
2. `measure --per-test --mutants=all --min-timeout 300 --max-workers 3
   <sample>` (`TESTS_MUTANT_ARGS`), once, from an empty store, time-boxed by
   `TESTS_MUTANTS_TIMEOUT`. Its wall time includes the per-test run.
   Attribution, the Go coverage fix and the overlay fix are always on; a
   killed run stores no mutants, so the sample is chosen to fit the box.
3. `refine --json`, `refine --group --json`, `refine --only dups --json`
   (with `--report-only`), timed, over that store.
4. `bench tests` reads the three documents: the kill matrix (killed,
   attributed, `<timeout>`/`<build>`), survivors and uncovered (gaps),
   zero-kill and shadowed counted over the **tests in scope**, the unique-kill
   distribution, the covering set, the `--group` view, the footprint findings
   with distinct tests and functions, untested arms, levels, duplicated test
   pairs, suite and offender seconds (JUnit durations), and the step timings
   → `tests-summary.json`, `summary-tests.md`.

**Scope.** Mutation is sampled, so a test about an unsampled module kills
nothing by construction. Zero-kill and shadowed are counted over the tests
whose file stem (`test_x.py`, `x_test.go`, `XTest.java`, `x.rs` → `x`) is in
the scope column; without one, every test when the sample holds a directory,
else the sample files' stems. refine's counts over every row are kept beside
them (`whole_suite`). Worker-only failures (the canary), skipped and failing
tests are refine's "left out" rows, no longer a hand adjustment. Still
manual: choosing samples, reading tests for false positives, and the
website's `bench/results/tests-elimination.json`.

## 3. Environment (baseline run, 2026-11-03)

| | |
|---|---|
| Date | 2026-11-03, 19:27–20:54 UTC (timed phases, reruns included) |
| CPU | Apple M4, 10 cores (4 performance + 6 efficiency) |
| RAM | 32 GiB |
| OS | macOS 26.6.1 (Darwin 25.6.0, arm64) |
| Go | 1.26.1 darwin/arm64 |
| ubgate | `12becbcaf598488a9bef6eaf5f5d9dedec9899b0` (`git archive HEAD`, `-trimpath`) |
| Python | 3.12.3 (upstream venvs) |
| tree-sitter (upstream) | py-tree-sitter 0.26.0, tree-sitter-language-pack 1.23.1 |
| upstream | crapper `6fd92c4`, dryer `66ff6d2`, mutator `a5a0cb8` |
| Load at start | 11.77 / 12.60 / 12.78 |
| Raw data | `.local/bench/results/20261103/` (`results.jsonl` 448 runs, `parity.jsonl` 70 artifacts, `summary.md`, `summary.csv`, `env.txt`, `counts.jsonl`, `out/`) |

### Corpus (pinned)

"analysed files" = what the tools walk after their own pruning (`bench count`).
"dry files" excludes JavaScript (dryer has no JS support).

| repo | upstream | pinned SHA | language | size | checkout | analysed files | lines | non-blank | dry files |
|---|---|---|---|---|---|---:|---:|---:|---:|
| django | [django/django](https://github.com/django/django) | `2382f40aed50332d2325563ea9097853561d45e8` | python | large | whole repo | 943 (python 921, javascript 22) | 167,564 | 144,922 | 921 |
| flask | [pallets/flask](https://github.com/pallets/flask) | `49943b5a94413a530761350f04e896f76e8d620e` | python | medium | whole repo | 35 (python 35) | 10,139 | 8,051 | 35 |
| typescript | [microsoft/TypeScript](https://github.com/microsoft/TypeScript) | `050880ce59e30b356b686bd3144efe24f875ebc8` (v6.0.3) | typescript | large | `src/` | 604 (typescript 601, javascript 3) | 380,278 | 347,187 | 601 |
| excalidraw | [excalidraw/excalidraw](https://github.com/excalidraw/excalidraw) | `dd2f8fc32b92cbf56f4abee6a0cf3b14681b4b55` | typescript | medium | whole repo | 549 (typescript 521, javascript 28) | 154,718 | 139,926 | 521 |
| webpack | [webpack/webpack](https://github.com/webpack/webpack) | `0b35ae904f20174d3be375a44822c9e4aedb1221` | javascript | large | `lib/` | 818 (javascript 818) | 339,946 | 318,686 | 0 |
| axios | [axios/axios](https://github.com/axios/axios) | `fb88a1b133c1a2d774713070b8ca25f7bcd382ac` | javascript | medium | `lib/` | 79 (javascript 78, typescript 1) | 10,755 | 9,218 | 1 |
| hugo | [gohugoio/hugo](https://github.com/gohugoio/hugo) | `fa5a3d48b8dcf6c0bfcd7d06726a6530b2efc174` | go | large | whole repo | 542 (go 519, javascript 23) | 133,747 | 114,612 | 519 |
| fzf | [junegunn/fzf](https://github.com/junegunn/fzf) | `99bfd5aa0f66133d7dcfbf18f8044eb765f04649` | go | medium | whole repo | 60 (go 60) | 27,262 | 25,190 | 60 |
| guava | [google/guava](https://github.com/google/guava) | `2bcd693991a6386cc22f946c9b18359ccd07e80e` | java | large | `guava/src/` | 611 (java 611) | 182,525 | 164,002 | 611 |
| gson | [google/gson](https://github.com/google/gson) | `57731049da3e415be3d5d34db1ca3b80f3c73810` | java | medium | `gson/src/main/` | 87 (java 87) | 19,538 | 17,834 | 87 |
| tokio | [tokio-rs/tokio](https://github.com/tokio-rs/tokio) | `f67444986f673811950c1c3cdb0761eedc8a88ff` | rust | large | whole repo | 509 (rust 509) | 131,535 | 118,613 | 509 |
| ripgrep | [BurntSushi/ripgrep](https://github.com/BurntSushi/ripgrep) | `91f5d22ef48bde459d90a8c7dbeab416e97d0f2b` | rust | medium | whole repo | 87 (rust 87) | 49,037 | 44,625 | 87 |

## 4. Results (baseline, ubgate `12becbc`)

All numbers are copied as measured from `.local/bench/results/20261103/summary.md`.

### 4.1 Headline

Totals over the 12 repos (sum of per-case medians), plus startup and the fixture runs:

| workload | upstream wall | ubgate wall | speedup (total) | geomean speedup (range) | upstream CPU | ubgate CPU | max RSS upstream → ubgate (typical) | parity |
|---|---:|---:|---:|---:|---:|---:|---|---|
| startup (`--help`) | 46–83 ms | 3–5 ms | 10–30× | – | 36–56 ms | 2–4 ms | 17–23 MiB → 5 MiB | – |
| crap `--no-coverage` | 13.6 s | 3.9 s | 3.5× | 3.78× (2.05–8.13×) | 12.9 s | 4.7 s | 23–168 → 12–125 MiB (ubgate 1.2–2.1× less, guava 0.93×) | 11/12 identical |
| crap `--use-existing-coverage` (fzf) | 463 ms | 134 ms | 3.5× | 3.47× | 452 ms | 162 ms | 43 → 33 MiB | identical |
| dry | 313.5 s | 162.8 s | 1.9× | 2.89× (1.29–10.2×) | 296 s | 157 s | django/excalidraw/hugo/guava/tokio: ubgate 1.2–1.3× **more** (e.g. hugo 128 → 155 MiB); typescript 364 → 346; small repos less | 11/12 identical |
| mutate `--scan` | 136.2 s | 30.5 s | 4.5× | 5.03× (1.42–13.1×) | 131 s | 32 s | 29–172 → 14–161 MiB (1.07–2.3× less) | 11/12 identical |
| mutate full, `--no-coverage` (fixtures) | 17.3 s | 17.6 s | 0.98× | 0.95× (0.91–0.99×) | 29.8 s | 29.5 s | same (the peak is the test process) | 2/2 identical |

Per-workload geometric mean of wall-time speedups:

| workload | cases | geomean speedup | min | max |
|---|---:|---:|---:|---:|
| help-crap | 1 | 29.7× | 29.7× | 29.7× |
| help-dry | 1 | 10.1× | 10.1× | 10.1× |
| help-mutate | 1 | 17.3× | 17.3× | 17.3× |
| crap | 12 | 3.78× | 2.05× | 8.13× |
| crap-cover | 1 | 3.47× | 3.47× | 3.47× |
| dry | 12 | 2.89× | 1.29× | 10.2× |
| mutate-scan | 12 | 5.03× | 1.42× | 13.1× |
| mutate-full | 2 | 0.95× | 0.91× | 0.99× |

Takeaways:

* ubgate is faster in every case except full mutation, which is bounded by the
  fixtures' own pytest / `go test` runs (one per mutant). There the two tools
  tie within noise.
* The biggest wins are startup (10–30×, no interpreter or imports) and
  `mutate --scan` on TS/JS (13.1× TypeScript, 9.12× webpack). The smallest are
  dry TypeScript (1.29×) and `mutate --scan` django (1.42×). Both are
  algorithmic hotspots inherited 1:1 from upstream (see §6).
* **Memory:** ubgate is lower on crap and `mutate --scan`, thanks to a 5 MiB
  floor against Python's 17–23 MiB. On **dry it is higher for most large
  repos** (mem ratio 0.77–0.84×; TypeScript about even at 1.05×) because of the
  `map[string]struct{}` fingerprint sets.
* **CPU vs wall:** ubgate's CPU is often a little above its wall time (GC runs
  on other cores), while upstream's single Python thread stays just under. The
  CPU ratio is therefore slightly lower than the speedup, and it is the fairer
  measure of total work.
* Warm-up vs measured median: 1.06× for ubgate and 1.09× for upstream
  (median). The largest outliers are ubgate crap tokio (2.3×) and django
  (1.6×) on first touch of the work copy.

### 4.2 Startup (`--help`, 2 warm-ups + 10 runs)

| tool | upstream wall (min–max) | ubgate wall (min–max) | speedup | upstream CPU | ubgate CPU | upstream RSS | ubgate RSS | mem ratio | load1 |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---|
| crap | 83 ms (44–152 ms) | 3 ms (3–6 ms) | 29.7× | 56 ms | 2 ms | 19 MiB | 5 MiB | 3.46× | 8.9–10.2 |
| dry | 46 ms (35–72 ms) | 5 ms (3–8 ms) | 10.1× | 36 ms | 4 ms | 17 MiB | 5 MiB | 3.15× | 9.2–11.4 |
| mutate | 52 ms (49–73 ms) | 3 ms (3–5 ms) | 17.3× | 46 ms | 2 ms | 23 MiB | 5 MiB | 4.21× | 9.1–10.0 |

### 4.3 crap `--no-coverage` (1 warm-up + 3 runs)

| repo | upstream wall (min–max) | ubgate wall (min–max) | speedup | upstream CPU | ubgate CPU | CPU ratio | upstream RSS | ubgate RSS | mem ratio | load1 | parity |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|---|
| django | 1.25 s (1.25–1.30 s) | 420 ms (389–485 ms) | 2.99× | 1.23 s | 538 ms | 2.28× | 36 MiB | 21 MiB | 1.73× | 8.1–9.6 | identical (2/2) |
| flask | 150 ms (139–160 ms) | 21 ms (19–38 ms) | 7.17× | 128 ms | 23 ms | 5.58× | 24 MiB | 13 MiB | 1.89× | 9.0–10.1 | identical (2/2) |
| typescript | 3.90 s (3.75–4.26 s) | 907 ms (883–1.43 s) | 4.30× | 3.70 s | 1.12 s | 3.30× | 168 MiB | 125 MiB | 1.34× | 8.9–11.2 | 0/2 identical; stdout 99.3%, crap.edn 99.3% |
| excalidraw | 1.30 s (1.25–1.33 s) | 340 ms (337–534 ms) | 3.82× | 1.25 s | 391 ms | 3.19× | 45 MiB | 29 MiB | 1.54× | 10.0–11.2 | identical (2/2) |
| webpack | 2.64 s (2.55–3.25 s) | 603 ms (570–693 ms) | 4.37× | 2.58 s | 743 ms | 3.47× | 75 MiB | 52 MiB | 1.44× | 9.2–10.8 | identical (2/2) |
| axios | 145 ms (140–154 ms) | 26 ms (25–30 ms) | 5.61× | 139 ms | 27 ms | 5.17× | 26 MiB | 12 MiB | 2.12× | 10.9–13.5 | identical (2/2) |
| hugo | 1.29 s (1.21–1.30 s) | 405 ms (360–506 ms) | 3.19× | 1.22 s | 458 ms | 2.67× | 67 MiB | 43 MiB | 1.56× | 11.2–11.6 | identical (2/2) |
| fzf | 442 ms (423–493 ms) | 54 ms (52–58 ms) | 8.13× | 357 ms | 74 ms | 4.84× | 42 MiB | 32 MiB | 1.31× | 11.2–11.6 | identical (2/2) |
| guava | 863 ms (838–917 ms) | 418 ms (383–448 ms) | 2.07× | 849 ms | 542 ms | 1.57× | 34 MiB | 36 MiB | 0.93× | 10.3–12.1 | identical (2/2) |
| gson | 138 ms (134–169 ms) | 37 ms (36–40 ms) | 3.71× | 132 ms | 40 ms | 3.31× | 23 MiB | 13 MiB | 1.76× | 10.7–10.9 | identical (2/2) |
| tokio | 1.02 s (862–1.07 s) | 499 ms (374–764 ms) | 2.05× | 964 ms | 535 ms | 1.80× | 30 MiB | 17 MiB | 1.79× | 9.4–9.7 | identical (2/2) |
| ripgrep | 438 ms (386–487 ms) | 179 ms (174–266 ms) | 2.45× | 387 ms | 227 ms | 1.71× | 38 MiB | 30 MiB | 1.23× | 9.3–10.2 | identical (2/2) |

crap `--use-existing-coverage` on fzf: 463 ms (457–614 ms) → 134 ms (102–175 ms),
3.47×. CPU 452 ms → 162 ms (2.79×), RSS 43 → 33 MiB (1.29×), load1 9.0–9.4,
identical (2/2).

### 4.4 dry (default flags, 1 warm-up + 3 runs)

| repo | upstream wall (min–max) | ubgate wall (min–max) | speedup | upstream CPU | ubgate CPU | CPU ratio | upstream RSS | ubgate RSS | mem ratio | load1 | parity |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|---|
| django | 64.30 s (63.65–65.54 s) | 28.11 s (26.57–30.65 s) | 2.29× | 61.40 s | 26.30 s | 2.33× | 99 MiB | 127 MiB | 0.78× | 4.9–13.2 | identical (2/2) |
| flask | 306 ms (290–316 ms) | 85 ms (84–108 ms) | 3.58× | 288 ms | 91 ms | 3.15× | 25 MiB | 15 MiB | 1.61× | 6.2–6.9 | identical (2/2) |
| typescript | 78.34 s (74.73–85.53 s) | 60.92 s (60.75–61.45 s) | 1.29× | 73.83 s | 58.86 s | 1.25× | 364 MiB | 346 MiB | 1.05× | 5.8–9.3 | identical (2/2) |
| excalidraw | 19.90 s (19.44–20.31 s) | 8.43 s (8.09–9.18 s) | 2.36× | 18.20 s | 8.12 s | 2.24× | 112 MiB | 139 MiB | 0.80× | 5.7–7.3 | identical (2/2) |
| webpack | 45 ms (42–50 ms) | 7 ms (7–8 ms) | 6.09× | 38 ms | 6 ms | 6.94× | 17 MiB | 6 MiB | 2.89× | 8.4–9.3 | identical (1/1) |
| axios | 66 ms (53–84 ms) | 6 ms (5–7 ms) | 10.2× | 58 ms | 6 ms | 10.0× | 23 MiB | 8 MiB | 3.05× | 6.7–7.9 | identical (2/2) |
| hugo | 35.67 s (35.50–38.44 s) | 16.02 s (15.97–16.40 s) | 2.23× | 34.00 s | 15.77 s | 2.16× | 128 MiB | 155 MiB | 0.82× | 6.7–9.2 | identical (2/2) |
| fzf | 1.44 s (1.32–1.54 s) | 548 ms (538–759 ms) | 2.63× | 1.39 s | 578 ms | 2.41× | 70 MiB | 57 MiB | 1.24× | 6.2–6.7 | identical (2/2) |
| guava | 89.95 s (88.44–104 s) | 38.83 s (37.16–39.09 s) | 2.32× | 84.45 s | 37.19 s | 2.27× | 104 MiB | 134 MiB | 0.77× | 5.4–6.8 | 0/2 identical; stdout 100.0%, dry.edn 100.0% |
| gson | 755 ms (739–1.01 s) | 297 ms (245–299 ms) | 2.54× | 726 ms | 285 ms | 2.55× | 30 MiB | 22 MiB | 1.33× | 4.9–5.2 | identical (2/2) |
| tokio | 18.52 s (18.05–18.68 s) | 8.03 s (7.87–8.63 s) | 2.31× | 17.65 s | 7.84 s | 2.25× | 72 MiB | 86 MiB | 0.84× | 5.3–6.1 | identical (2/2) |
| ripgrep | 4.14 s (3.74–4.22 s) | 1.51 s (1.42–1.76 s) | 2.74× | 3.94 s | 1.56 s | 2.52× | 55 MiB | 52 MiB | 1.07× | 4.9–5.4 | identical (2/2) |

### 4.5 mutate `--scan` (1 warm-up + 3 runs)

| repo | upstream wall (min–max) | ubgate wall (min–max) | speedup | upstream CPU | ubgate CPU | CPU ratio | upstream RSS | ubgate RSS | mem ratio | load1 | parity |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|---|
| django | 16.62 s (16.19–16.72 s) | 11.71 s (11.20–14.93 s) | 1.42× | 15.90 s | 11.67 s | 1.36× | 34 MiB | 21 MiB | 1.64× | 4.2–6.1 | identical (1/1) |
| flask | 359 ms (318–377 ms) | 86 ms (85–104 ms) | 4.19× | 325 ms | 92 ms | 3.54× | 28 MiB | 14 MiB | 2.10× | 6.4–6.6 | identical (1/1) |
| typescript | 38.62 s (38.51–38.80 s) | 2.94 s (2.92–3.74 s) | 13.1× | 37.59 s | 3.41 s | 11.0× | 172 MiB | 161 MiB | 1.07× | 4.1–6.1 | 0/1 identical; stdout 99.6% |
| excalidraw | 12.59 s (12.47–12.74 s) | 2.23 s (2.13–2.27 s) | 5.66× | 12.16 s | 2.27 s | 5.35× | 49 MiB | 27 MiB | 1.79× | 4.5–6.5 | identical (1/1) |
| webpack | 38.24 s (37.93–38.67 s) | 4.19 s (4.09–4.29 s) | 9.12× | 36.76 s | 4.47 s | 8.23× | 78 MiB | 62 MiB | 1.27× | 5.2–10.2 | identical (1/1) |
| axios | 827 ms (806–927 ms) | 120 ms (118–147 ms) | 6.92× | 819 ms | 125 ms | 6.57× | 31 MiB | 14 MiB | 2.24× | 8.0–8.0 | identical (1/1) |
| hugo | 13.24 s (13.08–14.43 s) | 5.58 s (5.51–5.81 s) | 2.37× | 12.60 s | 5.71 s | 2.21× | 71 MiB | 52 MiB | 1.36× | 6.7–8.1 | identical (1/1) |
| fzf | 1.38 s (1.33–1.38 s) | 211 ms (201–253 ms) | 6.57× | 1.37 s | 256 ms | 5.34× | 49 MiB | 34 MiB | 1.43× | 6.3–6.6 | identical (1/1) |
| guava | 5.65 s (5.57–5.80 s) | 747 ms (731–938 ms) | 7.56× | 5.33 s | 905 ms | 5.89× | 38 MiB | 34 MiB | 1.14× | 6.3–6.8 | identical (1/1) |
| gson | 484 ms (480–499 ms) | 86 ms (82–94 ms) | 5.64× | 477 ms | 96 ms | 4.99× | 29 MiB | 14 MiB | 2.02× | 6.7–6.8 | identical (1/1) |
| tokio | 5.69 s (5.30–5.79 s) | 2.12 s (2.00–2.30 s) | 2.69× | 5.35 s | 2.13 s | 2.51× | 32 MiB | 18 MiB | 1.83× | 6.2–7.4 | identical (1/1) |
| ripgrep | 2.49 s (2.44–2.90 s) | 477 ms (476–549 ms) | 5.22× | 2.40 s | 558 ms | 4.30× | 43 MiB | 33 MiB | 1.29× | 7.2–7.8 | identical (1/1) |

### 4.6 mutate full, `--no-coverage` (fixtures, fresh clone per run)

| fixture | upstream wall (min–max) | ubgate wall (min–max) | speedup | upstream CPU | ubgate CPU | CPU ratio | upstream RSS | ubgate RSS | load1 | parity |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---|---|
| python | 1.89 s (1.87–2.17 s), exit 3 | 2.06 s (1.85–2.09 s), exit 3 | 0.91× | 11.07 s | 10.66 s | 1.04× | 36 MiB | 36 MiB | 7.5–9.4 | identical (5/5) |
| go | 15.46 s (15.44–15.97 s), exit 3 | 15.59 s (15.01–16.00 s), exit 3 | 0.99× | 18.69 s | 18.84 s | 0.99× | 90 MiB | 89 MiB | 6.5–11.7 | identical (4/4) |

Exit 3 is expected on both sides (surviving mutants). RSS here is the test
process (pytest ≈ 36 MiB, `go test` ≈ 90 MiB), not the tool.

## 5. Parity on the big repos

**36 of 39 timed cases** (excluding `--help`) gave byte-identical stdout and
`.metrics/*` on both sides. That is 65 of 70 compared artifacts, after root-path
and `:tested-at` masking. Every Python, Go, Rust and JavaScript repo matched
on every workload, and so did both fixture mutation runs (stdout plus all 7
`.metrics/mutate/*.edn` snapshots).

The three mismatches were all minimised and recorded in
[`docs/PARSER-BUGS.md` → "Found by benchmarks"](PARSER-BUGS.md#found-by-benchmarks):

| case | match | cause |
|---|---|---|
| crap typescript | 99.3% of lines (7 443 vs 7 495) | Two files fail to parse in ubgate and are dropped whole (52 functions). (1) `const d = x as a.b.C[];` is a **real parser bug**: tree-sitter parses it with no ERROR (`completionsIncomplete.ts`, 4 functions / 44 sites). (2) `interface L<in out T> {}` uses TS variance annotations: tree-sitter recovers with an ERROR node and ubgate rejects the file (deviation **A2**). That one file is `transformers/utilities.ts`, 48 functions / 166 sites. |
| mutate-scan typescript | 99.65% (210 site lines) | The same two files: 166 + 44 sites missing. |
| dry guava | 99.99% (one extra pair) | `@Nullable Object @Nullable ... args`: tree-sitter-java builds ERROR nodes, but ubgate now parses it cleanly. `checkNotNull`'s fingerprints therefore differ, and ubgate reports one extra pair, `Preconditions.java:995-1005 ~ 1062-1071` (0.84). Repro: `class C { void f(Object @A ... a) {} }`. DEVIATIONS **J1** still says ubgate rejects this input, which is now out of date. |

Two of the three are A2 inputs, where tree-sitter itself reports ERROR nodes
and ubgate does not emulate error recovery. Only the `as a.b.C[]` case is a
real ubgate parser bug.

## 6. Profiling hotspots and optimisation plan

Hotspots from the baseline profiles, in order of impact. Every planned change
must keep output **byte-identical** (re-checked with `bench parity` and
`harness/run.sh`).

### 6.1 dry: the pair loop (worst case: dry typescript, 61 s)

* `dry.FindDuplicates` → `dry.Jaccard` takes **94.6%** of CPU (93% of a 26 s
  run on django). Inside it, `runtime.mapaccess2_faststr` is 83% cumulative,
  with `aeshashbody` at 32% flat and `memequal` at 11%. `Jaccard(left, right
  map[string]struct{})` probes `right` for every element of `left`, re-hashing
  long fingerprint strings for every pair. Upstream's `len(a & b)` on
  frozensets runs in C with cached string hashes, which is why ubgate is only
  1.29× ahead here.
* Memory: peak live heap is 348 MiB on TypeScript. 80% of it is
  `strings.Builder` output (fingerprint strings from `dry.Fingerprints`,
  129 MiB), and 11% is the per-entry sets. This is why dry's RSS is 1.2–1.3×
  **above** upstream on large repos.

**Plan (being implemented now):**

1. **Fingerprint interning.** Map each language's fingerprints to dense
   `uint32` ids once, after scanning. Store each entry as a sorted `[]uint32`
   and intersect by merge. This removes the hashing (about 75% of the loop),
   keeps each distinct string only once, and should bring dry's RSS below
   upstream's.
2. **Size-bound pruning.** `J(A,B) ≤ min(|A|,|B|) / max(|A|,|B|)`, so a pair
   can be skipped when that bound is below the threshold. Sorting entries by
   set size lets the inner loop `break` early. The bound can never drop a
   qualifying pair. Iterate the smaller set.
3. **Parallel pair loop.** Split the outer loop across `GOMAXPROCS` workers
   with per-worker result slices, concatenated in `i` order before the
   existing stable sort so the output stays deterministic. dry currently uses
   1 of 10 cores.

### 6.2 `mutate --scan`: coverage bundle reloaded per file (django: 85% of a 12.8 s run)

`mutate.coveredLines` → `coverage.LoadBundle` → `coverage.globSorted` runs
**once per source file**. Each call does a `filepath.Glob` for
`root/*/*/target/coverage/go/coverage.out` (and the JaCoCo twin), reading every
directory at depth 2, `.git/objects/*` included. 816 MB of the run's 2.5 GB of
allocations come from `os.(*File).readdir`. Upstream has the same structure
(`covered_lines` calls `load_bundle` per file). The cost is highest on trees
with many depth-2 directories (django 1.42×, hugo 2.37×), while shallow trees
let the parser speedup show (TypeScript 13.1×, webpack 9.12×).

**Plan:** load the bundle (and `jacocoIndex`) **once per run** and pass it
down. This is a cache within a single run only. There is **no cross-run
cache**, so nothing is persisted or invalidated between invocations. It is
safe because nothing writes reports during a scan, and in a full run coverage
is generated before the per-file loop. Expected: django scan from about 12 s to
about 2 s.

### 6.3 crap: allocation and GC (crap typescript, 0.9 s)

Only about 37% of CPU is ubgate code. The rest is the Go runtime:
`runtime.madvise` at 28% (the scavenger returning freed tree memory), GC marking
and thread wake-ups. 65% of the 620 MB allocated are tree nodes
(`syntax.Leaf` 274 MB, `syntax.Inner` 127 MB) that die right after each file.
crap ripgrep shows the same pattern (`madvise` 30%).

**Plan:**

1. **Slab-allocate nodes**: per-file `[]syntax.Node` chunks instead of one heap
   object per node. Optionally raise `GOGC` (for example
   `debug.SetGCPercent(400)`) for these short-lived batch runs.
2. **Parallel file parsing**: files are independent, so parse across cores and
   re-sort results exactly as today.

### 6.4 Open decision: a Rust rewrite?

This question is **open**. The recommendation is:

1. Do the Go optimisations above first (dry → mutate-scan → crap).
2. Re-benchmark with the same harness and append a History entry.
3. Only then, if a hot path is still far from where it should be, prototype
   **one** hot path in Rust (the dry pair loop is the natural candidate) and
   compare it to the optimised Go on the same corpus.

The harness is language-agnostic: it times any command line through `bench
run` and compares outputs byte for byte. A Rust prototype can therefore be
measured as a third implementation without changing the method. Most of the
current gap is algorithmic (O(n²) hashing, per-file reloads, allocation
churn), not a language limit, so the expected return of a rewrite should be
judged against the optimised Go, not against this baseline.

## 7. How to reproduce

Prerequisites: the upstream tools and their venvs (`harness/fetch-upstream.sh`
if `upstream/` is missing), `fixtures/setup.sh` (for measure-mutants), Go and
git; for the `#tests` workflow also Python 3.12, Temurin 21 + Maven
(`.local/tools/maven`), Node, Rust 1.99.1 with cargo-nextest and
cargo-llvm-cov under `CARGO_HOME=.local/cargo-home`. Everything stays inside
the repo root, under `.local/` (gitignored). The runner commands below are
the post-2026-11-08 surface; History entries before that date were made with
the old phases (`crap dry mutate-scan mutate-full cover`) and the old
commands.

```bash
cd /Users/matheusale/workspaces/ub-mode

# Comparison matrix (default phases):
# fetch build env help assay-crap assay-dry measure-mutants assay-cover parity report
OUT=.local/bench/results/$(date +%Y%m%d) bench/run.sh

# A shared machine: shorter load wait (the 2026-11-03 baseline used 20 s):
OUT=.local/bench/results/$(date +%Y%m%d) LOAD_WAIT=20s bench/run.sh

# Rerun cases hit by a load burst (appends a new batch; the report keeps the latest batch per case):
OUT=.local/bench/results/<YYYYMMDD> REPOS="axios hugo fzf" bench/run.sh assay-dry parity report

# One workload, or a subset:
bench/run.sh build assay-crap parity report                          # into .local/bench/results/latest
REPOS="flask fzf" RUNS=5 bench/run.sh assay-crap assay-dry parity report

# Benchmark uncommitted coderefinery changes (records the dirty-file count):
CODEREFINERY_SRC=worktree OUT=.local/bench/results/$(date +%Y%m%d)-wip bench/run.sh build assay-dry parity report

# Value parity of one case by hand (what the parity phase runs):
.local/bench/bin/oracle -pair -tool crap -case assay-crap/flask \
  -metrics .local/bench/results/latest/out/assay-crap/flask/upstream.metrics.<stamp> \
  -export .local/bench/results/latest/out/assay-crap/flask/coderefinery.export.<stamp>.json

# Test elimination on the #tests repos (clone + dependencies once, then the workflow):
bench/run.sh build tests-fetch tests-deps
(cd .local/bench-tests/repos/ripgrep && cargo fetch)                 # no tests-deps recipe for ripgrep
OUT=.local/bench/results/$(date +%Y%m%d)-tests bench/run.sh tests
# the full run behind bench/results/tests-elimination.json (bench/README.md, "Scripts"):
export TESTS_RUN=$PWD/.local/bench-tests/runs-$(date +%F)
bench/scripts/tests-elimination/lane.sh flask commons-cli ts-pattern bytes fzf
NEXTEST_TEST_THREADS=1 bench/scripts/tests-elimination/lane.sh ripgrep
NEXTEST_TEST_THREADS=1 bench/scripts/tests-elimination/engine.sh ripgrep          # mirrors vs schemata
TESTS_SAMPLE=src/util/chars.go,src/tokenizer.go,src/merger.go,src/history.go bench/scripts/tests-elimination/engine.sh fzf
source bench/scripts/tests-elimination/env.sh
python3 -I bench/scripts/tests-elimination/engine_compare.py fzf ripgrep
python3 -I bench/scripts/tests-elimination/check_examples.py
python3 -I bench/scripts/tests-elimination/assemble.py "$(date -u +%FT%TZ)" "<run label>"
# one repo, a small sample (scope: the test files counted for zero-kill / shadowed):
TESTS_REPOS=flask TESTS_SAMPLE=src/flask/json/tag.py TESTS_SCOPE=json_tag RUNS=1 bench/run.sh tests

# Profile one coderefinery case (CPU, allocs, peak inuse heap):
PROFILE_CASE="assay-dry typescript" bench/run.sh profile
go tool pprof -top .local/bench/profile/coderefinery-pprof .local/bench/profile/assay-dry-typescript/cpu.pprof

# Check a parity mismatch against tree-sitter:
go run ./tools/treediff FILE
```

Knobs: `RUNS=3`, `WARMUP=1`, `TIMEOUT=30m`, `SLOW=120s`, `MAX_LOAD=4`,
`LOAD_WAIT=3m` (default), `REPOS`, `IMPLS="upstream coderefinery"`, `OUT`,
`CODEREFINERY_SRC=worktree`, `PROFILE_CASE`; for `tests`: `TESTS_REPOS`,
`TESTS_SAMPLE`, `TESTS_SCOPE`, `TESTS_PATHS`, `TESTS_MUTANT_ARGS` (default `--min-timeout
300 --max-workers 3`), `TESTS_MUTANTS_TIMEOUT=60m`, `TESTS_MUTANTS=1`.

To compare against a previous entry, keep the corpus pins and workloads
unchanged, run on the same machine class, and report both the absolute
numbers and the coderefinery-vs-previous-coderefinery ratios. Entries before
2026-11-08 timed the old commands (`crap --no-coverage`, `dry` at 0.82,
`mutate --scan`, `mutate --no-coverage`): compare those workloads with care
(assay-dry runs at 0.8 on both sides; assay and measure also open and write
the store). Because the machine is shared, record the load range in the entry.

## 8. History

Newest entries go at the bottom. Each entry uses this template:

```markdown
### YYYY-MM-DD: <title> (coderefinery `<short sha>`)

* **Change under test:** what changed in coderefinery (or the harness) since the previous entry.
* **Run:** `.local/bench/results/<dir>/`, phases/repos run, RUNS/WARMUP, load range, reruns.
* **Results:** per-workload coderefinery wall/CPU/RSS vs upstream and vs the previous entry (tables or deltas).
* **Parity:** N/M cases identical; any new or fixed mismatches (link PARSER-BUGS.md).
* **Notes / next:** surprises, new hotspots, follow-ups.
```

### 2026-11-03: Baseline (ubgate `12becbc`)

* **Change under test:** none. This is the first full comparison of the
  stdlib-only Go port against upstream crapper `6fd92c4`, dryer `66ff6d2`,
  mutator `a5a0cb8`.
* **Run:** `.local/bench/results/20261103/`, all phases, 12 repos, 1 warm-up
  + 3 runs (startup 2 + 10), 19:27–20:54 UTC. Load1 4.1–13.5 on kept runs.
  The mutate-scan cases for axios, hugo, fzf, guava, gson, tokio and ripgrep,
  plus mutate-full python, were rerun after a load ≈ 130 burst.
* **Results:** geomean wall speedups: crap 3.78× (2.05–8.13×), dry 2.89×
  (1.29–10.2×), mutate-scan 5.03× (1.42–13.1×), startup 10.1–29.7×,
  mutate-full 0.95× (tie: bounded by the fixtures' tests). Totals over 12
  repos: crap 13.6 s → 3.9 s, dry 313.5 s → 162.8 s, mutate-scan 136.2 s →
  30.5 s. Memory is lower on crap/scan, but dry is 1.2–1.3× **higher** on
  most large repos (0.77–0.84×). Full tables are in §4.
* **Parity:** 36/39 cases (65/70 artifacts) byte-identical. Mismatches: crap
  and mutate-scan on TypeScript (`as a.b.C[]` parser bug, `<in out T>` A2), and
  dry guava (J1 now parses, one extra pair). See §5 and PARSER-BUGS.md.
* **Notes / next:** dry pair loop (94.6% of dry TS CPU), per-file coverage
  bundle reload in `mutate --scan` (85% of django scan), and GC/allocation in
  crap. Optimisation plan in §6, starting with dry. The Rust question stays
  open until the Go optimisations have been re-benchmarked.

### 2026-11-03: dry optimisation (ubgate `26c7d9c` + working tree)

* **Change under test:** `internal/dry` pair loop and fingerprints (§6.1).
  Fingerprints are interned per language into dense `uint32` ids while
  scanning: atoms by kind+text, lists by their element ids. Printed strings
  are never built, and that keying matches printed-string equality exactly
  (a keyword containing a space or `]` would break it; that case is detected
  and the language is rescanned by printed string). Each entry keeps a sorted
  `[]uint32`, and Jaccard is a linear merge with early exit. Pairs are
  pruned with the size bound `|A|/|B|`, computed with the score's own float
  expression, so a pair exactly at the threshold is still reported. Each
  language group is walked by ascending set size, so a row stops at the
  first pair the bound rules out. Rows run on GOMAXPROCS workers. Hits are
  put back in upstream enumeration order before the existing stable sort.
* **Run:** `.local/opt-dry/results/` (driver `.local/opt-dry/bench.sh`,
  `bench run` directly). Dry only, 12 repos, 1 warm-up + 3 runs. ubgate
  before (`.local/opt-dry/ubgate-before`, built from the tree before the
  change) and after, each at default GOMAXPROCS (`p10`, 10 = NumCPU) and at
  `GOMAXPROCS=1` (`p1`). Before-`p1` used `-slow 20s`, so django, typescript
  and guava have one run. Upstream ran on django and fzf to calibrate drift:
  61.78 s / 1.32 s vs 64.30 s / 1.44 s in the baseline (machine about 4–8%
  faster). 21:55–22:48 UTC, load1 3.6–8.7 (one before-guava run at 38; its
  runs span 36.98–37.82 s).
* **Results** (median wall / CPU / max RSS):

  | repo | before p10 | after p10 | after p1 | wall speedup p10 / p1 | RSS before → after (p10) |
  |---|---:|---:|---:|---:|---:|
  | django | 25.48 s / 24.59 s | 513 ms / 895 ms | 807 ms / 779 ms | 49.6× / 28.0× | 124 → 31 MiB |
  | typescript | 49.63 s / 49.69 s | 1.01 s / 1.53 s | 1.36 s / 1.35 s | 49.0× / 36.7× | 375 → 135 MiB |
  | guava | 37.49 s / 36.56 s | 441 ms / 864 ms | 732 ms / 700 ms | 85.0× / 46.1× | 135 → 41 MiB |
  | hugo | 13.78 s / 13.83 s | 327 ms / 567 ms | 439 ms / 434 ms | 42.1× / 37.6× | 157 → 27 MiB |
  | tokio | 7.41 s / 7.39 s | 396 ms / 571 ms | 509 ms / 500 ms | 18.7× / 14.3× | 84 → 22 MiB |
  | excalidraw | 6.63 s / 6.69 s | 358 ms / 505 ms | 437 ms / 426 ms | 18.5× / 15.6× | 132 → 38 MiB |
  | ripgrep | 1.61 s / 1.62 s | 203 ms / 295 ms | 270 ms / 257 ms | 7.91× / 5.60× | 53 → 30 MiB |
  | fzf | 553 ms / 587 ms | 80 ms / 121 ms | 102 ms / 100 ms | 6.90× / 5.88× | 59 → 36 MiB |
  | gson | 349 ms / 346 ms | 59 ms / 71 ms | 48 ms / 47 ms | 5.89× / 5.19× | 21 → 14 MiB |
  | flask | 126 ms / 121 ms | 49 ms / 49 ms | 28 ms / 27 ms | 2.57× / 3.14× | 16 → 13 MiB |
  | webpack, axios | 4–7 ms | 4–7 ms | 4 ms | 1.0× (no dry files) | 6–7 MiB both |

  Sum of medians over the 12 repos: 143.1 s → 3.45 s at p10, and 139.1 s →
  4.74 s at p1. The algorithm alone (p1 vs p1) accounts for 28–46× on the
  large repos. Parallel rows add 1.3–1.7× wall on top, at the cost of some
  extra CPU (scheduling and GC threads). Max RSS is now 2.8–5.8× lower than
  before on the large repos, and below upstream (django 31 vs 100 MiB). Dry
  is 120× faster than upstream on django and 16.5× on fzf.
* **Parity:** byte-identical to the before binary on every repo for stdout,
  `.metrics/dry.edn`, stderr and exit code, with default flags. Also
  identical with `--threshold 0.5 --edn` on all 12 repos (up to 1.43 M lines
  on guava), and with `--threshold nan --min-lines 1 --min-nodes 1` (every
  pair) on fzf, gson and flask. `harness/run.sh check`: 36/36, raw-equal
  55/55.
* **Notes / next:** the pair loop is no longer the hotspot. What is left is
  sequential parsing plus GC (TypeScript peak RSS is the largest file's
  tree). Parsing files in parallel is the next lever for both crap and dry.

### 2026-11-07: Test elimination (coderefinery `57c55a1`)

* **Change under test:** none. First measurement of the test gates on real
  repos: `coderefinery test --footprints`, `mutate --attribute`,
  `coderefinery tests`, `dry --tests`. Machine-readable results:
  [`bench/results/tests-elimination.json`](../bench/results/tests-elimination.json)
  (field definitions inside it); raw data in `.local/bench-tests/runs/<repo>/`.
* **Run:** 14:55–17:10 UTC on the shared M4 (10 cores, 32 GiB, macOS 26.6.1).
  Other jobs pushed the 1-minute load from 7 to 205 during the run; every
  timing below records its load, and mutation wall times are inflated by it.

#### Method

* **Binary:** `bin/coderefinery` built from `main` `57c55a1` (`make build`;
  `+dirty` only from untracked design exports), copied to
  `.local/bench-tests/bin/` so later builds could not change it mid-run.
* **Toolchains:** Python 3.12.3 + pytest 9.2.0, coverage 7.17.2, pytest-cov
  7.1.0 (venv in the clone); Go 1.26.1; Temurin 21.0.13 + Maven 3.9.9
  (`-Dmaven.repo.local=.local/m2`); Node 24.13.0 + Jest 30.1.3, ts-jest
  29.4.1, jest-junit 17.0.0 (`--no-save`); Rust 1.99.1 + cargo-nextest
  0.9.151 + cargo-llvm-cov 0.9.1 (`CARGO_HOME=.local/cargo-home`). Every
  install and clone is under `.local/bench-tests/`.
* **Repos** (pinned in `bench/repos.txt`, `#tests` section): flask
  (Python), Apache Commons CLI (Java, Maven + JUnit 5), fzf (Go), tokio-rs
  `bytes` (Rust), ts-pattern (TypeScript, Jest). Rejected, with reasons: gson
  (JUnit 4 on the classic Surefire provider: no per-test footprints);
  ripgrep crates (nextest writes the JUnit file to the workspace's
  `target/`, coderefinery looks in the member crate's, so `test` records 0
  results for any workspace member); radash (Jest 28 fake timers fail 47
  tests on Node 24); luxon (40 tests fail in this environment, and
  `src/package.json` would split the project); es-toolkit (178 s suite, 45
  failing files: too slow for one full run per mutant); superjson (Vitest
  0.34 rejects the `--coverage` + `--coverage.*` arguments `test` passes);
  Fuse.js (tests import the built `dist/`, so source mutants never reach
  them).
* **Per repo, in the clone** (`source .local/bench-tests/env.sh`; `$CR` is
  the snapshot binary):
  1. `$CR test --root . <filter>` and `$CR test --footprints --root . <filter>`
     back to back, twice where the load allowed (one pair for ts-pattern),
     wall time with the load average. Overhead = median over the pairs of
     footprints / plain − 1; a first footprints run that builds the
     instrumented Rust binaries is reported apart (cold).
  2. `$CR dry --tests --threshold 0.8 --root .` over the whole repo; a pair
     counts as a test pair when both sides are test files.
  3. `$CR mutate --attribute --mutate-all --min-timeout 300 --max-workers <3|4> --root . <files>`
     (fzf: plus `--fix-go-coverage`, final run `--min-timeout 30 --max-workers 6`),
     time-boxed: a run past the box was stopped after the file it was on,
     and only finished files count. `--use-existing-coverage` was not used:
     mutate reads crap's coverage locations (`target/coverage/...`), not
     `.metrics/tests/`, so after `test` alone every site is UNCOVERED.
  4. `$CR tests --root .` (and `--group`). Numbers are read from
     `.metrics/tests.edn` and `.metrics/mutate/**` by
     `.local/bench-tests/scripts/summarize.py`, which recomputes the covering
     set with the tool's greedy rule; on unadjusted data it reproduces the
     tool's covering set, `Shadowed` and `--group` counts exactly.
* **Scope.** Mutation was sampled, so zero-kill and shadowed are counted over
  the **tests in scope**: every test when the whole source tree was mutated
  (flask), otherwise the tests in the test files of the sampled modules
  (`FooTest.java`, `test_foo.py`, `foo_test.go`, `tests/test_foo.rs`; fzf
  also `runeprefilter_test.go` and `fastpath_equiv_test.go`, which test
  `algo.go`). Shadowing itself is computed over the whole suite. Skipped
  cases are left out. Footprint findings (re-tested, only guard, same path)
  need kills, so they only concern sampled functions; same assertion and dry
  cover the whole suite.
* **Definitions.** Zero-kill: `(no kills)`. Shadowed: kills mutants, all of
  them killed by the covering set. Offenders = zero-kill + shadowed (what
  `tests` exits 3 for), as % of tests in scope. `suite_seconds` = sum of the
  JUnit durations of every case; `offender_seconds` = the same over the
  zero-kill and shadowed cases in scope. Rows are cases (parametrized cases
  and Go fuzz seeds count one each), as `tests` prints by default; the
  `--group` view is given beside it.

#### Results

| repo (sha) | lang / runner | tests | sampled modules | mutants run (killed / survived) | mutate wall | in scope | zero-kill | shadowed | offenders | `--group` offenders | dry test pairs | footprints overhead |
|---|---|---:|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| flask `49943b5` | Python, pytest + pytest-cov | 494 | all of `src/flask` (303 of 350 sites covered) | 303 (230 / 73)¹ | 43.9 min | 493 | 1 (0.2%) | 418 (84.8%) | 85.0% | 80.4% (299/372) | 44 | +26.5% (+20.2 … +32.8) |
| commons-cli `e3db284` | Java, Surefire + JUnit 5 | 941 (+61 skipped) | `CommandLine.java`, `DefaultParser.java` | 193 (174 / 19) | 67.3 min² | 227 | 2 (0.9%) | 204 (89.9%) | 90.7% | 77.1% (74/96) | 1934 (104 real)³ | +45.7% (+35.4 … +56.1) |
| fzf `99bfd5a` | Go, go test | 284 (+2 skipped) | `src/algo/algo.go`, `pattern.go`, `tokenizer.go`, `merger.go`, `history.go`, `cache.go` | 1092 (824 / 268) | 10.6 min⁴ | 153 | 27 (17.6%) | 90 (58.8%) | 76.5% | 25.0% (12/48) | 1 | +45.3% (+29.1 … +61.6) |
| bytes `6220790` | Rust, nextest + llvm-cov | 1057 | `src/buf/buf_impl.rs`, `src/bytes.rs` | 107 (89 / 18) | 85.4 min² | 1007 | 733 (72.8%)⁵ | 250 (24.8%) | 97.6% | 97.6% | 45 | +84.2% (warm; cold first run 125.9 s vs 35.7 s) |
| ts-pattern `f11be73` | TypeScript, Jest 30 + ts-jest | 456 | none (see below) | – | – | – | – | – | – | – | 0 | – |

Killed counts include mutants credited to `<timeout>` / `<build>` (flask 3/4,
commons-cli 0/4, fzf 5/10, bytes 2/0). Unique-kill distribution of the tests in
scope (0 / 1 / 2–5 / 6+): flask 446/34/12/1, commons-cli 218/6/3/0, fzf
118/8/10/17, bytes 996/7/4/0. "Same function, different levels": flask 6
functions (3 keep-lower, 3 push-a-unit-test-down); none elsewhere (all levels
are inferred `unit~`, or `integration` for Rust `tests/*.rs`).

| repo | footprint granularity | re-tested rows (tests / functions) | only-guard rows (tests / functions; "no test targets it") | same-path pairs (tests) | same-assertion groups (distinct shapes / tests) | offender seconds / suite seconds |
|---|---|---:|---:|---:|---:|---:|
| flask | branch | 803 (436 / 6) | 4307 (454 / 71; 4199) | 44 (49) | 21 (11 / 37) | 2.43 / 2.89 |
| commons-cli | probe | 328 (280 / 4) | 2510 (426 / 25; 2436) | 117 (118) | 185 (102 / 176) | 0.22 / 1.25 |
| fzf | block | 1 (1 / 1) | 226 (114 / 35; 179) | 0 | 3 (3 / 6) | 0.08 / 7.18 |
| bytes | region | n/a⁶ (0) | n/a⁶ (514 / 278 / 41; all 514) | n/a⁶ (0) | n/a⁶ (0) | 84.20 / 87.21 |

1. flask: `tests/test_cli.py::test_run_cert_path` fails in **every** mutate
   worker with no mutation (click resolves `--cert`/`--key` through the
   worker's symlinked `tests/` directory, so the path differs from
   `__file__`; reproduced in a replica overlay: 1 failed, 493 passed). The
   tool therefore reported all 303 mutants killed (exit 0). The table drops
   that test's kills: the 73 mutants it alone "killed" count as survived, and
   the covering set is recomputed. Raw tool output: 1 zero-kill, 425 shadowed
   of 494.
2. Wall time includes a file the time box interrupted (commons-cli:
   `Option.java`; bytes: `buf_mut.rs`), and for bytes two coverage runs
   (the whole-`src` run was stopped after `buf_impl.rs`, then `bytes.rs` ran
   alone).
3. 1830 of the 1934 commons-cli test pairs are empty `@Override @Test
   @Disabled("…") void testX() {}` overrides in Basic/Gnu/PosixParserTest
   paired with each other; 104 pairs are real bodies.
4. A first fzf run (`--min-timeout 300`, 3 workers) was stopped after 67.5
   min at load 60–200 without finishing `algo.go` (one mutant run was seen
   holding a worker for 4.5 min); the reported run took 10.6 min at load 4–26.
5. `tests/test_buf.rs` holds 876 macro-generated cases (the same checks for
   ~20 `Buf` types) against 29 run mutants in `buf_impl.rs`: 671 of the 733
   zero-kill cases are there. That is the sparse sample, not useless tests.
6. Footprint targets resolved for 2 of 1057 bytes tests: `use bytes::Bytes`
   goes through `pub use crate::bytes::Bytes` (a private module re-exported
   in `lib.rs`), which the Rust target reader does not follow. Re-tested,
   same path and same assertion cannot fire, and every only-guard row says
   "no test targets it"; the JSON has `null` for the four fields.

**Cross-repo (4 repos with kill data):** 1880 tests in scope, 763 zero-kill
(40.6%), 962 shadowed (51.2%), offenders 91.8% pooled; per repo the shadowed
share is 84.8 / 89.9 / 58.8 / 24.8% (median 71.8%) and offenders 85.0 / 90.7
/ 76.5 / 97.6% (median 87.9%). The pooled figure is dominated by bytes'
sparse sample (note 5); with `--group` the offenders are 80.4 / 77.1 / 25.0 /
97.6%. 1695 mutants ran in 207 min of mutation wall time. Footprint overhead
on `test`: +26% (pytest-cov), +45–46% (Go `-exec` per test, JaCoCo session per
test), +84% (Rust, a profile and an export per test). Dry: 2024 test pairs,
194 without the empty-override stubs. Summed JUnit time: 1.7 min of suite,
1.45 min of it in offenders (bytes 84 s of 87 s).

#### Real examples (read in the test code)

* **flask:** `test_teardown_request_handler_debug_mode` is a byte-for-byte
  copy of `test_teardown_request_handler` (dry 1.00): the "debug mode" test
  never turns debug mode on; both are shadowed. `TestRoutes::test_all_methods
  is the only guard of flask.cli/get_version … · its own tests:
  test_get_version`: `test_get_version` only calls `get_version(ctx, None,
  "test")`, so the early return `if not value or …` (`or -> and`) is caught
  only by the CLI route tests. `test_jsonify_arrays` / `test_jsonify_dicts`
  are structural twins, both shadowed by `test_json_key_sorting` +
  `test_jsonify_no_prettyprint[False]`.
* **commons-cli:** `CommandLineTest::testBuilderGet` is `testBuilderBuild`
  with `.get()` instead of `.build()`: shadowed by it, and `same path,
  footprint 0.98, same 2 kills`. `DefaultParserTest::testBuilder` sets three
  builder options and asserts only the parser's class: 0 kills.
  `AbstractParserTestCase::testAmbiguousPartialLongOption1/2` differ only in
  `"--ver"` vs `"-ver"` (dry 1.00): one parametrized test.
* **fzf:** `TestTransform is the only guard of src/ParseRange for 5 mutants
  … · its own tests: TestParseRange`: `TestParseRange` writes `r, _ :=
  ParseRange(&i)` and never checks the `ok` result, so `true -> false` on it
  survives the function's own test. `TestFuzzyMatchBackward` is shadowed by
  `TestFuzzyMatch`, which already loops V1/V2 × forward/backward.
  `TestCacheKey` and `TestCacheable` share the assertion
  `if pat.CacheKey() != expected`.
* **bytes:** `slice_oob_1`, `slice_oob_2`, `slice_start_greater_than_end`
  are one `#[should_panic]` body with three ranges (dry 1.00): a table test.
  `test_buf.rs::<type>::get_u8` cases shadow each other across the
  macro-generated `Buf` types.

#### False positives found by reading the tests

* **Setup-path kills (flask):** 797 of 803 re-tested rows are
  `get_debug_flag` and `Flask.__init__`, which every app fixture runs; the
  4199 "no test targets it" only-guard rows are mostly constructors and
  `add_url_rule`. Flask tests reach code through fixtures and the test
  client, so these rows are expected, not actionable.
* **Same path through a constructor (flask):**
  `test_app_freed_on_zero_refcount ~ test_open_resource[r]` share only
  `Flask.__init__`; the 7 equal kills are constructor mutants.
* **Private helpers (commons-cli):** only-guard rows on `handleLongOption`,
  `handleToken` … are reachable only through `parse()`; a direct unit test
  is not possible.
* **Empty `@Disabled` overrides (commons-cli dry):** 1830 pairs.
* **Fuzz seeds (fzf):** 85 of the 90 shadowed and 22 of the 27 zero-kill
  cases are `FuzzX/seed#N` corpus entries; `--group` gives 7 shadowed and 5
  zero-kill of 48.
* **Out-of-sample zero-kill:** fzf `TestNormalizedKeysAreFlagged` checks
  `normalize.go` against `util`, neither sampled; bytes `slice_oob_1` checks
  an `assert!` in `crate::range` (`lib.rs`, not sampled; `assert!` arguments
  are never mutated); flask `test_url_generation_without_context_fails` has
  no mutation site on its path.
* **Deliberate duplicates (bytes):** `test_bytes_into_vec_promotable_even`
  is shadowed by (and dry-paired with) the same body in
  `test_bytes_vec_alloc.rs`, which installs another `#[global_allocator]`.
* Of the 22 examples checked (JSON `examples`), 8 are false positives, 9
  real, 5 plausible (the kill matrix is right; whether to delete is a
  judgement call). Shadowed means "no sampled mutant needs it", not "the
  test checks nothing": a test can assert behaviour no mutation operator
  models.

#### TypeScript: ts-pattern could not be measured beyond `test` and `dry`

* `test`: 456 cases (Jest ran 467; 11 names are duplicated), 16.9 s.
  `test --footprints` ran (26.4 s) but wrote nothing: `no footprints:
  src/patterns.ts: two test files saw different instrumentation`. One case
  the per-test hook could not attribute is re-run alone, and that rerun's
  `coverage-final.json` (positions mapped back to the `.ts`) is compared
  with the hook's ts-jest statics (positions in the transpiled JS).
* `mutate --attribute` exits 2 (baseline failed): Jest also collects the
  test copies under `target/mutation-workers/*/tests` (the config sets no
  `roots`), 552 of 1499 collected tests fail with `pattern[symbols.matcher]
  is not a function`, and no mutant runs.
* `dry --tests`: 6 pairs, none between tests.

#### Notes / next

* Bugs found (not fixed here; this run changed no code): flask's unfiltered
  `test` passes `--cov=docs,src` (comma-joined; pytest-cov needs one flag
  per source), so coverage is empty unless a path filter is given; a stray
  `.js` file without `package.json` (commons-cli `src/site`) fails `test`
  for the whole repo; a project's own JaCoCo `prepare-agent` doubles the
  agent; Rust workspace members miss nextest's JUnit file; mutate's worker
  overlay breaks path-resolving tests (flask) and is collected by Jest
  (ts-pattern); the JS footprint fallback compares mapped with unmapped
  statics; the Rust target reader does not follow `pub use` re-exports;
  `testing.md`'s `mutate --use-existing-coverage` after `test` finds no
  coverage.
* Rerun on an idle machine: mutation times here are 2–6× what fzf took at
  low load.

### 2026-11-09: Test elimination with measure/assay/refine (coderefinery `5e72790`)

* **Change under test:** the command surface of docs/design-cli.md (the
  2026-11-07 run used `test --footprints`, `mutate --attribute`, `tests`,
  `dry --tests`): `measure --per-test --mutants`, `assay`, `refine`, impact
  mode (`measure --base`), the eight fixes of design-cli §6 and refine's noise
  rules (setup bitsets, fuzz-seed folding, stub-free dups, the canary).
  Machine-readable results: [`bench/results/tests-elimination.json`](../bench/results/tests-elimination.json)
  (same schema, plus `impact`, `compared_to`, `examples[].short` and
  `status_vs_2026_11_07`); the 2026-11-07 file is kept as
  [`tests-elimination-2026-11-07.json`](../bench/results/tests-elimination-2026-11-07.json).
  Raw data: `.local/bench-tests/runs-2026-11-08/<repo>/` (`results.jsonl`,
  `tests/<repo>/{refine,refine-group,refine-dups,assay,export}.json`,
  `impact/`, `out/`), scripts in `.local/bench-tests/scripts-2026-11-08/`.
* **Run:** 2026-11-09 01:23–03:26 UTC (the outputs are named `2026-11-08`,
  the local date), on the shared M4 (10 cores, 32 GiB, macOS 26.6.1). Two
  lanes ran in parallel (flask → fzf → ts-pattern; commons-cli → bytes →
  ripgrep). The 1-minute load went from 1.7 to 117: other agents' jobs, and
  20 test processes that bytes' mutation run left behind (bug 1 below; each
  ~32% CPU, 01:47–03:13 UTC, killed by hand), so the fzf, ts-pattern and
  ripgrep mutation walls and every impact wall after 01:47 are inflated.
  Every timing records its load; the footprint-overhead pairs were run last,
  at load 8–25.

#### Method

* **Binary:** `bench/run.sh build` (a `git archive` of `main` `5e72790`,
  `.local/bench/bin/coderefinery`, `v0.1.1-0.20261109005850-5e72790db392+dirty`:
  the stamp sees the checkout's uncommitted `site/` and `designs/` files, not
  the Go module). No code changed.
* **Toolchains:** the 2026-11-07 ones (Python 3.12.3 + pytest 9.2.0,
  coverage 7.17.2, pytest-cov 7.1.0; Go 1.26.1; Temurin 21.0.13 + Maven
  3.9.9; Node 24.13.0 + Jest 30.1.3, ts-jest, jest-junit 17.0.0; Rust 1.99.1
  + cargo-nextest 0.9.151 + cargo-llvm-cov 0.9.1), the same clones and
  dependency installs. Old tool outputs in the clones (`.metrics/`,
  `target/mutation-workers`, `target/coverage`) were moved to
  `runs/<repo>/clone-1107/` first.
* **Repos and samples:** the five pinned repos and the **same mutation
  samples and scopes** as 2026-11-07 (`bench/repos.txt`, `#tests`), plus
  ripgrep `91f5d22` (sample `crates/globset/src/glob.rs`, scope `glob`), now
  that workspaces are measured (design-cli §6, bug 4).
* **Per repo** (`scripts-2026-11-08/lane.sh`): `bench/run.sh tests` with
  `RUNS=3 WARMUP=1 MAX_LOAD=10 LOAD_WAIT=60s TESTS_MUTANTS_TIMEOUT=90m`
  (`measure` ×4, `measure --per-test` ×4, each from an empty store;
  `measure --per-test --mutants=all --min-timeout 300 --max-workers 3
  <sample>` once from an empty store; `refine`, `refine --group`,
  `refine --only dups` with `--json --report-only`; `bench tests`), then
  `--json assay --report-only`, `export --json`, and the impact demo. No time
  box was hit (the longest mutation run took 55.8 min).
* **Impact demo:** `impact_change.py` renames one local variable inside one
  sampled function (a fixed line range of the pinned SHA; the number of
  replacements is checked), commits it in the clone, runs `measure --per-test
  --mutants --base HEAD~1 --plan --verbose <sample>` (the selection and why),
  then the same without `--plan` (timed), `refine`, and resets the clone to
  the pinned SHA. Its base is the full run's snapshot in the store.
* **Footprint overhead:** `pairs.py` after all mutation runs: per repo one
  warm-up pair and 3 back-to-back pairs (`measure`, then `measure
  --per-test`, each from an empty store), wall and rusage CPU of the process
  tree; overhead = median over the pairs of per-test / plain − 1 (the
  2026-11-07 method). The runner's own figure (median of 3 consecutive runs
  each, under the run's load) is in the JSON as `footprint_overhead_pct_runner`.
* **Definitions** are the 2026-11-07 ones, with refine as the source: rows
  are refine's kill-matrix rows (passed tests; skipped, failing and
  worker-unstable tests are "left out"); Go fuzz seeds are folded onto their
  fuzz target by refine; dup test pairs are `refine --only dups` (empty and
  disabled bodies dropped). The JSON is assembled by `assemble.py` from
  `tests-summary.json`, `results.jsonl`, the impact outputs and `pairs.jsonl`;
  each hand-checked example is looked up by its finding's short id, so its
  `detail` is the tool's own data.

#### Results

| repo (sha) | tests (rows) | in scope | mutants run (killed / survived; uncovered) | mutation wall (load) | zero-kill | shadowed | offenders | `--group` offenders | re-tested / only-guard / same path / same assertion | dup test pairs | footprint overhead (wall; CPU) |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---|---:|---:|
| flask `49943b5` | 494 | 494 | 303 (231 / 72; 47) | 7.4 min (1.7–17.8) | 1 (0.2%) | 418 (84.6%) | 84.8% | 80.1% (298/372) | 109 / 3422 / 43 / 21 | 44 | +31.7% (+28.2 … +31.9); +31.5% |
| commons-cli `e3db284` | 941 (+61 left out) | 227 | 193 (174 / 19; 1) | 9.9 min (1.7–9.8) | 2 (0.9%) | 204 (89.9%) | 90.7% | 77.1% (74/96) | 328 / 2510 / 117 / 185 | 104 | +20.3% (+19.4 … +55.3); +14.1% |
| fzf `99bfd5a` | 175 (+2 left out) | 48 | 1096 (835 / 261; 245) | 55.8 min (8.1–61.9) | 5 (10.4%) | 9 (18.8%) | 29.2% | 29.2% (14/48) | 4 / 241 / 0 / 3 | 1 | +38.1% (+37.2 … +44.3); +56.7% |
| bytes `6220790` | 1057 | 1007 | 107 (89 / 18; 16) | 13.6 min (9.2–47.3) | 733 (72.8%) | 250 (24.8%) | 97.6% | 97.6% | 10 / 390 / 3 / 32 | 45 | +60.4% (+58.1 … +61.6); +157.5% |
| ts-pattern `f11be73` | 467 | 467 | 202 (165 / 37; 15) | 16.4 min (53.9–90.0) | 177 (37.9%) | 257 (55.0%) | 92.9% | 92.8% (423/456) | 11 / 1172 / 22 / 21 | 0 | +18.8% (+14.9 … +23.8); +5.2% |
| ripgrep `91f5d22` | 437 (of 1208) | – | 97 (70 / 27; 24), rerun 97 (75 / 22; 24) | 18.0 / 7.0 min (45–54) | – | – | – | – | 0 / 0 / 0 / 0 | 13 | +19.7% (+6.3 … +30.5); +62.2% |

Killed counts include `<timeout>` / `<build>` (flask 2/4, commons-cli 0/4,
fzf 7/10, bytes 2/0, ts-pattern 0/55: a TypeScript mutant that does not
type-check). Unique-kill distribution in scope (0 / 1 / 2–5 / 6+): flask
447/34/12/1, commons-cli 218/6/3/0, fzf 15/8/8/17, bytes 996/8/3/0,
ts-pattern 446/16/5/0. Same function at several levels: flask 6 (5
keep-lower), ripgrep 8 (2), none elsewhere. Suite seconds (JUnit, from the
per-test run inside the mutants step) / offender seconds: flask 4.94 / 4.25,
commons-cli 0.49 / 0.08, fzf 7.03 / 0.08, bytes 38.61 / 36.84, ts-pattern
1.84 / 1.75, ripgrep 28.29. `assay --report-only` over each store took
0.1–0.6 s (ripgrep 3.7 s).

**Cross-repo.** The four repos with kill data both times: 1776 tests in
scope, 741 zero-kill (41.7%), 881 shadowed (49.6%), offenders 91.3%
(2026-11-07: 1880, 40.6%, 51.2%, 91.8%); the drop in scope is fzf's folded
fuzz seeds. With ts-pattern: 2243 in scope, 40.9% zero-kill, 50.7%
shadowed, 91.7% offenders; per-repo median offenders 90.7% (2026-11-07:
87.9% over four), median shadowed 55.0% (71.8%). 1901 mutants ran in 103.1
min of mutation wall over five repos (2026-11-07: 1695 in 207.2 min over
four); on the four shared repos 86.7 min against 207.2. Footprint overhead,
median over the six repos: +26.0%. Dup test pairs: 207 (2026-11-07: 2024, or
194 without commons-cli's empty stubs).

#### Side by side with 2026-11-07

| repo | what changed | why |
|---|---|---|
| flask | Kill matrix the same within one mutant (231 / 72 vs 230 / 73 after the 11-07 hand correction; 418 shadowed either way); re-tested 803 → 109, only-guard 4307 → 3422 ("no test targets it" 4199 → 3327), same path 44 → 43; mutation 43.9 → 7.4 min | Worker overlay copies `tests/`, so `test_run_cert_path` passes in workers and nothing needs correcting by hand; setup bitsets leave fixture-only code out of footprints; per-test narrowing runs only the covering tests per mutant |
| commons-cli | Identical kill matrix and footprint findings (227 / 2 / 204; 328 / 2510 / 117 / 185); dup pairs 1934 → 104; overhead +45.7% → +20.3%; mutation 67.3 → 9.9 min | No `-P!jacoco` workaround (the project's agent is reused); stubs dropped before pairing; 11-07's wall included a file the time box cut |
| fzf | 284 cases → 175 rows, in scope 153 → 48; offenders 76.5% → 29.2% (11-07 `--group`: 25.0%); kill matrix 824 / 268 → 835 / 261; mutation 10.6 → 55.8 min | Fuzz seeds folded onto their target; more kills: 4 more mutants run; the wall is load (8–62) and the orphans of bug 1, against 11-07's run at load 4–26 |
| bytes | Same kill matrix (89 / 18, 733 / 250); footprint findings measured (null on 11-07); overhead +84.2% → +60.4%; mutation 85.4 → 13.6 min | Targets resolve through `pub use`; one uninterrupted run (11-07: two coverage runs and a cut file) |
| ts-pattern | First kill data (202 mutants, 92.9% offenders) and footprints (346 of 467 tests); 11-07 had `test` and `dry` only | Workers excluded from Jest's discovery; mapped statics (bug 6) |
| ripgrep | New: measured from the workspace root, 97 mutants | Bug 4's fix; but see bugs 2–4 below |

What regressed: nothing in the four repos' figures. fzf's mutation wall is
5× the 11-07 low-load run, an effect of load and of bug 1, not of the tool's
work (the same 1096-site sample, narrowed).

#### Impact demo (`measure --per-test --mutants --base HEAD~1 <sample>`)

| repo | changed function (local renamed) | tests selected / base tests | tests run | mutants run (carried) | wall (load) | full mutants run | share |
|---|---|---:|---:|---:|---:|---:|---:|
| flask | `helpers.get_flashed_messages` | 3 / 494 | 3 (491 carried) | 3 (300) | 3.1 s (8.5) | 444.6 s | 0.7% |
| commons-cli | `CommandLine.getOptionValues(Option)` | 288 / 1002 planned | 1002: whole-module fallback | 4 (189) | 29.9 s (8.5) | 594.0 s | 5.0% |
| fzf | `(*History).append` | 1 / 286 | 1 (293 carried) | 6 (1090) | 49.7 s (60.3) | 3345.2 s | 1.5% |
| bytes | `Bytes::slice` | 12 / 1057 | 12 (1045 carried) | 2 (105) | 61.7 s (44.7) | 817.0 s | 7.6% |
| ts-pattern | `isMatching` | 185 / 467 | 207 (260 carried) | 3 (199) | 35.0 s (120.0) | 985.2 s | 3.6% |
| ripgrep | `Glob::literal` | 323 / 437 | 323; no footprints stored | 0: 121 sites "uncovered" | 16.4 s (52.1) | 419.3 s | – |

"Full mutants run" is the `measure --per-test --mutants=all <sample>` wall
from an empty store that the impact run replaces (ripgrep: the clean rerun).
The flask, fzf, bytes and ts-pattern head snapshots have the base's mutant
counts (killed / survived / uncovered unchanged, as a rename should leave
them); refine on them gives the same offenders, except ts-pattern's one test
that ended up skipped (bug 7). fzf's report says "ran 1 test, carried 293"
for 286 base tests (subtest rows counted differently; not investigated).
commons-cli fell back to a whole-module run (bug 5) and ripgrep's head
snapshot lost its footprints and mutants (bug 6).

#### Noise classes of 2026-11-07, re-checked

| class (2026-11-07) | 2026-11-07 | now | status |
|---|---|---|---|
| flask app-setup re-tests | 803 re-tested rows (797 `get_debug_flag` / `Flask.__init__` through fixtures), 4199 "no test targets it" | 109 (103 `get_debug_flag`, all in tests that call `Flask(...)` in their body), 3327 | fixed for fixtures; the in-body case and `levels` (434 integration kills of `get_debug_flag` → keep-lower) remain |
| flask worker-unstable test (`test_run_cert_path`) | failed in every worker; all 303 mutants credited; hand-corrected | passes in workers; left out 0; the tool's own output is the reported number | fixed |
| fzf fuzz seeds | 85 of 90 shadowed and 22 of 27 zero-kill were seeds | one row per fuzz target: 9 shadowed, 5 zero-kill of 48 | fixed |
| commons-cli empty `@Disabled` dup stubs | 1830 of 1934 pairs | 104 pairs, 61 stub tests skipped | fixed |
| bytes unresolved targets | targets for 2 of 1057 tests; footprint findings null | re-tested 10, only-guard 390 (377 "no test targets it": the macro-generated `test_buf.rs` cases), same path 3, same assertion 32 | partly fixed; a new false-positive class in same assertion (below) |
| ts-pattern failure | no footprints; mutate baseline failed | 467 tests, 346 with footprints, 202 mutants | fixed |

#### False positives, re-checked by reading the tests

34 examples (JSON `examples`, each with `status_vs_2026_11_07`): 11 real, 11
plausible, **12 false positives (35%; 2026-11-07: 8 of 22, 36%)**. Of the
2026-11-07 false positives, two are gone (flask's fixture re-test of
`get_debug_flag`, fzf's per-seed shadowing), one changed form (bytes'
allocator duplicate: the greedy cover now shadows the `test_bytes_vec_alloc.rs`
copy instead of the `test_bytes.rs` one), five are unchanged and are limits
of sampling or of the method (three zero-kills with no sampled site on their
path, commons-cli's private-helper only-guard, flask's same path through a
`Flask(...)` built in the test body). New classes:

* **Type-level tests (ts-pattern):** 168 of the 177 zero-kill cases run no
  source function; they assert types (`Expect<Equal<…>>`), which runtime
  mutants cannot reach (the 55 `<build>` kills are attributed to no test).
* **Rust macro fingerprints (bytes):** same assertion groups
  `assert!(a.is_empty())` with `assert!(b.is_unique())`: identifiers inside
  the macro's token tree are dropped, and three `impl From for Bytes` share
  one target name.
* **Local helper names (ts-pattern):** `expect(f({})).toBe(…)` in three
  tests whose `f` are different local matches.
* **Helpers in test files (ripgrep):** 10 of 13 dup test pairs are the
  `unwrap_*` accessors of `tests/json.rs`, not tests.
* **ripgrep's kill matrix** (bug 2): kills credited by tests that pass with
  the mutant.

Shadowed still means "no sampled mutant needs it", not "the test checks
nothing".

#### Bugs found (not fixed; this run changed no code)

1. **Timed-out mutants leave their test process running** (Rust/nextest).
   After bytes' run, 20 `test_buf-… --exact …get_int_*_zero` processes ran on
   with PPID 1 for 85 min at ~32% CPU each. Repro (`scratch-2026-11-08/spin`):
   a crate with `while i < n { i += 1 }` and one test; `measure --per-test
   --mutants=all --min-timeout 5 --timeout-factor 1` → the `+=`→`-=` mutant is
   credited `<timeout>`, measure exits, `spin-… --exact tests::counts` keeps
   running at 98% CPU with PPID 1.
2. **Parallel mutation workers share `$TMPDIR`**: ripgrep's tests use
   `$TMPDIR/ripgrep-tests/<test name>/<per-process id>`, and every nextest
   process starts at id 0, so workers running the same test delete each
   other's directory. Two identical runs gave 70 / 27 and 75 / 22 with 33
   survivor keys differing; the mutant `backslash_escape: !is_separator('\\')`
   → `is_separator(…)` (glob.rs:251) is credited to 14 integration tests that
   all pass with it applied (checked by hand; globset's own
   `glob::tests::matchbackslash7` kills it).
3. **A Rust workspace whose root is a package runs only the root package's
   tests**: ripgrep `measure` stores 437 results, `cargo nextest list
   --workspace` has 1208 (globset 302); the rows carry no file, so no scope
   rule applies. Bug 4's fix is incomplete.
4. **A cargo workspace without tests fails measure**: ripgrep `fuzz/` →
   nextest "no tests to run", coverage and footprints errors, exit 2.
5. **Impact mode, Java: JaCoCo probes cannot be carried through an edited
   file.** Probe units share `(kind, line)` keys (CommandLine.java: 262
   units, 231 distinct keys), so `keyOf` finds 2+ candidates
   (`internal/impact/carry.go`, `len(index[k]) != 1`) and a line-preserving
   rename falls back to the whole module ("does not map onto the head (and 54
   more)").
6. **Impact mode, ripgrep: the head snapshot loses footprints and mutants
   with exit 0**: "no footprints: the coverage report maps no source file
   under <root>", mutants "0 killed, 0 survived, 121 uncovered".
7. **Impact mode, Jest: a test with an empty title** (`it('')`, ts-pattern
   `helpers::IntersectObjects`) is selected but stored as skipped.
8. **`measure <file>` drops JaCoCo coverage of the other files, and assay
   scores them 0%**, not N/A: commons-cli `measure CommandLine.java` → "33
   source files of the JaCoCo report are not among the module's sources",
   `assay --only crap` 75 offenders, `HelpFormatter.appendOptions` coverage 0
   / CRAP 420; after a plain `measure`: 14 offenders, 98.3% / 20.0.
9. **assay's crap section is "not judged: missing coverage: run coderefinery
   measure"** after a full commons-cli measure, because of the two
   `src/site/*.js` files measure already reported as unmeasurable (design-cli
   §2.5: the stored reason should be named).
10. **Rust same-assertion fingerprints drop identifiers inside macro token
    trees** (the bytes false positive above).

Also seen, not bugs: `measure` at the ts-pattern root exits 2 because
`benchmarks/` and `examples/*` are packages whose `npm test` takes no JUnit
reporter (one has no test script); cargo rewrites ripgrep's stale upstream
`fuzz/Cargo.lock`, which makes the snapshot dirty (the impact demo used a
clean rerun); ripgrep's tests write under the system `$TMPDIR` by design.

#### Notes / next

* Rerun the fzf, ts-pattern and ripgrep mutation walls on an idle machine
  (and after bug 1): they ran next to the orphans.
* ripgrep's kill figures need bugs 2 and 3 fixed before they mean anything.
* Total runtime: 2 h 03 min wall (01:23–03:26 UTC: build, two lanes, the
  ripgrep rerun, the hand checks, the overhead pairs); the mutation runs
  summed 103 min (five repos) plus 25 min for ripgrep's two runs.

### 2026-11-09: Noise fixes, re-checked on the stored scopes (coderefinery `wt/fix-noise`)

* **Change under test:** the false-positive classes and bug 5 of the entry above: Rust assertion
  fingerprints keep the macro and the methods called in it, same-label targets (`impl From<_> for
  Bytes`, Java overloads) narrow to the ones the test ran (bug 10); `refine --only dups` pairs only
  what the runner runs as a test (`it()`/`test()` cases included, helpers never); type-only TS tests
  are left out of the kill math and listed apart; setup code (fixtures run it for at least half of the
  tests that run it) is no re-tested dependency or level, and a same-path pair sharing only setup
  code is dropped; a TS assertion on a local function fingerprints its definition; Java impact carries
  probes by their index in the class and pairs same-line `<init>` counters by size (bug 5).
* **Run:** the stores of 2026-11-09 were replaced by the overhead pairs, so flask, commons-cli, bytes
  and ts-pattern were re-measured (`measure --per-test --mutants=all --min-timeout 300 --max-workers 3
  <sample>`, same samples, scratch clones under `.local/fix-noise-scratch/`, load 60–150) and refined
  with `main` (`1ec71d1`) and with the branch; dups were run on clean clones of all six repos. fzf was
  not re-measured: none of its examples is touched (no setup bitsets, overloads or dup changes there).
  The re-measured kill matrices equal the benchmark's (flask 231 / 72 / 47, commons-cli 174 / 19 / 1,
  ts-pattern 177 zero-kill / 257 shadowed under `main`); bytes' greedy cover broke one tie the other
  way (770 / 260 over all 1057 rows).
* **Results** (main → branch, same stores): flask re-tested 109 → 6 (the 103 `get_debug_flag` rows),
  levels 6 → 5, 21 setup functions; ts-pattern 208 type-only cases left out, zero-kill 177 → 19,
  shadowed 257 → 207, same assertion 21 → 3; bytes same assertion 32 → 37 (the macro groups split by
  method); commons-cli same path 117 → 115, same assertion 185 → 182 (overloads narrowed); dup test
  pairs ripgrep 13 → 2, bytes 45 → 44, commons-cli 104 → 102, fzf 1 → 0 (helpers), ts-pattern 0 → 25
  (`it()`/`test()` twins). Impact demo, commons-cli: whole-module fallback → ran 401 tests, carried
  601, mutants 4 run / 189 carried, refine on the head equal to the base's (91.7 s at load 115).
* **False positives over the 34 examples: 12 → 6 (35% → 18%).** Fixed: flask `get_debug_flag`
  re-test (9) and level (10), bytes macro same assertion (27), ts-pattern type-level zero-kill (29) and
  local-helper same assertion (32), ripgrep helper dup pair (33). ts-pattern's same path (31,
  plausible) is now a type-only test, not judged. Remaining, and why: flask
  `test_url_generation_without_context_fails` (7), fzf `TestNormalizedKeysAreFlagged` (22) and bytes
  `slice_oob_1` (26) have no sampled site on their path (a limit of sampling); commons-cli
  `handleLongOption` only-guard (15) is a private helper reachable only through `parse()`; bytes'
  allocator duplicate (24) is a deliberate copy under another `#[global_allocator]` the matrix cannot
  tell apart (the re-measure shadows the `test_bytes.rs` copy again); flask
  `test_app_freed_on_zero_refcount ~ test_open_resource[r]` (6) shares 6 setup kills and one
  `_CollectErrors.__exit__` kill from app-context teardown, which no fixture setup bitset records.
* **Notes / next:** setup bitsets for fixture teardown would close (6); flask's only-guard rows on
  setup code (3327 "no test targets it") are unchanged on purpose: a mutant only a setup path kills
  still has no direct test.

### 2026-11-09 (final): Test elimination on the released surface (coderefinery `b93f2ed`)

* **Change under test:** everything since the 2026-11-09 run (`5e72790`): impact-mode site
  identity, process-tree kill on timeout/cancel and a temp dir per mutation worker (bugs 1–2), the
  measure fixes (cargo workspaces whose root is a package, a workspace without tests, the impact
  layer guard, Jest empty titles, file-scoped coverage, assay's stored reasons; bugs 3–9), the noise
  fixes of the entry above (Rust macro fingerprints, dups pairing only tests, type-only TS tests
  listed apart, Java probe carry, flask setup bitsets) and the "newly judged" ratchet rule (not
  exercised here). Machine-readable results: [`bench/results/tests-elimination.json`](../bench/results/tests-elimination.json)
  (same schema; `compared_to` is now keyed by run, `"2026-11-07"` and `"2026-11-09"`; examples carry
  `status_vs_2026_11_09`; verdicts `fixed` / `not-judged` mark findings no longer made); the earlier
  files are kept as `tests-elimination-2026-11-07.json` and `tests-elimination-2026-11-09.json`.
  Raw data: `.local/bench-tests/runs-final/<repo>/` and, for ripgrep's published figures,
  `.local/bench-tests/runs-final-rg-serial/ripgrep/` (`results.jsonl`, `tests/<repo>/*.json`,
  `impact/`, `store/`, `lane.log`). Scripts, now committed: `bench/scripts/tests-elimination/`
  (bench/README.md, "Scripts"); the JSON is `assemble.py`'s output.
* **Run:** 2026-11-09 10:15–11:46 UTC (one lane, the six repos in series: flask, commons-cli,
  ts-pattern, bytes, fzf, ripgrep), then 11:46–12:08 UTC ripgrep again with `NEXTEST_TEST_THREADS=1`.
  Shared M4 (10 cores, 32 GiB, macOS 26.6.1). At 10:10 the 1-minute load was ~100: 21 test
  processes (20 `test_buf`, 1 `test_bytes_vec_alloc`) of the noise-fix scratch run (`.local/fix-noise-scratch/bytes`, PPID 1, ~42% CPU each
  for 85 min after their `measure` had exited 0) were killed by pid first (below, bug 4). During the
  run the 1-minute load stayed 3–26 (per step in `results.jsonl`): flask 3–5, commons-cli 4–10,
  ts-pattern 7–26, bytes 8–10, fzf 8–10, ripgrep 7–16 (serialized 8–12). No step left a test process
  behind (`lane.sh` checks after each one).

#### Method

* **Binary:** `bench/run.sh build` (`git archive` of `main` `b93f2ed`,
  `v0.1.1-0.20261109094706-b93f2ed39a23+dirty`: the stamp sees the checkout's uncommitted `site/` and
  `designs/` files, not the Go module). No code changed. Toolchains, clones and dependency installs as
  2026-11-09.
* **Per repo** (`lane.sh`, `MAX_LOAD=10 LOAD_WAIT=30s`): `bench/run.sh tests` with `RUNS=1 WARMUP=0`
  (one `measure`, one `measure --per-test`, each from an empty store), `measure --per-test
  --mutants=all --min-timeout 300 --max-workers 3 <sample>` once from an empty store, time box 45 min
  (none hit), `refine` / `refine --group` / `refine --only dups`, `assay --report-only` (timed),
  `export`, the impact demo (the 2026-11-09 one-function renames, `impact_change.py`), a copy of the
  store, then the footprint-overhead pairs (`pairs.py 3`: one warm-up pair and 3 back-to-back pairs of
  `measure` then `measure --per-test`, wall and rusage CPU). Same samples and scopes as 2026-11-07 and
  2026-11-09.
* **ripgrep:** measured as `crates` (its root workspace: `crates/*` and the `rg` package; the separate
  `fuzz/` workspace has no tests, and cargo would rewrite upstream's stale `fuzz/Cargo.lock`, which
  dirties the snapshot impact mode needs). Its scope `glob` is the 272 in-file unit tests of
  `crates/globset/src/glob.rs`, selected by test id (`globset::glob::tests::`): Rust in-file unit
  tests carry no file, so `bench tests`' file-stem rule matches none (`assemble.py id_scope`). The
  published kill figures are the serialized run's (next section, "ripgrep").
* **Hand checks:** the 34 examples of 2026-11-09, each looked up by its finding's short id
  (`check_examples.py`), re-read where the finding moved; plus 7 new ones where findings changed or
  appeared (one per repo with new data, two for ts-pattern and ripgrep).

#### Results

| repo (sha) | tests (rows) | in scope | mutants run (killed / survived; uncovered) | mutation wall (load) | zero-kill | shadowed | offenders | `--group` offenders | re-tested / only-guard / same path / same assertion | dup test pairs | footprint overhead (wall; CPU) |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---|---:|---:|
| flask `49943b5` | 494 | 494 | 303 (231 / 72; 47) | 6.2 min (3.6) | 1 (0.2%) | 418 (84.6%) | 84.8% | 80.1% (298/372) | 6 / 3422 / 43 / 21 | 44 | +32.8% (+25.5 … +33.0); +32.8% |
| commons-cli `e3db284` | 941 (+61 left out) | 227 | 193 (174 / 19; 1) | 7.9 min (4.2) | 2 (0.9%) | 204 (89.9%) | 90.7% | 77.1% (74/96) | 328 / 2510 / 115 / 175 | 102 | +32.7% (+28.8 … +36.8); +20.0% |
| fzf `99bfd5a` | 175 (+2 left out) | 48 | 1096 (835 / 261; 245) | 28.1 min (7.7) | 5 (10.4%) | 9 (18.8%) | 29.2% | 29.2% (14/48) | 4 / 241 / 0 / 3 | 0 | +42.3% (+38.8 … +43.8); +60.7% |
| bytes `6220790` | 1057 | 1007 | 107 (89 / 18; 16) | 9.2 min (9.1) | 733 (72.8%) | 250 (24.8%) | 97.6% | 97.6% | 10 / 389 / 3 / 36 | 44 | +39.3% (+37.8 … +48.0); +101.5% |
| ts-pattern `f11be73` | 259 (+208 type-only left out) | 259 | 202 (165 / 37; 15) | 8.6 min (9.3) | 19 (7.3%) | 207 (79.9%) | 87.3% | 86.9% (219/252) | 11 / 1007 / 14 / 3 | 25 | +14.3% (+14.2 … +17.3); +4.7% |
| ripgrep `91f5d22` | 1208 | 272 | 117 (99 / 18; 4) | 9.2 min (8.8) | 4 (1.5%) | 238 (87.5%) | 89.0% | 89.0% (242/272) | 421 / 981 / 135 / 76 | 2 | +68.8% (+68.7 … +75.3); +126.1% |

Killed counts include `<timeout>` / `<build>` (flask 2/4, commons-cli 0/4, fzf 7/10, bytes 2/0,
ts-pattern 0/55, ripgrep 0/2). Unique-kill distribution in scope (0 / 1 / 2–5 / 6+): flask
447/34/12/1, commons-cli 218/6/3/0, fzf 15/8/8/17, bytes 996/7/4/0, ts-pattern 238/16/5/0, ripgrep
257/12/3/0. Same function at several levels: flask 5 (4 keep-lower), ripgrep 4 (2), none elsewhere.
Suite / offender seconds (JUnit, per-test run inside the mutants step): flask 2.60 / 2.18,
commons-cli 0.43 / 0.06, fzf 6.04 / 0.08, bytes 29.15 / 27.69, ts-pattern 1.00 / 0.93, ripgrep 20.68
/ 2.54. `assay --report-only` took 0.1–0.3 s (ripgrep 1.7 s). The ripgrep overhead pairs are the
default (parallel) runs, where `measure` exits 2 on the racing `ignore` tests.

**Cross-repo.** Six repos with kill data: 2307 tests in scope, 33.1% zero-kill, 57.5% shadowed,
**90.6% offenders**; per-repo **median offenders 88.2%**, median shadowed 82.3%. The five repos of
2026-11-09 (ripgrep had no in-scope figures then): 2035 in scope, 37.3% zero-kill, 53.5% shadowed,
90.8% offenders, median offenders 87.3% (11-09: 2243, 40.9%, 50.7%, 91.7%, median 90.7%), the drop
being ts-pattern's 208 type-only tests leaving the math. Mutation: 2018 mutants in 69.2 min over six
repos; the five shared with 11-09 took 60.0 min (11-09: 103.1); the four shared with 11-07 51.4 min
(11-07: 207.2; 11-09: 86.7). Footprint overhead, median over six repos +36.1% (11-09: +26.0%; the
five without ripgrep +32.8%): ripgrep is now the whole 1208-test workspace (+68.8%; 11-09 +19.7% over
the root package's 437) and commons-cli's plain `measure` takes ~5 s (its +32.7% is 1.5 s). Dup test
pairs 217 (11-09: 207; 11-07: 2024, 194 without the empty stubs).

#### Three-way comparison (2026-11-07 → 2026-11-09 → final)

| repo | tests in scope | mutants (killed / survived) | mutation wall | zero-kill / shadowed | offenders | re-tested / only-guard / same path / same assertion | dup pairs | overhead |
|---|---|---|---|---|---|---|---|---|
| flask | 493 → 494 → 494 | 230/73 → 231/72 → 231/72 | 43.9 → 7.4 → 6.2 min | 1/418 → 1/418 → 1/418 | 85.0 → 84.8 → 84.8% | 803/4307/44/21 → 109/3422/43/21 → 6/3422/43/21 | 44 → 44 → 44 | +26.5 → +31.7 → +32.8% |
| commons-cli | 227 → 227 → 227 | 174/19 → 174/19 → 174/19 | 67.3 → 9.9 → 7.9 min | 2/204 → 2/204 → 2/204 | 90.7 → 90.7 → 90.7% | 328/2510/117/185 → same → 328/2510/115/175 | 1934 → 104 → 102 | +45.7 → +20.3 → +32.7% |
| fzf | 153 → 48 → 48 | 824/268 → 835/261 → 835/261 | 10.6 → 55.8 → 28.1 min | 27/90 → 5/9 → 5/9 | 76.5 → 29.2 → 29.2% | 1/226/0/3 → 4/241/0/3 → 4/241/0/3 | 1 → 1 → 0 | +45.3 → +38.1 → +42.3% |
| bytes | 1007 → 1007 → 1007 | 89/18 → 89/18 → 89/18 | 85.4 → 13.6 → 9.2 min | 733/250 → 733/250 → 733/250 | 97.6 → 97.6 → 97.6% | – → 10/390/3/32 → 10/389/3/36 | 45 → 45 → 44 | +84.2 → +60.4 → +39.3% |
| ts-pattern | – → 467 → 259 | – → 165/37 → 165/37 | – → 16.4 → 8.6 min | – → 177/257 → 19/207 | – → 92.9 → 87.3% | – → 11/1172/22/21 → 11/1007/14/3 | 0 → 0 → 25 | – → +18.8 → +14.3% |
| ripgrep | – → – → 272 | – → 70/27 (75/22) → 99/18 | – → 18.0 → 9.2 min | – → – → 4/238 | – → – → 89.0% | – → 0/0/0/0 → 421/981/135/76 | – → 13 → 2 | – → +19.7 → +68.8% |

Why, per repo: **flask** the kill matrix is stable across all three (the tool's own number since
11-09); the re-tested rows fell to the 6 real ones (the CLI tests through `prepare_import`,
`test_view_decorators` through `make_response`) and the `get_debug_flag` level is gone (setup
bitsets). **commons-cli** identical kills; overloads narrowed to the one a test ran (same path 117 →
115, same assertion 185 → 175); impact no longer falls back to the whole module. **fzf** identical
kills; the mutation wall is load (each mutant builds a Go test binary): 28.1 min at load ~8 against
11-09's 55.8 min next to the orphans and 11-07's 10.6 min; the last dup pair was between helpers.
**bytes** identical kills; same assertion 32 → 36 as the macro groups split by method; no orphans.
**ts-pattern** 208 type-only cases left the math: zero-kill 177 → 19, shadowed 257 → 207, offenders
92.9 → 87.3%; it()/test() twins are now paired (25). **ripgrep** the workspace is measured whole
(1208 tests, 11-09: 437) with globset's own unit tests, which kill 99 of 117 mutants; the 11-09 bug-2
mutant (`backslash_escape: !is_separator('\\')`, glob.rs:251) is now credited only to
`glob::tests::matchbackslash7`, its real killer, in the base and the impact head alike.

What regressed: nothing in the tool's figures. The footprint-overhead median rose (+26.0 → +36.1%)
because ripgrep now runs a 2.8× larger suite per test process and commons-cli's 5-second suite
swings with load; bytes' overhead fell (+60.4 → +39.3%).

#### ripgrep: the `ignore` test race, serialized

`ignore`'s test helper `TempDir::new` (crates/ignore/src/lib.rs:523) picks
`$TMPDIR/rust-ignore/<n>` from a per-process counter with a check-then-create, and its `Drop`
removes the directory. Under nextest every test is its own process, so every process starts at
`<n> = 0` and parallel `walk`/`dir`/`incremental` tests share and delete one directory. In the
default run `ignore` tests fail in every `measure`, a different set each time (plain: `symlink_loop`,
`symlinks`; per-test: 8 `walk::tests`), `measure` exits 2, the canary flags one
worker-unstable test (`incremental::tests::gitignore_whitelist_overrides_hidden_filter`) and refine
leaves 3 failing ones out. Inside the mutation run the failures are random per run, which a one-shot
canary cannot see: **17 glob.rs mutants were credited kills by `ignore` tests only** (116 killed / 1
survived). With `NEXTEST_TEST_THREADS=1` (nextest's documented variable; coderefinery's generated
`--config-file` replaces the project's `.config/nextest.toml`, so the variable is the knob, and it
applies to the whole workspace) all 1208 tests pass, `measure` exits 0, nothing is left out, and
exactly those 17 mutants survive (99 / 18): the published figures. The serialized mutation run took
9.2 min against 6.6 min in parallel.

#### Impact demo (`measure --per-test --mutants --base HEAD~1 <sample>`)

| repo | changed function (local renamed) | tests selected / base tests | tests run (carried) | mutants run (carried) | wall (load) | full mutants run | share |
|---|---|---:|---:|---:|---:|---:|---:|
| flask | `helpers.get_flashed_messages` | 3 / 494 | 3 (491) | 3 (300) | 2.7 s (3.5) | 370.3 s | 0.7% |
| commons-cli | `CommandLine.getOptionValues(Option)` | 288 / 1002 | 401 (601) | 4 (189) | 20.7 s (8.1) | 473.8 s | 4.4% |
| fzf | `(*History).append` | 1 / 286 | 1 (293) | 6 (1090) | 12.3 s (9.7) | 1683.4 s | 0.7% |
| bytes | `Bytes::slice` | 12 / 1057 | 12 (1045) | 2 (105) | 25.2 s (8.1) | 553.4 s | 4.6% |
| ts-pattern | `isMatching` | 185 / 467 | 207 (260) | 3 (199) | 14.8 s (9.0) | 513.7 s | 2.9% |
| ripgrep | `Glob::literal` | 450 / 1208 + all of glob.rs | 722 (486) | 115 (2) | 554.3 s (8.2) | 552.9 s | 100% (bug 1) |

Every head snapshot has its base's mutant counts (a rename should leave them unchanged), ripgrep's
included (99 / 18 / 4; serialized run). Against 2026-11-09: commons-cli no longer falls back to the
whole module (JaCoCo probes carried by index), ripgrep's head keeps its footprints and mutants, and
ts-pattern's empty-titled test runs. Five of six repos re-measure a one-function change in 0.7–4.6% of
the full mutation wall; ripgrep's saving is lost to bug 1 below. fzf's "ran 1, carried 293" against
286 base tests: carried counts the 8 Go parent tests (subtest holders) that the total leaves out (294
rows; bug 3).

#### False positives, re-checked by reading the tests

**Over the 34 examples of 2026-11-09: 6 false positives (17.6%; 2026-11-09: 12 of 34, 35%;
2026-11-07: 8 of 22, 36%)**, 11 real, 10 plausible, 6 fixed (the finding is no longer made: flask
re-test of `get_debug_flag` (9) and its level (10), bytes' macro same assertion (27), ts-pattern's
type-level zero-kill (29) and local-helper same assertion (32), ripgrep's helper dup pair (33)) and 1
not judged (ts-pattern's same path (31): a type-only test now). The noise-fix entry's 6-of-34 on
scratch clones holds on the released binary. Changed but same verdict: flask's
`test_app_context_provides_current_app` (5) is shadowed by `test_make_response` now (a tie of the
greedy cover); bytes' allocator duplicate (24) shadows the `test_bytes_vec_alloc.rs` copy again, as on
11-09.

The 6 left, and why: flask `test_url_generation_without_context_fails` (7), fzf
`TestNormalizedKeysAreFlagged` (22) and bytes `slice_oob_1` (26) have no sampled site on their path
(sampling); commons-cli `handleLongOption` only-guard (15) is a private helper reachable only through
`parse()`; bytes' allocator duplicate (24) is a deliberate copy under another `#[global_allocator]`
that the kill matrix cannot tell apart; flask `test_app_freed_on_zero_refcount ~
test_open_resource[r]` (6) shares setup plus the `_CollectErrors.__exit__` teardown kill, which no
setup bitset records.

**7 new examples**, picked where findings changed or appeared (so not a random sample): 5 false
positives, 1 plausible, 1 real; **over all 41: 11 false positives (26.8%)**.

* flask `_CollectErrors.__exit__` level (443 integration + 37 unit kills, keep-lower): app-context
  teardown every test runs; the same teardown gap as (6). False positive.
* commons-cli same assertion `assertEquals(<lit>, x.getOptionValue(<lit>))` over 12 tests with
  different inputs and expectations, and bytes `assert_eq!(bytes.capacity(), N)` with N = 117, 1024,
  16, 2009: the assertion fingerprint erases literals, so one call shape reads as one check (the
  commons-cli group's targets do not even name `getOptionValue`). False positives (a class).
* ts-pattern `type-error-messages.test.ts::notAHandler` zero-kill: type-checks a code string through
  the TypeScript compiler API and asserts the error text; the type-only rule misses it because its
  `expect` is a runtime assertion on the compiler's output (10 of the 19 zero-kill cases). False
  positive.
* ts-pattern dup pair `P.string.optional()` ~ `P.number.optional()` (chainable.test.ts): it() twins,
  an `it.each` candidate except that each asserts a different inferred type. Plausible.
* ripgrep `glob::tests::err_alt1` zero-kill: with `err_alt2–4` the only tests of which error kind an
  unbalanced alternate returns; no operator changes an error kind (the operator-set limit). False
  positive.
* ripgrep `glob::tests::matchrec4` shadowed by `matchrec26`: the same case as `matchrec2` with another
  directory name, one redundant macro-table row. Real.

Remaining false-positive classes: no mutation site or operator on the test's path (sampling and the
operator set: flask 7, fzf 22, bytes 26, ripgrep `err_alt*`, ts-pattern's 9 runtime zero-kills);
teardown run by every test (flask 6, `_CollectErrors` level); literal-erasing assertion fingerprints
(commons-cli, bytes); type tests through a compiler API (ts-pattern); private helpers reachable only
through a public entry (commons-cli 15); deliberate duplicates under another allocator (bytes 24);
kills from tests that fail at random under a parallel runner (ripgrep, avoided in the published
figures by serializing). Shadowed still means "no sampled mutant needs it", not "the test checks
nothing".

#### Bugs found (not fixed; this run changed no code)

1. **Impact mode, Rust: an edit anywhere below a file's first `#[cfg(test)]` counts as a test
   change.** `isTestChange` (`internal/impact/select.go:254`) takes the first line holding
   `#[cfg(test)]` as the start of test code; ripgrep's glob.rs has a test-only `struct GlobStrategic`
   at line 162, so renaming a local in `Glob::literal` (line 345) runs every glob.rs test and re-runs
   115 of 117 mutants (554 s, the full run's 553 s). Repro (`.local/bench-tests/scratch-final/spin-impact`):
   a crate whose `src/lib.rs` starts with `#[cfg(test)] fn helper() -> i64 { 0 }`, then `pub fn
   count`, `pub fn one` and a `mod tests` with one test per function; after `measure --per-test
   --mutants=all`, rename a local in `count` and commit: `measure --per-test --mutants --base HEAD~1
   --plan` says "0 of 4 tests selected, plus every test of 1 changed test file" (without the helper: "3
   of 4 tests selected").
2. **A kill by a test that fails at random is credited.** The canary is one unmutated run, so tests
   that fail intermittently inside a run (ripgrep's `ignore` race above) are not left out and their
   failures count as kills: 17 of 117 glob.rs mutants in the default run, all survivors when
   serialized. A survivor is confirmed; a kill whose only killers are such tests is not.
3. **Impact report, Go subtests:** "ran 1 test, carried 293" with 286 base tests (fzf): carried
   counts the parent rows of subtests, the total does not (cosmetic; seen on 11-09).
4. **Orphaned test processes, not reproduced on `main`:** before this run, 21 test processes (20 `test_buf`) of
   the noise-fix scratch run (binary `1ec71d1+dirty`, which has the process-tree kill) ran on with
   PPID 1 for 85 min after `measure --per-test --mutants=all` had exited 0, at load 65–140. This run
   (same bytes sample, load ~9) left none, and a three-test spinning crate (`scratch-final/spin`,
   `--min-timeout 5 --timeout-factor 1`) times out and is killed cleanly. Watch for it under heavy
   load.

Also seen, not bugs: ts-pattern's root `measure` exits 2 (`benchmarks/`, `examples/*` packages); the
`ignore` race is upstream's test helper; ripgrep needs `crates` as the measure path to keep the
upstream `fuzz/` lockfile untouched.

#### Notes / next

* Total runtime: 10:10–12:15 UTC (2 h 05 min): orphan cleanup and build, the six-repo lane (1 h 31
  min: mutation 60.0 min over five repos plus 6.6 for ripgrep, the impact demos, overhead pairs), the
  serialized ripgrep run (21 min), hand checks and the write-up.
* The published ripgrep kill figures depend on `NEXTEST_TEST_THREADS=1`; a confirmation rerun of
  kills credited only to tests outside the mutated crate would have caught the 17 without it (bug 2).
* Load stayed 3–26 throughout, so the walls are comparable with 2026-11-09's only where that run was
  not next to the orphans (flask, commons-cli, bytes).

### 2026-12-05: v0.2.0 release candidate (coderefinery `767daac`)

* **Change under test:** everything since the final run (`b93f2ed`, 134 commits), the release commit
  with the skill launcher pinned to v0.2.0. For this workflow: every measure is a call (`--project`,
  `--suite`, the command after `--`; `bench/calls.txt`), `diff` is gone and impact mode is `measure
  --base REF --affected`; kills are confirmed (`confirmKills`: every credited killer runs again on
  unmutated code in each worker, and each kill again with its killers only; a test that fails is
  "flaky" or "worker-unstable", loses its kills and is left out), as are `<timeout>` kills; a Rust
  change is a test change only inside `#[cfg(test)]` items (bug 1 of the final run); the impact note
  counts no Go parent rows (bug 3); the opt-in schemata engine (`mutants.engine`, Go and Rust). The
  bench scripts gained `engine.sh` and `engine_compare.py` (bench/README.md, "Scripts"), lane.sh's
  mutation time box went from 45 to 120 min, and `assemble.py` reads the final run as
  `compared_to["2026-11-09-final"]` (its file is kept as
  `bench/results/tests-elimination-2026-11-09-final.json`) and adds `engine_comparison`.
  Machine-readable results: [`bench/results/tests-elimination.json`](../bench/results/tests-elimination.json)
  (same schema, additive keys only). Raw data: `.local/bench-tests/runs-v0.2.0/` (flask, ts-pattern,
  fzf, ripgrep, `engine/`, `ab/`) and `.local/bench-tests/runs-v0.2.0-rerun/` (commons-cli, bytes,
  and ts-pattern's overhead pairs).
* **Run:** 2026-12-05 16:21–22:58 UTC on the shared M4 (10 cores, 32 GiB, macOS 26.6.1). Binary: `make
  build` in a worktree of `bench/v0.2.0` = `main` `767daac` (`v0.1.1-0.20261205154356-767daac0c8c9+dirty`:
  the stamp reads the enclosing checkout's VCS state; the worktree was clean and no code changed). The
  six repos were deleted since the final run and re-cloned at the same pinned SHAs (`bench/run.sh
  tests-fetch tests-deps`, `cargo fetch` for ripgrep), with the same samples, scopes, mutant flags
  (`--min-timeout 300 --max-workers 3`) and the default engine (mirrors). bytes has no upstream
  `Cargo.lock`: its dependencies were resolved again. One lane (`lane.sh`), repos in series; ripgrep
  with `NEXTEST_TEST_THREADS=1` for every step (the final run's published figures were serialized too,
  its overhead pairs were not).

#### Load

The 1-minute load average, sampled every 30 s over the whole run (746 samples): 3.1–262.7, median
15.8. Two bursts: ~145 at 19:11 (`mediaanalysisd` at 160% CPU, another agent's browser tests,
OrbStack and an Android emulator), and ~262 at 22:15, which was this run's own ts-pattern rerun
(3 mutation workers, each a Jest with ~9 workers). Jest and Maven runs lift the load by themselves:
commons-cli's mutation step burns 7137 s of CPU in 884 s of wall (load 4 at start, ~23 during it).
Per published mutation step (start; median and max during the step): flask 3.0 (4.9, 7.0),
commons-cli 4.1 (23.5, 26.7), fzf 5.7 (8.4, 21.5), bytes 9.1, ts-pattern 9.5 (46.6, 76.8, mostly
its own), ripgrep 10.0 (14.3, 30.4).

Reruns (§2.5): commons-cli and bytes ran again after the burst-hit first lane (first run: 17.8 min
from load 7 and 26.5 min at load 5–57); the reruns are published. ts-pattern's rerun (26.7 min) is
not: a Jest worker died with SIGSEGV in its baseline per-test run (`otherwise.test.ts` "failed to
run"), measure exited 2, the results layer failed and the footprints layer was refused (per-test
counters 1 off the coverage report), so its first run is published, with the rerun's overhead pairs
(the first run's ran at load ~30: −16.7 … +53.7%). fzf's first attempt hit the 45-minute time box and
stored no mutants (its impact demo then ran against no baseline mutants and was interrupted); it was
run again with a 150-minute box. Every step was checked for leftover test processes: none.

#### Results (final → v0.2.0)

| repo | tests (rows) | in scope | mutants: killed / survived; uncovered | mutation wall (load at start) | zero-kill | shadowed | offenders | `--group` offenders | re-tested / only-guard / same path / same assertion | dup pairs | footprint overhead (wall; CPU) |
|---|---|---|---|---|---|---|---|---|---|---|---|
| flask | 494 → 492 (+2 left out) | 494 → 492 | 231 / 72; 47 → **229 / 74**; 47 | 6.2 min (3.6) → **12.6 min** (3.0) | 1 → 1 | 418 → 418 (84.6 → 85.0%) | 84.8 → **85.2%** | 80.1 → 80.5% | 6 / 3422 / 43 / 21 → 4 / 3415 / 43 / 21 | 44 → 44 | +32.8 → +68.5%; +32.8 → +67.8% |
| commons-cli | 941 (+61) → same | 227 → 227 | 174 / 19; 1 → same | 7.9 min (4.2) → **14.7 min** (4.1) | 2 → 2 | 204 → 204 | 90.7 → **90.7%** | 77.1 → 77.1% | 328 / 2510 / 115 / 175 → same | 102 → 102 | +32.7 → +29.2%; +20.0 → +25.9% |
| fzf | 175 (+2) → same | 48 → 48 | 835 / 261; 245 → same | 28.1 min (7.7) → **59.6 min** (5.7) | 5 → 5 | 9 → 9 | 29.2 → **29.2%** | 29.2 → 29.2% | 4 / 241 / 0 / 3 → same | 0 → 0 | +42.3 → +47.2%; +60.7 → +55.3% |
| bytes | 1057 → 1052 (+5 left out) | 1007 → 1003 | 89 / 18; 16 → same | 9.2 min (9.1) → **18.3 min** (9.1) | 733 → 733 (72.8 → 73.1%) | 250 → 246 (24.8 → 24.5%) | 97.6 → **97.6%** | 97.6 → 97.6% | 10 / 389 / 3 / 36 → 10 / 378 / 3 / 36 | 44 → 44 | +39.3 → +102.8%; +101.5 → +340.7% |
| ts-pattern | 259 (+208 type-only) → same | 259 → 259 | 165 / 37; 15 → same | 8.6 min (9.3) → **22.6 min** (9.5) | 19 → 19 | 207 → 207 | 87.3 → **87.3%** | 86.9 → 86.9% | 11 / 1007 / 14 / 3 → same | 25 → 25 | +14.3 → +9.5%; +4.7 → +2.7% |
| ripgrep | 1208 → 1208 | 272 → 272 | 99 / 18; 4 → same | 9.2 min (8.8) → **13.4 min** (10.0) | 4 → 4 | 238 → 238 | 89.0 → **89.0%** | 89.0 → 89.0% | 421 / 981 / 135 / 76 → 421 / 981 / 135 / 78 | 2 → 2 | +68.8 (parallel) → +98.6% (serialized); +126.1 → +531.7% |

Killed counts include `<timeout>` / `<build>` (flask 2/4, commons-cli 0/4, fzf 7/10, bytes 2/0,
ts-pattern 0/55, ripgrep 0/2). Unique-kill distribution in scope (0 / 1 / 2–5 / 6+): flask
447/31/13/1, bytes 992/7/4/0, the others as in the final run. Suite / offender seconds: flask 2.05 /
1.72, commons-cli 0.41 / 0.06, fzf 6.13 / 0.08, bytes 30.38 / 28.91, ts-pattern 0.90 / 0.87, ripgrep
21.34 / 2.68. `assay --report-only` 0.1–0.3 s (ripgrep 1.7 s).

**Cross-repo.** 2301 tests in scope (final 2307: flask and bytes' left-out tests), 33.2% zero-kill,
57.5% shadowed, **90.7% offenders** (final 90.6%); per-repo **median offenders 88.15%** (final
88.15%), median shadowed 82.45% (82.3%). Mutation: the same 2018 mutants in **141.2 min** (final
69.2). Footprint overhead median +57.9% (final +36.1%). Dup test pairs 217 (217).

**Why, per repo.** The kill matrices are the final run's in five repos. flask lost 2 kills:
`tests/test_cli.py::test_help_echo_loading_error` and `test_no_command_echo_loading_error` fail in
the confirmation's unmutated worker run, so they are "worker-unstable", left out, and the two
`src/flask/cli.py` mutants only they killed (a `True → False` each) survive; both tests pass when run
alone in the clone. bytes' 5 left-out tests are "flaky" by the same confirmation (below). The
same-assertion and re-tested moves follow the left-out rows (flask re-tested 6 → 4, only-guard
3422 → 3415; bytes only-guard 389 → 378); ripgrep's same assertion 76 → 78 is two more literal-erasing
groups. Every repo's mutation wall about doubled at a comparable start load, and so did the impact
walls (below), which is the kill confirmation, not the machine: a back-to-back A/B on flask, the
final binary (`b93f2ed`, old surface) then v0.2.0, same clone, same sample, from an empty store:
**366.3 s / 941 s CPU (load 7.1) vs 736.6 s / 1764 s CPU (load 3.9)**, 2.0× the wall and 1.9× the
CPU; the final binary reproduces the final run's 370.3 s and its 231 / 72. The footprint-overhead
percentages rose where the plain `measure` got cheaper, not the per-test one dearer: flask plain 9.0
→ 3.2 s, per-test 11.7 → 5.4 s; bytes plain 15.4 → 11.8 s (CPU 58.5 → 26.6 s), per-test 22.8 → 24.0
s. ripgrep's pairs are serialized now (plain 20.6 s, per-test 41.1 s; parallel in the final run: 12.1
/ 21.1 s), so the two do not compare. ts-pattern's plain measure takes 4.6–5.2 s with 34–36 s of CPU
(final 2.5 s, 17 s): the call `npx jest` at the root also compiles `benchmarks/` and `examples/`
through ts-jest (7 TS2307 errors in the log), likely the extra cost, not investigated further.

#### Impact demo (`measure --per-test --mutants --base HEAD~1 --affected <sample> <call>`)

| repo | changed function | tests selected / base | tests run (carried) | mutants run (carried) | wall (load) | full mutants run | share | final run: wall / full, share |
|---|---|---:|---:|---:|---:|---:|---:|---|
| flask | `helpers.get_flashed_messages` | 3 / 494 | 3 (491) | 3 (300) | 5.4 s (4.8) | 756.3 s | **0.7%** | 2.7 / 370.3 s, 0.7% |
| commons-cli | `CommandLine.getOptionValues(Option)` | 288 / 1002 | 401 (601) | 4 (189) | 39.4 s (8.3) | 884.1 s | **4.5%** | 20.7 / 473.8 s, 4.4% |
| fzf | `(*History).append` | 1 / 286 | 1 (285) | 6 (1090) | 24.0 s (8.0) | 3576.1 s | **0.7%** | 12.3 / 1683.4 s, 0.7% |
| bytes | `Bytes::slice` | 12 / 1057 | 12 (1045) | 2 (105) | 34.2 s (7.5) | 1095.0 s | **3.1%** | 25.2 / 553.4 s, 4.6% |
| ts-pattern | `isMatching` | 185 / 467 | 366 (101) | 3 (199) | 40.2 s (10.9) | 1355.8 s | **3.0%** | 14.8 / 513.7 s, 2.9% |
| ripgrep | `Glob::literal` | 587 / 1208 | 587 (621) | 0 (117) | 26.0 s (8.0) | 802.0 s | **3.2%** | 554.3 / 552.9 s, 100.2% |

**All six repos now re-measure a one-function change in 0.7–4.5% of the full mutation run**, ripgrep
included: the change in `Glob::literal` is no longer taken for a test change, so no glob.rs test is
selected for being in the file; 262 tests are selected through `Glob::literal` and 323 more are
ripgrep's `integration` tests (plus 2 `ignore::default_types`), which run the `rg` binary as a
subprocess and so have no per-test footprint in the base: they are always selected. `Glob::literal`
has no mutation site, so no mutant re-ran (final: 115 of 117). Every head kept its base's mutant
counts. The absolute impact walls doubled with the full runs (the kill confirmation runs in both),
so the shares hold. fzf's "carried 285" now adds up to its 286 tests (bug 3 fixed). ts-pattern ran 366
tests for the same 185 selected (final: 207 reported): the Jest command narrows to the selected
tests' files (`npx jest --ci <file patterns>`, no test-name filter), and 168 of the 185 are type-only
tests with no footprint in the base.

#### Engine comparison: mirrors vs schemata (new)

Method (`engine.sh`, bench/README.md): from an empty store, the layers once (`measure --per-test
<sample> <call>`) and a copy of the store; per engine, the copy restored and a new TMPDIR / GOTMPDIR,
then `--set mutants.engine=<engine> measure --per-test --mutants=all --min-timeout 300 --max-workers
3 <sample> <call>` timed once (it carries the layers and runs only the mutants), mirrors first. CPU is
the rusage of the waited process tree; peak disk the max over 1 s samples of `du` of
`.coderefinery/work` plus the run's temp dirs; builds from a logging `go` on `PATH` and a logging
`RUSTC_WRAPPER` (cargo processes that compiled at least one crate, and rustc runs). Scopes: **ripgrep**
the benchmark sample (glob.rs, 121 sites, 117 run) with the repo's whole-workspace call, serialized;
**fzf** the design doc's sample A (`src/util/chars.go src/tokenizer.go src/merger.go src/history.go`,
412 sites, 291 run), a sample because the full fzf scope takes an hour per engine under mirrors
(59.6 min in the lane above).

| repo (sites run / total) | engine | wall (load) | CPU | peak disk | builds | verdicts |
|---|---|---:|---:|---:|---|---|
| ripgrep glob.rs (117 / 121) | mirrors | 799.1 s (9.2) | 3962 s | 1315 MB | 215 cargo builds (3394 rustc runs) | 99 / 18; 4 |
| | schemata | 661.1 s (12.9) | 2265 s | 869 MB | 208 cargo builds (1049 rustc runs): 2 instrumented + 26 fallback, 180 rebuilds (below) | 99 / 18; 4 |
| fzf sample A (291 / 412) | mirrors | 608.5 s (7.4) | 3004 s | 108.5 MB | 600 `go test` runs | 195 / 96; 121 |
| | schemata | 114.1 s (9.2) | 376 s | 111.1 MB | 1 `go test -c` build + 35 fallback runs | 216 / 75; 121 |

Schemata notes: ripgrep "102 site(s) switched, 15 by fallback; 2 build(s) of test binaries, 26
fallback run(s), 1 fallback slot(s) (1 the switch does not compile, 12 tuple field index, 2 macro
argument)", fzf "269 site(s) switched, 22 by fallback; 1 build(s) of test binaries, 35 fallback
run(s), 132 binary run(s) skipped (no link to the mutant's package)", the same switch / fallback
split as the design doc's 2026-11-16 runs. After every run: no `work/mutants`, no `work/workers`, an
empty temp dir, a clean `git status`, no process left.

**Parity, every difference.** ripgrep: **0 outcome differences** over 121 sites; 3 killer-set
differences, at glob.rs:617 (`>` → `>=`, `1` → `0`) and glob.rs:923 (`!=` → `==`): mirrors credits
`ripgrep::integration::misc::sortr_accessed`, `vimgrep_no_line`, `regression::r199` (and at 923 four
more integration tests), schemata does not, because its confirmation called 14 tests flaky (6 `rg`
flag unit tests and 8 integration tests); schemata adds `flags::defs::test_multiline` at 617. Cause:
under schemata every mutant's nextest run **rebuilds** the `rg` binary and the integration test binary
in the one shared target dir (180 cargo processes compiling `rg`, its unit tests and `integration`),
so one worker's tests exec a binary another worker's cargo is replacing. Why it rebuilds: ripgrep's
`build.rs` prints no `rerun-if-changed` outside Windows, so cargo fingerprints the whole root package
dir, which holds the untracked, unignored `.coderefinery/work` that every mutant run writes to
(reproduced: with the build fresh, one new file under `.coderefinery/work` makes `cargo test --no-run
--workspace` compile `ripgrep` again). The design doc's ripgrep measurement (`-p globset`, 70 s vs 175 s)
never ran the root package; on the whole-workspace call the rebuilds eat most of the gain (−17% wall,
−43% CPU). Both engines also called `ripgrep::integration::feature::f1414_no_require_git`
worker-unstable. fzf: **21 outcome differences**, all in `src/merger.go` (lines 116–174: mirrors
survived, schemata killed), plus a killer-set difference at merger.go:67: `merger_test.go` builds its
data with unseeded `math/rand`, so `TestMergerSorted` / `TestMergerUnsorted` fail at random; this
time mirrors' confirmation caught them and uncredited them (21 survivors), schemata's did not (in the
lane's mirrors run on the full sample they were not caught either). The killer-set difference at
`src/util/chars.go:180` (24 vs 26 killers) is the design doc's layout-dependent `unsafe` read. No
difference has another cause.

#### False positives, re-checked

All 41 hand-checked examples were looked up again (`check_examples.py`): every one is reported as
before or, for the 6 `fixed` / 1 `not-judged`, still not reported, and every verdict holds: **6 false
positives of the 34 carried examples (17.6%) and 11 of all 41 (26.8%)**, as in the final run. Two
findings moved to the other twin of a tie (the greedy cover breaks ties by level, then by the JUnit
duration, which varies run to run): commons-cli `testBuilderGet` / `testBuilderBuild` (12; now
`f5b89a2f`, testBuilderBuild shadowed) and bytes' allocator copies (26; now `7fc908ae`, the
test_bytes.rs copy shadowed); same verdicts. New this run, and not examples (no finding carries
them): tests the kill confirmation leaves out. flask's two CLI tests (above) pass alone. bytes left
out 5 tests in each of its two runs, a different set each time (first: `freeze_after_advance`,
`owned_buf_slicing`, `test_bytes_capacity_len`, `test_bytesmut_from_bytes_bytes_mut_vec`,
`take_copy_to_bytes`; rerun: `freeze_after_advance`, `chain_u8_slice` / `cursor` / `vec_deque ::
copy_to_bytes`, `take_chunks_vectored`): deterministic tests, which pass 20 of 20 nextest runs of all
45 matching tests alone. **Suspected false flaky flags**; they moved no kill in bytes (each mutant had
other killers) but cost flask 2.

#### Bugs and findings (this run changed no tool code; 1–3 and the tie are fixed since, see "Re-timed with the release fixes" below)

1. **The kill confirmation doubles the mutation wall** (A/B above: 2.0× wall, 1.9× CPU on flask; every
   repo 1.5–2.6× at comparable load). Its design note counts one run per kill; on these suites that
   is the same order as the mutant runs themselves. *(Re-timed below: on flask and bytes most of the
   doubling was `confirmTimeouts` running each hanging mutant a second time with the same 300 s
   timeout, which the A/B above did not separate from the kill confirmation.)*
2. **Suspected false "flaky" / "worker-unstable" flags** (flask 2, bytes 5 per run; ripgrep none in the
   lane, 1 under mirrors and 15 under schemata in the engine runs):
   tests that pass alone, every time, fail in the confirmation's runs. Under schemata on ripgrep the
   cause is bug 3; on bytes and flask (mirrors) it is not known. On flask it costs two real kills.
   *(Causes found, below: flask's two tests failed in every worker's canary because of the workers'
   PYTHONPATH; bytes' were killers of mutants with undefined behaviour.)*
3. **Schemata, Rust: a package whose build script has no `rerun-if-*` is rebuilt for every mutant**,
   because `.coderefinery/work` sits inside the package dir and is neither tracked nor ignored by git
   (cargo's file list). A `.coderefinery/.gitignore` holding `*` would likely keep it out of cargo's
   fingerprint (not tried).
4. **Impact on Jest narrows by file only**: 185 selected tests ran as 366 (ts-pattern).
5. lane.sh's 45-minute mutation box no longer fit fzf (59.6 min); the default is now 120 min. A run
   killed by the box stores no mutants, and the impact step then runs against none.

#### Notes / next

* Total runtime 16:21–22:58 UTC (6 h 37 min): the lane (with the lost fzf attempt), ripgrep, the two
  engine comparisons, the A/B, the reruns, hand checks.
* Superseded in part by the re-timing below: `bench/results/tests-elimination.json` now holds it,
  and this run's file is kept as `bench/results/tests-elimination-2026-12-05-v0.2.0.json`
  (`compared_to["2026-12-05-v0.2.0"]`).
* Numbers the site and docs/product-direction.md quote that changed: the mutation walls (§12.1
  table) roughly doubled; the impact range is now 0.7–4.5% over **six** repos with ripgrep at 3.2%
  (was 0.7–4.6% over five, ripgrep 100.2%); flask's impact run 5.4 s of 756.3 s (was 2.7 of 370.3 s);
  flask 229 / 74 kills (was 231 / 72) and 85.2% offenders (84.8%); pooled offenders 90.7% (90.6%) over
  2301 in scope (2307); 2018 mutants in 141.2 min (69.2). Unchanged: per-repo median offenders
  88.15%, false positives 6 / 34 (17.6%) and 11 / 41 (26.8%).

#### Re-timed with the release fixes (2026-12-06, `fix/release-v0.2.0`)

* **Change under test:** the v0.2.0 release candidate plus five fixes (commits on `fix/release-v0.2.0`):
  the kill confirmation re-runs only the kills there is a reason to doubt (a killer's footprint does not
  run the site, or its only killer has a flaky row in the store or is unknown to the results), after a
  repeat of the canary beside it (`mutants.canary-repeats`, default 1; the killers' unmutated run in each
  worker stays); a kill that does not happen again costs that killer that kill only, and a test is flaky
  only when it fails on unmutated code; Python workers no longer put a namespace subpackage
  (`src/flask/sansio`) on `PYTHONPATH`; a `<timeout>` kill runs again only when its timeout can be raised;
  a mutants run writes nothing inside the project (the schemata engine's copy, target dir, results and the
  sessions file live in a scratch dir in the system temp); ties between equivalent tests go to the smaller
  id unless one duration is clearly shorter (> 2× and > 50 ms).
* **Run:** 2026-12-06 15:11–16:45 UTC on the same shared M4, `make build`-equivalent binary of
  `fix/release-v0.2.0` at `844b734` (its stamp still reads `767daac…+dirty`: the enclosing checkout).
  The same clones were fetched again at the pinned SHAs (`bench/run.sh tests-fetch tests-deps`, `cargo
  fetch` for ripgrep; bytes' dependencies resolved again). `lane.sh flask bytes fzf` with `PAIRS=0`,
  then `NEXTEST_TEST_THREADS=1 engine.sh ripgrep`, then two A/Bs (below). Raw data:
  `.local/bench-tests/runs-v0.2.0-fix/`. Load (1-minute, every 30 s until 16:38, 344 samples): 3.6–42.0, median 9.1;
  per step median (max): flask 5.1 (6.4), bytes 32.2 (42.0, its own nextest runs), fzf 11.6 (19.5), the
  engine comparison 9.3 (16.8), flask's A/B 4.6 (7.0); fzf's A/B started at 3.3 and 9.4.
* **Not re-measured, from the v0.2.0 run above (`767daac`):** commons-cli, ts-pattern and ripgrep (their
  lanes: mutation walls, impact demos, refine), every repo's footprint-overhead pairs, and fzf's engine
  comparison. Their walls still carry v0.2.0's extra confirmation runs; their kill matrices were already
  the final run's.

**Mutation step (`measure --per-test --mutants=all <sample> <call>`, from an empty store):**

| repo | final (`b93f2ed`) | v0.2.0 (`767daac`) | fixed | fixed vs final | kills (final → v0.2.0 → fixed) | left out as flaky / worker-unstable |
|---|---:|---:|---:|---:|---|---|
| flask | 370.3 s (load 3.6) | 756.3 s / 1806 s CPU (3.1) | **389.5 s** / 1025 s CPU (3.8) | +5.2% | 231 / 72 → 229 / 74 → **231 / 72** | 0 → 2 → **0** |
| bytes | 553.4 s (9.1) | 1095.0 s / 1795 s CPU (9.1) | **588.7 s** / 1385 s CPU (8.1) | +6.4% | 89 / 18 (all three) | 0 → 5 → **0** |
| fzf | 1683.4 s (7.7) | 3576.1 s / 8007 s CPU (5.7) | **2169.4 s** / 8110 s CPU (5.5) | +28.9% | 835 / 261 (all three) | 2 → 2 → 2 (as in every run) |

What doubled the walls: an A/B with the fixed binary on flask, `mutants.confirm-kills` off then on, back
to back from an empty store: **380.5 s / 1004 s CPU vs 390.2 s / 1029 s CPU, +2.5%** (load 5.6 / 3.8):
the kill confirmation now costs 2.5% of the run (target: under 15%), and the confirmation-off run is the
final binary's 370 s. Most of v0.2.0's doubling on flask and bytes was not the kill re-runs but
`confirmTimeouts`: both repos have two mutants that hang, and with `--min-timeout 300` the confirmation
ran each again with the same 300 s timeout (raised = max(300 s, 10 × the median mutant run of a few
seconds)), a second 300 s round per run. It now confirms a `<timeout>` kill only when it can raise the
timeout. On fzf an A/B on `src/tokenizer.go src/merger.go src/history.go` (169 sites run), off then on:
230.8 s vs 212.3 s (load 3.3 / 9.4), within noise; fzf's remaining +29% against the final run is not the
kill confirmation and is not explained (its load during the step was ~12, against ~8 then).

**False flaky flags.** None left on flask or bytes. flask's `test_help_echo_loading_error` and
`test_no_command_echo_loading_error` were worker-unstable, not flaky: they failed in every worker's canary
(`ImportError: attempted relative import with no known parent package`) because the workers'
`PYTHONPATH` held `src/flask/sansio`, a namespace subpackage (no `__init__.py`) that the Python import
roots took for a root of its own; its `app.py` became a top-level `app`, which flask's CLI imports when it
looks for an app. With the fix both kill their `cli.py` `err=True → False` mutants again (231 / 72).
bytes' flags (5 per run, a different set each time) were made by the re-run of a kill with its killers
only: the killed mutants were `src/bytes.rs:998`'s pointer-tag flips (`ptr as usize & 0x1 == 0` → `!=`,
`0` → `1`), undefined behaviour in unsafe code that crashes a random subset of their 25 killers
(SIGSEGV, SIGABRT, SIGTRAP in the re-run's output), so whichever killer passed that time was called
flaky and lost every kill. A kill that does not happen twice now costs that kill only (none happened in
this bytes run). flask's lane run and its A/B "on" run each note `1 kill(s) not confirmed`: one doubted
kill whose killer passed when the mutant ran again, which leaves the verdicts the final run's.

**Impact demo** (same change and command as above; flask, bytes and fzf re-run): flask 4.1 s of 389.5 s
(**1.1%**), bytes 33.5 s of 588.7 s (**5.7%**: the full run got cheaper, the impact run did not), fzf
21.9 s of 2169.4 s (**1.0%**), with the same tests and mutants selected and carried as in the v0.2.0 run.
With the three not re-run (commons-cli 4.5%, ts-pattern 3.0%, ripgrep 3.2%) the range is **1.0–5.7%**.

**Engine comparison, ripgrep** (`engine.sh`, glob.rs, 117 of 121 sites run, serialized, same method):

| engine | v0.2.0: wall / CPU / peak disk / cargo builds | fixed: wall (load) | CPU | peak disk | builds | verdicts |
|---|---|---:|---:|---:|---|---|
| mirrors | 799.1 s / 3962 s / 1315 MB / 215 (3394 rustc runs) | **568.3 s** (8.1) | 2520 s | 1315 MB | 122 cargo builds (1999 rustc runs) | 99 / 18; 4 |
| schemata | 661.1 s / 2265 s / 869 MB / 208 (1049 rustc runs) | **394.0 s** (9.4) | 977 s | 860 MB | **17 cargo builds** (344 rustc runs): 2 instrumented + 15 fallback runs | 99 / 18; 4 |

Schemata now takes 31% less wall and 61% less CPU than mirrors (v0.2.0: 17% and 43%): the instrumented
build is built once (2 builds: one compile round demoted a switch) and each fallback site once; the
`rg` binary is no longer rebuilt for every mutant, because nothing the run writes is in the package dir.
Mirrors got faster too (799 → 568 s): their kills are no longer all re-run, each re-run a Rust rebuild.
Parity: **0 outcome differences**; 3 killer-set differences, all ripgrep `integration` tests that
schemata credits and mirrors does not (`f2288_context_partial_override` at glob.rs:369,
`f1842_field_context_separator` at :446, `regression::r1163` at :522): tests that run the `rg` binary as
a subprocess, with no footprint, on a site that other tests kill too. Both engines left out
`integration::feature::f1414_no_require_git` as worker-unstable, as in v0.2.0; schemata no longer flags
any test flaky (v0.2.0: 14). After both runs: no `work/mutants`, no `work/workers`, an empty temp dir, a
clean `git status`, no process left. fzf's comparison is not re-measured (v0.2.0's figures above stand).

**False positives, re-checked** (`check_examples.py`): every example as before, except the two bytes ties,
which the new rule decides by id: the allocator copies are back to the final run's direction (the
`test_bytes_vec_alloc.rs` copy shadowed by the `test_bytes.rs` one, finding `e471fd12`), and the per-type
`get_u8` tests now go to `box_bytes::get_u8` (`bytes::get_u8` shadowed by it, `ca1bfd17`); same verdicts.
commons-cli's `testBuilderGet` / `testBuilderBuild` tie is not re-judged (no re-run). **6 of 34 (17.6%)
and 11 of 41 (26.8%)**, unchanged.

**Pooled** (flask, bytes and fzf re-run; the others from v0.2.0): 2307 tests in scope (v0.2.0 2301: the 7
left out are back), **90.6% offenders** (90.7%), per-repo median offenders 88.15%, median shadowed
82.35%; flask 85.0% offenders, 419 shadowed (418: one tie now goes to the smaller id); bytes and fzf as in
the final run. Mutation: the same 2018 mutants in 103.2 min (v0.2.0 141.2, final 69.2), of which 50.7 min
are the three repos not re-timed with v0.2.0's extra confirmation runs (their final-run walls: 25.7 min).
