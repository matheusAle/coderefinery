package refine

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// docs/design-monorepo.md §13.12: api's suite covers core's clamp and
// to_cents; under mutants.scope project its mutants run mutated api's files
// only, so api's test kills nothing for want of core's sites, not for want
// of asserting. It is not judged (listed with the call that judges it), the
// kills and footprints sections say what crosses projects only under
// covered, and "tested by dependents only" (coverage alone) stays. Under
// covered, the same empty run is zero-kill.
func TestProjectScopedSuiteIsNotJudgedOnTheOtherProjectsItRuns(t *testing.T) {
	coreTest, apiTest := pyTest("core/tests/test_core.py", "test_x"), pyTest("api/tests/test_price.py", "test_y")
	world := func(scope string, apiCov *covRows) *world {
		w := monoWorld(t)
		seed(t, w,
			suiteRun{project: "core", name: "unit", tests: []store.Test{coreTest},
				cov:     &covRows{hit: []int{1, 2, 3, 4, 6, 9, 10, 17}, taken: []string{"2>3", "2>4", "4>6"}},
				mutants: []store.Mutant{clampMutant("m1", 2, 20, coreTest.Key)}},
			suiteRun{project: "api", name: "unit", scope: scope, tests: []store.Test{apiTest}, cov: apiCov, mutants: []store.Mutant{}})
		return w
	}
	crosses := &covRows{hit: []int{1, 2, 4, 6, 13, 14}, taken: []string{"2>4", "4>6"}}
	sections := func(res *Result) map[string]report.Section {
		out := map[string]report.Section{}
		for _, s := range res.Text {
			out[s.Name] = s
		}
		return out
	}

	scoped := run(t, world(config.ScopeProject, crosses), nil)
	rows, left := killsOf(t, scoped)
	if !reflect.DeepEqual(rows, []string{"core/tests/test_core.py::test_x kills=1"}) || !reflect.DeepEqual(left[scopeWhy], []string{apiTest.Key}) {
		t.Fatalf("project scope: rows %q, left out %v", rows, left)
	}
	if got := gapKeys(scoped, findings.ZeroKill); len(got) != 0 {
		t.Errorf("project scope: zero-kill %v, want none", got)
	}
	sec := sections(scoped)
	wantRow := []string{"", apiTest.Key, "kills nothing in api and runs other projects' code api unit did not mutate: " +
		"coderefinery measure --project api --suite unit --mutants --mutants-scope covered -- <command>"}
	if s := sec[scopeWhy]; s.Title != "Tests judged only within their project" || s.Table == nil || !reflect.DeepEqual(s.Table.Rows, [][]string{wantRow}) ||
		s.Summary != "1 test of 1 suite that mutated only its own project (mutants.scope project) kills nothing there; "+
			"not judged until --mutants-scope covered runs the other projects' sites it runs" {
		t.Errorf("not-judged section %+v", s)
	}
	wantLine := "mutants.scope project: api unit mutated its own project's files only; unique, shadowed and levels across projects " +
		"are judged only when it is measured with --mutants-scope covered"
	if lines := sec[Kills].Lines; !reflect.DeepEqual(lines, []string{wantLine}) {
		t.Errorf("kills lines\n got %q\nwant %q", lines, wantLine)
	}
	if got, want := gapTexts(t, scoped, findings.DependentsOnly), []string{
		"mcore/to_cents: tested by dependents only: core to_cents ← api unit: push a test down into core"}; !reflect.DeepEqual(got, want) {
		t.Errorf("dependents only is coverage alone and stays: %v, want %v", got, want)
	}

	// smoke: under covered (no scope in the run's key, as every run before
	// the scope) the empty run is zero-kill, with no line or section
	covered := run(t, world("", crosses), nil)
	if got := gapKeys(covered, findings.ZeroKill); !reflect.DeepEqual(got, []string{string(findings.TestKey(findings.ZeroKill, apiTest.Key))}) {
		t.Errorf("covered: zero-kill %v", got)
	}
	if sec := sections(covered); len(sec[Kills].Lines) != 0 || sec[scopeWhy].Name != "" {
		t.Errorf("covered: kills lines %q, scope section %+v", sec[Kills].Lines, sec[scopeWhy])
	}
	// a project-scoped suite whose coverage stays in its project is judged
	alone := run(t, world(config.ScopeProject, nil), nil)
	if got := gapKeys(alone, findings.ZeroKill); len(got) != 1 || len(sections(alone)[Kills].Lines) != 0 {
		t.Errorf("project scope, nothing crossing: zero-kill %v, lines %q", got, sections(alone)[Kills].Lines)
	}
	// with footprints, the test's own footprint says it runs core's
	// to_cents, and the footprints section says what it cannot judge
	w := monoWorld(t)
	seed(t, w,
		suiteRun{project: "core", name: "unit", tests: []store.Test{coreTest}, mutants: []store.Mutant{clampMutant("m1", 2, 20, coreTest.Key)},
			footprints: map[string][]int{coreTest.Key: {1, 2, 3}}},
		suiteRun{project: "api", name: "unit", scope: config.ScopeProject, tests: []store.Test{apiTest}, mutants: []store.Mutant{},
			footprints: map[string][]int{apiTest.Key: {13, 14}}})
	withFootprints := run(t, w, nil)
	if _, left := killsOf(t, withFootprints); !reflect.DeepEqual(left[scopeWhy], []string{apiTest.Key}) {
		t.Errorf("footprints: left out %v", left)
	}
	if lines := sections(withFootprints)[Footprints].Lines; len(lines) != 1 ||
		!strings.HasPrefix(lines[0], "mutants.scope project: api unit mutated its own project's files only; re-tested dependency and only guard across projects") {
		t.Errorf("footprints lines %q", lines)
	}
	var out bytes.Buffer
	report.Text{Sections: scoped.Text}.Write(&out)
	if !strings.Contains(out.String(), "Tests judged only within their project") || !strings.Contains(out.String(), wantLine) {
		t.Errorf("text:\n%s", out.String())
	}
}
