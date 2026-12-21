# Python

Files: `.py`. Skipped: `test_*.py`, `*_test.py`, `conftest.py` and test
directories (a pair of test functions is refine's `Duplicated tests`).
Namespace: the dotted module path with a leading `src/` removed; methods are
`module.Class` (refine prints `shop.quote.QuoteService/quote`).

## Picking the calls

- Projects: uv workspace members (`[tool.uv.workspace] members`), or each dir
  with its own `pyproject.toml`, `pytest.ini`, `tox.ini` or `setup.cfg` test
  config. pytest's rootdir must be the project dir (test ids assume it).
- Suites: read the pytest config of each project. `testpaths` says what a
  plain `pytest` collects; a dir outside it (`tests/integration`) is another
  suite. Markers in `addopts` (`-m "not integration"`) deselect a suite: call
  it with the marker (`-m integration`, overriding `addopts`) or its own ini
  file (`-c pytest-integration.ini`). tox envs and Makefile targets show the
  commands the project uses.
- The interpreter is the one your command runs: `uv run pytest`,
  `poetry run pytest`, `.venv/bin/python -m pytest` or `python -m pytest`
  from `PATH`. measure probes it for pytest, coverage.py and pytest-cov.
- Example (uv workspace `core`, `api`, api with an integration ini):
  ```
  coderefinery measure --project core --suite unit -- uv run pytest
  coderefinery measure --project api --suite unit -- uv run pytest
  coderefinery measure --project api --suite integration --kind integration -- uv run pytest -c pytest-integration.ini
  ```

## The command you pass and what measure adds

- pytest (`pytest`, `py.test`, behind `python -m`, `uv run`, `poetry run`):
  your arguments, then `--junitxml=<results> -o junit_family=xunit1
  --maxfail=0 --ignore=<root>/.coderefinery` (`--maxfail=0` cancels a
  fail-fast `-x` in `addopts`) and, with pytest-cov, one `--cov` per source
  root of the repository (every project's), `--cov-branch`,
  `--cov-context=test` and a JSON report. Without pytest-cov: `python -m
  coverage run --branch --source=<every source root> -m pytest <your
  arguments and the reporter>`, then `coverage json --show-contexts`.
- Hints (exit 2, the suite is not run): `pytest is not installed for <py>:
  install it into the interpreter the command runs`, `coverage is not
  installed for <py>: install coverage and pytest-cov into the interpreter the
  command runs, or pass --no-coverage`. coderefinery never installs anything.
- unittest, nose and other runners are not recognised: run them under pytest
  (it runs unittest suites), or pass a command that writes JUnit to
  `$CODEREFINERY_RESULTS`.
- coverage.py older than 5.0 has no `coverage json`: measure stores the
  results and exits 0; the coverage layer is `error` with
  ``coverage: coverage.py <v> has no `coverage json` (5.0+ does): run <py> -m pip install -U coverage pytest-cov``,
  and assay prints the same line as `not judged: missing coverage` (CRAP is
  N/A until you upgrade).
- coverage.py older than 6.5 reports no branch arcs in JSON: the coverage
  layer is lines only (`line coverage only: coverage.py <v> reported no branch
  arcs (6.5+ with --branch does)`), so refine lists no untested arms.
  Before 6.3 the coverage commands get `COVERAGE_FILE` instead of `--data-file`.
- `--cov-context=test` is passed only with coverage.py 5.0+ and pytest-cov 2.8+
  (older ones reject it).
- Test ids are pytest node ids, relative to the repository root
  (`tests/test_quote.py::test_vip_quote_total`).
- CRAP uses line coverage per function, as crapper does. A source file no
  test imported counts at 0%, with executable lines from coderefinery's parser.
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
- A Python child process a test starts (`subprocess.run([sys.executable,
  ...])`, the environment inherited) is measured under that test's context
  with coverage.py 7.10+ (its `.pth` reads `COVERAGE_PROCESS_CONFIG`): its
  lines are the test's. Older coverage.py, or a child given its own `env=`,
  leaves the child unmeasured.

## measure --mutants

- Each mutant runs the call's own pytest command with the same JUnit reporter
  in a worker copy of the repository, with the copy's source roots on
  `PYTHONPATH` (an editable install pointing into the real tree would
  otherwise run the unmutated code). With footprints it is narrowed to the
  node ids of the tests that execute the mutated line (at most 200); a
  survivor is re-run with the whole suite. Without footprints every mutant
  runs the whole suite.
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
