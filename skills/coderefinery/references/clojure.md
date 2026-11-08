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

## measure needs --test-command

- measure has no Clojure plan yet. Plain `coderefinery measure` lists each file
  as `not measured: src/demo/core.clj: no measure plan for clojure yet: pass --test-command`
  and exits 0 having run nothing.
- Pass your own command. It runs with `/bin/sh -c` in the root, as one module
  for every selected file (it replaces the other languages' plans too). It must
  write JUnit XML to `$CODEREFINERY_RESULTS` and may write LCOV as
  `lcov.info` to `$CODEREFINERY_COVERAGE_DIR`. With Kaocha
  (kaocha-junit-xml and kaocha-cloverage in the `:test` alias):
  ```
  coderefinery measure --test-command 'clj -M:test --plugin kaocha.plugin/junit-xml --junit-xml-file "$CODEREFINERY_RESULTS" --plugin cloverage --cov-output "$CODEREFINERY_COVERAGE_DIR" --lcov'
  ```
  Missing plugins: add `lambdaisland/kaocha-junit-xml` and
  `lambdaisland/kaocha-cloverage` to the `:test` alias. speclj, `bb` and
  `clj -M:spec` have no JUnit reporter; lein test2junit output is parsed when
  your command writes it.
- Without coverage written: `coverage: no coverage: the test command wrote no
  coverage.json, coverage.out or lcov.info to $CODEREFINERY_COVERAGE_DIR`
  (exit 2); the results are still stored.
- Coverage from LCOV is lines (plus branch counts per line): CRAP uses line
  coverage, refine's untested arms are counts, not named arms.
- `--per-test` with `--test-command` is a usage error (exit 1): there is no
  Clojure footprint collector.
- `--mutants` runs the same command for every mutant (the full suite) in a
  worker copy, with `$CODEREFINERY_RESULTS` pointing inside the worker. Your
  command decides which tests run; tag-based skips are yours to add.
- Mutations swap head symbols (`+`/`-`, `<`/`<=`, `if`/`if-not`,
  `when`/`when-not`, `and`/`or`, `first`/`second`, `filter`/`remove`, ...) and
  flip `true`/`false` and `0`/`1` literals.
- Status: no measure plan; the static analyses and the mutation operators are
  tested, the command path is generic.

## Approximate or different

- `(some-> ...)` and similar threading forms can make complexity drop below 1
  (upstream floor division).
- `#(+ % 1)`: `+` is not a mutation site (anonymous-function literal), the `1` is.
  `#_(...)` discarded forms are mutated.
- The reader does not reproduce tree-sitter's error recovery: malformed files
  contribute nothing.
