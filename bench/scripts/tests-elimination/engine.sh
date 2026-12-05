#!/usr/bin/env bash
# Engine comparison on a #tests repo (docs/design-mutants-engine.md §12, docs/benchmarks.md History
# "v0.2.0 release candidate"): the same mutants scope under each engine, from the same stored layers.
#  1. from an empty store: measure --per-test <sample> <call> (results, coverage, footprints), and a copy
#     of that store;
#  2. per engine (mirrors, then schemata): the copy restored, .coderefinery/work cleared, a new TMPDIR and
#     GOTMPDIR under .local/bench-tests/engine-tmp/; then, timed once by bench run (wall, rusage CPU of the
#     waited tree, load), `--json --set mutants.engine=<engine> measure --per-test --mutants=all
#     $TESTS_MUTANT_ARGS <sample> <call>`, which carries the stored layers and runs only the mutants;
#     peak disk = max over 1 s samples of du(.coderefinery/work) + du(the run's temp dir);
#     builds: every `go` invocation (a logging go first on PATH) or every rustc run with its cargo
#     process (a logging RUSTC_WRAPPER; under schemata the engine runs it below its own);
#     then export --json (verdicts; engine_compare.py), leftovers (work dir, temp dir, git status,
#     test processes with PPID 1).
# Outputs: $TESTS_RUN/engine/<repo>/{results.jsonl,<engine>/...}. Nothing is deleted through a variable
# path: the store reset is rm -f / rm -rf of literal relative paths after cd into the clone.
# usage: bench/scripts/tests-elimination/engine.sh repo [engine...]   (default engines: mirrors schemata)
#   env: TESTS_MUTANT_ARGS ("--min-timeout 300 --max-workers 3"), MAX_LOAD (10), LOAD_WAIT (60s),
#        TESTS_SAMPLE (replaces the repo's sample column), NEXTEST_TEST_THREADS (ripgrep: 1)
set -uo pipefail
S=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=env.sh
source "$S/env.sh"
ROOT=$REPO_ROOT
BIN=$REPO_LOCAL/bench/bin
MAX_LOAD=${MAX_LOAD:-10} LOAD_WAIT=${LOAD_WAIT:-60s}
TESTS_MUTANT_ARGS=${TESTS_MUTANT_ARGS:-"--min-timeout 300 --max-workers 3"}
name=$1; shift
engines=${*:-mirrors schemata}
d=$BT/repos/$name
OUTE=$TESTS_RUN/engine/$name
WRAP=$REPO_LOCAL/bench-tests/engine-bin
mkdir -p "$OUTE" "$WRAP" "$REPO_LOCAL/bench-tests/engine-tmp"
case "$name" in ripgrep) export NEXTEST_TEST_THREADS=${NEXTEST_TEST_THREADS:-1} ;; esac

# logging wrappers: one line per go invocation / per rustc run (with the cargo process that ran it)
cat > "$WRAP/go" <<EOF
#!/bin/sh
echo "\$\$ \$PPID \$*" >> "\${ENGINE_GO_LOG:-/dev/null}"
exec "$REPO_LOCAL/bin/go" "\$@"
EOF
cat > "$WRAP/rustc-log" <<'EOF'
#!/bin/sh
case " $* " in
  *" --crate-name ___ "*) ;;
  *" --crate-name "*)
    p=$PPID c=-
    for _ in 1 2 3 4 5; do
      case "$(ps -o comm= -p "$p" 2>/dev/null)" in */cargo | cargo) c=$p; break ;; esac
      p=$(ps -o ppid= -p "$p" 2>/dev/null | tr -d ' '); [ -n "$p" ] || break
    done
    crate=$(printf '%s\n' "$*" | sed -n 's/.*--crate-name \([^ ]*\).*/\1/p')
    echo "$c $crate" >> "${ENGINE_RUSTC_LOG:-/dev/null}" ;;
esac
exec "$@"
EOF
chmod +x "$WRAP/go" "$WRAP/rustc-log"
export PATH="$WRAP:$PATH"
lang=$(awk -v n="$name" '$1 == "#tests" && $2 == n {print $5}' "$ROOT/bench/repos.txt")
rw=""; [ "$lang" = rust ] && rw=$WRAP/rustc-log   # set for the timed runs only (llvm-cov runs the layers)

sample=$(awk -v n="$name" '$1 == "#tests" && $2 == n {print $8}' "$ROOT/bench/repos.txt" | tr , ' ')
[ -n "${TESTS_SAMPLE:-}" ] && sample=$(echo "$TESTS_SAMPLE" | tr , ' ')
call=$(awk -v n="tests:$name" '$1 == n {printf "--project %s --suite %s --", $2, $3; for (i = 4; i <= NF; i++) printf " %s", $i}' "$ROOT/bench/calls.txt")
stamp() { echo "$(date -u +%FT%TZ) load $(sysctl -n vm.loadavg)"; }
clear_store() {
  (cd "$d" && rm -f .coderefinery/coderefinery.db .coderefinery/coderefinery.db-wal .coderefinery/coderefinery.db-shm &&
    rm -rf .coderefinery/work .coderefinery/history)
}

echo "== $name engines: $engines; sample: $sample; $(stamp) $("$CR" version)" >> "$OUTE/engine.log"
# 1. the layers, once, and a copy of the store
clear_store
mkdir -p "$OUTE/layers"
# shellcheck disable=SC2086
(cd "$d" && "$CR" --json measure --per-test $sample $call > "$OUTE/layers/measure.json" 2> "$OUTE/layers/measure.err")
echo "layers exit $? $(stamp)" >> "$OUTE/engine.log"
for f in coderefinery.db coderefinery.db-wal coderefinery.db-shm; do
  [ -f "$d/.coderefinery/$f" ] && cp "$d/.coderefinery/$f" "$OUTE/layers/"
done

for engine in $engines; do
  o=$OUTE/$engine
  mkdir -p "$o"
  clear_store
  for f in coderefinery.db coderefinery.db-wal coderefinery.db-shm; do
    [ -f "$OUTE/layers/$f" ] && cp "$OUTE/layers/$f" "$d/.coderefinery/"
  done
  tmp=$(mktemp -d "$REPO_LOCAL/bench-tests/engine-tmp/$name-$engine-XXXX")
  mkdir -p "$tmp/t" "$tmp/gotmp"
  : > "$o/go.log"; : > "$o/rustc.log"; : > "$o/disk.txt"
  # disk sampler: until the stop file appears
  (while [ ! -e "$o/disk.stop" ]; do
     w=$(du -sk "$d/.coderefinery/work" 2>/dev/null | cut -f1); t=$(du -sk "$tmp" 2>/dev/null | cut -f1)
     echo "$(date +%s) ${w:-0} ${t:-0}" >> "$o/disk.txt"; sleep 1
   done) &
  sampler=$!
  echo "$engine start $(stamp) tmp $tmp" >> "$OUTE/engine.log"
  # shellcheck disable=SC2086
  TMPDIR=$tmp/t GOTMPDIR=$tmp/gotmp ENGINE_GO_LOG=$o/go.log ENGINE_RUSTC_LOG=$o/rustc.log env ${rw:+RUSTC_WRAPPER=$rw} \
    "$BIN/bench" run -workload "engine-$engine" -repo "$name" -impl coderefinery -dir "$d" -runs 1 -warmup 0 -timeout 120m \
    -max-load "$MAX_LOAD" -load-wait "$LOAD_WAIT" -out "$OUTE/results.jsonl" \
    -stdout "$o/measure.json" -stderr "$o/measure.err" -exit-out "$o/measure.exit" -- \
    "$CR" --json --set "mutants.engine=$engine" measure --per-test --mutants=all $TESTS_MUTANT_ARGS $sample $call
  touch "$o/disk.stop"; wait "$sampler"; rm -f "$o/disk.stop"
  echo "$engine exit $(cat "$o/measure.exit") $(stamp)" >> "$OUTE/engine.log"
  (cd "$d" && "$CR" export --json "$o/export.json" 2> "$o/export.err")
  {
    echo "work: $(cd "$d" && ls .coderefinery/work 2>/dev/null | tr '\n' ' ')"
    echo "work/mutants: $(cd "$d" && ls .coderefinery/work/mutants 2>/dev/null | wc -l | tr -d ' ') work/workers: $(cd "$d" && ls .coderefinery/work/workers 2>/dev/null | wc -l | tr -d ' ')"
    echo "tmp entries: $(find "$tmp" -mindepth 2 -maxdepth 2 | wc -l | tr -d ' ') ($(du -sk "$tmp" | cut -f1) KB)"
    echo "git status: $(git -C "$d" status --porcelain --untracked-files=no | wc -l | tr -d ' ') changed"
    echo "processes PPID 1 under the clone: $(ps -Ao ppid=,args= | awk -v d="$d/" '$1 == 1 && index($0, d)' | wc -l | tr -d ' ')"
  } > "$o/leftovers.txt"
  pids=$(ps -Ao pid=,ppid=,args= | awk -v d="$d/" '$2 == 1 && index($0, d) {print $1}')
  # shellcheck disable=SC2086
  [ -n "$pids" ] && { ps -o pid=,etime=,args= -p $(echo $pids | tr ' ' ',') | cut -c1-200 >> "$o/orphans.txt"; kill $pids 2>/dev/null; }
done
clear_store
git -C "$d" status --porcelain --untracked-files=no > "$OUTE/status-after.txt"
echo "== $name end $(stamp)" >> "$OUTE/engine.log"
