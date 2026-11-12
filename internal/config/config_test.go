package config

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/testutil"
)

func TestDefaultsAreTheDesignTable(t *testing.T) {
	c := Default()
	if c.Thresholds != (Thresholds{Crap: 10, Dry: 0.8, JSX: 0.8}) || c.Dry != (Dry{4, 20}) || c.JSX != (JSX{4, 40}) {
		t.Fatalf("thresholds/sizes = %+v %+v %+v", c.Thresholds, c.Dry, c.JSX)
	}
	if !c.React.Split || *c.React.Props != 7 || *c.React.Nested != 0 || c.React.Elements != nil || c.React.InlineObjects != nil {
		t.Fatalf("react = %+v", c.React)
	}
	if c.Ratchet.Worsened != "warn" || c.Diff.Base != "origin/main" || c.Work.MaxMB != 4096 ||
		c.Store != (Store{Keep: 20, MaxMB: 1024, Path: ".coderefinery/coderefinery.db"}) {
		t.Fatalf("ratchet/diff/store = %+v %+v %+v", c.Ratchet, c.Diff, c.Store)
	}
	if c.Refine != (Refine{0.8, 0.8, 0.9}) || len(c.Gate.Require) != 0 ||
		c.Mutants != (Mutants{ConfirmSurvivors: true, ConfirmKills: true, React: true, Attribution: "complete"}) {
		t.Fatalf("refine/mutants/gate = %+v %+v %+v", c.Refine, c.Mutants, c.Gate)
	}
	if !reflect.DeepEqual(c.Impact.Ignore, []string{"**/*.md", "docs/**"}) {
		t.Fatalf("impact.ignore = %v", c.Impact.Ignore)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("defaults invalid: %v", err)
	}
}

func TestMissingFileIsDefaultsUnlessRequired(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c, err := Load(path, false, nil)
	if err != nil || !reflect.DeepEqual(c, Default()) {
		t.Fatalf("Load = %+v, %v", c, err)
	}
	_, err = Load(path, true, nil)
	var ce *Error
	if !errors.As(err, &ce) || ce.Source != path || !strings.Contains(ce.Msg, "cannot read: no such file") {
		t.Fatalf("required missing = %v", err)
	}
}

func TestFileOverridesDefaultsAndSetOverridesTheFile(t *testing.T) {
	path := testutil.WriteFile(t, filepath.Join(t.TempDir(), "config.json"),
		`{"thresholds": {"crap": 8}, "ratchet": {"worsened": "fail"}, "react": {"props": null}, "measure": {"inputs": ["a.lock"]}}`)
	c, err := Load(path, true, []string{"thresholds.crap=6", "gate.require=coverage,mutants", "gates.projects.apps/web.v2.coverage.min=70"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Thresholds.Crap != 6 || c.Thresholds.Dry != 0.8 {
		t.Fatalf("thresholds = %+v (want crap from --set, dry from defaults)", c.Thresholds)
	}
	if c.Ratchet.Worsened != "fail" || c.React.Props != nil || *c.React.State != 5 {
		t.Fatalf("file values lost: ratchet %q props %v state %v", c.Ratchet.Worsened, c.React.Props, *c.React.State)
	}
	if !reflect.DeepEqual(c.Gate.Require, []string{"coverage", "mutants"}) {
		t.Fatalf("gate.require = %v", c.Gate.Require)
	}
	if !reflect.DeepEqual(c.Measure.Inputs, []string{"a.lock"}) {
		t.Fatalf("measure.inputs = %v", c.Measure.Inputs)
	}
	if min := c.Gates.Projects["apps/web.v2"].Coverage.Min; min == nil || *min != 70 {
		t.Fatalf("a dotted project entry: coverage.min = %v", min)
	}
}

func TestSetParsesJSONValuesAndPlainStrings(t *testing.T) {
	c := Default()
	for _, kv := range []string{"react.split=false", "react.elements=12", "diff.base=main", `paths.include=["src","lib"]`, "refine.same-path=0.95"} {
		if err := c.Set(kv); err != nil {
			t.Fatalf("%s: %v", kv, err)
		}
	}
	if c.React.Split || *c.React.Elements != 12 || c.Diff.Base != "main" || c.Refine.SamePath != 0.95 ||
		!reflect.DeepEqual(c.Paths.Include, []string{"src", "lib"}) {
		t.Fatalf("got %+v", c)
	}
}

func TestErrorsNameTheKeyAndTheSource(t *testing.T) {
	cases := []struct {
		file string
		sets []string
		want string
	}{
		{`{"thresholds": {"crapp": 8}}`, nil, `config.json: unknown key "crapp"`},
		{`{"thresholds": {"crap": "high"}}`, nil, "config.json: thresholds.crap: want a number, got string"},
		{`{"store": {"keep": 3}} {}`, nil, "config.json: trailing data"},
		{`{}`, []string{"thresholds.crapp=1"}, "--set thresholds.crapp=1: unknown key thresholds.crapp"},
		{`{}`, []string{"nope.x=1"}, "--set nope.x=1: unknown key nope"},
		{`{}`, []string{"thresholds.crap"}, "--set thresholds.crap: want key=value"},
		{`{}`, []string{"thresholds.crap=abc"}, "--set thresholds.crap=abc: thresholds.crap: want a number, got string"},
		{`{}`, []string{"ratchet.worsened=maybe"}, `config: ratchet.worsened must be "warn" or "fail", got "maybe"`},
		{`{"gate": {"require": ["coverage", "vibes"]}}`, nil, `config: gate.require: unknown layer "vibes"`},
		{`{"thresholds": {"dry": 1.5, "crap": 0}}`, nil, "config: thresholds.crap must be > 0, got 0; thresholds.dry must be in (0, 1], got 1.5"},
		{`{"measure": {"test-command": {".": "make test"}}}`, nil,
			"config.json: measure.test-command was removed: pass the test command after -- (coderefinery measure --suite NAME -- <command>)"},
		{`{}`, []string{"measure.test-command.svc=make test"},
			"--set measure.test-command.svc=make test: measure.test-command was removed: pass the test command after --"},
	}
	for _, c := range cases {
		path := testutil.WriteFile(t, filepath.Join(t.TempDir(), "config.json"), c.file)
		_, err := Load(path, true, c.sets)
		if err == nil {
			t.Errorf("%s %v: no error, want %q", c.file, c.sets, c.want)
			continue
		}
		got := strings.Replace(err.Error(), path, "config.json", 1)
		if !strings.HasPrefix(got, c.want) {
			t.Errorf("%s %v:\n got %q\nwant %q", c.file, c.sets, got, c.want)
		}
	}
}
