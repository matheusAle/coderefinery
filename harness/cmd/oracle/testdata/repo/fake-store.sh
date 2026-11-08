#!/bin/sh
# fake-store.sh <set> <tool> <variant> <step...>: stands in for the new surface
# in the oracle's store-adapter smoke tests. measure and assay succeed silently;
# `export --json -` prints outputs/store/<set>/<tool>-<variant>.json.
set -e
dir="$(dirname "$0")"
case "$4" in
  export) cat "$dir/outputs/store/$1/$2-$3.json" ;;
  measure|assay) ;;
  *) echo "fake-store: unexpected step $4" >&2; exit 1 ;;
esac
