# Rust

Files: `.rs`. Skipped: `target/`, test directories, and `mod tests` blocks.
Namespace: `crate::module`; methods are `crate::module::Type`.

## measure

- Module: the cargo workspace of the file's crate (the nearest `[workspace]`
  manifest that does not exclude it), else the crate: one run for every
  member. Local `path = "..."` dependencies outside it are part of its inputs.
- Command: `cargo llvm-cov nextest --no-report --no-fail-fast --config-file <generated> --profile coderefinery`,
  then `cargo llvm-cov report --json` and `--lcov`. The generated nextest
  profile turns fail-fast off and writes JUnit; it replaces the project's
  `.config/nextest.toml` for these runs.
- Needs cargo-nextest and cargo-llvm-cov (exit 2 with the line):
  `install cargo-nextest: cargo install cargo-nextest --locked`,
  `install cargo-llvm-cov: cargo install cargo-llvm-cov --locked`.
  Plain `cargo test` has no stable JUnit output, so it is not supported.
- CRAP uses llvm-cov's line records.
- nextest runs no doctests: a mutant only a doctest kills survives.
- Test ids start with the nextest binary id (`crate`, `crate::bin/x`), plus the
  file for a `tests/<x>.rs` binary (in a workspace, the member's file:
  `crates/x/tests/y.rs`).
- Status: sample-only (`--per-test` run end to end on `fixtures/rust-footprints`).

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
- Setup failures stop the module (exit 2):
  `cannot set up per-test footprints: no llvm-cov in <dir>: rustup component add llvm-tools-preview`,
  `cannot set up per-test footprints: cargo llvm-cov show-env: ...`.
- Doctests have no footprint (nextest does not run them).

## measure --mutants

- Each mutant runs `cargo nextest run` with the generated profile in a worker
  copy of the project: the full workspace suite, never narrowed. Each worker
  builds into its own `target/` (`CARGO_TARGET_DIR` points there, whatever
  the environment or `.cargo/config` say), so parallel workers never run each
  other's mutant; each worker builds once.

## Untested arms

- Granularity `region`, from llvm-cov: `region 13:5-15:6 never executed`. It
  names unexecuted code inside an executed branch point, not an arm.

## Approximate or different

- Only `mod tests` is skipped. Functions in `mod test` or other `#[cfg(test)]`
  modules are scored like production code.
- A `fn` directly inside a block is not an entry (charged to the enclosing
  function); a `fn` in an `impl` inside a block is.
- Files tree-sitter-rust itself cannot parse cleanly (`try!(...)`, `~` in token
  trees, `str![...]`, negative const arguments, ...) are parsed where the meaning
  is unambiguous, otherwise they contribute nothing.
