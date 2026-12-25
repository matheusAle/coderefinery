package measure

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// withFamily makes build the family of the runner name for the test.
func withFamily(t *testing.T, name string, build Family) {
	t.Helper()
	old, had := families[name]
	families[name] = build
	t.Cleanup(func() {
		if had {
			families[name] = old
		} else {
			delete(families, name)
		}
	})
}

type layerRow struct {
	Layer   store.Layer
	Status  store.RunStatus
	Carried bool
	Missing bool
	Note    string
}

func layerRows(mr ModuleReport) []layerRow {
	var out []layerRow
	for _, l := range mr.Layers {
		out = append(out, layerRow{l.Layer, l.Status, l.Carried, l.Missing, l.Note})
	}
	return out
}

// A layer a family cannot set up (the Vitest per-test hook without
// ast-v8-to-istanbul) is stored as an error run carrying the reason: the
// suite is measured, the layer does not fail it, and the reason is in the
// input hash, so the next call reuses every run.
func TestAMissingLayerIsAnErrorRunThatNeitherFailsNorRerunsTheSuite(t *testing.T) {
	why := "cannot set up per-test footprints: no llvm-cov (level 0 data only)"
	withFamily(t, runner.Opaque, func(inv runner.Invocation, level Level, sel runner.Selection) *Plan {
		p := opaquePlan(inv, level, sel)
		p.Note = ""
		if level.PerTest {
			p.missing(store.Footprints, why)
		}
		return p
	})
	root := t.TempDir()
	testutil.WriteFile(t, filepath.Join(root, "calc.py"), "def f():\n    return 1\n")
	cmd := `printf '<testsuite><testcase classname="t" name="test_f" file="test_calc.py"/></testsuite>' > "$CODEREFINERY_RESULTS"
printf '{"meta":{"version":"7.6","branch_coverage":true},"files":{"calc.py":{"executed_lines":[1,2],"missing_lines":[],"executed_branches":[],"missing_branches":[]}}}' > "$CODEREFINERY_COVERAGE_DIR/coverage.json"`
	opts := Options{Root: root, Config: config.Default(), Call: shCall(cmd), PerTest: true, Repeat: 1, Quiet: true}
	want := []layerRow{{store.Results, store.RunOK, false, false, ""}, {store.Coverage, store.RunOK, false, false, ""},
		{store.Footprints, store.RunError, false, true, why}}
	first, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	m := first.Modules[0]
	if first.Exit != 0 || m.Action != ActionRan || m.Tests != (Counts{Pass: 1}) || !reflect.DeepEqual(layerRows(m), want) {
		t.Fatalf("first call: exit %d %s %+v %+v", first.Exit, m.Action, m.Tests, layerRows(m))
	}
	if got := summary(m); !strings.HasSuffix(got, "\n  footprints: "+why) {
		t.Errorf("summary = %q", got)
	}
	second, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	for i := range want {
		want[i].Carried = true
	}
	if m := second.Modules[0]; second.Exit != 0 || m.Action != ActionReused || !reflect.DeepEqual(layerRows(m), want) {
		t.Errorf("second call: exit %d %s %+v", second.Exit, m.Action, layerRows(m))
	}
}
