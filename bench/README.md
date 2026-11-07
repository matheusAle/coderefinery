# coderefinery benchmarks

Times `coderefinery` against Uncle Bob's Python originals (crapper, dryer, mutator)
on pinned open-source repos: wall time, CPU time (user+sys), peak memory (max
RSS), and whether the outputs still match. Results and analysis:
[RESULTS.md](RESULTS.md).

Everything stays inside `/Users/matheusale/workspaces/ub-mode`: repos are
cloned under `.local/bench/repos`, work copies live in `.local/bench/work`,
results in `.local/bench/results/<name>` (all gitignored), and every script
sources `harness/env.sh`.

```
bench/
  repos.txt        corpus: name, URL, pinned SHA, language, size class, sparse subtree
  fetch.sh         shallow, pinned clones (partial + sparse for giant repos)
  run.sh           matrix driver (phases below)
  cmd/bench/       stdlib-only Go runner: run / report / parity / count
  RESULTS.md       the write-up of the last full run
```

## Rerun

Prerequisites: the upstream tools and their venvs (`harness/fetch-upstream.sh`
if `upstream/` is missing) and `fixtures/setup.sh` (for the mutate-full phase).

```bash
cd /Users/matheusale/workspaces/ub-mode
OUT=.local/bench/results/$(date +%Y%m%d) bench/run.sh          # everything (about 1.5 h on an M4, dominated by dry)
bench/run.sh build crap report                                  # one workload into .local/bench/results/latest
REPOS="flask fzf" RUNS=5 bench/run.sh crap dry parity report    # a subset
PROFILE_CASE="dry typescript" bench/run.sh profile              # CPU + heap profile of coderefinery
```

Phases, in default order: `fetch build env help crap dry mutate-scan
mutate-full cover parity report` (plus `profile`, not in the default set).
Each timing phase appends to `$OUT/results.jsonl`; rerunning a case appends a
new batch and the report keeps the latest batch per case.

| phase | what is timed |
|---|---|
| `help` | `--help` of each tool (startup cost), 2 warm-up + 10 runs |
| `crap` | `crap --no-coverage`: discovery, parsing, complexity, report. No test suite |
| `dry` | `dry` with default flags |
| `mutate-scan` | `mutate --scan`: site discovery and naming, no test runs |
| `mutate-full` | full `mutate --no-coverage` on `fixtures/python` and `fixtures/go`: the tool's overhead around the fixtures' own tests |
| `cover` | `crap --use-existing-coverage` on fzf with a Go profile produced once, untimed |

Knobs (environment variables): `RUNS=3`, `WARMUP=1`, `TIMEOUT=30m`,
`SLOW=120s` (a warm-up slower than this becomes the single measured run),
`MAX_LOAD=4` / `LOAD_WAIT=3m` (wait for the 1-minute load average before
each run, then run anyway and record it), `REPOS`, `IMPLS`, `OUT`,
`CODEREFINERY_SRC=worktree` (benchmark the working tree instead of a `git archive`
of `HEAD`).

Outputs in `$OUT`: `results.jsonl` (one line per run), `parity.jsonl`,
`summary.md`, `summary.csv`, `env.txt`, `counts.jsonl`, and
`out/<workload>/<repo>/{upstream,coderefinery}.{stdout,stderr,root,metricsdir,metrics.<stamp>/}`
from the last run of each case.

## How a run is measured

`bench run` starts the command in its own process group, waits for it with
`wait4` (Go's `ProcessState.SysUsage()`), and records:

* **wall**: `time.Now` around start/wait.
* **CPU**: `ru_utime + ru_stime` from the child's rusage. On macOS and Linux
  this includes every descendant the child waited for (pytest, `go test` in
  mutate-full), so it is the CPU of the whole process tree. Orphaned
  grandchildren that are never waited for are not counted. The runner's own
  `RUSAGE_CHILDREN` delta is recorded as `children_cpu_s` as a cross-check.
* **max RSS**: `ru_maxrss`, bytes on macOS and KiB on Linux, normalised to
  bytes. This is the peak of the **single largest process** in the tree, not
  a sum: rusage merges children with `max`, not `+`. For single-process
  workloads (everything except mutate-full) that is exactly the tool's peak.
  For mutate-full it is the largest of mutator/coderefinery and the test processes.
* **load**: 1- and 5-minute load average just before the run.

Each case gets a warm-up run that is recorded but excluded from the stats
(it warms the OS page cache and Python's `__pycache__`), then `RUNS`
measured runs; the report shows the median and min–max. Inputs are restored
before every run (untimed), and nothing is deleted by a variable path:

* crap, dry, mutate-scan run in a persistent per-implementation APFS clone
  (`.local/bench/work/<impl>/<repo>`). The `-pre` step removes exactly the
  files those tools write, `.metrics/crap.edn` and `.metrics/dry.edn`, with a
  non-recursive `rm -f` (mutate `--scan` writes nothing), so snapshots never
  carry over.
* mutate-full uses `bench run -fresh fixtures/<fx>`: the runner clones the
  pristine fixture into `.local/bench/runs/<batch>/run-<n>/<fx>` before every
  run. The runner never deletes anything. `run.sh` clears
  `.local/bench/runs` with one literal `rm -rf` at the start of the phase.
* The last run's `.metrics` is copied to a new
  `out/<workload>/<repo>/<impl>.metrics.<stamp>/` per batch, and
  `<impl>.metricsdir` points at it.
* The only recursive deletes in `bench/` are literal paths under
  `.local/bench/` (`work`, `src`, `runs`, `cover/fzf`, `profile/src`,
  `profile/work`), run after `cd` to the repo root. `fetch.sh` updates
  existing checkouts in place.

Each implementation runs on its own copy, upstream first, then coderefinery, never
at the same time. The load wait happens once per case (`-wait-each` makes it
wait before every run).

## Parity

`bench parity` compares upstream and coderefinery output of the last run of each
case: stdout and every file under `.metrics/`, byte for byte after masking
each side's root path as `<ROOT>`. A mismatch also reports a line-level
match rate (multiset intersection / longer side) and the first differing
lines. mutator's `:tested-at` timestamp is masked (as the harness does;
`-keep-tested-at` turns that off). The fixture parity gate with structural EDN
comparison remains `harness/run.sh`.

## Test elimination (test gates on real repos)

A separate, manual benchmark of `coderefinery test --footprints`,
`mutate --attribute`, `tests` and `dry --tests`. Write-up: docs/benchmarks.md,
History "2026-11-07: Test elimination"; numbers for the website:
`bench/results/tests-elimination.json`. Repos are the `#tests` lines of
`repos.txt` (commented, so `fetch.sh`/`run.sh` ignore them). Everything lives
in `.local/bench-tests/` (gitignored): `repos/` (clones), `runs/<repo>/`
(stdout/stderr of every step, `test-timing.txt`, `mutate.timing`,
`summary.json`), `bin/` (the binary measured), `scripts/`.

```bash
cd /Users/matheusale/workspaces/ub-mode && make build
# env: harness/env.sh plus Java 21, Maven repo, Rust 1.99.1 with CARGO_HOME in .local
cat > .local/bench-tests/env.sh <<'ENV'
source /Users/matheusale/workspaces/ub-mode/harness/env.sh
BT="$REPO_LOCAL/bench-tests"; export BT; CR="$BT/bin/coderefinery"; export CR
export ASDF_JAVA_VERSION=temurin-21.0.13+9.0.LTS JAVA_HOME="$HOME/.asdf/installs/java/temurin-21.0.13+9.0.LTS"
export MAVEN_OPTS="-Dmaven.repo.local=$REPO_LOCAL/m2"
export ASDF_RUST_VERSION=1.99.1 RUSTUP_HOME="$HOME/.asdf/installs/rust/1.99.1" CARGO_HOME="$REPO_LOCAL/cargo-home"
PATH="$JAVA_HOME/bin:$REPO_LOCAL/tools/maven/bin:$HOME/.asdf/installs/rust/1.99.1/bin:$PATH"; export PATH
ENV
source .local/bench-tests/env.sh && mkdir -p "$BT/bin" && cp bin/coderefinery "$BT/bin/"
# clone: same shallow pinned fetch as fetch.sh
grep '^#tests ' bench/repos.txt | while read -r _ name url sha _; do
  mkdir -p "$BT/repos/$name" && git -C "$BT/repos/$name" init -q
  git -C "$BT/repos/$name" remote add origin "$url" 2>/dev/null
  git -C "$BT/repos/$name" fetch -q --depth 1 origin "$sha" && git -C "$BT/repos/$name" checkout -q -f FETCH_HEAD
done
# dependencies (inside each clone)
(cd "$BT/repos/flask" && python3.12 -m venv .venv && .venv/bin/pip install -e . asgiref pytest python-dotenv pytest-cov coverage)
(cd "$BT/repos/ts-pattern" && npm ci --ignore-scripts && npm install --no-save --ignore-scripts jest-junit)
(cd "$BT/repos/fzf" && go mod download)
(cd "$BT/repos/bytes" && cargo fetch)
```

Per repo, from its clone (`cd "$BT/repos/<name>"`); `<filter>` is `src` for
flask and ts-pattern, `src/main` for commons-cli (two `.js` files under
`src/site` otherwise make `test` exit 1), nothing for fzf and bytes;
commons-cli also needs `export MAVEN_ARGS='-P!jacoco'` (commons-parent's own
JaCoCo agent clashes with coderefinery's):

```bash
$CR test --root . <filter>; $CR test --footprints --root . <filter>   # time both, back to back, note the load
$CR dry --tests --threshold 0.8 --root .
$CR mutate --attribute --mutate-all --min-timeout 300 --max-workers 3 --root . <sample files>   # Go: add --fix-go-coverage
$CR tests --root . ; $CR tests --group --root .
```

The sample files are the last column of the `#tests` lines. Time-box mutate
(30–45 min a repo on a quiet machine); if you stop it, only the files it
finished count (each file's `.metrics/mutate/**.edn` is written when the file
is done). Do not pass `--use-existing-coverage` after `test`: mutate reads
crap's coverage paths, not `.metrics/tests/`. On a loaded machine lower
`--min-timeout` (fzf: 30 s, 6 workers) or looping mutants hold workers for
minutes. Then `python3 .local/bench-tests/scripts/summarize.py <name>...` and
`python3 .local/bench-tests/scripts/assemble.py <UTC timestamp>` rebuild the
JSON (the scripts are not tracked; `summarize.py` documents the scope rules
and the flask adjustment, and checks its covering set against the tool's).
