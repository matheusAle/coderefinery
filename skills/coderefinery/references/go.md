# Go

Files: `.go`. Skipped: `*_test.go`, `testdata/`, `vendor/` and the other test
directories. Namespace: the import path; methods are `import/path.Receiver`.

## measure

- Module: the nearest `go.mod`. Command, in the module:
  `go test -json -count=1 -covermode=count -coverprofile=<file> ./...`.
  Needs only Go (`go is not installed: install Go or pass --test-command`,
  exit 2).
- Profile keys are import paths (`example.com/x/calc.go`). They are mapped to
  files through the module path in `go.mod`, so a module whose path does not
  mirror its directories is still covered. A `go.work` (and `go.work.sum`)
  between the module and the root is part of the module's inputs.
- CRAP uses statement coverage: each profile block inside a function, weighed
  by its statements.
- Test ids are `<import path>::TestX/sub` (`example.com/ubfix::TestMean`).
  Subtests are separate cases; a parent test with subtests is never credited
  with a kill. Fuzz seeds fold onto their fuzz target (one row per target).
- A failing test or build: the module's results are `failed` and measure exits
  2. Fix them before trusting CRAP.
- Status: live-tested.

## measure --per-test

- Adds `-coverpkg=./... -exec <wrapper>`: each test runs alone in its own
  process (leaf subtests again, silently), so a footprint is exactly what that
  test executed, other packages of the module included. The wrapper lives under
  `.coderefinery/work/raw/go/`; the project is not touched.
- Units are blocks (`l.c-l.c`) and the implicit else of an `if` without one
  (arm `false`, derived from counts). Empty blocks are unknown; `&&`/`||`
  operands are invisible. refine's footprints section says `go block`.
- Targets are read from the test body (helpers in test files followed);
  methods are matched by name, so a common name can name several functions.
- Cost: about 1.1-2.4x the plain run. A test that only passes after another one
  fails here: fix the order dependence.

## measure --mutants

- Each mutant runs `go test -json -count=1 ./...` over the whole module in a
  worker copy, so tests of other packages can kill it too. With footprints it
  is narrowed to `-run '^(TestA|TestB)$'` over the packages of the tests that
  execute the mutated line; a survivor is re-run with the full module.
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
