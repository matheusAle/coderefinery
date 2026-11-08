# Rust coverage profiling: per-test regions and branches

Research for the per-test footprint feature (inverse index region/branch -> tests, direct vs transitive
targets, footprint comparison). Everything marked VERIFIED was run on 2026-11-06 in the scratch crates
under `.local/research/rust/` (`scratch/`: 2-crate workspace, 9 tests; `big/`: 1 crate, 300 fns, 600 tests
in 6 integration binaries). Everything marked SOURCED was not run here; sources are named.

Toolchain used: rustc/cargo 1.99.1 (LLVM 23.1.1, `llvm-tools-preview` present), cargo-llvm-cov 0.9.1,
cargo-nextest 0.9.151, macOS aarch64. Nothing was installed: asdf's rust 1.99.1 already had all of them.
No nightly toolchain exists on the machine (disk had ~3 GB free); branch coverage was done on stable with
`RUSTC_BOOTSTRAP=1` (see 2.2). Scratch footprint: scratch 49 MB, big 107 MB.

## 1. Capability matrix

| Capability | Status | Evidence |
|---|---|---|
| Region coverage (`-C instrument-coverage`) | stable, works | VERIFIED |
| Branch coverage | rustc flag `-Zcoverage-options=branch`, still unstable in 1.99.1; works on a stable compiler with `RUSTC_BOOTSTRAP=1` (env only, no Cargo.toml edit); cargo-llvm-cov `--branch` prints "requires nightly" as a warning, not an error | VERIFIED |
| `-Zcoverage-options=condition` | accepted in 1.99.1 (values are `block`, `branch`, `condition`); output identical to `branch` in our probe | VERIFIED |
| MC/DC | `mcdc` is no longer an accepted value in rustc 1.99.1; cargo-llvm-cov 0.9.1 `--mcdc` still emits `mcdc` and rustc fails ("incorrect value"). `mcdc_records` stays empty with `condition`. Treat MC/DC as unavailable | VERIFIED |
| Per-test coverage in ONE run | yes: nextest target runner script, one profraw per test process | VERIFIED (section 3) |
| Per-binary coverage | free from the same run (merge the per-test profraw by binary id), or `cargo nextest run --test <name>` | VERIFIED |
| Per-test without a nextest runner | `LLVM_PROFILE_FILE=%{ENV}` is NOT expanded (the `%{` is dropped, giving directory `NEXTEST_BINARY_ID}`) | VERIFIED |
| cargo-llvm-cov honours a user `LLVM_PROFILE_FILE` | no, it overrides it (`cargo llvm-cov nextest`), so the env var cannot carry the per-test name | VERIFIED |
| Report format | `llvm-cov export -format=text` JSON (same schema `ParseLlvmCov` reads), also lcov / cobertura via cargo-llvm-cov | VERIFIED |
| Go stdlib parse | JSON via `encoding/json`; branch tuples are plain int arrays | VERIFIED (shape) |
| Doctests | not run by nextest; `cargo llvm-cov --doctests` works here with `RUSTC_BOOTSTRAP=1` but is aggregate only | VERIFIED aggregate; per-doctest attribution not attempted |
| tarpaulin | lines (and on Linux x86_64 an optional LLVM engine); no region/branch data we can use | SOURCED (tarpaulin README); not installed here |
| grcov | consumes profraw/gcda, emits lcov/cobertura/html; same data as llvm-cov, adds nothing | SOURCED (mozilla/grcov README); not installed here |

## 2. Data model

### 2.1 What `llvm-cov export` JSON holds (VERIFIED)

`data[0]` has `files[]`, `functions[]`, `totals`.

* `functions[]`: `{name, count, filenames[], regions[], branches[]}`. One record per function instance
  (per monomorphization). `name` is the v0-mangled symbol (`-C instrument-coverage` implies v0 mangling).
* `regions[]` row: `[l1, c1, l2, c2, count, fileId, expandedFileId, kind]`. kind 0 = code region,
  1 = expansion, 2 = skipped, 3 = gap. `ParseLlvmCov` keeps kind 0 only and keys on the span.
* `branches[]` row (only with branch instrumentation): `[l1, c1, l2, c2, trueCount, falseCount, fileId,
  expandedFileId, 4]`. `ParseLlvmCov` uses b[0..5]; it reads the file-level copy in `files[].branches`.
* `files[].branches` repeats the per-function branches; `files[].mcdc_records` and `totals.mcdc` are empty
  on rustc 1.99.1. `files[].segments` is the line-sweep view (not needed for footprints).

### 2.2 Mapping onto source decision nodes (VERIFIED on `discount`, `tier`, `parse`)

| Source construct | What llvm-cov emits |
|---|---|
| `if c { } else { }` | branch record on the condition span (true/false counts) + code regions for each block |
| `a && b`, `a \|\| b` | one branch record PER operand: `vip && total > 100` gave `2:8-2:11` (vip) and `2:15-2:26` (`total > 100`); `b` has Reached only when `a` was true |
| `else if` | its condition is another branch record (`4:15-4:26`) |
| `match` arms | NO branch record. Each arm is a code region (`tier`: `12:11`, `14:9`, `14:18`, `15:14` ...). Treat arm regions as the match decision's arms: granularity region |
| `?` | NO branch record. One code region on the `?` token (`20:34-20:35` in `parse`); count 0 means the error path never ran, and the region before it is the success path |
| early `return` | the code region after it has its own count |
| foreign `macro_rules!` | expansion maps to the CALL SITE (`app/src/lib.rs:27`), and branches inside it were not emitted at all; own-crate macros were not probed |

Consequence for design-tests §2: the current rule "branch only with `--branch`, else region" holds, but a
mixed file has branch records for `if`/`&&`/`||` and only regions for `match`/`?`. `ParseLlvmCov` today
drops the region arms of a file as soon as that file has any branch record (`branched[name]`). For
footprints, keep BOTH: branch arms for conditions and region arms for `match`/`?`.

Region and branch identity (stable across tests and binaries): `file, l1, c1, l2, c2` for regions,
the same plus arm index 0/1 (true/false) for branches. A lib compiled into several test binaries (unit
binary, each integration binary) produces the same spans, so keys line up (VERIFIED: `app::quote` spans
equal in `app` and `quote_it`).

## 3. Verified recipe: per-test JSON in one run

Why a runner: nextest runs every test in its own process, so each can write its own profraw, but the file
name must contain the test id. `LLVM_PROFILE_FILE` only knows `%p %h %t %m %c %Nm`, no env expansion, and
cargo-llvm-cov overwrites the variable anyway. nextest hands every test process `NEXTEST_BINARY_ID` and
`NEXTEST_TEST_NAME`; a target runner is a stable nextest feature and can read them.

nextest also supports `[scripts.wrapper.*]` wrappers, but they need `experimental = ["wrapper-scripts"]` in
the config (VERIFIED: "experimental features used but not enabled"). The runner route needs no experiment.

`runner.sh` (the argv is `<test binary> --exact <name> --nocapture`; VERIFIED from a wrapper that dumped
ARGV and env):

```sh
#!/bin/sh
# list phase has no NEXTEST_TEST_NAME: discard its profraw
if [ -z "$NEXTEST_TEST_NAME" ]; then export LLVM_PROFILE_FILE=/dev/null
else
  d="$CR_PROF_DIR/$NEXTEST_BINARY_ID"; mkdir -p "$d"
  printf '%s\n' "$1" > "$d/$NEXTEST_TEST_NAME.bin"      # binary that owns the coverage mapping
  export LLVM_PROFILE_FILE="$d/$NEXTEST_TEST_NAME.profraw"
fi
exec "$@"
```

Without the list-phase guard, `nextest list` runs every instrumented binary and leaves empty-named
profraw files (VERIFIED: `app/-1139...profraw`).

Run (the Go CLI would do this instead of `cargo llvm-cov nextest`):

```sh
HOST=$(rustc -vV | sed -n 's/host: //p')                    # aarch64-apple-darwin
set -a; eval "$(cargo llvm-cov show-env --export-prefix)"; set +a   # RUSTC_WRAPPER, instrument flags (add --branch)
export CARGO_TARGET_DIR=$PWD/target/cr-target CR_PROF_DIR=$PWD/.metrics/prof
export CARGO_TARGET_AARCH64_APPLE_DARWIN_RUNNER=$PWD/.metrics/runner.sh   # name = host triple upper-cased, - -> _
RUSTC_BOOTSTRAP=1 cargo nextest run --no-fail-fast --config-file nextest.toml --profile coderefinery
```

Per test, with the toolchain's own LLVM (`$(rustc --print sysroot)/lib/rustlib/<host>/bin`, present when
`llvm-tools-preview` is installed, which cargo-llvm-cov already requires):

```sh
llvm-profdata merge -sparse T.profraw -o T.profdata
llvm-cov export -format=text -instr-profile=T.profdata \
   -ignore-filename-regex='/.cargo/registry|/rustc/' "$(cat T.bin)" > T.json
```

Pass ONLY the owning binary as `-object`: a test executes only its own binary. Functions that are not
linked into that binary are absent from its JSON (not zero): `local_it` shows no `core_pricing` functions at
all, while `quote_it` shows all of them. So "region absent" and "region count 0" both mean "not executed".

VERIFIED output on `scratch` (branch mode, `app tests::quote_unit`, `quote(2, false)`): branch
`6:12-6:22` (`items == 0`) true 0 / false 1; `core 2:8-2:11` (`vip`) true 0 / false 1; `core tier` regions
`14:9-14:25` hit. `core_pricing` regions are hit from an `app` test, i.e. the transitive footprint crosses
crates inside one workspace.

Tee variant (keeps the current `cargo llvm-cov nextest --no-report` + `cargo llvm-cov report` flow, VERIFIED:
9 per-test files, aggregate report still produced, 82.5% regions): the runner runs the test WITHOUT `exec`
under the per-test `LLVM_PROFILE_FILE`, keeps its exit code, then copies the profraw into cargo-llvm-cov's
own directory (`${LLVM_PROFILE_FILE%/*}`, the value cargo-llvm-cov exported) as `pertest-$$-<id>.profraw`.
It gives per-test files plus an unchanged aggregate, at the price of a shell process that stays alive.

## 4. Cost numbers (VERIFIED, `big`: 600 tests, 6 integration binaries, 300 fns, macOS M-series, 10 threads)

| Step | Time | Notes |
|---|---|---|
| plain `cargo nextest run` (cached build) | 2.8 s | baseline |
| `cargo llvm-cov nextest --no-report` (cached) | 2.5 s wall (nextest 1.9 s) | same as plain; instrumentation is cheap on tiny tests |
| nextest + per-test runner (cached) | 4.2 s | +1.4 s for 600 extra `sh` processes + profraw writes |
| cold build + run, instrumented (llvm-cov / with runner) | 4.9 s / 6.9 s | one-off; plain cold build not measured |
| `llvm-cov report --json` aggregate | 0.5 s, 0.69 MB | |
| profraw, per test | ~35 KB each, 21 MB for 600 | |
| per-test `merge` + `export` | 94 ms/test serial (56 s for 600), 9.1 s with `xargs -P8` | tools alone ~15 + 30 ms; the first attempt spent most time on 3 `rustc` shell-outs per test, resolve the sysroot ONCE |
| per-test JSON size | 380-400 KB each, 229 MB for 600 | dominated by the full region list of EVERY function in the binary, mostly zeros |
| per-BINARY (merge 100 profraw, 1 export) x 6 | 0.53 s | 100x cheaper than per test |
| separate cargo run per test file | not needed: per-binary equals the profraw of that binary merged | |

Implications:
* Do not keep per-test JSON. Stream: export, decode, keep only the hit keys, drop the JSON. Per test that is
  a few dozen to a few thousand span keys. Use a worker pool (`runtime.NumCPU()`); the export reads the binary
  (1.4 MB here, tens of MB in real projects), so cost per test scales with binary size, not with test time.
* For big suites the per-test export is the bottleneck. Cheaper alternative (not verified): export once per
  binary with all functions to get the region table, and read per-test counters directly from the profraw
  with `llvm-profdata show --all-functions --counts` (per function counters), then evaluate the region
  expressions yourself. That reimplements the counter-expression mapping; not recommended.

## 5. Mapping test ids to nextest JUnit (VERIFIED)

`target/nextest/<profile>/junit.xml` (relative to the target dir used by the run; under
`cargo llvm-cov nextest` that is `target/llvm-cov-target/nextest/<profile>/junit.xml`):

```xml
<testsuite name="app::quote_it" tests="2" ...>
  <testcase name="it_quote_vip" classname="app::quote_it" .../>
```

`classname` == `NEXTEST_BINARY_ID`, `name` == `NEXTEST_TEST_NAME`. Binary ids: `<package>` for the lib unit
binary, `<package>::<test-file>` for integration tests (`tests/quote_it.rs`), `<package>::bin/<name>`
for binaries (SOURCED, nextest docs, "binary ID"). Test names are module paths (`tests::local_unit`), so
`classname + "\x00" + name` is the key and the profraw path is `prof/<classname>/<name>.profraw`.
Windows cannot have `:` in file names: percent-encode both parts in the runner (only if Windows is a goal).
`cargo nextest list --message-format json` gives `rust-suites[binary_id].binary-path` and `testcases`,
useful to resolve the binary without the `.bin` side file (VERIFIED shape).

## 6. Gotchas

* Generics: each monomorphization is a separate `functions[]` record with the same spans
  (VERIFIED: `generic<u8>` and `generic<u32>` each 7/8 regions hit, plus a 0/8 uninstantiated record). Key
  by span and OR the hits (`ParseLlvmCov` already sums by position; for footprints use "hit if any > 0").
* Unlinked functions are absent, not zero (section 3). The universe of regions must come from a binary that
  links everything, or from the union over all binaries, not from one test's JSON.
* Macros: foreign `macro_rules!` attribute to the call site; no branch data inside (VERIFIED, one probe).
  Proc-macros and derives: generated code spans usually point at the attribute/derive; they appear as
  expansion/skipped regions (SOURCED, rustc coverage docs; not probed).
* `#[cfg(test)]` modules and test fns are instrumented regions too: filter `tests/` files and `mod tests` in
  the unit binaries when deriving "targets" (or the test body counts as its own footprint).
* `-ignore-filename-regex`: needed for registry/`/rustc/` sources if dependencies were instrumented. With
  `show-env` only workspace crates get `-C instrument-coverage` (VERIFIED: no registry files appeared).
  `cargo llvm-cov --dep-coverage` opts dependencies in (SOURCED, `--help`).
* Cross-crate: works in one workspace (VERIFIED). Path dependencies outside the workspace are not
  instrumented unless listed; a registry dependency never is.
* Doctests: nextest skips them. `cargo llvm-cov --doctests` runs under `RUSTC_BOOTSTRAP=1` (VERIFIED,
  aggregate regions rose), but each doctest is its own rustdoc-built binary, the nextest runner does not
  apply, and cargo-llvm-cov marks it unstable (issue 2 in its repo). Out of scope: mutants killed only by a
  doctest stay "survived", as design-tests already states.
* cargo-llvm-cov 0.9.1 vs rustc 1.99.1: `--mcdc` is broken (see 1). `--branch` works with
  `RUSTC_BOOTSTRAP=1`; without it rustc rejects the `-Z` flag on stable.
* A user `.cargo/config.toml` `target.<triple>.runner` is overridden by the
  `CARGO_TARGET_<TRIPLE>_RUNNER` env var; if the project already uses a runner (cross/emulator), the per-test
  runner must chain to it, or fall back to per-binary.
* `cargo llvm-cov nextest` with `--config-file` replaces the project's own nextest config; the same
  caveat as design-tests already notes.
* Profile name: JUnit lands under the profile name. A test that crashes still leaves a profraw only if the
  process exits normally or flushes; an abort/segfault/timeout-kill loses its counters (SOURCED, LLVM docs;
  not probed). Treat a missing profraw for a failed test as "no footprint".
* Parallel hygiene: with `%m` (or a fixed name) one process per file is safe; if a test spawns child
  processes of the same binary they share the name. Use `%p` in the runner file name when exact isolation
  matters (`<name>-%p.profraw`) and merge the pieces.
* Free disk: 600 tests = 21 MB profraw; delete after parsing.

## 7. RECOMMENDATION for coderefinery

1. Replace `cargo llvm-cov nextest` for the footprint run with: `cargo llvm-cov show-env` (parse its
   KEY='value' lines in Go, no shell) + `cargo nextest run` with `CARGO_TARGET_<HOST>_RUNNER` pointing at
   a generated `runner.sh` (under `.coderefinery/work/raw/rust[/<slug>]/`; `.metrics/` when this was written). One test run gives one profraw per test; this is stable nextest, no
   experimental flags and no Cargo.toml edit. Keep the tee variant if the aggregate `cargo llvm-cov report`
   must stay byte-compatible with the current flow.
2. Branch data: pass `--branch` to `show-env` and set `RUSTC_BOOTSTRAP=1` only when the user did not set a
   nightly toolchain; report granularity `branch` for `if`/`&&`/`||` and keep region arms for `match`/`?`
   in the same file (change the `branched[name]` skip in `ParseLlvmCov` for the footprint path). Do not
   plan on MC/DC. If `RUSTC_BOOTSTRAP` is not acceptable policy, fall back to regions and say so.
3. Post-process in Go with a worker pool: `llvm-profdata merge` + `llvm-cov export` (owning binary only),
   locate the tools via `rustc --print sysroot` resolved once, decode with `encoding/json`, keep only
   hit keys `(file,l1,c1,l2,c2[,arm])`, OR across instantiations, then drop the JSON. Expect about 15 ms CPU
   per test in parallel (9 s per 600 tests on 8 workers); memory stays flat.
4. Fallback levels, in order: per test (runner); per binary (merge the same profraw by `NEXTEST_BINARY_ID`,
   0.5 s for 600 tests) when the runner cannot be installed (project already has a runner, or a test crashes);
   aggregate only (today's behaviour). The binary level is a strict subset of the test level, so no second
   cargo run is ever needed.
5. Key every test by `classname/name` from nextest JUnit = `NEXTEST_BINARY_ID/NEXTEST_TEST_NAME`. Direct vs
   transitive: a hit region is direct when its file belongs to the test's own package/module (unit binary:
   same file or `mod` tree; integration binary: the files of the module under test chosen by name or by
   the mutation targets), transitive otherwise; cross-crate hits are always transitive. Build the
   inverse index from the same keys.
6. Skip tarpaulin and grcov (no additional data), skip doctests, skip MC/DC.

Not verified here: Linux/Windows behaviour (only macOS aarch64 was available), nightly toolchains (none
installed; behaviour on nightly is expected to equal the `RUSTC_BOOTSTRAP` run), projects with an existing
custom runner, crashed tests, proc-macro crates, async code, and numbers on a real-sized project
(binary sizes of 50 MB+ will raise per-test export cost).
