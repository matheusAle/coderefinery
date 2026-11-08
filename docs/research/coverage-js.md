# Per-test line and branch-arm coverage for JavaScript / TypeScript

Research for the "branch arm -> tests" inverse index, the direct-vs-transitive footprint split and the
footprint comparison. Everything marked **verified** was run on 2026-11-06 (Node 24.13, macOS, 10 cores)
in the scratch projects under `.local/research/js/` (`v3` = Vitest 3.2.7, `v4` = Vitest 4.1.12, `jest` =
Jest 30.2.0 plain JS, `jestts` = Jest 30.2.0 + babel preset-typescript, `nt` = node:test). Claims marked
**(unverified)** come from reading package source or docs and were not run.

## 1. Result in one paragraph

Per-test footprints in ONE run work on every runner, with no change to the user's project:

- **Jest** (`coverageProvider: babel`, the default): a `setupFilesAfterEnv` hook snapshots/diffs
  `globalThis.__coverage__` per test. Needs nothing extra installed.
- **Vitest**: the same hook against `globalThis.__VITEST_COVERAGE__` with `coverage.provider=istanbul`
  (needs `@vitest/coverage-istanbul`), OR, with only `@vitest/coverage-v8` installed, a hook that takes V8
  precise coverage per test through `node:inspector` and converts it with the `ast-v8-to-istanbul` that
  ships inside `@vitest/coverage-v8`. The V8 variant gave the same hit arms as Istanbul on every if,
  else-if, ternary, switch, `&&`/`||`/`??` and loop in the fixtures; it differs only on `default-arg`.
- **node:test / mocha+c8**: V8 inspector in a `--import`/`--require` preload (plain JS: offsets map
  straight to the source).
- The per-file fallback (one run per test file, native reporter) costs about 1.0 to 2.2 s per file on the
  small fixtures, dominated by startup.

## 2. Capability matrix

| Runner / provider | Line | Branch arms | Per-test, one run | Per-file | Native format | Go-stdlib parse of the result |
|---|---|---|---|---|---|---|
| Vitest 3.2 / 4.1, `istanbul` | yes (`s`, `statementMap`) | **typed, arm-precise** (`if`, `cond-expr`, `binary-expr`, `switch`, `default-arg`) | **yes, verified** (hook on `__VITEST_COVERAGE__`) | yes (`vitest run <file> --coverage`) | `coverage-final.json` (Istanbul JSON), lcov | `encoding/json`, trivially |
| Vitest 3.2 / 4.1, `v8` | yes | typed arms via AST-aware remap: default in 4.x, `coverage.experimentalAstAwareRemapping` in >= 3.2; without it, one anonymous range per block (v8-to-istanbul) | **yes, verified** (inspector hook + post-step conversion) | yes | `coverage-final.json`, lcov (`BRDA` counts only) | JSON ok; lcov `BRDA` has no arm type |
| Vitest < 3.2, `v8` | yes | block ranges only | feasible, no AST conversion available **(unverified)** | yes | same | same |
| Jest 30, `babel` (default) | yes | **typed, arm-precise** | **yes, verified** (hook on `__coverage__`) | yes (`--runTestsByPath <f>`) | `coverage-final.json` (`--coverageReporters=json`), lcov | `encoding/json` |
| Jest 30, `v8` | yes | block ranges, count only | not tried; parent-process inspector, no per-test hook point **(unverified)** | yes | same | same |
| node:test (`--experimental-test-coverage`) | yes | counts only (lcov `BRDA`, 36 lines on the fixture) | no built-in per-test; **verified** inspector preload | yes (the runner is already one subprocess per file) | text, lcov | lcov is line-oriented text, easy |
| mocha + c8 | yes | counts (c8 = v8-to-istanbul) | feasible with the same preload **(unverified)** | yes | c8 JSON/lcov | JSON ok |

Built-in per-test coverage: none found in Vitest 3/4, Jest 30, node:test or c8. All of them aggregate per
process or per run. (Vitest 4's `coverage` options and node:test's flags list contain nothing per test.)

## 3. Branch semantics (what an "arm" is)

Istanbul (instrumentation, verified on `kitchen.ts`):

| Construct | Istanbul branch | Arms | Notes |
|---|---|---|---|
| `if (a) {} else {}` | `if` | 2: consequent, alternate | no `else` => arm 1 has `undefined` start/end (location-less) |
| `else if` | a nested `if` branch | the outer arm 1 starts at the inner `if` | the else-if is its own branch (id 1) |
| `a ? b : c` | `cond-expr` | 2 | |
| `a && b`, `a \|\| b`, `a ?? b` | `binary-expr` | one arm per operand (left always counted) | a chain `a && b && c` is ONE branch with 3 arms |
| `switch` | `switch` | one arm per `case`/`default` | arm start = the `case` keyword |
| `function f(n = 3)` | `default-arg` | 1 arm, counted only when the default is **used** | `defaults(1)` => 0 |
| `o?.a?.b` | none | | optional chaining is not a branch |
| `try/catch`, `for`, `while` | none | | statements only; the loop body `if` is a normal `if` |

V8 (via `ast-v8-to-istanbul`): V8 reports only blocks whose count differs from the enclosing range
(`isBlockCoverage`, ranges with `startOffset/endOffset/count`; an unexecuted `if` arm is a `count: 0` range
starting at the `{`; the right operand of `&&` is a range that begins at the operator). The AST step
re-creates the Istanbul-style typed branches from the range counts. Differences observed against Istanbul
(Vitest 3.2.7, 20 tests, `kitchen.ts` + pricing):

- `default-arg`: V8 counts the arm as hit whenever the function runs (`defaults(1)` => 1). False positive.
- else-if arm 0/1 start column: Istanbul 4:2 (3.x) vs 4:9 (V8 and Istanbul 4.x) on the same `else if`;
  match the arm by line plus nearest column, not by exact column.
- Everything else (if, ternary, switch, `&&`/`||`/`??`, loop `if`) had identical hit-arm sets AND counts.
- Optional chaining: not a branch in either.

JSX (unverified): Istanbul/V8 see the code after the JSX transform, where `cond && <X/>` and `c ? <A/> : <B/>`
are ordinary `binary-expr` / `cond-expr`. Their locations map back to the JSX expression container through
the source map, so the arm start is the JSX child expression, not the `{`.

### Matching arms to a parser's decision nodes

- Original-source coordinates: Istanbul lines are 1-based, columns 0-based; `end.column` of the open-ended
  arms can be `null`/`Infinity`. Use arm START (line, col) and ignore `end`.
- Vitest (both providers) and Jest+ts-jest/swc instrument or measure transformed JS, so the raw map is in
  esbuild coordinates. **Verified** that a minimal self-contained VLQ decoder (`vlq-check.mjs`, ~25 lines;
  portable to Go stdlib) mapping each arm start with "greatest lower bound on the generated line" reproduces
  istanbul-lib-source-maps' arm starts exactly (kitchen.ts and pricing.ts, Vitest 3.2.7 and 4.1.12).
- Jest with babel-jest + preset-typescript instruments the ORIGINAL AST before type stripping, so raw
  coordinates are already original (verified on `jestts`: no `inputSourceMap`, same lines as the final
  report). Same for plain JS.

## 4. Verified recipes

All hooks keep a per-file sparse delta, so a test with no hit in a file records nothing for it.

### 4.1 Istanbul counters, Vitest (`.metrics/pertest.setup.mjs`)

```js
import { beforeEach, afterEach, afterAll } from "vitest";
import fs from "node:fs";
import path from "node:path";
const KEY = "__VITEST_COVERAGE__";            // Jest: "__coverage__"
const OUT = process.env.CR_PERTEST_DIR || ".metrics/pertest";
const tests = [], statics = {};
let before = null;
function snap() {                              // copy of the counters only (s, f, b)
  const g = globalThis[KEY] || {}, m = new Map();
  for (const f in g) { const d = g[f], b = {};
    for (const k in d.b) b[k] = d.b[k].slice();
    m.set(f, { s: Object.assign({}, d.s), f: Object.assign({}, d.f), b }); }
  return m;
}
function delta(prev) {
  const g = globalThis[KEY] || {}, out = {};
  for (const f in g) { const d = g[f], p = prev.get(f), r = { s: {}, f: {}, b: {} }; let any = false;
    for (const k in d.s) { const n = d.s[k] - (p ? p.s[k] : 0); if (n) { r.s[k] = n; any = true; } }
    for (const k in d.f) { const n = d.f[k] - (p ? p.f[k] : 0); if (n) { r.f[k] = n; any = true; } }
    for (const k in d.b) { const a = d.b[k].map((v, i) => v - (p ? p.b[k][i] : 0)); if (a.some(Boolean)) { r.b[k] = a; any = true; } }
    if (any) { out[f] = r;
      if (!statics[f]) { const { statementMap, fnMap, branchMap, inputSourceMap, hash } = d;
        statics[f] = { hash, statementMap, fnMap, branchMap, inputSourceMap }; } } }
  return out;
}
beforeEach(() => { before = snap(); });
afterEach((ctx) => {
  const names = [];
  for (let s = ctx.task; s; s = s.suite) if (s.name && s.type !== "file") names.unshift(s.name);
  tests.push({ file: ctx.task.file.name, name: names.join(" > "), state: ctx.task.result?.state,
               cov: delta(before || new Map()) });
});
afterAll(() => { fs.mkdirSync(OUT, { recursive: true });
  fs.writeFileSync(path.join(OUT, `pertest-${process.pid}-${Date.now()}-${Math.random().toString(36).slice(2, 8)}.json`),
                   JSON.stringify({ tests, statics })); });
```

Generated config (extends the user's, setup file first, as in design-react.md §11):

```js
import base from "../vitest.config.ts";   // resolved the same way as the react profile does
export default { ...base, test: { ...(base.test || {}),
  setupFiles: [".metrics/pertest.setup.mjs", ...((base.test || {}).setupFiles || [])] } };
```

Run: `vitest run --config .metrics/vitest.config.mjs --coverage.enabled --coverage.provider=istanbul
--coverage.reporter=json --coverage.reportsDirectory=.metrics/cov` (the normal global report comes for free).

Verified on Vitest 3.2.7 and 4.1.12: 20 tests, per-test arms as expected (e.g. `ifElse neg` => `if#0 [0,1]`,
`if#1 [1,0]`), and **the per-test deltas summed over all tests equal the global `coverage-final.json`
branch counters** (0 of 13 differ); statements also equal (0 of 42) in Vitest. In Jest, 4 of 36 statements
differ: top-level statements run at `require` time, outside any test (see gotchas).

Jest variant (`.metrics/pertest.setup.cjs`): the same body, `KEY = "__coverage__"`, `require` instead of
`import`, and the id is taken from `expect.getState()`:

```js
afterEach(() => { const st = expect.getState();
  tests.push({ file: path.relative(process.cwd(), st.testPath), name: st.currentTestName, cov: delta(before) }); });
```

Run: `jest --ci --coverage --coverageProvider=babel --coverageReporters=json --coverageDirectory=.metrics/cov
--setupFilesAfterEnv <abs>/.metrics/pertest.setup.cjs`. NOTE: a CLI list REPLACES the config's
`setupFilesAfterEnv`, so pass the user's too (from `jest --showConfig`), as design-react.md §11 does.
Verified on Jest 30.2.0 (plain JS and babel-TS): sum of deltas == global, 0/12 and 0/13 branches differ.

### 4.2 Source-map remap of the raw Istanbul maps

Only needed when the file went through esbuild/swc/ts-jest (Vitest always). Emit, per file once, the
`statementMap/fnMap/branchMap/inputSourceMap` (the `statics` object above) and map every arm start with a
v3 source-map decoder. Reference JS (what the Go side, or the hook's `afterAll`, runs):

```js
const B64 = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
function decode(mappings) { const lines = []; let src = 0, oLine = 0, oCol = 0;
  for (const ln of mappings.split(";")) { let gCol = 0; const segs = [];
    for (const seg of ln.split(",")) { if (!seg) continue; const f = []; let shift = 0, val = 0;
      for (const ch of seg) { const d = B64.indexOf(ch); val |= (d & 31) << shift;
        if (d & 32) shift += 5; else { f.push(val & 1 ? -(val >> 1) : val >> 1); val = 0; shift = 0; } }
      gCol += f[0]; if (f.length > 1) { src += f[1]; oLine += f[2]; oCol += f[3]; segs.push([gCol, src, oLine, oCol]); } }
    lines.push(segs); }
  return lines; }
// lookup: last segment on generated line L (1-based) with segment.col <= column -> original (line = oLine+1, col = oCol)
```

Do NOT rely on the ids of the final `coverage-final.json` matching the raw ids: istanbul-lib-source-maps
de-duplicates entries that map to the same original location and drops unmappable ones (`mapped.js`
`addStatement/addBranch` key on the mapped location). It held on every fixture, but it is not a guarantee.
Joining by the mapped ARM START (as above) avoids it.

A post-step that uses `istanbul-lib-source-maps` (`createSourceMapStore().transformCoverage`) works on
Vitest 3.x (the package is hoisted next to `@vitest/coverage-istanbul`) and reproduces the final ids, but
**fails on Vitest 4** (the provider bundles its own copy; the package is not installed). Do not use it.

### 4.3 V8 per test, Vitest with only `@vitest/coverage-v8` (`.metrics/pertest-v8.setup.mjs`)

Run with coverage DISABLED (our inspector session owns `Profiler`; `takePreciseCoverage` resets the
counters, so it would starve Vitest's own report).

```js
import { beforeEach, afterEach, afterAll } from "vitest";
import inspector from "node:inspector"; import fs from "node:fs"; import path from "node:path";
const ROOT = process.cwd(), OUT = ".metrics/pertest-v8";
const s = new inspector.Session(); s.connect();
const post = (m, p) => new Promise((res, rej) => s.post(m, p, (e, r) => (e ? rej(e) : res(r))));
await post("Debugger.enable"); await post("Profiler.enable");
await post("Profiler.startPreciseCoverage", { callCount: true, detailed: true });
const keep = (u) => u.startsWith("file://") && !u.includes("/node_modules/") && !u.includes("/.metrics/")
                    && decodeURIComponent(u).startsWith("file://" + ROOT + "/");
const sources = {}, tests = [];
async function take() { const { result } = await post("Profiler.takePreciseCoverage"); const out = {};
  for (const r of result) { if (!keep(r.url)) continue;
    if (!r.functions.some((f) => f.ranges.some((x) => x.count > 0))) continue;
    if (!sources[r.url]) sources[r.url] = (await post("Debugger.getScriptSource", { scriptId: r.scriptId })).scriptSource;
    out[r.url] = r.functions; }
  return out; }
beforeEach(async () => { await take(); });           // discard whatever ran between tests
afterEach(async (ctx) => { /* same id logic as 4.1 */ tests.push({ file, name, cov: await take() }); });
afterAll(() => fs.writeFileSync(path.join(OUT, `pertest-${process.pid}-${Date.now()}.json`), JSON.stringify({ tests, sources })));
```

Post-step (`remap-v8.mjs`, Node, run after the tests; verified on 3.2.7 and 4.1.12):

```js
const req = createRequire(path.join(root, "package.json"));
const covV8 = createRequire(req.resolve("@vitest/coverage-v8/package.json"));
const astV8 = (await import(pathToFileURL(covV8.resolve("ast-v8-to-istanbul")).href)).default;
const { parseAstAsync } = await import(pathToFileURL(req.resolve("vitest/node")).href);
// per script: src = scriptSource from Debugger.getScriptSource
//   wrapperLength = src.indexOf("=>{{") + 4              // vite-node / module-runner wrapper "'use strict';async (...)=>{{"
//   code          = src.slice(wrapperLength, -2)          // drop the trailing "\n}}"
//   map           = JSON of /sourceMappingURL=data:application\/json;(?:charset=[^;]+;)?base64,(...)/ in src
// per (test, url):
await astV8({ code, wrapperLength, sourceMap: map, ast: await parseAstAsync(code), coverage: { url, functions } });
```

The result is a normal Istanbul map in ORIGINAL coordinates with typed branches, per test.

### 4.4 V8 per test, node:test (`--import <abs>/pertest.mjs`)

`beforeEach/afterEach` imported from `node:test` in the preloaded module apply to the root tests of every
file (each file is a subprocess); `t.name` is the test name (`t.fullName` exists in newer Node for nested
tests **(unverified)**; `t.filePath` gave the file). Same inspector calls as 4.3. Verified:
`node --test --import pertest.mjs` on `fixtures/javascript` produced per test `[{name:"plural", file:...format.test.mjs,
urls:["format.mjs"]}, ...]` (6 of 6 tests). Plain `.js/.mjs` needs no wrapper or source map in Node 24
(offsets are file offsets; CJS has no wrapper since `compileFunction`; **unverified** for older Node, where
c8 uses a 62-character CJS wrapper). With a TS loader (tsx, ts-node) the source-map problem of 4.3 returns.

## 5. Per-test id mapping

| Runner | Inside the hook | Joins with the JUnit model as |
|---|---|---|
| Vitest | `ctx.task.file.name` (relative to root) and the suite chain from `ctx.task.suite` (skip `type === "file"`) joined with `" > "` | built-in junit: `classname="test/unit/pricing.test.ts"`, `name="tierRate > rate for gold"` (**verified identical** strings; `it.each` names are the formatted titles) |
| Jest | `expect.getState().currentTestName` (suite chain + title joined by a single space) and `expect.getState().testPath` (absolute) | jest-junit default: `classname`/`name` = `"{classname} {title}"` = the same space-joined string (**verified**); the suite chain is ambiguous when titles contain spaces, so keep the whole string, do not split |
| node:test | `t.name`; file from `t.filePath` | node junit reporter `testcase name` = test name; nested names are not prefixed |

`it.each` / `test.each`, duplicate titles and `.skip/.todo` need care: duplicate full names within a file
collide; skipped tests have no hook run (no `afterEach`), so they simply have no footprint.

## 6. Gotchas

- **Parallel workers**: every worker/file writes its own `pertest-<pid>-<time>-<rand>.json` in `afterAll`;
  Go merges the files. Verified with 4 workers (Vitest default pool) and 10 cores (bench).
- **Isolation**: Vitest `isolate: true` (default) gives each test file a fresh module graph and fresh
  counters. With `--no-isolate` (or `poolOptions.*.isolate=false`) the globals persist between files: the
  diff approach still works (never reset counters yourself); Vitest's istanbul `startCoverage` zeroes the
  counters between files, harmless to a diff taken inside a test. **(unverified for no-isolate)**
- **Concurrency**: `it.concurrent`, `describe.concurrent`, `sequence.concurrent`, `jest.concurrent` and
  async work leaking past `afterEach` break attribution (deltas interleave). Generated config must force
  sequential tests (`sequence.concurrent: false`; Jest's default is sequential within a file). Detect with
  `ctx.task.concurrent` and drop to the per-file fallback for that file.
- **Module load time**: statements at module top level run while the file is imported, before `beforeEach`,
  so they belong to no test (verified: 4 of 36 Jest statements). Lazy `import()`/`require()` inside a test is
  attributed to that test. For "who executes this module" use the module-load set separately
  (global-minus-sum) if ever needed; arms and function bodies are not affected.
- **Module caching**: with isolation, the first test of a file that touches a dependency pays nothing extra
  in the counters (the dependency was loaded at import). Under Jest `resetModules`/`jest.isolateModules`
  inside a test creates NEW instrumented copies and new `__coverage__` entries (same path, fresh counters):
  the diff-by-file-key still works because the object is the shared global entry, but copies re-registering
  can reset counts. **(unverified)**
- **Counter reset**: do not zero `__coverage__` between tests; a diff leaves the normal report intact.
- **Source maps**: Vitest raw Istanbul maps are in esbuild coordinates (see 4.2). V8 data are offsets into
  the wrapped script; the wrapper length is not a public API (4.3 finds it by the `=>{{` marker and must
  fail loudly if absent). The `sourceMappingURL` has `charset=utf-8;` in the data URI.
- **`ast-v8-to-istanbul` AST reuse bug**: converting a second time with the SAME parsed AST silently drops
  all `binary-expr` branches (the library marks nodes in a module-level `WeakSet`). Parse per conversion.
  Found because the first test converted fine and later ones lost `&&`/`||`/`??` arms.
- **Debugger domain**: `Debugger.enable` was needed only for `getScriptSource`; fetch each script once.
- **Vitest 4**: `coverage.all` was removed (use `coverage.include`); `@vitest/coverage-istanbul` bundles its
  own `istanbul-lib-source-maps`; the global key stays `__VITEST_COVERAGE__`. Vitest 3: `coverage.all`
  defaults to true. For per-test hooks we do not need uncovered-file entries.
- **Provider availability**: the hook route with `istanbul` needs `@vitest/coverage-istanbul@<vitest version>`
  (the user's projects usually have `coverage-v8`; today's design-tests.md already asks them to install
  providers). The V8 route needs nothing beyond `coverage-v8` and Vitest >= 3.2 (where `ast-v8-to-istanbul`
  is a dependency; 3.2.7 has 0.3.12, 4.1.12 has 1.0.7).
- **Test files in the output**: filter the test files themselves out of the footprints (the V8 route lists
  them, and so does Istanbul if `coverage.exclude` does not).

## 7. Cost (Vitest 3.2.7, 10 cores)

Synthetic project: 100 source modules x 10 branchy functions (a chain, so test file N imports modules 0..N),
100 test files x 20 tests = 2000 tests.

| Run | Wall time | Output |
|---|---|---|
| baseline `vitest run` | 12.3 s | |
| `--coverage` v8 (json) | 17.1 s | |
| `--coverage` istanbul (json) | 48.1 s | |
| istanbul + per-test hook | 56.1 s (+8 s over istanbul, about +17 %) | 9.3 MB raw JSON |
| V8 per-test hook (coverage off) | 21.1 s | 94 MB raw JSON (ranges + script sources, un-compacted) |
| V8 conversion, 2000 tests | < 100 s (the run was cut by a 100 s timeout and finished; not timed precisely) | 143 MB remapped JSON |

Observations: V8 collection is cheap; its cost is the post-step (one AST parse + conversion per test and
script) and the size of the raw data. Istanbul instrumentation itself is the dominant cost of the Istanbul
route, and the hook adds a modest 17 %. Per-file fallback on the fixtures (cold, including startup):

| Command | Time |
|---|---|
| `vitest run` whole suite, ts-tests (3 files) | 1.97 s; with `--coverage` 1.55 s (noise: startup dominated) |
| `vitest run <file> --coverage` | 1.46 to 2.16 s per file |
| `jest --ci` whole suite (4 files) | 1.26 s; with coverage 1.06 s |
| `jest --ci --runTestsByPath <file> --coverage` | 0.98 to 1.18 s per file |
| `node --test --experimental-test-coverage` | single run, per-file subprocesses; 65 ms of test time |

So the fallback is roughly (number of test files x ~1.5 s) on small suites, run serially; parallelism by
file is possible but must write to distinct `--coverage.reportsDirectory`/`--coverageDirectory` (Vitest's
`cleanOnRerun` and Jest would otherwise clobber one another).

## 8. Useful flags

| Concern | Vitest | Jest |
|---|---|---|
| Provider | `--coverage.provider=istanbul\|v8` | `--coverageProvider=babel\|v8` |
| Output | `--coverage.reporter=json\|json-summary\|lcov`, `--coverage.reportsDirectory=` | `--coverageReporters=json\|lcov`, `--coverageDirectory=` |
| Keep report when tests fail | `--coverage.reportOnFailure=true` | reports are written even on failure |
| Clean between runs | `--coverage.clean`, `--coverage.cleanOnRerun` (watch) | n/a |
| Which files | `--coverage.include`, `--coverage.exclude`, `--coverage.all` (3.x only) | `--collectCoverageFrom=<glob>` (repeatable), `--coveragePathIgnorePatterns` |
| One file | `vitest run <path-filter>` | `--runTestsByPath <abs>` |
| One test | `-t "<name pattern>"` | `--testNamePattern "<regex>"` / `-t` |
| Ours | `--config .metrics/vitest.config.mjs --coverage.enabled=false` for V8 mode | `--setupFilesAfterEnv` (replaces the list) |

## 9. Recommendation for coderefinery

1. **One mechanism per runner, one output shape.**
   - Jest: Istanbul counters hook via `--setupFilesAfterEnv` (4.1). Default provider, nothing to install.
   - Vitest: the V8 per-test hook + `ast-v8-to-istanbul` post-step (4.3) when only `coverage-v8` is
     present (the common case, and the one design-tests.md already requires); the Istanbul hook (4.1) when
     `@vitest/coverage-istanbul` is installed (exact `default-arg`, no wrapper heuristic, cheaper post-step).
     Prefer Istanbul if present, else V8, else the existing install hint. Vitest < 3.2 without the AST
     library: per-file fallback.
   - mocha + c8, node:test: V8 inspector preload (4.4); plain JS needs no remap; TS needs the 4.2 decoder.
   - Fallback for anything else, flaky attribution (concurrent tests) or hook failure: one native coverage
     run per test file. Granularity is then "test file", the footprint is the file's total.
2. **Put all JS in generated files under `.coderefinery/work/raw/` (`.metrics/` when this was written), extend the user's config, never edit it** (the
   `design-react.md` §11 pattern). A single Node post-step `pertest-remap.mjs` there, spawned by Go after the
   run, resolves everything it needs from the user's own `node_modules` via `createRequire`, so no new
   dependency is added, and emits the standard file. Go stays stdlib-only (JSON only).
3. **Standard output (`footprints.json`; built: `measure --per-test` stores it, design-footprints §3)**, ids as in the JUnit model
   (`classname` + `name`):

   ```json
   {"version": 1, "runner": "vitest", "provider": "istanbul|v8|babel", "granularity": "test|file",
    "files": {"src/pricing.ts": {"arms": [{"id": 0, "type": "if", "line": 2, "col": 2, "n": 2}], "stmts": 12, "fns": 3}},
    "tests": [{"file": "test/unit/pricing.test.ts", "name": "tierRate > rate for gold", "state": "pass",
      "hits": {"src/pricing.ts": {"b": {"0": [1, 0]}, "s": {"3": 1}, "f": {"0": 1}}}}]}
   ```

   `files[].arms` is the static table in ORIGINAL coordinates (arm start only: `type`, `line`, `col`, arm
   count `n`; `null` position for a location-less implicit else); `tests[].hits` is sparse (omit zero
   counters). Arm `(file, branchId, k)` is activated by a test iff `hits.b[branchId][k] > 0`. The inverse
   index "arm -> tests" and footprint compare are then pure Go over this file. Join to the parser's
   decision nodes by (file, line, nearest col), arm index = position in the arm list; handle a missing
   `else` as the arm with no location (its count is the `if` count minus the taken arm).
4. **Direct vs transitive**: the footprint already lists every file a test touches. A file is a direct
   target when it is the test's subject under the usual name/directory/import heuristic (e.g.
   `quote.service.test.ts` => `quote.service.ts`) or its only first-level import; everything else the test
   executes is a transitive dependency. No runtime call stack is needed.
5. **Guardrails**: refuse per-test mode and fall back to per-file for files with concurrent tests; print
   one line when falling back; verify at the end that the sum of the per-test deltas matches the global
   report within top-level (import-time) statements, and fail the per-test mode otherwise (this check
   passed on every verified case, so it is a cheap safety net against attribution bugs).
6. **Cost expectation**: Istanbul route = global Istanbul run + about 17 % (per-test hook); V8 route = about
   the baseline + 70 % for collection, plus a conversion step that scales with tests x touched files (about
   100 s for 2000 tests on a 10-core machine, so convert once per distinct (script, function-range-set), or
   skip tests with no new arm set, if suites grow larger).

## 10. Not verified (follow up before relying on it)

- Jest 29, `ts-jest`, `@swc/jest` (the `inputSourceMap` path of the Istanbul hook is generic but untested).
- Vitest `--no-isolate`, `pool: threads`, browser mode, workspaces/projects; `it.concurrent` handling.
- JSX conditional arms; `jest.isolateModules`/`resetModules`; mocha+c8; node:test nested `fullName`.
- Older Node CJS wrapper length for node:test; V8 per-test in Jest (`coverageProvider: v8`).
- Documentation citations were not fetched (no network step); behaviour above comes from running the tools
  and from reading `@vitest/coverage-istanbul@3.2.7/4.1.12` (`dist/index.js`, `dist/provider.js`),
  `@vitest/coverage-v8@4.1.12` (`dist/index.js`, `dist/provider.js`), `ast-v8-to-istanbul@0.3.12/1.0.7`
  (`dist/index.mjs`) and `istanbul-lib-source-maps@5` (`lib/transformer.js`, `lib/mapped.js`) in the scratch
  `node_modules`. Upstream references to confirm: Vitest "Coverage" guide (providers, `experimentalAstAwareRemapping`),
  Jest "Configuration" (`coverageProvider`, `collectCoverageFrom`), Node.js "Test runner" and "Inspector"
  (`Profiler.takePreciseCoverage` resets counters) docs, V8 "Block code coverage" blog.
