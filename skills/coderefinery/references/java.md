# Java

Files: `.java`. Skipped: test directories (`test/`, `target/`, `build/`, ...).
Namespace: `package.Class`, the function name is the method name.

## Picking the calls

- Projects: Maven `<modules>` of the reactor POM, Gradle `include(...)` in
  `settings.gradle[.kts]`. A sibling module resolves only inside a reactor or
  a Gradle build, so run a module's tests through the build root, either
  from the root (`--project .`) or from the module dir with `-f ../pom.xml`.
- Maven suites: Surefire unit tests (`test`), and Failsafe integration tests
  (`*IT`, `IT*`, `*ITCase`) when the POM binds the failsafe plugin: they run
  only at `verify`. Call them separately with `-Dtest=` / `-Dit.test=`
  filters, or once with `verify` and no `--kind`.
- Gradle suites: each test task (`test`, `integrationTest`, JVM Test Suites
  in `testing { suites { ... } }`): one call per task, `./gradlew
  :app:integrationTest`.
- Example (a reactor with `core` and `app`; app depends on core):
  ```
  coderefinery measure --suite unit -- ./mvnw -q -pl core,app -am test
  coderefinery measure --project app --suite integration --kind integration -- ./mvnw -q -f ../pom.xml -pl app -am verify -Dtest=NoSuchTest -Dsurefire.failIfNoSpecifiedTests=false
  coderefinery measure --suite integration --kind integration -- ./gradlew :app:integrationTest
  ```

## The command you pass and what measure adds

- Maven (`mvn`, `./mvnw`): JaCoCo's `prepare-agent` (and
  `prepare-agent-integration` when the goals reach `verify`) before your
  first goal, `-Dmaven.test.failure.ignore=true
  -Dsurefire.skipAfterFailureCount=0` after your arguments, then a
  `jacoco:report` over every module of the reactor. Results come from every
  `target/surefire-reports` and `target/failsafe-reports` under the project
  dir. Nothing to install besides Maven.
- When the effective POM already binds JaCoCo's `prepare-agent` (e.g. Apache
  Commons' `jacoco` profile), that agent is reused: no second agent, the report
  goal at the project's JaCoCo version (note: `the project binds JaCoCo's
  prepare-agent: its agent is reused`).
- A module run alone (`mvn test` inside `app`) resolves its siblings from
  `~/.m2`, not the working tree: mutants of `core` then never reach app's
  tests. Run the reactor (`-pl app -am`).
- Gradle (`gradle`, `./gradlew`): a generated JaCoCo init script (`-I`) for
  every test task the command names, `--continue`, and `--tests` filters when
  the call narrows. Test tasks are `test`, names ending in `Test`, and
  `check` / `build` (meaning `test`). Results come from
  `build/test-results/<task>` of every project.
- CRAP uses JaCoCo **instruction** coverage per method, matched by class and
  method name, then by the nearest line (JaCoCo's line is the first body line).
  Each module's report names its own classes, whichever module's tests ran
  them, so a dependent's tests count for core.
- Test ids: the test file path when it resolves
  (`src/test/java/<pkg>/<Outer>.java`), then `Outer::Inner::method`.
- Status: Maven run end to end on `fixtures/java-footprints` and
  `fixtures/monorepo-java`; Gradle is checked by its command line only.

## measure --per-test (Maven only)

- Maven with the JUnit Platform (JUnit 5, JUnit 4 through Vintage). Needs a
  JDK `javac` (`JAVA_HOME` or `PATH`); without it the suite is not run:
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
  test class); `x.foo()` names every `foo` of the repository's main classes
  the test file sees. Constructors are never targets.
- A JVM a test starts (`ProcessBuilder("java", ...)`) has no JaCoCo agent: its
  code is not in the footprint nor the coverage. Call the code in-process to
  cover it.
- Cost: about the plain run; the first run adds ~2 s compiling the listener
  and the probe-map helper. Tests run serially (Jupiter parallelism is turned
  off).

## measure --mutants

- Each mutant runs the call's own command in a worker copy of the repository,
  without `-Dmaven.test.failure.ignore` (the verdict reads the exit code).
  Maven workers run the reactor with `-pl <owner> -am`, so a mutant of `core`
  reaches app's tests. With footprints it is narrowed with `-Dtest=` (Surefire)
  and `-Dit.test=` (Failsafe), Gradle with `--tests`; a survivor is re-run
  with the whole suite.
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
