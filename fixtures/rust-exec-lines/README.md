# rust-exec-lines

Permanent fixture for the executable lines of the Rust coverage reader: llvm-cov's own line rule (LCOV
`DA`), never every line of a multi-line region, and the test-only code (`#[cfg(test)]` items and test
functions) left out whichever path reports the file. No external dependencies, so `Cargo.lock` is not
committed (setup removes it).

```
Cargo.toml              [workspace] members shapes, other
shapes/src/lib.rs       #[derive] struct Mark and enum Stray, classify, total, largest, evens, unused;
                        a #[cfg(test)] fn, a top-level #[test] fn and a #[cfg(test)] mod tests
shapes/src/extract.rs   parse, parse_all; a #[cfg(test)] pub(crate) mod tests (as pdfxray's extract.rs)
other/src/lib.rs        double; a #[cfg(test)] mod tests
```

## Measure calls (one per suite)

```
coderefinery measure --project shapes --suite unit -- cargo nextest run -p shapes
coderefinery measure --project other --suite unit -- cargo nextest run -p other
```

## Expected facts

| fact | value |
|---|---|
| derive lines | no line of `Mark` or `Stray` (lib.rs 5-19) is executable |
| exec lines | a suite's executable lines of a file it ran are `cargo llvm-cov --lcov`'s `DA` lines minus the test-only items |
| test code | lib.rs 70-97 (the `#[cfg(test)]` fn, the `#[test]` fn, `mod tests`) and extract.rs 27-46 never count |
| one set per file | other/unit never runs shapes: its rows of `shapes/src/*.rs` (from the binaries shapes/unit left) have shapes/unit's executable lines, none hit; a row our parser fills (a file no report maps) never adds to them, so the union of both suites is shapes/unit's numbers |
