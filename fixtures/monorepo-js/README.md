# monorepo-js

Permanent fixture for the monorepo model (docs/design-monorepo.md): npm workspaces, Vitest 3.2.7.
`npm ci` at this root links `node_modules/@m/core` to `packages/core`, so web imports core through a real
workspace link. Install with `fixtures/setup-tests.sh`.

```
package.json                      workspaces: packages/*, apps/*
packages/core/src/index.js        clamp, round2, toCents, percentOf
packages/core/test/core.test.js   3 tests (clamp low arm, clamp in range, round2)
apps/web/src/price.js             price, priceInCents (use @m/core)
apps/web/src/render.js            renderPrice (needs a DOM)
apps/web/test/price.test.js       shared: runs in BOTH projects
apps/web/test/render.dom.test.js  dom project only
apps/web/vitest.config.js         test.projects: unit (node) + dom (jsdom)
```

## Measure calls (one per suite)

```
coderefinery measure --project packages/core --suite unit -- npx vitest run
coderefinery measure --project apps/web --suite unit -- npx vitest run --project unit
coderefinery measure --project apps/web --suite dom  -- npx vitest run --project dom
```

Run each from the fixture root (the repository root of a git copy): `--project` names the project, and measure
runs the command after `--` from that project's directory (`packages/core`, `apps/web`).

## Expected facts

Suites: `core/unit` (3 tests), `web/unit` (`price.test.js`, 3 tests), `web/dom` (`price.test.js` again plus
`render.dom.test.js`, 4 tests). `apps/web/test/price.test.js` is one file run by two suites, so its test ids
collide and get the `@suite` form. Both copies kill the same mutants; refine judges them as one test (kills
unioned), so neither copy is ever shadowed by the other or zero-kill while the other kills.

| fact | value |
|---|---|
| covered ONLY by a dependent | `toCents` (core) is covered by web's `priceInCents` test (web/unit and web/dom) and by no core test |
| arm covered ONLY by a dependent | `clamp`'s `n > hi` arm (lines 6-7): taken by web's "caps the discount" test (`clamp(90, 0, 50)`); core's tests take only the `n < lo` arm and the middle |
| covered by both | `round2` (core's own test and web's `price`), `clamp` (core: low arm and middle; web: high arm and middle) |
| covered by nobody | `percentOf` (lines 20-21 of core): any mutant there survives every suite |
| covered ONLY by one suite of one project | `renderPrice` (`apps/web/src/render.js`) by web/dom; web/unit leaves it at 0% |

Mutants (applied by hand, results of the commands below):

| mutant | core/unit | web/unit | web/dom |
|---|---|---|---|
| `clamp`: `return hi;` becomes `return lo;` | survives | killed | killed |
| `toCents`: `n * 100` becomes `n * 10` | survives | killed | killed |
| `percentOf`: `* 100` becomes `* 10` (no test covers it) | survives | survives | survives |
| `round2`: `/ 100` becomes `/ 10` | killed | killed | killed |

So `clamp`'s high arm and `toCents` mutants are killed only by the dependent's suites (both web suites);
the `percentOf` mutant is on a line no suite covers.

## Native commands used to verify

```
source harness/env.sh
npm ci --no-audit --no-fund

# tests (from the project dir)
(cd packages/core && npx vitest run)
(cd apps/web && npx vitest run --project unit)
(cd apps/web && npx vitest run --project dom)

# cross-package coverage: allowExternal lets core's files (outside web's root) count. The default
# coverage excludes drop external files, so the include/exclude pair is explicit.
(cd apps/web && npx vitest run --project unit --coverage --coverage.reporter=text \
    --coverage.allowExternal --coverage.include='**/src/**' \
    --coverage.exclude='**/node_modules/**' --coverage.exclude='**/test/**')
(cd apps/web && npx vitest run --project dom ...same flags...)
```

Observed: with web/unit, `packages/core/src/index.js` shows uncovered lines `3-4` (low arm) and `20-21`
(`percentOf`); lines 6-7 (high arm) and 16-17 (`toCents`) are covered. Core's own run leaves `6-7,16-17,20-21`
uncovered. web/unit leaves `render.js` at 0%; web/dom covers it at 100%.
