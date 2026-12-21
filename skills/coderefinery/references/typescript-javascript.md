# TypeScript and JavaScript

Files: `.ts .tsx .mts .cts .js .jsx .mjs .cjs`. Skipped: `*.test.*`, `*.spec.*`,
`__tests__/`, `node_modules/`, `dist/`, `build/`, `coverage/` and the other test
directories. Namespace: the dotted module path; methods are `module.Class`.
assay's `Duplicates` compares TypeScript and TSX only; plain JavaScript
(`.js .mjs .cjs .jsx`) is never compared, except JSX subtrees in
`Duplicate JSX` (`.tsx .jsx .js`; see `react.md`). React components and hooks
are split into their hook callbacks and handlers in the CRAP table (see
`react.md`).

## Picking the calls

- Projects: the workspace members (`package.json` `workspaces`,
  `pnpm-workspace.yaml`). A member with its own test config is a project
  (`--project packages/core`); a root config that runs every member
  (Vitest `test.projects: ["packages/*"]`, Jest `projects`) runs from the
  root (`--project .`, the default).
- Suites: read `package.json` scripts (`test`, `test:unit`, `test:e2e`, ...)
  for the runner and its arguments, and pass the runner itself with them:
  script `vitest run --config vitest.unit.config.ts` becomes
  `-- npx vitest run --config vitest.unit.config.ts`. `npm test` and
  `npm run <script>` are not recognised: they run as opaque commands (no
  reporter added, no footprints).
- Vitest `test.projects` (or a `vitest.workspace` file): one call per project,
  `npx vitest run --project dom`. A file two projects include gets one test id
  per suite (`@unit`, `@dom`).
- Jest `projects`: one call per project, `npx jest --selectProjects unit`.
  Jest instruments only files under the dir it runs from, so a Jest suite
  whose tests run other packages' code runs from the workspace root:
  `measure --suite web-unit -- npx jest --selectProjects web`. A call from a
  package dir prints `jest covers only files under <dir>: run it from the
  workspace root with --selectProjects to cover other projects`.
- Playwright and Cypress suites are e2e: `--kind e2e` with a command that
  writes JUnit to `$CODEREFINERY_RESULTS` (Playwright `--reporter=junit` with
  `PLAYWRIGHT_JUNIT_OUTPUT_NAME`, Cypress `mocha-junit-reporter`), through
  `sh -c '...'`. Their coverage, if the command writes any to
  `$CODEREFINERY_COVERAGE_DIR` (as `lcov.info`), is shown apart.

## The command you pass and what measure adds

Your arguments stay; measure appends its own after them, or wraps your config
in a generated one.

- Vitest (`vitest`, `vitest run`, behind `npx`, `pnpm exec`, `yarn`, `bunx`):
  `--reporter=default --reporter=junit --outputFile.junit=<results>`,
  `--exclude=.coderefinery/**` and, with coverage, `--coverage
  --coverage.reporter=json --coverage.reporter=lcov
  --coverage.allowExternal=true`, an include of every JS/TS source of the
  repository and an explicit exclude (tests, `node_modules`, dot dirs, runner
  configs), plus `--coverage.experimentalAstAwareRemapping=true` on Vitest
  3.2+. Env `CI=true`. Needs `@vitest/coverage-v8` or `-istanbul`:
  `install the Vitest coverage provider: npm i -D @vitest/coverage-v8@<vitest version>`.
- Jest: jest-junit through a generated reporter (`install jest-junit: npm i -D jest-junit`),
  `--ci`, `--coverage --coverageReporters=json --coverageReporters=lcov` and
  `--config <generated>`, a config that imports yours (a `--config` you pass
  is replaced by it) and adds repo-wide `collectCoverageFrom` and the
  `.coderefinery/` ignore. Env `CI=true`.
- Mocha: mocha-junit-reporter (`install mocha-junit-reporter: npm i -D mocha-junit-reporter`)
  under c8 (`install c8: npm i -D c8`) with repo-wide coverage.
- node --test: its junit and lcov reporters; V8 line coverage with branch
  counts per line, no named arms. Node's options go right after `node`.
- coderefinery never installs these; the line says what to install (exit 2).
- `--plan` prints the full command. Generated files and raw reports live
  under `.coderefinery/work/raw/typescript/<project>/<suite>/`; your config is
  not edited.
- Coverage is the runner's Istanbul report (`coverage-final.json`), so CRAP for
  JS/TS can differ from crapper's own coverage run by design. Per function: the
  branch percent where the function has arms, else the line percent. A source
  file the runner never loaded counts at 0%, with executable lines from
  coderefinery's parser. Runner configs (`vitest.config.*`, `jest.config.*`,
  `playwright.config.*`, `vite.config.*`, ...) are not source: never scored,
  filled or mutated.
- Status: Vitest and Jest live-tested; Mocha parser-only.

## measure --per-test

- Jest: a generated `setupFilesAfterEnv` hook (after yours, read from
  `jest --showConfig`) diffs the Istanbul counters per test; the run uses
  `--coverageProvider=babel`.
- Vitest with `@vitest/coverage-istanbul`: one run on a generated config that
  extends yours, the hook first in `setupFiles`.
- Vitest with only `@vitest/coverage-v8` (Vitest >= 3.2): the normal run, then
  a second run taking V8 coverage per test, converted by the
  `ast-v8-to-istanbul` your coverage-v8 ships. Older Vitest keeps level 0
  data (exit 0) with
  `cannot set up per-test footprints: Vitest <v> has no ast-v8-to-istanbul: npm i -D @vitest/coverage-istanbul@<v> (level 0 data only)`.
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
- A child process a test spawns (`node child.js`, a CLI) is not measured,
  at level 0 either: its code is uncovered and its mutants are not run.
  Test the module the CLI calls in-process to cover it.
- Code at module top level belongs to no test. Generated files live under
  `.coderefinery/work/raw/typescript/`; your config is not edited.

## measure --mutants

- Each mutant runs the call's own command (Vitest and Jest narrowed to the
  test files of the tests that execute the mutated line, when the suite has
  footprints) in a worker copy of the repository: source and test files are
  real copies (Vite's file checks under jsdom and Jest's crawler, which skips
  symlinks, both see them), `node_modules` is linked, and workspace links
  (`node_modules/@m/core`) point at the copy, so a dependent's tests run the
  mutated package. A survivor is re-run with the whole suite. Mocha and
  node:test always run the whole suite. JS selection is by whole files, never
  by test name.
- Files that import `react` also get the React operators (see `react.md`).

## Untested arms

- Granularity `branch`, from Istanbul: arm-precise for `if`, `?:`,
  `&&`/`||`/`??` operands, `switch` cases and default arguments
  (`if (total > 0) · false arm never taken`,
  `subtitle && <p>{subtitle}</p> · operand 2 never evaluated`).
- node:test (V8) and an `lcov.info` from an unrecognised command give lines
  and branch counts only.

## Approximate or different

- Express-style route callbacks are their own entries (`GET /users#2`). The
  detection has no receiver check, so `cache.get("k", cb)` becomes `GET k`.
- Class-field arrows and `var`/`module.exports` functions are not entries, and
  their branch points are counted nowhere.
- Object or class-expression methods inside a named class's method are counted
  twice and namespaced to the outer class.
- Files the parser rejects contribute nothing: `export type * from "m"`, a bare
  `&` in JSX text, `a ?.5 : 1`, `useState<import("m").T[]>([])`.
