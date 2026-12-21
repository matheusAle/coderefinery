# Go

Files: `.go`. Skipped: `*_test.go`, `testdata/`, `vendor/` and the other test
directories. Namespace: the import path; methods are `import/path.Receiver`.

## Picking the calls

- Projects: each module of `go.work` (`use ./lib`, `use ./svc`), or each
  `go.mod` the repository tests. A single module is one project at `.`.
- Suites: `go test ./...` in the module, plus one suite per build tag that
  gates test files (`//go:build integration` at the top of a `_test.go`):
  `go test -tags integration ./...`, or narrowed with `-run`. Read the
  Makefile or CI config for the tags and `-run` patterns the project uses.
- Example (`go.work` with `lib` and `svc`, an `integration` tag in svc):
  ```
  coderefinery measure --project lib --suite unit -- go test ./...
  coderefinery measure --project svc --suite unit -- go test ./...
  coderefinery measure --project svc --suite integration --kind integration -- go test -tags integration ./...
  ```

## The command you pass and what measure adds

- `go test`: your packages and flags (`-tags`, `-race`, ...), then `-json
  -count=1 -covermode=count -coverpkg=./...,<the other modules built from the
  working tree>/... -coverprofile=<file>`. `-coverpkg` names the call's
  module and every module of the repository the build takes from the working
  tree (`go.work` `use`, local `replace`), so svc's tests count for lib. A
  `-run` of yours is replaced when the call narrows (`--affected`, mutants).
  Flags go before your `-args`. Needs only Go (exit 2 when `go` is not found).
- Profile keys are import paths (`example.com/x/calc.go`). They are mapped to
  files through each module path in `go.mod`, so a module whose path does not
  mirror its directories is still covered.
- CRAP uses statement coverage: each profile block inside a function, weighed
  by its statements.
- Test ids are `<import path>::TestX/sub` (`example.com/ubfix::TestMean`).
  Subtests are separate cases; a parent test with subtests is never credited
  with a kill. Fuzz seeds fold onto their fuzz target (one row per target).
- A failing test or build: the suite's results are `failed` and measure exits
  2. Fix them before trusting CRAP.
- Status: live-tested.

## measure --per-test

- Adds `-exec <wrapper>`: each test runs alone in its own process (leaf
  subtests again, silently), so a footprint is exactly what that test
  executed, other packages and modules included. The wrapper lives under
  `.coderefinery/work/raw/go/`; the project is not touched.
- Units are blocks (`l.c-l.c`) and the implicit else of an `if` without one
  (arm `false`, derived from counts). Empty blocks are unknown; `&&`/`||`
  operands are invisible. refine's footprints section says `go block`.
- Targets are read from the test body (helpers in test files followed);
  methods are matched by name, so a common name can name several functions.
- Cost: about 1.1-2.4x the plain run. A test that only passes after another one
  fails here: fix the order dependence.
- A binary built with `go build -cover` that a test runs (`exec.Command`, the
  environment inherited) writes to the `GOCOVERDIR` each test process gets:
  its blocks join that test's footprint and the coverage. A child given its
  own `GOCOVERDIR` is not read; level 0 does not count children.

## measure --mutants

- Each mutant runs the call's own command (`go test ./...`, with your tags)
  in a worker copy of the repository, so tests of other packages can kill it
  too. With footprints it is narrowed to `-run '^(TestA|TestB)$'` over the
  packages of the tests that execute the mutated line; a survivor is re-run
  with the whole suite.
- A package directory named `coverage`, `build`, `out`, `dist` or `target`
  (Go's own `internal/coverage`, for example) that holds `.go` files is copied
  into the workers like any other package.

## Untested arms

- Granularity `block`, from the coverprofile: `if count == 0 · block 21-23
  never executed`. It names unexecuted code inside an executed branch point, never
  an arm, and is never called a branch. Read the branch point to find which arm
  the block is in.

## Approximate or different

- The `module` line of `go.mod` is used verbatim; the first `go.mod` found wins
  even without a module line.
- `/` is never a mutation site (only `*` becomes `/`).
- Files the parser rejects contribute nothing: invalid Go, a leading BOM,
  `make(n - 1)` or `new(f(x))` where tree-sitter-go needs a type.
