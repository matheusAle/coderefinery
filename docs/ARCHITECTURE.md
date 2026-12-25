# coderefinery architecture

`coderefinery` is one Go binary (no cgo; standard library only, except
`modernc.org/sqlite`, which only `internal/store` may import). It measures a
repository's test suites once and judges the code and the tests from what it
stored (`docs/design-cli.md`, `docs/design-monorepo.md`):

```
coderefinery measure --suite NAME [--project DIR] [flags] -- <test command>
                                       # one call = one (project, suite): run the user's command,
                                       # store results, repo-wide coverage, per-test footprints
                                       # (--per-test), mutants (--mutants), React renders (--renders);
                                       # --base/--affected/--gate judge it against a baseline,
                                       # --record appends the history line
coderefinery assay   [flags] [paths]   # code quality: CRAP, duplicates, duplicate JSX, React metrics
coderefinery refine  [flags] [paths]   # test relevance: gaps, kills, footprints, duplicated tests, levels, logged errors
coderefinery store merge [STORE ...] --into STORE [--base REF --gate]
                                       # union parallel jobs' stores of one commit; judge the union
coderefinery history | decide          # totals per snapshot; accept / revoke findings
coderefinery export  --json|--sqlite|--bundle   # the store for other tools and CI
coderefinery update | version
```

There is no discovery: measure does not find modules or guess a test command.
The caller names the project, the suite and the command; assay and refine
read the whole repository from the store.

Everything coderefinery writes lives in `<root>/.coderefinery/`. The metrics
are Uncle Bob's crapper, dryer and mutator, re-implemented in Go: their
values (complexity, coverage, CRAP; duplicate scores; mutation sites and
outcomes) are checked against upstream by the value oracle (below). Their
CLI, stdout and `.metrics/` files are not reproduced. Specs of upstream:
`docs/spec-{crapper,dryer,mutator}.md`. Upstream source: `upstream/<tool>/src`
(`harness/fetch-upstream.sh`).

## Build

```
make build      # bin/coderefinery (CGO_ENABLED=0)
make ci         # gofmt check + go vet + go mod verify + go test ./... + build
make treediff   # parser parity over the default Python corpus
harness/run.sh  # value oracle: bin/coderefinery vs harness/values
```

The Makefile sources `harness/env.sh`, which keeps GOCACHE, GOPATH and
GOMODCACHE under `.local/`.

## Data flow

```
                 measure (one call per suite)          assay / refine / export / store merge
source + tests ──────────► .coderefinery/coderefinery.db ─────────────────────► findings, text, --json
                 per (project, suite), per layer:       read one snapshot; never run a test
                 results     JUnit / go test -json; what passing tests logged
                 coverage    lines, branch arms / blocks / regions / probes
                 footprints  per test: lines, units, direct targets (--per-test)
                 mutants     per site: outcome, killers (--mutants)
                 renders     per component: renders, mounts, durations (--renders)
```

1. **measure** (`internal/measure`) is one call: a (project, suite) and the
   user's command after `--` (`call.go`). `internal/runner` recognises the
   runner behind the launcher prefixes (`npx`, `pnpm exec`, `uv run`, `K=V`, ...;
   vitest, jest, mocha, node --test, pytest, go test, mvn, gradle, cargo test /
   nextest, kaocha) and `family.go` picks that runner's family plan
   (`plan_<lang>.go`, `wrap_<lang>.go`; Go, JS/TS, Java and Rust build on
   `internal/testrun`): the user's arguments stay first and measure appends the
   JUnit reporter, repo-wide coverage and, with `--per-test`, the footprint
   hook. A command no family wraps is opaque: it runs as given with the env
   contract (`CODEREFINERY_RESULTS`, `CODEREFINERY_COVERAGE_DIR`) and yields
   level 0 data. Coverage is collected for every source file of the repo the
   suite executes (not only the project's), so an internal package credits the
   tests of its dependents. The call hashes its inputs (command argv hash,
   toolchain, the project's files, the files its last run covered, lockfiles)
   and reuses a stored run whose key (project, suite, layer, input hash,
   producer version, options) matches. Otherwise it runs the plan with no store
   transaction open, parses what the tools wrote under
   `.coderefinery/work/raw/` (`testresult`, `coverage`, the `footprint`
   collectors) and writes the suite's layers in one transaction. The head
   snapshot then carries every other suite's newest run (or, with `--base`, the
   baseline's), so one call completes the repo's snapshot.
   `--mutants` hands the call to the mutation engine (`internal/mutate`, wired
   in by `cmd/coderefinery/mutator.go`), which reads the coverage, footprints
   and results runs from the store and runs every mutant in a worker under
   `.coderefinery/work/workers/` with the call's own command narrowed to the
   covering tests. `--renders` runs the React profiler (`internal/react`) once
   more. `--base REF --affected` (`affected.go`, `impact.go`) runs only the
   tests `internal/impact` selects from the baseline's footprints and carries
   the rest. `--gate` judges the call against the baseline (`internal/gate`,
   below). Raw reports are cleared at the end unless `--keep-raw`.
2. **assay** (`internal/assay`) reads the working tree's snapshot: CRAP from
   crap's readers and the **union** of the stored coverage layers (every
   suite's coverage of a function, whichever project it lives in, counts), dup
   and JSX pairs from the dry engine, React unit metrics (`internal/react`)
   joined with the renders layer.
3. **refine** (`internal/refine`) reads results, coverage, footprints and
   mutants: survivors, uncovered mutants and untested arms (`branch`), the kill
   matrix (`testreport`), the footprint findings (`footprint.Analyze`),
   duplicated tests (the dry engine over test files) and logged errors (what
   passing tests logged, which measure read with `internal/logged` from the
   reports' captured output, the family collectors and the runner's output,
   and stored on the results run; never in a mutants run). Test ids carry their
   suite (` @<suite>`) when one test file runs in several suites. assay,
   refine and `store merge` also list the test files no stored suite ran
   ("Not run by any suite": advice, never gating).
4. **gate** (`internal/gate`) is what fails a change, judged against its
   baseline: the finding ratchet (`classify.go`: new, newly judged, deferred,
   worsened, fixed, improved; accepted findings never fail), the `gates.*`
   rules (`rules.go`: coverage and mutation minimums, no-drop, require), and
   `JudgeUnion` (`union.go`) over every suite of a snapshot. A survivor the
   baseline shows another suite covering is deferred by a single call
   (it cannot know whether that suite kills it) and judged by `store merge`.
   `measure --gate` and `store merge --gate` print the gates block and exit 3
   (a gate failed) or 4 (a `gates.require` layer not measured).
5. **merge** (`internal/merge`, `coderefinery store merge`) unions the head
   snapshots of parallel CI jobs' stores of one commit (or gzipped bundles, by
   path or URL) into one store: each (project, suite) from the store that
   measured it, the newest run when two did; stores of different commits are
   refused. With `--base REF --gate` it judges the union through
   `gate.JudgeUnion`, so a mutant one suite left alive and another killed is
   killed. Without `--gate` it builds main's one baseline store. It never
   writes history.
6. Both assay and refine write their findings (`internal/findings`:
   line-number-free keys, short ids) to the snapshot, mark the ones an active
   decision accepts (`internal/decisions`: still reported, `accepted (who:
   why)`, never gating), print text tables or one JSON document
   (`internal/report`) and exit 0, 3 (an unaccepted gate finding) or 4 (a
   required layer was not judged; 3 wins when both apply; measure and merge add
   2: a test or build failed). A section whose layer is missing is "not judged"
   and names the measure call that adds it.
7. **history** (`internal/history`) is written only by `measure --record`
   (a local action; CI jobs and `store merge` never write it): one line per
   call with commit, tree, branch, tool, layers and totals. `coderefinery
   history` folds the lines per snapshot. assay and refine do not append.
   `gates.no-drop` falls back to the newest history line of the base branch
   when the store holds no baseline snapshot.
8. **decide** (`internal/cli/decide.go` over `internal/decisions`) appends
   accept / revoke events.
9. **export** (`internal/export`) writes one snapshot as JSON (the oracle reads
   it), the whole store as SQLite, or a single-snapshot gzipped bundle. A bundle
   is a baseline store as is; `store merge` also reads one.

## The store

`<root>/.coderefinery/coderefinery.db`: SQLite (WAL, STRICT tables, embedded
migrations; schema and API in `internal/store/README.md`, design in
`docs/design-cli.md` §3). A snapshot is a (commit, tree hash) of the working
tree (a root git ignores is keyed on its content); runs hang off snapshots
and are carried (one row, no copy) when their key matches. Files, functions
(with digests) and coverage units are stored per file version; coverage and
footprints are bitsets over line numbers and unit ordinals, queried with the
`bits_*` SQL functions and R*Tree spans. Runs are keyed by (project, suite);
a snapshot's runs are its own or carried from another snapshot. Findings,
`not_judged` rows, the history and decision indexes (text-first JSONL under `.coderefinery/history/`
and `decisions/`) and an FTS5 search index complete it. The database is a
cache: deleting it loses only measured data. Scratch files go under
`.coderefinery/work/`, removed only through `store.ClearWork`.

## Policy: upstream is a value oracle

coderefinery has its own CLI, output, exit codes and store; none of them
mirrors upstream. What must match upstream are the **values**:

- per function: crapper's complexity, coverage % and CRAP (4 places);
- per duplicate pair: dryer's Jaccard score (12 places) at the same threshold,
  `min-lines` and `min-nodes`;
- per mutation site: mutator's sites (file, namespace, form, byte span,
  original, replacement) and outcomes (killed, survived, uncovered).

`harness/cmd/oracle` checks them case by case (`harness/oracle.txt`) against
values recorded from upstream (`harness/values/`); `harness/README.md` has
the details. A value that differs on purpose (an upstream bug we fix, or
coverage collected differently by design) is listed in
`harness/oracle-deviations.txt` and explained in `DEVIATIONS.md` (11 cases), as are the
parser differences that change values. When a value is in doubt, run upstream
(`harness/run.sh live`) and match it. coderefinery's additions (React
operators, React split rows, footprints, refine) have no upstream value and
are tested by their own unit and e2e tests.

The trees the metrics walk are the reason the values can match: all three
upstream tools walk tree-sitter CSTs, and coderefinery has one hand-written
parser per language that emits a tree with the **tree-sitter shape** of the
pinned grammar (tree-sitter 0.26.0, tree-sitter-language-pack 1.23.1): same
node type names, named/anonymous flag, field names, byte offsets, row/column
points and nesting. crap's readers, dry's normalizer and mutate's site rules
are then 1:1 ports of the Python logic over that tree. Parser parity is
proven differentially (`tools/treediff`, see `PARSERS.md`).

## Packages

| package | role |
|---|---|
| `cmd/coderefinery` | entry point: usage, `update`, `version`, the hidden `__go-exec` (the Go footprint wrapper's callback), `__peak` (the Rust footprint runner's, each test's peak memory) and `__update-check`; every other command goes to `internal/cli`. `mutator.go` wires `internal/mutate` into `measure` |
| `internal/cli` | the command surface (design-cli §2): global flags anywhere on the line (`--store` too), one flag parser, the exit-code table, the gitignore warning, and the `measure`, `assay`, `refine`, `history`, `decide`, `store`, `export` commands |
| `internal/config` | `.coderefinery/config.json` (§2.8): every key with its default, `DisallowUnknownFields` decoding, `--set key=value`, validation; precedence defaults < file < `--set` |
| `internal/runner` | the test command of a call (design-monorepo §5): `Recognise` strips the launcher prefixes and names the runner, `Invocation` (the command and where its run writes), `Contract` (the env contract of an opaque command). No internal imports; how a family is wrapped lives in `internal/measure` |
| `internal/measure` | `coderefinery measure` (§2.2): one `Call` (project, suite, command; `call.go`, `callhash.go`), the family plans (`family.go`: runner name to plan, the opaque plan) and the plan contract (`Plan`, package comment in `plan.go`), one `plan_<lang>.go` / `wrap_<lang>.go` per runner family (Python, Go, JS/TS, Java, Rust, Clojure), running steps (`exec.go`), the snapshot key and input hashes, writing results / coverage / footprints per suite (`write.go`), reuse, `--fresh`, `--plan`, `--repeat`, `--renders` (`renders.go`), `--affected` (`affected.go`, `impact.go`: selection applied through `Plan.Select`, per language in `select.go`; carried rows merged before the store write), `--gate` and `--record` wiring, the `Mutator` seam, the text and JSON reports |
| `internal/testrun` | the runner plans `measure` adapts for Go, JS/TS, Java and Rust: the wrapped command with its JUnit reporter, repo-wide coverage report and footprint collector, removal of stale reports (`ModulePlan`), Rust workspace roots |
| `internal/testplan` | how a source file's tests run (upstream mutator's `runner.py` test plan): command and working directory; the mutants engine uses it, measure reuses its markers and cwd rules. `selectors.go`: the runner arguments that narrow a run to some test ids (`go -run`, Jest/Vitest files, Surefire `-Dtest`, nextest `-E`), shared by mutant narrowing and `--affected` |
| `internal/testresult` | JUnit XML (pytest, Vitest, jest-junit, Mocha, Surefire, Gradle, nextest, Kaocha, test2junit) and `go test -json` parsed into one `Run` of `Case`s with canonical, tool-stable test ids (`docs/design-tests.md` §1), each case's captured stdout and stderr and the output no case owns |
| `internal/logged` | logged errors (design-cli §2.4): captured output split into messages, classified (error, warning, swallowed), signed (numbers, paths, hex, timestamps stripped), located (the first project frame or file:line the output names) and folded per (test, kind, signature) with caps; the runners' own reports (Vitest's unhandled errors, Jest's open handles, Node warnings, nextest leaks). Stdlib only, imports nothing internal |
| `internal/coverage` | upstream crapper's `coverage.py`: LCOV, Go profile, JaCoCo, Cloverage, Istanbul and llvm-cov readers, report-key matching (`SelectKey`, `NormalizePath`), per-function percent (`Bundle`); measure parses reports once and assay rebuilds a bundle from the union of the stored layers |
| `internal/footprint` | per-test footprints (`docs/design-footprints.md`): the `Doc` every collector builds (Python plugin + helper, Go `-exec` wrapper and `GoExec`, Jest/Vitest hooks, the Java listener, the Rust runner), the arm index (`Arms`), and the analysis refine runs (re-tested dependency, only guard, same path, same assertion) |
| `internal/branch` | maps tool branch data (arcs, Istanbul arms, Go blocks, llvm regions and branches, JaCoCo probes) onto the branch-point arms crap counts (`crap.BranchPoints`), and the arm texts refine prints |
| `internal/mutate` | the mutants engine of `measure --mutants` (§2.2, §3.5, §3.7): mutator's site rules (tree rules, Clojure reader, React operators in `react_sites.go` on files with JSX or a `react` import, unless `mutants.react` is false), function digests and carried outcomes (`--mutants=changed`), a canary run per test command in an unmutated worker, narrowing the call's own command to the tests whose footprint covers a site (`testplan`'s selectors; survivors confirmed with the full suite unless `mutants.confirm-survivors` is false; Mocha never narrowed), kill attribution from the JUnit report (`attribute.go`), workers under `.coderefinery/work/workers/<n>` (`workdir.go`: copies, dependency dirs linked, `.coderefinery` never mirrored), each run's timeout and memory limit (`memguard.go`; a narrowed run's sized from its tests' stored durations and peaks, `limits.go`). One store transaction per call after the last test. End-to-end tests in `internal/mutate/e2e` |
| `internal/assay` | `coderefinery assay` (§2.3): sections `crap`, `dry`, `jsx`, `react`; coverage read from the store as the union of every suite's layer (`coverage.go`), React split rows (`react.split`), findings, text and JSON |
| `internal/refine` | `coderefinery refine` (§2.4): sections `gaps`, `kills`, `footprints`, `dups`, `levels`; fuzz seeds folded per target, worker-unstable tests left out of the math, findings, text and JSON |
| `internal/testreport` | the kill-matrix analysis refine runs: unique kills, greedy covering set, shadowed and zero-kill tests, test levels |
| `internal/crap` | crapper: complexity readers per language (`lang_<lang>.go`, `crap.Readers`), branch points with their arms (`branchpoints.go`), file selection, `Score`, `RoundMetric` |
| `internal/dry` | dryer: selection, per-language candidates, normalization, fingerprints, Jaccard pairing (`FindDuplicates`), the Clojure reader, duplicate JSX (`jsx.go`) |
| `internal/react` | React function components and custom hooks (`docs/design-react.md`): units, hook callbacks and handlers as their own CRAP entries, render/logic complexity, props (with type resolution), hooks and render-cost metrics, limits; the render profiler (DevTools hook, generated Vitest/Jest setup) and the join of its output to units |
| `internal/report` | the shared presentation layer (§2.5, §2.7): the `--json` envelope (`Doc`), text tables and sections, the not-judged model, the exit-code mapping |
| `internal/findings` | the one finding model (§4): `Finding`, line-number-free `Key` per kind, `Kind` (layer, gate or advice), 8-hex `Short`, `Classify` for the ratchet; stdlib-only, imports nothing internal |
| `internal/store` | the store (§3; `internal/store/README.md`): open, migrate, atomic runs, typed writers and readers per layer, bitsets and `bits_*` functions, R*Tree spans, findings, text-first history and decisions, FTS5, GC, export copies, `ClearWork`. The only importer of `database/sql` and the driver (`imports_test.go`) |
| `internal/decisions` | the decision state every gate reads (§4.2): the last event per key, `accepted` / `expired` (the day after `--expires`) / `revoked`, `Apply` (marks findings accepted), `Stale`, and the validated `Accept` / `Revoke` writers |
| `internal/change` | the change set of a diff (§4.4 step 2): `git diff -M -U0` hunks plus untracked files, renames, deletions, `File.Touches` and the base→head line map `File.MapLine` / `MapSpan`, `MergeBase`; read by the gate ratchet and by `--affected` |
| `internal/impact` | `measure --base REF --affected` (design-monorepo §10): `Locate` the baseline snapshot in the store (merge-base of HEAD and REF), `Select` the tests of the call's suite a change can affect (footprints touching a changed function via `TestsTouching`, new or changed test files, tests without footprints, an anchor test when only coverage is needed; the whole suite for `impact.full-run-on`, data files, test helpers, or a baseline without footprints), `Carry` every other test's results, footprints, targets and coverage onto the head (renames, `File.MapLine`, units matched by structure, JaCoCo probes also by their index in the class; JaCoCo method counters only when exact), else `Unresolved` and the suite runs whole |
| `internal/gate` | the gates (design-monorepo §11.3, design-cli §4.5): the finding ratchet against the baseline (`classify.go`: new, newly judged, deferred, worsened, fixed, improved), the `gates.*` rules (`rules.go`), `Judge` for one call (`judge.go`), `JudgeUnion` over every suite of a snapshot (`union.go`), the gates block (`text.go`) |
| `internal/merge` | `coderefinery store merge` (design-monorepo §11.3): union the head snapshots of parallel jobs' stores (or bundles) of one commit, newest run wins per (project, suite), `--gate` through `gate.JudgeUnion`; writes no history |
| `internal/history` | the history lines (§4.1), written only by `measure --record`: measure's totals from the stored runs, assay's and refine's over-threshold counts per judged kind (`Counts`, `TotalKey`), `Judged` (what a snapshot's latest assay and refine judged), `Fold` (one row per snapshot) and the `history` table, trend and series; the base branch's newest line is `no-drop`'s fallback |
| `internal/export` | `coderefinery export` (§2.6): the snapshot as JSON, `--sqlite` (`VACUUM INTO`), `--bundle` (file or HTTP PUT) |
| `internal/selfupdate` | `coderefinery update` and the passive update notice: release format (`latest.json`, `SHA256SUMS`, ed25519 `SHA256SUMS.sig`, built-in public key), download + verify + atomic replace, the 24 h cached check run by a detached `coderefinery __update-check` (only on a terminal, never under `CI`); release side in `tools/release`, layout in `docs/release.md` |
| `internal/discover` | upstream crapper's `discover.py`: languages, test-file rules, the source walk, `Resolve` (pathlib), `git status` / merge-base changed files, `Select` (paths and filters) |
| `internal/model` | crapper's `Function` and `Entry` |
| `internal/source` | `Path.read_text(errors="replace")`: CPython-exact UTF-8 replace decoding + universal newlines |
| `internal/pyfmt` | Python float semantics the values depend on: `Round` (`round(x, n)`), `Repr` |
| `internal/syntax` | the shared `Node`/`Tree` types, walkers, `Dump` (parity format), `SExp`, builders (`Leaf`, `Inner`, `Build`, `SetField`, `Finish`), extra placement shared by the parsers |
| `internal/lang` | registry: grammar name -> parser; `GrammarFor(path)` |
| `internal/lang/{python,golang,java,rust,typescript}` | hand-written parsers emitting the tree-sitter shape (`PARSERS.md`) |
| `internal/treediff` | oracle runner + dump comparison for parser parity; `Parity`, the body of every parser's `TestParityWithTreeSitter` |
| `internal/testutil` | stdlib-only test helpers (`WriteFile`, `ReadFile`, `Git`, `InitRepo`) |
| `tools/oracle/oracle.py` | upstream tree-sitter dumper (run with an upstream venv python) |
| `tools/treediff` | CLI over `internal/treediff` |
| `tools/dryoracle` | dryer parity per candidate: `dryer_oracle.py` (upstream dryer venv) vs `internal/dry` on spans, node counts and printed normalized forms |
| `tools/release` | builds and signs release manifests (`docs/release.md`) |
| `harness/` | the value oracle (`harness/README.md`); its own stdlib-only module |

Dependency direction (`go list`; arrows point at what a package imports):

```
cmd/coderefinery -> cli, measure, mutate, footprint, store, selfupdate
cli     -> assay, refine, export, measure, merge, gate, history, decisions, config, report, store
merge   -> gate, assay, measure, impact, export, config, report, store
gate    -> assay, refine, history, change, decisions, crap, findings, config, report, store, ...
assay   -> measure, crap, dry, react, coverage, footprint, findings, report, store, ...
refine  -> assay, measure, footprint, testreport, branch, dry, findings, report, store, ...
export  -> measure, report, store
measure -> runner, impact, change, history, testrun, testplan, testresult, logged, footprint, coverage, crap, react, config, report, store
impact  -> change, crap, footprint, store
mutate  -> testrun, testplan, testresult, coverage, crap, lang, store
testrun -> runner, footprint, react, testplan, testresult
history, decisions -> findings, store;  runner, change -> nothing internal
footprint -> crap, branch, coverage, dry, lang, testresult
crap -> branch, coverage, lang -> syntax;  dry, react -> lang;  coverage -> discover, model, pyfmt, source
report -> findings, store;  store -> findings;  testreport -> testresult
```

`measure` runs the mutation engine only through the seam `cmd` fills in
`measure.Options.Mutator` (it imports `mutate` just for the Python worker
environment helpers of `family.go`). `findings`, `testresult`, `logged`, `branch`, `discover`,
`config` and `model` import nothing internal; `coverage` never imports `crap`.

## The Node contract

```go
// internal/syntax
type Point struct{ Row, Column int }          // 0-based, Column in BYTES
type Node struct {
    Type       string   // node.type: "identifier", "if", "+", "ERROR"
    Named      bool     // node.is_named
    Missing    bool     // node.is_missing
    Extra      bool     // node.is_extra (comments, line continuations)
    Field      string   // field name in the parent ("" = none)
    StartByte, EndByte int
    StartPoint, EndPoint Point
    Parent     *Node
    Children   []*Node  // node.children: ALL children incl. anonymous and extras
}
type Tree struct{ Root *Node; Source []byte; Language string }

// internal/lang
type ParseFunc func(src []byte) (*syntax.Node, error)
func Parse(grammar string, src []byte) (*syntax.Tree, error)
func ParseText(grammar, text string) (*syntax.Tree, error)
func GrammarFor(path string) string   // python go java rust tsx javascript typescript
func Supported(grammar string) bool
```

Accessors mirror py-tree-sitter: `ChildCount`, `Child(i)`, `NamedChildren`,
`ChildByFieldName`, `ChildrenByFieldName`, `ChildOfType(types...)` (upstream
`child_of_type`), `Text(src)`, `StartLine`/`EndLine` (upstream `start_line` /
`end_line`, including the column-0 rule), `Descendants` (upstream
`descendants`, iterative preorder), `Walk` (preorder with subtree skipping),
`Ancestors`, `NextSibling`, `PrevSibling`, `HasError`.

Rules every parser must honour:
- Input is the output of `source.Read`/`source.Text` re-encoded as UTF-8; all
  offsets refer to it. Rows split on `\n` only.
- Every node's span is `[first child start, last child end)` except where the
  grammar says otherwise (Python's `module` ends at EOF and starts at its first
  child; an empty module is `[len,len)`).
- Extras sit where tree-sitter puts them: strictly between two (non-extra)
  children of the deepest enclosing node, counting the grammar's hidden
  tokens (Python NEWLINE/INDENT/DEDENT) as children. See
  `internal/lang/python/extras.go`.
- Walks must be iterative (or deep-stack safe): the corpora include 1200-term
  expressions.
- Parsers return an error for input they cannot handle. They do not emulate
  tree-sitter ERROR recovery (yet). Tools treat a parse error as "no
  functions/candidates/sites in this file" (DEVIATIONS.md A2).

Builders: parsers set only type/flags/field/byte spans (`syntax.Leaf`,
`syntax.Inner` fits a parent to its children), then call `syntax.Finish(root,
src)` once, which sets every `Parent` and derives every `Point`.

## How to add a language

1. Create `internal/lang/<grammar>/` exposing `func Parse(src []byte) (*syntax.Node, error)`.
2. Register it in `internal/lang/lang.go` (`registry`).
3. Build a corpus under `testdata/<grammar>/` and reach `treediff` parity
   (`go run ./tools/treediff testdata/<grammar> fixtures/<lang>`). Use the
   node inventory in `PARSERS.md` to prioritise: what the tools read must be
   exact first; dryer needs the full named structure.
4. Add a parity test like `internal/lang/python/parity_test.go` (one `treediff.Parity` call listing the corpora).
5. Write the metric readers over the tree: e.g. `internal/crap/lang_<lang>.go`
   registered in `crap.Readers` (signature `func(source, path, projectRoot string) ([]model.Function, error)`).
6. To measure its tests, teach `internal/runner` to recognise its runner and
   add a family plan in `internal/measure` (`plan_<lang>.go`, registered in
   `families` in `family.go`; the plan contract is the package comment of
   `plan.go`, `plan_python.go` is the reference). Until then a call with that
   runner is opaque: it runs as given under the env contract and yields level 0
   data only.

Go may instead be parsed with `go/parser` + `go/ast` (spec-crapper §4.3
recommends it); then convert to the tree-sitter-go shape if dry/mutate
need the tree, or implement the Go readers on `go/ast` directly.

## How the metrics consume trees

crap's readers, dry's normalizer and mutate's site rules are line-by-line
ports of the upstream Python over `*syntax.Node`.
Example (`internal/crap/lang_python.go` vs upstream `languages/python.py`):
`tree.Root.Descendants` ≙ `descendants(tree.root_node)`, `n.ChildOfType("identifier")`
≙ `child_of_type(node, "identifier")`, `crap.Complexity(n, isBranchPoint, skip)` ≙
`complexity(node, _is_decision, _skip)` (our "branch point" is upstream's
"decision": `decision` is a human's accepted finding here, `internal/decisions`). Keep names and control flow close to
upstream so diffs against the Python stay reviewable.

## Tests

`go test ./...` (`make test`): unit tests per package (many ported from
upstream `tests/*.py`), spec goldens, the parser parity tests (skipped when
the upstream venv is missing), the store's lifecycle and smoke tests, the
mutants engine e2e (`internal/mutate/e2e`) and the command e2e in
`cmd/coderefinery/*_e2e_test.go` (measure calls, mutants, renders, assay, refine, gates and
`store merge` on the fixtures; skipped under `-short` or without a fixture's toolchain). Tests
assert named values (fluent expectations on rows and keys), plus a smoke run of
the binary. The value oracle (`harness/run.sh`; CI's `oracle` job) is the
end-to-end gate against upstream.
