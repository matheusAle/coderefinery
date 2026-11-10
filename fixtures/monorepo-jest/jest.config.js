// Two Jest projects. Only integration has a project-only ignore pattern:
// test/integration/flaky/ is excluded there and would fail if it ran.
module.exports = {
  projects: [
    {
      displayName: "unit",
      testMatch: ["<rootDir>/test/unit/**/*.test.js"],
    },
    {
      displayName: "integration",
      testMatch: ["<rootDir>/test/integration/**/*.test.js"],
      testPathIgnorePatterns: ["/node_modules/", "<rootDir>/test/integration/flaky/"],
    },
  ],
};
