package refine

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// clampMutant is a clamp mutant of corePath killed by the given tests.
func clampMutant(site string, line, start int, killers ...string) store.Mutant {
	outcome := store.Survived
	if len(killers) > 0 {
		outcome = store.Killed
	}
	return store.Mutant{Site: site, Line: line, StartByte: start, EndByte: start + 1, Op: "comparison", Original: "<", Replacement: "<=",
		Outcome: outcome, KilledBy: killers}
}

// killsOf is each kills row as "id kills=<n>" and the left-out ids by reason.
func killsOf(t *testing.T, res *Result) ([]string, map[string][]string) {
	t.Helper()
	sec := res.Sections[Kills].(map[string]any)
	var rows []string
	for _, r := range sec["tests"].([]killRow) {
		rows = append(rows, r.ID+" kills="+strconv.Itoa(r.Kills))
	}
	return rows, sec["left_out"].(map[string][]string)
}

// design-monorepo §9.2: under mutants.attribution own-project-first a test
// is credited only with its own project's mutants; a dependent's test whose
// only kills are of another project's mutants is not judged (it never ran
// against the sites the owner kills), and the kills section says so.
// Under complete (the default) the same kill is credited.
func TestOwnProjectFirstCreditsKillsWithinTheTestsProject(t *testing.T) {
	coreTest, apiTest := pyTest("core/tests/test_core.py", "test_x"), pyTest("api/tests/test_price.py", "test_y")
	world := func() *world {
		w := monoWorld(t)
		seed(t, w,
			suiteRun{project: "core", name: "unit", tests: []store.Test{coreTest},
				mutants: []store.Mutant{clampMutant("m1", 2, 20, coreTest.Key)}},
			suiteRun{project: "api", name: "unit", tests: []store.Test{apiTest},
				mutants: []store.Mutant{clampMutant("m2", 4, 40, apiTest.Key)}})
		return w
	}
	complete := run(t, world(), func(o *Options) { o.Only = map[string]bool{Kills: true} })
	rows, left := killsOf(t, complete)
	if !reflect.DeepEqual(rows, []string{"api/tests/test_price.py::test_y kills=1", "core/tests/test_core.py::test_x kills=1"}) ||
		len(left[crossOnlyWhy]) != 0 {
		t.Fatalf("complete: rows %q, left out %v", rows, left)
	}

	ownFirst := run(t, world(), func(o *Options) {
		o.Only = map[string]bool{Kills: true}
		o.Config.Mutants.Attribution = config.AttributionOwnProjectFirst
	})
	rows, left = killsOf(t, ownFirst)
	if !reflect.DeepEqual(rows, []string{"core/tests/test_core.py::test_x kills=1"}) {
		t.Fatalf("own-project-first: rows %q", rows)
	}
	if !reflect.DeepEqual(left[crossOnlyWhy], []string{apiTest.Key}) {
		t.Fatalf("own-project-first: left out %v", left)
	}
	var kills, cross string
	for _, s := range ownFirst.Text {
		switch s.Name {
		case Kills:
			kills = strings.Join(s.Lines, "\n")
		case crossOnlyWhy:
			cross = s.Summary
		}
	}
	if !strings.Contains(kills, "mutants.attribution own-project-first: a test is credited only with its own project's mutants") ||
		!strings.Contains(cross, "1 test kills only other projects' mutants") {
		t.Fatalf("the output does not say so: kills %q, section %q", kills, cross)
	}
}
