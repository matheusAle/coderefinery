#!/usr/bin/env bash
# The ratchet job's publish step (ci.yml, docs/release.md "Store bundles"):
# export the store at $STORE as a bundle, check its size, upload it to
# stores/<sha>.bundle and read it back, move stores/main/index and
# stores/main/latest, delete the bundles that fell out of the index and, when
# WEEKLY=true, point stores/main/weekly at this commit. The job calls it once
# per measured store: after the per-test measure (every push) and again after
# the mutants run (the weekly run), so a mutants run that is cut off still
# leaves the first bundle in place.
#
# Env: STORE, PREFIX (stores/ or stores/_dryrun/), WEEKLY (true|false),
# BUNDLE_MAX_MB, KEEP_BUNDLES, RUNNER_TEMP, GITHUB_SHA, GITHUB_STEP_SUMMARY,
# plus what stores.sh needs. Writes BUNDLE_BYTES to $GITHUB_ENV.
set -euo pipefail
: "${STORE:?}" "${PREFIX:?}" "${WEEKLY:?}" "${BUNDLE_MAX_MB:?}" "${KEEP_BUNDLES:?}"

bundle=$RUNNER_TEMP/store.bundle
rm -f "$bundle"
bin/coderefinery export --store "$STORE" --bundle "$bundle"
size=$(wc -c < "$bundle")
echo "bundle: $size bytes (limit ${BUNDLE_MAX_MB} MB)"
if [ "$size" -gt $((BUNDLE_MAX_MB * 1024 * 1024)) ]; then
  echo "::error::the store bundle is $size bytes, over BUNDLE_MAX_MB=${BUNDLE_MAX_MB} MB: find what grew (coderefinery export --sqlite, then sqlite3 dbstat) before raising the limit"
  exit 1
fi
echo "BUNDLE_BYTES=$size" >> "$GITHUB_ENV"

sha=$GITHUB_SHA
key=$PREFIX$sha.bundle
.github/stores.sh put "$bundle" "$key" application/gzip
.github/stores.sh get "$key" "$RUNNER_TEMP/check.bundle"
cmp "$bundle" "$RUNNER_TEMP/check.bundle" || { echo "::error::$key does not read back as uploaded"; exit 1; }
maybe() { # maybe KEY FILE: 0 found, 1 missing (FILE emptied), else fail the step
  local rc=0
  .github/stores.sh get "$1" "$2" || rc=$?
  if [ "$rc" = 1 ]; then : > "$2"; fi
  if [ "$rc" -gt 1 ]; then exit "$rc"; fi
  return "$rc"
}
# The index: this commit first, then the kept older ones; the rest are deleted below.
maybe "${PREFIX}main/index" "$RUNNER_TEMP/index.old" || true
{ echo "$sha"; grep -Ex '[0-9a-f]{40}' "$RUNNER_TEMP/index.old" | grep -vx "$sha" || true; } > "$RUNNER_TEMP/index.all"
head -n "$KEEP_BUNDLES" "$RUNNER_TEMP/index.all" > "$RUNNER_TEMP/index.new"
tail -n +$((KEEP_BUNDLES + 1)) "$RUNNER_TEMP/index.all" > "$RUNNER_TEMP/index.drop"
.github/stores.sh put "$RUNNER_TEMP/index.new" "${PREFIX}main/index" 'text/plain; charset=utf-8'
# main/latest only moves forward (a re-run of an older commit leaves it).
move=true
if maybe "${PREFIX}main/latest" "$RUNNER_TEMP/latest.old"; then
  old=$(tr -d '[:space:]' < "$RUNNER_TEMP/latest.old")
  if [ "$old" != "$sha" ] && git merge-base --is-ancestor "$sha" "$old" 2>/dev/null; then move=false; fi
fi
if [ "$move" = true ]; then
  echo "$sha" > "$RUNNER_TEMP/latest"
  .github/stores.sh put "$RUNNER_TEMP/latest" "${PREFIX}main/latest" 'text/plain; charset=utf-8'
else
  echo "::notice::${PREFIX}main/latest stays at $old (newer than $sha)"
fi
# The weekly commit's bundle holds the last mutants run: retention never
# deletes it while main/weekly names it (the next weekly run restores it).
weekly=
if maybe "${PREFIX}main/weekly" "$RUNNER_TEMP/weekly.old"; then
  weekly=$(tr -d '[:space:]' < "$RUNNER_TEMP/weekly.old")
fi
protect=$weekly
if [ "$WEEKLY" = true ]; then protect=$sha; fi
while read -r old; do
  if [ "$old" = "$protect" ]; then
    echo "kept $PREFIX$old.bundle (main/weekly: it holds the last mutants run)"
    continue
  fi
  .github/stores.sh delete "$PREFIX$old.bundle"
  echo "deleted $PREFIX$old.bundle (older than the last $KEEP_BUNDLES)"
done < "$RUNNER_TEMP/index.drop"
if [ "$WEEKLY" = true ]; then # next week's base
  echo "$sha" > "$RUNNER_TEMP/weekly"
  .github/stores.sh put "$RUNNER_TEMP/weekly" "${PREFIX}main/weekly" 'text/plain; charset=utf-8'
  # The previous weekly bundle, kept out of the index by an earlier run, goes now.
  if [[ $weekly =~ ^[0-9a-f]{40}$ ]] && [ "$weekly" != "$sha" ] && ! grep -qx "$weekly" "$RUNNER_TEMP/index.all"; then
    .github/stores.sh delete "$PREFIX$weekly.bundle"
    echo "deleted $PREFIX$weekly.bundle (the previous weekly base)"
  fi
fi
{
  echo "bundle \`$key\` ($size bytes); \`${PREFIX}main/latest\` → ${sha::12} (moved: $move)$([ "$WEEKLY" = true ] && echo "; \`${PREFIX}main/weekly\` → ${sha::12}")"
  echo "kept $(wc -l < "$RUNNER_TEMP/index.new"), dropped $(wc -l < "$RUNNER_TEMP/index.drop") from the index"
} >> "$GITHUB_STEP_SUMMARY"
