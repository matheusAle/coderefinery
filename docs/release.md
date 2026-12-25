# Releases: distribution, signing, workflows

How a coderefinery release is built, signed, stored and installed, and what
the owner sets up once.

## Where releases live

| what | where |
|---|---|
| storage | Cloudflare R2 bucket `coderefinery-releases` (account `d16dfc846cc4d6600745e57b7cebe94c`) |
| public URL | `https://coderefinery.dev/dl/<key>`, served by the Pages Function `site/functions/dl/[[path]].ts` (R2 binding `RELEASES`, declared in `site/wrangler.toml`) |
| installer | `https://coderefinery.dev/install.sh` = `site/public/install.sh` |
| mirror | the GitHub release of the tag (the skill launcher's fallback) |

Bucket layout:

```
latest.json                                   the newest release (written last)
vX.Y.Z/coderefinery_X.Y.Z_<os>_<arch>.tar.gz  make dist archives: darwin|linux × amd64|arm64
vX.Y.Z/SHA256SUMS                             shasum -a 256 of the archives
vX.Y.Z/SHA256SUMS.sig                         base64 ed25519 signature of SHA256SUMS
```

`latest.json`:

```json
{
  "version": "v1.2.3",
  "published": "2026-11-05T12:00:00Z",
  "assets": {
    "darwin-arm64": { "file": "coderefinery_1.2.3_darwin_arm64.tar.gz", "sha256": "…" },
    "linux-amd64":  { "file": "coderefinery_1.2.3_linux_amd64.tar.gz",  "sha256": "…" }
  }
}
```

`go run ./tools/release manifest vX.Y.Z dist` writes it from `dist/SHA256SUMS`.

The function serves only `latest.json` and `vX.Y.Z[-pre]/<file>` (anything
else is a 404 that never reaches the bucket), GET and HEAD, with ETag / 304.
Keys under `stores/` (CI's store bundles, below) are refused twice: an explicit
`stores/` check, then the allowlist; `tests/dl_test.mjs` (run by `site.yml`
before every build and deploy) checks GET and HEAD of them never read the bucket.
`latest.json` is cached for 60 s, versioned files are `immutable`.
R2 is not served through a bucket domain because the wrangler token cannot
write DNS; the Pages project already owns the site, so a Function was enough.

## Store bundles (CI)

The `ratchet` job of `ci.yml` runs coderefinery on itself (product direction
§5, design-cli §4.4) and keeps main's measured snapshot in the same bucket,
private to CI:

```
stores/<commit>.bundle   export --bundle of main at <commit> (gzipped single-snapshot store, application/gzip)
stores/main/latest       the newest main commit with a bundle (40 hex + newline); only moves forward
stores/main/index        the kept commits, newest first, one per line
stores/main/weekly       the commit of the last weekly mutants run (next week's base; its bundle is never deleted while named here)
stores/_dryrun/…         the same layout, written by manual runs off main and deleted by them
```

- **Push to main**: `measure --per-test` (`MEASURE_FLAGS`; results, coverage,
  footprints, **no mutants**), `assay` and `refine` (`--report-only`), then
  `.github/stores-publish.sh`: `export --bundle`, size check, upload
  `stores/<sha>.bundle` and read it back, `main/index`, `main/latest`, delete the
  bundles that fell out of the index. A push always publishes. (It used to add
  `--mutants`, which mutated every function changed since the last *published*
  bundle; once pushes timed out at 90 min nothing was published, the backlog
  grew with every push, and 8 pushes in a row were cancelled.)
- **Weekly** (cron Monday 03:17 UTC, this repository only, never a fork; the
  other jobs skip it; concurrency group `…-publish-mutants`, so it neither blocks
  nor is replaced by a push): the job limit is 350 min (GitHub's is 6 h).
  1. If HEAD has no bundle yet, the push path above runs and publishes it, so a
     cut-off mutants step still leaves main with a fresh per-test bundle.
  2. *Mutants base*: the bundle of `main/weekly` (an ancestor of HEAD), else, once,
     the oldest kept main bundle that is an ancestor, else the step is skipped
     with a warning.
  3. *Mutants step* (`timeout-minutes: 320`, under the job's): the base is
     gunzipped into a store of its own and `measure --per-test --mutants --set
     mutants.confirm-survivors=true --base <base> --affected` runs, then `assay`,
     `refine`. Impact mode mutates only the functions changed since the base
     commit and carries every other outcome from the base's mutants run; each
     survivor is confirmed with the whole suite.
  4. Publish again (`WEEKLY=true`): the same `stores/<sha>.bundle` key now holds the
     mutants, `main/latest` only moves forward, `main/weekly` becomes HEAD. The
     previous weekly bundle is deleted when the index no longer lists it.
  A mutants run is stored whole or not at all, so a run cut off by its timeout
  stores nothing and publishes nothing more; the first bundle stays. A full
  `--fresh --mutants=all` does not fit: 14,340 sites at ~35 s each is ~35 h on the
  runner's 4 workers.
- **Pull request**: the bundle of the merge base, else that of `main/latest`
  when it is an ancestor of HEAD, else none. A bundle is one snapshot's store, so
  the job gunzips it into a store file (`--store`) and runs
  `coderefinery measure --store <file> --base origin/<base> --affected --gate
  --project . --suite test -- go test -timeout 60m ./...`, adding `--mutants` only when a
  baseline was restored (survivor confirmation is off). Only the tests the change
  can affect run. The gate's text is the job summary and its exit code the job's
  (3 new findings, 4 a layer `gates.require` lists was not measured; 2 the
  measure itself failed); worsened, newly judged and deferred findings are a
  warning annotation (`gates.findings.worsened` `warn`). Pull requests from forks
  get no secrets: no baseline, the suite runs whole without mutants, and the
  no-drop gates fall back to the committed history. A pull request never uploads.
- **Manual** (`workflow_dispatch`, input `ratchet: publish|gate`; for `publish`, the
  boolean `mutants` runs the weekly mutants step too, with the 350 min limit and the
  `main/weekly` move): on main it is
  the real path; on any other branch every key is under `stores/_dryrun/`. The
  dry-run publish seeds its index with the parent commit's bundle and keeps 1,
  checks retention deleted it and that `/dl` answers 404 for its keys, then
  deletes its keys, `main/weekly` included when a mutants run wrote it (input `keep`, publish off main only, leaves them for a later
  `gate` run, which reads `stores/_dryrun/` too; `base` names that run's base,
  default `origin/main`; delete the kept keys by exact key afterwards).

**Retention**: the last `KEEP_BUNDLES` (30) main bundles. R2 has no wildcard
delete and the job never lists the bucket: it deletes the exact keys that fell
out of `stores/main/index`. `.github/stores.sh` (the only R2 writer of the job)
refuses any key outside `stores/[_dryrun/]{<40 hex>.bundle,main/latest,main/index,main/weekly}`.
A bundle that is not in the index (e.g. after a manual `keep`) is deleted by hand:

```bash
npx --yes wrangler@4.158.0 r2 object delete coderefinery-releases/stores/_dryrun/<sha>.bundle --remote
```

**Size**: a bundle at `--per-test` is ~3 MB (gzip of an ~12 MB store); the job
fails over `BUNDLE_MAX_MB` (50) rather than upload it. 30 bundles stay under
100 MB of R2.

**Levels**: pushes run `--per-test` and no mutants. The weekly mutants step adds
`--mutants` in impact mode (`--base <last weekly commit> --affected`): the base
bundle holds the last mutants run, so only the functions changed since it are
mutated and every other outcome carries. That is why the weekly run restores
`main/weekly`'s bundle and not `main/latest`: a push bundle holds no mutants run
(`export --bundle` keeps one snapshot, and a snapshot made without `--mutants`
carries none), so a non-impact `--mutants` on it would mutate all 14,340 sites.
Pull requests keep `measure --base ... --affected --gate` with `--mutants` when a
baseline was restored (survivors unconfirmed); they mutate their own changed
functions only. Main's merge-base bundle is usually a push bundle without
mutants, so a pull request's mutation numbers come from its own changed
functions alone, not from carried ones. Main runs the whole suite (no
`--affected`) on a push: it builds the footprints pull requests select with. The
first weekly run, with no `main/weekly`, takes the oldest kept main bundle as its
base and so mutates everything changed since it; if that does not fit the
timeout, the run is cut off and the same backlog meets the next one, so
dispatch it by hand after a day with few pushes, or until a run completes.

**What is measured**: `.coderefinery/config.json` limits the plan to the root Go
module (`cmd/`, `internal/`, `tools/`, without the embedded Java, JS and Python
helpers): fixtures are other projects, not coderefinery's code.

## Who reads what

| client | reads | checks |
|---|---|---|
| `install.sh` | `latest.json` (or `CODEREFINERY_VERSION`), the archive, `SHA256SUMS` | sha256 of the archive |
| `coderefinery update` | `latest.json`, `SHA256SUMS`, `SHA256SUMS.sig`, the archive | signature of `SHA256SUMS` with the built-in key, sha256 of the archive, the new binary's `--version` |
| skill launcher | `vX.Y.Z/` archive + `SHA256SUMS` from `coderefinery.dev/dl`, else the GitHub release | sha256 of the archive |

All three take `CODEREFINERY_DOWNLOAD_URL` (default `https://coderefinery.dev/dl`);
`tests/install_test.sh` fails if their defaults drift apart.

## Signing key

ed25519 over `SHA256SUMS`. The public key is the `publicKey` constant in
`internal/selfupdate/release.go`. The private key (base64 of the 32-byte seed)
exists **only** as the GitHub Actions secret `CODEREFINERY_SIGNING_KEY`: it was
piped from `tools/release keygen` straight into `gh secret set` and never
written to disk. It cannot be read back; nobody has a copy.

The `signing-key` job of `ci.yml` signs a probe with the secret and verifies it
with the built-in public key on every push to main and every pull request from
this repo, so a secret that does not match the code fails CI, not a release.

Rotation (key lost, leaked, or on schedule):

```bash
go run ./tools/release keygen | gh secret set CODEREFINERY_SIGNING_KEY   # prints "public key: …" on stderr
```

Put the printed public key in `publicKey`, commit, and release. Binaries
released before the rotation only trust the old key: their `coderefinery update`
refuses releases signed with the new one, so their users reinstall once with
`curl -fsSL https://coderefinery.dev/install.sh | sh` (sha256-checked over
HTTPS). Say so in the release notes.

## Workflows

| workflow | when | what |
|---|---|---|
| `ci.yml` | push to main, pull requests, manual | `make ci`, launcher and installer tests (Linux, macOS); signing-key check; value oracle `harness/run.sh oracle` against `harness/values` (macOS); `ratchet`: coderefinery on itself, main publishes bundles to `stores/` and pull requests run `measure --base --affected --gate` against one (above) |
| `release.yml` | tag `v*` | see below |
| `site.yml` | push to main touching `site/` or `tests/dl_test.mjs`, called by `release.yml`, manual; pull requests and branches only build | `node --test tests/dl_test.mjs` (the `/dl` guard), `npm ci && npm run build` in `site/`, then on main or a tag `wrangler pages deploy dist --project-name coderefinery --branch main` |

`release.yml`, job by job:

1. **release** (Linux): all three secrets present, else it stops naming the
   missing one; tag is `vX.Y.Z[-pre]` and equals `CODEREFINERY_VERSION` in the
   launcher; `make ci`; launcher and installer tests; `make dist`; smoke of the
   linux/amd64 binary; sign `SHA256SUMS` and verify it with the built-in key;
   write `latest.json`; upload the archives, `SHA256SUMS` and `SHA256SUMS.sig`
   to `vX.Y.Z/` in R2; publish the GitHub release (mirror; on a re-run the
   assets are replaced); **then** upload `latest.json`, so it never names a
   file that is not there. Pre-releases (`-rc.1`) and tags older than the
   current `latest.json` leave it alone.
2. **site**: `site.yml` deploys the tag's site (install.sh, the function).
3. **verify** (Linux and macOS): installs with the served `install.sh` and
   checks `--version`; `coderefinery update --check` says up to date; the
   served `SHA256SUMS.sig` verifies with the built-in key; the launcher installs
   from R2, and with R2 pointed at nothing, from the GitHub release.

Actions are pinned by commit (first-party only); wrangler is pinned by npm
version (`WRANGLER` in the workflows).

To release: set `CODEREFINERY_VERSION` in `skills/coderefinery/scripts/coderefinery`,
merge, push the tag `vX.Y.Z`.

## Secrets and settings

| name | kind | set? | used by |
|---|---|---|---|
| `CODEREFINERY_SIGNING_KEY` | secret | yes (2026-11-05) | `ci.yml` signing-key, `release.yml` |
| `CLOUDFLARE_ACCOUNT_ID` | secret | yes: `d16dfc846cc4d6600745e57b7cebe94c` | `release.yml`, `site.yml`, `ci.yml` ratchet |
| `CLOUDFLARE_API_TOKEN` | secret | yes (2026-11-05; created as below) | `release.yml`, `site.yml`, `ci.yml` ratchet (R2 steps only: never a step that runs tests) |
| `CODEREFINERY_SITE_URL` | variable, optional | no | `release.yml`: base of install.sh and `/dl` for the checks; `ci.yml` ratchet: the `/dl` 404 check of a dry run; default `https://coderefinery.dev` |

### Cloudflare API token

A scoped token cannot be created from wrangler's OAuth login. In the dashboard:

1. https://dash.cloudflare.com/profile/api-tokens → **Create Token** →
   **Custom token** → **Get started**.
2. Token name: `coderefinery GitHub Actions`.
3. Permissions (two rows, **Add more** for the second):
   - `Account` · `Workers R2 Storage` · `Edit`
   - `Account` · `Cloudflare Pages` · `Edit`
4. Account Resources: `Include` · `M.matheus.ale@gmail.com's Account`.
   (No zone permissions are needed.)
5. Optional: Client IP filtering empty (GitHub runners have no fixed IPs);
   TTL as you like (if it expires, releases and site deploys stop with an
   authentication error).
6. **Continue to summary** → **Create Token**, copy the value, then:

```bash
gh secret set CLOUDFLARE_API_TOKEN --repo coderefinery-dev/coderefinery   # paste the token at the prompt
```

The R2 permission of a custom token covers every bucket of the account (the
account also has `pdfxray-releases`); the form has no per-bucket choice.
Without the secret, `site.yml` deploys and `release.yml` fail at their
first step with `secret CLOUDFLARE_API_TOKEN is missing`, and so does the
`ratchet` job on main and on manual publishes (pull requests then run the suite whole, as a fork's do).

### DNS for coderefinery.dev

The Pages project has `coderefinery.dev` and `www.coderefinery.dev` attached,
both **pending: "CNAME record not set"**, so today only
`https://coderefinery-21a.pages.dev` answers. In the dashboard: zone
`coderefinery.dev` → **Workers & Pages** → `coderefinery` → **Custom domains**
→ each domain → **Activate domain** (or DNS → Records → add `CNAME` `@` and
`www` → `coderefinery-21a.pages.dev`, proxied). Until then, set the repository
variable `CODEREFINERY_SITE_URL=https://coderefinery-21a.pages.dev` for the
release checks; the installer, the launcher and `coderefinery update` default
to `coderefinery.dev` and need the domain.
