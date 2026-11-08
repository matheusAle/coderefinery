# design-react: React metrics for function components and hooks

Status: built (`internal/react`). An **addition**: crapper, dryer and mutator have no React mode.
Where it shows: `coderefinery assay --only crap` splits components and hooks into their CRAP entries
(§3), `assay --only react` judges the unit metrics (§4–§6) and the runtime renders `measure --renders`
stored (§11), `assay --only jsx` pairs duplicate JSX (§12), and `measure --mutants` adds the React
mutation operators (§13). The analysis reads the same tree the crap TypeScript reader reads
(`internal/lang/typescript`, tree-sitter-shaped TSX/JSX). Every unit metric is **static**; only CRAP's
coverage (the store's coverage layer) and the render profile need a test run, and both are measure's.
Sections 1, 5, 10, 12 and 13 quote calibration runs made with the commands of the time (`crap`,
`react`, `dry --jsx`, `mutate --react`), removed in the Phase 2 cut; their numbers are kept as recorded.

## 1. Why: what crap sees without the split (calibration, excalidraw `dd2f8fc`)

`crap --no-coverage packages/excalidraw/components` scores a component as one function: every hook
callback, handler and nested render helper is charged to it. `LayerUI` is one row at CC 95;
`mutate --scan LayerUI.tsx` tags all 127 sites `[defn/LayerUI]`. Only Express route callbacks
(`GET /users#2`) were split out then (`internal/crap/lang_typescript.go`). `dry` worked on TSX as on
any TS, with no notion of JSX. A CC-95 component says "big" without saying whether the render tree,
an effect or a handler is the problem.

## 2. Units: what counts as a component or a hook

Searched at module level (not inside a function or class):

| unit | rule |
|---|---|
| component | `function Name()` or `const Name = <arrow \| function expression>` whose name is PascalCase, or a `memo(...)` / `forwardRef(...)` / `React.memo` / `React.forwardRef` wrapper (any nesting), **and** the function returns JSX: its expression body, or one of its own `return` statements (not a nested function's), holds a JSX element |
| custom hook | the same declaration forms named `use[A-Z0-9]...`, any body |
| nested component | a component definition inside a unit: its own unit, named `Outer.Inner`, and counted in the outer unit's `nested` |

Not units: class components (out of scope by decision; crap already scores their methods), `export default function () {}`
(no name), components built by factories, object-literal members, `memo(Foo)` of an existing `Foo`
(`Foo` is the unit).

## 3. Entries: the CRAP rows

Each unit is split the way crap splits Express routes: the extracted function's decisions are **not**
also charged to the unit.

| entry | kind | name | span |
|---|---|---|---|
| unit body | `component` / `hook` | `Cart` | the declaration (declarator for `const`) |
| hook callback: an arrow/function argument of any `use*` call (`useEffect`, `useMemo`, `useCallback`, `useLayoutEffect`, `useState(() => init)`, custom hooks) | `callback` | `Cart#useEffect#1`, numbered per hook name in source order | the function |
| local handler: `const f = () => {}`, `function f() {}` directly in the unit body | `handler` | `Cart.onSubmit` | the declarator / declaration |
| inline JSX handler: an attribute whose value is a function literal, anywhere in the unit's JSX | `handler` | `Cart.onClick`; repeats `Cart.onClick#2` | the function |

A name already taken in the unit gets `#2`, `#3`... (crap's `_claim`). Other nested functions
(`.map`, `.filter`, `setTimeout` callbacks) stay charged to their enclosing entry, as in crap.

**Complexity** is crap's TypeScript decision set (`crap.TypeScriptBranchPoint`: if, loops, catch, case,
ternary, `&&`, `||`, `??`, `?.`) counted over the entry, so a split row and a crap row agree on
whatever they both contain. **CRAP** = CC² × (1 − cov)³ + CC (`crap.Score`, rounded like crap), with
coverage from `coverage.Bundle.PercentFor` over the entry's line span, the bundle built from the
store's coverage layer (`internal/assay/coverage.go`; branch percent when the range has branch counts,
else lines). A unit body's span includes its extracted entries' lines (v1).

The split is on by default (`react.split`, true). `--set react.split=false` gives one crapper row per
function (`Cart` whole at CC 14 on the fixture); the oracle runs that way (design-cli §7).

### Render vs logic split (units)

- **Render** = 1 + decisions inside what the component renders: the expression of its own `return`
  statements and of an expression body, any JSX subtree, the condition of an early return
  (`if (...) return ...` whose consequence is or holds a `return`), plus one per `.map(...)` call
  inside rendered JSX (a list render; not a crap decision, so not in CC).
- **Logic** = 1 + the unit's other decisions (body code that is neither rendered nor extracted).
- CC of the unit entry = 1 + render decisions without `.map` + logic decisions.

For hooks the `return` rule does not apply: Render counts JSX only (usually 1).

## 4. Unit metrics

| group | metric | definition |
|---|---|---|
| props | count | first parameter: destructured names (`{a, b = 1, c: d, "e": f}`), plus the members of the props type: a type annotation on the parameter, `React.FC<P>` / `FC<P>` on the declarator, or the last type argument of `memo<P>` / `forwardRef<R, P>`; `P` is resolved across modules and type operators (§10); an unresolvable part makes the props **open** (counts are lower bounds, `9+`, `:open true`). A plain `props` parameter adds `props.x` reads and `const {x} = props` |
| | boolean (`bool-props`) | type `boolean` / `true \| false` (optionally `\| undefined \| null`), or a `true`/`false` default |
| | optional | `?:` in the type, or a default value |
| | callback (`On`) | name `on[A-Z]...`, a function type, or a method signature |
| | rest | `...rest` in the pattern, or `{...props}` spread of a plain `props` parameter |
| | pass-through | props whose every read is the whole value of an attribute of a child **component** (`<Child x={x} />`, `<Child x={props.x} />`; PascalCase or dotted element). A read anywhere else (logic, hooks, a DOM element, shorthand `{x}`) is a use. Shadowing is not tracked. The prop-drilling signal |
| hooks | state | `useState` / `React.useState` calls |
| | effects | `useEffect`, `useLayoutEffect`, `useInsertionEffect` calls |
| | deps | the largest dependency-array literal among `useEffect`-family, `useMemo`, `useCallback`, `useImperativeHandle` |
| | setter-effects | effects whose callback only calls this unit's `useState` setters: an expression body that is a setter call, or a block whose statements are all setter calls or `if`/`else` of those (no cleanup, no other statement). The derived-state smell ("you might not need an effect") |
| render cost | jsx-depth | deepest JSX element nesting in the unit (fragments do not count; JSX inside `.map` counts) |
| | elements | JSX elements (fragments excluded) |
| | inline-functions | JSX attributes whose value is a function literal (each is also a handler entry) |
| | inline-objects | JSX attributes whose value is an object or array literal (`style={{...}}`) |
| | nested | component definitions inside the unit (re-created, so remounted, on every render) |

## 5. Thresholds

An entry offends at **CRAP ≥ 10** (`thresholds.crap`, the skill's "CRAP < 10"), in `assay --only crap`.
Without coverage CRAP is N/A and the entry offends at **CC ≥ 10**: CC is CRAP's floor (100% coverage),
so CC ≥ 10 can never pass the CRAP gate. A unit offends when a metric is **above** its limit, config
`react.<key>` (a number, or `null` for off; `--set react.props=9`):

| key (= finding metric) | default | key (= finding metric) | default |
|---|---|---|---|
| `react.props` (`props`) | 7 | `react.deps` (`deps`) | 6 |
| `react.bool-props` (`bool-props`) | 2 | `react.setter-effects` (`setter-effects`) | 0 |
| `react.pass-through` (`pass-through`) | 3 | `react.jsx-depth` (`jsx-depth`) | 6 |
| `react.state` (`state`) | 5 | `react.nested` (`nested`) | 0 |
| `react.effects` (`effects`) | 3 | `react.elements`, `react.inline-functions`, `react.inline-objects` | null (off) |

Calibration on excalidraw (whole repo, the old `react --no-coverage`): 360 units (314 components, 46 hooks), 977
entries, 145 violations: complexity 62, props 35, pass-through 16, boolean-props 13, setter-effects 6,
deps 5, effects 4, state 2, jsx-depth 1, nested-components 1. Changes made after that run:
pass-through went from > 2 to > 3 (26 → 16 violations; the dropped ones forward exactly 3 props,
e.g. the `Stats/*` editors passing `appState`, `scene`, `property` down); element count and inline function/object props stay reported but off by
default: inline handlers are idiomatic React and only matter for memoised children, which a static
pass cannot see. Every setter-effects and nested-components hit was a true positive on inspection
(`ColorInput` copies a prop into state in an effect; `FontPickerList` defines `FontPickerListItem`
in its body).

## 6. assay: sections, output, exit codes

```
coderefinery assay [--only crap,dry,jsx,react] [--changed | --base REF] [--top N] [--report-only] [path|filter ...]
```

Files: the TypeScript-family files (`.ts .tsx .mts .cts .js .jsx .mjs .cjs`) of assay's selection
(paths, filters, `paths.include`/`paths.exclude`, crapper's skipped directories, test files excluded);
a file the parser rejects contributes nothing (DEVIATIONS A2). `--changed`/`--base` list only
findings in changed files; the analysis still covers the whole tree. assay never runs tests.

Stdout (text), one section per `--only` name:

```
CRAP: 1 of 30 functions at CC (no coverage) ≥ 10.0
  not judged: missing results+coverage: run coderefinery measure
ID        CRAP  CC  Cov%  Function                     Location
bd19b6be   N/A  10   N/A  Cart#useEffect#1 (callback)  src/Cart.tsx:22

React: 7 over a limit in 14 components and 1 hooks
ID        Metric          Value  Limit  Unit           Location
f5f846f3  props               9      7  SettingsPanel  src/SettingsPanel.tsx:13
f981058b  props               8      7  Toolbar        src/Toolbar.tsx:12
75958a92  pass-through        5      3  Dashboard      src/Dashboard.tsx:14
4b43eef0  bool-props          5      2  SettingsPanel  src/SettingsPanel.tsx:13
83041eaa  pass-through        4      3  Layout         src/Dashboard.tsx:20
de4e1ded  setter-effects      1      0  Cart           src/Cart.tsx:16
44d82f0a  nested              1      0  TodoList       src/TodoList.tsx:9
```

(`fixtures/react` with no store.) Split CRAP entries carry their kind (`callback`, `handler`;
`component`/`hook` for unit bodies). A props count of a unit whose props are open (§10) prints as a
lower bound (`9+`), and a line under the React table names every open unit (`+ open props (counts
are lower bounds) in 1 unit: ToolbarGroup (src/Toolbar.tsx:25)`). When measure stored a render
profile, a `Runtime renders` table follows the React table (§11), then `Not rendered by the tests
(3): IconButton, Toolbar, ToolbarGroup` (before, both were in `--json` only).

Findings (`internal/findings`, all gate): `crap:<file>#<ns>/<entry>` (entries as named in §3:
`crap:src/Cart.tsx#Cart/Cart#useEffect#1`) and `react:<file>#<unit>#<metric>`
(`react:src/SettingsPanel.tsx#SettingsPanel#props`), with value, limit and detail (`unit`, `ns`,
`metric`, `value`, `limit`, `start_line`). `--json` adds `sections.react`: `units` (every component
and hook with its metrics: `render`, `logic`, `props`, `bool-props`, `optional-props`, `callback-props`,
`pass-through`, `state`, `effects`, `deps`, `setter-effects`, `jsx-depth`, `elements`,
`inline-functions`, `inline-objects`, `nested`; `open_props` when the props type is open, §10),
`violations`, `profiled`, and with a profile `renders` and `not_rendered`.

| exit | meaning |
|---|---|
| 0 | no unaccepted finding at or over a limit (also: no files, no units); or `--report-only` |
| 1 | usage, config, git or internal error (one line `coderefinery: <msg>`) |
| 3 | at least one unaccepted finding |
| 4 | no gate finding, but a section named in `--only` or a layer in `gate.require` could not be judged (e.g. `crap` without coverage; `renders` in `gate.require` and not measured). A gate finding wins: exit 3 |

## 7. Shared code

- `internal/crap/lang_typescript.go`: `TypeScriptBranchPoint`, an exported alias of the reader's
  predicate (no logic change).
- Reused as is: `crap.FunctionsInFile`, `crap.TypeScriptModuleNamespace`, `crap.Complexity`,
  `crap.Score`, `crap.RoundMetric`, `coverage.Bundle` (built from the stored coverage layer),
  `lang.ParseText`.
- `internal/assay` (`crap.go`, `react.go`) turns entries and violations into findings and tables.

## 8. Fixture and tests

`fixtures/react` (React 19, Vitest 3.2.7 + v8 coverage, jsdom, @testing-library/react; installed by
`fixtures/setup-tests.sh`): a clean `Badge`; `SettingsPanel` (9 props, 5 boolean); `Cart` (a CC-10
effect, a setter-only effect, handlers, an early return); `Dashboard` → `Layout` → `Sidebar` (prop
drilling, `props.x` reads); `TodoList` (inline handlers and objects, a nested `TodoRow`); `IconButton`
(`memo(forwardRef<R, P>)`, untested); `useCounter` (a custom hook); `Toolbar` (props
`Omit<ButtonBase, "variant"> & {...}` with `ButtonBase` from `src/types/` through an index re-export: 8
props) and `ToolbarGroup` (`& HTMLAttributes<HTMLDivElement>`: open, `2+`).
`cmd/coderefinery/assay_e2e_test.go` `TestAssayReactSplitsComponentsAndJudgesUnitMetrics` checks the
split CRAP key and detail (`Cart#useEffect#1`, callback, CC 10), the 7 react findings with their
values, the 15 units, exit 3, `react.split=false` (one `Cart` row at CC 14) and `null` limits.
`internal/react/react_test.go` covers each metric with exact values.

Mutation workers (`.coderefinery/work/workers/`, design-cli §3.7) hold real copies of the project's
source and test files and link only dependency dirs, so Vitest under `environment: "jsdom"` and Jest's
crawler see every file inside the worker: no `server.fs` setting is needed.

## 9. Follow-ups (v2, out of scope here)

The first three are built since: operators §13, JSX duplicates §12, runtime renders §11 (through the
DevTools hook, not `<Profiler>`).

- **React mutation operators**: remove a
  conditional render (`cond && <X/>` → `false`), swap ternary branches in JSX, drop a prop from a
  child element, turn a handler into a no-op, remove one dependency from a dependency array.
- **dry over JSX subtrees**: duplicate element trees modulo literals and attribute values.
- **Runtime render cost** via `<Profiler>` (render counts and durations per component during the
  test run) to confirm what inline-functions / inline-objects only suggest statically.
- A unit body's coverage without its extracted entries' lines, shadowing in pass-through.
  (Props from imported types and `Omit`/`Pick`: done, §10.)

## 10. Props type resolution (v2)

`internal/react/types_modules.go` (modules) and `types.go` (type evaluation). Stdlib only, no
TypeScript checker: a syntactic evaluator that knows what it does not know.

**Modules.** Each module is indexed once per run (one `resolver` per analysis caches every parsed
file, the analysed files included): top-level `interface` / `type` declarations (merged interfaces
kept together), imports (`import type { A as B }`, `{ type A }`, default, `* as NS`), exports
(`export interface`, `export default interface X` / `export default X`, `export { X as Y }`,
`export { X as Y } from`, `export { default as Y } from`, `export *`, `export * as NS`).
Specifiers resolve inside the project root only (never `node_modules`, never a package): relative
paths with TypeScript's order (`.tsx .ts .d.ts .jsx .js .mts .cts`, then `<dir>/index.*`; an ESM
`./x.js` also tries `./x.ts`), then the nearest `tsconfig.json` / `jsconfig.json` between the file
and the root: `compilerOptions.paths` (exact keys first, then the longest wildcard prefix; targets
relative to `baseUrl` when set, else to the file declaring `paths`) and `baseUrl`, following a
relative `extends` chain (a package `extends` is not followed). tsconfig is read as JSON with
comments and trailing commas.

**Types.** Evaluated to a member list (name, optional, boolean, callback, rules of §4):

| form | members |
|---|---|
| interface (with `extends A, B<T>`, merged declarations), type alias, object type | its signatures plus the bases' |
| `A & B` | both; a prop is optional only when optional on both sides |
| `A \| B` | every branch's members; a member missing from a branch is optional; `undefined` / `null` branches skipped |
| `Omit<T, K>` / `Pick<T, K>` | `K` is a string literal, a union of them, `keyof X` of a closed `X`, or an alias of those; a picked key the (open) base does not list still counts, type unknown |
| `Partial` / `Required` / `Readonly` | all optional / none optional / unchanged (also `React.`-qualified) |
| `PropsWithChildren<P>` | `P` plus `children?` (React's definition) |
| `Box<X>` / `Box` of `type Box<T = D> = ...` | type parameters bound to the arguments, else to their defaults; an unbound parameter is open |
| `NS.T` with `import * as NS from "./x"` | `T` exported by `./x` |

**Open.** Anything else marks the props open and contributes only what is known: names imported from
a package (`react`, `ComponentProps<'button'>`, `HTMLAttributes<...>`, `React.*`), a module that is
missing or does not parse, `any` / `unknown` / `object`, an index signature or mapped type,
conditional types, `typeof`, indexed access, function types, a cycle (an alias or interface reached
again while being expanded) and depth > 32 or > 16 import hops. Destructured names still count. An
untyped parameter (JavaScript) is not open: there is no type to resolve; `...rest` stays the
separate rest flag (§4). `--json`: `open_props: true` on the unit; text: `9+` and the open-props line (§6).

**Violations with open props.** Open never suppresses or invents a violation: the known counts are
lower bounds (more members can only add props, booleans, optionals, callbacks), so a known count
above a limit is a real violation, and an open unit under the limit is reported as is (`2+`) without
offending. Thresholds are unchanged.

**Side fix.** Quoted member names (`"data-testid": string`) are now unquoted like destructured keys,
so a quoted prop that is both typed and destructured is counted once (it was counted twice).

### Calibration (excalidraw `dd2f8fc`, whole repo, the old `react --no-coverage`)

314 components. Before: 25 had a props type the in-file resolver could not fully read (imports,
`Omit`/`Pick`, library types), silently. After: 4 of them resolve completely (e.g. `ExcalidrawBase`,
whose `ExcalidrawProps` is imported: 52 → 53 props, optional 6 → 53, booleans 4 → 11), 21 stay open,
all on React's attribute types, directly or through an imported props type
(`& React.HTMLAttributes<HTMLDivElement>`, `Omit<React.ButtonHTMLAttributes<...>, ...>`,
`React.RefAttributes`, `DetailedHTMLProps`); none newly open. 15 units' props changed.
Violations 145 → 147: new `props` on `ConfirmDialog` (10, `extends Omit<DialogProps, ...>` from
`./Dialog`), `DropdownMenuItemCheckbox` (8+), `IconButton` (21, a three-branch union over a shared
base) and `IconButton` boolean-props (6); gone `props` on `Island` and `ToolPopover` (8 → 6 and 8 → 7:
the quoted-name double count). Runtime unchanged within noise (~0.5 s user before and after; every
imported module is parsed once).

## 11. Runtime renders (`measure --renders`, v2 item 3)

Status: built (`internal/react/profile*.go`, `internal/measure/renders.go`). Opt-in because it runs
the test suite once more and its durations change from run to run. `coderefinery measure --renders`
profiles each measured JS/TS module whose `package.json` depends on `react` (dependencies, dev or
peer): one extra Vitest or Jest run **without coverage** (so instrumentation does not inflate the
timings), after the module's own run. The counts are stored as the `renders` layer (producer 1,
table `render`: path, component, renders, mounts, updates, total and max ms); a module whose input
hash is unchanged reuses its stored renders run. `assay --only react` joins them to the units (below).

### Mechanism: the React DevTools global hook

`profile_hook.js` (embedded in the binary as text) defines `globalThis.__REACT_DEVTOOLS_GLOBAL_HOOK__`
before react-dom loads. react-dom (16.5+ dev or profiling build) calls `hook.inject(renderer)` once and
`hook.onCommitFiberRoot(id, root)` after every commit. The hook walks the committed tree the way the
React DevTools Profiler does:

- a root whose previous `current` had no element is a mount: every fiber below is new;
- otherwise from the root down: a fiber whose child list is the previous one (`next.child ===
  prev.child`) did not re-render anything below it and is skipped; a child with an `alternate` is an
  update, one without is a mount;
- a fiber **rendered** in the commit when it is a function, class, `forwardRef` or simple-`memo`
  fiber (tags 0, 1, 11, 15; a `memo` wrapper fiber, 14, is skipped: its inner fiber is counted) and
  carries `PerformedWork` (`flags & 1`; `effectTag` before React 17);
- per component name (`displayName`, else the function name; `forwardRef`'s render function) it
  counts renders and mounts and sums React's `actualDuration` (time spent rendering the fiber and the
  descendants that rendered with it in that commit), keeping the max.

**Why not `<Profiler>`.** It is the public API, but it measures a subtree, not a component: one
number per component needs a `<Profiler>` around every element (rewriting the JSX runtime via module
aliases, which changes element types that user code and tests compare), and its `onRender` also fires
for every ancestor of a component that re-rendered by itself, so a parent would be charged renders
it never did (exactly the case `Toggle` in the fixture checks). The hook relies on fiber fields that
are not a public API (`tag`, `flags`, `alternate`, `child`, `actualDuration`), but they are the ones
React DevTools, react-scan and similar tools read, unchanged since React 17; it changes nothing in
the rendered tree and works with any JSX transform, class components and both runners. React 19's
Performance Tracks (`console.timeStamp`) were rejected too: 19.2+ only, and a logging format, not an
API.

### Running the tests without editing the project

The runner is the module's (measure's plan: `npm test`'s first token). Generated files and the
profiles go to `.coderefinery/work/raw/<lang>[/<slug>]/renders/` (`typescript/renders/` at the root),
kept with `--keep-raw` and cleared otherwise; the project is never edited:

| runner | generated | command |
|---|---|---|
| Vitest | `setup.vitest.mjs` (hook; `afterAll` flush), `vitest.config.mjs`: imports the user's config (`--config` in the test script, else `vitest.config.*`, else `vite.config.*`; object, promise or function) and returns it with the setup file **first** in `test.setupFiles`, so the hook exists before a user setup file imports react-dom | `vitest run --config <generated> --root <pkg> --coverage.enabled=false --exclude=.coderefinery/**` |
| Jest | `setup.jest.cjs` (hook), `setup-after-env.jest.cjs` (`afterAll` flush). Jest CLI lists replace the config's, so `jest --showConfig` supplies the user's resolved `setupFiles` / `setupFilesAfterEnv`, passed back with ours first / last | `jest --ci --coverage=false --setupFiles <ours> <theirs>... --setupFilesAfterEnv <theirs>... <ours>`, plus the project's `testPathIgnorePatterns` and `.coderefinery` |

Each test file's flush writes `profile-<pid>-<time>-<random>.json` (old ones are deleted first); Go
merges them (sums, max of maxima). The test output goes to stderr.

Failures are stored on the renders run with a one-line note and make measure exit 2 (other modules
and layers are still stored): a module on another runner (`renders need Vitest or Jest (the module
runs mocha)`); a failing test (`the profiled test run failed (exit N)`, status failed); Jest with
several projects (`Jest projects (<n> configs) are not supported`); React never connected to the hook
(`React never connected to the render profiler hook (the tests render no React tree, or react-dom was
loaded before the setup file)`); a production build (`the tests ran a production React build (no
render timings); run them with NODE_ENV=test`); the hook threw (`the render profiler hook failed:
…`). Not supported: Vitest `test.projects` / workspaces (root `setupFiles` do not reach projects),
mocha, node:test, Jest projects.

### Join, flag, output

React reports names, not files: a runtime name joins the component unit whose last name segment
matches (`TodoList.TodoRow` renders as `TodoRow`). A name no unit has falls back to the name without
trailing digits, because esbuild renames `const Label = memo(function Label() {})`'s inner function
to `Label2`. A name shared by several units gets one unjoined row (`(N components)`); names of no
unit (library components, Testing Library's `TestComponent`) are dropped; anonymous components
(`memo(() => ...)`, `forwardRef((p, r) => ...)` without `displayName`) cannot be joined. Hooks have
no runtime rows.

A row is **flagged** (`re-renders with inline props`) when updates >= 3 x mounts (updates when
nothing mounted) and the unit passes inline function or object/array props (`InFn + InObj > 0`).
Updates per mount, not raw updates, so a component mounted in many tests or list rows is not called
hot for being rendered often. Flags are not findings: exit codes stay those of the static checks.

Report: a `Runtime renders: <n> components rendered by the tests` table after the React table:
Component, Renders, Mounts, Updates, Upd/Mount, TotalMs, MaxMs, Flag, sorted by updates, renders,
name (`--top` caps it). assay reads the working tree's snapshot's renders runs, else the newest
complete snapshot's. `--json`: `sections.react.renders` (`Name`, `Namespace`, `Path`, `Renders`,
`Mounts`, `Updates`, `updates_per_mount`, `total_ms`, `max_ms`, `inline_props`, `ambiguous`, `flagged`;
namespace and path empty when ambiguous) and `not_rendered` (component units with no runtime row).
Without a renders layer the table is absent; `gate.require: ["renders"]` makes that "not judged".

### What the numbers mean

They count what the **tests** made React do in a **development** build: each `render()` mounts, each
event or state change the test fires commits. More tests mean more renders, so compare updates per
mount and the flags, not raw counts across projects. Counts are exact and repeatable (React's commit
behaviour is deterministic; `StrictMode` double rendering is one commit, counted once). Durations are
wall-clock: the first mount in a test file includes module and JIT warm-up, a loaded machine stretches
everything, dev builds are several times slower than production, and `actualDuration` includes the
descendants that rendered with the component (a parent's total covers its children's). Use them to
rank within one run, never as production timings.

### Fixture and tests

`fixtures/react` has `Clicker` (state; an inline handler and an inline style object passed to memo
`Label`) and memo `Toggle` (own state, no props), tested by clicking add three times and the toggle
once: Clicker 4 renders / 1 mount / 3 updates (flagged), Label 4/1/3 (memo defeated by the inline
props, not flagged: none of its own), Toggle 2/1/1 (Clicker's renders are not charged to it).
`cmd/coderefinery/renders_e2e_test.go` `TestMeasureRendersProfilesTheReactFixture` runs `measure
--no-coverage --renders --keep-raw` on a copy: the layer's note (`12 components rendered`), the
generated config under `.coderefinery/work/raw/typescript/renders/`, every joined row's counts
exactly (durations only as positive numbers), `not_rendered`, the text table and its flag, the reuse
of the stored run on unchanged inputs, and exit 2 with status failed on a failing test.
`internal/react/profile_test.go` covers merging, joining, the flag threshold, the generated files and
the Jest arguments. The Jest path was checked by hand on a scratch Jest 30 + jsdom project with the
same components (same counts).

## 12. Duplicate JSX (`assay --only jsx`)

Status: built (`internal/dry/jsx.go`, React v2 item 2). dryer pairs whole functions, so two
components that repeat a card, a form row or a list item inside different bodies go unseen. A
repeated element tree is the "extract a component" signal.

### Surface: an assay section beside `dry`, not part of `react`

- Duplication, the threshold and the Jaccard score are dry's concepts. The engine (`Fingerprinter`,
  `groupHits`: interned ids, size pruning, parallel rows) is package-internal to `internal/dry`, and
  `dry.JSXInFiles` reuses it as is. A `react` metric would have to export or fork it.
- `assay --only jsx` (in the default set) runs on every selected `.tsx`/`.jsx`/`.js` file; it needs no
  store. Config: `thresholds.jsx` (0.8, a pair offends at ≥), `jsx.min-elements` (4), `jsx.min-nodes`
  (40). `dry`'s keys (`thresholds.dry`, `dry.min-lines`, `dry.min-nodes`) apply to functions only.
  Paths, filters and `--changed`/`--base` work as for every assay section. A pair whose sides are both
  test files is left out.

### Files and candidates

The section widens dry's selection walk to `.jsx` and `.js` (dry has no JavaScript), with crap's
test-file rule (`dry.SelectFiles` with JSX options). Every `jsx_element` / `jsx_self_closing_element` in a `.tsx`/`.jsx`/`.js` file is a
candidate, fragments included. That covers elements nested in other elements, in `{...}` children
(`.map`, `&&`, ternaries) and in attribute values. A file the parser rejects contributes nothing (A2).
All files form one pool, so a `.jsx` copy pairs with its `.tsx` original. The javascript grammar has
no `required_parameter`, so an arrow inside JSX normalizes one node differently in `.jsx` and `.tsx`.

### Normalization

dryer's normalizer (§4 of spec-dryer) with one hook: the JSX state takes over element nodes at any
depth, and the rest of the expression follows dryer's rules.

| construct | normalized |
|---|---|
| element `<Tag ...>children</Tag>`, `<Tag ... />` | `[:element [:tag "Tag"] attr... child...]`. Self-closing and empty paired tags are equal. Member/namespace tags keep their text (`Sidebar.Tab`, `svg:rect`) |
| fragment `<>...</>` | `[:fragment child...]` (not counted as an element) |
| attribute | `[:attr "name"]`. The value is dropped (string, `className`, `{expression}`): values become props when the markup is extracted. Exception: a value holding JSX (`icon={<Icon/>}`, render props) is normalized like a child |
| `key` | dropped: reconciliation, not markup. A list item inside `.map` has it, the same markup outside does not |
| `{...props}` | dryer's form of the expression (`[:jsx_expression [:spread_element :symbol]]`) |
| child `{expression}` | dryer's form: locals become `:symbol`, literals `:literal`, callees keep their names (`map`), JSX inside is normalized as above. A `{}` holding only comments is dropped |
| text, `&amp;` | dropped |

Size: **elements** counts the subtree's elements, itself included. **Nodes** is dryer's
`node_count` of the normalized tree. A candidate needs elements >= `jsx.min-elements`, nodes >=
`jsx.min-nodes`, and at least one element that is not an SVG drawing element (`svg g path circle
rect ... fe*`). An icon's content is its path data, an attribute value that is dropped, so any two
icons with as many paths look identical.

### Pairing and nested pairs

Fingerprints and scores are dryer's (the set of printed subtrees, Jaccard). One `Fingerprinter`
serves the pool, and `groupHits` scores the pairs. Then:

1. A pair where one side holds the other (same file, byte range inside) is dropped: an element and
   its own child are not duplicates.
2. A pair is dropped when another remaining pair dominates it. Each side of the other pair must be
   the same candidate as, an ancestor of, or a descendant of this pair's side, and either (a) it
   strictly encloses this pair on both sides (the largest enclosing duplicate wins whatever the
   scores), or (b) it has a higher score, or the same score and more nodes. Rule (b) covers a shared
   side, or one side larger and one smaller: `(li, li')` at 1.0 beats `(li, <aside>{x && li'}</aside>)`.
   Two sibling rows inside one parent pair with each other, not with the parent.

Order: score descending, then left file/line, right file/line, then document order. Left is the
earlier candidate (file order, then start offset).

Rule (a) holds at any threshold. At a low `thresholds.jsx`, a weak outer pair can hide a perfect
inner pair. Rows whose spans have the same file and lines on both sides are never paired:
`groupHits` skips equal spans, as dryer does. For JSX that means two equal elements on the same
line(s).

### Output

```
Duplicate JSX: 5 subtree pairs at score ≥ 0.80
ID        Score  A                                              B
45918aca   1.00  src/NavMenu.jsx:7-12 <li> 4 elements           src/NavMenu.jsx:23-28 <li> 4 elements
a4170c8e   1.00  src/ProfileCard.tsx:6-17 <section> 7 elements  src/TeamCard.tsx:5-16 <section> 7 elements
274af40f   1.00  src/Settings.tsx:9-13 <label> 4 elements       src/Settings.tsx:14-18 <label> 4 elements
4e0d47d6   0.84  src/ArticleCard.tsx:7-19 <section> 8 elements  src/ProfileCard.tsx:6-17 <section> 7 elements
7359b56b   0.84  src/ArticleCard.tsx:7-19 <section> 8 elements  src/TeamCard.tsx:5-16 <section> 7 elements
```

(`fixtures/react-jsx`.) A fragment's tag prints as `<>`. Each pair is a gate finding (exit 3):
`jsx:<a>|<b>`, each side `<file>#<unit>><tag path>`, sorted. The unit is the innermost component or
hook holding the element (`<top>` outside any); the tag path is the tags from the outermost JSX
element of its expression down to it (`nav>ul>li`; a fragment is `<>`), with `#n` for the n-th
element of the file with that path. No line numbers, so a key survives edits around it:
`jsx:src/ProfileCard.tsx#ProfileCard>section|src/TeamCard.tsx#TeamCard>section`. The detail keeps
each side's file, lines, tag, elements and nodes; `--json` adds `sections.jsx` (`pairs`, `threshold`,
`min_nodes`, `min_elements`).

### Calibration (excalidraw `dd2f8fc`, whole repo)

Run with the old `dry --jsx`, at its threshold of 0.82 (the default is 0.8 now).
259 JSX files hold 2,796 elements. 286 pass the defaults, 24 pairs are reported. The JSX pass
takes 1.1 s to parse and normalize and 7 ms to pair. The whole `dry --jsx` run took 2.8-6.5 s
against 1.1-3.4 s for plain `dry`, measured at load average ~120, so the absolute times are loose.
Changes made while calibrating:

- Attribute values were first kept as dryer expressions. The fixture's ProfileCard/TeamCard cards
  (same markup, different handler names) then scored 0.70: one differing callee changes every
  enclosing subtree's fingerprint. Dropping values (JSX-holding values excepted) gives 1.00.
- `key` kept a `.map` item and its copy outside a list under 0.82, so it is now dropped.
- SVG-only subtrees: 742 of 771 pairs were icons in `components/icons.tsx` (`<g>` / fragments of
  `<path>`s), so they are now excluded. 771 pairs became 24.
- Looser settings were tried and are not the default. Min elements 3 and min nodes 30 (now
  `jsx.min-elements`, `jsx.min-nodes`) gave 43 pairs (adds 3-element `StatsRow`s, `Trans` blocks,
  `PublishLibrary` fields: real but small). A threshold of 0.75 (now `thresholds.jsx`) gave 33 (adds `SearchMenu` result rows at 0.80 and the export `Card`s of
  `ExportToExcalidrawPlus` / `JSONExportDialog` at 0.76).

Top pairs at the defaults:

| score | left | right |
|---|---|---|
| 1.00 | `dev-docs/src/components/Homepage/index.js:39-47` `<div>` 6 | `dev-docs/src/components/Homepage/index.tsx:47-55` `<div>` 6 |
| 1.00 | `packages/excalidraw/actions/actionProperties.tsx:734-770` `<fieldset>` 4 | `…:791-824` `<fieldset>` 4 |
| 1.00 | `…actionProperties.tsx:734-770` | `…:883-904` |
| 1.00 | `…actionProperties.tsx:734-770` | `…:927-960` |
| 1.00 | `…actionProperties.tsx:734-770` | `…:1028-1097` |

The rest: the same 7 fieldsets (stroke width, sloppiness, ...: `fieldset > legend + div.buttonList >
RadioSelection`, 21 pairs in all), two `PublishLibrary` labels (1.00) and two `AppSidebar`
`Sidebar.Tab`s (0.93). Every reported pair was a real repeated block on inspection.

### Tests

`internal/dry/jsx_test.go` pins the normalized forms and counts, the exact reported pairs (nested,
sibling, lopsided and below-threshold cases), a hand-computed 7/9 score, SVG exclusion and file
selection. `cmd/coderefinery/assay_e2e_test.go` `TestAssayFindsDuplicateJSXByUnitAndTagPath` runs
`assay --only jsx` on `fixtures/react-jsx` (a small fixture with no dependencies): the five keys
above with their scores (1, 1, 1, 0.8409, 0.8409), exit 3 and the text table.

### Follow-ups

- Cluster the pairs: 7 copies are now 21 pairs. A "same markup at N sites" group would read better.
- A `Duplicate JSX` count per component in the react section (needs the engine exported).
- `.tsx` files are parsed twice (once for functions, once for JSX). Sharing the tree would save
  about the parse share of the 1.1 s above.

## 13. Mutation operators (`measure --mutants`)

Status: built (§9 item 1; `internal/mutate/react_sites.go`). An **addition**: upstream mutator has no
React operators. They are on by default under `measure --mutants`, for files that use React (below);
config `mutants.react: false` turns them off (it is part of the mutants run key, so switching it
re-runs the module's mutants instead of carrying them). They are more sites for the same pipeline (coverage
gate, carrying by function digest, footprint narrowing, attribution, refine), added next to the
upstream sites, never replacing them. The value oracle leaves them out when it compares mutant
outcomes with upstream mutator (design-cli §7).

### Operators

| operator | matches | replacement | label (`mutant.label`, refine's gaps) |
|---|---|---|---|
| drop render | `cond && <X/>` (the right operand, parentheses allowed, is a JSX element) | `false` | `drop render <X/>` |
| always render | the same expression | the right operand (`<X/>`) | `always render <X/>` |
| swap ternary | `c ? A : B` where `A` or `B` is a JSX element | `c ? B : A`; the replaced span runs from `A` to the end of `B`, so the condition is not part of the mutation id | `swap ternary <A/> : null` |
| drop prop | one `jsx_attribute` of any element (DOM or component), including a valueless `disabled` | the attribute deleted | `drop prop alt from <img/>` |
| noop handler | an attribute named `on[A-Z]...` whose value is `{expr}` | `expr` → `() => {}` | `noop onClick` |
| drop dep | one element of the last-argument array literal of `useEffect`, `useLayoutEffect`, `useInsertionEffect`, `useMemo`, `useCallback`, `useImperativeHandle` (also `React.useX`) | the element and one separating comma deleted (`[a, b, c]` → `[b, c]` / `[a, c]` / `[a, b]`, `[a]` → `[]`) | `drop dep count from useEffect` |

Element labels are `<Name/>` for a self-closing element, `<Name>` for one with children, `<>` for a
fragment. Branch and dependency texts are whitespace-collapsed and cut to 40 characters (`…`).

Left alone, by decision:
- `key` (reconciliation only), `className` and `style` (presentation): a behaviour test cannot see them,
  so their survivors would be noise (on excalidraw they would add over a thousand sites).
- handler attributes are never *dropped*: the noop operator covers them, and dropping a component's
  required callback mostly tests that the child crashes.
- spread props (`{...rest}`): dropping a spread removes an unknown set of props, so a survivor names
  no prop to test; they are pass-through plumbing the props metric (`Rest`) already reports.
- `cond || <X/>`, `cond ?? <X/>`: fallbacks, not conditional renders; the upstream `|| -> &&` /
  `?? -> ||` sites still apply.
- a handler that already is `() => {}`, a string handler value.

### Files

The TypeScript-family files measure mutates (`.ts .tsx .mts .cts .js .jsx .mjs .cjs`) that use React:
the file holds JSX, or imports or requires `react` (or a `react/...` entry). The JSX operators fire
where the grammar has JSX, `.tsx` and the JavaScript grammar (`.js .jsx .mjs .cjs`, JSX enabled as in upstream
mutator); the dep-array operator also fires in `.ts`, because custom hooks live in `useX.ts` files,
and only matches React's own hook names, so a non-React file has no such site. Other languages have
none.

### Form ids, mutation ids, store rows

- **Form id: crapper's.** A React site belongs to the tightest crapper function holding its first byte,
  exactly like an upstream site (spec-mutator §2.4); sites outside any crapper function are dropped.
  So a site in `Cart`'s JSX is `defn/Cart`, in `TodoList.TodoRow` it is `defn/TodoList` (crapper does
  not list nested components). React unit names (`Cart#useEffect#1`) are **not** used: a function's
  form id and digest stay the same as for the upstream sites, so carrying (design-cli §3.5) treats both
  alike.
- **Site id: the upstream shape** `[file, namespace, form, start, end, original, mutant]`, encoded with
  `encoding/json` (HTML characters and non-ASCII written as they are; mutants layer producer 2), with
  the replaced text as `original` (`"ok && <p>ok</p>"`) and the replacement as `mutant` (`"false"`).
  Two operators on the same span (drop/always render) differ by `mutant`.
- **Store**: a `mutant` row with `op` `react` and the operator's `label`; kills in `kill` as for any
  site. refine's gaps print a survivor by its label (`survived: drop prop alt from <img/>`), and its
  finding key is `survivor:<file>#<ns>/<form>#react:<original>→<replacement>#<n>`.
- **Carrying** works as for any site: an unchanged function carries its React kills; a changed one
  reruns them.

### Fixture result (`fixtures/react`)

`cmd/coderefinery/measure_mutants_e2e_test.go` `TestMeasureMutantsRunReactOperatorsOnTheReactFixture`
runs `measure --no-coverage --include-uncovered --mutants=all --lines 23,31,32,33 src/Dashboard.tsx`
with the fixture's Testing Library test (renders the dashboard, reads the notification count, clicks
"Log out"); every kill is credited to `tests/Dashboard.test.tsx::…`:

```
src/Dashboard.tsx:23 Layout drop prop locale from <Sidebar/>: survived
src/Dashboard.tsx:23 Layout drop prop notifications from <Sidebar/>: killed
src/Dashboard.tsx:23 Layout drop prop user from <Sidebar/>: killed
src/Dashboard.tsx:23 Layout noop onLogout: killed
src/Dashboard.tsx:31 Sidebar drop prop alt from <img/>: survived
src/Dashboard.tsx:31 Sidebar drop prop src from <img/>: survived
src/Dashboard.tsx:32 Sidebar && -> ||: killed
src/Dashboard.tsx:32 Sidebar 0 -> 1: survived
src/Dashboard.tsx:32 Sidebar > -> >=: survived
src/Dashboard.tsx:32 Sidebar always render <span>: survived
src/Dashboard.tsx:32 Sidebar drop render <span>: killed
src/Dashboard.tsx:33 Sidebar noop onClick: killed
```

Line 23 is `<Sidebar .../>` inside `Layout`, so its sites count for `defn/Layout`; lines 31-33 for
`defn/Sidebar`. The kills come from behaviour assertions (`getByText("3")`, `toHaveBeenCalledTimes(1)`,
and the crash when `user` is missing); the survivors are weak spots of the test: it never checks the
avatar (`getByAltText("Ada")` would kill `drop prop alt`), the `lang` attribute, or that the count
disappears at zero notifications (`always render <span>`, `> -> >=`). Over the whole fixture (the old
`mutate --react --no-coverage src`, 11 min at load 40) the React operators gave 47 mutants: 17
killed, 30 survived (e.g. `noop onClick` on Cart's untested Clear button, every `drop dep` but `count`
in `useCounter`'s effect, since the tests render once and never change a dependency). That run
predates `Clicker` (§11) and `Toolbar` (§10) in the fixture; they add 8 React sites, 55 in all.

The mutation workers hold real copies of the sources (design-cli §3.7), so Vitest under
`environment: "jsdom"` loads every test file inside the worker; the fixture's `vitest.config.ts` needs
no `server.fs` setting.

### Calibration: excalidraw `dd2f8fc`

With the old `mutate --scan --no-coverage --react --root <excalidraw>` (read-only, before the cut):

| | sites |
|---|---|
| upstream operators | 25,604 |
| with the React operators | 28,907 (+3,303 in 176 files: 3,224 `.tsx`, 78 `.ts`, 1 `.js`) |
| drop prop | 1,977 (top: `label` 135, `type` 105, `icon` 92, `title` 86, `data-testid` 69, `aria-label` 66) |
| noop handler | 493 |
| drop dep | 354 (78 of them in `.ts` hooks) |
| drop render / always render | 219 / 219 |
| swap ternary | 41 |

Runtime: the scan took 1.5 s CPU with or without the React operators (20-23 s wall on a machine at load 40).
Every React mutant found in the repo (6,233, test files and unowned code included) was applied and
re-parsed: none is a syntax error.

Follow-ups: React unit names in the label (`drop dep x from Cart#useEffect#1`) without changing the form
id; an operator for `value || <Fallback/>`.
