# Java (JVM) per-test line and branch coverage

Goal: for every test, which lines AND which branches it executes, so coderefinery can build
(a) the inverse index "branch -> tests", (b) direct targets vs transitive dependencies per test,
(c) footprint comparison between tests. Constraint: never edit pom/build files; CLI properties,
agent args and generated files under `.coderefinery/` (`.metrics/` when this was written) or `target/` are fine.

Verified hands-on on 2026-11-06: Temurin 21.0.13 (already installed under asdf, not downloaded), Maven 3.9.9
(downloaded, 10 MB), JaCoCo 0.8.12 (plugin, agent, cli, core), Surefire 3.2.5, JUnit Jupiter 5.10.2,
Pitest 1.30.2 + junit5 plugin 1.2.3. Everything lives under `.local/research/java/` (54 MB total: m2 36 MB,
tools 16 MB, proj 1.8 MB). Scratch project: `.local/research/java/proj` (QuoteService calls PricingService,
8 tests incl. a parametrized one). Helper scripts: `.local/research/java/{run.sh,env.sh,listener,probemap,scripts}`.
Legend: **[V]** verified here, **[S]** sourced/not verified.

## 1. Capability matrix

| Capability | JaCoCo agent + listener (one run) | JaCoCo per test class (`-Dtest=`) | Pitest `linecoverage.xml` | IntelliJ agent (per-test) | OpenClover |
|---|---|---|---|---|---|
| Line coverage | yes [V] | yes [V] | block -> line only by join (no line attr) [V] | yes [S] | yes [S] |
| Branch counts per line (mb/cb) | yes [V] | yes [V] | no | optional, but OFF in per-test view [S] | [S] |
| Branch ARM identity | probe index (CFG edge), finer than XML [V]; arm ordinal inside a line not exposed by API [V] | same | basic-block number per method [V] | no | conditions true/false [S, unverified per test] |
| Per test method, ONE run | yes [V] | no | yes [V] | yes (JUnit/TestNG, IntelliJ runner only) [S] | yes [S] |
| Per test class | derivable | yes [V] | derivable | derivable | Ant optimization is class level [S] |
| No edit to user build files | yes [V] | yes [V] | CLI main class, needs own classpath [V]; pitest-maven needs plugin deps in pom [S] | no (IDE) | needs `clover:setup` instrumentation [S] |
| Output format | binary `.exec` (documented, small) + XML/CSV/HTML via report | same | XML (`linecoverage.xml`) | binary `.ic` | `clover.db` (Java API) |
| Go-stdlib parse | exec: yes (about 40 lines, see 7); XML: yes (already done) | same | encoding/xml: yes | no | no |
| Cost over a normal run | about 0 (3000 tests: 6.3 s vs 6.7 s) [V] | one Maven run per class, about 5 s fixed each [V] | pitest coverage phase, 5 s for 9 tests (JVM minion) [V] | n/a | n/a |

## 2. Recommended recipe (verified): JaCoCo + a JUnit Platform listener, one Maven run, no pom edits

### 2.1 Command

```
mvn -B -q org.jacoco:jacoco-maven-plugin:0.8.12:prepare-agent test \
    -Djacoco.propertyName=crAgent \
    '-DargLine=@{crAgent},includes=demo.*,sessionid=cr' \
    -Dmaven.test.additionalClasspath=<abs>/coderefinery-pertest.jar
```

Why each part [V]:
- `prepare-agent` puts `-javaagent:...jacocoagent.jar=destfile=...` into the property named by
  `jacoco.propertyName` (default `argLine`). Writing it to `crAgent` and composing `-DargLine=@{crAgent},extra`
  lets us append agent options. The plugin's `includes`/`excludes` have NO CLI property (plugin.xml lists only
  address, append, classDumpDir, destFile, dumpOnExit, exclClassLoaders, inclBootstrapClasses,
  inclNoLocationClasses, jmx, output, port, propertyName, sessionId, skip), so `includes=` goes through argLine.
  Without `includes`, JaCoCo also instruments JUnit and Surefire classes: exec was 55 KB for 8 tests; with
  `includes=demo.*` it was 1.5 KB. Use the project's own packages (known from the source scan).
- `-Dmaven.test.additionalClasspath` (Surefire `additionalClasspathElements`, comma separated) puts the listener
  jar on the test classpath. The `META-INF/services/org.junit.platform.launcher.TestExecutionListener` entry makes
  the JUnit Platform launcher auto-register it (default behaviour, no config). Worked on first try.
- Surefire reads `argLine` as a user property only if the pom does not set `<argLine>` itself. If the pom sets it
  (common: `<argLine>@{argLine} -Xmx...</argLine>`), the same `@{...}` late-replacement idiom still works because the
  pom then expands our user property; if the pom hard-codes it without `@{argLine}`, JaCoCo's own plugin fails the
  same way, so crapper's existing coverage run has the identical limitation. [S: JaCoCo FAQ/maven docs]
- The existing aggregate `target/jacoco.exec` is NOT usable in this mode: the listener resets the agent after
  each test, so the end-of-JVM dump holds almost nothing. Rebuild the aggregate by merging per-test sessions:
  `jacococli merge` of the 8 sessions then `report --xml` gave `<line>` rows byte-identical to a plain
  `prepare-agent test report` run [V] (diff empty). Or just run the normal crapper coverage run separately.
- Parallel execution: reset/dump around a test is only valid when tests run one at a time. A project that sets
  `junit.jupiter.execution.parallel.enabled=true` in `junit-platform.properties` is overridden by adding
  `-Djunit.jupiter.execution.parallel.enabled=false` to argLine (3 x 1.5 s sleeps: 1.57 s parallel vs 4.6 s
  after override, thread name `main`) [V]. Surefire `parallel`/`forkCount>1` are fine: each fork has its own agent
  and file (the listener names files by fork number and pid).

### 2.2 Generated listener (shipped compiled; source is 60 lines)

Compiled with `javac --release 11` against junit-platform-launcher 1.10.2 and the agent runtime jar; the class
is 2.6 KB in a jar. Source (`.local/research/java/listener/src/coderefinery/PerTestJacoco.java`):

```java
public final class PerTestJacoco implements TestExecutionListener {
    private final String dir = System.getProperty("coderefinery.pertest.dir", "target/coderefinery-pertest");
    private final AtomicInteger seq = new AtomicInteger();
    private final IAgent agent = RT.getAgent();           // org.jacoco.agent.rt.RT, visible: agent jar is on the app classpath
    private OutputStream exec, index;

    private void open() throws IOException {
        if (exec != null) return;
        new File(dir).mkdirs();
        String fork = System.getProperty("surefire.forkNumber", "1") + "-" + ProcessHandle.current().pid();
        exec  = new FileOutputStream(dir + "/fork-" + fork + ".exec");
        index = new FileOutputStream(dir + "/fork-" + fork + ".tsv");
    }
    @Override public synchronized void executionStarted(TestIdentifier id) {
        if (id.isTest()) agent.reset();
    }
    @Override public synchronized void executionFinished(TestIdentifier id, TestExecutionResult r) {
        if (!id.isTest()) return;
        open();
        agent.setSessionId(id.getUniqueId());               // exec is self-describing: session id = test uniqueId
        exec.write(agent.getExecutionData(true));           // dump + reset; each call is a full stream with header
        index.write(seq + "\t" + r.getStatus() + "\t" + id.getUniqueId() + "\t"
                    + id.getLegacyReportingName() + "\t" + id.getDisplayName() + "\n");
    }
}
```

Output on the scratch project [V]: `fork-1-<pid>.exec` (1493 B for 8 tests) and `.tsv`:

```
1  SUCCESSFUL  [engine:junit-jupiter]/[class:demo.QuoteServiceTest]/[method:big()]  big()  big()
7  SUCCESSFUL  [engine:junit-jupiter]/[class:demo.PricingServiceTest]/[test-template:tiers(java.lang.String)]/[test-template-invocation:#1]  tiers(String)[1]  [1] silver
```

`jacococli execinfo` shows one `Session "<uniqueId>"` per test (concatenated headers are accepted by
ExecutionDataReader). It also showed the transitive footprint: `QuoteServiceTest.empty()` hits
`demo/PricingService` 1 of 14 probes (just its constructor, via the field initializer) while `small()` hits 5 of 14.

Delivery options for coderefinery: `go:embed` the prebuilt 2.6 KB jar (Java 11 target; build with `--release 8`
and replace `ProcessHandle` by a UUID if Java 8 projects must be supported), write it to
`.coderefinery/work/raw/java[/<slug>]/` (`.metrics/` when this was written). Shipping source and running `javac` is worse: it needs the
launcher and agent jars on the compile classpath.

### 2.3 From sessions to lines and branches

1. Parse the `.exec` in Go (section 7) and split per session, or have jacococli do it. Verified path:
   `split_exec.py` (30 lines) -> one exec per test -> `java -jar org.jacoco.cli-0.8.12-nodeps.jar report X.exec
   --classfiles target/classes --sourcefiles src/main/java --xml X.xml`. About 0.3 s per test report (JVM start
   dominated); 8 reports in 2.5 s. For thousands of tests this is too slow: parse the exec in Go and join with ONE
   analysis of the classes (see 3).
2. XML per test gives `<line nr mi ci mb cb>`, for example `small()` PricingService line 8 `mb=2 cb=1` and `empty()`
   `ci=0` on lines 5..14. The existing `ParseJacocoLines` reads these unchanged.

## 3. Branch semantics and the finest identity available

What JaCoCo counts [V on the scratch class, S for the general rule]: branches of bytecode jump/switch instructions,
including compiler generated ones. The `switch (tier)` on strings at PricingService line 8 reports 3 branches
(hash lookupswitch with 2 labels + default), the line `tier == null || tier.isEmpty()` reports 4, and the ternary
`qty > 100 ? ...` 2. try-with-resources, string-switch, enhanced-for and Kotlin null checks add synthetic
branches; JaCoCo filters some of them (try-with-resources, Kotlin, string switch partially, since 0.8.x). [S:
https://www.jacoco.org/jacoco/trunk/doc/changes.html]

The XML has only per-line counts. Finer data that exists:
- **Probe arrays** in the exec (one boolean per probe, class identified by CRC64 id + VM name). A probe sits on a
  control-flow edge (method exit, jump target, ...). This is the finest per-test fact JaCoCo records. The exec has
  no line numbers.
- **Probe -> source mapping** is not an API, but can be derived with the public `Analyzer`: analyse the class with an
  ExecutionData whose only set probe is k, and read which lines/branches become covered. Run on the scratch
  classes (`probemap/ProbeMap.java`, 0.3 s total) [V]:

```
CLASS demo/PricingService probes=14
  probe 1: price@L5[i2 b1/2]                          (qty <= 0 false-arm edge)
  probe 2: price@L6[i5 b0/0]                          (throw)
  probe 3..7: price@L5[..] price@L8[i6 b0/3]          (string-switch edges: still no branch credit alone)
  probe 8: price@L8[i2 b1/3] price@L9                 (case gold)
  probe 9: price@L8[i2 b1/3] price@L10                (case silver)
  probe 10: price@L8[i2 b1/3] price@L11               (default)
  probe 11/12: price@L11 L13 price@L14[i9 b1/2]       (qty > 100 arms)
CLASS demo/QuoteService probes=9
  probe 2: quote@L7[i2 b1/4]  probe 3: quote@L7[i5 b2/4]  probe 6/7: quote@L11[b1/2]
```

  A probe also credits all instructions and branches that must have executed before it (predecessor
  propagation), so single-probe footprints overlap and are not a partition. The mapping is stable only for the
  same class bytes (use the class id as key).
- **No per-arm ordinal API**: `ILine.getBranchCounter()` gives covered/total only; the HTML report says "1 of 2
  branches missed". Arm k of line L has no name in JaCoCo.

Finest granularity we can map to source decision nodes: per test, the set of **(class id, probe index)** hit, with
`home line` and `branch credit` derived by the single-probe analysis. A decision arm of our AST (if/else/case) is
then "the probe(s) whose single-probe footprint adds branch credit on the decision's line". It is exact for
if/else, ternary, switch labels and loops (each outcome gets its own edge probe) and approximate for compound
conditions (`a && b`, JaCoCo splits into several jumps) and synthetic branches. Fallback key when the mapping is
ambiguous: `(file, line, cb)` with the count from XML, i.e. the current `GranBranchCount`.

## 4. Alternatives

| Tool | Finding |
|---|---|
| **Pitest** [V] | Runs its own per-test coverage during the "pre scan": `--exportLineCoverage` writes `linecoverage.xml`: `<block classname method number><tests><test name=.../>`. Test names are `<class>.<JUnit uniqueId>`. Blocks are basic blocks per method (number = index in method); the XML has NO line attribute, so mapping to lines needs bytecode line tables or the `mutations.xml` rows that carry `<lineNumber>` and `<blocks>`. Branch arms are not distinguished beyond blocks. Killing attribution is already in `mutations.csv` (killingTest) and `mutations.xml`. Ran via the command-line main class with a classpath built by us (`pitest-command-line`, `pitest-junit5-plugin`, plus `junit-platform-launcher` on `--classPath`, otherwise the minion exits "UNKNOWN_ERROR"): 9 s end to end for 9 tests, coverage phase 5 s. `pitest-maven` itself needs the junit5 plugin declared as a plugin dependency in the pom [S], which we may not edit; the CLI route avoids it. Useful as a SECOND source when mutation is already running: free per-test block coverage with the exact same test ids used for kill attribution. Not enough for lines/branch counts. |
| **IntelliJ coverage agent** [S] | "Track per test coverage" works only with the IntelliJ IDEA runner and JUnit/TestNG, and "Show Coverage per Test turns branch coverage off" (JetBrains docs, https://www.jetbrains.com/help/idea/code-coverage.html). Binary `.ic` format, IDE tied. Not usable. |
| **OpenClover** [S] | Records per-test coverage in `clover.db` (`getTestHits`), supports test optimization (Ant: class level) and `showUniqueCoverage`. Needs source instrumentation (`clover:setup`), a different compiler pass and a Java API to read the db; no Go-readable format. Rejected: heavy, invasive, no verified branch-per-test data. (https://openclover.org/doc/manual/4.3.0/hacking--measuring-per-test-coverage-for-manual-tests.html) |
| **Gradle** [S, Gradle not installed here] | `jacoco` plugin adds the agent to the `test` task; `./gradlew test --tests 'pkg.Foo'` for per-class runs, and the same listener works through Gradle's JUnit Platform because the listener is discovered by ServiceLoader from the test runtime classpath. To add the jar without editing build files use an init script (`--init-script`, a file we generate under `.coderefinery/work/raw/`) doing `allprojects { tasks.withType(Test) { classpath += files(listenerJar); jvmArgs(...) } }`, and `-Pxxx` cannot add the agent by itself. Dump location: `build/jacoco/test.exec`. Unverified. |
| **JaCoCo `jmx` / `output=tcpserver`** [S] | Agent options `jmx=true` exposes `org.jacoco:type=Runtime` MBean (`dump(boolean reset)`, `reset()`, `setSessionId`). `output=tcpserver,address=...,port=...` lets a client dump/reset over TCP (jacococli `dump`). Both need an external actor timed to test boundaries, which Go cannot know in real time; the in-process listener is simpler and race free. |

## 5. Per-class fallback (verified)

`mvn -q org.jacoco:jacoco-maven-plugin:0.8.12:prepare-agent test -Dtest=QuoteServiceTest -Djacoco.destFile=target/cls-QuoteServiceTest.exec`
[V]: 5.4 s wall each for the 3-test class (5.3 s for the whole suite): the cost is Maven + Surefire startup, so N
classes costs about N x (5 s + test time) on a small module; JaCoCo overhead is nil. Output is a normal exec/XML;
class-level footprints only (a class's tests are merged) which cannot split direct from transitive per method but
can per class. Use it when the project is JUnit 4 on the classic provider, TestNG, or when the listener cannot be
injected (hard-coded `<argLine>` without `@{argLine}`, custom Surefire provider).

Note for JUnit 4 [S]: Surefire's JUnit4 provider registers `RunListener`s only through pom
`<properties><property><name>listener</name>` which has no CLI property, so the per-test listener only works through
the JUnit Platform (JUnit 5, or JUnit 4 via junit-vintage-engine). TestNG likewise needs the pom `listener`
property or a `META-INF/services/org.testng.ITestNGListener` entry on the classpath (TestNG supports ServiceLoader
listeners [S: https://testng.org/#_listeners_testnglistener]); not tried here.

## 6. Mapping test ids to Surefire ids

JUnit Platform `uniqueId` is the session id and the key in the TSV; Surefire XML has `classname` + `name`.
Observed [V]:

| Test | Surefire testcase | listener `legacyReportingName` | `displayName` | uniqueId tail |
|---|---|---|---|---|
| plain | `classname=demo.QuoteServiceTest name=big()` | `big()` | `big()` | `[class:demo.QuoteServiceTest]/[method:big()]` |
| parametrized | name `tiers(String)[1]` | `tiers(String)[1]` | `[1] silver` | `[test-template:tiers(java.lang.String)]/[test-template-invocation:#1]` |

Join rule: classname = FQCN from the `[class:...]` segment (nested: `[nested-class:Inner]` segments are appended
with `$`); name = `legacyReportingName`, which matches the Surefire `name` attribute for both shapes (it also keeps the
`(String)` parameter list that `[method:tiers(java.lang.String)]` expands). That is exactly the `Outer$Inner` +
trailing `[n]` handling already in design-tests.md section on Surefire. Pitest uses `<classname>.<uniqueId>`, so strip
the class prefix before comparing. Dynamic tests (`@TestFactory`) produce `[dynamic-test:#n]` uniqueIds and
Surefire names such as `factory()[1]`; the legacy name tracks them [S: JUnit 5 docs]. Do not rely on displayName
(user text, can repeat).

## 7. Go stdlib reader for the exec format (verified against real files)

Big-endian. Stream = blocks:
- `0x01` header: magic `0xC0C0` + version `0x1007` (bytes `01 c0 c0 10 07`). It may repeat (append mode, our
  concatenated dumps).
- `0x10` session info: UTF id (u16 len + bytes), start i64, dump i64. The session id is the test uniqueId.
- `0x11` execution data: class id i64 (CRC64 of class bytes), UTF VM name (`demo/PricingService`), probes as a
  varint count then `ceil(n/8)` bytes, bit i of byte i/8 (LSB first).
Skip classes whose probes are all false (a dump lists every loaded instrumented class) and classes outside the
project. 8 sessions = 1.5 KB; 3000 sessions = 640 KB; the TSV is about 150 B per test. `encoding/binary` and
`bufio` suffice. A reference parser is `.local/research/java/scripts/split_exec.py`.

Mapping probes to lines still needs JaCoCo's class analyser (section 3), which is Java. Options for the Go CLI:
(a) run `jacococli report` per test from the split exec (simple, 0.3 s each, fine for under about 300 tests or per
class), (b) ship a second tiny helper in the same jar (`ProbeMap`-like, using `org.jacoco.core` pulled from the
plugin's resolved artifacts: `~/.m2/.../org.jacoco.core-0.8.12.jar` + ASM) and run it once per module to emit
`class id -> probe -> (line, branch credit)` JSON; then all per-test queries are bit tests in Go.

## 8. Gotchas

1. Reset/dump consumes the aggregate: the end-of-run `jacoco.exec` is empty-ish. Keep crapper's coverage run separate
   or merge sessions [V].
2. Class initialisers and shared fixtures: `<clinit>`/static state of a production class is credited to the first test
   that loads it (and `@BeforeAll`/`@BeforeEach` run after our reset? `executionStarted(test)` fires BEFORE
   `@BeforeEach` but AFTER `@BeforeAll`, so class-level setup coverage is dropped, per-test setup is included). To
   attribute `@BeforeAll` work, also dump on the container's start/finish into a pseudo session.
3. Parallel test execution invalidates attribution; force it off with `-Djunit.jupiter.execution.parallel.enabled=false`
   [V] (JUnit 4 parallel via Surefire `parallel` is a Surefire property, `-Dparallel=none -DthreadCount=1` [S]).
4. Without `includes=` the exec carries JUnit/Surefire classes (7 KB per test instead of 0.2 KB) [V].
5. Test classes themselves are in the exec (`demo/QuoteServiceTest`); drop them by path (src/test) before computing a
   footprint, otherwise every test has a private "direct target".
6. Repeated/parameterized tests produce one session each with distinct ids [V]; `@Nested` tests are separate classes.
7. Tests that spawn other JVMs (Testcontainers, process forks) or use other class loaders lose coverage: JaCoCo
   `exclClassLoaders=sun.reflect.DelegatingClassLoader:javax.management.remote.rmi.NoCallStackClassLoader` is the
   default; `inclNoLocationClasses` for generated classes [S].
8. Stale `target/test-classes` are used by pitest and Surefire alike: my first pitest run executed a deleted test
   (`SlowTest`) [V]. `mvn test` recompiles; pitest CLI does not.
9. Default JaCoCo `append=true`: `jacoco.exec` from the previous run accumulates; crapper already deletes it.
10. Failures: `executionFinished` fires for failing tests too; use `r.getStatus()` (ABORTED/FAILED) to decide whether a
    failed test's footprint counts (it should not feed kill attribution).
11. Maven needs `-Dmaven.test.failure.ignore=true` if a test is red, otherwise the build stops before the report goal
    (seen: first scratch run, `big` failed and no `target/site` was produced) [V].
12. Maven `-q` hides the "Tests run" lines; Surefire XML under `target/surefire-reports` is still written.

## 9. Cost numbers

| Run (scratch project, 8 tests / 3008 tests) | Wall |
|---|---|
| plain `prepare-agent test` 8 tests | 3.9 to 5.5 s (Maven + fork dominate) |
| with per-test listener 8 tests | 3.9 to 5.1 s |
| 3000 `@RepeatedTest` plain / with listener | 6.7 and 9.3 s (first, cold) / 6.3 s |
| per-class run (`-Dtest=`) | 5.4 s each |
| `jacococli report` per test | about 0.3 s each |
| pitest coverage + mutation, 9 tests | 9 s |
| exec size | 0.2 KB/test with `includes`, 7 KB/test without |

(Small-project timings, noise about 1 s; a real module scales with its own test time, the listener adds a dump of
only the loaded instrumented classes per test.)

## 10. Recommendation for coderefinery

1. **Primary**: one Maven run with `prepare-agent` + the embedded JUnit Platform listener jar + `argLine` composition
   (section 2). It needs no pom edit, works with JUnit 5 and JUnit 4 via Vintage, adds essentially no run time, and
   yields a session per test whose id joins Surefire results by `legacyReportingName`. Parse the exec in Go; get
   line/branch-count per test either by `jacococli report` for small suites or by a one-shot probe map helper
   (section 7b) for exact per-test branch arms. Always pass `includes=` for the project packages and force
   Jupiter parallelism off.
2. **Branch identity in the data model**: store `(classId, probeIndex)` hits per test plus the derived
   `(file, line, branchCreditMask)`; keep `(file, line, cb)` as the lossy fallback already used (`GranBranchCount`).
   Document that JaCoCo arms = CFG edges, not AST nodes (compound conditions and synthetic branches are
   approximate).
3. **Fallback tiers** (as documented in design-tests): (i) per-class `-Dtest=` runs with plain JaCoCo XML when the
   listener cannot be injected (hard-coded argLine, JUnit 4 classic, TestNG, custom providers); (ii) Gradle through
   a generated init script (unverified, test before promising); (iii) no per-test data: report "line/branch counts
   only".
4. **Mutation overlap**: kill attribution from pitest/our mutator already carries test ids; when pitest is the mutation
   engine reuse `linecoverage.xml` block coverage as a cross-check, not as the primary source (no lines, no counts).
5. **Transitive vs direct**: with the per-test footprint, a test's direct target = production classes named in the test
   class (imports/instantiations) or the class under `src/main` matching the test name; everything else hit is
   transitive. Demonstrated: `QuoteServiceTest.empty()` reaches `PricingService.<init>` only (1 of 14 probes), while
   `small()` also executes its pricing branches. Compare footprints by Jaccard on probe sets, restricted to
   non-direct classes, then cross with kill sets.

## Sources (non-verified claims)

- JaCoCo agent options, JMX, tcpserver, dump/reset: https://www.jacoco.org/jacoco/trunk/doc/agent.html
- JaCoCo exec file format: https://www.jacoco.org/jacoco/trunk/doc/exec.html and `ExecutionDataReader` in jacoco-core
- JaCoCo Maven goals and argLine / late property evaluation: https://www.jacoco.org/jacoco/trunk/doc/prepare-agent-mojo.html
- JaCoCo filters and changelog: https://www.jacoco.org/jacoco/trunk/doc/changes.html
- Surefire `additionalClasspathElements` (user property `maven.test.additionalClasspath`) and JUnit Platform provider:
  https://maven.apache.org/surefire/maven-surefire-plugin/test-mojo.html
- JetBrains per-test coverage: https://www.jetbrains.com/help/idea/code-coverage.html
- OpenClover per-test coverage: https://openclover.org/doc/manual/4.3.0/hacking--measuring-per-test-coverage-for-manual-tests.html
- Pitest: https://pitest.org/quickstart/commandline/ (export options verified by running 1.30.2)
