package measure

import (
	"regexp"
	"strings"
	"testing"
)

// 2026-11-09 re-benchmark, bug 7 (ts-pattern helpers.test.ts): a Jest test
// with an empty title, `it(”)` in describe('IntersectObjects'), has the id
// <file>::helpers::IntersectObjects and Jest's full name
// "helpers IntersectObjects " (the describe path and the title joined by
// spaces). The selected run's --testNamePattern ended with "IntersectObjects$",
// Jest skipped the test and the head stored it as skipped. The pattern
// matches a full name whatever its title, empty ones included.
func TestNodeSelectionMatchesTestsWithAnEmptyTitle(t *testing.T) {
	for _, tool := range []string{"jest", "vitest"} {
		p := &Plan{Tool: tool, Steps: []Step{{Argv: []string{"npm", "test", "--"}}}}
		env := Env{Root: "/r", Module: Module{Lang: "typescript", Dir: "/r", Rel: "."}}
		nodeSelect(p, env, []string{"tests/helpers.test.ts::helpers::IntersectObjects", "tests/top.test.ts", "tests/a.test.ts::a::b c"}, nil)
		var pattern string
		for _, a := range p.Steps[0].Argv {
			if v, ok := strings.CutPrefix(a, "--testNamePattern="); ok {
				pattern = v
			}
		}
		re, err := regexp.Compile("(?i)" + pattern) // Jest: new RegExp(pattern, 'i')
		if err != nil {
			t.Fatalf("%s: %q: %v", tool, pattern, err)
		}
		for name, want := range map[string]bool{"helpers IntersectObjects ": true, "": true, "a b c": true,
			"helpers IntersectObjects": true, "helpers other": false, "a b c d": false} {
			if re.MatchString(name) != want {
				t.Errorf("%s: %q matches full name %q: %v, want %v", tool, pattern, name, !want, want)
			}
		}
		if !strings.HasPrefix(strings.Join(p.Steps[0].Argv, " "), "npm test -- tests/") {
			t.Errorf("smoke: the files come first: %q", p.Steps[0].Argv)
		}
	}
}
