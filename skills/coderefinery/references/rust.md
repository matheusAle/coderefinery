# Rust

Files: `.rs`. Skipped: `target/`, test directories, and `mod tests` blocks.
Namespace: `crate::module`; methods are `crate::module::Type`.

## crap and mutate: coverage

- Per nearest `Cargo.toml` (workspaces included): `cargo llvm-cov --lcov` when
  `cargo-llvm-cov` is installed, else `cargo tarpaulin --out Lcov`.
- With neither installed, crap installs cargo-llvm-cov
  (`rustup component add llvm-tools-preview`, `cargo install cargo-llvm-cov --locked`)
  and says so on stderr (upstream behaviour). If that fails, Rust scores 0%.
- mutate runs `cargo test` in the nearest `Cargo.toml` directory.
- stderr `Rust coverage exited <n> in <module>` means a failed build or tests.

## coderefinery test

- `cargo llvm-cov nextest --no-report --no-fail-fast` with a generated nextest
  profile, then `cargo llvm-cov report --json` and `--lcov`.
- A crate in a cargo workspace runs from the workspace root (the nearest
  `[workspace]` manifest that does not exclude it): one run for every member.
- Needs cargo-nextest and cargo-llvm-cov:
  `install cargo-nextest: cargo install cargo-nextest --locked`,
  `install cargo-llvm-cov: cargo install cargo-llvm-cov --locked`.
  Plain `cargo test` has no stable JUnit output, so it is not supported.
- The generated `--config-file` replaces the project's `.config/nextest.toml`
  for these runs.
- nextest runs no doctests: under `mutate --attribute`, a mutant only a doctest
  kills survives.
- Test ids start with the nextest binary id (`crate`, `crate::bin/x`), plus the
  file for a `tests/<x>.rs` binary (in a workspace, the member's file:
  `crates/x/tests/y.rs`).
- Status: sample-only (`--footprints` live-tested on `fixtures/rust-footprints`).
- `mutate --attribute` with a shared `CARGO_TARGET_DIR` gives each worker its
  own target dir.

## Test footprints (`test --footprints`)

- Runs `cargo nextest run` under `cargo llvm-cov show-env --branch` instead of
  `cargo llvm-cov nextest`, with a generated cargo target runner
  (`.metrics/tests/rust/footprints/runner.sh`) that gives each test process its
  own profile; each test is exported on its own binary, then the profiles are
  deleted. The report, `llvm-cov.json` and `lcov.info` are the merge of all of
  them. The project is not touched.
- The instrumented build goes to `target/coderefinery-footprints` (under
  `CARGO_TARGET_DIR`: `coderefinery-footprints/<hash>`, one per crate dir): the
  first run builds once more. `RUSTC_BOOTSTRAP=1` lets stable rustc take the
  branch flag.
- Units are regions (`l1:c1-l2:c2`) and, for `if`/`while` conditions and each
  `&&`/`||` operand, branch outcomes (`l1:c1-l2:c2#t|#f`). `match` arms and `?`
  are regions only. The header says `(rust region)`.
- Targets are read from the `#[test]` fn body, `assert_eq!(f(x), ..)` included,
  through `use`, `crate::`, `super::`; methods are matched by name over the
  types the test's module imports or defines.
- Your own target runner (`CARGO_TARGET_<HOST>_RUNNER`, `[target.<host>]
  runner`) is chained. A `[target.'cfg(..)'] runner` makes it one profile per
  test binary (every test of a binary gets the binary's footprint; the `tool`
  in footprints.json says so): ignore "same path" findings between tests of one
  binary then.
- Hints (exit 1): `cannot set up per-test footprints: cargo llvm-cov show-env: ...`,
  `... no llvm-cov in <dir>: rustup component add llvm-tools-preview`.
- Doctests have no footprint (nextest does not run them).

## Branches

- Granularity `region`, from llvm-cov JSON: `region 13:5-15:6 never executed`.
  Real `branch` data only with llvm-cov `--branch` (nightly), and then it says
  branch.
- tarpaulin reports lines only: `No branch data: rust (tarpaulin reports lines only)`.
  Use `coderefinery test` (llvm-cov) for branch lines.

## Approximate or different

- Only `mod tests` is skipped. Functions in `mod test` or other `#[cfg(test)]`
  modules are scored like production code.
- A `fn` directly inside a block is not an entry (charged to the enclosing
  function); a `fn` in an `impl` inside a block is.
- Files tree-sitter-rust itself cannot parse cleanly (`try!(...)`, `~` in token
  trees, `str![...]`, negative const arguments, ...) are parsed where the meaning
  is unambiguous, otherwise they contribute nothing.
