package measure

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/matheusAle/coderefinery/internal/config"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/store"
	"github.com/matheusAle/coderefinery/internal/testutil"
)

// brokenCollector plans a shell run writing one passing JUnit case; at
// --per-test its collector cannot be set up: a Hint (hint) or a Prepare
// that fails.
type brokenCollector struct {
	name string
	hint bool
}

func (l brokenCollector) Name() string    { return l.name }
func (brokenCollector) Markers() []string { return []string{"mod.txt"} }
func (l brokenCollector) Plan(env Env) (*Plan, error) {
	results := filepath.Join(env.Out, "results.xml")
	p := &Plan{Tool: "junit", Results: results,
		Steps: []Step{{Shell: `printf '<testsuite><testcase classname="t" name="ok" file="t.x"/></testsuite>' > '` + results + `'`}}}
	if !env.Level.PerTest {
		return p, nil
	}
	if l.hint {
		p.Hint = "cannot set up per-test footprints: no llvm-cov"
		return p, nil
	}
	p.Steps[0].Shell = "exit 9" // the per-test run must never run
	p.Prepare = func() error { return errors.New("cannot set up per-test footprints: javac failed") }
	p.Footprints = func() (*footprint.Doc, error) { return nil, errors.New("unreachable") }
	return p, nil
}

// measureBroken measures one module of l at --per-test twice and returns
// both module reports.
func measureBroken(t *testing.T, l brokenCollector) (first, second ModuleReport) {
	t.Helper()
	Register(l)
	defer func() { registryMu.Lock(); delete(registry, l.name); registryMu.Unlock() }()
	root := t.TempDir()
	src := testutil.WriteFile(t, filepath.Join(root, "a.x"), "x\n")
	ctx := context.Background()
	s, err := store.Open(ctx, root, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	opts := Options{Root: root, Config: config.Default(), PerTest: true, Repeat: 1, Quiet: true}
	for i, out := range []*ModuleReport{&first, &second} {
		tree, err := ReadTree(root)
		if err != nil {
			t.Fatal(err)
		}
		env := Env{Root: root, Module: Module{Lang: l.name, Dir: root, Rel: ".", Files: []string{src}},
			Out: filepath.Join(root, ".coderefinery", "work", "raw", l.name), Level: Level{PerTest: true}}
		j := &job{env: env, changed: true}
		if j.plan, j.env, err = planModule(l, env); err != nil {
			t.Fatal(err)
		}
		if j.opts, err = opts.runOptions(""); err != nil {
			t.Fatal(err)
		}
		j.hash = tree.InputHash(j.env.Module, j.plan, nil)
		if *out, err = measureModule(ctx, s, tree, opts, j, io.Discard); err != nil {
			t.Fatalf("measure %d: %v", i+1, err)
		}
	}
	return first, second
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

func TestAPerTestHintFallsBackToThePlainRunWithFootprintsMissing(t *testing.T) {
	first, second := measureBroken(t, brokenCollector{name: "brokenhint", hint: true})
	why := "cannot set up per-test footprints: no llvm-cov (level 0 data only)"
	want := []layerRow{{store.Results, store.RunOK, false, false, ""}, {store.Footprints, store.RunError, false, true, why}}
	if first.Action != ActionRan || first.Tests != (Counts{Pass: 1}) || !reflect.DeepEqual(layerRows(first), want) {
		t.Fatalf("first measure: %s %+v %+v", first.Action, first.Tests, layerRows(first))
	}
	if code := exitOf(&Report{Modules: []ModuleReport{first}}, Options{}); code != 0 {
		t.Errorf("a missing collector fails the module: exit %d", code)
	}
	if got := summary(first); got != "brokenhint .: junit 1 passed, 0 failed, 0 skipped [results, footprints error]\n  footprints: "+why {
		t.Errorf("summary = %q", got)
	}
	// the reason is part of the input hash: the second measure (same tree,
	// same snapshot) reuses both runs instead of re-running
	if second.Action != ActionReused || !reflect.DeepEqual(layerRows(second), want) {
		t.Errorf("second measure: %s %+v", second.Action, layerRows(second))
	}
}

func TestAPerTestPrepareFailureFallsBackToThePlainRun(t *testing.T) {
	first, second := measureBroken(t, brokenCollector{name: "brokenprep"})
	why := "cannot set up per-test footprints: javac failed (level 0 data only)"
	want := []layerRow{{store.Results, store.RunOK, false, false, ""}, {store.Footprints, store.RunError, false, true, why}}
	if first.Action != ActionRan || first.Tests != (Counts{Pass: 1}) || !reflect.DeepEqual(layerRows(first), want) {
		t.Fatalf("first measure: %s %+v %+v", first.Action, first.Tests, layerRows(first))
	}
	if len(first.Commands) != 1 || first.Commands[0] == "exit 9" {
		t.Errorf("commands = %v, want the plain run's", first.Commands)
	}
	if code := exitOf(&Report{Modules: []ModuleReport{first}}, Options{}); code != 0 {
		t.Errorf("exit %d", code)
	}
	// Prepare is retried each time (a set-up failure is not in the input hash)
	if second.Action != ActionRan || !reflect.DeepEqual(layerRows(second), want) {
		t.Errorf("second measure: %s %+v", second.Action, layerRows(second))
	}
}
