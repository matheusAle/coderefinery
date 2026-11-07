package org.junit.platform.launcher;

/** Compile-time stand-in for the JUnit Platform type (javac -implicit:none never emits it). */
public class TestIdentifier {
    public boolean isTest() {
        return false;
    }

    public String getUniqueId() {
        return null;
    }

    public String getLegacyReportingName() {
        return null;
    }
}
