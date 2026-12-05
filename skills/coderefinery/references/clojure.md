# Clojure

Files: `.clj .cljc .cljs .bb` (assay's `Duplicates` also `.cljd`). Skipped:
`*_test.clj`, `*_test.cljc`, `*_test.cljs`, `*_test.bb`, `test/`, `spec/` and
the other test directories. Namespace: the `ns`; the function name is the
`defn` name. Duplicates compare every top-level form except `ns`.

## assay without measure

- CC and duplicates are static: `coderefinery assay` works with no store.
  Without coverage, CRAP is N/A and a function offends at CC ≥
  `thresholds.crap`:
  ```
  CRAP: 1 of 1 functions at CC (no coverage) ≥ 3.0
    not judged: missing results+coverage: run coderefinery measure
  ID        CRAP  CC  Cov%  Function  Location
  fae7eece   N/A   5   N/A  grade     src/demo/core.clj:3
  ```

## Picking the calls

- Projects: each dir with its own `deps.edn`, `bb.edn` or `project.clj`.
- Suites: the test aliases (`:test`, `:integration`) and Kaocha's `tests.edn`
  test ids (`--focus` / a test id per suite: `bin/kaocha unit`).
- Only Kaocha is recognised, as `kaocha` or `bin/kaocha` (the usual wrapper
  around `clojure -M:test`):
  ```
  coderefinery measure --suite unit -- bin/kaocha unit
  ```
  `clojure -M:test`, `lein test`, `bb test`, speclj and `clj -M:spec` are
  opaque commands (below).

## The command you pass and what measure adds

- Kaocha: your arguments, then `--plugin kaocha.plugin/junit-xml
  --junit-xml-file <results>` and, with coverage, `--plugin cloverage
  --cov-output <dir> --lcov --no-cov-html --no-cov-summary`; `--focus` per
  selected test when the call narrows. The alias must hold
  `lambdaisland/kaocha-junit-xml` and `lambdaisland/kaocha-cloverage`
  (measure reads `deps.edn` or `project.clj` for them). Hints (exit 2, the
  suite is not run): `add lambdaisland/kaocha-junit-xml to the test alias
  (the JUnit reporter)`, `add lambdaisland/kaocha-cloverage to the test alias
  (coverage), or pass --no-coverage`. coderefinery never installs anything.
- Coverage is Cloverage's LCOV of the project dir's files: lines only (no
  branch arms), so CRAP uses line coverage and refine lists no untested arms.
- Test ids are the test file and the var (`test/demo/core_test.clj::grade-a-test`).
- `--per-test`: no Clojure footprint collector (`kaocha has no per-test
  collector: level 0 data only`).
- `--mutants` runs the call's command for every mutant in a worker copy,
  narrowed with `--focus` when the suite has footprints (it never has, so in
  practice the whole suite).
- Status: built against the documented commands (kaocha-cloverage's CLI
  options, Cloverage's arguments) and checked by its command line only; not
  yet run against a live Clojure toolchain. If a run fails on a flag, pass an
  opaque command (below) and report it.

## Opaque commands (speclj, bb, lein, anything else)

- An unrecognised command runs as given, without a shell, from the project
  dir. It must write JUnit XML to `$CODEREFINERY_RESULTS` and may write LCOV
  as `lcov.info` to `$CODEREFINERY_COVERAGE_DIR`; `sh -c` expands them:
  ```
  coderefinery measure --suite unit -- sh -c 'clojure -M:test --plugin kaocha.plugin/junit-xml --junit-xml-file "$CODEREFINERY_RESULTS" --plugin cloverage --cov-output "$CODEREFINERY_COVERAGE_DIR" --lcov'
  ```
  speclj, `bb` and `clj -M:spec` have no JUnit reporter; lein test2junit
  output is parsed when your command writes it.
- Without coverage written: `coverage: no coverage: the test command wrote no
  coverage.json, coverage.out, lcov.info, coverage-final.json or JaCoCo XML to
  $CODEREFINERY_COVERAGE_DIR`;
  the results are still stored.
- An opaque command has no footprints (`--per-test` keeps level 0 data with a
  note) and each mutant runs it whole.
- Mutations swap head symbols (`+`/`-`, `<`/`<=`, `if`/`if-not`,
  `when`/`when-not`, `and`/`or`, `first`/`second`, `filter`/`remove`, ...) and
  flip `true`/`false` and `0`/`1` literals; `measure --mutants --plan` lists them.

## Approximate or different

- `(some-> ...)` and similar threading forms can make complexity drop below 1
  (upstream floor division).
- `#(+ % 1)`: `+` is not a mutation site (anonymous-function literal), the `1` is.
  `#_(...)` discarded forms are mutated.
- The reader does not reproduce tree-sitter's error recovery: malformed files
  contribute nothing.
