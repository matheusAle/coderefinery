package coderefinery.footprints;

import java.io.FileOutputStream;
import java.io.IOException;
import java.lang.reflect.Method;
import java.nio.channels.FileLock;
import java.nio.charset.StandardCharsets;
import java.util.Optional;

import org.junit.platform.engine.TestExecutionResult;
import org.junit.platform.launcher.TestExecutionListener;
import org.junit.platform.launcher.TestIdentifier;

/**
 * coderefinery per-test footprints (docs/design-footprints.md §6d): around every
 * test, dumps and resets the JaCoCo agent of this JVM into the agent's own exec
 * file. A test's session is named "class TAB legacy name TAB unique id"; what
 * runs outside tests (class loading, @BeforeAll, @AfterAll) goes to the session
 * "coderefinery-outside", so the merged file still holds the whole run and the
 * normal JaCoCo report stays whole. Registered through META-INF/services; it
 * does nothing without -Dcoderefinery.footprints.dir. JaCoCo and JUnit types
 * beyond the three in the signatures are reached by reflection, so this
 * compiles against stubs.
 */
public final class PerTestListener implements TestExecutionListener {
    static final String OUTSIDE = "coderefinery-outside";

    private final String dir = System.getProperty("coderefinery.footprints.dir");
    private Object agent;
    private Method setSessionId;
    private Method getExecutionData;
    private boolean started;

    private boolean ready() {
        if (started) {
            return agent != null;
        }
        started = true;
        if (dir == null) {
            return false;
        }
        try {
            Class<?> rt = Class.forName("org.jacoco.agent.rt.RT");
            Class<?> api = Class.forName("org.jacoco.agent.rt.IAgent");
            setSessionId = api.getMethod("setSessionId", String.class);
            getExecutionData = api.getMethod("getExecutionData", boolean.class);
            agent = rt.getMethod("getAgent").invoke(null);
            setSessionId.invoke(agent, OUTSIDE);
            String runtime = "localRepository=" + System.getProperty("localRepository", "") + "\n"
                    + "java.home=" + System.getProperty("java.home", "") + "\n";
            write(dir + "/runtime.txt", runtime.getBytes(StandardCharsets.UTF_8), false);
        } catch (Exception | LinkageError e) {
            System.err.println("coderefinery: no per-test footprints: no JaCoCo agent (" + e + ")");
            agent = null;
        }
        return agent != null;
    }

    private static void write(String path, byte[] data, boolean append) throws IOException {
        try (FileOutputStream out = new FileOutputStream(path, append); FileLock lock = out.getChannel().lock()) {
            out.write(data);
        }
    }

    /** Dumps (and resets) what ran since the last cut as session id. */
    private synchronized void cut(String id) {
        if (!ready()) {
            return;
        }
        try {
            setSessionId.invoke(agent, id);
            byte[] data = (byte[]) getExecutionData.invoke(agent, true);
            setSessionId.invoke(agent, OUTSIDE);
            write(dir + "/jacoco.exec", data, true);
        } catch (Exception e) {
            System.err.println("coderefinery: cannot dump the footprint of " + id + ": " + e);
        }
    }

    @Override
    public void executionStarted(TestIdentifier id) {
        if (id.isTest()) {
            cut(OUTSIDE);
        }
    }

    @Override
    public void executionFinished(TestIdentifier id, TestExecutionResult result) {
        if (id.isTest()) {
            cut(className(id) + "\t" + id.getLegacyReportingName() + "\t" + id.getUniqueId());
        }
    }

    /** The class of a MethodSource or ClassSource, "" for other sources. */
    private static String className(TestIdentifier id) {
        try {
            Object source = ((Optional<?>) TestIdentifier.class.getMethod("getSource").invoke(id)).orElse(null);
            if (source != null) {
                return (String) source.getClass().getMethod("getClassName").invoke(source);
            }
        } catch (Exception e) {
            // a source without a class (a dynamic test's URI): the unique id names it
        }
        return "";
    }
}
