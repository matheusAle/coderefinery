# monorepo-rust

Permanent fixture for the monorepo model (docs/design-monorepo.md): a Cargo workspace with `core_lib` and
`app` (depends on `core_lib` by path). All tests are integration tests under each crate's `tests/`. No
external dependencies, so `Cargo.lock` is not committed (setup removes it).

```
Cargo.toml                 [workspace] members core_lib, app
core_lib/src/lib.rs        clamp, round2, to_cents, percent_of
core_lib/tests/core.rs     3 tests (clamp low arm, clamp in range, round2)
app/src/lib.rs             price, price_in_cents, checkout_total (use core_lib)
app/tests/price.rs         3 tests
app/tests/checkout.rs      1 test
```

## Measure calls (one per suite)

```
coderefinery measure --project core_lib --suite unit -- cargo nextest run -p core_lib
coderefinery measure --project app --suite unit -- cargo nextest run -p app -E 'binary(price)'
coderefinery measure --project app --suite integration --kind integration -- cargo nextest run -p app -E 'binary(checkout)'
```

## Expected facts

Suites: `core_lib/unit` (3 tests), `app/unit` (`tests/price.rs`, 3 tests), `app/integration`
(`tests/checkout.rs`, 1 test).

| fact | value |
|---|---|
| covered ONLY by a dependent | `to_cents` (core_lib lines 15-17): covered by app's `price_in_cents_converts_the_price`, by no core_lib test |
| arm covered ONLY by a dependent | `clamp`'s `n > hi` arm (line 6): taken by app's `price_caps_the_discount_at_50_percent`; core_lib's tests take the low arm and the middle |
| covered by both | `round2` (core_lib's own test and app's `price`), `clamp` (core_lib: low arm and middle; app: high arm and middle) |
| covered by nobody | `percent_of` (core_lib lines 19-24): any mutant there survives every suite |
| covered ONLY by one app suite | `checkout_total` (app lines 8-10): by app/integration only; app/unit misses it |

Mutants (applied by hand to `core_lib/src/lib.rs`, each suite run once per mutant):

| mutant | core_lib/unit | app/unit | app/integration |
|---|---|---|---|
| `clamp`: `return hi;` becomes `return lo;` | survives | killed | survives |
| `to_cents`: `(n * 100.0)` becomes `(n * 10.0)` | survives | killed | survives |
| `percent_of`: `* 100.0` becomes `* 10.0` (no test covers it) | survives | survives | survives |
| `round2`: `/ 100.0` becomes `/ 10.0` | killed | killed | killed |

So the `clamp` high-arm and `to_cents` mutants are killed only by the dependent's unit suite (app's
`tests/price.rs`); the `percent_of` mutant is on a line no suite covers.

## Native commands used to verify

```
source harness/env.sh
cd fixtures/monorepo-rust

cargo nextest run --workspace                      # 7 passed
cargo nextest run -p core_lib
cargo nextest run -p app -E 'binary(price)'
cargo nextest run -p app -E 'binary(checkout)'

# coverage; --workspace reports core_lib's lines even when only app's tests ran
cargo llvm-cov nextest --workspace --show-missing-lines                                  # all suites
cargo llvm-cov nextest --workspace -E 'package(core_lib)' --show-missing-lines           # core_lib/unit
cargo llvm-cov nextest --workspace -E 'binary(price)' --show-missing-lines               # app/unit
```

Observed missing lines in `core_lib/src/lib.rs`: all suites 19-24; core_lib/unit 6, 15-17, 19-24;
app/unit 3, 19-24 (so 6 and 15-17 are covered by the dependent alone); app/integration 3, 6, 15-17, 19-24.
