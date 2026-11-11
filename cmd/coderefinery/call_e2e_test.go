package main

// End to end: Day 0 of design-monorepo §14. A (project, suite) call parses
// and validates, names the runner it recognises and exits 1 (P2 runs it);
// without --suite measure runs as before.

import (
	"os"
	"testing"

	"github.com/matheusAle/coderefinery/internal/measure"
	"github.com/matheusAle/coderefinery/internal/store"
)

func TestMeasureSuiteIsDayZero(t *testing.T) {
	root := copyFixture(t, "monorepo-jest", "node_modules")
	cases := []struct {
		args   []string
		stderr string
	}{
		{[]string{"--suite", "unit", "--", "npx", "jest", "--selectProjects", "unit"},
			"coderefinery: measure --suite is not implemented yet (P2): . unit would run jest (behind npx); " +
				"without --suite, measure runs every module as before\n"},
		{[]string{"--project", "test", "--suite", "integration", "--kind", "integration", "--base", "HEAD", "--affected", "--gate",
			"coverage.min=60", "--record", "--", "CI=1", "node_modules/.bin/jest", "--selectProjects", "integration"},
			"coderefinery: measure --suite is not implemented yet (P2): test integration would run jest (behind CI=1); " +
				"without --suite, measure runs every module as before\n"},
		{[]string{"--suite", "e2e", "--kind", "e2e", "--", "npm", "run", "e2e"},
			"coderefinery: measure --suite is not implemented yet (P2): . e2e would run command; " +
				"without --suite, measure runs every module as before\n"},
		{[]string{"--suite", "unit"},
			"coderefinery: " + measure.NeedsCall + "\nRun \"coderefinery measure --help\" for its flags.\n"},
		{[]string{"--project", "src", "--", "npx", "jest"},
			"coderefinery: --project needs --suite: " + measure.NeedsCall + "\nRun \"coderefinery measure --help\" for its flags.\n"},
	}
	for _, c := range cases {
		m := measureRun(t, root, c.args...)
		if m.code != 1 || m.stdout != "" || m.stderr != c.stderr {
			t.Errorf("measure %v:\n got %d %q %q\nwant 1 \"\" %q", c.args, m.code, m.stdout, m.stderr, c.stderr)
		}
	}
	if _, err := os.Stat(store.DBPath(root)); !os.IsNotExist(err) {
		t.Fatalf("a Day 0 call wrote a store: %v", err)
	}
}
