# Python

Files: `.py`. Skipped: `test_*.py`, `*_test.py`, `conftest.py` and test
directories (a pair of test functions is refine's `Duplicated tests`).
Namespace: the dotted module path with a leading `src/` removed; methods are
`module.Class` (refine prints `shop.quote.QuoteService/quote`).

## measure

- Module: for each file, the nearest directory holding `pyproject.toml`, then
  `pytest.ini`, then `setup.cfg` (each marker walked up to the root before the
  next is tried), else the root.
- Interpreter: `<module>/.venv/bin/python`, else `<module>/venv/bin/python`,
  else `python3` from `PATH`. `cannot run <py>: install Python 3 or create the
  project's .venv` means none of them runs.
- pytest runs every suite (unittest ones too). With pytest-cov installed:
  `<py> -m pytest --cov=<pkg> ... --cov-branch --cov-context=test --cov-report= --junitxml=<results> -o junit_family=xunit1 --maxfail=0 --ignore=<root>/.coderefinery`,
  one `--cov` per top-level package of the module's source files. Without
  pytest-cov: `<py> -m coverage run --branch --source=<pkgs> -m pytest <same reporter flags>`.
  Then `<py> -m coverage json --show-contexts -o <file>`. `--maxfail=0`
  cancels a fail-fast `-x` in `addopts`.
- coderefinery never installs anything. Hints (exit 2, the module is not run):
  `pytest is not installed for <py>: run <py> -m pip install pytest`,
  `coverage is not installed for <py>: run <py> -m pip install coverage`,
  `unittest has no JUnit reporter: install pytest (it runs unittest suites) or pass --test-command`.
- coverage.py older than 5.0 has no `coverage json`: measure runs plain pytest,
  stores the results and exits 0; the coverage layer is `error` with
  ``coverage: coverage.py <v> has no `coverage json` (5.0+ does): run <py> -m pip install -U coverage pytest-cov``,
  and assay prints the same line as `not judged: missing coverage: python .: ...`
  (CRAP is N/A until you upgrade).
- coverage.py older than 6.5 reports no branch arcs in JSON: the coverage
  layer is lines only (`line coverage only: coverage.py <v> reported no branch
  arcs (6.5+ with --branch does)`), so refine lists no untested arms.
  Before 6.3 the coverage commands get `COVERAGE_FILE` instead of `--data-file`.
- `--cov-context=test` is passed only with coverage.py 5.0+ and pytest-cov 2.8+
  (older ones reject it).
- Test ids are pytest node ids, relative to the repository root
  (`tests/test_quote.py::test_vip_quote_total`).
- CRAP uses line coverage per function, as crapper does.
- Status: live-tested.

## measure --per-test

- Needs pytest-cov's per-test contexts (coverage.py 5.0+, pytest-cov 2.8+).
  Branch footprints need coverage.py 6.5+ (verified 6.5.0, 7.0.0, 7.17.1,
  7.17.2 on Python 3.12). The run is the same pytest run, with a small plugin
  that records each test's direct targets.
- coverage.py 5.x (5.2.1+ with pytest-cov 2.12): line footprints only. The note
  says `line footprints only, no branch arms: ...` and names
  `<py> -m pip install -U coverage pytest-cov`.
- No contexts (no pytest-cov, coverage.py < 5, pytest-cov < 2.8): the tests
  run, the footprints layer is `error` with
  `footprints: no footprints: no per-test contexts (they need coverage.py 5+ and pytest-cov 2.8+): run <py> -m pip install -U coverage pytest-cov`.
  The exit status does not change; mutants are not narrowed.
- Line footprints claim no branch arm: refine's footprints section says
  `python line` and compares tests over lines.
- `CODEREFINERY_FOOTPRINT_READER=sqlite|api|json` forces how the per-test data
  is read. It is for debugging only.
- Code a test's pytest fixtures ran in setup is not a dependency the test
  re-tests.

## measure --mutants

- Each mutant runs `<py> -m pytest` with the same JUnit reporter in a worker
  copy of the project. With footprints it is narrowed to the node ids of the
  tests that execute the mutated line (at most 200); a survivor is re-run with
  the full module suite. Without footprints every mutant runs the full suite.
- A package directory named `build`, `coverage`, `out`, `dist` or `target`
  that holds `.py` files is copied into the workers like any other package.

## Untested arms

- Granularity `branch`, from coverage.py arcs: statement-level `if`, `elif`,
  `for`, `while`, `match`, `try`. Short-circuit `and`/`or`, ternaries and
  comprehension `if`s are not arms here; mutation still covers them.

## Approximate or different

- Complexity counts nested defs, lambdas and comprehension `if`s in the
  enclosing function. A `case p if g:` guard counts twice (upstream quirk).
- Files the parser rejects contribute nothing: a BOM at offset 0, Python 2
  backticks, comments inside f-string interpolations, invalid code.
- A file outside the root without `/src/` gets a namespace with a leading `.`.
