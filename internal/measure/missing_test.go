package measure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"strings"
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
		if *out, err = measureModule(ctx, s, tree, opts, j, io.Discard, nil); err != nil {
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

// Every selected file unmeasured is "cannot measure" (exit 2) with the
// reasons; one measured module beside unmeasured files stays exit 0.
func TestMeasuringNothingIsCannotMeasure(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, filepath.Join(root, "web", "stray.js"), "export const x = 1\n")
	rep, err := Run(context.Background(), Options{Root: root, Config: config.Default(), Repeat: 1, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Exit != 2 || len(rep.Modules) != 0 || rep.Cannot != "none of the 1 selected source file belongs to a module measure can run" ||
		!reflect.DeepEqual(rep.Unmeasured, []Unmeasured{{File: "web/stray.js", Note: "no package.json above it"}}) {
		t.Fatalf("exit %d, modules %+v, cannot %q, unmeasured %+v", rep.Exit, rep.Modules, rep.Cannot, rep.Unmeasured)
	}
	var out bytes.Buffer
	rep.WriteText(&out)
	if !strings.HasSuffix(out.String(), "\n\nnot measured: web/stray.js: no package.json above it\ncannot measure: "+rep.Cannot+"\n") ||
		strings.Contains(out.String(), "Module") {
		t.Errorf("text:\n%s", out.String())
	}
	out.Reset()
	if err := rep.Doc().Write(&out); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Sections struct {
			Modules []ModuleReport `json:"modules"`
			Cannot  string         `json:"cannot"`
		} `json:"sections"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil || doc.Sections.Modules == nil || doc.Sections.Cannot != rep.Cannot {
		t.Errorf("json (%v):\n%s", err, out.String())
	}
	// smoke: a measured module beside the stray file is a partial success
	testutil.WriteFile(t, filepath.Join(root, "pyproject.toml"), "")
	testutil.WriteFile(t, filepath.Join(root, "app.py"), "X = 1\n")
	cfg := config.Default()
	cfg.Measure.TestCommand = map[string]string{".": `printf '<testsuite><testcase classname="t" name="ok" file="t.py"/></testsuite>' > "$CODEREFINERY_RESULTS"`}
	rep, err = Run(context.Background(), Options{Root: root, Config: cfg, NoCoverage: true, Repeat: 1, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Exit != 0 || rep.Cannot != "" || len(rep.Modules) != 1 || rep.Modules[0].Tests != (Counts{Pass: 1}) || len(rep.Unmeasured) != 1 {
		t.Errorf("partial: exit %d, cannot %q, modules %+v, unmeasured %+v", rep.Exit, rep.Cannot, rep.Modules, rep.Unmeasured)
	}
}
