# Messages: what each one means and what to do

Open this when coderefinery prints a message you do not understand. Find the
message, read the row, do what it says. `<...>` stands for the part that
changes (a file, a number, a flag).

Where messages appear:

- An error is one line on stderr, `coderefinery: <message>`, exit 1. A usage
  error adds `Run "coderefinery <command> --help" for its flags.`
- measure prints notes under its table (and on stderr while it runs), one per
  line: `<project> <suite>: <note>` or `<project> <suite>: <layer>: <note>`.
- assay and refine print `not judged: <reason>` under a section, and notes on
  stderr starting `refine:`.
- A gates block prints one row per gate; a row that could not be judged ends
  `not judged: <reason>`.

Exit codes are in SKILL.md (Quality Gates). Launcher messages (exit 127) and
`coderefinery update` messages are in `install.md`.

## Contents

- Every command
- Config
- measure: usage
- measure: cannot measure (exit 2)
- measure: layer notes
- measure: `--base` and `--affected`
- measure: mutants
- assay and refine
- Gates (`measure --gate`, `store merge --gate`)
- store merge
- decide
- stats
- history and export

## Every command

| message | exit | meaning | do |
|---|---|---|---|
| `unknown command "<name>"` | 1 | Not one of measure, assay, refine, stats, history, decide, store, export, update, version. | Fix the spelling; `coderefinery --help` lists them. |
| `unknown flag --<name>` / `unknown flag -<x>` | 1 | The command has no such flag. Short flags do not exist (only `-h`). | Read `coderefinery <command> --help`. A runner's own flag goes after `--`. |
| `--<flag> takes no value` | 1 | A boolean flag got `=value` (`--fresh=1`). | Drop the value. |
| `--<flag> needs a value` | 1 | The flag was last on the line. | Give the value. |
| `--verbose and --quiet exclude each other` | 1 | Both given. | Keep one. |
| `--store needs a path` | 1 | `--store ""`. | Name the store file, or drop the flag. |
| `--root <path> is not a directory` | 1 | The root does not exist. | Run from the repository root, or fix `--root`. |
| `--<flag> needs an integer ≥ <n>, got "<v>"` | 1 | `--repeat`, `--max-workers`, `--min-memory-mb` (≥ 1), `--top`, `--limit` (≥ 0). | Give a whole number in range. |
| `--<flag> needs a positive number, got "<v>"` | 1 | `--timeout-factor`, `--min-timeout`. | Give a number > 0. |
| `--memory-factor needs a number ≥ 1, got "<v>"` | 1 | | Give a factor ≥ 1. |
| `.coderefinery/coderefinery.db is not git-ignored; add to .gitignore:` and a block | unchanged | A warning: the store would be committed. | Add the block it prints to `.gitignore` (SKILL.md, Quality Gates). |
| `store built by a newer coderefinery (schema <n>, this build reads <m>)` | 1 | An older binary opened a newer store. | Run the newer coderefinery (`install.md`), or point `--store` at another file. |
| `the store was unreadable, moved to <path> and rebuilt` | unchanged | The store file was corrupt; measure started a new one. | Re-run every suite's call: the old runs are gone. |
| `fatal: not a git repository (or any of the parent directories): .git` | 1 | `--changed`, `--base` or a gate outside a git repository. | Run inside the repository. |

## Config

From `.coderefinery/config.json`, `--config FILE`, `--set KEY=VALUE` or
`--gate KEY=VALUE`. The line names the source (`<file>:`, `--set <kv>:`,
`config:`).

| message | exit | meaning | do |
|---|---|---|---|
| `--set <kv>: want key=value` | 1 | No `=`. | `--set thresholds.crap=8`. |
| `--set <kv>: unknown key <key>` / `<file>: unknown key "<key>"` | 1 | Misspelt or not a key. | Fix the name; keys are in SKILL.md and `gates.md`. |
| `<key> was removed: <replacement>` | 1 | A key earlier versions read: `ratchet`, `ratchet.worsened`, `gate`, `gate.require`, `diff`, `diff.base`, `measure.test-command`. | Use the replacement it names (`gates.findings.worsened`, `gates.require`, `measure --base REF --gate`, the command after `--`). |
| `<file>: <key>: want <kind>, got <kind>` | 1 | Wrong JSON type (`"crap": "ten"`). | Use the type it names. |
| `<file>: cannot read: <why>` | 1 | `--config` names a file that cannot be read. | Fix the path. Without `--config` an absent file means defaults. |
| `config: thresholds.crap must be > 0, got <v>` | 1 | | Keep the default 10 unless the project agreed on another. |
| `config: <key> must be in (0, 1], got <v>` | 1 | `thresholds.dry`, `thresholds.jsx`, `refine.own-coverage`, `refine.own-score`, `refine.same-path`. | A fraction, not a percent. |
| `config: <key> must be ≥ 1, got <v>` | 1 | `dry.min-lines`, `dry.min-nodes`, `jsx.min-*`, `store.keep`, `store.max-mb`, `work.max-mb`, `mutants.min-memory-mb`. | |
| `config: mutants.memory-factor must be ≥ 1, got <v>` | 1 | | Default 4: a mutant run may hold 4 × the canary's memory. |
| `config: react.<metric> must be ≥ 0 or null (off), got <v>` | 1 | | `null` turns a metric off (`react.md`). |
| `config: mutants.engine must be "mirrors" or "schemata", got "<v>"` | 1 | Also `projects.<dir>.mutants.engine`. | |
| `config: mutants.attribution must be "complete" or "own-project-first", got "<v>"` | 1 | | `testing.md`, measure --mutants. |
| `config: mutants.canary-repeats must be 0 to 10, got <v>` | 1 | | |
| `config: mutants.timeout-overhead-s must be ≥ 0 or null (measured), got <v>` / `config: mutants.memory-overhead-mb must be ≥ 0 or null (measured), got <v>` | 1 | | `null` (the default) measures the overhead from the canary. |
| `config: projects: "<dir>" must be a clean dir relative to the root` | 1 | Also `gates.projects`. | `apps/web`, not `./apps/web/` or an absolute path. |
| `config: store.path must not be empty` | 1 | | Drop the key for the default. |
| `config: measure.inputs: "<path>" must be relative to the root` | 1 | | |
| `config: gates.<...>.<field> must be a percentage in [0, 100] or null (off), got <v>` | 1 | `min`, `changed-lines` of `coverage` or `mutation`. | |
| `config: gates.<...>.max must be ≥ 0 or null (off), got <v>` / `.tolerance must be ≥ 0` | 1 | | |
| `config: gates.findings.<class> must be "fail" or "warn", got "<v>"` | 1 | | |
| `config: gates.require: unknown layer "<v>" (one of results, coverage, footprints, mutants, renders)` | 1 | | |
| `config: <key>.suites: "<name>" is not a suite name ([a-z0-9][a-z0-9_.-]*)` | 1 | Under `gates.projects.<dir>.suites`. | |
| `--gate <kv>: unknown key gates.<key>` / `--gate: <validation error>` | 1 | A `--gate KEY=VALUE` override; the key is below `gates.` (`--gate coverage.min=80`). | Fix the key or value. |

## measure: usage

| message | exit | meaning | do |
|---|---|---|---|
| `measure needs --suite NAME and the test command after --, e.g. coderefinery measure --suite unit -- npx vitest run (see the skill's Measure section)` | 1 | No `--suite`, or no command after `--`. Nothing is discovered. | Give both (SKILL.md, Picking the calls). |
| `a command after -- needs --suite: measure needs --suite NAME ...` / `--<flag> needs --suite: ...` | 1 | Same, with a command or a call flag. | Add `--suite NAME`. |
| `--suite "<name>" is not a suite name: [a-z0-9][a-z0-9_.-]*` | 1 | Upper case, spaces, a leading dot. | `unit`, `dom`, `integration`. |
| `--project "<dir>" is not a dir under the root` | 1 | Run from elsewhere, or a typo. | Run from the repository root; `--project` is relative to it. |
| `--kind needs unit, integration or e2e, got "<v>"` | 1 | | Leave `--kind` out to infer per file. |
| `--affected needs --base REF` | 1 | | `--base HEAD~1 --affected` (The loop) or `--base origin/<target>`. |
| `--gate needs --base REF: the gates judge the call against the baseline` | 1 | | Add `--base origin/<target>`. |
| `--kind e2e is never mutated: drop --mutants (and --lines)` | 1 | | Mutate a unit or integration suite. Never declare e2e to skip mutants. |
| `--per-test needs coverage: drop --no-coverage` | 1 | | |
| `--mutants with --no-coverage needs --include-uncovered` | 1 | Without coverage every site would be uncovered. | Drop `--no-coverage`. |
| `--mutants=<v>: want changed or all` | 1 | | |
| `--lines needs line numbers, got "<v>"` | 1 | | `--lines 12,13,14`: numbers ≥ 1, comma-separated. |
| `--base <ref>: git merge-base HEAD <ref>: fatal: Not a valid object name <ref>` | 1 | git cannot resolve the ref, or the clone is shallow. | `git fetch origin <target>`; in CI check out with `fetch-depth: 0`. |
| `--mutants --plan: the mutation engine is not wired into measure` | 1 | A development build without mutation. | Use a release build (`install.md`). |

## measure: cannot measure (exit 2)

The call's row says `cannot measure`; the suite was not run. The note names
the fix. coderefinery never installs anything.

| message | meaning | do |
|---|---|---|
| `the command after -- is only assignments: name the test command` | `-- FOO=1` with no program. | `-- FOO=1 npx vitest run`. |
| `<program> is not installed or not on PATH: install it, or check the command after --` | | Install it, or fix the command. |
| `<path> is not found in the project dir: check the command after --` | A relative program path is resolved from `--project`. | Fix the path relative to the project dir. |
| `install the Vitest coverage provider: npm i -D @vitest/coverage-v8@<version>` | | Run it, or pass `--no-coverage`. |
| `install jest-junit: npm i -D jest-junit` / `install mocha-junit-reporter: npm i -D mocha-junit-reporter` / `install c8: npm i -D c8` | | Run it. |
| `pytest is not installed for <py>: ...` / `coverage is not installed for <py>: ...` | | See `python.md`. |
| `install cargo-nextest: ...` / `install cargo-llvm-cov: ...` | | See `rust.md`. |
| `per-test footprints need javac (a JDK): set JAVA_HOME or put javac on PATH` | Maven `--per-test`. | See `java.md`. |
| `add lambdaisland/kaocha-junit-xml to the test alias (the JUnit reporter)` / `add lambdaisland/kaocha-cloverage ...` | | See `clojure.md`. |
| `cannot write the footprint collector: <why>` | The Go wrapper could not be written under `.coderefinery/work/raw/`. | Check that `.coderefinery/` is writable. |

## measure: layer notes

The Layers column shows `results:failed`, `coverage:error`, ... and a note says
why. Exit 2 when results, coverage, mutants or renders is not ok; a footprints
error, or a layer the runner cannot measure (`level 0 data only`), leaves the
exit at 0. Fix a failed layer before you read anything else: assay and refine
cannot judge what was not measured.

| message | exit | meaning | do |
|---|---|---|---|
| `results: <n> failing: <test ids>` | 2 | Tests fail. | Fix them (or the code). |
| `results: the build or collection failed` | 2 | Compile error, import error, a bad pattern. | Run the command yourself and fix it. |
| `results: the runner exited <n> with no failing test: <tail>` | 2 | The runner failed outside any test (setup, a config error). | Read the tail; fix the setup. |
| `results: the runner wrote no results (<file>)` | 2 | No JUnit / `go test -json` written. An opaque command must write JUnit to `$CODEREFINERY_RESULTS`. | Pass the runner itself (`npx vitest run`, not `npm test`), or write the report (SKILL.md, Measure). |
| `coverage: no coverage: the test command wrote no coverage.json, coverage.out, lcov.info, coverage-final.json or JaCoCo XML to $CODEREFINERY_COVERAGE_DIR` | 2 | An opaque command wrote no coverage. | Write one there (`sh -c '...'`), or pass `--no-coverage`. |
| `coverage: no coverage: <why>` | 2 | The runner's report could not be read (`no module path in <dir>/go.mod`, a missing file). | Fix what it names. |
| `coverage: <n> source files the tool never loaded: executable lines from our parser, none hit` | 0 | Files no test imported count at 0 %. | Expected for untested files; test them or leave them. |
| `coverage: <n> reported files no longer exist` | 0 | The report names deleted files. | Nothing. |
| `coverage: ignored by coverage pragmas: <n> lines in <m> files (<file> <n>, ...)` | 0 | `# pragma: no cover`, `istanbul`/`v8`/`c8 ignore` lines are left out. | A pragma on a changed line is a `coverage-ignore` gate finding. Do not add pragmas to pass a gate. |
| `coverage: line coverage only: coverage.py <v> reported no branch arcs (6.5+ with --branch does)` | 0 | | See `python.md`. |
| `coverage: node:test reports V8 ranges, not branch arms: branch counts per line` | 0 | | See `typescript-javascript.md`. |
| `an opaque command has no per-test footprints: level 0 data only` | 0 | `--per-test` on an unrecognised command. | Pass the runner itself to get footprints. |
| `<runner> has no per-test collector ...: level 0 data only` / `no per-test footprints for <runner> yet: level 0 data only` | 0 | mocha, node:test, kaocha, Gradle. | Mutants still run, whole suite per mutant. The language reference says more. |
| `footprints: cannot set up per-test footprints: <why> (level 0 data only)` | 0 | The collector needs something (Vitest's `ast-v8-to-istanbul`, Rust's `llvm-cov`). | Install what `<why>` names (language reference). |
| `footprints: no footprints: <why>` | 0 | The collector ran but read nothing (no pytest contexts, no JaCoCo sessions, the hook wrote nothing). | Language reference, `measure --per-test`. |
| `footprints: no tests ran: nothing is covered` | 0 | The selection or the suite ran no test. | Check the command's filters. |
| `jest covers only files under <dir>: run it from the workspace root with --selectProjects to cover other projects` | 0 | | SKILL.md, Picking the calls. |
| `<project> <suite>: logged in passing tests: <e> errors, <w> warnings, <s> swallowed (<m> messages)` | 0 | What the call's passing tests logged (signatures per kind, every message). | `coderefinery refine --only logs` lists them (SKILL.md, Logged errors). |
| `results: logs: <n> messages past 100 entries per test not stored` | 0 | A test logged more distinct messages than are kept. | Read the test's output; it logs too much. |
| `logs: pytest <v> captures none (6.0+ does)` | 0 | Old pytest: no log capture. | Upgrade pytest to read logged errors. |
| `results: the runner exited 1 with no failing test: ... Errors  1 error ...` (Vitest) | 2 | Vitest failed the run for an unhandled error; `refine --only logs` shows it as `swallowed`. | Fix the rejection or error the test leaves unhandled. |
| `the project binds JaCoCo's prepare-agent: its agent is reused` | 0 | Information. | Nothing. |
| `renders need Vitest or Jest (the suite runs <tool>)` | 2 | `--renders` on another runner. | Drop `--renders` (`react.md`). |
| `the profiled test run failed (exit <n>)` | 2 | The `--renders` run failed. | Fix the tests, or drop `--renders`. |

## measure: `--base` and `--affected`

| message | meaning | do |
|---|---|---|
| `affected: baseline <commit>, <n> changed files` / `... (ancestor of the merge base <commit>)` | The stored snapshot it selects with. | Nothing. |
| `affected: ran <n> of <m> tests (<k> carried from the baseline <commit>)` | The selection. | Nothing. |
| `affected: no snapshot of <commit> or of an ancestor in the store: the suite runs whole` | The store has no baseline (first run, another store). | Correct, only slower. Build the baseline (SKILL.md, The loop). |
| `affected: the suite runs whole: <why>` | A full run instead of a selection: `the baseline has no run of this suite`, `an opaque command is never trimmed`, `the command differs from the baseline run's (a changed command is a new run)`, `<file> changed (a root lockfile or workspace manifest runs every suite whole)`, `--fresh measures it whole`. | Nothing; keep each suite's command the same between runs. |
| `affected: the baseline has per-test footprints of the suite: measuring at --per-test` | The call is raised to `--per-test`. | Nothing. |
| `baseline: no snapshot of <commit> in the store: the other suites are carried by their input hash` | `--base` without a stored base snapshot. | Nothing; gates then use history (`gates.md`, No baseline in the store). |

## measure: mutants

| message | exit | meaning | do |
|---|---|---|---|
| `mutants: <k> killed, <s> survived, <u> uncovered (<r> run, <c> carried)` | 0 | The summary. `carried`: outcomes kept from the last run. | `refine --only gaps`. |
| `<n> test(s) fail in an unmutated worker and are not credited with kills: <ids>` | 0 | Worker-unstable tests (stderr). | Fix them; `testing.md`, Canary. |
| `canary (<key>): every test fails in an unmutated worker` | 2 | The suite cannot run in a copy (absolute paths, files outside the repo). | `testing.md`, Canary. |
| `canary (<key>) wrote no test report: <why>` / `canary (<key>) failed to build or collect:` | 2 | The unmutated copy did not build or run. | Run the command in the project; fix the build. |
| `canary (<key>) outgrew <n> MB, 0.6 x RAM: the unmutated suite alone holds more memory than mutants can safely run with; no mutant ran` | 2 | The unmutated suite's processes (runner, test binaries) held more than 0.6 × RAM. | Narrow the call (fewer test binaries or threads, e.g. nextest `--test-threads`), or run it on a machine with more memory. |
| `memory: <n> worker(s), not <m>: a run may hold <x> MB (...) and the runs share 0.6 x RAM, <y> MB` | 0 | Workers cut so their memory limits fit 0.6 × RAM. | Nothing; `testing.md`, Memory. |
| `coderefinery: memory: <n> MB available, under 10% of RAM: new test runs wait` / `... killed the largest test run (<x> MB) to run it again alone` (stderr) and `memory: available memory fell under 10% of RAM: <k> test run(s) killed and run again alone, new runs waited <w> time(s)` | 0 | The machine ran low on memory; the run protected it. Verdicts are unaffected. | Close other programs or lower `--max-workers`. |
| `<n> worker-unstable test(s) not credited: <ids>` | 0 | As above. | Fix the tests; do not delete them. |
| `<n> flaky test(s) not credited: <ids>` | 0 | They fail on unmutated code at random. | Fix the tests; do not delete them. |
| `<n> test(s) failing before mutation not credited` | 0 | | Fix the failing tests first. |
| `<n> kill(s) not confirmed: the killer passed when its mutant ran again with its killers only` | 0 | A random failure was not counted as a kill. | Nothing; never turn `mutants.confirm-kills` off to win kills. |
| `<n> <timeout> kill(s) not confirmed: the mutant ended when run again with a <s> timeout` | 0 | The first timeout was load, or a per-test timeout too tight for its tests, not the mutant. | On a loaded machine add `--min-timeout 300`. |
| `<n> <memory> kill(s) not confirmed: the run fit the suite's <m> MB limit when run again` | 0 | A per-test memory limit cut a run its tests honestly needed; the suite's limit judged it. | Nothing. Many of them: raise `mutants.memory-overhead-mb`. |
| `limits: per-test for <n> narrowed run(s) (median <t>[, <m> MB]), suite for <k> (no durations); memory: suite for <j> (no per-test peaks); kills at a per-test limit: <a> <timeout> kept (...), <b> <timeout> and <c> <memory> run again with the suite's limits` | 0 | `mutants.limits: per-test` (the default): runs narrowed to a mutant's covering tests got limits sized from those tests. `no durations`: a selected test has no stored duration (the results run lacks it); `no per-test peaks`: the runner runs its tests in one process (only the Go and cargo nextest footprints store peaks). | Nothing. `testing.md`, Limits. |
| `--limits needs per-test or suite, got "<v>"` / `config: mutants.limits must be "per-test" or "suite", got "<v>"` | 1 | A misspelt limits mode. | Use `per-test` (the default) or `suite`. |
| `own-project-first: <n> site(s) other projects' own suites kill in the baseline kept their outcome, not re-run` / `own-project-first: no baseline snapshot (--base REF with a stored snapshot): every site runs` | 0 | `mutants.attribution: own-project-first`. | `testing.md`. |
| `mutants: <m> covered site(s) outside <project> skipped (<dir> <k>, ...): pass --mutants-scope covered to mutate them too` | 0 | `mutants.scope: project` (the default): the call's coverage ran other projects' files, and their sites were left out; `<dir>` is each file's nearest manifest dir. Only for a call without paths. | Nothing, to judge the project's own tests on its own code. Pass `--mutants-scope covered` (or set `projects.<project>.mutants.scope: "covered"`) when this suite is what tests those projects. `testing.md`, Sites. |
| `mutants: <n> sites, <m> outside <project> (<dir> <k>, ...): pass <project> to mutate this project's files only` | 0 | `mutants.scope: covered`: the call's coverage ran other projects' files, so their functions are sites too. Only for a call without paths. | Keep it to judge your tests on them, or pass `<project>` (or `<project>/src`) after the flags, or drop `covered`, to mutate the project's own files. `testing.md`, Sites. |
| `--mutants-scope needs project or covered, got "<value>"` / `config: mutants.scope must be "project" or "covered", got "<value>"` | 1 | A misspelt scope (also `projects.<dir>.mutants.scope`). | Use `project` or `covered`. |
| `schemata: <n> site(s) switched, <m> by fallback; ...` | 0 | `mutants.engine: schemata` summary. | Nothing. |
| `<file>: no coverage for this version; its sites are uncovered` | 2 with a failed coverage layer | No coverage of that file. | Fix the coverage layer first. |

## assay and refine

| message | exit | meaning | do |
|---|---|---|---|
| `--only: unknown section "<v>" (one of crap,dry,jsx,react)` / `--only needs a section: crap,dry,jsx,react` | 1 | assay. | |
| `--only <v>: want gaps,kills,footprints,dups,levels,logs` | 1 | refine. | |
| `--changed and --base exclude each other` | 1 | | Use one. |
| `--base needs a ref` | 1 | `--base ""`. | |
| `not judged: missing <layers>: run coderefinery measure --project DIR --suite NAME [--per-test] [--mutants] -- <command>` | 4 with `--only` or `gates.require`, else unchanged | The section needs layers no stored call has. | Add the flags to every suite's call and run them again. Never read it as clean. |
| `not judged: missing <layer>: <language> <project>: <why>` | as above | measure stored why it could not measure that layer. | Fix what `<why>` names (the measure rows above). |
| `not judged: stale coverage (<n> files changed since measure): run coderefinery measure ...` | as above | Files were edited after measure. | Re-run the calls of the suites that cover them. |
| `CRAP: <n> of <m> functions at CC (no coverage) ≥ <t>` | 3 when n > 0 | No coverage: a function offends at CC ≥ the threshold. | Measure first. |
| `not measured (no suite covers it): <files>; add a measure call for it: coderefinery measure --project DIR --suite NAME -- <command>` | unchanged | Source no stored suite covers. | Add the missing call (SKILL.md, Picking the calls). |
| `Not run by any suite` | unchanged | Test files no stored suite ran. Advice. | Add the call, or tell the user. |
| `lost guard: <op> · killed on the base by <tests>, no test runs this line now` (Gaps, `refine --base REF` or a gate run) | 3 | A mutant the base killed is uncovered now: the change deleted or stopped running the only tests that ran its line. A gate finding (`lost-guard`). | Restore a test that runs the line and kills it (`hint:` under the row says what to assert). Accept it only when the user says the line is guarded on purpose elsewhere: `decide accept <id> --why "<reason>"`. |
| `Logged errors: <n> signatures in passing tests: <e> errors, <s> swallowed, <w> warnings (<m> messages)` and its rows | 3 on an error or swallowed row (a warning only with `gates.findings.logged-warning: fail`) | Passing tests logged them: a stderr line or ERROR log (`error`), a warning or deprecation (`warning`), an unhandled rejection, a caught panic, an exception logged with its stack, a leak (`swallowed`). `(suite)` under Tests: output no single test owns. | Fix the code that logs it; or assert on the log in the test and silence it there; or, with the user's reason, `decide accept <id> --why "<reason>"`. |
| `not judged: stale results (measured before log capture): run coderefinery measure ...` | 4 with `--only logs`, else unchanged | The suites' results were stored by an earlier version, which captured no logs. | Re-run the suites' calls. |
| `refine: logs: <modules> measured before log capture: their tests' logs are not judged (measure them again)` | unchanged | Some suites captured logs, these did not. | Re-run those calls. |
| `refine: reading snapshot <n> (tree <hash>): the working tree was not measured; files changed since are left out` | unchanged | refine read an older snapshot. | Re-run the calls before you act. |
| `refine: <n> files changed since measure: their arms and footprints are left out` | unchanged | | Re-run the calls before you act. |
| `refine: unattributed kills: <n> <timeout>, <m> <build>` (`, <k> <memory>` when there are any) | unchanged | Kills credited to no test. | Not offenders. Many `<build>`: mutants that do not compile; `<memory>`: mutants whose tests outgrew their memory limit (`testing.md`). |
| `refine: stale test id <id> (it kills a mutant but is not in the results): dropped` | unchanged | | Re-run the call with `--mutants=all` on its files. |
| `tested by dependents only: <project> <function> ← <suites>: push a test down into <project>` | unchanged | Only other projects' tests run it. | Write the project's own test. |
| `only covered by e2e (<suites>): add a unit or integration test` | unchanged | | Write that test. |
| `<project> <suite> ran no mutants: coderefinery measure ... --mutants -- <command>` | unchanged | Its tests are listed apart, never judged. | Add `--mutants` to that call. |
| `kills nothing in <project> and runs other projects' code <project> <suite> did not mutate: coderefinery measure ... --mutants --mutants-scope covered -- <command>` | unchanged | `Tests judged only within their project`: its suite mutated its own project only (`mutants.scope: project`), so its kills on the code it runs elsewhere are unknown. Never zero-kill. | Leave it, or run that call when the test is meant to guard the other project. |
| `mutants.scope project: <project> <suite> mutated its own project's files only; ... across projects are judged only when it is measured with --mutants-scope covered` | unchanged | The kills or footprints section of a snapshot whose suite reaches other projects under the default scope. | Nothing, unless you want those findings: then measure that suite with `--mutants-scope covered`. |

## Gates (`measure --gate`, `store merge --gate`)

What each class means and what to do per class is in `gates.md`.

| message | exit | meaning | do |
|---|---|---|---|
| `gates: PASS · <project> <suite> · baseline: store (<ref> <commit>)` | 0 | | Done for this call; with several suites, also `store merge --gate`. |
| `gates: FAIL · ...` | 3 | A metric gate failed or a finding is `New`. | Fix the `New` rows; never lower the gates (SKILL.md, Don't game the gates). |
| `gates: NOT JUDGED · ...` | 4 | A layer `gates.require` lists is missing. | Add it to the calls (`--per-test`, `--mutants`). Never read 4 as a pass. |
| `baseline: store (<ref> <commit>, ancestor of the merge base <commit>)` | | The newest stored ancestor stood in. | Nothing. |
| `baseline: history (store cache missing)` ... `· no history line on <branch>` | | No baseline snapshot in the store. | `gates.md`, No baseline in the store. |
| `<section> (base): the baseline snapshot was never assayed; head findings first-judged: new on changed lines, newly judged elsewhere` / `... never refined; ...` | | assay or refine never ran on the base, so its findings are unknown. | On the base: run `assay` and `refine` after its calls. |
| `<section> (base): no baseline snapshot in the store (store cache missing); head findings first-judged: ...` | | | As above: build the baseline. |
| `require  <layer> not measured by this call  gates.require  NOT JUDGED` / `require  <layer> not stored by any merged suite ...` | 4 | | Add the layer's flag to the calls. |
| `not judged: this call has no <gate> number` | | The call did not measure that layer (no `--mutants` for `mutation`). | Add the flag. |
| `not judged: the baseline snapshot has no <gate> of <project> <suite>` | | The base was measured without that layer. | Re-run the base's call with it. |
| `not judged: no baseline: no history line of <project> <suite> on <branch> (store cache missing)` | | No-drop has nothing to compare. | `gates.md`, No baseline in the store. |
| `pass (every uncovered changed line deferred)` / `pass (no changed executable line)` / `no judged mutant on a changed line` | 0 | Nothing for that gate to count. | Nothing. |
| `deferred  uncovered line <file>:<n>  (covered by <project> <suite> in the baseline)  judged by store merge` | 0 | Another suite covers it. | Run `store merge --gate`; never report a pass before it. |
| `deferred ... killed by <suites>` / `covered by <suites>` | 0 | The merge resolved it. | Nothing. |
| `deferred ... survives every suite: judged by the findings` | | No suite kills it. | Kill the survivor (its finding fails). |
| `deferred ... no suite covers it: judged by changed-lines` | | | Write the test. |
| `coverage-ignore  <n> pragmas on changed lines  <file>:<n>  warn` / `FAIL` | 0 / 3 | An ignore pragma on a changed line. | Remove the pragma; test the code. |
| `base not judged (<section>); in changed code` / `not mutation-tested on the base; on a changed line` | 3 | A `New` row the base never judged, on a line the change touched. | Fix it like any new finding. |
| `lost-guard:<file>#...  killed on the base by <tests>; no test runs this line now` (a `New` row) | 3 | A lost guard: a mutant the base killed, on a line no test runs now. A renamed file keeps it; a deleted file has none. | Restore a test that runs the line and kills it, or (with the user's reason) `decide accept <id> --why "<reason>"`. Never delete more tests to hide it. |
| `deferred  lost guard <id> in <file>:<n>  (covered by <project> <suite> in the baseline)` / `(killed by <project> <suite> in the baseline)  judged by store merge` | 0 | Another suite of the baseline guards the site. | Run `store merge --gate`: it fails while no suite of the union runs the line. |
| `newly shadowed: the test exists on the base` | 0 (warn) | A `Worsened` test. | `gates.md`, What to do per class. |
| `logged-error:<project>#<signature>` / `swallowed:...` (a `New` row) | 3 | A signature the project's passing tests log that the base's did not. | `gates.md`, Logged errors: fix the code that logs it, or assert on the log and silence it, or accept it with the user's reason. |
| `logged-warning:<project>#<signature>` (a `New` row) | 0 (warn; 3 with `gates.findings.logged-warning: fail`) | A new warning in passing tests. | Fix it when the change caused it; otherwise report it. |
| `logs (base): measured before log capture: <project> <suite>; head findings first-judged: ...` | 0 | The baseline's results captured no logs. | Measure the base again with this version. |
| `no merged suite stored <layer>` / `the union has no <gate> number` / `no baseline snapshot in the store: the merge's no-drop needs it (history lines hold one suite's numbers, not the union's)` | | Merge-only `not judged` reasons. | Measure the layer, or build the baseline store. |

## store merge

| message | exit | meaning | do |
|---|---|---|---|
| `store needs a subcommand: store merge STORE... --into STORE` | 1 | | |
| `store merge needs --into STORE` | 1 | | |
| `--gate needs --base REF: the gates judge the union against the baseline` | 1 | | |
| `input <path> is the --into store: --into's head is merged anyway` | 1 | | Name `--into` only once; with one store, give no inputs. |
| `--into <path> does not exist: name the jobs' stores to merge into it` | 1 | No inputs and no `--into` file. | Point `--into` at the store the calls wrote. |
| `store merge: <store> holds no snapshot of the checkout (<commit>): measure into it, or name the jobs' stores` | 1 | | Run the calls into that store first. |
| `store merge: <store> holds no snapshot` | 1 | An empty input. | |
| `store merge: the stores measured different commits: <commit> (<stores>) and ...; merge the jobs of one commit` | 1 | | Merge only one commit's stores. |
| `store merge: the stores measured <commit>, the checkout is at <commit>: check out the commit the jobs measured` | 1 | | `git checkout <commit>`. |
| `<store> measured tree <hash>, the checkout is tree <hash>: merged under the checkout's` | 0 | Uncommitted changes differ. | Nothing, or measure the clean tree. |
| `<project> <suite>: measured in <stores>; the newest run (<store>, <time>) wins` | 0 | Two jobs ran the same suite. | Nothing. |

## decide

| message | exit | meaning | do |
|---|---|---|---|
| `decide needs an action: accept, revoke, list or prune` / `unknown action "<v>": ...` | 1 | | |
| `decide <action> needs a finding key or id` / `decide <action> takes no arguments, got [...]` | 1 | | accept and revoke take keys; list and prune take none. |
| `--<flag> does not apply to decide <action>` | 1 | accept: `--why --who --expires`; revoke: `--why --who`; list: `--stale`; prune: `--who`. | |
| `a reason is required: --why TEXT` | 1 | | The user's reason, in their words. |
| `who decides is required: --who NAME (default: git config user.email)` | 1 | No `--who` and no git email. | `--who <the user>`. |
| `no finding matches: "<arg>"` | 1 | No current finding has that id, key or pattern. | Run assay and refine, then copy the ID from the row. A lost guard's id resolves only after a gate run or `refine --base REF`; else pass its full key (`lost-guard:<file>#...`). |
| `ambiguous finding id: "<prefix>" matches <n> findings` | 1 | | Use all 8 characters. |
| `--expires "<v>": want YYYY-MM-DD` / `--expires <date> is in the past` | 1 | | |
| `<key>: not accepted (<state>)` | 1 | revoke of a key that is not accepted. | `decide list`. |
| `decide: nothing judged on the working tree yet: run coderefinery assay and refine, then prune` | 0 | prune has nothing to compare. | Run them, then prune. |
| `decide: no decisions` / `decide prune: no stale decisions` | 0 | | Nothing. |

## stats

stats never gates: it exits 0 whenever it prints, 1 on the errors below.

| message | exit | meaning | do |
|---|---|---|---|
| `no store at <path>: run coderefinery measure first` | 1 | The store file does not exist. | Run each suite's call, or point `--store` at the store. |
| `the store holds no measured snapshot: run coderefinery measure first` | 1 | The store has no snapshot with a complete run. | Run each suite's call. |
| `--by "<v>": want repo, project, suite, file, function` | 1 | | Pick one. |
| `--suite takes --by suite, file or function` | 1 | `--suite` with `--by repo` or `project`. | Drop one of them. |
| `--sort "<v>": want one of <metrics>` | 1 | Not a metric name. | Use a name from the list (`coverage`, `crap_max`, `kill_rate`, ...). |
| `path "<p>" is outside the root <root>` | 1 | A positional path leaves the repository. | Give a path inside the root. |
| `git merge-base HEAD <ref>: ...` | 1 | `--base` names no commit. | Fetch the ref, or fix its name. |
| `baseline: none · no baseline snapshot in the store (store cache missing): merge base <sha>` | 0 | `--base`: no complete snapshot of the merge base or an ancestor. No base or Δ columns. | Measure the base commit (each call, then assay and refine), or restore the CI store bundle. |
| `–` and a footnote `no coverage layer: run coderefinery measure ... without --no-coverage` | 0 | The scope's suites stored no coverage. | Run the call without `--no-coverage`. |
| footnote `no suite's coverage names its files` | 0 | Coverage is stored, but no suite loaded these files. | A suite that runs them; or they are dead. |
| footnote `its coverage reports no branch arms (Go blocks, JaCoCo probes, llvm-cov regions or lines only)` | 0 | The coverage tool's granularity has no arms. | Nothing: arm coverage needs Istanbul, coverage.py arcs, llvm-cov `--branch` or JaCoCo counts. |
| footnote `no branch arm in it` | 0 | The tool reports arms; the scope has no branch. | Nothing. |
| footnote `no mutants layer: run coderefinery measure --project <dir> --suite <name> --mutants -- <command>` | 0 | No mutants run reached the scope. | Add `--mutants` to the call. |
| footnote `no mutation site in it` / `no site ran a test (every site uncovered)` | 0 | Mutants ran; none here, or no test reached them (no kill rate). | Cover the code first. |
| footnote `not assayed: run coderefinery assay` / `assayed before scored functions were stored: run coderefinery assay` | 0 | No CRAP or duplicate numbers for the snapshot (functions and CRAP max need an assay of this version). | Run assay after the calls. |
| footnote `CRAP needs the coverage of its functions` | 0 | Functions were scored without coverage: CRAP N/A. | Measure coverage of them. |
| footnote `not refined: run coderefinery refine` / `refine did not judge the kills: <reason>` | 0 | No zero-kill or shadowed numbers. | Run refine (after a call with `--mutants`). |
| footnote `no results layer: run coderefinery measure ...` | 0 | No test results in the scope. | Run the call. |
| footnote `results measured before log capture: run coderefinery measure ...` (logged_errors, logged_warnings, swallowed) | 0 | A suite in scope was measured by an earlier version. | Re-run its call. |
| `note: function rows are assay's scored functions: run coderefinery assay` | 0 | `--by function` on a snapshot assay never scored. | Run assay. |

## history and export

| message | exit | meaning | do |
|---|---|---|---|
| `history: no runs recorded yet (measure --record adds a line)` | 0 | | Record only when the user asks (SKILL.md, History). |
| `--metric <name>: no history line has it (recorded: <names>)` | 1 | | Pick one of the recorded names. |
| `history: <name> is not recorded in the <n> snapshots shown: <why>` | 0 | A known metric the lines lack. | Widen `--limit` or `--since`, or record it. |
| `--since "<v>": want YYYY-MM-DD` / `unexpected arguments [...]` | 1 | | |
| `export takes exactly one of --json, --sqlite FILE, --bundle FILE|URL` | 1 | | |
| `--snapshot needs a snapshot id, got "<v>"` | 1 | | A number from measure's `Measured snapshot <n>`. |
| `no store at <path>: run coderefinery measure --project DIR --suite NAME -- <command>` | 1 | | Measure first. |
