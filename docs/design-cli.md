# design-cli: measure → assay → refine over one store

Status: Phases 1–3 built (store, `measure`, `assay`, `refine`, `export`, `history`, `decide`, `diff`); Phase 2 removed the old crap / dry / mutate / test / tests / react commands. Phase 4 (CI impact) is built: `internal/impact`, `measure --base`/`--base-bundle`, diff in impact mode (§4.4 step 3). Story and doc-cleanup schedule:
`docs/product-direction.md`. Owner decisions (fixed): three layers over one store, greenfield (upstream is a
**value oracle** only), SQLite store, text history and decisions, CI ratchet on the diff.

## 1. Goals and non-goals

Goals: (1) each suite runs **once** per input state and every analysis reads what `measure` stored
(before Phase 2, up to six commands re-ran it); (2) one test plan per language, one coverage model, one finding
model, one exit-code table, one machine format; (3) incremental: unchanged modules and functions are not
re-measured, a diff runs only impacted tests and mutates only changed functions; (4) a ratchet gate with
human-recorded decisions; (5) upstream-exact values (CRAP, similarity, mutant sites and outcomes).
Non-goals: byte parity with upstream's CLI, output or `.metrics/` files; uml-viewer output (dropped);
Windows; installing runners (still a one-line hint); a server or hosted store (CI moves a file or URL).

## 2. Command surface

```
coderefinery measure [--per-test] [--mutants[=changed|all]] [--renders] [--repeat N]
                     [--changed | --base REF [--base-bundle FILE|URL]] [--fresh] [--plan]
                     [--test-command CMD] [--no-coverage] [--include-uncovered] [--lines N,...]
                     [--max-workers N] [--timeout-factor X] [--min-timeout S] [--keep-raw] [path|filter ...]
coderefinery assay   [--only crap,dry,jsx,react] [--changed | --base REF] [--top N] [--report-only] [path|filter ...]
coderefinery refine  [--only gaps,kills,footprints,dups,levels] [--group] [--changed | --base REF] [--report-only] [path|filter ...]
coderefinery diff    [--base REF] [--base-bundle FILE|URL] [--no-measure] [--report-only]
coderefinery history [--limit N] [--metric NAME] [--since DATE]
coderefinery decide  accept KEY... --why TEXT [--who NAME] [--expires DATE] | revoke KEY... --why TEXT | list [--stale] | prune
coderefinery export  --json [FILE|-] | --sqlite FILE | --bundle FILE|URL   [--snapshot ID]
coderefinery update  [--check]
coderefinery version
global: --root PATH  --config FILE  --set KEY=VALUE (repeatable)  --json  --verbose  --quiet  -h/--help
```

### 2.1 Global flags

| flag | default | meaning |
|---|---|---|
| `--root` | cwd | project root; every output goes to `<root>/.coderefinery/` |
| `--config` | `<root>/.coderefinery/config.json` | config file (§2.8); absent = defaults |
| `--set k=v` | – | override one config key (`--set thresholds.crap=8`); the only way to tune a threshold on the CLI |
| `--json` | off | stdout is one JSON document (§2.7) instead of text |
| `--verbose` / `--quiet` | off | print each command and mutant / print only findings and errors |

Positional `path|filter`: crapper's rule (a path, else a substring filter). `--changed` everywhere means
`--base HEAD` against the working tree (added, modified, untracked); `--base REF` uses `git merge-base HEAD REF`.

### 2.2 measure (writes the store; the only command that runs tests)

| flag | default | meaning |
|---|---|---|
| (none) | – | level 0: per module, run the suite once with a JUnit reporter (`go test -json`) and line + branch coverage |
| `--per-test` | off | level 1: per-test footprints (lines, units, direct targets) instead of the plain run (Python/pytest-cov, Go, Jest, Vitest, Maven, Rust; others: note, level 0 data) |
| `--mutants[=MODE]` | off; MODE `changed` | level 2: kill matrix. `changed`: sites in functions whose digest differs from the last snapshot with mutants, plus carried outcomes whose killers changed (§3.5). `all`: every site |
| `--lines N,...` | all | restrict mutants to these lines (implies `--mutants`) |
| `--include-uncovered` | off | run sites on lines no test covers (old `mutate --no-coverage`) |
| `--renders` | off | React render profile: one extra Vitest/Jest run without coverage (design-react §11) |
| `--repeat N` | 1 | run level 0 N times; status changes mark tests flaky |
| `--base REF`, `--changed` | off | impact mode (§4.4): reuse the base snapshot, run only impacted tests, mutate only changed functions |
| `--base-bundle F\|URL` | – | import the base snapshot from a bundle (CI cache / R2) before impact mode |
| `--fresh` | off | ignore reusable runs (input-hash reuse, carried mutants) |
| `--plan` | off | print modules, commands and reuse decisions; with `--mutants`, the mutation sites per file and function (counts; `--verbose` lists each site, `--json` every site with its byte span; `--lines` applies), before coverage picks which run; run nothing, write no store (old `mutate --scan`) |
| `--test-command CMD` | – | `/bin/sh -c` in the root instead of the plan; must write JUnit or `go test -json` to `$CODEREFINERY_RESULTS`, coverage to `$CODEREFINERY_COVERAGE_DIR`; level 0 and `--mutants` only |
| `--no-coverage` | off | results only (then `--mutants` needs `--include-uncovered`) |
| `--max-workers N` | cores | parallel mutant workers per file |
| `--timeout-factor X` / `--min-timeout S` | 10 / 2 | mutant timeout = max(S, X × baseline) |
| `--keep-raw` | off | keep raw tool reports under `.coderefinery/work/raw/` |

Levels are cumulative data, not modes: a snapshot holds whatever layers were measured; `--per-test`
and `--mutants` may be combined (mutants then run only the tests whose footprint covers the site,
survivors are confirmed with the full module suite, so killed/survived equals a full-suite run).
Kills are confirmed too (`mutants.confirm-kills`): a test that also fails on unmutated code within the run is
never credited; it is stored as a flaky row of the mutants run and `assay`/`refine` list it as "flaky"
(Left out of the math), not as a killer. Cost: the credited killers run once per worker on unmutated code,
one re-run of each kill with its killers only (a few tests; a runner that cannot select tests re-runs only kills no
covering test made), one or two runs per mutant left with no killer.
A `<timeout>` kill is confirmed (always): the timeout is a multiple of the canary (one unmutated run, alone), so
under load a mutant whose tests end can outlast it. Each one runs again once after the parallel runs, with the timeout
raised to `--timeout-factor` × the median mutant run of its test command (never below the first); only a mutant that
times out again is a kill by timeout. A killers' run the timeout cuts short confirms nothing either way.
A module whose per-test collector cannot be set up (a missing JDK, llvm-tools or Jest config the
collector needs, or its setup failing) is measured with the plain run instead, with one note; its
footprints run is stored as an error carrying that reason (`Plan.Missing`), refine prints the reason
where it cannot judge, and the module does not fail (exit 0).
Attribution (`:killed-by`) is always on; `--fix-overlay`, `--fix-go-coverage`, `--react` behaviour
is always on (React operators apply to files that import `react`).
Incremental: a module whose **input hash** (§3.3) equals a stored run of the same layer and producer
version is reused (`python .: reused 4f1c…`), not re-run.
`--changed` still works per module (impact mode is `--base REF`; `--base HEAD` is its form for
uncommitted changes): a module holding an added, modified or
untracked file (git status; test and non-source files count, attributed to the deepest module dir)
is measured; every other module carries its stored run when its input hash matches, and is
otherwise skipped with a note (Phase 1, `internal/measure`).

### 2.3 assay (code quality; static + coverage layer)

`--only` sections, default all: `crap` (CRAP per function; React components/hooks split into
callback and handler entries, design-react §3), `dry` (function pairs), `jsx` (JSX subtree pairs),
`react` (unit metrics + renders when measured). `--top N` (0 = all) limits table rows; findings
are never truncated. `--report-only` exits 0 even with findings. `--changed/--base` lists only
findings in changed files (math still uses the whole tree). A section named with `--only` requires
its layers: missing, it exits 4 like `gate.require` (as refine). JS/TS coverage is measure's own
instrumentation, not crapper's runner, so those CRAP values are oracle deviations ("coverage
collection differs by design"); the formula is proven on crapper's own report (§7).

### 2.4 refine (test relevance; results + footprints + mutants layers)

`--only` sections, default all: `gaps` (survivors, uncovered mutants, untested branch arms with the
arm text of design-tests §6), `kills` (zero-kill, shadowed, unique, covering set), `footprints`
(re-tested dependency, only guard, same path, same assertion), `dups` (dryer pairs where both sides
are test files), `levels` (same function at several levels, keep-lower). `--group` = one row per
parametrized test. Covering set, unique and shadowing are always computed over the whole matrix.

### 2.5 Degradation: what cannot be judged without a layer

| missing layer | assay | refine |
|---|---|---|
| no store at all | CRAP N/A; a function offends at CC ≥ `thresholds.crap` (CC is CRAP's floor); dry, jsx, react static metrics complete | `dups` only; every other section prints `not judged: run coderefinery measure[ --per-test\| --mutants]` |
| coverage (`--no-coverage`, or a module failed) | as "no store" for that module's files | no untested arms; no uncovered mutants |
| coverage stale for a file (blob hash differs from the measured one) | CRAP N/A for that file, reason `changed since measure` | that file's arms and footprints left out |
| footprints | – | no `footprints` section; mutants were not narrowed (slower, same values) |
| mutants | – | no survivors, zero-kill, shadowed, unique, levels |
| renders | react table without `Runtime renders` | – |

When measure stored why a layer is missing (an error run's note: a collector that could not be set
up, coverage.py too old for `coverage json`), the reason names it instead of a measure command:
`missing footprints: java .: per-test footprints need javac (a JDK): … (level 0 data only)`.
A section that is not judged is printed with its reason and never counts as clean in `diff`
(§4.3). `gate.require` (config) turns "not judged" into exit 4; so does naming the section in
`--only` (its layers join `gate.require`: `refine --only kills` on a store without mutants exits
4, plain `refine` prints the reason and exits 0 or 3).

### 2.6 diff, history, decide, export, update, version

- `diff`: §4. `--base` default `config.diff.base` (`origin/main`, falling back to `main`).
  Without `--no-measure` it runs `measure --base` at the levels the base snapshot holds, then assay and refine.
- `history`: one row per snapshot, newest first: commit, date, functions ≥ CRAP, dup pairs, mutation
  score, survivors, offenders, suite seconds, layers. `--metric` prints one series; `--json` the lines.
- `decide`: appends events to `.coderefinery/decisions/decisions.jsonl` (§4.2). KEY = a finding key or its
  8-char short id printed next to every finding. `--why` is required; `--who` defaults to
  `git config user.email`. `list --stale` shows decisions whose key matches no current finding; `prune` revokes them.
- `export`: `--json` the snapshot (manifest, layers, findings) as one document; `--sqlite` a compacted copy
  (`VACUUM INTO`) for ad-hoc SQL; `--bundle` a single-snapshot SQLite file, gzip, to a path or an HTTP
  `PUT` URL (the users' contract: any file or URL their CI moves). Default snapshot: the working tree's.
- `update [--check]`: unchanged (selfupdate). `version`/`--version`: tool, Go, SQLite and schema versions.

### 2.7 Exit codes and output

| exit | meaning (every command) |
|---|---|
| 0 | ok; no unaccepted finding at or over a threshold |
| 1 | usage, config, git or internal error (one line `coderefinery: <msg>`) |
| 2 | cannot measure: a test or build failed, the runner wrote no results, or a required tool/plugin is missing (one line names what to install). Other modules are still stored. Also `measure` when every selected source file is unmeasured (no module: the files and reasons are listed, `cannot` in `--json`); some measured modules beside unmeasured files are a partial success (0, with notes) |
| 3 | gate failed: an unaccepted finding at/over threshold (`diff`: a regression) |
| 4 | not judged: a layer listed in `gate.require` is missing or stale |

Text on stdout (tables, worst first, each finding with its short id); progress and test output on stderr.
Machine format **JSON** (`--json`: `{"schema":1,"command","snapshot","sections","findings","not_judged"}`), not
EDN: encoding/json reads and writes it, jq/CI/the site read it, and config, history, decisions share it.

### 2.8 Config: `.coderefinery/config.json` (committed, optional)

JSON, decoded with `DisallowUnknownFields` so a typo is an error (exit 1). Rejected: TOML/YAML (no
stdlib parser; a hand parser is a second grammar to maintain), EDN (same), INI-like `k = v` (no
nesting for per-metric React limits). JSON has no comments; `"why"` strings on decisions carry
rationale instead. `--set` addresses the same dotted keys. Keys and defaults:

| key | default | key | default |
|---|---|---|---|
| `thresholds.crap` | 10 (offends at ≥) | `thresholds.dry`, `thresholds.jsx` | 0.8 (≥; upstream's 0.82 only in the oracle) |
| `dry.min-lines` / `min-nodes` | 4 / 20 | `jsx.min-elements` / `min-nodes` | 4 / 40 |
| `react.<metric>` | design-react §5 (props 7 … nested 0; elements, inline-* off) | `refine.own-coverage` / `own-score` / `same-path` | 0.8 / 0.8 / 0.9 |
| `mutants.confirm-survivors` / `mutants.confirm-kills` | true / true | `mutants.react` | true |
| `react.split` | true (callbacks own CRAP rows) | | |
| `measure.inputs` | root lock/build files (§3.3) | `measure.test-command` | `{}` (per module dir) |
| `impact.ignore` | `["**/*.md","docs/**"]` | `impact.full-run-on` | build files, lockfiles, test config, fixtures dirs |
| `paths.include` / `exclude` | `[]` / crapper's skip list | `diff.base` | `origin/main` |
| `ratchet.worsened` | `"warn"` (or `"fail"`; §4.4) | `gate.require` | `[]` (e.g. `["coverage","mutants"]`) |
| `store.keep` | 20 snapshots | `store.max-mb` / `work.max-mb` | 1024 / 4096 |

Gates per kind: CRAP ≥ threshold; dup/jsx score ≥ threshold; react metric > limit; every survivor;
every zero-kill or shadowed test; every dup-test pair ≥ `thresholds.dry`. Footprint findings, levels and
untested arms are advice (reported, never gated), as today.

## 3. The store

### 3.1 Decision: SQLite through `modernc.org/sqlite`

The one exception to stdlib-only: `modernc.org/sqlite` (v1.62.0, SQLite 3.54.1, C transpiled to Go,
runs SQLite's own test suite). Only `internal/store` imports `database/sql` and the driver
(`internal/store/imports_test.go` parses every import of the module and checks go.mod's require list);
harness/ and bench/ stay stdlib-only. Probe
(`.local/scratch/sqlite-probe`, not in the repo): `CGO_ENABLED=0` builds and cross-compiles to
linux/amd64, linux/arm64, darwin/amd64 (darwin/arm64 native); compiled in and working: WAL, STRICT
(type errors rejected), expression and partial indexes, generated columns, JSON1 + JSONB, FTS5 (incl.
trigram tokenizer), R*Tree incl. `rtree_i32`, STAT4 + `ANALYZE` + `PRAGMA optimize`, DBSTAT, math and
window functions, UPSERT/RETURNING, `VACUUM INTO`, ATTACH (10), Go scalar functions
(`RegisterDeterministicScalarFunction`). Cost: +3.0 MB stripped (minimal program 3.41 → 6.40 MB; today's
stripped binary 9.78 MB → ≈12.8 MB), 9 transitive modules (modernc libc/mathutil/memory, x/sys,
google/uuid, go-humanize, go-isatty, go-strftime, bigfft), pinned by go.sum, `go mod verify` in CI.
Speed: 1 M rows inserted in one transaction in 0.54 s; an R*Tree + bitset query over 100 k
(test, file) footprint rows in 10 ms; those rows take 4.8 MB.
Rejected: mattn/go-sqlite3 (cgo breaks the static cross-compiled releases), ncruces/go-sqlite3 (SQLite in
a wasm runtime: another VM in the binary), versioned JSON files (no indexes, hand-written overlap queries,
whole-file rewrites), bbolt/badger (KV, no planner), git notes or a committed store (bloat, conflicts).

### 3.2 Layout and git

Every CLI output lives in `.coderefinery/` (upstream's `.metrics/` name is gone):
```
.coderefinery/config.json                       config (§2.8), committed
.coderefinery/coderefinery.db (+ -wal, -shm)    the store: a rebuildable cache, never committed
.coderefinery/history/<YYYY-MM>.jsonl           append-only history (§4.1), source of truth, may be versioned
.coderefinery/decisions/decisions.jsonl         append-only decision events (§4.2), source of truth, may be versioned
.coderefinery/work/                             collector files, raw reports (--keep-raw); cleared per run
.coderefinery/work/base/                        diff's checkout of the base commit (git worktree), removed when diff ends
.coderefinery/work/basestore/                   the base snapshot diff compared with (bundle or checkout), kept for the next diff
.coderefinery/work/workers/<n>/                 mutation workers (§3.7), removed when the run ends
```
`.gitignore` (the skill prescribes exactly this; verified in a scratch repo: a plain `.coderefinery/`
line cannot be re-included, git never descends into an excluded directory):
```
/.coderefinery/*
!/.coderefinery/config.json
!/.coderefinery/history/
!/.coderefinery/decisions/
```
plus `.gitattributes`: `/.coderefinery/history/*.jsonl merge=union` and `/.coderefinery/decisions/*.jsonl
merge=union` (appends from two branches merge without conflict). When `.coderefinery/coderefinery.db` is not
ignored, every command prints that block once on stderr. Config stays inside the folder: one place for
everything coderefinery owns; the only cost, a root file being easier to spot, does not outweigh it.

### 3.3 Keys

- **snapshot** = (commit, tree hash): sha256 over sorted `(path, blob sha)` of tracked and untracked-not-ignored
  files (`git ls-files`, `git hash-object` for modified ones; outside git a sha256 walk); deterministic per clean commit.
- **run** = one layer measured for one module: (module, layer, input hash, producer version, options hash).
  Input hash = sha256 over the module dir's files, `measure.inputs` (root `go.work`, lockfiles,
  `package.json` of a workspace root, parent `pom.xml`), and local path dependencies the manifest
  names (`go.mod replace ../x`, `file:`/`workspace:` deps, Cargo `path =`), plus the toolchain line
  (`go version`, python + coverage + pytest-cov versions, node + runner version, JDK, rustc).
- Producer version: a per-layer integer bumped when a collector's semantics change; the tool version is recorded, not a key.

### 3.4 Schema (STRICT tables; `PRAGMA user_version` = schema version 1)

Frozen on Day 0 in `internal/store/migrations/001_schema.sql` (summary and Go API: `internal/store/README.md`).
Columns as built; `NOT NULL` defaults and CHECKs omitted here:
```sql
meta(key TEXT PRIMARY KEY, value TEXT)                                -- created_by, migrated_by, schema
snapshot(id INTEGER PRIMARY KEY, commit_sha TEXT /*'' outside git*/, tree_hash TEXT, dirty INT, tool TEXT, created TEXT, complete INT, UNIQUE(commit_sha, tree_hash))
module(id INTEGER PRIMARY KEY, dir TEXT, lang TEXT, tool TEXT, UNIQUE(dir, lang))
run(id INTEGER PRIMARY KEY, module_id INT REFERENCES module, layer TEXT CHECK(layer IN ('results','coverage','footprints',
    'mutants','renders')), input_hash TEXT, producer INT, options TEXT /*canonical json*/, tool TEXT, status TEXT /*ok|failed|error*/,
    note TEXT, seconds REAL, created TEXT, complete INT, UNIQUE(module_id, layer, input_hash, producer, options))
snapshot_run(snapshot_id INT REFERENCES snapshot ON DELETE CASCADE, run_id INT REFERENCES run ON DELETE CASCADE, carried INT, PRIMARY KEY(snapshot_id, run_id)) WITHOUT ROWID
file(id INTEGER PRIMARY KEY, path TEXT UNIQUE)
file_version(id INTEGER PRIMARY KEY, file_id INT, blob TEXT, lines INT, UNIQUE(file_id, blob))
func(id INTEGER PRIMARY KEY, fv_id INT, ns TEXT, name TEXT, form TEXT, start_line INT, end_line INT, start_byte INT, end_byte INT,
     cc INT, digest TEXT, UNIQUE(fv_id, ns, name, start_line))
func_span USING rtree_i32(id, fv_lo, fv_hi, line_lo, line_hi)        -- changed line -> enclosing function (trigger-maintained)
unit(id INTEGER PRIMARY KEY, fv_id INT, ord INT, uid TEXT, kind TEXT, line INT, col INT, end_line INT, end_col INT, to_line INT,
     arm INT, arms INT, type TEXT, UNIQUE(fv_id, ord), UNIQUE(fv_id, uid))   -- ord append-only per file version
unit_span USING rtree_i32(id, fv_lo, fv_hi, line_lo, line_hi)        -- line range -> units (trigger-maintained)
test(id INTEGER PRIMARY KEY, run_id INT, key TEXT /*testresult id*/, locator TEXT, file TEXT, suite TEXT /*json*/, name TEXT, base TEXT,
     parent INT, status TEXT, duration REAL, flaky INT, failure TEXT, UNIQUE(run_id, key))
cov(run_id INT, fv_id INT, granularity TEXT, exec BLOB, hit BLOB, units BLOB, taken BLOB, PRIMARY KEY(run_id, fv_id)) WITHOUT ROWID
cov_method(run_id INT, fv_id INT, name TEXT, line INT, covered INT, missed INT)            -- JaCoCo instr.; Cloverage forms alike
footprint(test_id INT, fv_id INT, lines BLOB, units BLOB, setup_lines BLOB, setup_units BLOB /*schema 2*/, PRIMARY KEY(test_id, fv_id)) WITHOUT ROWID
target(test_id INT, fv_id INT, line INT /*0 = whole file*/, name TEXT, func_id INT NULL, PRIMARY KEY(test_id, fv_id, line)) WITHOUT ROWID
mutant(id INTEGER PRIMARY KEY, run_id INT, func_id INT, site TEXT, line INT, start_byte INT, end_byte INT,
       op TEXT, original TEXT, replacement TEXT, label TEXT, outcome TEXT CHECK(outcome IN ('killed','survived','uncovered')),
       sentinel TEXT, narrowed INT, carried_from INT, nth INT /*schema 4*/, UNIQUE(run_id, func_id, site))   -- sentinel ''|'<timeout>'|'<build>'
kill(mutant_id INT, test_key TEXT, PRIMARY KEY(mutant_id, test_key)) WITHOUT ROWID
render(run_id INT, path TEXT, ns TEXT, component TEXT, renders INT, mounts INT, updates INT, total_ms REAL, max_ms REAL, PRIMARY KEY(run_id, path, component))
finding(id INTEGER PRIMARY KEY, snapshot_id INT, layer TEXT, kind TEXT, key TEXT, short TEXT, severity TEXT, file TEXT, line INT,
        value REAL, threshold REAL, over INT, detail TEXT /*json*/, UNIQUE(snapshot_id, key))
not_judged(snapshot_id INT, layer TEXT, section TEXT, reason TEXT, PRIMARY KEY(snapshot_id, section))
decision(seq INTEGER PRIMARY KEY, key TEXT, verdict TEXT, who TEXT, why TEXT, at TEXT, expires TEXT, commit_sha TEXT, src TEXT, line INT, UNIQUE(src, line))
history(seq INTEGER PRIMARY KEY, at TEXT, commit_sha TEXT, tree_hash TEXT, branch TEXT, event TEXT, tool TEXT /*schema 3*/, layers TEXT, totals TEXT /*json*/,
        src TEXT, line INT, UNIQUE(src, line))
text_import(path TEXT PRIMARY KEY, size INT, sha256 TEXT, lines INT)
search_doc(id INTEGER PRIMARY KEY, kind TEXT /*test|finding|decision*/, key TEXT, text TEXT, UNIQUE(kind, key))
search USING fts5(key, text, content='search_doc', content_rowid='id', tokenize='trigram')  -- triggers on test, finding, decision
```
Indexes: `test(key)`, `kill(test_key)`, `mutant(func_id, site)`, `footprint(fv_id)`, `cov(fv_id)`, `finding(kind, key)`,
`finding(short)`, `decision(key, at)`, expression indexes `history(json_extract(totals,'$.crap_over'))` and the other
history totals `history` prints. Bitsets are little-endian, bit k = line k or unit ordinal k, trailing zero bytes
trimmed; Go scalar functions `bits_any(a,b)`, `bits_count(a)`, `bits_and_count(a,b)`, `bits_has(a,k)`, `bits_or_count(a,b)`,
`bits_jaccard(a,b)`, `bits_and(a,b)`, `bits_or(a,b)` and the aggregate `bits_union(a)` do overlap, Jaccard (same path),
union and own-coverage in SQL. `ANALYZE` when the first snapshot completes; `PRAGMA optimize` on close after a write.

Day 0 changes to the first draft, each forced by building it: `snapshot.commit_sha` is `''` outside git (a NULL
never conflicts, so UNIQUE would not dedupe); `run` records `tool` and a one-line `note` (degradation, cannot-measure
reason); `cov_unit` merged into `cov`, which now also stores the unit **universe** the tool reported (coverage.py with
and without arcs, Go blocks and Istanbul arms differ per run, not per file); `unit.uid` keeps the collector's unit id
(footprints name units by it) and ordinals are append-only per file version so stored bitsets stay valid; `unit.of`
is `arms` (OF is an SQL keyword); `test` keeps `locator`, `suite`, `name` so `testresult.Case` round-trips; `target`
keeps file-level targets (line 0) and lines not yet resolved to a function; `kill` joins on the canonical test id,
because a mutants run is carried independently of the results run whose test rows it would name; `mutant.label`
(React operators); `func` keeps byte spans (mutate needs them); `finding.severity`; `not_judged.layer` (assay and refine
each replace their own rows); `history.branch`/`layers` (they are in the line); the FTS table is external-content over
`search_doc`, kept by triggers, so a key is indexed once however many runs hold it.

### 3.5 Writes, atomicity, invalidation, size

- Open: `journal_mode=WAL`, `foreign_keys=1`, `busy_timeout=5000`, `auto_vacuum=INCREMENTAL` at creation (plus a
  `VACUUM` of the empty file: the WAL switch already wrote page 1). Writes go through one connection that begins
  `IMMEDIATE`; reads through a `query_only` pool. A process that only reads never takes the write lock: text is
  re-imported only when a file changed, and `PRAGMA optimize` runs on close only after a write.
  Tests run with **no** transaction open; each module's layer is parsed in memory, then written in one
  `BEGIN IMMEDIATE` transaction with `run.complete=1` last. The snapshot gets `complete=1` when measure
  ends. Readers use only complete runs, so a crash leaves the previous state; WAL lets assay read during a measure.
- Carrying = a `snapshot_run` row pointing at an existing run (`carried=1`): zero copy.
- Mutants carry per site when the function digest is unchanged **and** every killer test's key still
  exists with an unchanged test-file blob; survivors carry only when no test whose footprint covers the
  site (no footprints: no test file of the module) changed. Everything else re-runs. A site is matched
  to its previous row by its function (path, namespace, form, rank among the form's functions), its line
  counted from the function's first line and its mutation, numbered only among equal ones on that line;
  never by which other sites the previous run stored (an impact run stores only those it judged). Equal
  mutations on one line the previous run stored only some of match none.
- Invalidation: different input hash or producer ⇒ new run; schema older ⇒ embedded migrations
  (`internal/store/migrations/NNN_name.sql`, one transaction, `user_version` bumped); schema newer ⇒ exit 1
  `store built by a newer coderefinery`; a migration script failing on the data, or a file that is not a database or
  is corrupt, renames the DB to `coderefinery.db.broken-<ts>` and rebuilds (it is a cache; history and decisions
  re-import from text). Busy, locked and I/O errors never do: renaming a store another process uses would lose it.
- Size: after measure, drop snapshots beyond `store.keep` (newest kept; the current base kept), delete
  unreferenced runs and file versions, `PRAGMA incremental_vacuum` when freelist > 25 %, `VACUUM` when
  `page_count × page_size` exceeds `store.max-mb` (the same number DBSTAT sums, without the scan).
  Raw reports are never stored (normalized only) unless `--keep-raw`, and then only in `work/`.

### 3.6 DB ↔ text consistency (history, decisions)

Text is the source of truth; the tables are an index. Write: append the JSON line to the file
(`O_APPEND`, one `write`, fsync), then insert the row and update `text_import` in one transaction.
Open: for each `history/*.jsonl` and `decisions/*.jsonl`, compare (size, sha256) with `text_import`;
when only appended (stored prefix hash still matches) import the new lines, otherwise re-import that
file. A crash between the two steps, a `git checkout`, a union merge or a hand edit all converge on the
next open. Deleting the DB loses only measured data.

### 3.7 Mutation workers inside the project (`.coderefinery/work/workers/`)

- Shape: a worker mirrors the root (Cargo finds the mirrored workspace root first; `../x` resolves), copies
  source and test dirs (`cp -c` / `--reflink=auto`, else a copy), links only dependency dirs (`node_modules`,
  `.venv`, build caches) and never mirrors `.coderefinery/`, so workers do not nest. The canary stays (§6 bug 5).
- Discovery in the real tree: Go `./...` skips dot dirs; Cargo, Maven, Gradle list members; pytest's default
  `norecursedirs` has `.*` and measure adds `--ignore=.coderefinery` (a project's own list replaces the
  default); Vitest `--exclude '.coderefinery/**'` (appends) and the same in the generated configs'
  `coverage.exclude`; Jest its resolved `testPathIgnorePatterns` (`--showConfig`) plus `/\.coderefinery/`;
  Mocha `--ignore '.coderefinery/**'`; node:test explicit globs. Every real-tree run (suite, per-test,
  renders) happens **before** workers exist, and a result whose file is under `.coderefinery/` is dropped
  with a note. tsc, eslint and IDE watchers are the user's to exclude (README note).
- Size and cleanup: ≤ `--max-workers` workers, fewer when copies would pass `work.max-mb`; each is deleted when
  its file is done. Cleanup removes exactly `<root>/.coderefinery/work/workers`, a path built from constants
  and checked to lie inside the root (never from config or input), at the start and end of every run:
  `store.ClearWork(root, store.Workers)` (also `store.Raw`, `store.Work`), which refuses a relative root and any
  symlink on the way, `.coderefinery` included.
- Isolation: each worker's runs get `TMPDIR`, `TMP` and `TEMP` = `<system temp>/coderefinery-worker-<hash of
  the worker path>`, so two workers' tests writing one temp path cannot fail each other (benchmarks 2026-11-09
  bug 2). Not inside the worker: a test's temp project would then sit in the user's git repository and under
  `.coderefinery/` (the ratchet's own canary failed that way). Emptied when the worker is made and after a
  killed run, removed with the workers; entries are removed through an `os.Root` on the dir. A run is its
  own session; on timeout or interruption (SIGINT/SIGTERM cancel measure's context) its whole process tree
  is stopped, walked by parent pid and killed group by group, since a runner such as nextest gives each test
  its own process group (bug 1).

## 4. History, decisions, ratchet, diff

### 4.1 History line (schema 1)
`{"schema":1,"at":"…","commit":"…","tree":"…","branch":"main","event":"measure|assay|refine|diff","tool":"v0.3.0",
"layers":["results","coverage","footprints","mutants"],"totals":{"functions":…,"crap_over":…,"dup_pairs":…,
"jsx_pairs":…,"react_violations":…,"mutants":…,"killed":…,"survived":…,"score":…,"tests":…,"zero_kill":…,
"shadowed":…,"suite_s":…,"regressions":…}}`, appended by each command to `<YYYY-MM>.jsonl`.
`history` folds to the latest line per (commit, tree). `tool` (schema 3, `003_history_tool.sql`) is the version
that wrote the line. assay and refine write a finding-kind total only for the kinds they judged (0 = judged,
clean; `uncovered`, `untested_arms`, `dup_test_pairs` and the advice kinds beside the keys above), so the latest
assay and refine line of a snapshot say what was judged: `decide prune` and the diff read that
(`history.Judged`).

### 4.2 Decisions
Events: `{"schema":1,"key":"crap:src/shop/cart.py#shop.cart.Cart/total","verdict":"accept|revoke","who":"…","why":"…",
"at":"…","expires":"2027-01-31"|null,"commit":"…"}`; state = last event per key. Accepted findings print
`accepted (who: why)` and never gate; expired ones gate again. Only `decide` writes; review is the PR diff.

### 4.3 Finding keys (line-number-free, so they survive edits)

| kind | key |
|---|---|
| `crap` | `crap:<file>#<ns>/<name>` (React entries: `<unit>#useEffect#1`, `<unit>.onX`) |
| `dup`, `jsx`, `dup-test` | `<kind>:<a>|<b>`, a/b = `<file>#<ns>/<name>` (jsx: `<file>#<unit>>tag path`), sorted |
| `react` | `react:<file>#<unit>#<metric>` |
| `survivor`, `uncovered` | `<kind>:<file>#<ns>/<form>#<op>:<original>→<replacement>#<n>` (n = ordinal among identical sites in the form, every site of the file counted: `mutant.nth` - 1, schema 4; rows before it are numbered from the stored ones) |
| `zero-kill`, `shadowed` | `<kind>:<test key>` |
| advice kinds | `retested:…`, `only-guard:…`, `same-path:…`, `same-assertion:…`, `arm:…`, `level:…` |

Renames: `git diff -M` maps base paths to head paths before keys are compared.

### 4.4 diff algorithm
1. B = merge-base(HEAD, base). Base snapshot S_B: a clean snapshot of B in the local store that assay
   and refine judged (their history lines, or stored rows), else `--base-bundle`, else the last diff's
   `work/basestore` for the same B, tool and config, else measure B in a `git worktree` under
   `.coderefinery/work/base` (slow; printed), seeded with the store's unjudged snapshot of B so
   measure carries its runs, assayed and refined with the head's config, kept in `work/basestore`.
2. Change set: `git diff -M -U0 B` (plus working tree) → per file the head-side changed lines, the
   base-side deleted/modified lines and a base→head line map from the hunks.
3. Impact (Phase 4): run tests that (a) are new or in changed test files, (b) have a base footprint
   touching a base-side changed line (`unit_span`/`func_span` R*Tree + `bits_any`; a pure insertion
   uses its enclosing base function), (c) have no footprint in S_B. Run the **whole module** when a
   changed file matches `impact.full-run-on`, is not a source file and not in `impact.ignore`, or the
   module's language has no per-test collector. Unselected tests' results and footprints are carried,
   remapped through the line map. Mutants: sites in functions whose digest changed, plus the carry rules of §3.5.
   Built (`internal/impact`, `measure/impact.go`), with what building it forced: (b) widens a hunk to
   every base function enclosing it (crap's readers on `git show B:path`), so a carried test never ran a
   changed function and its lines map; lines outside functions match line by line (`TestsTouching`).
   Added: (d) tests using a deleted file; a changed test helper no test lives in runs the whole module
   (which tests import it is not recorded); a changed, added or renamed source file whose coverage only
   a run can tell gets one anchor test (the cheapest), JS/TS one that loads each changed file (Istanbul
   reports loaded files only). Python selection is a deselect plugin, so collection (import-time
   coverage) is whole. Carried coverage = run ∪ carried footprints ∪ what S_B ran outside every test;
   units map by structure at the mapped lines; JaCoCo method counters only when they cannot mix; any
   row that does not map exactly runs the whole module (the note names it). A bundle of an ancestor of
   HEAD is a valid base. Mutants in impact mode: only functions the change touches run; a kill carries
   while its killers exist and none is new or in a changed test file, a survivor while no such test
   covers it; a site S_B never judged is left out (a base without mutants mutates changed functions
   only). Proven: `TestImpactSelectionIsEquivalentToAFullRun` (§7); against a base that is itself an
   impact run (CI's chain): `TestImpactChainMutatesOnlyTheChangedFunctionAgainstAnImpactBase`.
4. assay + refine on the head snapshot (whole tree, carried data included).
5. Classify each head finding over threshold against S_B's findings by key: **new** (absent or under
   threshold in base) → regression; **worsened** (both over, head worse; also a lower mutation score of a
   function, a test newly shadowed) → `ratchet.worsened`: `warn` (default) reports it and passes, `fail` exits 3;
   **fixed** (base over, head not) → improvement; **improved** (both over, head better) and
   **unchanged** are listed; accepted keys (the head key or its base key before a rename) never gate
   and are listed. **newly judged** (owner decision 2026-11-09): a head survivor that would be new, in a
   function S_B has no mutant of (never mutation-tested there; the function is the longest head
   mutation-score Ref its key starts with, S_B's refs moved through the rename map), is new only on a
   line the change added or modified (the hunks); on any other line it is newly judged: listed (text
   section, the `newly judged` count, class `newly-judged` in `--json` and the history line), never
   gating, whatever `ratchet.worsened`. Once S_B has mutants of the function the rules above apply. Only
   survivors need it: a file S_B has no coverage for leaves S_B's crap section not judged (assay), which
   is the one-sided section rule below; the static kinds are judged everywhere; a test the base never
   saw kill anything is already zero-kill there. A function moved to another file keeps its finding
   when it is the only candidate (same kind and subject). A gate section not judged in head but judged in base is not judged
   (exit 4, with the measure command; built so: the head is measured at the base's levels, so a
   missing head layer means `--no-measure` or a failed collector, and the hint is the fix); not
   judged in base ⇒ head findings of that kind in changed code count as new, the others are not
   judged (exit 4); not judged on both sides blocks only through `gate.require`.
6. Exit 3 on any regression, else 4 on a section not judged as above. No separate baseline file: the base snapshot **is** the baseline, so main's
   published snapshot tightens it as improvements merge.

CI (coderefinery's own, built: `ci.yml` job `ratchet`, docs/release.md "Store bundles"): main runs
`measure --per-test` (with main's previous bundle: `--base <latest> --base-bundle <file> --mutants`,
impact mode) + assay + refine and `export --bundle`; wrangler (API token) uploads it to
`coderefinery-releases` at `stores/<commit>.bundle` (+ `stores/main/latest`, `stores/main/index`, last 30
kept); PRs download the merge-base bundle the same way and run `diff --base-bundle <file>`. Mutants run only in
functions a push or pull request changed (a first publish without a previous bundle has none: all 14k
sites would run), with `mutants.confirm-survivors=false`; a weekly schedule re-measures against last
week's bundle (`main/weekly`) with survivors confirmed. The planned weekly `--fresh --mutants=all` does
not fit GitHub's 6 h job limit (14,340 sites × ~35 s on 4 workers ≈ 35 h).
**Guard**: the public Pages Function `site/functions/dl/[[path]].ts` serves that bucket; an explicit
`stores/` check and its `KEY` allowlist (`latest.json`, `vX.Y.Z/<file>`) 404 `stores/…` without a bucket
read; `tests/dl_test.mjs` checks `GET`/`HEAD /dl/stores/<x>`. Users' CI keeps the plain file/URL contract.

## 5. Mapping from the old surface (removed in Phase 2)

| old | new |
|---|---|
| `crap` | `measure` + `assay --only crap` |
| `crap --no-coverage` | `assay` with no store (CC-only gate) |
| `crap --use-existing-coverage`, `mutate --use-existing-coverage/--reuse-coverage`, `react --use-existing-coverage` | gone: every analysis reads the store |
| `crap/mutate/react --coverage-command` | `measure --test-command` |
| `crap --threshold N` (9.9999 idiom) | `thresholds.crap` (offends at ≥; default 10) |
| `crap --branches`, `mutate --branches` | `refine --only gaps` (arm reasons always shown) |
| `-s/--source-root` | `paths.include` or positional paths |
| `dry`, `dry --min-lines/--min-nodes/--threshold`, `--format/--edn/--text` | `assay --only dry`, config keys, `--json` |
| `dry --jsx*` | `assay --only jsx` (always on for TSX/JSX), `jsx.*` keys |
| `dry --tests` | `refine --only dups` |
| `mutate` / `--mutate-all` / `--since-last-run` / `--lines` | `measure --mutants` / `=all` / default / `--lines` |
| `mutate --scan` | `measure --mutants --plan` |
| `mutate --no-coverage` | `measure --mutants --include-uncovered` |
| `mutate --attribute`, `--fix-overlay`, `--fix-go-coverage`, `--react` | always on |
| `mutate --test-command/--timeout-factor/--min-timeout/--max-workers/--verbose` | same flags on `measure` / global |
| `mutate --mutation-warning` | dropped (`--plan` shows the count) |
| `test`, `--repeat`, `--no-coverage`, `--test-command`, `--changed` | `measure` with the same flags |
| `test --footprints` / hidden `--go-exec` | `measure --per-test` / hidden `__go-exec` |
| `tests`, `--group`, `--changed`, `--own-coverage/--own-score/--same-path` | `refine`, same flags, `refine.*` keys |
| `react`, `--crap`, `--max-*`, `--profile` | `assay --only react`, `thresholds.crap`, `react.*`, `measure --renders` |
| `.metrics/*.edn`, `.metrics/tests/`, `.metrics/mutate/`, `react-profile/` | `.coderefinery/coderefinery.db`; `export --json` |

**Delete** (dead after the Phase 2 cut; confirm each with `go vet` + an unused-symbol pass):
`internal/cliutil` (argparse emulation), every `ParseArgs/Main` and help text in crap, dry, mutate
(`help.go` with its sha256 header), testrun, testreport, react; the upstream-format writers
`crap.FormatReport/RenderEDN`, `dry.FormatText/RenderEDN/RenderJSXEDN`, `mutate/report.go`,
`mutate/metrics.go` + `mutate/edn.go` (snapshot EDN), `testrun/runs.go` (runs.edn), `testreport`
`FormatReport/RenderEDN`, `react` `RenderEDN/WithRenders`, `branch/report.go`, `footprint` arms.edn
writer, `internal/edn`, `internal/pyjson` (json.dumps ids), the `pyfmt` printing helpers (keep
`Round`), `coverage.LoadBundle`'s report globbing and `coverage/runners.go` crapper runners (merged
into the measure plan), the upstream-quirk paths kept only for parity (C1 errno emulation, M1/M8/M9
default-off branches, `target/mutator-backup` restore), and in harness/ `internal/textdiff`, stdout/stderr
normalisation and raw-equality.
**Reuse unchanged**: `syntax`, `lang/*`, `source`, `discover` (selection, `Select`), `model`, crap
readers + `Complexity/Score/RoundMetric` + `branchpoints.go`, coverage parsers and key matching
(`ParseLcov/GoProfile/Jacoco/Istanbul/LlvmCov/CoveragePyJSON`, `SelectKey`; run once at measure time),
`branch` mapping, dry engine (`Normalize/Fingerprints/FindDuplicates/JSXInFiles`), mutate engine (sites,
`react_sites`, workers, runner, `functions.go` digests, attribute), `testplan`, `testresult`, testrun plans
and reporters, all `footprint` collectors + `Analyze` + assertion finders, `testreport.Analyze/Matrix`
(cover, levels), react analysis/props/types/profile hook, `selfupdate`, `treediff`, `tools/*oracle`.

## 6. The eight tool bugs of the 2026-11-07 benchmark

| # | bug | fixed by | Phase 1 status |
|---|---|---|---|
| 1 | flask: unfiltered `test` passes `--cov=docs,src`, coverage empty | the single Python plan emits one `--cov=<root>` per source root; regression fixture with two roots | fixed (`plan_python.go`, `PythonSourceRoots`). flask `measure` at the root: 494 results, coverage for 25 files (before: "no coverage") |
| 2 | a stray `.js` without `package.json` fails `test` for the whole repo | a source file with no project marker is recorded as unmeasured (note + `not_judged`), never a module failure; module failures are isolated (exit 2 names the module, others stored) | fixed: the JS/TS plan's `ModuleOf` returns no module for a file with no `package.json` above it (`TestTypescriptModuleOfLeavesAFileWithoutPackageJSONUnmeasured`). commons-cli `measure` at the root: exit 0, the two `src/site` scripts are listed as not measured (before: exit 1 for the whole repo) |
| 3 | the project's own JaCoCo `prepare-agent` doubles the agent | the Java plan detects `jacoco-maven-plugin` `prepare-agent` in the reactor poms and reuses that agent (its `destFile` via `-Djacoco.destFile`), composing the footprint listener into the same `argLine` | fixed: when the POM chain names the plugin, `mvn help:effective-pom` decides; a bound, unskipped `prepare-agent` is reused (no agent of ours, report at its version, the listener in its `argLine`, its explicit `propertyName` honoured; `TestJavaPlanReusesTheProjectsOwnJacocoAgent`). commons-cli without `-P!jacoco`: 1002 results, 34 covered files, footprints for every case (before: two agents, `duplicate class definition for java.lang.$JaCoCo`, 0 results) |
| 4 | Rust workspace members miss nextest's JUnit file | the Rust module is the workspace (`cargo metadata` → `workspace_root`, `target_directory`); results split per package by test binary id | fixed without `cargo metadata`: `testrun.RustWorkspaceRoot` reads the nearest `[workspace]` manifest that does not exclude the crate; integration tests are named by their member file (`crates/x/tests/y.rs`) and targets resolve in the member crate (`TestRustPlanMeasuresAWorkspaceFromItsRoot`). One module per workspace; per-package splitting is not needed for the store. ripgrep `measure` at the root: 437 results and 67 covered files from one run (before: `crates/globset` recorded 0 results); `fuzz/`, a separate workspace, is its own module |
| 5 | mutate's overlay breaks path-resolving tests (flask) and Jest collects worker copies (ts-pattern) | workers copy source and test dirs, link only dependency dirs, and are excluded from every runner's discovery (§3.7); and a **canary**: the baseline runs in an unmutated worker and is diffed against the stored results, any worker-only failure is excluded from attribution and reported, instead of crediting every mutant | mutate owner. The plans exclude `.coderefinery` from discovery: pytest `--ignore`, Vitest `--exclude`, Jest resolved `testPathIgnorePatterns` + `/\.coderefinery/`, Mocha `--ignore`; generated hook files under `.coderefinery/` are never coverage sources |
| 6 | the JS footprint fallback compares mapped with unmapped statics | the hook's statics are source-mapped (one mapping function) before comparison with the rerun's `coverage-final.json` | fixed: every statics copy goes through one mapping function and an Istanbul arm's id is its mapped location (`type@line#rank.arm`), so hooks, reruns and the coverage layer name an arm alike; an arm only a rerun has is left out with a note. Also on ts-pattern: repeated describe+title cases stay distinct (`title #2`, Base = the first), and Jest titles holding `$'`/`$&` are kept (a generated wrapper around jest-junit, which fills its templates with `String.replace`). ts-pattern `measure --per-test`: 467 results (Jest's count; before 456), 467 footprints (before: none, "two test files saw different instrumentation") |
| 7 | the Rust target reader does not follow `pub use` re-exports | targets resolve through the crate's re-export table built from crap's Rust module reader | fixed: a table of each module file's top-level `pub use` (chains, aliases; trait default methods by their module). bytes `measure --per-test`: targets for 180 of 1057 tests (before: 2; most of the rest are the 876 cases a macro generates in `tests/test_buf.rs`, whose bodies the reader does not expand). The same gap in JS barrels (`export { f } from`, `export *`, a re-exported namespace) is fixed too: ts-pattern targets resolve for 331 of 467 tests (before: 0) |
| 8 | `mutate --use-existing-coverage` after `test` finds no coverage | gone by construction: mutants read the coverage layer of the store | measure side done: every plan's `Coverage` writes the coverage layer with the footprint collector's unit ids (Go blocks keyed by repo path through `go.mod`, the old opt-in `--fix-go-coverage` being the only behaviour; Istanbul arms; llvm-cov regions; JaCoCo lines, branch counts and method counters). Reading it for mutants is the mutate owner's |

Measurement noise classes of the benchmark, and where they go: **Go fuzz seeds** (fzf: 85 of 90
shadowed cases) are stored as cases whose `base` is their fuzz target (`FuzzX/seed#N`, corpus file
names; `TestGoJSONFuzzSeedsShareTheirTargetAsBase`): folding them by default is **refine's (Phase
2)**, measure keeps one row per seed so kills stay per seed. **pytest fixture setup** (flask: 797 of
803 re-tested rows are `get_debug_flag` and `Flask.__init__`, run by every app fixture): the
footprint must keep setup lines (a mutant there is killed by the test, and narrowing needs it), and
coverage.py contexts already split `|setup` from `|run`; telling setup-only functions apart needs a
setup bitset per footprint (a schema migration) and the refine rule that a function reached only in
setup is not "re-tested". **Phase 2 (refine)**, together with the schema change.

Phase 2 status (refine, `internal/refine`):

| noise class | fix | proof |
|---|---|---|
| Go fuzz seeds | refine folds a case whose base is a `Fuzz*` target onto that target by default (one row, kills = union, `cases` = seeds); `--group` folds every case | `TestFuzzSeedsAreOneRowPerFuzzTarget` (three seeds: one shadowed `FuzzMatch` row, no seed row) |
| pytest fixture setup (flask re-tested / only-guard rows) | schema 2 (`002_footprint_setup.sql`): `footprint.setup_lines`/`setup_units`, what only `\|setup`/`\|teardown` contexts ran; the Python helper and `BuildPython` fill them (`ProducerFootprints` 2); the footprint analysis leaves setup-only code out of a test's dependencies and its same-path Jaccard | `TestFixtureOnlyCodeIsNotADependencyOfTheTest`; `fixtures/python-setup` e2e (`TestRefineLeavesFixtureSetupOutOfReTests`): 0 re-tested rows, 2 with the setup bitsets cleared |
| flask "same path through a constructor" | the same rule: two tests sharing an app fixture no longer share its setup units in the Jaccard | as above (the analysis' Jaccard reads run-phase units only) |
| commons-cli empty `@Disabled` overrides in dup tests | refine's `dups` drops empty bodies and disabled tests (`@Disabled`, `@Ignore`, `#[ignore]`, pytest/unittest skip) before pairing | `TestDupsSkipEmptyAndDisabledStubs`, `TestIsStubShapes` |
| flaky kills (final benchmark bug 2) | `mutants.confirm-kills`: killers re-run unmutated in every worker at once; a flaky test loses its kills and is listed as "flaky" | `internal/mutate` confirmKills tests |
| worker-only failures (bug 5) | the canary's worker-unstable tests, and failing or skipped tests, are listed apart ("Left out of the math") and are no row | `TestWorkerUnstableTestsAreListedApartAndLeftOutOfTheMath` |

Still open: a kill that reached the mutant only through a fixture still counts in `kills` (on
`fixtures/python-setup` the route's own unit test is shadowed by a request test whose fixture
routes `/`); excluding fixture-only kills from the covering set changes what "shadowed" means and
needs per-test phase data in the kill matrix (Phase 4 narrowing knows the footprints, not the
phase that ran the site).

## 7. Testing

- **Value oracle (harness/, built)**: `harness/cmd/oracle` (`harness/run.sh`; `cmd/compare` and the
  stdout goldens are deleted). `record` runs upstream (pinned) and projects its `.metrics` EDN to
  `harness/values/<tool>/<fixture>/<variant>.json`, case by case from `harness/oracle.txt`; the default
  check runs, through the store adapter, `measure [--mutants=all] [--include-uncovered]`, `assay --only
  crap|dry` and `export --json`, and projects to the same sets (cases listed in
  `harness/oracle-deviations.txt` pass as DEVIATION):
  CRAP `(ns, name) → (cc, coverage, crap)` at 4 dp over non-React-split rows (oracle passes
  `--set react.split=false`); dryer `{a|b} → score` at the variant's threshold/min-lines/min-nodes;
  mutator `(file, form, start, end, original, replacement) → outcome`, React operators filtered out
  (`measure --mutants --plan --json` names exactly the sites of upstream's `--no-coverage` values on
  fixtures/python and fixtures/go: `TestMeasureMutantsPlanListsUpstreamsSites`). Exit/stdout/stderr/raw-bytes
  columns, normalisation and `textdiff` are deleted; `-float-tol`, `-live`, timeouts (`--min-timeout 300` /
  `--timeout-factor 1000`) stay. Variants are those that change values (crap coverage, upstream-coverage and
  no-coverage, dry default and loose, mutate full and include-uncovered) over the fixtures `oracle.txt`
  lists; the bench parity check (benchmarks §5) uses the same projection.
- **Store**: crash between run write and snapshot completion, concurrent reader during measure, migration
  N-1→N, newer-schema refusal, GC, deterministic keys (same tree ⇒ same snapshot), text re-import after
  append, rewrite, union merge and DB deletion.
- **e2e per layer** (cmd/coderefinery, existing fixtures): measure on `fixtures/*-tests`,
  `*-footprints`, `react`, `react-jsx`; assay on `fixtures/react` reusing today's exact rows; refine
  reusing `tests_e2e` and footprints e2e expectations as JSON assertions; one regression fixture per
  bug in §6.
- **Equivalence (the ratchet's safety net)**: on a scripted git repo (`testutil.InitRepo`), `measure
  --base` (impact + carry) and `measure --fresh` must yield identical findings; diff cases: new CRAP, new
  dup, new survivor, new shadowed test, improvement, accepted, expired, rename. Built as
  `cmd/coderefinery/impact_e2e_test.go`: per footprints fixture (python, go with `--mutants`; ts, java,
  rust) a shared-dependency change, a test-only change, a rename and a new uncovered file; the stored
  layers (results, coverage, methods, footprints, targets, mutants) and the assay/refine findings equal
  a full run's on an empty store, the base read from a bundle; which of two tests killing the same
  mutants is shadowed is compared by count only (the covering set breaks that tie by duration, which
  differs between any two runs).
- Tests assert named values (fluent expectations on rows and keys), not counts alone, plus a smoke run of the binary.

## 8. Build plan (package ownership; freeze the interfaces first)

Day 0, one owner freezes `internal/store` schema v1 + types and `internal/findings` (Finding, Key, Kind, Short).

| phase | packages (one owner each) | done when | docs/skill/site |
|---|---|---|---|
| 1 store + measure | `internal/store` (DB, migrations, bitsets, text import, GC); `internal/measure` (absorbs testrun run loop, coverage runners, levels, input hashing, `--plan`); per-language plan owners for bugs 1–4, 6, 7 (`internal/measure/plan_<lang>.go`, `internal/footprint/*`); `internal/mutate` reads coverage/footprints from the store, writes the mutants layer, overlay bug 5; `internal/cli` + `internal/config` + `cmd/coderefinery` (new dispatch beside the old commands); harness `cmd/oracle` (mutate values first) | measure writes every layer on all fixtures; oracle mutate values pass | ARCHITECTURE (packages, store), README "Measure" section, design-tests/footprints CLI sections pointing at measure; old commands still documented |
| 2 assay + refine, **the cut** | `internal/assay` (crap, dry, jsx, react over the store); `internal/refine` (testreport + footprint analysis + gaps + dup tests); `internal/report` (text tables, JSON); harness crap/dry oracle; delete §5 list and old commands | oracle values pass for crap/dry/mutate; e2e green; dead-code pass clean | README usage, DEVIATIONS→oracle deviations, skill SKILL.md + references (gate order measure → assay → refine, the gitignore block), site copy, bench runner; release **v0.2.0** with the launcher pin |
| 3 history, decide, diff, export | `internal/history`, `internal/decisions` (name clash: crap's branch "decisions" become `branch points` in code), `internal/diff` (git hunks, line map, rename map, classification), `internal/export` (json, sqlite, bundle + HTTP PUT/GET) | diff cases of §7 pass | README ratchet/decide, skill rule: never `decide accept` without the user's say-so |
| 4 CI impact | `internal/impact` (selection, carry + remap), measure `--base/--base-bundle`, per-test mutant narrowing for every collector, `.github/workflows/ci.yml` dogfooding (R2 `stores/` via wrangler), `/dl` 404 test for `stores/` | equivalence test passes; CI on a PR runs < full suite | CI guide in README, release.md (bucket layout), site "CI" copy |

Status (2026-11-09): Phase 4 is built: impact selection, carry and remap, `measure --base/--base-bundle`,
diff measuring the head in impact mode (its base checkout linking the head's dependency dirs), Maven
and nextest mutant narrowing; the equivalence test passes on the python, go, ts, java and rust
footprints fixtures with fewer tests run. Phases 1 and 2 are built and the cut is done: the old commands, their help texts,
EDN writers and stdout formats, and the byte-parity harness are deleted (§5 delete list). The oracle
(`harness/run.sh`) gives 92 cases: 82 PASS, 10 listed DEVIATION, 0 FAIL. Phase 3 is built: `export`
(bundle write and read), `history`, `decide` and `diff` (its §7 cases are `cmd/coderefinery/diff_e2e_test.go`
and `internal/diff`'s tests). v0.2.0 is not released yet.

## 9. Owner answers (2026-11-08; no open questions)

uml-viewer dropped; React split on, oracle with `react.split=false`; dup threshold 0.8; bundles in
`coderefinery-releases/stores/` behind the `/dl` guard; workers inside `.coderefinery/`; `ratchet.worsened`
defaults to `warn` (only new findings fail; projects may set `fail`); the new surface ships as v0.2.0.
