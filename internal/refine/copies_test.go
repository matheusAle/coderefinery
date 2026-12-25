package refine

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// killVerdicts is each kills row as "id in_cover=.. shadowed_by=[..]
// copies=[..] unique=N", and the kills findings' keys.
func killVerdicts(t *testing.T, res *Result) ([]string, []string) {
	t.Helper()
	var rows []string
	for _, r := range res.Sections[Kills].(map[string]any)["tests"].([]killRow) {
		rows = append(rows, r.ID+" in_cover="+strconv.FormatBool(r.InCover)+" shadowed_by="+strings.Join(r.ShadowedBy, ",")+
			" copies="+strings.Join(r.Copies, ",")+" unique="+strconv.Itoa(r.Unique))
	}
	var fs []string
	for _, f := range res.Findings {
		if f.Kind == findings.ZeroKill || f.Kind == findings.Shadowed {
			fs = append(fs, string(f.Key))
		}
	}
	return rows, fs
}

// design-monorepo §7: api's price test runs in api's unit and dom suites,
// so it reads as "... @unit" and "... @dom", and both copies kill the same
// mutants. Which copy ran faster used to decide which one was shadowed by
// the other, so the finding flipped between runs. The copies are one test
// to the math: neither is shadowed or zero-kill, whatever the durations,
// and refine says the same on every run.
func TestCopiesOfOneTestInTwoSuitesAreNeverShadowedByEachOther(t *testing.T) {
	coreTest := pyTest("core/tests/test_core.py", "test_x")
	price := pyTest("api/tests/test_price.py", "test_y")
	for _, durations := range [][2]float64{{0.01, 0.02}, {0.02, 0.01}, {0.01, 0.01}} {
		unit, dom := price, price
		unit.Duration, dom.Duration = durations[0], durations[1]
		w := monoWorld(t)
		seed(t, w,
			suiteRun{project: "core", name: "unit", tests: []store.Test{coreTest},
				mutants: []store.Mutant{clampMutant("m1", 2, 20, coreTest.Key)}},
			suiteRun{project: "api", name: "unit", tests: []store.Test{unit},
				mutants: []store.Mutant{clampMutant("m2", 4, 40, price.Key)}},
			suiteRun{project: "api", name: "dom", tests: []store.Test{dom},
				mutants: []store.Mutant{clampMutant("m2", 4, 40, price.Key)}})
		wantRows := []string{
			"api/tests/test_price.py::test_y @dom in_cover=true shadowed_by= copies=api/tests/test_price.py::test_y @unit unique=1",
			"api/tests/test_price.py::test_y @unit in_cover=true shadowed_by= copies=api/tests/test_price.py::test_y @dom unique=1",
			"core/tests/test_core.py::test_x in_cover=true shadowed_by= copies= unique=1",
		}
		for i := 0; i < 3; i++ { // the judgement is stable from run to run
			res := run(t, w, func(o *Options) { o.Only = map[string]bool{Kills: true} })
			rows, fs := killVerdicts(t, res)
			if !reflect.DeepEqual(rows, wantRows) || len(fs) != 0 {
				t.Fatalf("durations %v, run %d: rows\n%q\nfindings %q", durations, i, rows, fs)
			}
			// smoke: the text table names no shadowing and refine passes
			var text strings.Builder
			report.Text{Sections: res.Text}.Write(&text)
			if out := text.String(); !strings.Contains(out, "3 tests, 2 killed mutants") || strings.Contains(out, "shadowed") || res.Exit != 0 {
				t.Fatalf("durations %v, run %d: exit %d\n%s", durations, i, res.Exit, out)
			}
		}
	}
}
