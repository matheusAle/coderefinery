package config

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

func TestDefaultsAreTheDesignTable(t *testing.T) {
	c := Default()
	if c.Thresholds != (Thresholds{Crap: 10, Dry: 0.8, JSX: 0.8}) || c.Dry != (Dry{4, 20}) || c.JSX != (JSX{4, 40}) {
		t.Fatalf("thresholds/sizes = %+v %+v %+v", c.Thresholds, c.Dry, c.JSX)
	}
	if !c.React.Split || *c.React.Props != 7 || *c.React.Nested != 0 || c.React.Elements != nil || c.React.InlineObjects != nil {
		t.Fatalf("react = %+v", c.React)
	}
	if c.Gates.Findings.Worsened != "warn" || c.Work.MaxMB != 4096 ||
		c.Store != (Store{Keep: 20, MaxMB: 1024, Path: ".coderefinery/coderefinery.db"}) {
		t.Fatalf("gates/store = %+v %+v", c.Gates.Findings, c.Store)
	}
	if c.Refine != (Refine{0.8, 0.8, 0.9}) || len(c.Gates.Require) != 0 ||
		c.Mutants != (Mutants{ConfirmSurvivors: true, ConfirmKills: true, CanaryRepeats: 1, React: true, Attribution: "complete", Engine: "mirrors", Scope: "project",
			MemoryFactor: 4, MinMemoryMB: 1024, Limits: "per-test"}) {
		t.Fatalf("refine/mutants/gates = %+v %+v %+v", c.Refine, c.Mutants, c.Gates.Require)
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
		`{"thresholds": {"crap": 8}, "gates": {"findings": {"worsened": "fail"}}, "react": {"props": null}, "measure": {"inputs": ["a.lock"]}}`)
	c, err := Load(path, true, []string{"thresholds.crap=6", "gates.require=coverage,mutants", "gates.projects.apps/web.v2.coverage.min=70"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Thresholds.Crap != 6 || c.Thresholds.Dry != 0.8 {
		t.Fatalf("thresholds = %+v (want crap from --set, dry from defaults)", c.Thresholds)
	}
	if c.Gates.Findings.Worsened != "fail" || c.React.Props != nil || *c.React.State != 5 {
		t.Fatalf("file values lost: worsened %q props %v state %v", c.Gates.Findings.Worsened, c.React.Props, *c.React.State)
	}
	if !reflect.DeepEqual(c.Gates.Require, []string{"coverage", "mutants"}) {
		t.Fatalf("gates.require = %v", c.Gates.Require)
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
	if d := Default().Mutants; d.MemoryFactor != 4 || d.MinMemoryMB != 1024 {
		t.Fatalf("smoke: memory defaults %v / %d, want 4 / 1024", d.MemoryFactor, d.MinMemoryMB)
	}
	for _, kv := range []string{"react.split=false", "react.elements=12", "store.path=x.db", `paths.include=["src","lib"]`, "refine.same-path=0.95", "mutants.canary-repeats=0",
		"mutants.memory-factor=2.5", "mutants.min-memory-mb=512"} {
		if err := c.Set(kv); err != nil {
			t.Fatalf("%s: %v", kv, err)
		}
	}
	if c.React.Split || *c.React.Elements != 12 || c.Store.Path != "x.db" || c.Refine.SamePath != 0.95 || c.Mutants.CanaryRepeats != 0 ||
		c.Mutants.MemoryFactor != 2.5 || c.Mutants.MinMemoryMB != 512 ||
		!reflect.DeepEqual(c.Paths.Include, []string{"src", "lib"}) {
		t.Fatalf("got %+v", c)
	}
}

// mutants.limits is per-test unless set to suite; the overheads are
// measured (null) unless set, and set back to measured with null.
func TestMutantsLimitsAndTheirOverheads(t *testing.T) {
	c := Default()
	if c.Mutants.Limits != LimitsPerTest || c.Mutants.TimeoutOverheadS != nil || c.Mutants.MemoryOverheadMB != nil {
		t.Fatalf("defaults: %q %v %v", c.Mutants.Limits, c.Mutants.TimeoutOverheadS, c.Mutants.MemoryOverheadMB)
	}
	for _, kv := range []string{"mutants.limits=suite", "mutants.timeout-overhead-s=1.5", "mutants.memory-overhead-mb=256"} {
		if err := c.Set(kv); err != nil {
			t.Fatalf("%s: %v", kv, err)
		}
	}
	if c.Mutants.Limits != LimitsSuite || c.Mutants.TimeoutOverheadS == nil || *c.Mutants.TimeoutOverheadS != 1.5 ||
		c.Mutants.MemoryOverheadMB == nil || *c.Mutants.MemoryOverheadMB != 256 || c.Validate() != nil {
		t.Fatalf("set: %+v", c.Mutants)
	}
	path := testutil.WriteFile(t, filepath.Join(t.TempDir(), "config.json"), `{"mutants": {"timeout-overhead-s": 0, "memory-overhead-mb": 0}}`)
	f, err := Load(path, true, []string{"mutants.timeout-overhead-s=null"})
	if err != nil {
		t.Fatal(err)
	}
	if f.Mutants.Limits != LimitsPerTest || f.Mutants.TimeoutOverheadS != nil || f.Mutants.MemoryOverheadMB == nil || *f.Mutants.MemoryOverheadMB != 0 {
		t.Fatalf("the file's 0 is an override, --set null measures again: %+v", f.Mutants)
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
		{`{}`, []string{"gates.findings.worsened=maybe"}, `config: gates.findings.worsened must be "fail" or "warn", got "maybe"`},
		{`{"gates": {"require": ["coverage", "vibes"]}}`, nil, `config: gates.require: unknown layer "vibes"`},
		{`{"thresholds": {"dry": 1.5, "crap": 0}}`, nil, "config: thresholds.crap must be > 0, got 0; thresholds.dry must be in (0, 1], got 1.5"},
		{`{"measure": {"test-command": {".": "make test"}}}`, nil,
			"config.json: measure.test-command was removed: pass the test command after -- (coderefinery measure --suite NAME -- <command>)"},
		{`{}`, []string{"mutants.engine=warp"}, `config: mutants.engine must be "mirrors" or "schemata", got "warp"`},
		{`{}`, []string{"mutants.canary-repeats=-1"}, `config: mutants.canary-repeats must be 0 to 10, got -1`},
		{`{"mutants": {"canary-repeats": 11}}`, nil, `config: mutants.canary-repeats must be 0 to 10, got 11`},
		{`{}`, []string{"mutants.memory-factor=0.5"}, `config: mutants.memory-factor must be ≥ 1, got 0.5`},
		{`{"mutants": {"min-memory-mb": 0}}`, nil, `config: mutants.min-memory-mb must be ≥ 1, got 0`},
		{`{"mutants": {"engine": ""}}`, nil, `config: mutants.engine must be "mirrors" or "schemata", got ""`},
		{`{}`, []string{"mutants.limits=tight"}, `config: mutants.limits must be "per-test" or "suite", got "tight"`},
		{`{"mutants": {"timeout-overhead-s": -1}}`, nil, `config: mutants.timeout-overhead-s must be ≥ 0 or null (measured), got -1`},
		{`{}`, []string{"mutants.memory-overhead-mb=-5"}, `config: mutants.memory-overhead-mb must be ≥ 0 or null (measured), got -5`},
		{`{"mutants": {"memory-overhead-mb": 1.5}}`, nil, `config.json: mutants.memory-overhead-mb: want a number, got number 1.5`},
		{`{}`, []string{"projects.svc.mutants.engine=fast"}, `config: projects.svc.mutants.engine must be "mirrors" or "schemata", got "fast"`},
		{`{}`, []string{"mutants.scope=repo"}, `config: mutants.scope must be "project" or "covered", got "repo"`},
		{`{"mutants": {"scope": ""}}`, nil, `config: mutants.scope must be "project" or "covered", got ""`},
		{`{}`, []string{"projects.svc.mutants.scope=all"}, `config: projects.svc.mutants.scope must be "project" or "covered", got "all"`},
		{`{"projects": {"../up": {"mutants": {"engine": "mirrors"}}}}`, nil, `config: projects: "../up" must be a clean dir relative to the root`},
		{`{}`, []string{"projects.svc.mutants.engin=mirrors"}, `--set projects.svc.mutants.engin=mirrors: unknown key "engin"`},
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

// mutants.engine picks the engine for every project; a project's
// projects.<dir>.mutants.engine beats it, and a project without one keeps
// the top level's.
func TestMutantsEngineIsTopLevelUnlessTheProjectOverridesIt(t *testing.T) {
	path := testutil.WriteFile(t, filepath.Join(t.TempDir(), "config.json"),
		`{"mutants": {"engine": "schemata"}, "projects": {"apps/web": {"mutants": {"engine": "mirrors"}}}}`)
	c, err := Load(path, true, []string{"projects.svc/api.v2.mutants.engine=mirrors", "projects...mutants.engine=schemata"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, dir := range []string{".", "apps/web", "svc/api.v2", "lib"} {
		got[dir] = c.MutantsEngine(dir)
	}
	want := map[string]string{".": "schemata", "apps/web": "mirrors", "svc/api.v2": "mirrors", "lib": "schemata"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("engines = %v, want %v", got, want)
	}
	if len(c.Projects) != 3 || c.Projects["lib"].Mutants.Engine != "" {
		t.Fatalf("projects = %+v", c.Projects)
	}
	if d := Default(); d.MutantsEngine("apps/web") != EngineMirrors || d.Projects != nil {
		t.Fatalf("default engine %q, projects %v", d.MutantsEngine("apps/web"), d.Projects)
	}
}

// mutants.scope is project unless the config says otherwise; a project's
// projects.<dir>.mutants.scope beats the top level, and a project without
// one keeps the top level's (docs/design-monorepo.md §13.12).
func TestMutantsScopeIsProjectUnlessTheProjectsKeyOrTheTopLevelSaysCovered(t *testing.T) {
	if d := Default(); d.MutantsScope(".") != ScopeProject || d.MutantsScope("apps/web") != ScopeProject {
		t.Fatalf("default scope %q (root) %q (apps/web), want project", d.MutantsScope("."), d.MutantsScope("apps/web"))
	}
	path := testutil.WriteFile(t, filepath.Join(t.TempDir(), "config.json"),
		`{"mutants": {"scope": "covered"}, "projects": {"crates/cli": {"mutants": {"scope": "project"}}}}`)
	c, err := Load(path, true, []string{"projects.apps/web.mutants.engine=schemata"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, dir := range []string{".", "crates/cli", "apps/web", "lib"} {
		got[dir] = c.MutantsScope(dir)
	}
	want := map[string]string{".": ScopeCovered, "crates/cli": ScopeProject, "apps/web": ScopeCovered, "lib": ScopeCovered}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("scopes = %v, want %v", got, want)
	}
	if c.Projects["apps/web"].Mutants != (ProjectMutants{Engine: EngineSchemata}) {
		t.Fatalf("an engine-only override set a scope: %+v", c.Projects["apps/web"].Mutants)
	}
}

// The ratchet's and gate.require's keys moved into gates (design-monorepo
// §11.3), and diff.base went with diff (measure --base REF --gate replaced
// it): a config or a --set naming one exits 1 naming its replacement.
func TestOldRatchetKeyExitsNamingTheNewKey(t *testing.T) {
	cases := []struct {
		file string
		sets []string
		want string
	}{
		{`{"ratchet": {"worsened": "fail"}}`, nil, "config.json: ratchet.worsened was removed: use gates.findings.worsened"},
		{`{"ratchet": {}}`, nil, "config.json: ratchet was removed: use gates.findings"},
		{`{"gate": {"require": ["coverage"]}}`, nil, "config.json: gate.require was removed: use gates.require"},
		{`{}`, []string{"ratchet.worsened=fail"}, "--set ratchet.worsened=fail: ratchet.worsened was removed: use gates.findings.worsened"},
		{`{}`, []string{"gate.require=coverage"}, "--set gate.require=coverage: gate.require was removed: use gates.require"},
		{`{"diff": {"base": "origin/main"}}`, nil, "config.json: diff.base was removed: use coderefinery measure --base REF --gate"},
		{`{"diff": {}}`, nil, "config.json: diff was removed: use coderefinery measure --base REF --gate"},
		{`{}`, []string{"diff.base=main"}, "--set diff.base=main: diff.base was removed: use coderefinery measure --base REF --gate"},
	}
	for _, c := range cases {
		path := testutil.WriteFile(t, filepath.Join(t.TempDir(), "config.json"), c.file)
		_, err := Load(path, true, c.sets)
		var ce *Error
		if !errors.As(err, &ce) {
			t.Errorf("%s %v: error %v, want a config error", c.file, c.sets, err)
			continue
		}
		if got := strings.Replace(err.Error(), path, "config.json", 1); got != c.want {
			t.Errorf("%s %v:\n got %q\nwant %q", c.file, c.sets, got, c.want)
		}
	}
	// the new keys load
	path := testutil.WriteFile(t, filepath.Join(t.TempDir(), "config.json"), `{"gates": {"findings": {"worsened": "fail"}, "require": ["mutants"]}}`)
	c, err := Load(path, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Gates.Findings.Worsened != "fail" || !reflect.DeepEqual(c.Gates.Require, []string{"mutants"}) {
		t.Fatalf("gates.findings.worsened %q, gates.require %v", c.Gates.Findings.Worsened, c.Gates.Require)
	}
}
