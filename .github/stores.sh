#!/usr/bin/env bash
# CI store bundles in R2 (docs/release.md, "Store bundles"), used by the
# ratchet job of ci.yml. Every key is checked against the stores/ layout
# before wrangler sees it, so nothing outside stores/ is ever written or
# deleted, and a delete names one exact key (R2 has no wildcard delete and
# this script never lists).
#
#   stores.sh get KEY FILE         exit 1 when the key does not exist
#   stores.sh put FILE KEY TYPE    TYPE is the Content-Type
#   stores.sh delete KEY
#
# Keys: stores/[_dryrun/]<40-hex commit>.bundle, .../main/latest, .../main/index,
# .../main/weekly (the commit the weekly schedule measured: next week's base).
# Env: R2_BUCKET, WRANGLER (npm spec), CLOUDFLARE_API_TOKEN, CLOUDFLARE_ACCOUNT_ID.
set -euo pipefail
: "${R2_BUCKET:?}" "${WRANGLER:?}"

key_re='^stores/(_dryrun/)?([0-9a-f]{40}\.bundle|main/latest|main/index|main/weekly)$'

check() {
  if ! [[ $1 =~ $key_re ]]; then
    echo "::error::stores.sh: refusing R2 key outside the stores/ layout: $1" >&2
    exit 2
  fi
}

r2() { npx --yes "$WRANGLER" r2 object "$@" --remote; }

case ${1:-} in
get)
  check "$2"
  # A missing key is an expected answer (exit 1, quiet); wrangler leaves an
  # empty file behind, so callers test the exit status, not the file.
  if ! out=$(r2 get "$R2_BUCKET/$2" --file "$3" 2>&1); then
    if grep -q 'does not exist' <<<"$out"; then exit 1; fi
    printf '%s\n' "$out" >&2
    exit 2
  fi
  ;;
put)
  check "$3"
  r2 put "$R2_BUCKET/$3" --file "$2" --content-type "$4" >/dev/null
  ;;
delete)
  check "$2"
  r2 delete "$R2_BUCKET/$2" >/dev/null
  ;;
*)
  echo "usage: stores.sh get KEY FILE | put FILE KEY TYPE | delete KEY" >&2
  exit 2
  ;;
esac
