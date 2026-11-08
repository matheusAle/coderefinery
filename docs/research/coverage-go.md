# Go per-test block coverage: research and recommendation

Verified on Go 1.26.1 darwin/arm64 (repo wrapper, caches in `.local`). Scratch, scripts and raw outputs:
`.local/research/go/` (`xp/` multi-package module, `ov/` overlay + exec-wrapper scripts, `blk/` block-semantics
probe, `bench.zsh` + `bench/` timings). Nothing in the repo code or fixtures was touched.

Goal: for every test, which coverage blocks it executes, so coderefinery can build (a) block -> tests,
(b) direct targets vs transitive dependencies across packages, (c) footprint comparison between tests.

## 1. Capability matrix

| Capability | What Go gives | Verified | Notes |
|---|---|---|---|
| Granularity | **Block** (basic block of statements). No branch, no condition, no MC/DC. | yes (section 4) | modes: `set`, `count`, `atomic` only. `grep mcdc` in `cmd/cover` and `cmd/compile/internal/base`: no hit. |
| Per test, ONE process | `runtime/coverage` `ClearCounters` + `WriteCountersDir` between `m.Run()` calls, injected with `go test -overlay` (generated `_test.go`) | yes | needs `-covermode=atomic`; fails if the package already has a `TestMain`; shared process state bleeds between tests (section 5). |
| Per test, process per test | `go test -c` once, then `bin -test.run '^T$' -test.coverprofile=F` per test; or one `go test -exec wrapper` | yes | any mode (count ok), exact isolation, nothing to inject. **Recommended.** |
| Per test, `go test` per test | `go test -run '^T$' -coverprofile` | yes | works, 5-15x slower than the compiled binary (relink + startup each time). |
| Per package | `go test -coverprofile=C ./...` | yes | each package's block counts only its own tests unless `-coverpkg` is set. |
| Cross-package | `-coverpkg=./...` (or an explicit list) | yes | one profile per test binary; merged profile repeats blocks once per binary (section 3). |
| Output format | text coverprofile `file:l.c,l.c nstmt count`; binary covdata dir (`covmeta.*`, `covcounters.*`) | yes | covdata -> text via `go tool covdata textfmt`. |
| Parse with Go stdlib only | text profile: yes (already `coverage.ParseGoBlocks`). covdata: **no** (format is `internal/coverage`, not importable; the dump is documented unstable) | yes | for covdata we shell out to `go tool covdata`. |
| `testing.Coverage()` | one float (fraction of statements so far) | yes | useless for footprints. |
| `GOCOVERDIR` | **ignored by test binaries**; they need `-test.gocoverdir=DIR` | yes | GOCOVERDIR is for `go build -cover` programs only. |

## 2. Verified recipes

### 2.1 Recommended: compiled test binary, one process per test (no project edits)

```sh
source harness/env.sh
go test -c -covermode=count -coverpkg=./... -o .metrics/tests/go/bin/quote.test ./quote   # go 1.26 also accepts ./... with -c (writes <pkg>.test into cwd; use -o DIR/)
cd quote                                   # test binaries must run in the package dir (testdata, relative paths)
../bin/quote.test -test.list '.*'          # TestQuoteGold TestQuoteEmpty TestLabel TestBoth
../bin/quote.test -test.run '^TestQuoteGold$' -test.count=1 -test.coverprofile=TestQuoteGold.out
```
`TestQuoteGold.out` (cross-package, `quote` test runs `pricing`; shortened):
```
mode: count
example.com/xp/pricing/pricing.go:5.35,6.19 1 1
example.com/xp/pricing/pricing.go:6.19,8.3 1 1
...
example.com/xp/quote/quote.go:7.26,9.3 1 2
```
A per-binary profile has **no duplicate keys** (`uniq -d` = 0, 22 lines), so no dedupe is needed per test.

Single-command variant, one `go test` for all packages, results stream included (verified with `-json`):
```sh
CR_OUT=.metrics/tests/go/fp go test -json -count=1 -covermode=count -coverpkg=./... -exec ./execwrap.sh ./...
```
`execwrap.sh` ($1 = test binary, rest = the `-test.*` flags go test builds): `-test.list '.*'`, then per test
`"$bin" -test.run "^$t\$" -test.coverprofile="$out/$t.out" <forwarded flags minus -test.run/-test.coverprofile>`.
`go test -json` still yields one `pass/fail` per `Package`+`Test` (and subtests) because the wrapper's stdout
flows through test2json. The wrapper would be a hidden coderefinery subcommand (stdlib only). Do not pass
`-coverprofile` to the outer `go test` (the wrapper owns the profiles). Name the output by import path, not by
`basename(pwd)` (two packages named `util` collide).

Subtests: `-test.run '^TestLabel$/^big$'` runs only that subtest; the parent body still runs, so the subtest
footprint includes the parent's setup. Parent-only footprint: `-test.run '^TestGroup$/^$'` (verified: runs
the parent, skips all subtests). Parent-only = parent run, subtest = parent run + subtest, so
`subtest - parent-only` is the subtest's own contribution.

### 2.2 Alternative: one process, overlay-injected TestMain (rejected as default)

Generated file (kept in `.local/research/go/ov/crmain_gen.go.txt`), mapped into the package with an overlay:
```json
{"Replace": {"<pkgdir>/zz_cr_test.go": "<scratch>/main.go.txt"}}
```
```sh
CR_OUT=dir CR_TESTS="^ TestQuoteGold TestLabel TestLabel/big" \
  go test -count=1 -overlay=ov.json -covermode=atomic -coverpkg=./... ./quote
```
The TestMain loops: for each name `flag.Set("test.run", ...)`, `coverage.ClearCounters()`, `m.Run()`,
`coverage.WriteCountersDir(dir/NNN)`; finally `coverage.WriteMetaDir(dir)`. Then per test:
`go tool covdata textfmt -i=dir,dir/NNN -o t.txt` (meta dir + that test's counter dir). Output for
`TestLabel/big`: `quote.go:16.26,17.9` and `18.15,19.15` only, `TestLabel/mid`: `16.26,17.9`, `20.14,21.15`.
Multi-package `go test ./...` with one overlay entry per package worked (one `CR_OUT/<importpath>/` per package).

Verified facts:
- `-overlay` adds a **new `_test.go` file** that does not exist on disk (works for test files). A new
  non-test `.go` file added by overlay under `-coverpkg` fails: `cover: ...zz_cr.go: open ...: no such file`.
- Calling `m.Run()` repeatedly is tolerated (`testing.go:2335-2349`, comment cites go.dev/issue/23129).
- `ClearCounters`/`WriteCountersDir` need `-covermode=atomic`; with `count` they return
  `... built with -covermode=count (please use -covermode=atomic)`. `-race` implies atomic
  (`go help testflag`).
- **First `ClearCounters` before any `m.Run()` fails** (`-covermode=<invalid>`: the mode is set lazily,
  `internal/coverage/cfile/emit.go:152`). Warm up with `m.Run()` under `-test.run '^$'` first, as the `^`
  entry above does, or the first test keeps all init-time blocks.
- Blocks run at process init (package var initializers, `init()`) execute before `TestMain` and are cleared:
  not attributable to any test. Against the process-per-test profiles 84/84 tests agreed, with D a subset
  of C and the difference exactly 4 init-time blocks (e.g. `lang_java.go:18.13,18.48`, `decisions.go:37.42,37.71`).
- Existing `TestMain` in the package: `multiple definitions of TestMain` -> `[setup failed]`. Repo has 2 such
  packages (`internal/cliutil`, `internal/selfupdate`). No safe injection exists (a user `TestMain` calls
  `os.Exit(m.Run())` itself); fall back to 2.1.
- Package outputs: `-json` shows `=== RUN TestGroup` once per `m.Run()` loop iteration, so subtest re-runs duplicate
  events and the `^` warm-up emits `testing: warning: no tests to run`. Results would need a separate pass.

### 2.3 covdata toolbox (all verified on per-test dirs)

```
go tool covdata merge     -i=metaDir,counters1 -o=outDir     # sums counters
go tool covdata intersect -i=A,B -o=out                       # blocks both executed  (Gold ∩ Empty -> quote.go:5.65, 10.2)
go tool covdata subtract  -i=A,B -o=out                       # A's blocks that B did not execute, counts of A kept
go tool covdata textfmt   -i=dirs [-pkg=PAT] -o=FILE          # NOT /dev/stdout (permission denied); also `mode: atomic` header
go tool covdata percent|func|pkglist|debugdump -i=dirs       # debugdump format is declared unstable
```
`-i` takes comma-separated dirs: the meta file may live in a different dir than the counter file. These ops
are set algebra on counters, handy for "footprint(A) minus footprint(B)", but our own in-memory set ops on parsed
text profiles are simpler and avoid a process per operation.

## 3. Cross-package (`-coverpkg`)

- `-coverpkg=./...` instruments all packages in every test binary. A `go test ./...` run then writes
  **one section per test binary** into the merged profile: with 2 packages the merged `cp.out` had 43 lines and
  21 duplicate block keys (the self-audit measured 11,154 on this repo, C3). The first section is the
  pricing binary (its own tests: `pricing.go:5.35,6.19 ... 2`), the second the quote binary
  (`... 1`, pricing blocks reached only through quote).
- Dedupe: sum counts per key `(import-path file, l.c, l.c)` as `coverage.ParseGoBlocks` already does (positions,
  `Hits +=`). `ParseGoProfile` (upstream) appends duplicates; do not feed it a `-coverpkg` profile.
- Without `-coverpkg` (default `./...` run) quote's run credits `pricing` nothing: `go test ./quote` coverage
  was `100% of statements` for quote only, pricing.go shows only its own tests. So direct-vs-transitive
  needs `-coverpkg`.
- For footprints dedupe is unnecessary: attribute one profile per test, the test runs in one binary, keys
  are unique (section 2.1). Summing is only needed to total a package's tests (block -> total hits).
- Direct vs transitive split: the file's import path tells the package; "direct" = blocks in the test's own
  package (`go list -f '{{.ImportPath}} {{.Dir}}'` maps import path <-> dir; coverprofile keys are import paths,
  `example.com/xp/pricing/pricing.go`; `measure` maps them to files through `go.mod`, cf. upstream bug #3 in `harness/UPSTREAM.md`). Call-depth is not in
  the data: direct-package blocks include transitive helpers called inside the same package, and a test
  that merely asserts on the return of `Quote` still executes the pricing blocks. "Direct" is
  package-level only unless we later compare against the symbol under test by name.
- `-coverpkg` cost: instruments everything, recompiles every package on a coverage-mode change (cached after
  that), and per-test profiles list all blocks of all packages (crap + `./...`: ~7,500 lines, 600 KB per test).
  Filter at parse time (keep count>0 lines only: ~0.3-3 KB sparse form).
- covdata `merge -pcombine` and `percent` give per-package totals when only totals are needed.

## 4. Block semantics (evidence: `.local/research/go/blk/b.go`, mode count)

```
 5  if a && b {            3.40,5.12 2 2    <- function entry up to and including the whole condition: ONE block
 6      n++                5.12,7.3  1 1    <- then arm
 7  } else if a || b {     7.8,7.19  1 1    <- the nested condition is a block of the else arm
 8      n += 2             7.19,9.3  1 1
 9  } else {  n += 3       9.8,11.3  1 0
12  for _, x := range xs { 12.2,12.23 1 2   <- range expression/entry; 12.23,14.3 1 1 = body
15  switch k {             15.2,15.11 1 2
16  case 1: n *= 2         16.9,17.9  1 1   <- block starts AFTER the colon (branch_go.go relies on this)
18  case 2, 3:             18.12,19.9 1 1   <- one block for both values
20  default:               20.10,20.10 0 0  <- empty arm: zero statements, zero count even when taken
22  g := func() int {...}  22.18,22.30 1 2   <- function literal body is its own block
```
- A block is a maximal straight-line run of statements with one counter incremented at its start; a panic
  mid-block still counts the whole block.
- **No blocks for `&&`/`||` operands**: `a && b` has no block for `b`; short-circuit outcomes are invisible.
  Whether `b` was evaluated can not be told, in any mode.
- **An `if` without `else` has no else-arm block.** The not-taken arm can only be derived in count/atomic mode:
  `hits(block holding the condition) - hits(then block)`. In `set` mode (the default of `go test -cover`)
  it is lost, so use `count`.
- **Empty arms** (`default:` with no body, `else {}`) are zero-statement blocks: `nstmt=0`, count 0 although taken
  (the profile line above). Cannot be reached; `branch_go.go` should treat `nstmt == 0` as unknown, not uncovered.
  Note `go tool cover` percentages ignore them.
- `for` condition/post: the loop header block counts entries; the body block counts iterations (2 vs 1 above).
- `goto`/labels/`select` cases follow the same rule (block per case body); not exercised here.
- Finer-grained option: **none** in the Go toolchain (no condition or MC/DC mode in `cmd/cover`). The only route
  is our own AST instrumentation, which would violate "never edits the project" unless done through `-overlay`,
  and is out of scope. State this as "block" everywhere, as `design-tests.md` already does.
- Mapping blocks onto decision arms (current `internal/coverage/branch_go.go`): `ParseGoBlocks` keeps positions
  and sums duplicates; arms come from matching block start positions to AST decision nodes (case/if bodies).
  Reliable parts: then-arm, case arm, loop body, func literal body. Derived parts: implicit else (count
  mode only), `&&`/`||` (not available).

## 5. Subtests and parallel tests

- Parallel **top-level** tests: in a normal run their counters interleave and cannot be separated. Process (or
  `-test.run`) per test removes the problem completely; the cost is losing parallelism between tests
  (crap: 10.4 s for 84 serial binary runs vs 5.1 s for the parallel package run). The binary runs of different
  tests can themselves be run concurrently (`xargs -P`), but they then need distinct `-test.coverprofile` files
  (default fine) and no shared fixtures on disk.
- Subtests: footprint of a case = `-test.run '^T$/^name$'`. Parallel subtests (`t.Parallel()` inside `t.Run`)
  are fine because `-run` selects one. Verified on `TestGroup/x`, `TestGroup/y`: `x` = A+C, `y` = B+C, where C
  is the parent's own call (`26.14,26.26`). Parent only (`/^$`) = C.
- Subtest names: spaces become `_`, duplicates get `#01` (documented in `go doc testing` / `testing/match.go`,
  not re-verified). `-run` splits on `/` per level and each part is an unanchored regexp, so quote with
  `regexp.QuoteMeta` and anchor `^...$`. Names in `go test -json` are the rewritten ones, so use them as-is.
- **Process-global state bleeds in a shared process (section 2.2)**: in the overlay run `TestLookupFirst` hit
  the `sync.Once` init block (`par.go:15.17,17.3`) and `TestLookupSecond` did not. Process per test gives
  each test its own lazy-init blocks (what a test "needs", independent of order). It is the main reason to
  prefer process-per-test (also: `-shuffle`, `t.Setenv`, `os.Chdir` leaks).
- Tests whose result depends on running together (order-dependent suites) fail alone; record them as
  `unattributed` rather than guessing.

## 6. Test ids

`go test -json` events carry `Package` (import path) and `Test` (`TestX`, `TestX/sub`). Same ids come out of the
`-exec` wrapper stream and the overlay run (verified above: `pass example.com/xp/quote TestLabel/big`). That
equals `design-tests.md` Locator = import path, Name = `TestX/sub`. The footprint file for a test is
`<outdir>/<importpath>/<Test>.out` (replace `/` in subtest names with `__` on disk). `File` for a test is still
resolved by grepping the package's `_test.go` for `func TestX(`. JUnit (gotestsum-style) is not needed for
Go. Last `pass|fail|skip` per `(Package, Test)` wins, so repeated names from overlay loops dedupe naturally.

## 7. Cost numbers (macOS arm64, warm build cache, `-count=1`)

A = one plain `go test -covermode=count -coverprofile`; B = `go test -run` per test; C = compile once + binary
per test (count mode); D = overlay one process (atomic, without covdata conversion).

| package | tests | A | B | C (compile + runs) | D |
|---|---:|---:|---:|---|---:|
| fixtures/go `ubfix` | 3 | 0.58 s | 1.79 s | 0.28 + 0.36 s | 0.68 s |
| fixtures/go-tests `pricing` | 7 | 0.64 s | 4.84 s | 0.36 + 0.58 s | 0.54 s |
| internal/edn | 2 | 0.62 s | 1.25 s | 0.39 + 0.74 s | 0.94 s |
| internal/coverage | 28 | 0.67 s | 18.74 s | 0.19 + 1.25 s | 1.40 s |
| internal/crap, `-coverpkg=./...` | 84 | 5.06 s | 68.65 s | 0.29 + 10.40 s | 7.16 s |

- B costs ~0.65-0.8 s per test: go test relinks the (coverage-instrumented) binary on every call.
- D needs one `go tool covdata textfmt` per test: 0.36-0.75 s each with `-coverpkg=./...` on this repo
  (36 s serial for 84 tests; it scales with the meta size, not with the test), ~0.05 s on small modules.
  C writes the text profile in the test binary at exit, so no conversion step. Total C 10.7 s vs D ~43 s serial.
- Disk: D 110 KB counters in total for 86 tests (sparse and tiny); C's per-test text profiles with
  `-coverpkg=./...` are ~600 KB each (all blocks listed, count 0 included): post-process to `count>0`
  lines (a few KB) and delete the raw ones.
- Caching: `-count=1` is required (as in the design), otherwise `go test` may replay a cached result without
  running anything. The build cache holds the instrumented compile; `-overlay` content and `-coverpkg`/`-covermode`
  are part of the cache key, so the first run per flag set pays a full compile (crap + coverpkg: ~5 s extra).
  The compiled-binary route is not affected by the test result cache at all.
- Process-per-test is also immune to a leftover goroutine or `os.Exit` in a test killing the whole run: only that
  test records `fail`.

## 8. Gotchas (short list)

1. `-coverpkg` profiles repeat blocks per binary; sum by key (`ParseGoBlocks` does, `ParseGoProfile` does not).
2. Keys are import paths, not repo paths; map through `go list` (cf. M1).
3. `count`/`set` cannot be used with `WriteCountersDir`; only `atomic`. `count` is fine for `-test.coverprofile`.
4. `ClearCounters` returns an error before the first `m.Run()`; init-time blocks are not attributable.
5. `GOCOVERDIR` is ignored by test binaries; use `-test.gocoverdir`.
6. Overlay may add `_test.go` files, not non-test files, under coverage.
7. Packages with a `TestMain` cannot be injected into.
8. Empty arms are zero-statement blocks; implicit else is derivable only in count/atomic mode; `&&`/`||`
   operands do not exist as blocks.
9. `covdata textfmt -o /dev/stdout` is rejected; write a file.
10. `go test -c ./...` writes `<pkg>.test` into the cwd (use `-o DIR/`); the binaries must be run in the package dir.
11. Cgo/`internal` test packages and external `_test` packages: footprints are per test binary, so both
    `pkg` and `pkg_test` tests of one directory share a binary and one `-test.list`; ids are still `TestX`.

## 9. RECOMMENDATION for coderefinery

1. **Mechanism**: process per test, from a compiled coverage test binary, driven by a hidden stdlib-only
   `go test -exec` wrapper subcommand (`-covermode=count -coverpkg=<module packages> -count=1 -json`). One
   `go test` invocation gives (i) the normal `results.json` stream, (ii) per-test `<importpath>/<Test>.out`
   cross-package profiles. No overlay, no `TestMain` injection, no edits to the project, files only under
   `.coderefinery/work/raw/go[/<slug>]/` (built: the hidden `coderefinery __go-exec`, `measure --per-test`). Reuses `coverage.ParseGoBlocks` (positions + sum) and keeps `count` mode, which is
   needed for the derived else arms. Cost on this repo's heaviest package: ~2x the plain run (10.4 s vs 5.1 s),
   0.2-1.3 s on the fixtures.
2. **Footprint model**: per test, the set of `(import-path file, block position)` with count>0, sparsified at
   parse time; inverse index block -> tests is a map merge. Direct = blocks in the test's package; transitive =
   blocks in other module packages (`-coverpkg` set to the module's own packages, never `all`). Keep package-
   level wording; do not claim call depth.
3. **Scope**: top-level tests by default. Run subtests separately (`/^name$` filter, parent-only `/^$`) only when
   mutation kill attribution lists a subtest as its own case (design-tests: subtests are separate cases).
   Parent with subtests = union of its children is wrong (setup blocks); use parent-only.
4. **Fallbacks**: none needed for TestMain packages (the binary route does not care). Keep the overlay one-process
   mode as a documented optimization only for big, TestMain-free packages with many small tests (D beats C
   when per-test startup dominates and `-coverpkg` is narrow); if ever added, it must warm up with `m.Run()`
   under `^$`, accept atomic mode, and flag order-dependent state as a caveat. Not worth the complexity now.
5. **Honesty in output**: label everything "block"; treat `nstmt == 0` blocks as unknown; do not report `&&`/`||`
   operand coverage; mark tests that fail when run alone as unattributed.
6. **Concurrency**: run per-test binaries with a small worker pool (`runtime.NumCPU()/2`) only when tests do
   not share disk fixtures; default to serial for reproducibility and make the pool opt-in.

## Sources

- `go help testflag` (`-covermode`, `-coverpkg`, `-exec`, `-run`, `-overlay` via `go help build`), go.dev/doc/build-cover
  (GOCOVERDIR, covdata subcommands), go.dev/blog/cover.
- Go source (1.26.1): `src/runtime/coverage/coverage.go` (API), `src/internal/coverage/cfile/apis.go:69-150`
  (`ClearCounters`, atomic requirement), `cfile/emit.go:152` (mode set lazily), `src/testing/testing.go:2335-2349`
  (`m.Run` repeated, issue 23129), `src/testing/match.go` (subtest name rewriting, not re-verified),
  `src/cmd/cover` (block construction), `src/cmd/covdata`.
- Repo: `docs/design-tests.md` (Go row), `internal/coverage/branch_go.go`, `harness/oracle-deviations.txt` (`mutate/go*`),
  `docs/self-audit.md` C3.
