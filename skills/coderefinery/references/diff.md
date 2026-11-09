# coderefinery diff: reading the ratchet

`coderefinery diff` asks one question: does this change make the code worse
than its base branch? The base is the merge base of `HEAD` and `--base <ref>`
(default: config `diff.base`, `origin/main`, else `main`). Findings are
compared by key, and keys hold no line numbers, so editing around a finding
keeps it.

## Output

```
diff · base main (merge base 19725ec8ed, from store) → head tree b16a131c574f (dirty)
ratchet: FAIL · 1 new · 1 worsened · 2 fixed · 1 unchanged

Totals (base → head)
  CRAP ≥ 10 functions     3 → 3
  duplicate pairs ≥ 0.80  1 → 0  (-1)

New: fails the ratchet (1)
ID        Where       Finding                               Before  After  Note
58068d81  calc.go:66  crap:calc.go#example.com/proj/Parse2       -  182.0

Worsened: reported, passes (ratchet.worsened=warn) (1)
ID        Where      Finding                              Before  After  Note
4751cf80  calc.go:6  crap:calc.go#example.com/proj/Parse   110.0  156.0

Fixed: the floor moves when this merges (2)
ID        Where       Finding                                                             Before  After  Note
db37b19b  calc.go:30  crap:calc.go#example.com/proj/Load                                   132.0      -
dc99301d  calc.go:6   dup:calc.go#example.com/proj/Parse|calc.go#example.com/proj/Render    1.00      -

Unchanged: old debt, not this change's (1)
  --verbose lists them
```

`Before` and `After` hold CRAP, a pair's similarity, a React metric, or, for a
function's mutation score, a percentage. `-` means that side does not have it.
The `Note` column names the old key of a renamed or moved finding
(`was crap:old.go#...`), the decision of an accepted one, and why a finding
counts (`newly shadowed: the test exists on the base`; `not mutation-tested
on the base` on a newly judged survivor, and `...; on a changed line` on a new
one of such a function).

## What to do per class

| class | meaning | exit | do |
|---|---|---|---|
| new | over a threshold here, absent or under on the base | 3 | Fix it: split or test the function, merge the pair, kill the survivor, delete or sharpen the test. Accept it only with the user's say-so (`decide accept <id> --why ...`). |
| newly judged | a survivor in a function the base never mutation-tested, on a line this change did not add or modify (on a changed line it is new) | 0, whatever `ratchet.worsened` | Not this change's debt, but you are already in that function (only edited functions are mutated): add the missing assertion that kills the mutant (the Finding column names it) when it is cheap; otherwise report it. Once the base has mutated the function, an unkilled one is unchanged old debt. |
| worsened | over on both, worse here: CRAP, similarity or a React metric up; a function's mutation score down (`mutation score 90.0% → 60.0%`); a test the base had, now shadowed | 0 (`ratchet.worsened=warn`), 3 (`fail`) | If the change touched it, bring it back to at least the base value. Otherwise report it. |
| fixed | over on the base, gone here | 0 | Report it. This is the new floor once merged. |
| improved | over on both, better here | 0 | Report it. |
| unchanged | over on both, the same value | 0 | Leave it unless the user asks. |
| accepted | a decision covers the key (or its key before a rename) | 0 | Nothing. An expired decision gates again. |

Advice findings (footprints, untested arms, uncovered mutants, levels) are
not ratcheted: refine reports them.

## Where the base snapshot comes from

The base snapshot is the baseline. There is no baseline file. The diff takes
the first of:

1. `from store`: the project's store holds a clean snapshot of the base commit
   that assay and refine judged (run `measure`, `assay` and `refine` on the
   base branch once).
2. `from bundle`: `--base-bundle FILE|URL`, a snapshot CI wrote with
   `coderefinery export --bundle`. It must hold the merge-base commit.
3. `from cache`: the snapshot the last diff measured for the same base commit,
   tool version and config (`.coderefinery/work/basestore/`).
4. `from checkout`: a `git worktree` of the base commit under
   `.coderefinery/work/base`, measured, assayed and refined with the
   working tree's config, kept in `basestore/`, then removed. This is slow:
   it runs the base's tests unless the store already holds its runs. The
   working tree's `node_modules`, `.venv` and `venv` dirs are linked into the
   checkout; anything else a module needs must be tracked or installed
   globally (exit 1 names the module). Judge the base in the project instead
   (1.), or use a bundle (2.).

The working tree is measured at the levels the base holds (results and
coverage; `--per-test` footprints; `--mutants`), in impact mode
(`measure --base`): only the tests the change can affect run, the others are
carried from the base, and only the functions the change edits are mutated.
stderr says what ran (`impact: ran 4 tests, carried 4 from the base …`) and
why a module ran whole (`impact: whole module: go.mod changed
(impact.full-run-on)`). Then it is assayed and refined. `--no-measure` runs no
test. Assay and refine still judge the working tree, and a base that is not
already in the store is not judged.

## In CI

Set the ratchet up in CI only when the user asks. The contract is a file or a
URL: coderefinery talks to no server, so the project's own CI storage
(artifacts, a cache, a bucket) moves the bundle.

- Base branch, on every push: `measure` (at the levels the pull requests
  should be judged at, e.g. `--per-test`), `assay --report-only`, `refine
  --report-only` (the base's debt is the floor, not a failure), then
  `export --bundle store.bundle` (or an HTTP `PUT` URL, e.g. presigned).
  Store it under the commit sha. With mutants, measure each push against the
  previous push's bundle so only edited functions are mutated:
  `measure --per-test --mutants --base <previous sha> --base-bundle
  previous.bundle`; on the first push (no previous bundle) leave `--mutants`
  out, or every site runs.
- Pull request: check out with full history (`fetch-depth: 0`), take
  `B=$(git merge-base HEAD origin/main)`, fetch the bundle stored for `B`,
  and run `coderefinery diff --base "$B" --base-bundle store.bundle`. The
  exit code is the gate: 3 fails (new), 4 fails (not judged), 0 passes with
  worsened findings reported. Send the text to the job summary. The pull
  request pays only for what it touches: diff measures it in impact mode
  against the bundle (`measure --base <ref> --plan` shows the selection and
  why each test runs).
- A bundle of another commit is refused (exit 1: "holds a snapshot of …, but
  the merge base is …"). With no bundle for `B`, either diff against an older
  base-branch commit that has one and is an ancestor of HEAD (`--base` that
  commit), or omit `--base-bundle`: diff then measures `B` in a checkout
  (slow, results and coverage only).
- Bundles hold the project's measurements; keep them private.

coderefinery's own CI does exactly this (`.github/workflows/ci.yml`, job
`ratchet`; bundles in a private R2 prefix).

## Exit 4: not judged

`ratchet: NOT JUDGED` and a `Not judged` block:

```
Not judged
  crap (head): stale coverage (1 file changed since measure): run coderefinery measure
  gaps (base): missing mutants: run coderefinery measure --mutants; only head findings in changed code were compared
```

- `(head)`: the working tree lacks a layer the base has. Run the named
  command, or `diff` without `--no-measure`.
- `(base)`: the base lacks it. Findings in the lines this change wrote still
  count as new; all others are not compared. Measure the base at that level
  (on the base branch, or in CI's bundle).
- `(both)`: neither side has it. Listed with `--verbose`; it blocks only when
  config `gate.require` names the layer.
- No judged base and `--no-measure`: run `diff` without it, or pass
  `--base-bundle`.

Exit 3 wins over 4: judging more could only add findings.
