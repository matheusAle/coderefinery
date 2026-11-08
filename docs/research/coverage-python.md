# Python per-test coverage: lines, branch arms, contexts

Research for coderefinery's "branch arm -> tests" inverse index, direct-vs-transitive footprints and Jaccard
comparison. Everything marked **[V]** was run hands-on on 2026-11-06 (macOS, CPython 3.12.3 and 3.14.10,
coverage 7.17.2, pytest 9.2.0, pytest-cov 7.1.0, pytest-xdist 3.8.0, slipcover 1.1.0, pytest-testmon 2.3.0).
Scratch work: `.local/research/python/` (venv `venv`, 3.14 venv `venv314`, projects `proj` (11 tests) and `big`
(40 modules, 590 tests), helpers `export_footprints.py`, `export_footprints_sql.py`, `plug/cr_calls.py`).
Items marked **[S]** are from docs/source, not run.

## 1. Capability matrix

| Mechanism | Lines | Branch arcs | Per test, one run | Per test file | Report format | Go-stdlib parseable |
|---|---|---|---|---|---|---|
| `coverage run --branch -m pytest` (no contexts) | yes | yes | no | no | `.coverage` SQLite, `coverage json/lcov/xml` | json, lcov, xml yes; SQLite no |
| + `pytest-cov --cov-context=test` | yes | yes (arcs carry context in SQLite) | yes, label `nodeid\|setup/run/teardown` | derivable | SQLite; JSON has contexts **per line only** | JSON per-line contexts only; per-test arcs need helper |
| + `[run] dynamic_context = test_function` (no pytest-cov) | yes | yes | yes but label `module.func` (params merged, fixtures land in `""`) | derivable | same | same |
| + static `--context=NAME` per process | yes | yes | only by one process per test/file | yes | same; `coverage combine` keeps contexts | same |
| `coverage json --contexts=REGEX` | yes | **yes, arcs filtered** | one invocation per test | n/a | JSON | yes, but N process launches |
| LCOV (`coverage lcov`) | DA | BRDA (7.17), no contexts | no | no | text | yes |
| XML (`coverage xml`) | yes | condition-coverage attr, no contexts | no | no | XML | yes |
| `COVERAGE_CORE=sysmon` | yes | only Py 3.14+ | **no contexts** | no | same | same |
| slipcover `--branch --json` | yes | yes (same JSON shape) | no contexts | no | coverage-json-compatible | yes |
| pytest-testmon | per-function checksums, no lines/arcs | no | yes, per test | n/a | SQLite `.testmondata` | no |

## 2. Contexts: verified behaviour

### 2.1 Contexts attach to arcs, but reports only expose them per line  [V]
`coverage run --branch --source=app -m pytest --cov-context=test` (pytest-cov form below, same result):

```
$ P -m pytest -q --cov=app --cov-branch --cov-context=test --cov-report=
$ P -c "import coverage;d=coverage.CoverageData('.coverage');d.read();print(d.measured_contexts(), d.has_arcs())"
{'', 'tests/test_pricing.py::test_rate_other|run', ..., 'tests/test_ut.py::T::test_b|run'} True
```
`coverage json --show-contexts` adds `files[f].contexts`: a map **line -> [contexts]** (string keys), plus the
global `executed_branches` / `missing_branches` (`[from,to]` pairs). There is no per-context arc in JSON. LCOV and
XML have no contexts at all (`grep -c context cov.xml` = 0). `report_core`/HTML `--show-contexts` is also per line.
Module-level lines (imports, `def`) belong to context `""` (collection time) and must be ignored.

Per-context arcs exist only in the SQLite `arc` table (`file_id, context_id, fromno, tono`) [V]:
```
$ P export_contexts.py .coverage ctx.json   # set_query_context(c); arcs(f)
"tests/test_pricing.py::test_flag|run": {".../app/pricing.py": {"arcs": [[-18,19],[-15,16],[16,-15],[19,-18],[19,19]]}}
```
Raw arcs include `-N` entry/exit pseudo arcs and, on a comprehension (py3.12), `[19,19]`. They are NOT branch arcs;
see 2.3.

### 2.2 `--contexts` filter works on arcs  [V]
```
$ P -m coverage json --contexts='test_quote_vip' --show-contexts -o vip.json
app/pricing.py: executed [[2,3],[11,12],[11,13]]  missing [[2,4],[4,5],[4,6]]
app/quote.py:   executed [[4,6],[7,8]]            missing [[4,5],[7,9]]
```
`--contexts` is a regex (`re.search`); the filtered JSON recomputes executed/missing branches for that context set.
Correct but costs one process per test (~0.5 s each on the fixture); fine for debugging, not for the index.

### 2.3 Which arcs are "branches": intersect with the report  [V]
Raw per-context arcs must be intersected with the branch universe = `executed_branches ∪ missing_branches` of a
plain `coverage json` (public format, stable). Verified equal to the `--contexts` JSON for the same test. This also
matters because the raw arc encoding differs per core: on 3.14 with `sysmon`, raw arcs of the same run contain
line self-arcs `(n,n)` and no `(-1,2)` entry arcs, while the JSON branch lists are identical:
```
ctrace raw: [(-8,9),(-1,1),(-1,2),(1,8),(2,3),(3,-1),...]
sysmon raw: [(1,1),(1,8),(2,2),(2,3),(3,-1),(3,3),(8,8),...]      # json executed/missing_branches identical
```
Never interpret raw arcs yourself; always filter through the JSON universe.

### 2.4 pytest-cov labels, setup/teardown, fixtures  [V]
pytest-cov 7 labels `nodeid|setup`, `nodeid|run`, `nodeid|teardown`; a context exists only if some measured line ran
in that phase. App code reached only from a fixture:
```
'' (module import)                         pricing.py: (1,8),(8,15)...
'tests/test_fix.py::test_fix|setup'        pricing.py: (-1,2),(2,3),(3,-1)      <- rate() called by the fixture
'tests/test_fix.py::test_fix|run'          pricing.py: []
```
Merge phases per nodeid (strip `\|(setup|run|teardown)$`). Parametrised cases get distinct ids (`test_param[1]`).
Beware: the label is the nodeid string, whose `[...]` are regex metacharacters, so use `set_query_context` (exact)
not `set_query_contexts` (regex) or escape with `re.escape`.

`dynamic_context = test_function` [V]: labels are `test_pricing.test_param` (dotted module, no file path, params
merged). Fixture-reached code is lost to `""` (same experiment: pricing.py arcs only under `""`). Unittest works:
`coverage run --rcfile=.coveragerc.dyn -m unittest tests.test_ut` gives `tests.test_ut.T.test_a`. Prefer pytest-cov
labels under pytest; use `test_function` only for unittest.

### 2.5 Static `--context`, combine  [V]
`coverage run --branch --source=app --context=suiteA -m pytest` -> contexts `['suiteA']`. `coverage combine` of 60
parallel data files (each with `--context=tests/test_tN.py`) kept all 60 contexts and arcs (0.67 s).

### 2.6 Direct vs transitive cannot come from contexts  [V + source]
A `CoveragePlugin.dynamic_context(frame)` was tried (label = nodeid + call depth). pytracer source shows the hook is
only called when no context is active (`if self.should_start_context and self.context is None`, `pytracer.py:190`);
contexts do not nest, so only the outermost frame under a test gets a label and the depth split is impossible. (The
C tracer has the same semantics.)  What works: a tiny pytest plugin using `sys.setprofile` that records the functions
called directly from the test function (`plug/cr_calls.py`, composes with `--cov`):
```
tests/test_quote.py::test_quote_vip -> ["app/quote.py:quote:3"]        # price()/rate() are transitive
tests/test_pricing.py::test_price   -> ["app/pricing.py:price:8"]
tests/test_quote.py::test_quote_bad -> [..._pytest/raises.py:..., "app/quote.py:quote:3"]   # filter to project files
```
Direct arms = arms whose line lies in the function ranges of the direct targets (JSON format 3 gives `functions`
with line ranges, coverage >= 7.6, [S] changelog); the remaining arms of the footprint are transitive. Alternative
without runtime hook: static AST/import analysis; less exact (misses indirection through fixtures/objects).

## 3. Cores, parallelism, cost

### 3.1 sys.monitoring (sysmon)  [V]
Py 3.12, `COVERAGE_CORE=sysmon ... --branch` -> `CoverageWarning: Can't use core=sysmon: sys.monitoring can't
measure branches in this version, using default core`. Py 3.14 (coverage 7.17.2): branch works (7.7.0 [S] changelog),
but with contexts: `Dynamic contexts aren't supported with core=sysmon; context data may be incomplete
(no-sysmon-context)` (7.15.3 [S]); measured: 367 of 590 test contexts survived. **Do not use sysmon for per-test
runs; force `COVERAGE_CORE=ctrace` when contexts are wanted** (also the default on <=3.13). Without contexts sysmon
was faster on 3.14 (1.08 s vs ctrace 1.31 s vs 0.58 s no coverage).

### 3.2 xdist  [V]
`pytest -n 3 --cov=app --cov-branch --cov-context=test` -> 590 contexts, arcs present (pytest-cov merges worker data).
`coverage run -m pytest -n 3` WITHOUT pytest-cov measures nothing in workers ("No data was collected"); use
pytest-cov, or run serially. Contexts are per process so no collisions; `parallel=true` data files merge via
`coverage combine`.

### 3.3 Cost  [V] (`big`: 590 tests, median of 5, 3.12)
| run | wall |
|---|---|
| plain pytest | 0.67 s |
| `coverage run --branch` (ctrace) | 1.64 s (1.55 explicit ctrace) |
| pytest-cov `--cov-branch` + `--cov-context=test` | 1.90 s (+0.26 s over no contexts, data file x2: 520 KB vs 241 KB) |
| `dynamic_context=test_function` | 2.27 s |
| pytrace (pure Python) | 2.71 s; `--timid` 3.18 s |
| one coverage run per test FILE (60 files, `--context=<file>`, parallel files) | **55.99 s** + combine 0.67 s |
Contexts add roughly 15% over plain branch coverage; per-file process launches cost ~30x one contexts run
(interpreter + pytest + `--source` module import per launch). Per-file fallback is only for non-pytest runners.

### 3.4 Helper export cost  [V]
590 contexts x 41 files: Python API loop (`set_query_context` + `arcs(f)`, each call reopens SQLite) **11.6 s**;
direct read of the documented schema with stdlib `sqlite3` **0.13 s**, byte-identical footprints (0 diffs).

## 4. Branch semantics  [V]
Run on a 25-line probe (`.local/research/python/sem/sem.py`, cov 7.17.2, py 3.12):
- Arcs are statement/line-level: `[from_line,to_line]`; negative `-N` = entry to / exit from the code object starting at N.
- Branch lines: `if/elif`, `for` (8->9 body, 8->10 exit; a zero-iteration run covers only 8->10), `while`, `match`/`case` (19: `case 1` 20->-18 etc.).
- **No branch arcs**: `a and b` (line 2), ternary (4), comprehension `if` (6), `try/except` and `with` (no
  14->15/14->16 arcs). The design doc lists `try` among branch constructs; in practice it is not one in 3.12/7.17.
- Partial branch: a line with some arms executed and some missing (`missing_branches`, `BrPart` in the text report).
  A line with 2+ arcs where only one is seen is the unit coderefinery needs.
- Gap closers: none found in coverage.py (no flag/plugin for condition/MC-DC coverage). Option [S/idea]: mutation
  (which coderefinery already does) covers short-circuit and ternary logic; do not try to extend coverage.py.
Python 3.12+ inlined comprehensions produce self arcs like `[19,19]`; they are filtered out by 2.3.

## 5. Alternatives
- `pytest --cov-report=json` == `coverage json` (same code, `[json] show_contexts` honoured via
  `--cov-report=json` only if `[json] show_contexts` set in rc [S]); no difference in data. Use pytest-cov for the
  run, `coverage json` for the report.
- **slipcover** [V]: `python -m slipcover --branch --json --out F --source app -m pytest` emits coverage.py JSON
  (`executed_branches`, `missing_branches`) and the same branch result on our probe; `show_contexts:false`, no
  per-test data (only `--merge`). Faster (low overhead) but gives nothing for the per-test index.
- **pytest-testmon** [V]: `.testmondata` SQLite tables `test_execution`, `file_fp(filename, method_checksums BLOB,
  fsha)`, `test_execution_file_fp`: per test, a set of per-file *method checksums* (block granularity), not lines or
  arcs. Too coarse for arm-level footprints; useful only as precedent for the "test -> code fingerprints" idea.
- **sys.settrace vs sys.monitoring** [S: PEP 669]: monitoring (3.12+) is cheaper but see 3.1 for contexts.
- **unittest** [V]: `dynamic_context=test_function` works with `coverage run -m unittest`; no pytest-cov needed.
  pytest also runs unittest classes and then gets nodeid labels (`tests/test_ut.py::T::test_a|run`).
- `coverage.py --timid` = pure-Python tracer; slow, no benefit.

## 6. API stability  [S: https://coverage.readthedocs.io/en/latest/api_coveragedata.html, source `sqldata.py`]
`CoverageData(basename)`, `read()`, `has_arcs()`, `measured_files()`, `measured_contexts()`,
`set_query_context(str)` (exact, v5.0), `set_query_contexts(list[regex])` (v5.0), `lines(f)`, `arcs(f)`,
`contexts_by_lineno(f)` (v5.0) are public and documented. Contexts exist since 5.0 (Dec 2019). `arcs()` returns a
list on 6.x/7.x (not a set). No API returns "contexts by arc". SQLite schema is documented
(https://coverage.readthedocs.io/en/latest/dbschema.html) but versioned: `coverage_schema.version` = 7 on coverage
7.17.2 (`SCHEMA_VERSION` in `sqldata.py`); changes bump it. Guard on it and fall back to the API. JSON report
`meta.format` 3 (functions/classes since 7.6.0 [S changelog https://coverage.readthedocs.io/en/latest/changes.html]).
LCOV: introduced 6.3, branch BRDA improved in 7.6.2 [S]. `relative_files = true` makes data paths relative (6.x+);
without it SQLite keys are absolute while the JSON report is cwd-relative: the helper normalises both against ROOT.

## 7. Recommendation for coderefinery

**Run (one pass, same as today plus the context flag already in design-tests.md)**
```
COVERAGE_CORE=ctrace COVERAGE_FILE=<D> <py> -m pytest --cov=<S> --cov-branch --cov-context=test --cov-report= \
    --maxfail=0 --junitxml=R -o junit_family=xunit1 [-p cr_calls with CR_CALLS_OUT=<dir>/calls.json]
<py> -m coverage json --show-contexts --data-file=<D> -o coverage.json       # unchanged output, branch universe
<py> <helper> <D> coverage.json <root> footprints.json                        # new
```
`-n` is fine with pytest-cov. Plain `coverage run` fallback (no pytest-cov) keeps today's behaviour and, for
unittest, `dynamic_context=test_function` via a temp rcfile. Never `COVERAGE_CORE=sysmon` with contexts.

**Helper**: a stdlib-only Python script shipped inside the Go binary (embed, write to the cache dir, run with
`-I`). Fast path = `sqlite3` read of the `arc`/`file`/`context` tables guarded by `coverage_schema.version`
(reference: `.local/research/python/export_footprints_sql.py`, 0.13 s for 590 tests); slow path = public API
(`export_footprints.py`, 11 s) when the schema version is unknown. Both intersect with the JSON branch universe,
merge `|setup|run|teardown` per nodeid, drop context `""`.

**Output JSON to standardise on** (`footprints.json`; built as design-footprints §3, stored by `measure --per-test`):
```
{"format":1,"coverage_version":"7.17.2",
 "branch_arms":{"app/quote.py":[[4,5],[4,6],[7,8],[7,9]]},
 "tests":{"tests/test_quote.py::test_quote_vip":
    {"app/pricing.py":{"lines":[2,3,9,...],"arms":[[2,3],[11,12],[11,13]]},
     "app/quote.py":{"lines":[4,6,7,8,9],"arms":[[4,6],[7,8]]}}},
 "direct":{"tests/test_quote.py::test_quote_vip":["app/quote.py:quote:3"]}}     # from cr_calls, project files only
```
Arm id = `file:from->to`. Go decodes with `encoding/json`; builds the inverse index `arm -> tests` and file-level
`tests` by grouping on the file part of the nodeid. Direct arms = arms inside the direct targets' function ranges
(coverage JSON `functions`); transitive = the rest. Jaccard over arm sets (probe: test_quote_plain vs
test_quote_vip 0.67; test_price vs test_quote_vip 0.29, i.e. the QuoteService test re-runs PricingService arms).
Exclude test files themselves (`tests/*`, conftest) from arms. Keep `executed_branches` handling in
`branch_python.go` untouched; footprints are additive.

**Cost**: one run, +~15% wall and 2x data file over today's branch run; helper 0.1 s (fast path); optional direct
recorder adds a profile hook per test (not measured separately; it only inspects frames whose parent is the test).
Fallbacks: no pytest-cov -> per-test-FILE needs one process per file (~30x slower, avoid; use only on request);
sysmon/3.14 -> force ctrace; non-pytest unittest -> `dynamic_context=test_function`.

**Version constraints**: coverage >= 5.0 for contexts, >= 7.6 for `functions` in JSON, prefer >= 7.6.2 for LCOV
BRDA; pytest-cov >= 2.12 [S: `--cov-context` added 2.12/2021] for `--cov-context=test`; both verified on 7.17.x.
Corrected on 2026-11-07 [V, Python 3.12.3]: `--cov-context` exists from pytest-cov 2.8.0 (2.7.1 lacks it; with
coverage 4.x pytest-cov rejects it: "Contexts are only supported with coverage.py >= 5.x"); `coverage_schema.version`
is 7 from coverage 5.0 through 7.17; per-file `executed_branches`/`missing_branches` in the JSON report appear in
6.5.0 (absent in 6.4.4 and 5.x); `--data-file` on `run`/`json`/`lcov` appears in 6.3 (`COVERAGE_FILE` works in all);
`coverage lcov` appears in 6.3; coverage 5.x has no C tracer build for 3.12 and its Python tracer also records each
called function's `def` line. The matrix and the collector's tiers: docs/design-footprints.md §6.
