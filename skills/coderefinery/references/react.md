# React: assay's React and Duplicate JSX sections, renders, React mutants

Open this before acting on assay's `React`, `Duplicate JSX` or `Runtime renders`
sections, or on React operators in refine's gaps. None of them has an upstream
counterpart.

## Contents

- Commands
- Units and entries
- Reading the React section
- Thresholds and per-metric actions
- Runtime renders (`measure --renders`)
- Duplicate JSX (`assay --only jsx`)
- React mutation operators (`measure --mutants`)

## Commands

```
coderefinery measure --suite unit --renders -- npx vitest run   # the suite with coverage, then one profiled run
coderefinery assay --only crap,react                             # CRAP per entry, unit metrics, runtime renders
coderefinery assay --only jsx                                    # repeated JSX subtrees
coderefinery measure --suite unit --mutants -- npx vitest run && coderefinery refine --only gaps   # React operators among the gaps
```

In a workspace, add `--project <dir>` to each call (see SKILL.md, Picking the calls).

- Files: `.ts .tsx .mts .cts .js .jsx .mjs .cjs`, test files and skipped
  directories excluded (see `typescript-javascript.md`).
- Everything is static, from the syntax tree, except coverage (CRAP) and
  `Runtime renders`. Without a store, CRAP is N/A and an entry offends at
  CC ≥ `thresholds.crap` (CC is CRAP's floor, so it could never pass anyway).

## Units and entries

- **Component**: a module-level `function Name()` or `const Name = () => ...`
  with a PascalCase name (or wrapped in `memo`/`forwardRef`, any nesting) whose
  own `return` or expression body holds JSX. **Hook**: the same forms named
  `use[A-Z0-9]...`. A component defined inside another is its own unit,
  `Outer.Inner`.
- Not units: class components (CRAP scores their methods), anonymous default
  exports, factory-built components, object-literal members.
- **Entries** (CRAP rows, kind in brackets): the unit body (`(component)`,
  `(hook)`); each function passed to a `use*` call (`Cart#useEffect#1
  (callback)`, numbered per hook name); each local handler `const f = () => {}`
  / `function f() {}` in the unit body and each inline JSX attribute function
  (`Cart.onSubmit (handler)`, repeats `#2`). Their branch points are not charged to
  the unit. `.map`, `.filter` and `setTimeout` callbacks stay in their
  enclosing entry. `--set react.split=false` gives one row per function, as
  crapper.
- Complexity uses the TypeScript branch points (if, loops, catch, case, ternary,
  `&&`, `||`, `??`, `?.`). A unit body's coverage span still includes its
  extracted entries' lines.

## Reading the React section

```
React: 7 over a limit in 14 components and 1 hooks
ID        Metric             Value  Limit  Unit           Location
f5f846f3  props                  9      7  SettingsPanel  src/SettingsPanel.tsx:13
75958a92  pass-through           5      3  Dashboard      src/Dashboard.tsx:14
de4e1ded  setter-effects         1      0  Cart           src/Cart.tsx:16
```

- One row per metric over its limit, worst first. Every unit's full metrics
  (render, logic, props, bool-props, optional-props, callback-props,
  pass-through, state, effects, deps, setter-effects, jsx-depth, elements,
  inline-functions, inline-objects, nested) are in `coderefinery assay --only
  react --json`, under `sections.react.units`.
- Render complexity is 1 + the branch points in what the unit renders (returned
  JSX, early-return conditions, one per `.map` inside JSX); logic is 1 + the
  other body branch points.
- Open props (`"open_props": true` in JSON; in text a props count `9+` and a
  line `+ open props (counts are lower bounds) in N units: ...` under the React
  table): part of the props type could not
  be read, so the props counts are lower bounds. Props types are followed
  across the project's modules (imports, re-exports, index files, tsconfig
  `paths` and `baseUrl`; never `node_modules`) and through `extends`, `&`, `|`,
  `Omit`, `Pick`, `Partial`, `Required`, `Readonly`, `PropsWithChildren` and
  generic defaults. Anything else makes them open: React's DOM attribute types
  and other library types, `any`/`unknown`, index signatures, mapped and
  conditional types, `typeof`, indexed access, cycles. A count above its limit
  is still a real violation; an open unit under the limit does not offend.
- Known limits: a unit body's coverage still includes its extracted entries'
  lines; pass-through does not track shadowing.

## Thresholds and per-metric actions

An entry offends at CRAP ≥ `thresholds.crap` (10). A unit offends when a metric
is above its limit, config key `react.<key>`; `null` turns a metric off
(`--set react.elements=5`, `--set react.props=null`). Keep the defaults unless
the project agreed on others.

| metric shown (key) | default | do |
|---|---|---|
| CRAP row of a callback or handler (`thresholds.crap`) | ≥ 10 | Split the callback or handler, or test it. Move effect logic into a pure function and test it directly. |
| `props` (`react.props`) | > 7 | Split the component, or group related props into one object, or pass children instead of data. |
| `bool-props` (`react.bool-props`) | > 2 | Replace flag combinations with one variant prop, or separate components. |
| `pass-through` (`react.pass-through`) | > 3 | Prop drilling: pass the child element (composition), move the state down to its user, or use context. |
| `state` (`react.state`) | > 5 | Derive values instead of storing them; group state that changes together (`useReducer`). |
| `effects` (`react.effects`) | > 3 | Move event-driven work into handlers; extract a custom hook. |
| `deps` (`react.deps`) | > 6 | The effect or memo does too much; split it. |
| `setter-effects` (`react.setter-effects`) | > 0 | Derived state: compute the value during render (or `useMemo`) instead of copying it into state in an effect; reset with a `key`. |
| `jsx-depth` (`react.jsx-depth`) | > 6 | Extract subtrees into components. |
| `nested` (`react.nested`) | > 0 | Move the inner component to module level; it is re-created, so remounted, on every render. |
| `elements`, `inline-functions`, `inline-objects` (`react.elements`, `react.inline-functions`, `react.inline-objects`) | off (`null`) | Reported only in JSON. Inline handlers and objects matter only for memoised children, which a static pass cannot see. |

## Runtime renders (`measure --renders`)

`measure --renders` runs the call's project once more when its `package.json`
depends on react and the call's runner is Vitest or Jest: without coverage,
with a render profiler (the React DevTools hook, installed by a generated setup
file under `.coderefinery/work/raw/`; the project is not edited). That run is
the runner's own profiled command from the project dir, not the arguments of
your call (a `--project dom` filter is not applied). The counts are stored
under the call's suite. assay then appends:

```
Runtime renders: 11 components rendered by the tests
Component         Renders  Mounts  Updates  Upd/Mount  TotalMs  MaxMs  Flag
Clicker                 4       1        3        3.0     25.8   25.3  re-renders with inline props
Label                   4       1        3        3.0     23.2   23.1
Cart                    4       2        2        1.0     18.5   16.3
```

- Counts are what the tests made React do in a development build: exact and
  repeatable. Compare updates per mount, not raw counts. Durations include the
  descendants rendered with the component and vary with load: rank within one
  run only, never read them as production timings.
- `re-renders with inline props` (updates ≥ 3× mounts and inline function or
  object props): memoize those props (`useCallback`, `useMemo`, a module
  constant) or move the state that changes down to the component that uses it.
- Components no test renders follow the table
  (`Not rendered by the tests (3): IconButton, Toolbar, ToolbarGroup`; JSON
  `sections.react.not_rendered`). Write a test that renders them before
  trusting their numbers.
- The renders layer is `error` (`renders need Vitest or Jest (the module runs
  mocha)`) or `failed` (`the profiled test run failed (exit N)`): measure exits
  2. Fix the tests, or drop `--renders`.

## Duplicate JSX (`assay --only jsx`)

Pairs of JSX element subtrees in `.tsx`, `.jsx` and `.js` files, inside and
across components. Tags and attribute names count; text, attribute values,
`key` and SVG-only subtrees (icons) do not. The largest enclosing pair is
reported.

```
Duplicate JSX: 5 subtree pairs at score ≥ 0.80
ID        Score  A                                              B
45918aca   1.00  src/NavMenu.jsx:7-12 <li> 4 elements           src/NavMenu.jsx:23-28 <li> 4 elements
a4170c8e   1.00  src/ProfileCard.tsx:6-17 <section> 7 elements  src/TeamCard.tsx:5-16 <section> 7 elements
```

Extract each pair into one component whose props carry what differs. Tuning:
`thresholds.jsx` (0.8), `jsx.min-elements` (4), `jsx.min-nodes` (40). Pairs
where both sides are test files are left out.

## React mutation operators (`measure --mutants`)

On for files that use React: JSX in the file, or an import of `react`
(a `.ts` hooks file), next to the usual operators; a plain TS/JS module never
gets them. Config `mutants.react: false` turns them off. They show in refine's gaps:

| gap text | mutation | a survivor means |
|---|---|---|
| `drop render <p>` / `always render <p>` | `cond && <X/>` → `false` / `<X/>` | no test checks when `X` shows and when it does not |
| `swap ternary <p> : null` | `c ? A : B` → `c ? B : A` | no test tells the two branches apart |
| `drop prop role from <p>`, `drop prop text from <Label/>` | one JSX attribute deleted (not `key`, `className`, `style`, handlers, spreads) | no test sees that prop's effect |
| `noop onClick`, `noop onSelect` | `onX={f}` → `onX={() => {}}` | no test fires the event and checks the result |
| `drop dep items from useEffect` | one entry of a React hook dependency array deleted | no test changes that dependency and checks the effect re-ran |

Kill survivors with tests that render the component and check what the user
sees (Testing Library). Mutants run in worker copies with real source and test
files, so Vitest + jsdom and Jest load them as in the project.
