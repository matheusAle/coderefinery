# Rust

Files: `.rs`. Skipped: `target/`, test directories, and test-only code: `#[cfg(test)]` items (any module name) and `#[test]` functions.
Namespace: `crate::module`; methods are `crate::module::Type`.

## Picking the calls

- Projects: the members of the Cargo `[workspace]`. One call can run every
  member from the workspace root (`cargo nextest run --workspace`), or one
  call per member with `-p <crate>` (`--project crates/core -- cargo nextest
  run -p core`).
- Suites: unit and integration tests run together by default; split them with
  nextest filters (`-E 'kind(test)'` for `tests/*.rs`, `-E 'kind(lib)'`) or
  `--test <name>`. `#[ignore]` tests are a suite of their own
  (`--run-ignored only`, or `all` to include them); tests behind features or
  `required-features` need `--features` / `--all-features`. Doctests do not
  run under nextest: a doctest suite is an opaque command.
- Example (a workspace with `core_lib` and `app`, app's `tests/checkout.rs`
  an integration suite):
  ```
  coderefinery measure --project core_lib --suite unit -- cargo nextest run -p core_lib
  coderefinery measure --project app --suite unit -- cargo nextest run -p app -E 'binary(price)'
  coderefinery measure --project app --suite integration --kind integration -- cargo nextest run -p app -E 'binary(checkout)'
  ```

## The command you pass and what measure adds

- `cargo nextest run` and `cargo test` both run as `cargo llvm-cov nextest
  <your arguments> --no-tests=pass --tool-config-file coderefinery:<generated
  nextest.toml> --profile coderefinery --ignore-run-fail --no-report`, then
  `cargo llvm-cov report --json`. `cargo test` has no stable JUnit, so it is
  run through nextest with the same package and filter arguments. The
  generated profile turns fail-fast off and writes JUnit. measure adds no
  `--workspace`: your `-p` decides which crates run. Without coverage it is
  plain `cargo nextest run`. Each run first clears stale profiles
  (`cargo llvm-cov clean --profraw-only`).
- Needs cargo-nextest and cargo-llvm-cov (exit 2 with the line):
  `install cargo-nextest: cargo install cargo-nextest --locked`,
  `install cargo-llvm-cov: cargo install cargo-llvm-cov --locked`.
- Coverage covers every crate of the workspace the run builds, so app's
  tests count for core_lib. CRAP uses llvm-cov's line records.
- nextest runs no doctests: a mutant only a doctest kills survives.
- Test ids start with the nextest binary id (`crate`, `crate::bin/x`), plus the
  file for a `tests/<x>.rs` binary (in a workspace, the member's file:
  `crates/x/tests/y.rs`).
- Status: sample-only (`--per-test` run end to end on `fixtures/rust-footprints`,
  calls on `fixtures/monorepo-rust`).

## measure --per-test

- Runs `cargo nextest run` under `cargo llvm-cov show-env --branch` instead of
  `cargo llvm-cov nextest`, with a generated cargo target runner that gives
  each test process its own profile; each test is exported on its own binary.
  The coverage layer is the merge of all of them. The project is not touched.
- The instrumented build goes to `target/coderefinery-footprints` (under
  `CARGO_TARGET_DIR`: `coderefinery-footprints/<hash>`, one per crate dir): the
  first run builds once more. `RUSTC_BOOTSTRAP=1` lets stable rustc take the
  branch flag.
- Units are regions (`l1:c1-l2:c2`) and, for `if`/`while` conditions and each
  `&&`/`||` operand, branch outcomes. `match` arms and `?` are regions only.
  refine's footprints section says `rust region`.
- Targets are read from the `#[test]` fn body, `assert_eq!(f(x), ..)` included,
  through `use`, `crate::`, `super::`; methods are matched by name over the
  types the test's module imports or defines.
- Your own target runner (`CARGO_TARGET_<HOST>_RUNNER`, `[target.<host>]
  runner`) is chained. A `[target.'cfg(..)'] runner` makes it one profile per
  test binary (every test of a binary gets the binary's footprint): ignore
  "same path" findings between tests of one binary then.
- A collector that cannot be set up leaves the suite at level 0 data with a
  note (exit 0): `cannot set up per-test footprints: no llvm-cov in <dir>:
  rustup component add llvm-tools-preview (level 0 data only)`, `cannot set up
  per-test footprints: cargo llvm-cov show-env: ...`.
- Doctests have no footprint (nextest does not run them).
- A test that runs the built binary (`Command::new(env!("CARGO_BIN_EXE_x"))`,
  assert_cmd) gets the binary's code in its footprint: the child inherits the
  test's profile path, and the test is exported with the bin targets too.
  Mutants of `src/main.rs` then run, narrowed to that test. A child started
  with `env_clear()` writes no profile; under a `cfg(..)` runner (one profile
  per test binary) a child's profile is not read.

## measure --mutants

- Each mutant runs the call's own command (as `cargo nextest run` with the
  generated profile) in a worker copy of the repository, narrowed with
  nextest filters to the tests whose footprint executes the mutated line when
  the suite has footprints; a survivor is re-run with the whole suite. Each
  worker builds into its own `target/` (`CARGO_TARGET_DIR` points there,
  whatever the environment or `.cargo/config` say), so parallel workers never
  run each other's mutant; each worker builds once.

## Untested arms

- Granularity `region`, from llvm-cov: `region 13:5-15:6 never executed`. It
  names unexecuted code inside an executed branch point, not an arm.

## Approximate or different

- Test-only code is never scored nor counted as executable: `#[cfg(test)]`
  items under any name, and `#[test]` functions. Upstream skips only `mod
  tests` (docs/DEVIATIONS.md R2).
- Executable lines are llvm-cov's own (its LCOV `DA` lines), so `#[derive]`
  and type definitions are never uncovered code.
- A `fn` directly inside a block is not an entry (charged to the enclosing
  function); a `fn` in an `impl` inside a block is.
- Files tree-sitter-rust itself cannot parse cleanly (`try!(...)`, `~` in token
  trees, `str![...]`, negative const arguments, ...) are parsed where the meaning
  is unambiguous, otherwise they contribute nothing.
