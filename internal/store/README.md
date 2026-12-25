# internal/store — schema v11 (v1 frozen on Day 0)

The store of `docs/design-cli.md` §3: `<root>/.coderefinery/coderefinery.db` by default, or the file
`Options.Path` names (the CLI resolves `--store` > `$CODEREFINERY_STORE` > `store.path`; history,
decisions and work files stay under the root), SQLite through
`modernc.org/sqlite` (pure Go, `CGO_ENABLED=0`). It is a cache: delete it and the next `measure`
rebuilds it; history and decisions re-import from their JSONL files. Only this package may import
`database/sql` or the driver (`imports_test.go`); everyone else uses the typed API below.

## Open, write, read

```go
s, err := store.Open(ctx, root, store.Options{Tool: version}) // creates, migrates, imports text
defer s.Close()

err = s.Update(ctx, func(tx *store.Tx) error {              // one BEGIN IMMEDIATE transaction
    snap, _ := tx.Snapshot(commit, treeHash, dirty)          // same (commit, tree) => same row
    mod, _  := tx.Module("svc", "go", "go")
    fv, _   := tx.FileVersion("svc/calc.go", blobSHA, lines) // functions, units, coverage hang off it
    _ = tx.Funcs([]store.Func{...})                          // sets Func.ID; func_span R*Tree via trigger
    ords, _ := tx.Units(fv, []store.Unit{...})               // uid -> bit ordinal, append-only per fv
    rw, _ := tx.NewRun(snap.ID, store.RunKey{Module: mod.ID, Layer: store.Results, InputHash: h, Producer: 2})
    _ = rw.Tests(cases)                                      // then Footprints/Targets by test key
    _ = rw.Logs(logs)                                        // a results run: what its passing tests logged (schema 11)
    return rw.Finish(store.RunOK, note, seconds)             // last: complete = 1
})
```

- **Atomic runs.** `Update` commits only when `fn` returns nil and every `NewRun` was `Finish`ed;
  an error, a panic or an unfinished run rolls everything back. Parse a module's layer in memory
  first, then write it in one `Update`; never hold a transaction while tests run.
- **Reuse.** `FindRun(key)` returns a complete run with the same key; link it with
  `tx.CarryRun(snapshot, run)` (one row, no copy). `NewRun` with an existing key (`--fresh`)
  replaces that run and re-points every snapshot that referenced it.
- **Options** in a `RunKey` must be `CanonicalJSON(opts)` so equal options compare equal.
- **Suites** (schema 5, `docs/design-monorepo.md` §11.1). `tx.Suite(module, name, runner, kind)`
  finds or creates a (project, suite) and updates its runner and kind; `RunKey.Suite` is its id
  (0 = none). A run's uniqueness stays the run key without the suite, so a caller with suites
  puts the suite name and the command's sha256 into `Options`; `NewRun` refuses a key another
  suite's run holds. `FindRun` matches the suite too. `Run.Suite` reads a run without one (stored
  before schema 5, or by a measure without `--suite`) as `DefaultSuite` (`test`), ID 0.
- **Previous mutants.** `s.LatestRun(module, store.Mutants)` is the newest complete run of a
  module's layer whatever its key; `s.MutantFuncs(run)` its mutants' functions (with `Path`), so
  a differential run compares digests and carries outcomes (`internal/mutate`).
- **Union of a snapshot's suites** (`sites.go`). A snapshot links runs carried from earlier trees
  as they were, so their rows name the file versions they measured. `SiteKey(func, mutant)` names
  a site by file, form, form digest, mutation and `Nth` (no byte span), so a carried run's site of
  an unchanged form is the same site as a run's of this tree; `s.CurrentVersions(runs)` is the
  versions the snapshot's own runs (not carried) measured: `Mutant(f)` drops a carried mutant of a
  form that changed since, `Coverage(path, fv)` a carried coverage row of a file measured at
  another version, `Own(f)` says a row's lines are the tree's (refine's and `store merge --gate`'s
  unions).
- **Readers** never wait: a separate read-only pool reads the last committed state (WAL), so
  `assay` can open and read while `measure` writes. A read-only `Store` never takes the write lock
  (`Close` runs `PRAGMA optimize` only after a write; `Open` imports text only when it changed).
- **Findings.** `tx.WriteFindings(snap, findings.Assay|Refine, fs, notJudged)` replaces that
  layer's rows of the snapshot; `s.Findings(snap)` returns them worst first.
- **Text first.** `s.AppendHistory` / `s.AppendDecision` append one JSON line (`O_APPEND`, one
  write, fsync) to `history/<YYYY-MM>.jsonl` / `decisions/decisions.jsonl`, then index it.
  `ImportText` (run by `Open`) re-reads only changed files: appended lines when the stored prefix
  hash matches, the whole file otherwise (edit, checkout, `merge=union`); removed files drop their
  rows; a line with no `\n` yet (crash mid-append) waits; invalid lines are reported in
  `ImportReport.Bad` and skipped. `DecisionState(s.Decisions())` folds to the last event per key;
  `Decision.Active(now)` applies the inclusive expiry date.
- **GC.** `s.GC(GCOptions{Keep, Protect, MaxBytes})` after measure: drops snapshots past `Keep`
  (newest and protected kept), unreferenced runs (cascade), file versions nothing references
  (cascade funcs, units, spans), stale search entries; `incremental_vacuum` when the freelist is over
  25 %, `VACUUM` over `MaxBytes`. GC deletes rows only.
- **Export.** `s.VacuumInto(path)` writes a compacted copy of the whole store (`export --sqlite`);
  `s.BundleSnapshot(snap, path)` a single-snapshot store (other snapshots, what only they reach,
  and the history/decision index removed, then `VACUUM`; `export --bundle` gzips it).
  `s.SnapshotByID` and `s.FilePaths(fvIDs)` serve `export --json`.
- **Scratch.** `store.ClearWork(root, store.Workers|store.Raw|store.Work|store.Base|store.BaseStore)`
  is the only file removal: `<root>/.coderefinery/` + a constant relative name (the `WorkDir` type has no exported
  field, so no caller can pass another path), `root` absolute, the result strictly inside
  `.coderefinery`, and no component (`.coderefinery` included) may be a symlink.
- **Schema changes** after Day 0: add `migrations/NNN_name.sql` (never edit 001) and bump
  `SchemaVersion`. Each script runs in one transaction with `PRAGMA user_version = N`. A newer
  store is refused (`ErrNewerSchema`); a corrupt file or a script failing on old data moves the DB
  to `coderefinery.db.broken-<ts>` and rebuilds (`Store.Rebuilt()`); busy or I/O errors never do.

- **Logs** (schema 11). `rw.Logs` stores what a results run's passing tests logged, one row per
  (test, kind, signature) with a sample, a location and a count (internal/logged); `s.Logs(run)` reads
  them back. `LogsCaptured(run)` says whether a results run captured any (`LogsProducer`, 2, and
  later): a run of producer 1 holds none, which is not "nothing logged". `CopyRun` copies them.

## Tables (`migrations/001_schema.sql` to `011_logs.sql`; all STRICT, times RFC 3339 UTC)

| table | one row per | key columns |
|---|---|---|
| `meta` | key | `created_by`, `migrated_by`, `schema` |
| `snapshot` | (commit, tree) | `commit_sha` (`''` outside git), `tree_hash`, `dirty`, `tool`, `complete` |
| `module` | (dir, lang) | `tool` |
| `suite` (schema 5) | (module, name) | `runner` (`command` when opaque), `kind` ∈ '', unit, integration, e2e |
| `run` | (module, layer, input_hash, producer, options) | `layer` ∈ results, coverage, footprints, mutants, renders; `tool`, `status` ∈ ok, failed, error; `note`; `complete`; `suite_id` (schema 5, NULL = suite `test`) |
| `snapshot_run` | (snapshot, run) | `carried` |
| `file`, `file_version` | path; (file, blob) | `lines` |
| `func` (+ `func_span` R*Tree) | (fv, ns, name, start_line) | `form`, lines, bytes, `cc`, `digest` |
| `unit` (+ `unit_span` R*Tree) | (fv, uid) and (fv, ord) | `kind`, `line`, `col`, `end_line`, `end_col`, `to_line`, `arm`, `arms`, `type` |
| `test` | (run, key) | testresult.Case fields + `flaky`; `peak` (schema 10) the test's own process tree at its largest, resident bytes, where each test runs in a process of its own (0 = not measured) |
| `cov` | (run, fv) | `granularity`, bitsets `exec`, `hit` (lines), `units`, `taken` (unit ordinals) |
| `cov_method` | method counter | JaCoCo / Cloverage `covered`, `missed` |
| `footprint` | (test, fv) | bitsets `lines`, `units`; `setup_lines`, `setup_units` (schema 2): the subsets only fixtures (pytest setup/teardown) executed |
| `target` | (test, fv, line) | `name`, `func_id` (nullable); line 0 = whole file |
| `mutant` | (run, func, site) | span, `op`, `original`, `replacement`, `label`, `outcome` ∈ killed, survived, uncovered; `sentinel` ∈ '', `<timeout>`, `<build>`; `narrowed`, `carried_from`; `nth` (schema 4) the site's place among its form's equal mutations, every site counted (0 before schema 4) |
| `kill` | (mutant, test_key) | joined on the canonical test id, not a test row |
| `render` | (run, path, component) | renders, mounts, updates, ms |
| `log` (schema 11) | (run, test, kind, signature) | what a results run's passing tests logged: `kind` ∈ error, warning, swallowed; `sample`, `file`, `line`, `count`; `test` `(suite)` for output no test owns |
| `finding` | (snapshot, key) | `layer`, `kind`, `short`, `severity`, `file`, `line`, `value`, `threshold`, `over`, `detail` (JSON) |
| `not_judged` | (snapshot, section) | `layer`, `reason` |
| `decision`, `history` | (src, line) of the JSONL files | event fields; `history.totals` JSON with expression indexes; `history.tool` (schema 3) the version that wrote the line |
| `text_import` | file | `size`, `sha256`, `lines` of the complete lines imported |
| `search_doc` (+ `search` FTS5 trigram) | (kind, key) | kind ∈ test, finding, decision; filled by triggers |

Bitsets are BLOBs, little-endian, bit k = line k or unit ordinal k, trailing zero bytes trimmed
(`store.Bits`; empty sets read back as nil). SQL functions on every connection, NULL = empty:
`bits_count(a)`, `bits_has(a,k)`, `bits_any(a,b)`, `bits_and_count(a,b)`, `bits_or_count(a,b)`,
`bits_jaccard(a,b)`, `bits_and(a,b)`, `bits_or(a,b)` and the aggregate `bits_union(a)`; the Go
functions `And`, `Or`, `AndNot`, `AndCount`, `OrCount`, `Any`, `Jaccard` give the same answers
(`TestBitsSQLAgreesWithGo`).

Mapping from today's models: `model.Function` → `Func`; `testresult.Case` → `Test`
(`Key` = `Case.ID`); `footprint.Doc` → `Units` (per `File.Units`, `uid` = `Unit.ID`),
`Footprints` (`Covered.Lines` / unit ordinals), `Targets`; `mutate.Site` + outcome + `:killed-by`
→ `Mutant` (`Site` = `Site.ID`, `Op` = `Category`, `Replacement` = `Mutant`, `Label`);
`react.RenderStats` → `Render`; coverage loaders → `FileCoverage` (lines, unit universe, taken)
and `Method` (JaCoCo). Measured on an M4 (`BenchmarkFootprints10k`): 10 000 tests × 20 files
(200 000 footprint rows) insert in 1.9 s, 15.8 MB; impact query 0.8 ms; union + Jaccard over one
file's footprints 0.5 ms.
