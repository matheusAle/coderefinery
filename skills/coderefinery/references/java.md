# Java

Files: `.java`. Skipped: test directories (`test/`, `target/`, `build/`, ...).
Namespace: `package.Class`, the function name is the method name.

## measure

- Module: the nearest `pom.xml` (walked up to the root first), else the
  nearest `build.gradle` or `build.gradle.kts`.
- Maven:
  `mvn -q org.jacoco:jacoco-maven-plugin:0.8.12:prepare-agent test org.jacoco:jacoco-maven-plugin:0.8.12:report -Dmaven.test.failure.ignore=true -Dsurefire.skipAfterFailureCount=0`.
  Maven resolves the plugin; nothing to install besides Maven
  (`mvn is not installed: install Maven or pass --test-command`, exit 2).
  Results come from `target/surefire-reports/TEST-*.xml`, coverage from
  `target/site/jacoco/jacoco.xml`.
- When the effective POM already binds JaCoCo's `prepare-agent` (e.g. Apache
  Commons' `jacoco` profile), that agent is reused: no second agent, the report
  goal at the project's JaCoCo version (note: `the project binds JaCoCo's
  prepare-agent: its agent is reused`).
- Gradle: `./gradlew test jacocoTestReport --continue` (or `gradle`), results
  from `build/test-results/test/`. Without the jacoco plugin:
  `apply the jacoco plugin to get coverage, or pass --no-coverage`; without
  Gradle: `gradle is not installed: install Gradle or pass --test-command`.
- CRAP uses JaCoCo **instruction** coverage per method, matched by class and
  method name, then by the nearest line (JaCoCo's line is the first body line).
- Parent POMs between the module and the root are part of the module's inputs.
- Test ids: the test file path when it resolves
  (`src/test/java/<pkg>/<Outer>.java`), then `Outer::Inner::method`.
- Status: Maven run end to end on `fixtures/java-footprints`; Gradle sample-only.

## measure --per-test (Maven only)

- Maven with the JUnit Platform (JUnit 5, JUnit 4 through Vintage). Needs a
  JDK `javac` (`JAVA_HOME` or `PATH`); without it the module is not run:
  `per-test footprints need javac (a JDK): set JAVA_HOME or put javac on PATH`
  (exit 2). The pom is not edited: a JUnit listener is compiled under
  `.coderefinery/work/raw/java/` and put on the test classpath; it cuts one
  JaCoCo session per test, which the normal report also reads.
- No sessions (`footprints: no footprints: no per-test sessions: the JaCoCo
  agent or the listener did not run ...`): the pom sets `<argLine>` without
  `@{argLine}`, sets `additionalClasspathElements`, or runs JUnit 4 on the
  classic provider or TestNG. Fix the pom (`<argLine>@{argLine} ...</argLine>`)
  or use the JUnit Platform.
- Gradle: `Gradle has no per-test collector yet (Maven has one): level 0 data only`.
- Units are JaCoCo probes; refine's footprints section says `java probe`. Arms
  are named for if/else, switch cases and loops; a compound condition
  (`a && b`) lands on the `if`'s arms, never on an operand, and an arm without
  a probe of its own shows its tests on the next branch point.
- Targets are the calls of the `@Test` method (lambdas, helper methods of the
  test class); `x.foo()` names every `foo` of the module classes the test file
  sees. Constructors are never targets.
- Cost: about the plain run; the first run adds ~2 s compiling the listener
  and the probe-map helper. Tests run serially (Jupiter parallelism is turned
  off).

## measure --mutants

- Maven: each mutant runs
  `mvn -q test -Dsurefire.skipAfterFailureCount=0 -Djacoco.skip=true` in a
  worker copy: the full module suite, never narrowed. Kills come from the
  Surefire reports of the whole module, so cross-package findings work.
- Gradle: each mutant runs `./gradlew cleanTest test --continue` (or
  `gradle`; `cleanTest` makes the test task run even when Gradle thinks it is
  up to date) and reads `build/test-results/test/`: the full module suite,
  never narrowed.
- A package directory named `build`, `coverage`, `out`, `dist` or `target`
  (`com.acme.build`) that holds `.java` files is copied into the workers like
  any other package. `target/` at the project root never is.

## Untested arms

- Granularity `branch-count`, from JaCoCo `mb`/`cb` per line. refine prints
  one row per branch point with the count, e.g.
  `if (items.size() == 0) · 1 of 2 branches never taken`: JaCoCo does not say
  which arm, so read the line and find it yourself.

## Approximate or different

- Methods of anonymous classes in field initializers are entries.
- Constructors have no mutation sites (no owner in the function list).
- `(Foo) -y` with a reference type is mutated as a binary `-`; tree-sitter
  cannot tell it from a cast.
- Files the parser rejects contribute nothing: invalid code, `0_7`/`0x_1`
  literals, annotations before `...`.
