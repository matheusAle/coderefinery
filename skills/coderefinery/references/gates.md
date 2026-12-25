# Gates: judging a change against its base

Open this before acting on a gates block (`measure --gate`, `store merge
--gate`), when one exits 3 or 4, when an item is deferred, when you set
`gates.*`, and when you set up CI.

A gate asks one question: does this change make the code worse than its base
branch? Old debt never blocks, a new problem fails, and every fix becomes the
floor once it merges. Findings are compared by key, and keys hold no line
numbers, so editing around a finding keeps it; renamed files and moved
functions keep their findings too.

## Contents

- The calls and the baseline
- The gates block
- What to do per class
- Logged errors
- Config: `gates.*`
- Deferred items and `store merge`
- No baseline in the store
- Exit codes
- In CI

## The calls and the baseline

```
coderefinery measure [--project DIR] --suite NAME --base REF [--affected] --gate [KEY=VALUE] [--per-test] [--mutants] -- <command>
coderefinery store merge [STORE ...] --into STORE --base REF --gate [KEY=VALUE]
```

- `--base REF`: the baseline is the store's snapshot of `merge-base(HEAD,
  REF)`, else the newest stored snapshot whose commit is an ancestor of it
  (printed `ancestor of the merge base`), else committed history (below). The
  head snapshot carries every other suite's runs from it, so the call sees the
  whole repository.
- `--affected` (needs `--base`) runs only the tests whose baseline footprint
  touches a changed line, in any project, plus new tests, tests in changed
  test files and tests with no footprint; the others are carried. A baseline
  with footprints raises the call to `--per-test`. The suite runs whole when
  the baseline has no footprints for it (its first run, an unrecognised
  command, a runner without a per-test collector), when a root
  `measure.inputs` or `impact.full-run-on` file changed (lockfiles, build
  files, test config), when a tool config file changed, or when the command
  changed. stderr says what ran: `apps/web dom: affected: ran 3 of 4 tests (1
  carried from the baseline 6bfa39f41a)`. With `--mutants`, only the functions
  the change edits that this suite runs are mutated; other outcomes are carried.
- `--gate` (needs `--base`) judges this (project, suite) and sets the exit
  code. `--base` without `--gate` only carries; nothing is judged.
- Build the baseline by running the same calls on the base commit into the
  same store (locally: on the base branch; in CI: the base branch's job saves
  its store). Run them without `--affected` the first time, at the levels the
  change will be judged at.
- `--store PATH` (or `$CODEREFINERY_STORE`, or config `store.path`) picks the
  store. Locally it is `.coderefinery/coderefinery.db`; in CI it is the file
  the cache restored.

## The gates block

```
gates: PASS · packages/core unit · baseline: store (main 6bfa39f41a26)
  coverage  -                                             changed-lines 80 %                         pass (every uncovered changed line deferred)
  kill-rate  50.0 % → 50.0 %                              no-drop (tolerance 1)                      pass
  findings  5 unchanged                                                                              pass
  deferred  uncovered line packages/core/src/index.js:16  (covered by apps/web dom in the baseline)  judged by store merge

Totals (base → head)
  CRAP ≥ 10 functions        0 → 0
  surviving mutants          2 → 2
  ...

Unchanged: old debt, not this change's (5)
  --verbose lists them
```

- One row per configured metric gate: the value on the baseline → here, the
  rule (`no-drop (tolerance 0.5)`, `min 60 %`, `max 3`, `changed-lines 80 %`)
  and the verdict (`pass`, `FAIL`, `not judged: <why>`).
- Per call, metrics are the suite's own numbers: coverage of its project's
  files by this suite, the kill rate (`kill-rate`: killed / (killed + survived)) of the mutants
  it ran, CRAP and duplicate counts of the project's files (CRAP with every
  suite's coverage). An internal package covered mostly by its dependents'
  tests can fail a per-call `coverage.min`: put that gate on the merge, or
  override it for the suite.
- `findings`: the finding ratchet over the project's files and the suite's
  tests, then one table per class: `New`, `Worsened`, `Newly judged`, `Fixed`,
  `Improved`, `Accepted`; `Unchanged` with `--verbose`. Columns: ID, Where,
  Finding (the key), Before, After (CRAP, a pair's similarity, a React metric
  or a function's mutation score; `-` when that side does not have it), Note
  (the old key of a renamed finding, the decision of an accepted one, why a
  finding counts).
- `deferred`: see below.
- `--json` gives the same under `sections`.

## What to do per class

| class | meaning | exit | do |
|---|---|---|---|
| new | over a threshold here, absent or under on the base | 3 | Fix it: split or test the function, merge the pair, kill the survivor, delete or sharpen the test. Accept it only with the user's say-so (`decide accept <id> --why ...`). A lost guard: see below. |
| newly judged | a finding in a function the base never judged (a survivor where the base never mutation-tested the function), on a line this change did not add or edit; on a changed line it is new | 0 (`gates.findings.newly-judged: fail` makes it 3) | Not this change's debt, but you are in that function: add the missing assertion when it is cheap; otherwise report it. |
| worsened | over on both, worse here: CRAP, similarity or a React metric up, a function's mutation score down, a test the base had now shadowed | 0 (`gates.findings.worsened: fail` makes it 3) | If the change touched it, bring it back to at least the base value. Otherwise report it. |
| fixed | over on the base, gone here | 0 | Report it. It is the new floor once merged. |
| improved | over on both, better here | 0 | Report it. |
| unchanged | over on both, the same value | 0 | Leave it unless the user asks. |
| accepted | a decision covers the key (or its key before a rename) | 0 | Nothing. An expired decision gates again. |

A metric gate under its rule is exit 3 too. Advice findings (footprints,
untested arms, uncovered mutants, levels, `Not run by any suite`) are never
gated, except an uncovered mutant the base killed: that is a lost guard. An ignore pragma added on a changed line (`# pragma: no cover`,
`/* istanbul ignore ... */`, `/* v8 ignore ... */`, `/* c8 ignore ... */`) is
a `coverage-ignore` finding: it warns by default, `gates.findings.coverage-ignore:
fail` makes it fail.

### Lost guards

A **lost guard** (kind `lost-guard`) is a mutant the baseline killed on a line
no test runs now: the change deleted, skipped or narrowed the only tests that
ran it. It is a new finding and fails like a new survivor, on both gate paths
(`gates.findings.new`, no config of its own):

```
Totals (base → head)
  lost guards (killed on the base, no test runs them now)         0 → 1  (+1)

New: fails the ratchet (1)
ID        Where      Finding                                                        Before  After  Note
f8c60387  calc.go:4  lost-guard:calc.go#example.com/proj/defn/Add#arithmetic:+→-#0       -      -  killed on the base by example.com/proj::TestAdd; no test runs this line now
```

`refine --base REF` lists it in Gaps, with what a killing test must observe:

```
Gaps: 0 survivors, 1 lost guard, 0 uncovered, 0 untested arms (go block)
ID        Where      Function              Gap
f8c60387  calc.go:4  example.com/proj/Add  lost guard: + -> - · killed on the base by example.com/proj::TestAdd, no test runs this line now
          hint: assert the computed value, not only that it ran
```

- Only sites the base killed count, matched as the same site (file, function,
  its text, the mutation); a renamed file keeps its guards, a deleted file
  has none to lose. Old uncovered code never blocks.
- Do: restore a test that runs the line and kills the mutant (bring the deleted
  test back, or move its assertion to the test that replaced it). When the
  line is guarded elsewhere on purpose (another suite now, or the code is about
  to go), only the user can accept it: `decide accept <id> --why "<reason>"`.
- Per call, it is deferred when another suite of the baseline kills the site,
  or covers its line and may mutate the file; `store merge --gate` then judges
  it on the union and fails it if no suite runs the line.
- Short ids: `decide accept <id>` finds a lost guard only after a run that
  judged it against a baseline (a gate run, or `refine --base REF`). After a
  plain `refine`, pass the full key (`lost-guard:<file>#…`). `decide prune`
  never revokes a lost-guard decision on a run without a baseline.

### Logged errors

A signature the project's passing tests log that the base's did not (refine's
`logs` section) is a new finding of its kind: `logged-error`, `logged-warning`
or `swallowed`. It gates when `gates.findings.new` and its kind's rule both
fail. Defaults: a new error or swallowed failure fails, on both gate paths; a
new warning warns.

```
Totals (base → head)
  errors logged in passing tests (signatures)         1 → 2  (+1)
  failures swallowed in passing tests (signatures)    1 → 1
  warnings logged in passing tests (signatures)       1 → 2  (+1)

New: fails the ratchet (1)
ID        Where  Finding                                      Before  After  Note
8d8ddc9c         logged-error:.#backorder <n> queued for <n>       -      -

New, of a kind that warns: reported, passes (gates.findings.logged-warning=warn) (1)
ID        Where  Finding                              Before  After  Note
e9851939         logged-warning:.#rounding total <n>       -      -
```

- A signature the base already logged never fails, whatever its count or
  tests; one the head no longer logs is fixed. The key is the project and the
  signature (`logged-error:apps/web#cannot reserve <n> items`), so a renamed
  test or another number keeps it.
- Do: fix the code that logs it; or, when the test provokes it on purpose,
  assert on the log and silence it in the test; or, with the user's say-so,
  `decide accept <id> --why "<reason>"`.
- A baseline measured before log capture judges no logs: the head's
  signatures are first-judged (new only on a line the change wrote, newly
  judged elsewhere), and the section never blocks. Measure main again.
- Why warnings warn: a dependency upgrade brings deprecations a change does
  not control. `gates.findings.logged-warning: "fail"` makes them fail;
  `gates.findings.logged-error` and `.swallowed` take `"warn"`.

## Config: `gates.*`

One `gates` section of `.coderefinery/config.json` holds every gate. Metric
gates are off until set; the finding ratchet's defaults are `new: fail`,
`worsened: warn`, `newly-judged: warn`, `coverage-ignore: warn`,
`logged-error: fail`, `swallowed: fail`, `logged-warning: warn`.

```json
{
  "gates": {
    "coverage":    { "no-drop": true, "tolerance": 0.5, "min": 60, "changed-lines": 80 },
    "mutation":    { "no-drop": true, "tolerance": 1.0, "changed-lines": 70 },
    "crap":        { "no-drop": true, "max": 300 },
    "duplication": { "no-drop": true },
    "findings":    { "new": "fail", "worsened": "warn", "newly-judged": "warn" },
    "require":     ["coverage"],
    "projects": {
      "packages/core": { "mutation": { "min": 80 },
                         "suites": { "integration": { "coverage": { "no-drop": false } } } }
    }
  }
}
```

| key | rule |
|---|---|
| `coverage.no-drop` / `.tolerance` / `.min` / `.changed-lines` | line coverage %: not below the baseline by more than `tolerance` points; at least `min`; at least `changed-lines` % of the executable lines the change adds or edits ran (a changed comment does not count) |
| `mutation.no-drop` / `.tolerance` / `.min` / `.changed-lines` | mutation score %, the same rules; `changed-lines`: the score of the mutants on added or edited lines |
| `crap.no-drop` / `.tolerance` / `.max` | the count of functions at or over `thresholds.crap` |
| `duplication.no-drop` / `.tolerance` / `.max` | the count of duplicate pairs at or over `thresholds.dry` |
| `findings.new` / `.worsened` / `.newly-judged` / `.coverage-ignore` | `"fail"` or `"warn"` |
| `findings.logged-error` / `.swallowed` / `.logged-warning` | `"fail"` or `"warn"`: a new signature passing tests logged gates when `new` and its kind's rule both fail |
| `require` | layers that must be judged: `results`, `coverage`, `footprints`, `mutants`, `renders`; a missing one is exit 4 |
| `projects.<dir>`, `projects.<dir>.suites.<name>` | overrides of any key above for one project or one suite |

Precedence: suite over project over top level. `--gate KEY=VALUE`
(repeatable) beats every level: `--gate coverage.min=80`, `--gate
findings.worsened=fail`, `--gate projects.apps/web.mutation.min=85`.
`thresholds.*` still decide what a finding is; `gates.*` decide what fails.
The removed keys `ratchet.worsened`, `gate.require` and `diff.base` exit 1 and
name their replacement (`gates.findings.worsened`, `gates.require`, `measure
--base REF --gate`).

## Deferred items and `store merge`

One call cannot see what another suite does. A survivor, or a changed line its
own suite leaves uncovered, in a function the baseline shows another suite
covering is **deferred**: listed with the suite that covered it, never failing
the call. So is a lost guard whose site another suite kills, or whose line it
covers, in the baseline (`deferred  lost guard <id> in lib/lib.go:16  (covered
by svc unit in the baseline)  judged by store merge`).

```
deferred  uncovered line packages/core/src/index.js:16  (covered by apps/web dom in the baseline)  judged by store merge
```

`store merge --gate` judges the union of the suites: each project's metrics
over all its suites, the repository's totals, the finding ratchet over the
union (a mutant one suite left alive and another killed is killed), and each
deferred item with its verdict:

```
gates: PASS · store merge · baseline: store (main 6bfa39f41a26)
  apps/web       coverage            100.0 % → 100.0 %                             no-drop (tolerance 0.5)                    pass
  packages/core  coverage            1/1 100.0 %                                   changed-lines 80 %                         pass
  repo           coverage            91.7 % → 91.7 %                               no-drop (tolerance 0.5)                    pass
  findings                           no finding over a threshold on either side                                               pass
  deferred       packages/core unit  uncovered line packages/core/src/index.js:16  (covered by apps/web dom in the baseline)  covered by apps/web dom, apps/web unit
```

- **One store** (every call ran into it, one after another):
  `coderefinery store merge --into <that store> --base REF --gate`, with no
  input stores, judges it as it is.
- **Parallel jobs** (each restored the same baseline store, then ran its own
  calls): `coderefinery store merge a.db b.db c.db --into head.db --base REF
  --gate`. Each (project, suite) is taken from the store that measured it;
  when two stores measured the same suite, the newest run wins, with a note.
  An absent `--into` starts as a copy of the first input, so the baseline
  comes with it. Stores of different commits are refused, and the checkout
  must be at the commit they measured. An input may be a gzipped bundle
  (`export --bundle`), by path or URL.
- Without `--gate` it only merges: that is how a base branch's parallel jobs
  build one baseline store.
- It writes no history, and lists the test files no merged suite ran (`Not
  run by any suite`, advice).

A pipeline that never runs `store merge --gate` never judges its deferred
items: they pass silently.

## No baseline in the store

With no baseline snapshot (a fresh clone, an evicted CI cache, a fork's first
run) the output says `baseline: history (store cache missing)`:

- the suite runs whole (nothing to select with);
- `no-drop` gates compare with the newest committed history line of this
  (project, suite) recorded on the base branch at an ancestor of the merge
  base; with none, they are `not judged` (exit 4 only when the layer is in
  `gates.require`);
- `min`, `max` and `changed-lines` gates work as usual: they need only git;
- every finding is judged for the first time, so only findings on lines the
  change added or edited fail.

History lines come only from `measure ... --record`, run locally by the user
and committed (SKILL.md, History).

## Exit codes

| exit | `measure --gate`, `store merge --gate` |
|---|---|
| 0 | every gate passed; worsened, newly judged and deferred items are listed |
| 1 | usage or config error (`--gate` without `--base`, a removed key) |
| 2 | a test or the build failed, or a merged suite failed: fix it first (2 wins over 3) |
| 3 | a metric gate failed, or a new finding (or a worsened / newly judged one set to `fail`) |
| 4 | a layer `gates.require` lists was not measured (3 wins over 4) |

Never read 4 as a pass: add the layer to the calls (`--mutants`,
`--per-test`) and run them again.

## In CI

Set gates up in CI only when the user asks. coderefinery talks to no server:
CI keeps one file, the store, in its own cache; the exit code is the gate.

- Base branch, on every push: run every suite's call (full suite, `--per-test`,
  and `--mutants` once a previous store exists, so only changed functions are
  mutated) into the store restored from the cache, merge the jobs' stores
  without `--gate`, and save the result as the next baseline.
- Pull request: restore the base branch's store, run each call with `--base
  origin/<base> --affected --gate`, upload each job's store, then `store merge
  ... --base origin/<base> --gate`. Pull requests never save the store.
- Check out with full history (`fetch-depth: 0`): the merge base needs it.
- With no restored store, leave `--mutants` out: every site would run.
- `--set mutants.confirm-survivors=false` keeps a narrowed run's survivor
  without re-running the whole suite: faster, but a kill only a test outside
  the footprint makes is missed. A scheduled run with it on catches those.
- CI never records history and never pushes.
- The store holds the project's measurements: keep the cache private.

GitHub Actions, for a workspace with `packages/core` (unit) and `apps/web`
(unit and dom, two Vitest projects):

```yaml
name: gates
on:
  push: { branches: [main] }
  pull_request:

jobs:
  suite:
    runs-on: ubuntu-latest
    strategy:
      fail-fast: false
      matrix:
        include:
          - { project: packages/core, suite: unit, command: "npx vitest run" }
          - { project: apps/web,      suite: unit, command: "npx vitest run --project unit" }
          - { project: apps/web,      suite: dom,  command: "npx vitest run --project dom" }
    steps:
      - uses: actions/checkout@v4
        with: { fetch-depth: 0 }
      - uses: actions/setup-node@v4
        with: { node-version: 22 }
      - run: npm ci
      - run: curl -fsSL https://coderefinery.dev/install.sh | sh && echo "$HOME/.local/bin" >> "$GITHUB_PATH"
      - uses: actions/cache/restore@v4            # the base branch's store
        with:
          path: ${{ runner.temp }}/store.db
          key: crstore-${{ github.sha }}
          restore-keys: crstore-
      - name: Measure ${{ matrix.project }} ${{ matrix.suite }}
        run: |
          flags=(--per-test --set mutants.confirm-survivors=false)
          if [ -f "$RUNNER_TEMP/store.db" ]; then flags+=(--mutants); fi
          if [ "${{ github.event_name }}" = pull_request ]; then
            flags+=(--base "origin/${{ github.base_ref }}" --affected --gate)
          fi
          coderefinery measure --store "$RUNNER_TEMP/store.db" \
            --project "${{ matrix.project }}" --suite "${{ matrix.suite }}" "${flags[@]}" \
            -- ${{ matrix.command }}
      - uses: actions/upload-artifact@v4
        if: always()
        with: { name: "store-${{ strategy.job-index }}", path: "${{ runner.temp }}/store.db" }

  gates:
    needs: suite
    if: always()
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with: { fetch-depth: 0 }
      - run: curl -fsSL https://coderefinery.dev/install.sh | sh && echo "$HOME/.local/bin" >> "$GITHUB_PATH"
      - uses: actions/download-artifact@v4
        with: { pattern: "store-*", path: "${{ runner.temp }}/stores" }
      - name: Judge the union
        if: github.event_name == 'pull_request'
        run: |
          coderefinery store merge "$RUNNER_TEMP"/stores/*/store.db --into "$RUNNER_TEMP/head.db" \
            --base "origin/${{ github.base_ref }}" --gate
      - name: Build the baseline
        if: github.event_name == 'push' && needs.suite.result == 'success'
        run: coderefinery store merge "$RUNNER_TEMP"/stores/*/store.db --into "$RUNNER_TEMP/store.db"
      - if: github.event_name == 'push' && needs.suite.result == 'success'
        uses: actions/cache/save@v4
        with: { path: "${{ runner.temp }}/store.db", key: "crstore-${{ github.sha }}" }
```

A repository with one suite needs one job and no merge. Any CI storage that
keeps a file by key works in place of `actions/cache`; a bundle (`export
--bundle`, a gzipped single-snapshot store) gunzipped is a store for
`--store`. coderefinery's own `ratchet` job (`.github/workflows/ci.yml`) keeps
main's bundles in a private R2 prefix and gates each pull request with
`measure --base origin/<base> --affected --gate`.
