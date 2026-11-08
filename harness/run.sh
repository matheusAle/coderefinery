#!/usr/bin/env bash
# The value oracle (cmd/oracle, docs/design-cli.md §7): coderefinery's values
# against upstream crapper, dryer and mutator, case by case (harness/oracle.txt).
#
#   harness/run.sh oracle   [oracle flags]   ours (measure/assay + export --json) vs harness/values (default)
#   harness/run.sh record   [oracle flags]   run upstream, rewrite harness/values
#   harness/run.sh live     [oracle flags]   ours vs upstream, side by side
#   harness/run.sh selftest [oracle flags]   upstream vs harness/values (harness sanity / nondeterminism)
#   harness/run.sh selflive [oracle flags]   upstream vs upstream, side by side
#   harness/run.sh test                      unit tests of the harness itself
#
# "harness/run.sh oracle record|live|selftest|selflive" works too. Any extra
# flags go to cmd/oracle, e.g. -tool crap -fixture go -variant coverage,
# -bin /path/to/coderefinery, -float-tol 1e-4, -max-diffs 20, -keep, -v.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
source "$HERE/env.sh"
if [ $# -eq 0 ] || [[ "$1" == -* ]]; then set -- oracle "$@"; fi
mode="$1"
shift
if [ "$mode" = oracle ]; then
  mode=check
  case "${1:-}" in record|check|live|selftest|selflive) mode="$1"; shift ;; esac
fi
case "$mode" in
  test) cd "$HERE" && exec go test ./... ;;
  record|check|live|selftest|selflive) ;;
  *) echo "usage: $0 [oracle] [check|record|live|selftest|selflive] [oracle flags] | $0 test" >&2; exit 2 ;;
esac
(cd "$HERE" && go build -o bin/oracle ./cmd/oracle)
case "$mode" in
  record)   exec "$HERE/bin/oracle" -record "$@" ;;
  check)    exec "$HERE/bin/oracle" "$@" ;;
  live)     exec "$HERE/bin/oracle" -live "$@" ;;
  selftest) exec "$HERE/bin/oracle" -ours upstream "$@" ;;
  selflive) exec "$HERE/bin/oracle" -live -ours upstream "$@" ;;
esac
