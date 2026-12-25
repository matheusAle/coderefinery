package config

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

func eq[T any](t testing.TB, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s\n got %#v\nwant %#v", what, got, want)
	}
}

func fp(v float64) *float64 { return &v }
func bp(v bool) *bool       { return &v }

// The defaults keep today's behaviour: only new findings fail, no metric
// gate is on (design-cli §2.8).
func TestGatesDefaultsAreTheDesignTable(t *testing.T) {
	g := Default().Gates
	eq(t, "findings", g.Findings, FindingsGate{New: "fail", Worsened: "warn", NewlyJudged: "warn", CoverageIgnore: "warn",
		LoggedError: "fail", LoggedWarning: "warn", Swallowed: "fail"})
	eq(t, "the logged kinds' own rules", []string{g.Findings.Kind("logged-error"), g.Findings.Kind("logged-warning"),
		g.Findings.Kind("swallowed"), g.Findings.Kind("survivor")}, []string{"fail", "warn", "fail", ""})
	eq(t, "require", g.Require, []string{})
	eq(t, "metric gates off", []any{g.Coverage, g.Mutation, g.Crap, g.Duplication}, []any{MetricGate{}, MetricGate{}, CountGate{}, CountGate{}})
	eq(t, "no overrides", g.Projects, map[string]ProjectGates(nil))
	eq(t, "mutants.attribution", Default().Mutants.Attribution, "complete")
	eq(t, "store.path", Default().Store.Path, ".coderefinery/coderefinery.db")
}

// The example of design-monorepo §11.3, read from a file.
func TestGatesReadTheDesignExample(t *testing.T) {
	path := testutil.WriteFile(t, filepath.Join(t.TempDir(), "config.json"), `{
	  "gates": {
	    "coverage":    { "no-drop": true, "tolerance": 0.5, "min": 60, "changed-lines": 80 },
	    "mutation":    { "no-drop": true, "tolerance": 1.0, "changed-lines": 70 },
	    "crap":        { "no-drop": true, "max": 300 },
	    "duplication": { "no-drop": true },
	    "findings":    { "new": "fail", "worsened": "warn", "newly-judged": "warn", "coverage-ignore": "fail",
	                     "logged-warning": "fail", "swallowed": "warn" },
	    "require":     ["coverage"],
	    "projects": {
	      "packages/core": { "mutation": { "min": 80 },
	                         "suites": { "integration": { "coverage": { "no-drop": false } } } }
	    }
	  },
	  "mutants": { "attribution": "own-project-first" },
	  "store": { "path": "/ci/cache/coderefinery.db" }
	}`)
	c, err := Load(path, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	g := c.Gates
	eq(t, "coverage", g.Coverage, MetricGate{NoDrop: bp(true), Tolerance: fp(0.5), Min: fp(60), ChangedLines: fp(80)})
	eq(t, "mutation", g.Mutation, MetricGate{NoDrop: bp(true), Tolerance: fp(1), ChangedLines: fp(70)})
	max := 300
	eq(t, "crap", g.Crap, CountGate{NoDrop: bp(true), Max: &max})
	eq(t, "duplication", g.Duplication, CountGate{NoDrop: bp(true)})
	eq(t, "findings", g.Findings, FindingsGate{New: "fail", Worsened: "warn", NewlyJudged: "warn", CoverageIgnore: "fail",
		LoggedError: "fail", LoggedWarning: "fail", Swallowed: "warn"})
	eq(t, "require", g.Require, []string{"coverage"})
	core := g.Projects["packages/core"]
	eq(t, "project override: only what it sets", core.GateRules, GateRules{Mutation: MetricGate{Min: fp(80)}})
	eq(t, "suite override", core.Suites, map[string]GateRules{"integration": {Coverage: MetricGate{NoDrop: bp(false)}}})
	eq(t, "mutants.attribution", c.Mutants.Attribution, "own-project-first")
	eq(t, "store.path", c.Store.Path, "/ci/cache/coderefinery.db")
}

// --set (and measure's --gate, which sets keys below gates) addresses the
// same dotted keys, including project dirs and suite names with dots.
func TestSetAddsProjectAndSuiteOverrides(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "absent.json"), false, []string{
		"gates.coverage.min=75",
		"gates.projects.packages/core.mutation.min=85",
		"gates.projects.apps/web.v2.suites.unit.v2.coverage.no-drop=true",
		"gates.projects.apps/web.v2.findings.worsened=fail",
		`gates.projects.apps/web.v2.require=["mutants"]`,
		`gates.projects.libs/x={"crap":{"max":3}}`,
		"mutants.attribution=own-project-first",
		"store.path=ci.db",
	})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "top level", c.Gates.Coverage.Min, fp(75))
	three := 3
	eq(t, "a whole entry", c.Gates.Projects["libs/x"], ProjectGates{GateRules: GateRules{Crap: CountGate{Max: &three}}})
	eq(t, "core", c.Gates.Projects["packages/core"].GateRules, GateRules{Mutation: MetricGate{Min: fp(85)}})
	web := c.Gates.Projects["apps/web.v2"]
	eq(t, "web: its own rules", web.GateRules, GateRules{Findings: FindingsGate{Worsened: "fail"}, Require: []string{"mutants"}})
	eq(t, "web's suite unit.v2", web.Suites, map[string]GateRules{"unit.v2": {Coverage: MetricGate{NoDrop: bp(true)}}})
	eq(t, "the other keys", []string{c.Mutants.Attribution, c.Store.Path}, []string{"own-project-first", "ci.db"})
	eq(t, "the top-level findings stay the defaults", c.Gates.Findings.Worsened, "warn")
}

func TestGatesValidationNamesTheKey(t *testing.T) {
	cases := []struct {
		file string
		sets []string
		want string
	}{
		{`{"gates": {"coverage": {"tolerance": -1}}}`, nil, "config: gates.coverage.tolerance must be ≥ 0, got -1"},
		{`{"gates": {"mutation": {"min": 120}}}`, nil, "config: gates.mutation.min must be a percentage in [0, 100] or null (off), got 120"},
		{`{"gates": {"coverage": {"changed-lines": -5}}}`, nil, "config: gates.coverage.changed-lines must be a percentage"},
		{`{"gates": {"crap": {"max": -1}}}`, nil, "config: gates.crap.max must be ≥ 0 or null (off), got -1"},
		{`{"gates": {"duplication": {"tolerance": -2}}}`, nil, "config: gates.duplication.tolerance must be ≥ 0, got -2"},
		{`{"gates": {"findings": {"new": "maybe"}}}`, nil, `config: gates.findings.new must be "fail" or "warn", got "maybe"`},
		{`{"gates": {"findings": {"coverage-ignore": ""}}}`, nil, `config: gates.findings.coverage-ignore must be "fail" or "warn", got ""`},
		{`{"gates": {"findings": {"logged-warning": "block"}}}`, nil, `config: gates.findings.logged-warning must be "fail" or "warn", got "block"`},
		{`{"gates": {"require": ["vibes"]}}`, nil, `config: gates.require: unknown layer "vibes"`},
		{`{"gates": {"coverage": {"min": "high"}}}`, nil, "config.json: gates.coverage.min: want a number, got string"}, {`{"gates": {"coverage": {"minimum": 60}}}`, nil, `config.json: unknown key "minimum"`},
		{`{"gates": {"projects": {"../x": {}}}}`, nil, `config: gates.projects: "../x" must be a clean dir relative to the root`},
		{`{"gates": {"projects": {"./core": {}}}}`, nil, `config: gates.projects: "./core" must be a clean dir`},
		{`{"gates": {"projects": {"core": {"mutation": {"min": 101}}}}}`, nil, "config: gates.projects.core.mutation.min must be a percentage"},
		{`{"gates": {"projects": {"core": {"findings": {"new": "maybe"}}}}}`, nil, `config: gates.projects.core.findings.new must be "fail" or "warn", got "maybe"`},
		{`{"gates": {"projects": {"core": {"suites": {"Unit": {}}}}}}`, nil, `config: gates.projects.core.suites: "Unit" is not a suite name`},
		{`{"gates": {"projects": {"core": {"suites": {"unit": {"crap": {"max": -3}}}}}}}`, nil, "config: gates.projects.core.suites.unit.crap.max must be ≥ 0"},
		{`{"gates": {"projects": {"core": {"projects": {}}}}}`, nil, `config.json: unknown key "projects"`},
		{`{"gates": {"projects": {"core": {"suites": {"unit": {"suites": {}}}}}}}`, nil, `config.json: unknown key "suites"`},
		{`{}`, []string{"gates.projects.core.mutaton.min=1"}, "--set gates.projects.core.mutaton.min=1: unknown key gates.projects.core.mutaton.min"},
		{`{}`, []string{"gates.projects.core=5"}, "--set gates.projects.core=5: unknown key gates.projects.core"},
		{`{}`, []string{"gates.coverage.minimum=1"}, "--set gates.coverage.minimum=1: unknown key gates.coverage.minimum"},
		{`{}`, []string{"gates.findings.new=maybe"}, `config: gates.findings.new must be "fail" or "warn", got "maybe"`},
		{`{"mutants": {"attribution": "mine-first"}}`, nil, `config: mutants.attribution must be "complete" or "own-project-first", got "mine-first"`},
		{`{"store": {"path": " "}}`, nil, "config: store.path must not be empty"},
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

func TestSuiteNamesAndProjectDirs(t *testing.T) {
	for name, want := range map[string]bool{"unit": true, "e2e": true, "unit.v2": true, "dom_1-a": true, "0": true,
		"": false, "Unit": false, "-unit": false, ".unit": false, "unit suite": false, "apps/web": false} {
		if IsSuiteName(name) != want {
			t.Errorf("IsSuiteName(%q) = %v, want %v", name, !want, want)
		}
	}
	for dir, want := range map[string]bool{".": true, "packages/core": true, "apps/web.v2": true,
		"": false, "..": false, "../x": false, "/abs": false, "./core": false, "core/": false, "a/../b": false} {
		if IsProjectDir(dir) != want {
			t.Errorf("IsProjectDir(%q) = %v, want %v", dir, !want, want)
		}
	}
}
