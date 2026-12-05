#!/usr/bin/env bash
# One lane of a test-elimination benchmark run: for each #tests repo given, in order, in its
# clone (.local/bench-tests/repos/<name>), coderefinery only:
#  1. bench/run.sh tests: measure, measure --per-test (RUNS each after WARMUP, empty store),
#     measure --per-test --mutants=all <sample> (once, empty store, TESTS_MUTANTS_TIMEOUT),
#     refine / refine --group / refine --only dups (--json --report-only), bench tests
#  2. --json assay --report-only over that store (timed once), export --json
#  3. impact demo: impact_change.py commits a behaviour-preserving one-function change, then
#     measure --per-test --mutants --base HEAD~1 --affected [--plan --verbose] <sample> <call>
#     (timed once; step 1's snapshot of the pinned sha is the baseline, design-monorepo §10),
#     refine, export; the clone is reset to the pinned sha after
#  4. a copy of the store (base + head snapshots) into <run>/<repo>/store/
#  5. pairs.py: the footprint overhead as back-to-back pairs (replaces the store)
# After each step, test processes a run left behind (PPID 1, under .coderefinery/work/workers)
# are listed in lane.log and killed by pid, so they never load the next step.
# Outputs: $TESTS_RUN/<repo>/ (results.jsonl, tests-summary.json, tests/<repo>/*.json, impact/, store/).
# Nothing is deleted through a variable path; the clone reset is `git reset --hard <pinned sha>`.
# usage: bench/scripts/tests-elimination/lane.sh repo...
#   env: RUNS (1) WARMUP (0) PAIRS (3) TESTS_MUTANTS_TIMEOUT (120m: fzf's sample took 60 min on v0.2.0) MAX_LOAD (10)
#        LOAD_WAIT (60s); ripgrep: NEXTEST_TEST_THREADS=1 (its ignore tests race in parallel)
set -uo pipefail
S=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=env.sh
source "$S/env.sh"
ROOT=$REPO_ROOT
BIN=$REPO_LOCAL/bench/bin
export MAX_LOAD=${MAX_LOAD:-10} LOAD_WAIT=${LOAD_WAIT:-60s} RUNS=${RUNS:-1} WARMUP=${WARMUP:-0}
export TESTS_MUTANTS_TIMEOUT=${TESTS_MUTANTS_TIMEOUT:-120m} TESTS_MUTANT_ARGS="--min-timeout 300 --max-workers 3"
PAIRS=${PAIRS:-3}

stamp() { echo "$(date -u +%FT%TZ) load $(sysctl -n vm.loadavg 2>/dev/null || cut -d' ' -f1-3 /proc/loadavg)"; }

# orphans LABEL: test processes left by a finished run (PPID 1, in a mutation worker of the clone)
orphans() {
  local pids
  pids=$(ps -Ao pid=,ppid=,args= | awk -v d="$d/.coderefinery/work/workers/" '$2 == 1 && index($0, d) {print $1}')
  if [ -n "$pids" ]; then
    echo "ORPHANS after $1: $(echo "$pids" | wc -l | tr -d ' ') ($(stamp))" >> "$OUTR/lane.log"
    # shellcheck disable=SC2086
    ps -o pid=,etime=,args= -p $(echo $pids | tr ' ' ',') | cut -c1-240 >> "$OUTR/orphans.txt"
    # shellcheck disable=SC2086
    kill $pids 2>/dev/null
  else
    echo "no orphans after $1" >> "$OUTR/lane.log"
  fi
}

for name in "$@"; do
  OUTR=$TESTS_RUN/$name
  mkdir -p "$OUTR/impact" "$OUTR/store"
  d=$BT/repos/$name
  pinned=$(git -C "$d" rev-parse HEAD)
  # ripgrep: measured as its root workspace (crates/ + the rg package); the separate fuzz/ workspace
  # has no tests and cargo would rewrite upstream's stale fuzz/Cargo.lock, which dirties the snapshot
  case "$name" in ripgrep) export TESTS_PATHS=crates ;; *) unset TESTS_PATHS ;; esac
  echo "== $name start $(stamp) $("$CR" version)" >> "$OUTR/lane.log"
  if [ "${SKIP_TESTS:-0}" != 1 ]; then
    TESTS_REPOS=$name OUT=$OUTR "$ROOT/bench/run.sh" tests > "$OUTR/run.out" 2> "$OUTR/run.err"
    echo "run.sh tests exit $? $(stamp)" >> "$OUTR/lane.log"
    orphans "run.sh tests"
  fi
  # 2. assay, export
  mkdir -p "$OUTR/out/tests-assay/$name"
  "$BIN/bench" run -workload tests-assay -repo "$name" -impl coderefinery -dir "$d" -runs 1 -warmup 0 \
    -max-load "$MAX_LOAD" -load-wait "$LOAD_WAIT" -out "$OUTR/results.jsonl" \
    -stdout "$OUTR/tests/$name/assay.json" -stderr "$OUTR/out/tests-assay/$name/coderefinery.stderr" \
    -exit-out "$OUTR/out/tests-assay/$name/coderefinery.exit" -- "$CR" --json assay --report-only
  echo "assay exit $(cat "$OUTR/out/tests-assay/$name/coderefinery.exit") $(stamp)" >> "$OUTR/lane.log"
  (cd "$d" && "$CR" export --json "$OUTR/tests/$name/export.json" 2> "$OUTR/tests/$name/export.err")
  git -C "$d" status --porcelain --untracked-files=no > "$OUTR/status-after-tests.txt"
  # 3. impact demo
  sample=$(awk -v n="$name" '$1 == "#tests" && $2 == n {print $8}' "$ROOT/bench/repos.txt" | tr , ' ')
  # the repo's measure call (bench/calls.txt): --project, --suite, -- and the command
  call=$(awk -v n="tests:$name" '$1 == n {printf "--project %s --suite %s --", $2, $3; for (i = 4; i <= NF; i++) printf " %s", $i}' "$ROOT/bench/calls.txt")
  if [ -s "$OUTR/status-after-tests.txt" ]; then
    echo "impact: $name clone not clean, skipped" >> "$OUTR/lane.log"
  elif python3 -I "$S/impact_change.py" "$name" "$d" > "$OUTR/impact/change.txt"; then
    git -C "$d" diff > "$OUTR/impact/change.diff"
    git -C "$d" -c user.name=bench -c user.email=bench@localhost commit -q -am "bench: one-function change (impact demo)"
    # shellcheck disable=SC2086
    (cd "$d" && "$CR" measure --per-test --mutants --base HEAD~1 --affected --plan --verbose $sample $call > "$OUTR/impact/plan.txt" 2> "$OUTR/impact/plan.err")
    # shellcheck disable=SC2086
    "$BIN/bench" run -workload tests-impact -repo "$name" -impl coderefinery -dir "$d" -runs 1 -warmup 0 -timeout 90m \
      -max-load "$MAX_LOAD" -load-wait "$LOAD_WAIT" -out "$OUTR/results.jsonl" \
      -stdout "$OUTR/impact/measure.json" -stderr "$OUTR/impact/measure.err" -exit-out "$OUTR/impact/measure.exit" -- \
      "$CR" --json measure --per-test --mutants --base HEAD~1 --affected $TESTS_MUTANT_ARGS $sample $call
    orphans impact
    (cd "$d" && "$CR" --json refine --report-only > "$OUTR/impact/refine.json" 2> "$OUTR/impact/refine.err";
     "$CR" export --json "$OUTR/impact/export.json" 2> "$OUTR/impact/export.err")
    git -C "$d" reset -q --hard "$pinned"
    echo "impact exit $(cat "$OUTR/impact/measure.exit") reset to $(git -C "$d" rev-parse --short HEAD) $(stamp)" >> "$OUTR/lane.log"
  else
    echo "impact change failed" >> "$OUTR/lane.log"
  fi
  # 4. keep the store (pairs replace it)
  for f in coderefinery.db coderefinery.db-wal coderefinery.db-shm; do
    [ -f "$d/.coderefinery/$f" ] && cp "$d/.coderefinery/$f" "$OUTR/store/"
  done
  # 5. footprint overhead pairs
  if [ "$PAIRS" -gt 0 ]; then
    python3 -I "$S/pairs.py" "$PAIRS" "$name" >> "$OUTR/pairs.log" 2>&1
    echo "pairs done $(stamp)" >> "$OUTR/lane.log"
    orphans pairs
  fi
  echo "== $name end $(stamp)" >> "$OUTR/lane.log"
done
