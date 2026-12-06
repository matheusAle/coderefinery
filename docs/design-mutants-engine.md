# design-mutants-engine: mutant schemata over overlays, no mirrors

Status: **Go and Rust are built, opt-in** (Go 2026-11-16, Rust 2026-11-16): config `mutants.engine: "mirrors" |
"schemata"`, default `"mirrors"`; a project overrides it with `projects.<dir>.mutants.engine` (§13). go test
calls without a coverage flag (§5), and cargo test and cargo nextest calls that do not instrument coverage or
reuse a build (§6), take the schemata engine; every other call, and every other language, runs on mirrors (the
default and the fallback). The other languages are design (§6.6). The decisions on the open questions are in §13.
Code: `internal/mutate/schemata.go` (engine glue, the shared workers and note), `schemata_go.go` (go list, type
check, build, run), `schemata_gosrc.go` (Go switch insertion), `schemata_rust.go` (the rustc wrapper, the
sparse copy, cargo builds, diagnostics, fallback slots), `schemata_rustsrc.go` (Rust switch insertion),
`rundir.go` (the run dir of every engine, its sessions, the reaper); tests in `schemata_test.go`,
`schemata_rust_test.go`, `rundir_test.go`, `e2e/engine_e2e_test.go` (`TestSchemataEngineJudgesLikeTheMirrorsOnGo`:
go-footprints and every monorepo-go call; `TestSchemataEngineJudgesLikeTheMirrorsOnRust`: rust-footprints and
every monorepo-rust call; `TestSchemataEngineFallsBackLikeTheMirrorsOnRust`), and in `cmd/coderefinery`
(`TestAKilledMeasuresTestRunsAreKilledByTheNextRun`, `TestMutantsEngineIsChosenByConfigPerProject`).
Measurements in §12.
Related: design-cli §3.5 (carry), §3.7 (workers), design-monorepo §9 (mutation across suites), §11.3 (store merge).

## 1. Today, and what it costs

`measure --mutants` (`internal/mutate/measure.go`) decides; `workdir.go` and `runner.go` execute:

- **Workers are mirrors.** Each of up to `--max-workers` workers is a copy of the whole root under
  `.coderefinery/work/workers/<n>/` (sources copied, dependency dirs linked), plus per-language repairs so the
  copy tests the copy: `node_modules` workspace links recreated (`relinkNodeModules`, design-monorepo §9.3),
  `PYTHONPATH` = the worker's import roots to shadow editable installs (`PythonWorkerEnv`), Maven `-pl -am`
  so the mutated module is rebuilt, a `CARGO_TARGET_DIR` per worker so workers never run each other's mutant.
- **A mutant is a rewrite.** `runSite` writes the mutated file into the worker, runs the call's own command
  narrowed to the covering tests (`decide`), confirms a survivor with the full suite, and writes the original
  back. Every run is a full build of whatever the language builds: for Go, `go test` recompiles the mutated
  package, every package that imports it, and relinks every test binary, in a tree whose paths the build
  cache has never seen (a new worker path misses the cache for every package of the module once).
- **Cleanup** is `store.ClearWork(root, store.Workers)` at the start and end of a run; each worker's TMPDIR
  is `<system temp>/coderefinery-worker-<hash>`. A `kill -9` leaves the mirrors until the next run, and two
  runs in one checkout (monorepo jobs sharing a runner, `store merge` CI with parallel jobs on one host) clear
  each other's workers at start. (Until 2026-11-16 a `kill -9` also left every running test process behind;
  both engines now record them and the next run kills them, §9.)

What must not change (§11): the canary (bug 5), timeouts and `confirmTimeouts`, `confirmKills` and
`uncredit` (flaky killers), confirm-survivors, the process-tree kill and `Reap`, per-test narrowing by
footprints, own-project-first, carry, and the stored identities and verdicts.

## 2. Direction

1. **Mutant schemata.** Every mutant of a file goes into one instrumented copy of the file, each behind a
   runtime switch on a mutant id; the process reads the active id once (`CODEREFINERY_MUTANT`). One build
   serves every mutant.
2. **Overlays, not mirrors.** The instrumented file replaces the original at build or load time; the repo is
   never written. Go `-overlay`, Python an import hook, JS/TS a transform, Java an agent (or classes first on
   the classpath), Rust a `RUSTC_WRAPPER` compiling the crate from a sparse copy (symlinks but for the
   instrumented files, §6.1).
3. **Warm runners where the runtime allows** (Python, JS), with a fork or restart boundary (§7).
4. **Fallback.** A site the switch cannot hold runs today's way, but still without a mirror: an overlay with
   that one mutant applied.
5. **One run dir, always removed**: `.coderefinery/work/mutants/<run>/`, locked by its owner, removed on exit
   and reaped by the next run when the owner died; everything the run writes but the lock goes in its
   scratch dir under the system temp (§9).

The decision layer does not move: only `once` (run tests) and `mutated` (activate a site) dispatch on the
engine. Verdicts, killers and identities are computed by the same code from the same kind of report.

## 3. Prior art

| Tool | Execution model | What we take |
|---|---|---|
| Untch, Offutt, Harrold, *Mutation Analysis Using Mutant Schemata* (ISSTA 1993) [1] | all mutants in one "metamutant" program, compiled once | the idea and the name |
| StrykerJS 4+ "mutation switching" [2][3] | all mutants in the code, one active via a global; built once; static mutants (run only at load) are slow and can be ignored (`ignoreStatic`) [4]; sandbox copy in `.stryker-tmp` unless `inPlace` [5]; runner reuse with optional `maxTestRunnerReuse` restarts [5]; hot reload for mocha/jasmine runners [6] | static-mutant class, restart-every-N, no sandbox needed once the transform is in memory |
| Stryker.NET [7] | Roslyn injects each mutation behind a conditional / if; a compile failure removes the offending mutants and rolls back; cannot mutate constants | the compile-then-demote loop, the constant restriction |
| mutmut 3 [8][9] | function trampolines: each mutated function dispatches on `MUTANT_UNDER_TEST`; runs stats once, then forks one child per mutant (fork / forkserver) | fork-per-mutant isolation for a warm Python runner |
| PIT [10] | mutants created in memory as bytecode inside "minion" JVMs via the instrumentation API; nothing written to disk | the agent route for the JVM |
| mull [11] | every mutation behind a conditional flag in LLVM IR; one binary run once per mutation; children isolate runs | exactly the Go/Rust model |
| cargo-mutants [12][13] | copies the tree to a scratch dir per job (one `target/` per job, "commonly 2GB or more"); `--in-place` reuses build products but leaves mutants on interruption | what not to do for disk; the reason to keep the repo untouched |
| go-mutesting [14], gremlins [15] | rewrite the file and run `go test` per mutant (gremlins: a copy per worker under `gremlins-*` in the temp dir) | today's engine is this family |
| universalmutator [16] | regexp mutants written as files, each compiled and tested | the textual-mutant semantics we must keep equal |

## 4. Engine shape

```
measure.go (unchanged decisions)          pool interface (workdir.go)
  runCanary / runSites / decide   ──once──▶  workerPool: mirror, rewrite, run in mirror      (mirrors)
  confirmTimeouts / confirmKills  ──mutated▶ goSchemata: switch id or fallback overlay,
  uncredit / covering / carry                run binaries or go test from the real tree     (schemata)
                                             rustSchemata: switch id or fallback slot,
                                             the call's cargo command from the real tree     (schemata)
```

- `pool` = `worker(i)`, `size()`, `close()`; `engine.once` and `engine.mutated` dispatch on `engine.sch`, a
  `schemataEngine` (`prepare`, `mutated`, `command`, `stats`; the workers, ids, fallback reasons and the note's
  counts are the shared `schBase`); `execute` (prepare, run, collect, parse) is shared. `prepare` runs once per
  group before the canary. The call reaches the engine as `testplan.Call` (runner, argv, assignments) on the
  family's mutate command, for the runners it builds (go test, cargo test, cargo nextest).
- A worker is a slot, not a copy: `<run>/w<i>/` holds only the fallback's mutated file and overlay; its
  TMPDIR is `<system temp>/coderefinery-mutants-<hash of the worker path>` (§9).
- **Mutant ids.** The switch id is the 1-based rank of the site in the group's run order (`toRun`). It is
  never stored: the store keeps the site identity it keeps today (`Site.ID`, `siteKey`/`identity`, `Nth`),
  so carry, own-project-first, store merge and refine see the same rows whichever engine ran. The run note
  says which engine ran and why each fallback happened.

## 5. Go (built, opt-in)

### 5.1 Tool features used (go 1.26.1, verified in the spike)

- `go test -c -vet=off -overlay=<json> -o <dir>/ <pkgs>` builds one test binary per package in one
  invocation (Go ≥ 1.21 accepts several packages with `-o dir/`); two packages whose binaries share a name
  (`x.test`) are refused ("cannot write test binary x.test for multiple packages"), so the engine builds
  batches of distinct names.
- `-overlay` `{"Replace": {path: backing}}` replaces a file, **or adds one** (the engine adds
  `zz_coderefinery_mutants.go`, the helper, to each instrumented package). Documented limits [17]: cgo files
  from outside the include path, files beneath GOMODCACHE, and overlays do not appear at run time of
  `go run`/`go test` (a test reading its own source reads the original: what the real tree has anyway).
- `runtime.Caller` and panics name the **original** path (verified), so tests that check caller info pass.
  Compile errors name the **backing** path, and cmd/go shortens it wrongly when the backing dir shares a
  prefix with the cwd (`../ovwork/p.go` printed as `.work/p.go`): the engine never parses go's errors.
- **`-cover` ignores `-overlay`** (verified: with `-cover`, `-covermode` or `-coverpkg` the cover-instrumented
  package is compiled from the file on disk; a mutant test that fails without `-cover` passes with it). Mutant
  runs are level 0 (no coverage), but a user's command with a coverage flag would make every mutant
  survive, so `schemataFor` sends such calls to the mirrors (with a note saying why).
- `go tool -n test2json` names the test2json binary (since 1.24 it is built on demand into GOCACHE, not
  shipped in `GOTOOLDIR`). A run is `test2json -p <importpath> <bin> -test.paniconexit0 -test.timeout=10m0s
  -test.v=test2json <user test flags> -test.count=1 -test.run=^(…)$ <-args>` from the package dir: the flags
  `go test` passes, and the same `go test -json` stream `testresult.ParseGoJSON` reads.
- The footprint collector already runs binaries this way: at level 1 `go test -exec <wrapper>` hands each
  built binary to `coderefinery __go-exec` (design-footprints §6b) with go test's own flags. The schemata
  engine needs no `-exec` (with `-c`, go test runs nothing), and a user command with `-exec` is not taken
  (the binaries would have to run through it; a follow-up, not hard).
- `go list -e -deps -export -json` gives each dependency's export data; `go/importer.ForCompiler(fset,
  "gc", lookup)` reads it and `go/types` type-checks the mutated package in process (~1 s for fzf's `src/algo`
  including the list). Zero new dependencies.
- `-vet=off` on the build: the measured run vetted the code. Vet's go-test subset can reject a *mutant*
  (bools: `x != 1 || x != 2` is "suspect or"; go test reports a build failure, verified), which today is a
  `<build>` kill; the switch would run it instead, so such sites fall back (§5.3).
- `GOTMPDIR=<scratch>/gotmp` for every go command of the run, so a killed `go` leaves its `$WORK` in the run's scratch.
- Call flags: build flags (`-tags`, `-race`, `-ldflags`, `-gcflags`, `-mod`, `-trimpath`, …) go to `go list`
  and `go test -c`; test flags (`-run`, `-skip`, `-short`, `-timeout`, `-parallel`, `-cpu`, `-shuffle`,
  `-failfast`) to each binary as `-test.<name>` before the engine's `-test.count=1 -test.run`; `-args` last;
  `-v`, `-json`, `-count`, `-vet`, `-x`, `-work` are the engine's. Unsupported (every site takes the
  per-mutant overlay fallback, still no mirror): `-exec`, `-c`, `-o`, a user `-overlay`, profiles, `-bench`,
  `-fuzz`. Coverage flags send the call to the mirrors (above).

### 5.2 Switch insertion (`schemata_gosrc.go`)

Every Go site is an **expression** (binary and unary operators, `true`/`false`, `0`/`1`), so each switch
replaces the expression with a call of a generic helper, instantiated with the type `go/types` recorded for
the expression (its final type after untyped conversion). Operands keep their own text and appear once, so
they are evaluated once, in order; the copy keeps every newline (lines, `runtime.Caller`, panics unchanged).

| site | switch | when active |
|---|---|---|
| `a < b` (`<=`, `>`, `>=`) | `coderefineryLT[T](k, a, b)` | `a <= b` |
| `a + b` (`-`, `*`) | `coderefineryAdd[T](k, a, b)` | `a - b` (`*` → `/`) |
| `a == b` (`!=`) | `coderefineryFlip[bool](k, a == b)` | `a != b` |
| `a && b` (`\|\|`) | `Flip(k, Flip(k, a) && Flip(k, b))` | `a \|\| b`, short-circuit kept: s ⊕ ((a⊕s) ∧ (b⊕s)) |
| `!a`, `-a` (delete) | `coderefineryFlip[T](k, !a)`, `coderefineryNeg[T](k, a)` | `a` |
| `true`, `0`/`1` | `coderefineryFlip[T](k, true)`, `coderefineryK[T](k, 0, 1)` | `false`, `1` |

`T` is spelled as the file can write it (its own imports' names); when it cannot be named an operator site
lets the call infer it from a typed operand, a literal falls back. The helper file reads
`CODEREFINERY_MUTANT` once in a package-level initializer (package init order puts it before any
initializer that calls a switch). Statement-level sites (none in Go; JSX element deletion, Python statement
removal if added) would use `if !on(k) { stmt }`.

A site falls back (reason in the note) when the switch would not be the textual mutant:

- **constant expressions** (`1 << 10`, `time.Duration(1)`, a literal inside one): the textual mutant is checked
  and folded at compile time (exact arithmetic, overflow, division by zero), a switch is a run-time value;
  constant declarations, array lengths, `case` values (duplicate cases are compile errors), composite
  literal keys (duplicate keys), constant indexes and slice bounds of arrays and constant strings, `make`
  sizes, and a mutant that divides by a constant zero (`x * 0` → `x / 0`, `x / 1` → `x / 0`);
- **untyped contexts** (a shift count) and types the file cannot name (literals);
- **logical chains the textual mutant regroups**: `&&` binds tighter than `||`, so in `a && b && c` the first
  `&&` becomes `a || (b && c)` as text, not `(a || b) && c`; same for `a || b || c`'s second `||`. The
  engine falls back when the flipped operator meets its old self unparenthesized on the left;
- **chains go vet may reject**: after the flip, the chain repeats an operand or compares one operand with two
  constants (conservative port of vet's bools check);
- operand kinds the helpers do not take (string `+`: its textual mutant never compiles), cgo packages, module
  go < 1.21, a package that does not type-check from export data (toolchain skew).

### 5.3 Compile failures: type-check, demote, repeat

The engine type-checks the original package (needed for the types anyway), instruments, then type-checks
the instrumented package **in process** with the helper. Each error position is mapped to the innermost
switch span that contains it (spans are recorded while rendering); that site is demoted to the fallback and
the package is checked again (≤ 20 rounds; an error outside every switch sends the package to the
fallback). Only then does `go test -c` run, once; if it still fails, every site of the group falls back. A
per-file compile + bisect (log₂ n builds per bad file) is the generic route for languages without an
in-process checker; Rust maps rustc's JSON diagnostics and bisects only the errors no switch holds (§6.3); Go
does not need it. Measured: on fzf's sample no switch failed the type check
(every demotion was decided statically, §12).

### 5.4 Running and the fallback

- Canary and `confirmKills` step 1: every binary with id 0 (instrumented, all off): the canary's timing also
  bounds the fallback runs, which run the call's whole `go test`.
- A switched site: the binaries with `CODEREFINERY_MUTANT=<id>`; with covering tests only binaries whose
  `-test.list` holds one of their top-level names run (go test runs the others and they match nothing).
  A binary that does not link the mutant's package is left out of every run with that mutant active, the
  survivor confirmation's full suite included: it cannot see the mutant, so its tests pass as they did in the
  canary. The links are each test main's `Deps` from `go list -e -test -json=ImportPath,Deps` (the binary's
  `-deps -test` graph, test variants `p [x.test]` unwrapped); when go list fails every binary runs, as go test
  would. The note counts the skipped binary runs.
  The whole run is one `sh -c` (one session, one timeout, one `killTree`), from each package's dir.
- A fallback site: the call's own command from the real module dir with `-overlay=<run>/w<i>/overlay.json`
  mapping the file to a copy with that one mutant; it rebuilds as today but writes nothing in the tree and
  hits the build cache for every unchanged package. Its timeout adds `factor × build seconds` (the canary
  timed binaries, not a build).
- Results go to `<run>/w<i>/results`; reports are parsed by the same `execute`.

## 6. Rust (built, opt-in), and the other languages (design)

### 6.1 Mechanism: a rustc wrapper over a sparse copy (`schemata_rust.go`)

Cargo has no overlay. Of the two routes §2 left open, a minimal patched copy of the crate behind a path
redirect, or a `RUSTC_WRAPPER` substituting the instrumented sources, the engine takes the wrapper:

- **Why not a path redirect.** Cargo would have to build another package in the crate's place: `[patch]` does
  not replace a workspace member or a path dependency of the same source, and a changed manifest is a write to
  the project (or a mirror of the workspace, which is what the engine removes). The wrapper works below cargo:
  cargo resolves, fingerprints and schedules the project as it is, only rustc reads other files.
- **The copy.** `<run>/tree` is a sparse copy of the root: each dir from the root down to an instrumented
  file is a real dir holding a symlink to every other entry of the original dir (and a marker file), plus the
  instrumented file. Nothing else is copied: a few symlinks per level.
- **The wrapper** (`<run>/rustc-wrapper`, a POSIX `sh` script given as `RUSTC_WRAPPER`;
  `CODEREFINERY_RUSTC_TREE` and `CODEREFINERY_RUSTC_ROOT` name the copy): a `.rs` argument (a crate root) whose
  dir is a real dir of the copy (it holds the marker; a dir reached through one of the copy's symlinks does
  not) is replaced by its copy, with `--remap-path-prefix <copy>=<root>` and then `--remap-path-prefix <the
  root's dir in the copy>=<that dir as cargo wrote it>` (the last match wins). rustc resolves `mod`, `#[path]`
  and `include_str!` from the root it is given, so the crate sees the instrumented files and the project's
  everything else through the symlinks (`#![doc = include_str!("../README.md")]` works); `file!()`, panic
  locations, `#[track_caller]` and rustc's own diagnostics name the original paths (verified: `file!()` is
  `src/odd.rs`, a `#[track_caller]` caller inside a switched expression reports its original line, both in
  `TestSchemataEngineFallsBackLikeTheMirrorsOnRust`). Every other rustc run (dependencies, tests outside the
  crate's dir, cargo's probes) is passed through.
- **Cargo never sees the copy.** Its fingerprint of a crate is rustc's dep-info, which names the copy's files:
  rewriting a copied file (a demotion, a fallback mutant) rebuilds what reads it, and a symlinked file is the
  project's own, unchanged.
- The user's own `RUSTC_WRAPPER` (the environment or the call's assignments) is run by ours
  (`CODEREFINERY_RUSTC_WRAPPER`); a `build.rustc-wrapper` from cargo's config (sccache) is overridden for the
  run's builds by the environment variable. One target dir, `<run>/target`, holds the instrumented build; a
  `--target-dir` of the call (it beats `CARGO_TARGET_DIR`) is replaced by it.

### 6.2 Switch insertion (`schemata_rustsrc.go`)

The engine has no Rust type checker, so a switch never names a type: it is an if expression whose branches are
the textual mutant and the original, each typed by rustc where the original stood:

```
a + b      if __coderefinery_mutants::on(7) { a - b } else { a + b }
```

Only one branch runs, so every operand is evaluated once, with the original's moves, borrows and integer
inference (a literal's type comes from its context in both branches). What is switched:

| site | switched expression |
|---|---|
| binary operator | the binary expression; `&&` / `\|\|`: the whole chain of `&&` and `\|\|` around it (the textual mutant regroups it: `&&` binds tighter) |
| `!`, `-` deleted | the unary expression |
| `true` / `false` | the literal |
| `0` / `1` | the binary, unary or cast expression right around it; the index expression it indexes when the element is read as a value (an operand, an argument, an initializer); else the literal alone |

- The mutant branch is the textual mutant of the switched span with no other switch in it (with one mutant
  active, every other switch is off), on one line, comments dropped; the original branch keeps its newlines
  and holds the switches nested in it. Every line of the file is kept; the columns of a switch's first line move.
- Parentheses go only where an if expression needs them (an operand, a receiver, a callee, an indexed value, a
  statement, a let-else initializer): no `unused_parens` (checked under `#![deny(warnings)]`, editions 2015 to 2024).
- The switches call a private module appended to the end of the file (lines unchanged), reached through
  `super::` once per enclosing inline module: an `AtomicUsize` caching `CODEREFINERY_MUTANT`, read once per
  process; no `unsafe`, nothing newer than Rust 1.43.
- **Why a literal takes the expression around it.** rustc's deny-by-default lints (`unconditional_panic`,
  `arithmetic_overflow`) fail the textual mutant's build (`x / 1` becomes `x / 0`; `a[0]` of a one-element
  array becomes `a[1]`): in the switch's mutant branch they fail the instrumented build at that switch, which is
  demoted, and its fallback build fails as the textual one does: `<build>` under both engines. A literal
  switched alone compiles and panics at run time instead: a kill by tests where the mirrors store `<build>`
  (found by the smoke test). An index expression is switched whole only where it is read: a switched place
  (`v[0] += 1`, `&mut v[0]`, a `&mut self` method) would act on a copy.
- **Fallback** (reason in the note): not run-time code (a const or static item, a const fn, a const block, an
  enum discriminant, an array length in a type or a repeat expression, a const generic argument, an attribute);
  not an expression (a pattern of a match, let, parameter, for or closure; a tuple field index `p.0`); a macro's
  tokens (a macro invocation's arguments, a macro_rules body: a macro may do anything with them); a switched
  expression holding a string literal spanning lines (its mutant branch cannot be one line); code that runs while
  cargo builds (a build script, a proc-macro crate: one build cannot switch it at run time); a file in no Cargo
  package or that does not parse.

### 6.3 Compile failures: rustc's diagnostics, demote, bisect

- The build is the call's own command at level 0, building only: `cargo nextest run <the call's args>
  --no-run --cargo-message-format json` from the module dir, against `<run>/target`, with `TMPDIR=<run>/cargotmp`.
- Every `compiler-message` at level `error` is mapped by its spans (primary first, then each macro
  expansion's call site; the remapped file names are relative to the workspace root `cargo metadata --no-deps`
  gives) and their byte offsets in the copy to the innermost switch holding them: that switch is demoted to the
  fallback and the build runs again. An error in the helper module demotes its file's switches (a `no_std`
  crate). rustc stops at type errors before its lints, so a file may take one round per phase (the e2e:
  `String - &str` in round 1, `k / 0` in round 2, round 3 builds).
- An error no switch holds (inference across a switch) is bisected over the switches of the files it names
  (every switch when it names none): the first half switched, the other off, until one is left; log₂ n builds
  per culprit, and a half whose errors do map demotes those switches at once.
- At most 20 builds per group (rounds and bisection), then every site falls back; a failed build with no error
  message sends the group to the fallback too.

### 6.4 Running, and the fallback slots

- A run is the call's own command narrowed as on mirrors (the same `-E 'test(=…)'` filters, the same
  JUnit report), from the module dir, with `CODEREFINERY_MUTANT=<id>`, against `<run>/target`: cargo finds
  nothing to rebuild (≈ 0.1 s on the fixtures, serialized on cargo's build-dir lock) and nextest runs the
  binaries. A test that spawns the crate's binary (`CARGO_BIN_EXE_*`) passes the active mutant on through the env.
- A fallback site holds a fallback slot (`<run>/fb<i>/`) for its runs: a sparse copy with only its textual
  mutant, and a target dir of its own (its first run builds the dependencies once). The slot's previous mutant
  file is rewritten with the original text, not linked back (cargo would keep the mutant's build: the link's
  modification time is the project file's). One slot, or one per 8 fallback sites up to the workers; a slot
  runs one mutant at a time. Its timeout grows by factor × the instrumented build's seconds (the canary
  built nothing).
- Unlike Go (decision 3), no binary is left out of a mutant's runs: nextest chooses the binaries, and a
  workspace call's survivor confirmation runs every crate's tests, as on mirrors.

### 6.5 What stays on mirrors

A call that instruments coverage (`instrument-coverage` in `RUSTFLAGS`, `CARGO_ENCODED_RUSTFLAGS` or
`CARGO_BUILD_RUSTFLAGS` of the call or the environment, in a `--config` of the call, or `CARGO_LLVM_COV` set):
its test processes write `.profraw` files into their working dir, the project's package dir (on mirrors, a
copy's). A call that runs a build made elsewhere (`--archive-file`, `--binaries-metadata`, `--cargo-metadata`,
`--workspace-remap`, `--target-dir-remap`): there is nothing to instrument. Both run on mirrors with a note.
`measure`'s own llvm-cov run never reaches the engine: mutant runs are level 0.

### 6.6 Other languages (design)

| | Overlay | Switch | Warm runner | Static / fallback |
|---|---|---|---|---|
| **Python** | `sys.meta_path` finder (injected with `-p coderefinery_schemata` on pytest, plugin file in the run dir on `PYTHONPATH`) that loads the instrumented source for the mutated files' **real paths**, compiling with the original filename so tracebacks match; never writes `__pycache__` for them (`PYTHONDONTWRITEBYTECODE` plus a loader without `set_data`). Editable installs resolve to the same real paths, so §9.3's `PYTHONPATH` repair disappears | conditional expression `(a - b) if _cr_on(17) else (a + b)`: one branch evaluated; `not` deletion and constants the same | a worker imports pytest and collects once, then forks one child per mutant (mutmut 3's fork/forkserver model [8]); restart every N mutants and on any anomaly (§7) | default argument values, decorators, class and module bodies, `match` literal patterns, annotations: they run at import → per-mutant hook with one mutated file in a fresh pytest process |
| **JS/TS (Vitest)** | a Vite plugin `transform` hook (enforce `pre`) returning the instrumented code with a source map for the mutated files' real paths; Vite resolves symlinks to real paths, so the workspace relinking of §9.3 disappears | `(globalThis.__cr === 17 ? a - b : a + b)`; JSX deletion `{__cr === 17 ? null : <X/>}` | one Vitest Node-API instance per worker, re-running the selected specs with the active id set in a setup file; `isolate` re-imports modules per test file | module top-level code → `isolate` per file covers it when the file is re-imported; otherwise fallback with a one-mutant transform |
| **Jest** | a `transform` entry chaining the user's transformer (babel-jest/ts-jest), instrumenting only the mutated files; `getCacheKey` must include the instrumentation digest or Jest's transform cache serves stale code | as Vitest | per-mutant process first; StrykerJS lists no hot reload for Jest [6] | same |
| **Java** | a `-javaagent` (`ClassFileTransformer`) substituting the instrumented classes, compiled once with `javac` against the test classpath, passed through `argLine` (Maven, keeping `@{argLine}`) or an init script (Gradle); works across reactor modules, so `-pl -am` rebuilds are not needed | `if (Cr.on(17)) … else …` / conditional expressions; the id read into a `static final int` once | a JUnit Platform launcher loop is possible later (PIT's minions [10]); first per-mutant JVM | `static final` compile-time constants are inlined into other classes, `case` labels, annotation values → fallback (Stryker.NET has the same limit [7]) |
| Clojure, opaque commands | keep the mirrors | | | |

## 7. Process model, parallelism, state leakage

- **No mirrors.** Workers share one set of build outputs: one instrumented binary per package, executed
  concurrently (read-only executables, fine). The Go build cache (`GOCACHE`) is concurrency-safe; the
  fallback's `go test -overlay` runs share it too, and every unchanged package now hits it.
- **The real tree is the cwd.** A test that writes into its package dir (golden `-update`, fixtures written
  into `testdata/`) now writes into the user's tree, and two workers can race on it. Today the canary and the
  measured run already run in the real tree, so a test that dirties the tree does so anyway; the race between
  workers is new. Mitigation: the canary marks such tests (a test failing only under parallel workers is
  already worker-unstable or flaky by `confirmKills`); a project whose tests write into its tree keeps mirrors
  with `projects.<dir>.mutants.engine: "mirrors"` (decision 5, §13).
- **Go has no warm runner**: every mutant run is a fresh process; reading the id once is correct and
  nothing leaks between mutants.
- **Warm runners leak state** (Python, JS): module globals and singletons, memoization
  (`functools.lru_cache` on a mutated function returns mutant k's value under mutant j), registries filled at
  import, `os.environ`/cwd changes, monkeypatches not undone, threads and servers left running, seeded RNGs.
  Rules: the active id is set by the runner per mutant (not read once from env); fork per mutant from a
  parent that imported everything with id 0 (copy-on-write: a child's leak dies with it); restart the parent
  every N mutants (default 100) and immediately on an anomaly: a timeout, a crash, or the sentinel (the
  canary's fastest passing test re-run every N mutants) failing; after a restart the anomalous mutant runs
  again in a fresh parent.

## 8. Fit with the family plans and the store

- A family plan gains an optional schemata capability: **Check** probes what the engine needs (Go: the
  toolchain is the one `go/types` can read, module go ≥ 1.21, no `-cover`/`-exec` in the call; Vitest:
  plugin API version; JDK agent support); **Prepare** writes the instrumented files, overlay / plugin / agent
  config under the run dir (Prepare already writes generated files and never the tree); **Steps** become a
  build step run once per group and a run step per mutant (env `CODEREFINERY_MUTANT`, selection);
  **Collect** and the readers are unchanged. Go passes `GoArgv`/`GoEnv` through `MutateCommand`; a
  `Schemata` part of the plan built by the family comes with the second language.
- **Store and store merge.** Rows, identities, killers and `Producer` are unchanged; the engine is not part
  of the run key (a carried run is valid whichever engine produced it), only of the note (decision 2): the
  schemata engine's note is `schemata: N site(s) switched, M by fallback; B build(s) of test binaries, F
  fallback run(s), S binary run(s) skipped (no link to the mutant's package)`, with the fallback reasons; a
  call that asked for schemata and runs on mirrors notes why. `store merge`
  unions the same rows. Parallel jobs in one checkout no longer clear each other's workers: each run has its
  own locked dir.

## 9. Cleanup

- **One dir per run, for both engines** (`rundir.go`): `.coderefinery/work/mutants/r<pid>-<hex start>/`, made
  as `.r<…>`, locked (exclusive `flock` on `lock`, held for the run's life), then renamed, so a concurrent
  reaper never sees it unlocked. It holds the lock only. Its **scratch** is a dir under the system temp named
  from the run dir's path (`coderefinery-run-<sha1 of the path, 12 hex>`), made once the lock is held and
  removed with the run dir. The scratch holds `sessions` (below) and, for the schemata engine on Go,
  `overlay.json`, `src/<k>/` (instrumented files), `bin/<batch>/` (test binaries), `gotmp/` (go's `$WORK`),
  `w<i>/` (fallback overlay, results); on Rust, `rustc-wrapper`, `tree/` (the sparse copy), `target/` (the
  instrumented build), `cargotmp/` (the builds' TMPDIR), `build/` (the build's nextest config), `fb<i>/`
  (a fallback slot's copy and target dir), `w<i>/` (results). Why outside the project (benchmark v0.2.0,
  finding 3): cargo fingerprints a package whose build script prints no `rerun-if-changed` by every file git
  lists in its dir, untracked ones included, so the results and sessions a mutant run wrote under
  `.coderefinery/work` rebuilt ripgrep's `rg` for every mutant (208 cargo builds instead of 2). Go needs none
  of it (its cache keys on content and `./...` skips dot dirs); mirrors neither (a worker is a copy outside
  git, where cargo lists files by walking the dir, skipping dot dirs and the root `target`). Mirrors keep
  their workers in `.coderefinery/work/workers/`. The worker TMPDIRs are system temp too (design-cli §3.7: a
  test's temp project inside the repo would sit in the user's git repository); their names derive from the
  worker paths, so the run dir alone says what to remove (decision 4).
- **Sessions.** Every test run is its own session (`CommandRunner`, `Setsid`), as is every go command of the
  schemata engine. The moment one starts, its leader's pid and start time (wall clock, nanoseconds) are
  appended to `<scratch>/sessions`, one line each, written at once.
- **Normal end, SIGINT/SIGTERM, timeout**: measure's context is cancelled, `killTree` stops every running
  session, `Reap` kills what finished sessions left, and `Measure`'s deferred closes remove the pool and the
  run dir with the temps; the empty `work/mutants` home is removed when no other run is in it.
- **kill -9, a crash, a panic in a worker goroutine**: nothing runs at exit. The next mutants run in the root
  reaps, before it opens its own dir, every run dir whose lock it can take (the flock died with its process),
  or that has no lock or a pending name and is over a minute old. For each recorded session: a leader alive
  whose start time (from the process table: `ps -o etime`, `/proc/<pid>/stat` on Linux) is within 3 s of the
  recorded one is killed with its whole tree (`killTree`: descendants, session, groups); a leader that is gone
  while members of its session or group live has those killed (a session or group id is not reused while a
  member lives); a live pid with another start time is another process and is left alone. Then the dir goes,
  temps first, through `store.ClearWorkEntry` (a listed single name under the constant home, no symlink on the
  way) and an `os.Root` for the temps; no path from config or input. The run's note says `reaped N mutants run
  dir(s) a run that died left, killing P process(es) it left running` (decision 7).
- Source discovery prunes `.coderefinery` (`discover.SkipDirs`): a killed run's mirrors and instrumented
  copies are not sources of the next run (before, the next run listed them and failed opening their mirrors).

## 10. Rollout

1. **Go**: built, opt-in (`mutants.engine: "schemata"`), go test calls without coverage flags; `-exec` calls
   fall back per site. Default-on after one release and the same-verdicts runs on the benchmark repos;
   `mutants.engine: "mirrors"` remains as the escape hatch.
2. **Rust**: built, opt-in (§6), cargo test and cargo nextest calls; one target dir instead of one per
   worker, a `RUSTC_WRAPPER` over a sparse copy, the call's own nextest run per mutant. Default-on with Go.
3. **Vitest**, then **Jest** (transform-cache key), per-mutant processes first, warm instance second.
4. **Python**: import hook first with a process per mutant, fork-per-mutant warm runner second.
5. **Java**: agent, per-mutant JVM.
6. Clojure and opaque commands keep mirrors.

## 11. Risks

- **Semantic drift** between switch and textual mutant: mitigated by type-directed helpers and the fallback
  rules; guarded by a test that runs every switched site of a corpus both ways and compares outputs
  (`TestGoSchemataSwitchedMutantsBehaveLikeTheTextualMutants`), to be extended per operator.
- **Toolchain skew**: coderefinery's `go/types` cannot read export data from a newer go → whole packages fall
  back (correct, slower); ship releases built with the newest go.
- **Tests that write the tree** race across workers (§7).
- **Rust: the if expression is not the expression.** Temporaries of a branch's tail expression are dropped at
  the end of the branch block (edition 2024: before its locals), not of the enclosing statement: a lock guard
  taken inside a switched expression is released earlier than in the original. rustc's const propagation lints
  see a literal switched alone as a run-time value: `let d = 0; x / d` as a mutant of `let d = 1` fails the
  textual build (`unconditional_panic` through the local) but panics at run time under the switch (a kill by
  tests where mirrors store `<build>`; literals next to their operator are covered, §6.2). Not seen on the
  fixtures or the ripgrep sample.
- **Timeouts**: binaries are faster than `go test`, so the canary-derived timeout is tighter; `confirmTimeouts`
  still re-runs every `<timeout>` kill with the raised timeout.
- **Overhead in the off state**: every switched expression is a call; Go inlines the small generic helpers,
  but a hot loop may slow down (not measured separately in the spike; the canary runs the instrumented
  binaries, so the timeout already includes the overhead).
- **A run killed with -9** left its test processes; they now live only until the next mutants run in the
  root, which kills them (§9). A root nobody measures again keeps them until they end.

## 12. Measurements (2026-11-15, the spike vs today's engine)

Apple M-series, 10 cores, go 1.26.1, `--max-workers` default (10). The machine was shared with other agents:
load average 25–80 during every run, so wall times are noisy; CPU time and builds are the steadier
numbers. Each project is an APFS clone (`cp -c -R`) under the worktree's `.local/tmp`; every call ran from
the clone's root as `measure … --mutants=all`. Peak disk = the max of `du` of `.coderefinery/work` plus the
run's TMPDIR (a dedicated dir per run, sampled every 0.2 s). Builds: today, every mutant run is a `go test`
(a build); schemata, `go test -c` invocations + fallback `go test` runs (plus one `go list -export`).

| project (sites run / total) | engine | wall | CPU user+sys | peak disk | builds | GOCACHE growth |
|---|---|---|---|---|---|---|
| go-footprints (12 / 14), `--per-test` | today | 12.97 s | 15.9 s | 57.5 MB | 35 | — |
| | schemata | 1.23 s | 1.6 s | 8.1 MB | 1 | — |
| monorepo-go `svc` unit (9 / 13), README calls, no footprints | today | 9.09 s | 11.2 s | 27.3 MB | 26 | 6.1 MB |
| | schemata | 1.77 s | 1.4 s | 4.4 MB | 1 | 4.9 MB |
| monorepo-go `svc` integration (8 / 13), `-tags integration -run TestCheckout` | today | 12.14 s | 9.5 s | 24.3 MB | 23 | 5.0 MB |
| | schemata | 1.90 s | 1.0 s | 4.1 MB | 1 | 0.3 MB |
| fzf sample A (291 / 412) | today | 618 s | 3709 s | 382 MB (22 mirrors + 360 temp) | 587 | 7.7 GB¹ |
| | schemata run 1 | 241 s | 722 s | 183 MB | 1 + 35 fallback | 362 MB¹ |
| | schemata run 2 | 181 s | 635 s | 164 MB | 1 + 35 fallback | 12 KB¹ |
| fzf sample B (43 / 95), dedicated GOCACHE warmed by `go test ./...` | today | 107 s | 565 s | 370 MB | 96 | 1.14 GB |
| | schemata | 53 s | 158 s | 141 MB | 1 + 14 fallback | 80 MB |

Samples: fzf at 99bfd5a, `measure --suite unit --per-test` first (284 tests), then mutants on
**A** = `src/util/chars.go src/tokenizer.go src/merger.go src/history.go` (a leaf package every other
imports, and the big `src` package), **B** = `src/merger.go src/history.go`. ¹ A shares the repo's GOCACHE
with other processes (growth includes theirs); B is the clean cache number. Schemata on A: 269 sites
switched, 22 by fallback (6 constant expression, 5 part of a constant expression, 5 the textual mutant
regroups the chain, 2 case value, 2 go vet's bools check, 1 untyped constant context, 1 operand type); no
switch failed the type check. The schemata peak is the binaries (four test binaries) plus the fallback
runs' link outputs in `<run>/gotmp`; today's is the mirrors plus each worker's go build dirs.

**Verdict parity.** go-footprints, monorepo-go unit and integration: every site's outcome, sentinel,
killers and narrowing identical (go-footprints is also the e2e test). fzf, every difference:

| run | site | today | schemata | cause |
|---|---|---|---|---|
| A, run 1 | `merger.go:162 - → ''`, `merger.go:174 0 → 1` | killed by `TestMergerUnsorted` | killed by `TestMergerSorted`(+`Unsorted`) | `merger_test.go` builds its data with unseeded `math/rand`: which test catches a mutant varies run to run (reproduced: the textual mutant of 162 fails `TestMergerSorted` in 5 of 6 `go test` runs) |
| A, run 1 | `util/chars.go:180 != → ==` | killed, 26 killers | killed, 24 killers (no `TestLongStringWithNormalize`, `TestResultPositionsWithReusedSlab`) | the mutant makes `IsBytes` lie, so fzf reads a `[]byte` as `[]rune` through `unsafe`: an out-of-bounds read whose result depends on memory layout. The instrumented binary hit `fatal error: fault` in `TestLongString` (reproduced by hand), which ends the binary before the two later tests; the textual build reads garbage and fails them. Run 2 matched today |
| A, run 2 | `merger.go:167 && → \|\|` | killed by `TestMergerSorted` | **survived** | `confirmKills` caught `TestMergerSorted` failing at random (random data) and uncredited it; the site had no other killer. Plus killer-set differences on five merger sites, same cause |
| B | `merger.go:158 - → ''`, `158 1 → 0`, `167 ! → ''`, `167 && → \|\|` | killed by `TestMergerUnsorted` | **survived** | `confirmKills` caught `TestMergerUnsorted` failing at random and uncredited it; today's run happened not to. 17 more merger sites changed killer between the two random tests |

No difference has another cause: every outcome difference is a test `confirmKills` flagged as flaky, every
killer-set difference is in fzf's random-data merger tests or the layout-dependent `unsafe` read. The
smoke test runs every switched site of a corpus both ways (switch vs textual mutant) and compares output.

**Leftovers** (fzf, `src/util/chars.go`, interrupted 20 s into the mutant runs; dedicated TMPDIR):

| | normal end | SIGINT | kill -9 | the next run after kill -9 |
|---|---|---|---|---|
| today | nothing | nothing (exit 130) | 10 mirrors (22 MB) + 10 worker temps (218 MB), 31 orphaned test processes | removed at start (ClearWork), processes gone |
| schemata | nothing | nothing (exit 130) | 1 run dir (23 MB) + 10 worker temps (0.6 MB), 3 orphaned test processes | note `reaped 1 mutants run dir(s) a run that died left`; nothing left |

(`.coderefinery/work/raw` is measure's raw-report dir, not the engine's, and is left as today.) Since
2026-11-16 the orphaned test processes of either engine live only until the next run, which kills them (§9).

**The built engine (2026-11-16)**: the real binary on an APFS clone of monorepo-go (a git copy), the README's
three calls with `--set mutants.engine=<engine> --mutants=all` (each call also measures results and
coverage), one after the other, a dedicated TMPDIR per engine; load average 29–37. CPU is `time -p`'s user +
sys of measure and its children; peak disk as above.

| call | engine | wall | CPU user+sys | peak disk | mutants |
|---|---|---|---|---|---|
| `lib` unit | schemata | 4.05 s | 2.5 s | 6.2 MB | 1 killed, 2 survived, 5 uncovered |
| | mirrors | 6.56 s | 3.9 s | 8.8 MB | the same |
| `svc` unit | schemata | 3.02 s | 1.8 s | 4.3 MB | 7 killed, 2 survived, 4 uncovered |
| | mirrors | 22.57 s | 11.6 s | 23.7 MB | the same |
| `svc` integration | schemata | 3.38 s | 1.8 s | 4.0 MB | 6 killed, 2 survived, 5 uncovered |
| | mirrors | 17.11 s | 9.9 s | 23.6 MB | the same |

Every schemata call: every site switched, one build of test binaries, no fallback. After each engine's three
calls: no `work/mutants`, no `work/workers`, nothing in the TMPDIR, a clean `git status`, no process left.

### Rust (2026-11-16, the built engine vs mirrors)

Same machine, rustc and cargo 1.99.1, cargo-nextest 0.9.151, `--max-workers` default (10); load average 14–72
(other agents). Each project is an APFS clone under the worktree's `.local/tmp` (fixtures: a git copy; ripgrep:
the bench repo at 91f5d22 without its `target/` and `.coderefinery/`), a dedicated TMPDIR per run. Each call
first stores its layers (results, coverage, footprints with `--per-test`) with the same command, then the timed
call `measure --mutants=all --set mutants.engine=<engine>` carries those and runs only the mutants. CPU is
`time -p`'s user + sys; peak disk the max of `du` of `.coderefinery/work` (mirrors' workers and their target
dirs, the run dir with its target dirs) plus the TMPDIR, sampled every 0.2 s (ripgrep: 1 s). Cargo builds:
cargo processes that compiled at least one crate, counted by a logging `RUSTC_WRAPPER` (under schemata the
user's wrapper, run by the engine's).

| call (sites run / total) | engine | wall | CPU user+sys | peak disk | cargo builds (rustc runs) |
|---|---|---|---|---|---|
| rust-footprints `cargo nextest run --workspace`, `--per-test` (6 / 6) | mirrors | 9.33 s | 11.7 s | 14.5 MB | 17 (51) |
| | schemata | 3.65 s | 4.9 s | 2.5 MB | 1 (3) |
| monorepo-rust `core_lib` unit (4 / 8) | mirrors | 6.84 s | 6.4 s | 8.8 MB | 11 (33) |
| | schemata | 3.57 s | 3.6 s | 2.3 MB | 1 (3) |
| monorepo-rust `app` unit, `-E 'binary(price)'` (9 / 12) | mirrors | 9.12 s | 20.7 s | 30.2 MB | 26 (121) |
| | schemata | 3.26 s | 6.6 s | 3.5 MB | 1 (5) |
| monorepo-rust `app` integration, `-E 'binary(checkout)'` (8 / 12) | mirrors | 8.87 s | 18.0 s | 26.8 MB | 23 (106) |
| | schemata | 2.04 s | 5.4 s | 3.5 MB | 1 (5) |
| ripgrep `crates/globset/src/glob.rs` (117 / 121), `--project crates/globset`, `--per-test`, `NEXTEST_TEST_THREADS=1 cargo nextest run -p globset` | mirrors | 174.9 s | 790.3 s | 1017 MB | 223 (586) |
| | schemata | 70.3 s | 264.8 s | 195 MB | 28 (82): 2 instrumented + 26 fallback runs |

Every fixture call: every site switched, one build, no fallback. ripgrep: 102 sites switched, 15 by fallback
(12 tuple field index, 2 macro argument, 1 the switch does not compile: `tokens[0] == Token::RecursivePrefix`,
the index switched whole moves a non-Copy element out of the slice, E0508; demoted in round 2) in one fallback
slot. The schemata peak is two target dirs (the instrumented build and the fallback slot's); mirrors' is ten.

**Verdict parity.** Every site's outcome, sentinel, narrowing and killers are identical under both engines on
every call: rust-footprints and the three monorepo-rust README calls (`TestSchemataEngineJudgesLikeTheMirrorsOnRust`,
with `core_lib/src/lib.rs:16 * -> /`, `to_cents`, killed only by app's unit suite and uncovered by core_lib's),
the fallback test crate (`TestSchemataEngineFallsBackLikeTheMirrorsOnRust`: a pattern, a tuple field, a switch
of `String + &str` and one of `k / 1` that rustc rejects, both `<build>` under both engines), and all 121 sites
of the ripgrep sample (99 killed, 18 survived, 4 uncovered; the two `<build>` kills are `self.0` → `self.1`
tuple fields). No verdict differs.

**Leftovers** (ripgrep sample, interrupted 20 s into the mutant runs; dedicated TMPDIR):

| | normal end | SIGINT | kill -9 | the next run after kill -9 |
|---|---|---|---|---|
| mirrors | nothing | nothing (exit 130) | 1 run dir, 10 mirrors with their target dirs (575 MB), 10 empty worker temps, 28 processes left running | note `reaped 1 mutants run dir(s) a run that died left, killing 36 process(es) it left running`; nothing left |
| schemata | nothing | nothing (exit 130) | 1 run dir (119 MB: copy and target dirs), 10 empty worker temps, 4 processes left running | note `reaped 1 mutants run dir(s) a run that died left, killing 5 process(es) it left running`; nothing left |

After every normal run: no `work/mutants`, no `work/workers`, an empty TMPDIR, a clean `git status`, no process
left (`.coderefinery/work/raw` is measure's raw-report dir, as for Go).

### Expected gains

- **Time**: a switched mutant costs one exec of the already-built binaries instead of a compile of the
  package, its dependents and a link of every test binary: 5–10× faster wall and 8–10× less CPU on the
  small fixtures, 2.0–3.4× wall and 3.6–5.8× CPU on fzf, where survivor confirmations (full suite, ~15 s of tests
  each) dominate what is left. Fallback sites keep today's cost minus the mirror and with a warm cache.
- **Disk**: no mirror (fzf's are small, 22 MB; a repo with large sources or many workers pays N copies today),
  and no per-worker go build dirs: peak 2.1–2.6× lower on fzf, 6–7× on the fixtures. The build cache grows
  14× less (1.14 GB → 80 MB on sample B) because there is one instrumented build and the fallback builds
  happen at the real paths the cache already knows.
- **Leftovers**: one locked run dir, reaped by the next run; a `kill -9` leaves 0.6 MB of temp instead of
  218 MB, and 3 orphaned test processes instead of 31 (fewer processes per run: no `go` build trees), which
  the next run kills (as it kills the mirrors' 31).
- **Monorepos and store-merge CI**: overlays cross module boundaries (`go.work`: svc's suite mutates lib with
  no `replace`, verified), and concurrent runs in one checkout no longer clear each other's workers.
- The relative gain grows with build cost (large packages, many dependents, Rust's `target/`) and shrinks
  with test cost (a suite whose tests dominate gains only the build share).
- **Rust, measured**: 2.5× wall and 3× CPU on the ripgrep sample, 5.2× less peak disk (two target dirs instead
  of ten), 223 cargo builds down to 28; 1.9–4.3× wall, 1.8–3.3× CPU and 3.8–8.6× disk on the fixtures. What is
  left on ripgrep is the tests (one thread, a survivor's confirmation runs the whole globset suite), the
  fallback slot's builds (26, one at a time), and cargo's no-op check on every run (≈ 0.1 s, serialized on the
  target dir's lock).

## 13. Decisions (2026-11-16: every recommended default accepted)

1. **Opt-in or default for Go?** Opt-in: `mutants.engine: "mirrors" | "schemata"`, default `"mirrors"`,
   validated like every key (any other value exits 1: `config: mutants.engine must be "mirrors" or
   "schemata", got "…"`); `--set mutants.engine=schemata` for one call. Default-on after one release, keeping
   `mirrors` as the escape hatch. The spike's `CODEREFINERY_MUTANTS_ENGINE` env var is gone.
2. **The engine in the run key?** No: identical verdicts are the contract; the note says which engine ran (§8).
3. **Full-suite runs of binaries that do not import the mutated package?** Skipped, after the package-graph
   check (§5.4, `go list -test` Deps). Same verdicts as mirrors on go-footprints (the survivors' confirmations
   of quote's mutants skip the pricing binary) and on every monorepo-go call
   (`TestSchemataEngineJudgesLikeTheMirrorsOnGo`).
4. **Worker TMPDIR inside the run dir?** No: system temp, names derived from the worker path (§9).
5. **Tests writing into the tree under parallel workers**: accepted and documented (§7, §11): the race between
   workers is new, the writes are not. A project keeps mirrors with `projects.<dir>.mutants.engine: "mirrors"`
   (built: a top-level `projects` section keyed by project dir, holding `mutants.engine` for now; it beats
   the top level, and `--set projects.<dir>.mutants.engine=…` addresses it).
6. **Warm Python runner**: fork per mutant from a parent that imported everything with id 0, restart the parent
   every 100 mutants and on an anomaly; no in-process re-run without a fork (design only, §7).
7. **Kill orphaned sessions after kill -9?** Yes, by recorded pid and start time, for mirrors too (§9). Test:
   a Go package whose test hangs under mutation; measure is killed with -9 in the canary, its test processes
   are checked alive, the next measure kills them and removes the run dir
   (`TestAKilledMeasuresTestRunsAreKilledByTheNextRun`, both engines; it fails with the reaper disabled).
8. **Compile failures**: compile once, map each diagnostic's position to the innermost switch span, demote
   that site, repeat; bisect only what cannot be mapped. Go maps the in-process type check's positions (§5.3);
   an error outside every switch sends the package to the per-mutant fallback, and a `go test -c` that fails
   after a clean type check sends the group to it (neither happened on the fixtures or fzf). Rust maps rustc's
   JSON diagnostics by byte offset in the instrumented copy (§6.3); bisection is for an error no switch holds.

## 14. What the spike learned the hard way

- The helper file imports `os` and `strconv`, which a package need not import: their export data must be
  listed with the mutated packages' deps, or every instrumented package fails its type check (first run:
  12 of 12 sites fell back).
- `-cover` silently ignores `-overlay` (§5.1): a coverage flag in the call would have made every mutant survive.
- A switch is not the textual mutant when the text regroups (`&&`/`||`) or when vet rejects the text; both
  were found by comparing the two, not by reasoning, and are now fallbacks plus a smoke test.
- go's compile errors under `-overlay` name the backing file with a broken relative path; the in-process
  type check avoids parsing them.
- test2json is no longer a file in `GOTOOLDIR` (go 1.24+): `go tool -n test2json`.
- Under fzf's `unsafe` code a mutant's crash point depends on the binary's memory layout, so the killer set
  of such a mutant is not reproducible by either engine.

### What the Rust engine learned the hard way

- A switch whose mutant branch holds a literal must keep the literal next to what rustc checks with it:
  `x / 0` and a constant out-of-bounds array index fail the textual mutant's build (deny-by-default lints), so a
  literal switched alone made `<build>` kills into kills by tests (the smoke test caught `arr[0]` → `arr[1]`).
  Switched with its operator or its index expression, the lint fires in the instrumented build at that switch,
  which falls back and fails its build as the textual mutant does.
- An index expression switched whole is a copy: only where its element is read; and a comparison reads by
  reference, so a non-Copy element there does not compile and falls back (ripgrep's one demotion).
- rustc reports type errors and stops before its lints: demotion takes a round per phase.
- Cargo's freshness follows rustc's dep-info, which names the sparse copy's files: a fallback slot that linked
  its previous mutant's file back to the original would keep the mutant compiled (the link's modification time
  is the original's); the slot rewrites it.
- `cargo generate-lockfile` (or the first build) writes `Cargo.lock`, an input of the call: a benchmark that
  stores the layers first must have it before, or the timed call re-runs them.

## References

[1] R. Untch, A. J. Offutt, M. J. Harrold, *Mutation Analysis Using Mutant Schemata*, ISSTA 1993, doi:10.1145/174146.154265 — https://bibtex.github.io/ISSTA-1993-UntchOH.html
[2] Stryker, *Announcing Stryker 4: mutation switching* — https://stryker-mutator.io/blog/announcing-stryker-4-mutation-switching
[3] Stryker, *Mutation switching* — https://stryker-mutator.io/blog/mutation-switching/
[4] Stryker, *Static mutants* — https://stryker-mutator.io/docs/mutation-testing-elements/static-mutants
[5] StrykerJS configuration (`tempDirName`, `inPlace`, `maxTestRunnerReuse`, `ignoreStatic`) — https://stryker-mutator.io/docs/stryker-js/configuration/
[6] Stryker, *Announcing StrykerJS v6 beta* (hot reload) — https://stryker-mutator.io/blog/announcing-stryker-js-v6-beta/
[7] Stryker.NET, *Mutant schemata* — https://stryker-mutator.io/docs/stryker-net/technical-reference/mutant-schemata/
[8] mutmut README (stats, fork/forkserver, `mutants/`) — https://github.com/boxed/mutmut
[9] mutmut source, `src/mutmut/mutation/trampoline.py` (`MUTANT_UNDER_TEST`, `wrap_in_trampoline`) — https://github.com/boxed/mutmut/blob/main/src/mutmut/mutation/trampoline.py
[10] PIT, basic concepts (minions, bytecode mutants) — https://pitest.org/quickstart/basic_concepts
[11] Mull, *How Mull works* — https://mull.readthedocs.io/en/0.17.1/HowMullWorks.html ; *Mull it over* — https://arxiv.org/pdf/1908.01540
[12] cargo-mutants, *How it works* / `--in-place` — https://mutants.rs/how-it-works.html , https://mutants.rs/in-place.html
[13] cargo-mutants, *Parallelism* — https://mutants.rs/parallelism.html
[14] go-mutesting — https://github.com/zimmski/go-mutesting
[15] gremlins — https://github.com/go-gremlins/gremlins , https://pkg.go.dev/github.com/go-gremlins/gremlins/internal/engine
[16] universalmutator — https://pypi.org/project/universalmutator/
[17] `go help build` (`-overlay`), `go help testflag` — https://pkg.go.dev/cmd/go
