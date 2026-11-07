package org.junit.platform.launcher;

import org.junit.platform.engine.TestExecutionResult;

/** Compile-time stand-in for the JUnit Platform type (javac -implicit:none never emits it). */
public interface TestExecutionListener {
    default void executionStarted(TestIdentifier id) {
    }

    default void executionFinished(TestIdentifier id, TestExecutionResult result) {
    }
}
