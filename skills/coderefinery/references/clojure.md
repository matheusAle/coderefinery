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

## measure

- Module: the nearest directory holding `deps.edn`, `bb.edn` or `project.clj`,
  else the root.
- Kaocha with the JUnit reporter and Cloverage in one run (a `:test` alias
  running `kaocha.runner` with `lambdaisland/kaocha-junit-xml` and
  `lambdaisland/kaocha-cloverage`):
  ```
  clojure -M:test --plugin kaocha.plugin/junit-xml --junit-xml-file <results> --plugin cloverage --cov-output <dir> --lcov --no-cov-html --no-cov-summary
  ```
  Leiningen with a `kaocha` alias runs `lein kaocha` with the same flags.
- Without kaocha-cloverage, a `:cov` alias in `deps.edn` (Cloverage's own main)
  measures coverage in a second run (`clojure -M:cov --lcov --no-html
  --no-summary --output <dir>`); the note says `coverage from a second run (the
  :cov alias)`. Add kaocha-cloverage to measure in one run.
- coderefinery never installs anything. Hints (exit 2, the module is not run):
  `only Kaocha (a deps.edn :test alias running kaocha.runner) has a measure plan for Clojure: pass --test-command`,
  `add lambdaisland/kaocha-junit-xml to the test alias (the JUnit reporter) or pass --test-command`,
  `add lambdaisland/kaocha-cloverage to the test alias (coverage), or pass --no-coverage`,
  `clojure is not installed: install it or pass --test-command`,
  `bb test has no JUnit reporter: run Kaocha from deps.edn or pass --test-command`,
  `lein test has no JUnit reporter: add a kaocha alias (lein kaocha) or pass --test-command`.
- Coverage is Cloverage's LCOV: lines only (no branch arms), so CRAP uses line
  coverage and refine lists no untested arms.
- Test ids are the test file and the var (`test/demo/core_test.clj::grade-a-test`).
- `--per-test`: no Clojure footprint collector; the module keeps level 0 data
  and says so.
- `--mutants` runs the same Kaocha command for every mutant (the full suite) in
  a worker copy.
- Status: built against the documented commands (kaocha-cloverage's CLI
  options, Cloverage's arguments) and tested with a stand-in `clojure`; not yet
  run against a live Clojure toolchain. If a run fails on a flag, pass your own
  command (below) and report it.

## measure --test-command (speclj, bb, anything else)

- Your command runs with `/bin/sh -c` in the root, as one module for every
  selected file (it replaces the other languages' plans too). It must write
  JUnit XML to `$CODEREFINERY_RESULTS` and may write LCOV as `lcov.info` to
  `$CODEREFINERY_COVERAGE_DIR`, e.g.
  ```
  coderefinery measure --test-command 'clj -M:test --plugin kaocha.plugin/junit-xml --junit-xml-file "$CODEREFINERY_RESULTS" --plugin cloverage --cov-output "$CODEREFINERY_COVERAGE_DIR" --lcov'
  ```
  speclj, `bb` and `clj -M:spec` have no JUnit reporter; lein test2junit output
  is parsed when your command writes it.
- Without coverage written: `coverage: no coverage: the test command wrote no
  coverage.json, coverage.out or lcov.info to $CODEREFINERY_COVERAGE_DIR`
  (exit 2); the results are still stored.
- `--per-test` with `--test-command` is a usage error (exit 1).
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
