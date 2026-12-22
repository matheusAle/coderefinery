# Oracle deviations

coderefinery's policy (ARCHITECTURE.md): upstream crapper, dryer and mutator
are a **value oracle**. `harness/cmd/oracle` checks complexity, coverage and
CRAP per function, the score per duplicate pair and the outcome per mutation
site against values recorded from upstream (`harness/README.md`). Formats,
stdout, stderr, exit codes and files are coderefinery's own
(`docs/design-cli.md`) and are not compared, so they are not deviations.

This file lists what still differs in values: the cases the oracle accepts as
listed deviations, and the parser differences that change the values of the
files they hit. Add an entry whenever you introduce one.

## Listed oracle deviations

`harness/oracle-deviations.txt` is the machine-readable list `cmd/oracle`
reads: one line per case, `<adapter> <case> <rule> <reason>`. A listed case
passes as `DEVIATION` only when it has a diff and its rule allows every diff;
it fails when it has no diff (the fix stopped working). Rules:
`want-uncovered`, `want-survived`, `coverage-values` (harness/README.md).
Eleven cases, all for the store adapter (value oracle: 92 cases, 81 PASS, 11
DEVIATION, 0 FAIL):

| # | cases | rule | upstream | coderefinery | why |
|---|---|---|---|---|---|
| O1 | `mutate/go/full`, `mutate/go-footprints/full`, `mutate/go-tests/full` | `want-uncovered` | mutator looks Go coverprofile keys (import paths, `example.com/ubfix/calc.go`) up by file path suffix, finds no Go coverage in a module whose path does not mirror its directories, and reports every site uncovered (harness/UPSTREAM.md #3, spec-mutator §4.2) | `measure` maps the profile keys through the nearest `go.mod` (`<module path>/<path below it>`), so the covered sites run and are killed or survive | upstream bug; a normal Go module checked out outside GOPATH has no mutation data upstream |
| O2 | `mutate/go-footprints/include-uncovered` | `want-survived` | mutator runs a Go mutant against the mutated file's package only (`go test ./pricing`) | `measure --mutants` runs the call's whole suite (design-cli §2.2: killed/survived equals a full-suite run); `quote`'s `TestShippingIsFreeFrom100` kills `pricing.Service.Shipping`'s `>=` → `>` | a test in another package is a real kill |
| O3 | `crap/typescript/coverage`, `crap/ts-footprints/coverage`, `crap/react/coverage` | `coverage-values` | crapper collects JS/TS coverage with plain v8 through Vitest, or c8 around `npm test` | `measure` collects it so coverage units line up with the per-test footprints: Vitest with AST-aware remapping | coverage collection differs by design. Functions and complexity match; coverage % and CRAP differ. The `upstream-coverage` case of each fixture (`harness/oracle.txt`) feeds crapper's own coverage command to `measure` and must match upstream exactly, which keeps the formula proven |
| O4 | `crap/js-footprints/coverage`, `crap/js-jest-tests/coverage` | `coverage-values` | crapper collects JS coverage with c8 around `npm test` | `measure` collects it with Jest's babel-istanbul (node --test: lcov) | as O3; formula proven by the fixtures' `upstream-coverage` cases |
| O5 | `crap/go-footprints/coverage` | `coverage-values` | crapper counts a package's own tests only | `measure` always collects Go coverage with `-coverpkg` over every package of every `go.mod` below the root (repo-wide coverage, design-monorepo §5.3), so `quote`'s tests cover `pricing.Shipping` | coverage collection differs by design: a test in another package does cover the function |
| O6 | `crap/react-jsx/coverage` | `coverage-values` | crapper scores the files 0 % | the fixture has no `package.json`: `measure` leaves its files unmeasured (design-cli §6 bug 2) and assay reports coverage and CRAP as N/A, not judged | a file with no project marker cannot be measured; 0 % would be a made-up value |

## Parse errors (all tools)

| # | upstream | coderefinery | why |
|---|---|---|---|
| A2 | tree-sitter always returns a tree, recovering from syntax errors with ERROR/MISSING nodes. | The hand parsers return an error for input they cannot parse; the file then contributes no functions (crap) / candidates / sites. | ERROR-recovery emulation is out of scope for now. Python parity on valid code: see PARSERS.md. |

## Python parser (affects every value on Python files)

| # | case | upstream tree | coderefinery |
|---|---|---|---|
| P1 | `print(…, *a.b())` (a splat inside a call to the soft keyword `print`) | `call(function: list_splat(attribute))` (GLR artefact) | `list_splat(call(…))`, as for every other callee |
| P2 | Files tree-sitter cannot parse cleanly (BOM at offset 0, Python 2 backticks, comments inside f-string interpolations, invalid code) | partial tree with ERROR nodes | parse error (A2) |

## Java parser (affects every value on Java files)

| # | case | upstream tree | coderefinery |
|---|---|---|---|
| J1 | Files tree-sitter cannot parse cleanly (invalid code, `0_7`/`0x_1` literals, annotations before `...`) | partial tree with ERROR nodes | parse error (A2) |
| J2 | `(X) + y` / `(X) - y` with a reference type `X` (a parenthesized name is also a valid type) | GLR keeps both the binary and the cast reading and picks one by merge timing / subtree order | rule reproducing the observed picks: binary unless `y` is followed by `*`, `/` or `%` and `(X)` is not the right operand of `+`/`-` (`internal/lang/java/expr.go`, `ambiguousSignCast`). Identical on the JDK 21 sources and `testdata/java/cases/cast_ambiguity.java`; exotic shapes (e.g. a cast as the left operand of the enclosing chain) may still differ |

## Go parser (affects every value on Go files)

| # | case | upstream tree | coderefinery |
|---|---|---|---|
| G1 | Files tree-sitter cannot parse cleanly (invalid Go, a leading BOM, `make(n - 1)`/`new(f(x))` where tree-sitter-go needs a type) | partial tree with ERROR/MISSING nodes | parse error (A2) |
| G2 | `x = m[k](y)` (an ambiguous `X[i](arg)`) as the last tokens of a file without a trailing newline | `call_expression(index_expression)` (GLR picks differently at EOF) | `type_conversion_expression`, as everywhere else in a file |

## Rust parser (affects every value on Rust files)

| # | case | upstream tree | coderefinery |
|---|---|---|---|
| R1 | Files tree-sitter-rust itself cannot parse cleanly: `try!(…)` (`try` is a keyword), `$ x` (space after `$`) in `macro_rules!`, `~` in token trees, `\u{4_e}` escapes, `str![…]`, `Option<raw>`, attributes inside struct patterns, negative const arguments `T<-5>`, `S::<T> { .. }` patterns, `where (): Tr`, a bare top-level expression | partial tree with ERROR/MISSING nodes | the construct parsed as Rust means it (a `~` token, a macro, a `negative_literal`, ...) where that is unambiguous, otherwise a parse error (A2); crapper complexity can differ only inside such files |

| R2 | Test-only code outside `mod tests`: a `#[cfg(test)]` item (`mod test`, a helper fn, an impl's `#[cfg(test)]` method) or a `#[test]` fn anywhere | crapper scores its functions (it skips `mod tests` only, spec-crapper §8 #8) | not scored (`testcode.RustTestNodes`): coverage leaves its lines out of every denominator (design-monorepo §13.4), so scoring it would read 0 %. No oracle case holds such code (`crap/rust-footprints/no-coverage` passes); mutation sites in it have no owner and are dropped, as in `mod tests` |

## TypeScript / TSX / JavaScript parser (affects every value on those files)

| # | case | upstream tree | coderefinery |
|---|---|---|---|
| T1 | Files tree-sitter cannot parse cleanly: `export type * from "m"`, a bare `&` in JSX text (`<a>Docs & Guides</a>`), `a ?.5 : 1`, `useState<import("m").T[]>([])` | partial tree with ERROR/MISSING nodes | parse error (A2), except `f<typeof import("m")>()` / `f<import("m").T>()` where the comparison reading fails: reparsed as a typed call |
| T2 | Trailing same-line comment after a non-empty block in a `.js` file in a context not probed (the JS scanner's block rule is reproduced from observed cases only) | comment inside or after the block | rule of `asi.go`; only the comment's parent can differ, never a node the tools count |
| T3 | An incomplete `\u` / `\x` escape in a string or template: `"\u004"`, `"\x4"`, `` `\u004` ``, `"\u{}"` (found by the compaction tests of `escapeEnd`) | the escape does not match tree-sitter's `escape_sequence` token: `string(ERROR (UNEXPECTED '"'))` (`template_string(ERROR ...)`) | accepted: `escape_sequence` `\u` / `\x` (the backslash and the letter), the rest a `string_fragment` (`escapeEnd`, `internal/lang/typescript/lexer.go`). Only the literal's children differ; the file parses where tree-sitter recovers with ERROR (the reverse of A2). Repro: `go run ./tools/treediff` on a file holding `x = "\u004";` |

## Duplicates

| # | upstream | coderefinery | why |
|---|---|---|---|
| D3 | Every tree-sitter language always yields candidates. | A language whose hand parser is not registered yet, or that fails to parse a file, contributes no candidates from it (A2), silently. | Parsers land per language; see PARSERS.md for status. |
