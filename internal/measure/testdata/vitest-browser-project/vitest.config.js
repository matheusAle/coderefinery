// A unit project and a browser project whose provider is not installed:
// Vitest cannot start, exits 1 and writes a JUnit report with no test.
import { defineConfig } from "vitest/config";

export default defineConfig({
  test: {
    projects: [
      { test: { name: "unit", environment: "node", include: ["test/**/*.test.js"] } },
      {
        test: {
          name: "browser",
          include: ["test/**/*.test.js"],
          browser: { enabled: true, provider: "playwright", instances: [{ browser: "chromium" }] },
        },
      },
    ],
  },
});
