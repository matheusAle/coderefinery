# TypeScript and JavaScript

Files: `.ts .tsx .mts .cts .js .jsx .mjs .cjs`. Skipped: `*.test.*`, `*.spec.*`,
`__tests__/`, `node_modules/`, `dist/`, `build/`, `coverage/` and the other test
directories. Namespace: the dotted module path; methods are `module.Class`.
assay's `Duplicates` compares TypeScript and TSX only; plain JavaScript
(`.js .mjs .cjs .jsx`) is never compared, except JSX subtrees in
`Duplicate JSX` (`.tsx .jsx .js`; see `react.md`). React components and hooks
are split into their hook callbacks and handlers in the CRAP table (see
`react.md`).

## measure

- Module: the nearest `package.json`. A source file with none above it is
  `not measured: <file>: no package.json above it`.
- The runner is the first word of `scripts.test`: `vitest`, `jest` or `mocha`,
  run as `npm test -- <reporter flags>` with `CI=true`. A script
  `node ... --test ...` runs node:test with its junit and lcov reporters.
  Anything else: `cannot add a JUnit reporter to npm test ("<script>"): pass --test-command`
  (exit 2).
- Vitest: `--reporter=junit` and coverage (`--coverage --coverage.reporter=json
  --coverage.reporter=lcov`, plus `--coverage.experimentalAstAwareRemapping=true`
  on Vitest 3.2+), `--exclude=.coderefinery/**`. Needs `@vitest/coverage-v8`
  or `-istanbul`: `install the Vitest coverage provider: npm i -D @vitest/coverage-v8@<vitest version>`.
- Jest: jest-junit (`install jest-junit: npm i -D jest-junit`), `--coverage`
  with json and lcov reporters, and the project's `testPathIgnorePatterns` plus
  `.coderefinery/`.
- Mocha: mocha-junit-reporter (`install mocha-junit-reporter: npm i -D mocha-junit-reporter`)
  under c8 (`install c8: npm i -D c8`).
- node:test: V8 line coverage with branch counts per line, no named arms.
- coderefinery never installs these; the line says what to install.
- Coverage is the runner's Istanbul report (`coverage-final.json`), so CRAP for
  JS/TS can differ from crapper's own coverage run by design. Per function: the
  branch percent where the function has arms, else the line percent.
- Lockfiles and workspace manifests between the module and the root are part
  of the module's inputs.
- Status: Vitest and Jest live-tested; Mocha parser-only.

## measure --per-test

- Jest: a generated `setupFilesAfterEnv` hook (after yours, read from
  `jest --showConfig`) diffs the Istanbul counters per test; the run uses
  `--coverageProvider=babel`.
- Vitest with `@vitest/coverage-istanbul`: one run on a generated config that
  extends yours, the hook first in `setupFiles`.
- Vitest with only `@vitest/coverage-v8` (Vitest >= 3.2): the normal run, then
  a second run taking V8 coverage per test, converted by the
  `ast-v8-to-istanbul` your coverage-v8 ships. Older Vitest is exit 2:
  `cannot set up per-test footprints: Vitest <v> has no ast-v8-to-istanbul: npm i -D @vitest/coverage-istanbul@<v>`.
- Mocha and node:test: the tests run, no footprints
  (`footprints: no footprints: mocha has no per-test collector yet (Jest and Vitest have one)`,
  `node:test has no per-test collector: level 0 data only`). The exit status
  does not change; mutants are not narrowed.
- Arms are Istanbul's (`if`, `?:`, `&&`/`||`/`??` operands, `switch` cases,
  default arguments). V8 counts a default argument as taken whenever the
  function runs.
- Targets: the calls in the `it`/`test` callback (helpers in the test file
  followed) that resolve through relative imports or `require` to a function,
  a class's constructor or a method of an imported class. Calls into packages
  or path aliases are not targets.
- Concurrent tests (`it.concurrent`, `test.concurrent`) are re-run one by one.
- Code at module top level belongs to no test. Generated files live under
  `.coderefinery/work/raw/typescript/`; your config is not edited.

## measure --mutants

- Each mutant runs `npm test -- <test files> <reporter flags>` in a worker
  copy of the project: source and test files are real copies (Vite's file
  checks under jsdom and Jest's crawler, which skips symlinks, both see them),
  `node_modules` is linked. With footprints it is narrowed to the test files of
  the tests that execute the mutated line; a survivor is re-run with the full
  suite. node:test always runs the full suite.
- Files that import `react` also get the React operators (see `react.md`).

## Untested arms

- Granularity `branch`, from Istanbul: arm-precise for `if`, `?:`,
  `&&`/`||`/`??` operands, `switch` cases and default arguments
  (`if (total > 0) · false arm never taken`,
  `subtitle && <p>{subtitle}</p> · operand 2 never evaluated`).
- node:test (V8) and an `lcov.info` from `--test-command` give lines and
  branch counts only.

## Approximate or different

- Express-style route callbacks are their own entries (`GET /users#2`). The
  detection has no receiver check, so `cache.get("k", cb)` becomes `GET k`.
- Class-field arrows and `var`/`module.exports` functions are not entries, and
  their branch points are counted nowhere.
- Object or class-expression methods inside a named class's method are counted
  twice and namespaced to the outer class.
- Files the parser rejects contribute nothing: `export type * from "m"`, a bare
  `&` in JSX text, `a ?.5 : 1`, `useState<import("m").T[]>([])`.
