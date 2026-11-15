# monorepo-java

Permanent fixture for the monorepo model (docs/design-monorepo.md): a Maven reactor (aggregator `pom.xml`)
with modules `core` (`mono.core.MathX`) and `app` (`mono.app`, depends on `core`). Surefire runs `*Test`,
failsafe runs `*IT`, JaCoCo is bound in the parent for both (`target/jacoco.exec` for unit,
`target/jacoco-it.exec` for integration).

```
pom.xml                                         aggregator + shared plugins (surefire/failsafe 3.6.1, JaCoCo 0.8.12)
core/src/main/java/mono/core/MathX.java         clamp, round2, toCents, percentOf
core/src/test/java/mono/core/MathXTest.java     3 tests (clamp low arm, clamp in range, round2)
app/src/main/java/mono/app/Pricing.java         price, priceInCents (use MathX)
app/src/main/java/mono/app/Checkout.java        total (uses Pricing)
app/src/test/java/mono/app/PricingTest.java     3 unit tests (surefire)
app/src/test/java/mono/app/CheckoutIT.java      1 integration test (failsafe)
```

The parent pins plugin versions that exist in the repo-local Maven repository (`.local/m2`) so everything runs
with `-o`. The jar plugin is switched off (`default-jar` phase none): its dependencies are not in that
repository, and the reactor hands `app` core's `target/classes` anyway.

## Measure calls (one per suite)

```
coderefinery measure --project core --suite unit -- mvn -o -q test
coderefinery measure --project app  --suite unit -- mvn -o -q -f ../pom.xml -pl app -am test -Dtest=PricingTest -Dsurefire.failIfNoSpecifiedTests=false
coderefinery measure --project app  --suite integration --kind integration -- mvn -o -q -f ../pom.xml -pl app -am verify \
    -Dtest=NoSuchTest -Dsurefire.failIfNoSpecifiedTests=false -Dit.test=CheckoutIT -Dit.failIfNoSpecifiedTests=false
```

Run each from the fixture root (the repository root of a git copy): measure runs the command after `--` from the
`--project` dir, so `app` needs the reactor (`-f ../pom.xml`): `-am` builds `core` first (its
classes), `-Dtest=` keeps core's own tests out of app's suites, and the `-Dit.test` filter keeps the failsafe run
to the one IT.

## Expected facts

Suites: `core/unit` (3 tests), `app/unit` (3 tests), `app/integration` (1 test).

| fact | value |
|---|---|
| covered ONLY by a dependent | `MathX.toCents`: covered by app's `priceInCentsConvertsThePrice`, by no core test (core's own report: 2 of 4 methods covered, `toCents` and `percentOf` missed) |
| arm covered ONLY by a dependent | `clamp`'s `n > hi` arm (`return hi;`): taken by app's `priceCapsTheDiscountAt50Percent`; core's tests take the low arm and the middle |
| covered by both | `round2` (core's own test and app's `price`), `clamp` (core: low arm and middle; app: high arm and middle) |
| covered by nobody | `percentOf`: any mutant there survives every suite |
| covered ONLY by the integration suite | `Checkout.total`: missed in app/unit, covered by `CheckoutIT` |

Mutants (applied by hand to `core/src/main/java/mono/core/MathX.java`; each command above run once per suite):

| mutant | core/unit | app/unit | app/integration |
|---|---|---|---|
| `clamp`: `return hi;` becomes `return lo;` | survives | killed | survives |
| `toCents`: `Math.round(n * 100)` becomes `Math.round(n * 10)` | survives | killed | survives |
| `percentOf`: `* 100` becomes `* 10` (no test covers it) | survives | survives | survives |
| `round2`: `/ 100.0` becomes `/ 10.0` | killed | killed | killed |

So the `clamp` high-arm and `toCents` mutants are killed only by the dependent's unit suite; the `percentOf`
mutant is on a line no suite covers.

## Native commands used to verify

```
source harness/env.sh
export PATH="$REPO_ROOT/.local/tools/maven/bin:$PATH"
export MAVEN_OPTS="-Dmaven.repo.local=$REPO_ROOT/.local/m2"
cd fixtures/monorepo-java

mvn -o verify          # core 3 tests, app 3 tests (surefire) + 1 (failsafe), JaCoCo reports in each target/site

# core's coverage by its own tests: core/target/site/jacoco/jacoco.csv (after `mvn -o -pl core verify`)
# core's coverage by APP's tests: report core's classes from app's exec file
mvn -o -pl core org.jacoco:jacoco-maven-plugin:0.8.12:report -Djacoco.dataFile=$PWD/app/target/jacoco.exec
#   -> core/target/site/jacoco/jacoco.csv: MathX methods covered 3 (clamp, round2, toCents), missed 1 (percentOf)

# union across modules (app's report-aggregate walks its dependencies' exec files)
mvn -o verify org.jacoco:jacoco-maven-plugin:0.8.12:report-aggregate -pl app -am
#   -> app/target/site/jacoco-aggregate/jacoco.csv: group app/core, MathX 1 line missed (percentOf)
```

The unit run writes `target/jacoco.exec` in each module; the exec file of `app` also holds the probes of the
`core` classes it loaded, which is what makes the dependent's coverage of core readable.
