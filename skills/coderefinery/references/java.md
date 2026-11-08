# Java

Files: `.java`. Skipped: test directories (`test/`, `target/`, `build/`, ...).
Namespace: `package.Class`, the function name is the method name.

## crap and mutate: coverage (Maven only)

- Per nearest `pom.xml`:
  `mvn -q org.jacoco:jacoco-maven-plugin:0.8.12:prepare-agent test org.jacoco:jacoco-maven-plugin:0.8.12:report`.
  Maven resolves the plugin; nothing to install besides Maven.
- Coverage per method is JaCoCo **instruction** coverage, matched by class and
  method name, then by the nearest line (JaCoCo's line is the first body line).
- `target/site/jacoco/jacoco.xml` is read only at the root and one or two
  directories below. Deeper modules are measured but not read.
- A malformed JaCoCo XML stops the run (exit 1).
- mutate runs `mvn -q test -DexcludeTags=no-mutate`: tests tagged `no-mutate`
  never run against mutants.
- Gradle: crap and mutate have no Gradle plan (upstream). Pass
  `--coverage-command` (it must leave `target/site/jacoco/jacoco.xml`) and, for
  mutate, `--test-command`.
- A package directory named `build`, `coverage`, `out`, `dist` or `target`
  (`com.acme.build`) is left out of the worker copy (upstream), so mutants that
  need it are false KILLED (`· by <build>` with `--attribute`). Add
  `--fix-overlay` (on with `--attribute`): it links such a directory when it
  holds `.java` files. `target/` at the project root is never linked.
- stderr `Java coverage exited <n> in <module>. Java coverage will score 0%.`
  means a failed build or tests.

## coderefinery test

- Maven: the same JaCoCo goals plus `-Dmaven.test.failure.ignore=true
  -Dsurefire.skipAfterFailureCount=0`; results from `target/surefire-reports/TEST-*.xml`.
  When the effective POM already binds JaCoCo's `prepare-agent` (e.g. Apache
  Commons' `jacoco` profile), that agent is reused: no second agent, the report
  goal at the project's JaCoCo version, no `-P!jacoco` needed.
- Gradle: `./gradlew test jacocoTestReport --continue`, results from
  `build/test-results/test/`. Without the jacoco plugin:
  `apply the jacoco plugin to get coverage, or pass --no-coverage`.
- Missing tools: `mvn is not installed: install Maven or pass --test-command`,
  `gradle is not installed: install Gradle or pass --test-command`.
- Test ids: the test file path when it resolves (`src/test/java/<pkg>/<Outer>.java`),
  then `Outer::Inner::method`.
- `mutate --attribute` runs the full module suite. Gradle attribution needs
  `--test-command`.
- Status: sample-only (parsers tested on recorded reports; the runner is not
  run in CI).

## Test footprints (`test --footprints`)

- Maven with the JUnit Platform (JUnit 5, JUnit 4 through Vintage). Needs a
  JDK `javac` (`JAVA_HOME` or `PATH`; else exit 1 naming it). The pom is not
  edited: a JUnit listener is compiled into `.metrics/tests/java/footprints/`
  and put on the test classpath; it cuts one JaCoCo session per test into
  `.metrics/tests/java/coverage/jacoco.exec`, which the normal report also reads
  (same `jacoco.xml` as a plain run).
- No sessions (`java .: no footprints: no per-test sessions ...`): the pom sets
  `<argLine>` without `@{argLine}`, sets `additionalClasspathElements`, or runs
  JUnit 4 on the classic provider or TestNG. Fix the pom (`<argLine>@{argLine} ...</argLine>`)
  or use the JUnit Platform. Gradle: `no footprints: Gradle footprints not supported yet (Maven only)`.
- Units are JaCoCo probes (`<class id>:<probe>`); the header says `(java probe)`.
  `arms.edn` names the decision and arm for if/else, switch cases and loops; a
  compound condition (`a && b`) lands on the `if`'s arms, never on an operand,
  and an arm without a probe of its own shows its tests on the next decision.
- Targets are the calls of the `@Test` method (lambdas, helper methods of the
  test class); `x.foo()` names every `foo` of the module classes the test file
  sees. Constructors are never targets.
- `mutate --attribute` needs nothing extra: kills come from the Surefire
  reports of the whole module, so cross-package findings work.
- Cost: about the plain run; the first run adds ~2 s compiling the listener
  and the probe-map helper. Tests run serially (Jupiter parallelism is turned off).

## Branches

- Granularity `branch-count`, from JaCoCo `mb`/`cb` per line:
  `1 of 4 branches missed`. It gives the line and the count, not the arm: read
  the line and find the arm yourself.

## Approximate or different

- Methods of anonymous classes in field initializers are entries.
- Constructors have no mutation sites (no owner in crap's function list).
- `(Foo) -y` with a reference type is mutated as a binary `-`; tree-sitter
  cannot tell it from a cast.
- Files the parser rejects contribute nothing: invalid code, `0_7`/`0x_1`
  literals, annotations before `...`.
