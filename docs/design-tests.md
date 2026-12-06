# design-tests: test results, per-test kills, untested branches

Status: built. Each `coderefinery measure [--project DIR] --suite NAME [--kind K] -- <command>` call runs
one suite's tests once and stores the results, coverage and, with `--mutants`, the kill matrix of that
(project, suite) (`docs/design-monorepo.md` §4); `coderefinery refine` judges the tests from what the
snapshot holds over every suite
(`docs/design-cli.md` §2.2, §2.4). This doc holds the parts they share: the test-result model and its
canonical ids (§1), the per-language plans (§2), how a kill is credited to tests (§3), the kill-matrix
analysis (§4), where it all lives in the store (§5), untested branch arms (§6) and duplicated tests
(§7). Per-test footprints: `docs/design-footprints.md`. `coderefinery` never installs anything; when
something is missing it prints one line naming what to install (exit 2).

## 1. Data model: `internal/testresult`

```go
package testresult

type Status string
const (Pass Status = "pass"; Fail Status = "fail"; Skip Status = "skip"; Error Status = "error")

type Case struct {
    ID       string   // canonical id, §1.1. Stable across runs and tools; the kill-matrix join key
    Locator  string   // repo-relative POSIX test file; else the tool's container (Go import path, nextest binary id, FQCN)
    File     string   // repo-relative POSIX test file, "" when it cannot be resolved
    Suite    []string // class / describe path, outermost first
    Name     string   // leaf name incl. parameters: "test_rate[gold]", "TestX/sub"
    Base     string   // ID with the trailing parameter or subtest part removed (== ID if there is none)
    Parent   bool     // Go: a test with subtests. Its status is derived from the subtests and never credited with a kill
    Status   Status
    Duration float64  // seconds, 0 when absent
    Failure  string   // <failure>/<error> message + text, or the test's go output; trimmed, capped at 4 KiB
}

type Run struct {
    Tool        string // pytest|vitest|jest|mocha|surefire|gradle|nextest|kaocha|test2junit|go|junit
    Cases       []Case // sorted by ID. Duplicate IDs merge: error>fail>pass>skip, durations summed
    BuildFailed bool   // a collection/compile/package failure that is not tied to a case
}

func Load(path, root, toolHint string) (*Run, error) // file or dir (Surefire dirs); sniffs '<' JUnit, '{' go -json
func ParseJUnit(r io.Reader, root, toolHint string) (*Run, error)
func ParseGoJSON(r io.Reader, root string) (*Run, error) // ignores non-JSON lines (runner output is merged)
func Merge(runs ...*Run) *Run
func (r *Run) Failing() []string                         // IDs with fail|error and !Parent, sorted
func (r *Run) Rebase(prefix string)                      // module-relative ids -> repo-relative
```

JUnit status: a `<failure>` child is fail, `<error>` is error, `<skipped>` is skip, anything else is pass.
Duration comes from `time`. `toolHint` (the plan knows which tool it ran) beats sniffing the root
element name (`pytest`, `vitest tests`, `jest tests`, `Mocha Tests`, `nextest-run`, Surefire schema).
Go: the last `pass|fail|skip` action per (Package, Test) wins. A `fail` event with a Package but no Test,
or `[build failed]`, sets BuildFailed.

### 1.1 Canonical IDs: `ID = Locator + "::" + join(Suite, "::") + "::" + Name` (empty parts dropped)

| tool | Locator / Suite / Name from | Base strips |
|---|---|---|
| pytest (`-o junit_family=xunit1`) | `file` attr; classname minus the module's dotted path; `name`. The ID equals pytest's node id | trailing `[...]` |
| Vitest junit | classname (the file path, relative to the package → made relative to the repo); `name` split on ` > ` | none (`each` titles differ) |
| jest-junit (`JEST_JUNIT_ADD_FILE_ATTRIBUTE=true`) | `file` attr; ancestor describe titles; title | none |
| mocha-junit-reporter | testsuite `file` attr; suite titles; `name` | none |
| Surefire / Gradle | the FQCN resolved to `src/test/{java,kotlin}/<pkg>/<Outer>.java` (else the first lexical match of `**/<Outer>.java` outside target/build, else the FQCN); `Outer$Inner` gives Suite `[Outer, Inner]`; name without `()` | trailing `[n]` or `(...)[n]` |
| cargo nextest | the binary id (`crate`, `crate::bin/x`, `crate::tests_file`), and the file when it is a `tests/<x>.rs` binary; name = test path | rstest `::case_\d+.*` |
| Kaocha / test2junit | the ns resolved to a file under the test paths (`-`→`_`); var name | none |
| `go test -json` | the package import path (File is resolved by grepping the package's `_test.go` files for `func TestX(`); Name = `TestX/sub/...` | everything from the first `/` |

measure writes ids relative to the repo root (`Rebase` adds the module dir), so ids from different
modules never collide.

## 2. measure's per-language plans

**Since the monorepo phases** (design-monorepo §4–§5, R1) measure picks no module and no command: each
call names its project and passes its test command after `--`, and measure recognises the runner and
appends what the table below lists (reporter, coverage, footprint hook, selection) to the caller's
arguments (`internal/measure/wrap_*.go`). Coverage is repo-wide (every source file the suite executes).
The "command" column below is the default command each language ran before (a call that passes it gets
the same flags); the missing-tool behaviour holds, but the hints are Phase 1's texts: the current ones never
say `pass --test-command` (the skill's language references quote them). An unrecognised command gets the env
contract instead (`$CODEREFINERY_RESULTS`, `$CODEREFINERY_COVERAGE_DIR`). The rest of this section is as
built in Phase 1.

`coderefinery measure` ran each module once with a JUnit reporter (Go: `-json`) and branch coverage
(`internal/measure`, one `plan_<lang>.go` per language; Go, JS/TS, Java and Rust build their commands
in `internal/testrun`). The module of a source file was the nearest dir holding the language's marker
(JS/TS: the nearest `package.json`, a file with none is listed as not measured; Rust: the cargo
workspace). Every output goes under `.coderefinery/work/raw/<lang>/<project slug>/<suite>/` (R, D, C, CD below),
cleared at the start of each measure and, unless `--keep-raw`, at its end. Reports a tool insists on
writing elsewhere (`target/surefire-reports`, nextest's `junit.xml`, JaCoCo's report) are copied in
after the run; stale copies of them are removed before it, so a deleted test never comes back.

Flags that change the run: `--no-coverage` (results only), `--repeat N` (run N times; a test whose
status differs between runs is stored as flaky), `--per-test` (the footprint collectors,
`docs/design-footprints.md`), `--mutants` (§3), `--kind unit|integration|e2e` (§4). An unrecognised
command after `--` (no shell) must write JUnit XML or `go test -json` to `$CODEREFINERY_RESULTS` and may
write `coverage.json`, `coverage.out` or `lcov.info` to `$CODEREFINERY_COVERAGE_DIR` (the removed
`--test-command` and `measure.test-command` had this contract). A failing test, a build failure or a
runner that wrote no results exits 2; the call's data is still stored.

### 2.1 Per language

| lang | command (cwd = module dir) | reporter, how it is enabled | missing → one-line hint (exit 2) | coverage → granularity | mutant command (§3) | approximate / unsupported |
|---|---|---|---|---|---|---|
| Python (pytest) | with pytest-cov: `<py> -m pytest --cov=<root>... --cov-branch [--cov-context=test] --cov-report= --junitxml=R -o junit_family=xunit1 --maxfail=0 --ignore=<root>/.coderefinery`, env `COVERAGE_FILE=D` (one `--cov` per source root; `--cov-context=test` only with coverage.py ≥ 5.0 and pytest-cov ≥ 2.8). Without it: `<py> -m coverage run --branch [--source=S] -m pytest <same reporter>`. Then `coverage json --show-contexts -o C.json` (before coverage.py 6.3 the `coverage` commands get `COVERAGE_FILE=D` instead of `--data-file=D`: docs/design-footprints.md §6) | built in. `--maxfail=0` cancels an `-x` in addopts | `cannot run <py>: install Python 3 or create the project's .venv`; `pytest is not installed for <py>: run <py> -m pip install pytest`; `coverage is not installed for <py>: run <py> -m pip install coverage` | coverage.py JSON arcs → **branch** (statement-level `if/elif/for/while/match` arcs; no arcs for `try/except`, `with`, short-circuit `and/or`, ternaries or comprehension `if`s: docs/research/coverage-python.md §4). coverage.py < 5.0 has no `coverage json`: plain pytest, results stored, coverage missing with `run <py> -m pip install -U coverage pytest-cov` (assay: not judged; exit 0) | `<py> -m pytest <reporter> --ignore=… <node ids>`, narrowed to the covering tests | `unittest discover` projects: `unittest has no JUnit reporter: install pytest (it runs unittest suites) or pass --test-command` |
| Go | `go test -json -count=1 -covermode=count -coverprofile=C.out ./...`; stdout → R.json | `-json` (stdlib) | `go is not installed: install Go or pass --test-command` | coverprofile blocks → **block**, never called branch; profile keys (import paths) map to files through `go.mod` | `go test -json -count=1 -run '^(TestA\|TestB)$' <their packages>`, else `./...`: the module's packages, narrowed to the covering top-level tests | subtests are separate cases; a parent with failed subtests is not credited |
| TS/JS Vitest | `npm test -- --reporter=default --reporter=junit --outputFile.junit=R --coverage --coverage.reporter=json --coverage.reporter=lcov --coverage.reportsDirectory=CD --coverage.reportOnFailure=true [--coverage.experimentalAstAwareRemapping=true] --exclude=.coderefinery/**`, env `CI=true` (AST-aware remapping from Vitest 3.2) | built-in junit reporter | `install the Vitest coverage provider: npm i -D @vitest/coverage-v8@<vitest version>` | `coverage-final.json` branchMap → **branch** (arm-precise: if, cond-expr, binary-expr operands, switch cases, default args) | `npm test -- <test files> <reporter>`, narrowed to the covering tests' files | only when `scripts.test`'s first token is `vitest`/`jest`/`mocha` (or `node --test`, below); any other script: `cannot add a JUnit reporter to npm test ("<script>"): pass --test-command` |
| TS/JS Jest | `npm test -- --ci --reporters=default --reporters=<jest-junit wrapper> --coverage --coverageReporters=json --coverageReporters=lcov --coverageDirectory=CD --testPathIgnorePatterns=…`, env `JEST_JUNIT_OUTPUT_FILE=R JEST_JUNIT_ADD_FILE_ATTRIBUTE=true` and the classname/title templates; the ignore patterns are the project's (`jest --showConfig`) plus `<rootDir>/\.coderefinery/` | jest-junit, through a generated wrapper that keeps titles holding `$'`/`$&` | `install jest-junit: npm i -D jest-junit` | same JSON → **branch** | as Vitest (file paths as escaped regexps) | as above |
| TS/JS Mocha | `npx --no-install c8 --reporter=json --reporter=lcov --reports-dir=CD npm test -- --reporter mocha-junit-reporter --reporter-options mochaFile=R,… --ignore=.coderefinery/**` | mocha-junit-reporter | `install mocha-junit-reporter: npm i -D mocha-junit-reporter`; `install c8: npm i -D c8` | c8 JSON → **branch** | `npm test -- <reporter>`: the whole suite, never narrowed (Mocha adds positional files to its configured spec instead of replacing it) | no per-test collector |
| TS/JS node:test | the script's `node … --test …` with `--test-reporter=junit --test-reporter-destination=R --test-reporter=spec --test-reporter-destination=stderr` and, with coverage, `--experimental-test-coverage --test-reporter=lcov` | built in | a script holding shell operators: the `cannot add a JUnit reporter` hint | LCOV → **line** (node reports V8 ranges, not arms: branch counts per line) | the script with the junit reporter: the full suite | no per-test collector |
| Java Maven | `mvn -q org.jacoco:jacoco-maven-plugin:0.8.12:prepare-agent test org.jacoco:jacoco-maven-plugin:0.8.12:report -Dmaven.test.failure.ignore=true -Dsurefire.skipAfterFailureCount=0`; `target/surefire-reports/TEST-*.xml` → R/ and `target/site/jacoco/jacoco.xml` → C.xml. A project that binds JaCoCo's `prepare-agent` itself keeps its agent (no second one; design-cli §6 bug 3) | Surefire always writes XML | `mvn is not installed: install Maven or pass --test-command` | JaCoCo `<line mb cb>` → **branch-count** (which line and how many arms, not which arm) | `mvn -q test -Dsurefire.skipAfterFailureCount=0 -Djacoco.skip=true`: the full module suite, never narrowed | Gradle: `./gradlew` (else `gradle`) `test jacocoTestReport --continue`, `build/test-results/test/`; without the jacoco plugin: `apply the jacoco plugin to get coverage, or pass --no-coverage`; no per-test collector; mutant command `./gradlew` (else `gradle`) `cleanTest test --continue`, JUnit from `build/test-results/test`, never narrowed |
| Rust | `cargo llvm-cov nextest --no-report --no-fail-fast --config-file N --profile coderefinery`, then `cargo llvm-cov report --json --output-path C.json` and `--lcov --output-path C.lcov`. N (generated under the raw dir) holds `[profile.coderefinery] fail-fast = false` and `[profile.coderefinery.junit] path = "junit.xml"`; the JUnit file is copied to R. The module is the cargo workspace | nextest JUnit | `install cargo-nextest: cargo install cargo-nextest --locked` (and likewise `cargo-llvm-cov`) | llvm-cov JSON regions → **region**; branch outcomes → **branch** in files that have them | `cargo nextest run` with the generated profile and `CARGO_TARGET_DIR=<worker module dir>/target` (a shared target dir would let parallel workers run each other's mutant): the whole workspace, never narrowed | plain `cargo test` has no stable JUnit (`--format junit` is nightly `-Z`). nextest runs no doctests, so a mutant only a doctest kills survives. `--config-file` replaces the project's own `.config/nextest.toml`. tarpaulin has no branch data |
| Clojure (Kaocha) | `clojure -M:test --plugin kaocha.plugin/junit-xml --junit-xml-file R --plugin cloverage --cov-output CD --lcov --no-cov-html --no-cov-summary` (a deps.edn `:test` alias running kaocha.runner; Leiningen with a `kaocha` alias: `lein kaocha …`). Without kaocha-cloverage, a deps.edn `:cov` alias (Cloverage's own main, crapper's old `clj -M:cov --lcov`) runs second: `clojure -M:cov --lcov --no-html --no-summary --output CD` (optional step; note `coverage from a second run`) | kaocha-junit-xml | `only Kaocha (a deps.edn :test alias running kaocha.runner) has a measure plan for Clojure: pass --test-command`; `add lambdaisland/kaocha-junit-xml to the test alias (the JUnit reporter) or pass --test-command`; `add lambdaisland/kaocha-cloverage to the test alias (coverage), or pass --no-coverage`; `clojure is not installed: install it or pass --test-command`; `bb test has no JUnit reporter: …`; `lein test has no JUnit reporter: …` | Cloverage LCOV `DA` → **line** (Cloverage writes no BRDA); SF paths relative to the module dir, an older classpath-relative one matched to the one module file ending in it | the same Kaocha command with the reporter: the full suite, never narrowed | **not run live** (no Clojure toolchain where it was built): the flags follow kaocha-cloverage's `cli-opts` and Cloverage's `args.clj`; plan, readers and the measure → assay path are tested with a stand-in `clojure` (`TestMeasureRunsTheClojurePlanWithAStandInKaocha`). speclj, `bb test` and `clj -M:spec` have no JUnit reporter: `--test-command`. No per-test collector |

R = results path, D = coverage data file, C/CD = coverage outputs.

## 3. Attribution: who kills each mutant (`measure --mutants`)

- Each mutant runs in a worker under `.coderefinery/work/workers/<n>/` (design-cli §3.7), a copy of the
  repository root, with the call's own wrapped command run from the project dir inside it, narrowed by
  the runner's selection flags (an unrecognised command runs whole, with `CODEREFINERY_RESULTS` pointing at
  the worker's report). The mutant-command column above is what the per-language plans ran before the
  calls. The fail-fast overrides are in the commands (`--maxfail=0`, `skipAfterFailureCount=0`, nextest
  `fail-fast=false`).
- A **canary** runs first in an unmutated worker. Its failures are never credited with a kill; a test
  that passes in the real tree but fails in the worker is stored as worker-unstable and refine lists it
  apart (design-cli §6 bug 5).
- Classification: a timeout kills, credited to `<timeout>`; exit 0 survives; failing tests outside the
  canary's failures kill and are the killers; a run with no report or a build failure kills, credited
  to `<build>`. Timeout = `max(--min-timeout, --timeout-factor × baseline)` (defaults 2 s, 10).
- **Narrowing**: with footprints (`--per-test`, or a stored footprints layer) and a runner that can
  select tests, a mutant runs only the tests whose footprint covers its line (more than 200, or none:
  the full suite). A survivor of a narrowed run is re-run with the whole suite, so killed and
  survived equal a full-suite run; only the kill set can be a subset. Config
  `mutants.confirm-survivors: false` keeps a narrowed survivor without that re-run (faster, may
  report a survivor the full suite kills); it is part of the mutants run key. Cost ≈ Σ T(covering tests) +
  survivors × T(suite).
- `--include-uncovered` also runs sites on lines no test covers; otherwise they are stored as
  `uncovered`. `--mutants=changed` (the default) carries killed outcomes of functions whose digest did
  not change (design-cli §3.5); `--mutants=all` runs every site.

## 4. The kill matrix: `refine` kills and levels (`internal/testreport`)

refine reads the snapshot's results and mutants layers (`refine --only kills,levels`), the union over
every suite of the snapshot. Exit **3** when a test kills nothing or is shadowed; **4** when a section
named in `--only` lacks its layer. Only the tests of suites that ran mutants are judged: the tests of a
suite with no mutants run in the snapshot are listed apart (`Tests of suites without mutants`, with the
call that adds them) and the tests of e2e suites under `E2E tests`; neither is ever zero-kill or shadowed
(design-monorepo §13.9). Under `mutants.attribution: own-project-first` a test is credited only with its
own project's mutants (design-monorepo §9.2, §13.11).

```go
package testreport
type Mutant struct {
    ID, File, Namespace, Form, Original, Mutant string
    Start, End int
    Killed     bool
    KilledBy   []string // real test IDs only, sorted
    Sentinel   string   // "", "<build>", "<timeout>"
}
type Matrix struct {
    Tests        []testresult.Case // results ∪ killers; sorted by ID
    Mutants      []Mutant          // sorted by ID
    Kills        map[string][]int  // test ID -> ascending indices into Mutants
    Unattributed map[string]int    // sentinel -> count
    // ... Flaky, Runs (functions executed per test), Stale
}
func (m *Matrix) Fold(rowOf func(c testresult.Case) string) *Matrix // rows: cases fold onto a row id (kills = union)
type Level string // "unit" | "integration" | "api" | "e2e"
type Row struct {
    ID, File      string
    Level         Level
    LevelInferred bool     // decided by fan-out, shown as "unit~"
    Kills, Unique, Fns int // Fns = distinct (namespace, form) among the kills
    Runs          int      // functions executed per footprints; -1 when unknown
    InCover       bool
    ShadowedBy    []string
    Flaky         bool
    Cases         int
    Duration      float64  // +Inf when unknown
}
func Analyze(m *Matrix, durations map[string]float64) []Row
func SameFunction(m *Matrix, rows []Row) []LevelGroup
```

Definitions. **kills** = mutants whose KilledBy contains the test. **unique** = kills that no other row has
(computed at the row granularity: cases by default; parametrized groups with `--group`; Go fuzz seeds
always fold onto their fuzz target). **Cover** = greedy set cover over U = mutants with ≥1 real killer.
Each step picks the row with the most uncovered kills. Ties go to the lower level
(unit<integration<api<e2e), then to the shortest duration, but only over rows it is clearly shorter
than (they take more than 2× as long and more than 50 ms longer; missing = +∞), then the smaller ID
among the rest: durations jitter between runs, so close ones never decide which of two equivalent tests
is shadowed. It stops when
U is covered. Rows with unique>0 are always in the cover. **shadowed by** (rows outside the cover with
kills>0) = the same greedy algorithm run over that row's kills using only cover rows. Up to 2 IDs are
printed, then `+N`. Deleting every shadowed row keeps the killed set. A zero-unique row in the cover is
reported but is not an offender, because the cover needs it. Flaky rows (`measure --repeat`),
worker-unstable, failing and skipped tests are left out of the math and listed apart ("Left out of the
math": fix them, don't delete them). **Type-only** tests (TS/JS cases holding a type assertion, `type t = Expect<…>`,
`expectTypeOf`, `assertType`, tsd's `expectType`/`expectError`, `satisfies`, `// @ts-expect-error`, and no
runtime `expect`/`assert`/`should`) are left out too and listed in their own section: the type
checker judges them, runtime mutants cannot (ts-pattern 2026-11-09: 168 of 177 zero-kill cases). Sentinel kills are counted only in a note. A killer id missing from
the results gets a note `refine: stale test id <id> …` and is dropped.

**Level.** A suite declared with `measure --kind unit|integration|e2e` gives that level to every test of
the suite (shown without `~`; there is no `api` kind, so a mixed suite should not declare one). Without
`--kind`, first match on the test file's lowercased path segments, then its name:
e2e `e2e end2end end-to-end cypress playwright acceptance`, `*.e2e.*`, `*_e2e*` · api `api contract
contracts http rest graphql` (dirs only), `*.api.*`, `test_api_*`, `*_api_test.*` · integration
`integration integration_tests integration-tests it functional`, `*IT.java`, `*ITCase.java`, `*.int.*`,
`*.integration.*`, `test_integration_*`, `*_integration_test.*` (Go keeps integration tests in the package), Rust `<crate>/tests/*.rs` · unit `unit unit_tests unittest`,
`*.unit.*`. Otherwise fan-out: the distinct namespaces among the killed forms, or the functions executed
per footprints when larger. ≤2 gives `unit~`, ≥3 gives `integration~`.

**Same function, different levels** (`levels`, advice): each form killed by rows at ≥2 levels. If the
higher level's kills in that form ⊆ the lower levels' kills: `keep <lower>; <higher> adds no kills
here`. Otherwise: `keep both; <higher> kills N here that <lower> tests miss: push a <lower> test down`.

`--changed`: only rows of tests in changed test files, or that kill a mutant in a changed source file,
are listed. All math still runs over the whole matrix, so unique and cover never depend on the scope.
Findings: `zero-kill:<test id>`, `shadowed:<test id>` (gate), `level:<file>#<ns>/<form>` (advice);
`--json` adds each row (kills, unique, fns, level, in cover, shadowed by, duration) under
`sections.kills.tests`.

## 5. Where it lives: the store

No files of their own: everything is a table of `.coderefinery/coderefinery.db` (schema in
`docs/design-cli.md` §3.4), read by refine and `export --json`.

| data | table | layer |
|---|---|---|
| the cases of a run (§1), flaky marks, worker-unstable tests | `test` | results |
| coverage per file version: executed lines, the unit universe, units taken | `cov` (+ `unit` rows, `cov_method` for JaCoCo methods) | coverage |
| mutants with their outcome, sentinel and whether the run was narrowed | `mutant` | mutants |
| killers per mutant (canonical test ids) | `kill` | mutants |
| findings of refine (`zero-kill`, `shadowed`, `survivor`, `uncovered`, `arm`, `level`, `dup-test`, footprint advice) | `finding`, `not_judged` | – |

Raw reports stay under `.coderefinery/work/raw/` only with `--keep-raw`.

## 6. Untested branches: `refine --only gaps`

**Raw data**: the coverage layer stores, per file, the unit universe the tool reported and the units
the run took (§2.1 granularity column; unit ids are the footprint collectors', design-footprints §3).
Go blocks keyed by repo path through `go.mod`; Rust regions and branch outcomes
(`coverage.ReadLlvmUnits`); Istanbul arms; coverage.py arcs; JaCoCo branch counts per line.

**Branch points** (`internal/crap/branchpoints.go`; upstream calls them decisions): the same nodes the complexity predicates count, with
their arms.
```go
type Arm struct{ Label, Text string; StartLine, StartColumn, EndLine, EndColumn int } // "true" "false" "body" "exit" "case <n>" "default" "no match" "handler" "error" "operand <n>"
type Point struct{ Path string; Line, Column, EndLine int; Kind, Header string; Arms []Arm; ReachLine, ReachColumn int } // branch.Point = crap.BranchPoint
func BranchPoints(source, path, projectRoot string) ([]BranchPoint, error) // per-language, preorder; Clojure via its scanner (form lines)
```
**Mapping** (`internal/branch`, used by `internal/footprint`'s index):
- An arc (from, to) belongs to the decision on line `from`, and to the arm whose span contains `to`.
  Otherwise it is the `false`/`exit` arm (`ArcArm`).
- An Istanbul entry belongs to the decision on its line, ties broken by column. The arm is its index
  (`IstanbulArm`).
- A Go block or Rust region belongs to the innermost decision arm that contains its start (`BlockArm`).
- An llvm branch outcome belongs to the condition or operand on its position (`LlvmArm`).
- A JaCoCo branch count lands on the decision of its line, arm `counted`: the tool says how many of
  the line's branches ran, never which. refine prints one row per such decision.
- Only arms of **executed** decisions are reported (another arm of the decision ran). A decision on a
  never-executed line is plain uncovered code: CRAP and uncovered mutants already show it.
- Text per granularity (block and region are never called a branch):
  branch → `true arm never taken`, `body never entered`, `exit never taken`, `case 2 never matched`,
  `operand 2 (b) never evaluated` · branch-count → `if (items.size() == 0) · 1 of 2 branches never
  taken` · block → `block 13-15 never executed` · region → `region 13:5-15:6 never executed`.
- `Header` = the decision's first line up to `:`/`{`, trimmed, at most 60 runes, then `…`.

The gaps table lists survivors first (gate), then uncovered mutants and untested arms (advice):
```
Gaps: 1 survivor, 0 uncovered, 2 untested arms (go block, python branch)
ID        Where                  Function                          Gap
…         billing/pricing.py:16  billing.pricing/price             survived: >= -> >
…         billing/pricing.py:16  billing.pricing/price             if total <= 0 · true arm never taken
…         calc/calc.go:12        calc/Abs                          if x > 0 · block 13-15 never executed
```
Keys: `survivor:`/`uncovered:<file>#<ns>/<form>#<op>:<original>→<replacement>#<n>` and
`arm:<file>#<function>#<decision>#<arm>#<n>` (design-cli §4.3). A file changed since measure is left
out with a note.

## 7. Duplicated tests: `refine --only dups`

dryer's engine over test files only (`discover.IterFilesWith(roots, keep, includeTests)`: the walk
keeps test directories and test files): both sides are tests as the runner discovers them
(`dry.TestCandidates`), scored as `assay --only dry` scores functions (`thresholds.dry`,
`dry.min-lines`, `dry.min-nodes`). Helpers in a test file are never paired (ripgrep's `tests/json.rs`
`unwrap_*` accessors were 10 of its 13 pairs, 2026-11-09). A test is: Go `TestX`/`FuzzX`/`ExampleX`
functions and methods; Python `test*` defs; Java methods annotated `@Test`, `@ParameterizedTest`,
`@RepeatedTest`, `@TestFactory`, `@TestTemplate`, `@Property`, `@Theory`, or JUnit 3 `test*` methods;
Rust fns with `#[test]`, `#[<crate>::test]`, `#[rstest]`, `#[test_case]` or `#[quickcheck]` (unit
tests in `mod tests` too); TS/JS the function passed to `it`/`test`/`specify` (`.only`, `.each(…)`,
`.concurrent`; `skip`, `todo`, `xit`, `xtest` are not tests), named `<file>#<describe>::…/<title>`;
Clojure `deftest`/`defspec`. Empty bodies and disabled tests
(`@Disabled`, `@Ignore`, `#[ignore]`, pytest/unittest skip) are dropped before pairing. It needs no
store. Each pair is a gate finding `dup-test:<a>|<b>`, the sides named as assay names them
(`<file>#<ns>/<name>`, nested spans `#k`, no line numbers). Action: merge into a parametrized test.

## 8. Owner decisions

1. Exit 3 counts zero-kill tests and **shadowed** tests (zero unique and not in the covering set). A
   zero-unique test that the cover needs is reported but is not an offender.
2. Rows are cases (`test_tier_rate[gold]`) by default; `refine --group` folds them onto their base
   (parametrized groups, `sections.kills.rows` = `"test"`).
3. nextest is acceptable for Rust (no doctests; the generated `--config-file` replaces the project's
   nextest.toml). Plain `cargo test` gets the one-line `install cargo-nextest` hint.
4. `measure --repeat N` is enough for flake detection.
