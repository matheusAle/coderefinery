# monorepo-go

Permanent fixture for the monorepo model (docs/design-monorepo.md): a `go.work` with two modules,
`lib` (`example.com/mono/lib`) and `svc` (`example.com/mono/svc`, imports lib). The workspace resolves the
import, so `svc/go.mod` carries no `replace`. Only the go.work directory sees the workspace: the repo's own
`go test ./...` and `go vet ./...` skip this tree (nested modules).

```
go.work                              use ./lib ./svc
lib/lib.go                           Clamp, Round2, ToCents, PercentOf
lib/lib_test.go                      3 tests (clamp low arm, clamp in range, Round2)
svc/price.go                         Price, PriceInCents (use lib)
svc/checkout.go                      CheckoutTotal (uses Price)
svc/price_test.go                    3 tests
svc/checkout_integration_test.go     1 test behind `//go:build integration`
```

## Measure calls (one per suite)

```
coderefinery measure --project lib --suite unit -- go test ./...
coderefinery measure --project svc --suite unit -- go test ./...
coderefinery measure --project svc --suite integration --kind integration -- go test -tags integration -run TestCheckout ./...
```

Run each from the fixture root (the repository root of a git copy): measure runs the command after `--` from the
`--project` dir. A project's own `go test` covers only its own packages; the cross-module
coverage needs `-coverpkg` to name lib as well (measure adds it, design §5.3).

## Expected facts

Suites: `lib/unit` (3 tests), `svc/unit` (3 tests), `svc/integration` (1 test, invisible without the tag).

| fact | value |
|---|---|
| covered ONLY by a dependent | `ToCents` (lib, 100% from svc/unit, 0% from lib/unit) |
| arm covered ONLY by a dependent | `Clamp`'s `n > hi` arm: taken by svc's "caps the discount" test; lib's tests take the low arm and the middle (Clamp is 80% of statements in each run) |
| covered by both | `Round2` (lib's own test and svc's `Price`), `Clamp` (partly, as above) |
| covered by nobody | `PercentOf` (0% in every suite): any mutant there survives |
| covered ONLY by the integration suite | `CheckoutTotal` (svc/checkout.go): 0% in svc/unit, 100% with `-tags integration` |

Mutants (applied by hand to `lib/lib.go`):

| mutant | lib/unit | svc/unit | svc/integration |
|---|---|---|---|
| `Clamp`: `return hi` becomes `return lo` | survives | killed | survives |
| `ToCents`: `math.Round(n * 100)` becomes `math.Round(n * 10)` | survives | killed | survives |
| `PercentOf`: `* 100` becomes `* 10` (no test covers it) | survives | survives | survives |
| `Round2`: `/ 100` becomes `/ 10` | killed | killed | killed |

So the `Clamp` high-arm and `ToCents` mutants are killed only by the dependent's unit suite; the `PercentOf`
mutant is on a line no suite covers.

## Native commands used to verify

```
source harness/env.sh
cd fixtures/monorepo-go

go test ./lib/...                                 # ok
go test ./svc/...                                 # ok
go test -tags integration -v ./svc/...            # 4 tests: the 3 unit ones plus TestCheckoutAddsTheLines
go vet ./lib/... ./svc/...

# cross-module coverage, from the go.work directory: ./... spans both modules
go test -coverpkg=./... -coverprofile=cover.out ./svc/... && go tool cover -func=cover.out
# from inside svc/, ./... is only svc; name lib too
(cd svc && go test -coverpkg=example.com/mono/lib,./... ./...)
```

Observed `-coverpkg=./... ./svc/...`: `lib.ToCents` 100%, `lib.Clamp` 80%, `lib.PercentOf` 0%,
`svc.CheckoutTotal` 0% (100% with `-tags integration`). `./lib/...` alone leaves `ToCents` at 0%.
