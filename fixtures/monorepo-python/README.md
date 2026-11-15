# monorepo-python

Permanent fixture for the monorepo model (docs/design-monorepo.md): a uv-style workspace
(`[tool.uv.workspace]`, members `core` and `api`, api depends on core through `[tool.uv.sources]`).
No `uv sync` is needed: api's pytest config puts `../core/src` on `pythonpath`, so `import mcore` works with
the shared test venv. `.venv` at the fixture root is a symlink to the repo's pytest + pytest-cov venv,
created by `fixtures/setup-tests.sh` (untracked).

```
pyproject.toml                    [tool.uv.workspace] members core, api
core/src/mcore/__init__.py        clamp, round2, to_cents, percent_of
core/tests/test_core.py           3 tests (clamp low arm, clamp in range, round2)
api/src/mapi/pricing.py           price, price_in_cents (use mcore)
api/src/mapi/checkout.py          checkout_total (uses price)
api/tests/test_price.py           3 unit tests
api/tests/test_checkout.py        1 test marked `integration`
api/pyproject.toml                addopts = -m 'not integration'; marker `integration`
api/pytest-integration.ini        addopts = -m integration (selects only the marked test)
```

## Measure calls (one per suite)

```
coderefinery measure --project core --suite unit -- python -m pytest
coderefinery measure --project api  --suite unit -- python -m pytest
coderefinery measure --project api  --suite integration --kind integration -- python -m pytest -c pytest-integration.ini
```

Run each from the fixture root (the repository root of a git copy): measure runs the command after `--` from the
`--project` dir (`core`, `api`), with the fixture's `.venv` python (`../.venv/bin/python` when it is not on PATH). The `unit` call of api keeps the user's `-m 'not integration'` from `api/pyproject.toml`;
the integration call swaps the ini file, so it selects the test the first one deselects.

## Expected facts

Suites: `core/unit` (3 tests), `api/unit` (3 tests, 1 deselected), `api/integration` (1 test, 3 deselected).

| fact | value |
|---|---|
| covered ONLY by a dependent | `to_cents` (core, line 14) is covered by api's `test_price_in_cents_converts_the_price` and by no core test |
| arm covered ONLY by a dependent | `clamp`'s `n > hi` arm (core line 5): taken by api's `test_price_caps_the_discount_at_50_percent`; core's tests take the low arm and the middle |
| covered by both | `round2` (core's own test and api's `price`), `clamp` (core: low arm and middle; api: high arm and middle) |
| covered by nobody | `percent_of` (core line 18): any mutant there survives every suite |
| covered ONLY by the integration suite | `checkout_total` (api `checkout.py` line 5); api/unit leaves it at 0% |

Mutants (applied by hand to `core/src/mcore/__init__.py`):

| mutant | core/unit | api/unit | api/integration |
|---|---|---|---|
| `clamp`: `return hi` becomes `return lo` | survives | killed | survives |
| `to_cents`: `n * 100` becomes `n * 10` | survives | killed | survives |
| `percent_of`: `* 100` becomes `* 10` (no test covers it) | survives | survives | survives |
| `round2`: `/ 100` becomes `/ 10` | killed | killed | killed |

So the `clamp` high-arm and `to_cents` mutants are killed only by a dependent's suite (api/unit); the
`percent_of` mutant is on a line no suite covers.

## Native commands used to verify

```
source harness/env.sh
fixtures/setup-tests.sh                       # links .venv
cd fixtures/monorepo-python

.venv/bin/python -m pytest core
.venv/bin/python -m pytest api                                          # 3 passed, 1 deselected
.venv/bin/python -m pytest -c api/pytest-integration.ini api            # 1 passed, 3 deselected

# coverage over both roots, run from the workspace root (set COVERAGE_FILE to keep .coverage out of the tree)
.venv/bin/python -m pytest api --cov=core/src --cov=api/src --cov-branch --cov-report=term-missing
```

Observed missing lines: core/unit `core/src/mcore/__init__.py` 5, 14, 18 and all of api; api/unit core
lines 3 (low arm) and 18, `checkout.py` 5; api/integration core lines 3, 5, 14, 18 and `pricing.py` 10.

When re-running mutants by hand, set `PYTHONDONTWRITEBYTECODE=1`: restoring a file within the same second can leave
a stale `.pyc` that hides the mutation.
