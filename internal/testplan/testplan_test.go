package testplan

// Ported from upstream tests/test_runner.py (moved from internal/mutate).

import "testing"

func TestCommandDisplayQuotesEachWordAfterItsEnv(t *testing.T) {
	c := Command{Argv: []string{"go", "test", "./a;echo no"}, Env: []string{"CI=true", "A=b c"}}
	if got := c.Display(); got != "CI=true 'A=b c' go test './a;echo no'" {
		t.Fatalf("display %q", got)
	}
}
