#!/usr/bin/env bash
# Benchmark matrix: coderefinery (measure / assay / refine) vs the upstream Python tools
# (crapper, dryer, mutator), plus the test-elimination workflow on the #tests repos.
#
#   bench/run.sh [phase ...]   default: fetch build env help assay-crap assay-dry measure-mutants assay-cover parity report
#
# Phases (workload labels in results.jsonl in brackets; upstream counterpart after "vs")
#   fetch            clone the pinned repos (bench/fetch.sh) and make one work copy per implementation
#   build            build bench, the oracle, and a pinned coderefinery snapshot (git HEAD of the root
#                    Go module, or CODEREFINERY_SRC=worktree)
#   env              record machine / toolchain info
#   help             startup [help]: `assay --help` vs `crapper --help` and `dryer --help`,
#                    `measure --help` vs `mutator --help`
#   assay-crap       [assay-crap] `assay --only crap`, no store (CC only) vs `crapper --no-coverage`
#   assay-dry        [assay-dry] `assay --only dry` vs `dryer --threshold 0.8`
#   measure-mutants  [measure-mutants] `measure --no-coverage --mutants=all --include-uncovered`
#                    vs `mutator --no-coverage`, on fixtures/python and fixtures/go (fresh copy per run)
#   assay-cover      [assay-cover] fzf: `measure --suite test -- sh -c <ingest a Go profile and go test -json
#                    made once, untimed>` + `assay --only crap` vs `crapper --use-existing-coverage`
#   measure-plan     [measure-plan] `measure --mutants=all --plan` vs `mutator --scan`. NOT in the
#                    default set: --plan does not enumerate mutant sites yet, so it is not the same work
#   parity           value parity of every case: harness/cmd/oracle -pair projects upstream's .metrics
#                    and coderefinery's `export --json` (CRAP rows, duplicate pairs, mutant outcomes)
#   report           results.jsonl + parity.jsonl -> summary.md + summary.csv
#   profile          CPU + heap profile of coderefinery on PROFILE_CASE (default "assay-dry typescript")
#   tests-fetch      clone the #tests repos of repos.txt into .local/bench-tests/repos (bench/fetch.sh --tests)
#   tests-deps       install each #tests repo's test dependencies inside its clone (venv, npm, go, cargo)
#   tests            the test-elimination workflow on the #tests repos (coderefinery only):
#                    [tests-measure] measure, [tests-per-test] measure --per-test (both timed, fresh store),
#                    [tests-mutants] measure --per-test --mutants=all <sample> (once, fresh store),
#                    [tests-refine*] refine / refine --group / refine --only dups (--json, timed),
#                    then bench tests -> tests-summary.json + summary-tests.md
#
# Knobs (environment)
#   RUNS=3 WARMUP=1       measured runs and warm-up runs per case
#   TIMEOUT=30m           per-run timeout (process group killed; reported as "> timeout")
#   SLOW=120s             if the warm-up takes longer, it becomes the single measured run
#   MAX_LOAD=4            wait (up to LOAD_WAIT=3m) for the 1-min load average to drop below this
#   REPOS="django ..."    subset of bench/repos.txt names (default: all)
#   IMPLS="upstream coderefinery"
#   OUT=.local/bench/results/<name>   results directory (default: .local/bench/results/latest)
#   TESTS_REPOS="flask ..."           subset of the #tests names (default: all)
#   TESTS_SAMPLE=a.py,b.py            replace the sample column (files to mutate) for every TESTS_REPOS
#   TESTS_SCOPE=all|stem,...          replace the scope column (test files counted for zero-kill/shadowed)
#   TESTS_MUTANT_ARGS="--min-timeout 300 --max-workers 3"   extra measure flags of the mutants step
#   TESTS_MUTANTS_TIMEOUT=60m         time box of the mutants step (a killed run stores no mutants)
#   TESTS_MUTANTS=1                   0 skips the mutants step (refine then judges what is stored)
#   TESTS_PATHS=src                   measure positionals of the plain and per-test steps (default per repo:
#                                     flask "src", else the whole repo; see tests_paths); with calls they
#                                     narrow only mutation sites (design-monorepo §4.1)
set -euo pipefail
REPO_ROOT="${REPO_ROOT:-/Users/matheusale/workspaces/ub-mode}"
# shellcheck disable=SC1091
source "$REPO_ROOT/harness/env.sh"

# Recursive deletes below use literal paths relative to the repo root, or to
# a project directory after `cd` into it.
cd "$REPO_ROOT"
BENCH_LOCAL="$REPO_LOCAL/bench"
BT="$REPO_LOCAL/bench-tests"
export GOTMPDIR="$REPO_LOCAL/tmp"   # go build scratch stays inside the repo too
mkdir -p "$GOTMPDIR"
BIN="$BENCH_LOCAL/bin"
CR="$BIN/coderefinery"
WORK="$BENCH_LOCAL/work"
OUT="${OUT:-$BENCH_LOCAL/results/latest}"
RUNS="${RUNS:-3}"
WARMUP="${WARMUP:-1}"
TIMEOUT="${TIMEOUT:-30m}"
SLOW="${SLOW:-120s}"
MAX_LOAD="${MAX_LOAD:-4}"
LOAD_WAIT="${LOAD_WAIT:-3m}"
IMPLS="${IMPLS:-upstream coderefinery}"
ALL_REPOS=$(grep -v '^\s*#' "$REPO_ROOT/bench/repos.txt" | awk 'NF {print $1}' | tr '\n' ' ')
REPOS="${REPOS:-$ALL_REPOS}"
ALL_TESTS_REPOS=$(awk '$1 == "#tests" {print $2}' "$REPO_ROOT/bench/repos.txt" | tr '\n' ' ')
TESTS_REPOS="${TESTS_REPOS:-$ALL_TESTS_REPOS}"
TESTS_MUTANT_ARGS="${TESTS_MUTANT_ARGS:---min-timeout 300 --max-workers 3}"
TESTS_MUTANTS_TIMEOUT="${TESTS_MUTANTS_TIMEOUT:-60m}"
TESTS_MUTANTS="${TESTS_MUTANTS:-1}"
PROFILE_CASE="${PROFILE_CASE:-assay-dry typescript}"
# The root Go module's files: what the coderefinery snapshots are built from.
MODULE_PATHS="go.mod go.sum cmd internal tools testdata"
# CRAP rows as crapper reports them: every function (thresholds.crap=1, so
# each one is a finding the export carries) and no React split.
CRAP_SETS="--set thresholds.crap=1 --set react.split=false"
mkdir -p "$OUT/out" "$BIN" "$WORK"

log() { printf '\n== %s\n' "$*" >&2; }

# repo_call NAME: sets CALL, the measure call of a repo or fixture (bench/calls.txt): its
# --project, --suite and the command after --. Every measure names its suite and command.
repo_call() {
  local line words
  line=$(awk -v n="$1" '$1 == n {$1 = ""; print substr($0, 2)}' "$REPO_ROOT/bench/calls.txt")
  [ -n "$line" ] || { echo "no measure call for $1 in bench/calls.txt" >&2; return 1; }
  read -r -a words <<< "$line"
  CALL=(--project "${words[0]}" --suite "${words[1]}" -- "${words[@]:2}")
}

# workload_argv WORKLOAD IMPL [NAME]: sets ARGV to the workload's command for the implementation;
# NAME (bench/calls.txt) names the call of the measure workloads.
# shellcheck disable=SC2206 # CRAP_SETS is a word list
workload_argv() {
  case "$1:$2" in
    measure-plan:coderefinery | measure-mutants:coderefinery) repo_call "$3" ;;
  esac
  case "$1:$2" in
    help-crapper:upstream) ARGV=("$UPSTREAM/crapper/crapper" --help) ;;
    help-dryer:upstream) ARGV=("$UPSTREAM/dryer/dryer" --help) ;;
    help-mutator:upstream) ARGV=("$UPSTREAM/mutator/mutator" --help) ;;
    help-crapper:coderefinery | help-dryer:coderefinery) ARGV=("$CR" assay --help) ;;
    help-mutator:coderefinery) ARGV=("$CR" measure --help) ;;
    assay-crap:upstream) ARGV=("$UPSTREAM/crapper/crapper" --no-coverage) ;;
    assay-crap:coderefinery) ARGV=("$CR" assay --only crap --report-only $CRAP_SETS) ;;
    assay-dry:upstream) ARGV=("$UPSTREAM/dryer/dryer" --threshold 0.8) ;;
    assay-dry:coderefinery) ARGV=("$CR" assay --only dry --report-only --set thresholds.dry=0.8) ;;
    measure-plan:upstream) ARGV=("$UPSTREAM/mutator/mutator" --scan) ;;
    measure-plan:coderefinery) ARGV=("$CR" measure --mutants=all --plan "${CALL[@]}") ;;
    measure-mutants:upstream) ARGV=("$UPSTREAM/mutator/mutator" --no-coverage) ;;
    measure-mutants:coderefinery) ARGV=("$CR" measure --no-coverage --mutants=all --include-uncovered "${CALL[@]}") ;;
    assay-cover:upstream) ARGV=("$UPSTREAM/crapper/crapper" --use-existing-coverage) ;;
    assay-cover:coderefinery) ARGV=(/bin/sh "$BENCH_LOCAL/cover/coderefinery-cover.sh") ;;
    *) echo "no command for $1 / $2" >&2; exit 2 ;;
  esac
}

# parity_tool WORKLOAD: the oracle's projection of the workload ("" = no value parity).
parity_tool() {
  case "$1" in
    assay-crap | assay-cover) echo crap ;;
    assay-dry) echo dry ;;
    measure-mutants) echo mutate ;;
  esac
}

# clean_outputs DIR: the untimed -pre step. Removes what the tools write in DIR:
# upstream's .metrics/crap.edn and .metrics/dry.edn (mutator --scan writes nothing),
# and coderefinery's store, so every run starts without one (measure would
# otherwise reuse a stored run whose inputs are unchanged). Non-recursive rm -f,
# plus rm -rf of literal relative paths after cd.
clean_outputs() {
  printf "cd '%s' && rm -f .metrics/crap.edn .metrics/dry.edn .coderefinery/coderefinery.db .coderefinery/coderefinery.db-wal .coderefinery/coderefinery.db-shm && rm -rf .coderefinery/work .coderefinery/history && { rmdir .metrics .coderefinery 2>/dev/null || true; }" "$1"
}

# bench_case WORKLOAD REPO IMPL DIR PRE [extra bench flags...] -- ARGV...
# DIR is the working directory, or the source of per-run clones when the
# extra flags contain -fresh DIR. After the runs, the last run's values are
# kept for the parity phase: upstream's .metrics (copied), coderefinery's
# store (export --json), each in a new file per batch (nothing is deleted).
bench_case() {
  local workload=$1 repo=$2 impl=$3 dir=$4 pre=$5
  shift 5
  local flags=()
  while [ "$1" != "--" ]; do flags+=("$1"); shift; done
  shift
  local o="$OUT/out/$workload/$repo"
  mkdir -p "$o"
  "$BIN/bench" run -workload "$workload" -repo "$repo" -impl "$impl" -dir "$dir" \
    -runs "$RUNS" -warmup "$WARMUP" -timeout "$TIMEOUT" -slow "$SLOW" \
    -max-load "$MAX_LOAD" -load-wait "$LOAD_WAIT" \
    -pre "$pre" -out "$OUT/results.jsonl" -stdout "$o/$impl.stdout" -stderr "$o/$impl.stderr" \
    -dir-out "$o/$impl.root" -exit-out "$o/$impl.exit" \
    ${flags[@]+"${flags[@]}"} -- "$@"
  [ -n "$(parity_tool "$workload")" ] || return 0
  local last stamp
  last=$(cat "$o/$impl.root")
  stamp=$(date -u +%Y%m%dT%H%M%S)-$$
  if [ "$impl" = upstream ]; then
    if [ -d "$last/.metrics" ]; then
      cp -R "$last/.metrics" "$o/upstream.metrics.$stamp"
    else
      mkdir -p "$o/upstream.metrics.$stamp"   # dryer writes nothing when no file is of its languages
    fi
    echo "$o/upstream.metrics.$stamp" > "$o/upstream.metricsdir"
  else
    if "$CR" --root "$last" export --json "$o/coderefinery.export.$stamp.json" 2>> "$o/coderefinery.stderr"; then
      echo "$o/coderefinery.export.$stamp.json" > "$o/coderefinery.exportfile"
    else
      : > "$o/coderefinery.exportfile"
    fi
  fi
}

phase_fetch() {
  log fetch
  # shellcheck disable=SC2086
  "$REPO_ROOT/bench/fetch.sh" $REPOS
  # fresh work copies of every repo: clear the whole (literal) work dir first
  rm -rf .local/bench/work
  for impl in upstream coderefinery; do
    mkdir -p "$WORK/$impl"
    for r in $ALL_REPOS; do
      [ -d "$BENCH_LOCAL/repos/$r" ] || continue
      cp -c -R "$BENCH_LOCAL/repos/$r" "$WORK/$impl/$r" 2>/dev/null || cp -R "$BENCH_LOCAL/repos/$r" "$WORK/$impl/$r"
    done
  done
}

phase_build() {
  log build
  (cd "$REPO_ROOT/bench" && go build -o "$BIN/bench" ./cmd/bench)
  # The oracle is the parity yardstick, not a measured binary: built from the working tree.
  (cd "$REPO_ROOT/harness" && go build -o "$BIN/oracle" ./cmd/oracle)
  if [ "${CODEREFINERY_SRC:-head}" = worktree ]; then
    (cd "$REPO_ROOT" && CGO_ENABLED=0 go build -trimpath -o "$CR" ./cmd/coderefinery)
    # shellcheck disable=SC2086 # MODULE_PATHS is a word list
    echo "worktree $(git -C "$REPO_ROOT" rev-parse HEAD) dirty=$(git -C "$REPO_ROOT" status --porcelain -- $MODULE_PATHS | wc -l | tr -d ' ')" > "$CR.version"
  else
    rm -rf .local/bench/src
    mkdir -p "$BENCH_LOCAL/src"
    # shellcheck disable=SC2086 # MODULE_PATHS is a word list
    git -C "$REPO_ROOT" archive HEAD $MODULE_PATHS | tar -x -C "$BENCH_LOCAL/src"
    (cd "$BENCH_LOCAL/src" && CGO_ENABLED=0 go build -trimpath -o "$CR" ./cmd/coderefinery)
    echo "head $(git -C "$REPO_ROOT" rev-parse HEAD)" > "$CR.version"
  fi
  cat "$CR.version"
}

phase_env() {
  log env
  {
    echo "date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
    echo "cpu: $(sysctl -n machdep.cpu.brand_string 2>/dev/null || grep -m1 'model name' /proc/cpuinfo | cut -d: -f2)"
    echo "cores: $(sysctl -n hw.ncpu 2>/dev/null || nproc) logical ($(sysctl -n hw.perflevel0.physicalcpu 2>/dev/null || echo ?) performance + $(sysctl -n hw.perflevel1.physicalcpu 2>/dev/null || echo ?) efficiency)"
    echo "ram: $(( $(sysctl -n hw.memsize 2>/dev/null || echo 0) / 1073741824 )) GiB"
    echo "os: $(sw_vers -productName 2>/dev/null) $(sw_vers -productVersion 2>/dev/null) ($(uname -srm))"
    echo "go: $(go version)"
    echo "python (upstream venvs): $("$UPSTREAM/crapper/.venv/bin/python" --version 2>&1)"
    echo "tree-sitter (upstream): $("$UPSTREAM/crapper/.venv/bin/python" -c 'import importlib.metadata as m; print(m.version("tree-sitter"), "/ language-pack", m.version("tree-sitter-language-pack"))' 2>&1)"
    echo "coderefinery: $(cat "$CR.version" 2>/dev/null) ($("$CR" version 2>&1 | head -1))"
    echo "upstream: crapper $(git -C "$UPSTREAM/crapper" rev-parse --short HEAD), dryer $(git -C "$UPSTREAM/dryer" rev-parse --short HEAD), mutator $(git -C "$UPSTREAM/mutator" rev-parse --short HEAD)"
    echo "load (start): $(sysctl -n vm.loadavg 2>/dev/null || cat /proc/loadavg)"
    echo "top CPU processes (start):"
    (ps -Aceo pcpu,rss,comm -r || true) | sed -n '1,8s/^/  /p'
  } | tee "$OUT/env.txt"
  for r in $REPOS; do
    [ -d "$BENCH_LOCAL/repos/$r" ] && "$BIN/bench" count -json -name "$r" -root "$BENCH_LOCAL/repos/$r"
  done > "$OUT/counts.jsonl"
}

phase_help() {
  log "help (startup)"
  for tool in crapper dryer mutator; do
    for impl in $IMPLS; do
      workload_argv "help-$tool" "$impl"
      RUNS=10 WARMUP=2 SLOW=0 bench_case help "$tool" "$impl" "$WORK" "" -- "${ARGV[@]}"
    done
  done
}

repo_case() { # WORKLOAD: runs the workload on every repo, every impl, from a clean directory
  local workload=$1
  for r in $REPOS; do
    for impl in $IMPLS; do
      local d="$WORK/$impl/$r"
      [ -d "$d" ] || { echo "no work copy $d (run the fetch phase)" >&2; continue; }
      workload_argv "$workload" "$impl" "$r"
      bench_case "$workload" "$r" "$impl" "$d" "$(clean_outputs "$d")" -- "${ARGV[@]}"
    done
  done
}

phase_assay_crap() { log "assay --only crap (no store) vs crapper --no-coverage"; repo_case assay-crap; }
phase_assay_dry() { log "assay --only dry vs dryer --threshold 0.8"; repo_case assay-dry; }
phase_measure_plan() {
  log "measure --mutants=all --plan vs mutator --scan"
  echo "note: measure --plan does not enumerate mutant sites yet; this times the plan, not a site scan" >&2
  repo_case measure-plan
}

phase_measure_mutants() {
  log "measure --mutants (no coverage, every site) vs mutator --no-coverage, on fixtures"
  # The runner clones the pristine fixture into .local/bench/runs/<batch>/run-<n>/<fixture> before
  # every run (-fresh): no .metrics snapshot, no store, so nothing carries over.
  # Those clones are cleared here, by literal path.
  rm -rf .local/bench/runs
  for fx in python go; do
    for impl in $IMPLS; do
      workload_argv measure-mutants "$impl" "fixture:$fx"
      bench_case measure-mutants "$fx" "$impl" "$REPO_ROOT/fixtures/$fx" "" -fresh "$REPO_ROOT/fixtures/$fx" -- "${ARGV[@]}"
    done
  done
}

phase_assay_cover() {
  log "measure (ingest an existing Go profile) + assay --only crap vs crapper --use-existing-coverage, on fzf"
  local c="$BENCH_LOCAL/cover" prof="$BENCH_LOCAL/cover/fzf.coverage.out" results="$BENCH_LOCAL/cover/fzf.test.json"
  if [ ! -s "$prof" ] || [ ! -s "$results" ]; then
    mkdir -p "$c"
    rm -rf .local/bench/cover/fzf
    cp -c -R "$BENCH_LOCAL/repos/fzf" "$c/fzf" 2>/dev/null || cp -R "$BENCH_LOCAL/repos/fzf" "$c/fzf"
    (cd "$c/fzf" && go test -json -count=1 -covermode=count -coverprofile="$prof" ./... > "$results" 2> "$c/fzf.test.log") ||
      echo "fzf go test failed (see cover/fzf.test.log); profile kept if written" >&2
  fi
  # coderefinery's side: measure stores the profile and the go test -json results through
  # an opaque call (the env contract; no test runs), then assay scores CRAP from the store.
  cat > "$c/coderefinery-cover.sh" <<SH
#!/bin/sh
set -e
"$CR" measure --suite test -- sh -c 'cp "$prof" "\$CODEREFINERY_COVERAGE_DIR/coverage.out" && cp "$results" "\$CODEREFINERY_RESULTS"'
exec "$CR" assay --only crap --report-only $CRAP_SETS
SH
  for impl in $IMPLS; do
    local d="$WORK/$impl/fzf"
    [ "$impl" = upstream ] && cp "$prof" "$d/coverage.out"
    workload_argv assay-cover "$impl"
    bench_case assay-cover fzf "$impl" "$d" "$(clean_outputs "$d")" -- "${ARGV[@]}"
    rm -f "$d/coverage.out"
  done
}

phase_parity() {
  log "parity (values: oracle -pair)"
  : > "$OUT/parity.jsonl"
  local o workload repo tool ma eb ex flags
  for o in "$OUT"/out/*/*; do
    [ -f "$o/upstream.metricsdir" ] && [ -f "$o/coderefinery.exportfile" ] || continue
    workload=$(basename "$(dirname "$o")"); repo=$(basename "$o")
    tool=$(parity_tool "$workload")
    [ -n "$tool" ] || continue
    ma=$(cat "$o/upstream.metricsdir"); eb=$(cat "$o/coderefinery.exportfile")
    ex=$(cat "$o/upstream.exit" 2>/dev/null || echo 0)
    flags=()
    [ "$tool" = mutate ] && flags=(-timeout-flakes)   # a timeout under load is not a value
    "$BIN/oracle" -pair -tool "$tool" -case "$workload/$repo" -metrics "$ma" -export "${eb:-/nonexistent}" \
      -upstream-exit "$ex" -jsonl "$OUT/parity.jsonl" ${flags[@]+"${flags[@]}"} || true
  done
}

phase_report() {
  log report
  "$BIN/bench" report -order help,assay-crap,assay-cover,assay-dry,measure-plan,measure-mutants \
    -in "$OUT/results.jsonl" -parity "$OUT/parity.jsonl" -md "$OUT/summary.md" -csv "$OUT/summary.csv"
  cat "$OUT/summary.md"
  if [ -d "$OUT/tests" ]; then
    "$BIN/bench" tests -dir "$OUT/tests" -repos "$REPO_ROOT/bench/repos.txt" -results "$OUT/results.jsonl" \
      -json "$OUT/tests-summary.json" -md "$OUT/summary-tests.md"
    cat "$OUT/summary-tests.md"
  fi
}

# ---- test elimination (#tests repos) -------------------------------------------------------

# tests_env: the toolchains of the #tests repos, inside the repo folder (defaults only; an
# environment that already sets them wins).
tests_env() {
  export ASDF_PYTHON_VERSION="${ASDF_PYTHON_VERSION:-3.12.3}"
  export ASDF_JAVA_VERSION="${ASDF_JAVA_VERSION:-temurin-21.0.13+9.0.LTS}"
  export JAVA_HOME="${JAVA_HOME:-$HOME/.asdf/installs/java/$ASDF_JAVA_VERSION}"
  export MAVEN_OPTS="${MAVEN_OPTS:--Dmaven.repo.local=$REPO_LOCAL/m2}"
  export ASDF_RUST_VERSION="${ASDF_RUST_VERSION:-1.99.1}"
  export RUSTUP_HOME="${RUSTUP_HOME:-$HOME/.asdf/installs/rust/$ASDF_RUST_VERSION}"
  export CARGO_HOME="${CARGO_HOME:-$REPO_LOCAL/cargo-home}"
  PATH="$JAVA_HOME/bin:$REPO_LOCAL/tools/maven/bin:$CARGO_HOME/bin:$HOME/.asdf/installs/rust/$ASDF_RUST_VERSION/bin:$PATH"
  export PATH
}

# tests_line NAME: sets T_SAMPLE (comma list) from the #tests line, or TESTS_SAMPLE.
tests_line() {
  T_SAMPLE=$(awk -v n="$1" '$1 == "#tests" && $2 == n {print $8}' "$REPO_ROOT/bench/repos.txt")
  [ -n "${TESTS_SAMPLE:-}" ] && T_SAMPLE=$TESTS_SAMPLE
  [ -n "$T_SAMPLE" ] || { echo "no #tests line for $1 in bench/repos.txt" >&2; return 1; }
}

# tests_paths NAME: sets T_PATHS, the positionals of the plain and per-test measure steps.
# flask: its examples/ are separate pytest projects that need their own installs (measure at
# the root measures them as modules and exits 2), so only src/ is measured, as in 2026-11-07.
tests_paths() {
  T_PATHS=()
  case "$1" in flask) T_PATHS=(src) ;; esac
  if [ -n "${TESTS_PATHS:-}" ]; then read -r -a T_PATHS <<< "$TESTS_PATHS"; fi
}

phase_tests_fetch() {
  log "tests-fetch"
  # shellcheck disable=SC2086
  "$REPO_ROOT/bench/fetch.sh" --tests $TESTS_REPOS
}

phase_tests_deps() {
  log "tests-deps"
  tests_env
  local name d
  for name in $TESTS_REPOS; do
    d="$BT/repos/$name"
    [ -d "$d" ] || { echo "$name: no clone (run tests-fetch)" >&2; continue; }
    echo "$name: dependencies" >&2
    case "$name" in
      flask) (cd "$d" && { [ -x .venv/bin/python ] || python3.12 -m venv .venv; } &&
        .venv/bin/pip install -q -e . asgiref pytest python-dotenv pytest-cov coverage) ;;
      ts-pattern) (cd "$d" && npm ci --ignore-scripts && npm install --no-save --ignore-scripts jest-junit) ;;
      fzf) (cd "$d" && go mod download) ;;
      bytes) (cd "$d" && cargo fetch) ;;
      commons-cli) (cd "$d" && mvn -q -B dependency:resolve) ;;
      *) echo "$name: no dependency recipe in run.sh (tests-deps); install by hand" >&2 ;;
    esac
  done
}

phase_tests() {
  log "tests (test elimination: measure, measure --per-test, --mutants, refine)"
  tests_env
  local name d t o
  for name in $TESTS_REPOS; do
    d="$BT/repos/$name"
    [ -d "$d" ] || { echo "$name: no clone (run tests-fetch and tests-deps)" >&2; continue; }
    tests_line "$name"
    t="$OUT/tests/$name"
    mkdir -p "$t"
    if [ -n "${TESTS_SAMPLE:-}" ]; then echo "$TESTS_SAMPLE" > "$t/sample.txt"; else rm -f "$t/sample.txt"; fi
    if [ -n "${TESTS_SCOPE:-}" ]; then echo "$TESTS_SCOPE" > "$t/scope.txt"; else rm -f "$t/scope.txt"; fi
    local pre
    pre=$(clean_outputs "$d")
    # 1-2. the suite, plain and with per-test footprints: each run from an empty store
    tests_paths "$name"
    repo_call "tests:$name"
    bench_case tests-measure "$name" coderefinery "$d" "$pre" -- "$CR" measure ${T_PATHS[@]+"${T_PATHS[@]}"} "${CALL[@]}"
    bench_case tests-per-test "$name" coderefinery "$d" "$pre" -- "$CR" measure --per-test ${T_PATHS[@]+"${T_PATHS[@]}"} "${CALL[@]}"
    # 3. the kill matrix of the sample, once, from an empty store (the per-test run included)
    if [ "$TESTS_MUTANTS" != 0 ]; then
      local sample=()
      IFS=, read -r -a sample <<< "$T_SAMPLE"
      # shellcheck disable=SC2086 # TESTS_MUTANT_ARGS is a word list
      RUNS=1 WARMUP=0 TIMEOUT="$TESTS_MUTANTS_TIMEOUT" bench_case tests-mutants "$name" coderefinery "$d" "$pre" -- \
        "$CR" measure --per-test --mutants=all $TESTS_MUTANT_ARGS "${sample[@]}" "${CALL[@]}"
    fi
    # 4. refine over that store (read-only for the layers; it stores its findings)
    for v in refine:refine refine-group:"refine --group" refine-dups:"refine --only dups"; do
      local label=${v%%:*} args
      read -r -a args <<< "${v#*:}"
      bench_case "tests-$label" "$name" coderefinery "$d" "" -- "$CR" --json "${args[@]}" --report-only
      o="$OUT/out/tests-$label/$name"
      cp "$o/coderefinery.stdout" "$t/$label.json"
    done
  done
  "$BIN/bench" tests -dir "$OUT/tests" -repos "$REPO_ROOT/bench/repos.txt" -results "$OUT/results.jsonl" \
    -json "$OUT/tests-summary.json" -md "$OUT/summary-tests.md"
  cat "$OUT/summary-tests.md"
}

phase_profile() {
  # A throwaway copy of the module with a pprof wrapper in cmd/coderefinery, built under .local (the repo is not touched).
  log "profile: coderefinery $PROFILE_CASE"
  local workload=${PROFILE_CASE%% *} repo=${PROFILE_CASE#* }
  local p="$BENCH_LOCAL/profile"
  rm -rf .local/bench/profile/src .local/bench/profile/work
  mkdir -p "$p/src"
  # shellcheck disable=SC2086 # MODULE_PATHS is a word list
  git -C "$REPO_ROOT" archive HEAD $MODULE_PATHS | tar -x -C "$p/src"
  local m="$p/src/cmd/coderefinery"
  # rename main() and wrap it
  perl -pi -e 's/^func main\(\) \{/func realMain() {/; s/os\.Exit\(/exitHook(/g' "$m/main.go"
  cat > "$m/zz_pprof.go" <<'GO'
package main

import (
	"bytes"
	"os"
	"runtime"
	"runtime/metrics"
	"runtime/pprof"
	"strconv"
	"sync"
	"time"
)

var (
	cpuFile  *os.File
	peakMu   sync.Mutex
	peakHeap uint64
	peakProf bytes.Buffer
	stopPeak = make(chan struct{})
)

// watchPeak snapshots the heap profile whenever live heap objects reach a new
// maximum (sampled every 100ms), so the inuse view shows the peak, not the exit.
func watchPeak() {
	s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-stopPeak:
			return
		case <-t.C:
			metrics.Read(s)
			if v := s[0].Value.Uint64(); v > peakHeap*11/10 {
				peakMu.Lock()
				peakHeap = v
				peakProf.Reset()
				pprof.Lookup("heap").WriteTo(&peakProf, 0)
				peakMu.Unlock()
			}
		}
	}
}

func stopProfiles() {
	close(stopPeak)
	if cpuFile != nil {
		pprof.StopCPUProfile()
		cpuFile.Close()
	}
	if p := os.Getenv("CODEREFINERY_MEMPROFILE"); p != "" {
		f, _ := os.Create(p)
		pprof.Lookup("allocs").WriteTo(f, 0)
		f.Close()
	}
	if p := os.Getenv("CODEREFINERY_HEAPPROFILE"); p != "" {
		peakMu.Lock()
		os.WriteFile(p, peakProf.Bytes(), 0o644)
		peakMu.Unlock()
		os.WriteFile(p+".peak", []byte(fmtMiB(peakHeap)), 0o644)
	}
}

func fmtMiB(b uint64) string {
	return strconv.FormatUint(b>>20, 10) + " MiB live heap objects at the peak sample\n"
}

func exitHook(code int) { stopProfiles(); os.Exit(code) }

func main() {
	runtime.MemProfileRate = 64 * 1024
	if p := os.Getenv("CODEREFINERY_CPUPROFILE"); p != "" {
		cpuFile, _ = os.Create(p)
		pprof.StartCPUProfile(cpuFile)
	}
	go watchPeak()
	realMain()
	stopProfiles()
}
GO
  (cd "$p/src" && CGO_ENABLED=0 go build -o "$p/coderefinery-pprof" ./cmd/coderefinery)
  local c="$p/$workload-$repo" d="$p/work/$repo"
  mkdir -p "$c" "$p/work"
  cp -c -R "$BENCH_LOCAL/repos/$repo" "$d" 2>/dev/null || cp -R "$BENCH_LOCAL/repos/$repo" "$d"
  workload_argv "$workload" coderefinery
  ARGV[0]="$p/coderefinery-pprof"   # same flags, profiled binary (the copy has no store)
  (cd "$d" && CODEREFINERY_CPUPROFILE="$c/cpu.pprof" CODEREFINERY_MEMPROFILE="$c/allocs.pprof" CODEREFINERY_HEAPPROFILE="$c/heap.pprof" \
    "${ARGV[@]}" > /dev/null) || true
  go tool pprof -top -nodecount=25 "$p/coderefinery-pprof" "$c/cpu.pprof" > "$c/cpu.top.txt" 2>/dev/null
  go tool pprof -top -cum -nodecount=40 "$p/coderefinery-pprof" "$c/cpu.pprof" > "$c/cpu.cum.txt" 2>/dev/null
  go tool pprof -top -sample_index=alloc_space -nodecount=25 "$p/coderefinery-pprof" "$c/allocs.pprof" > "$c/alloc_space.top.txt" 2>/dev/null
  go tool pprof -top -sample_index=inuse_space -nodecount=20 "$p/coderefinery-pprof" "$c/heap.pprof" > "$c/inuse.top.txt" 2>/dev/null
  head -35 "$c/cpu.top.txt"; head -30 "$c/alloc_space.top.txt"
}

phases=("$@")
[ ${#phases[@]} -eq 0 ] && phases=(fetch build env help assay-crap assay-dry measure-mutants assay-cover parity report)
for ph in "${phases[@]}"; do
  case "$ph" in
    fetch | build | env | help | parity | report | profile | tests) "phase_$ph" ;;
    assay-crap | assay-dry | assay-cover | measure-plan | measure-mutants | tests-fetch | tests-deps) "phase_${ph//-/_}" ;;
    *) echo "unknown phase: $ph" >&2; exit 2 ;;
  esac
done
