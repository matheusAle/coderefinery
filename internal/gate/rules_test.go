package gate

import (
	"reflect"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/config"
)

// rulesOf loads a config from --set keys and resolves (project, suite).
func rulesOf(t *testing.T, sets []string, project, suite string, overrides ...string) config.GateRules {
	t.Helper()
	cfg := config.Default()
	for _, kv := range sets {
		if err := cfg.Set(kv); err != nil {
			t.Fatal(err)
		}
	}
	r, err := Resolve(cfg.Gates, project, suite, overrides)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func num(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

// design-monorepo §11.3: gates.projects.<dir>.suites.<name> > gates.projects.<dir>
// > gates; --gate KEY=VALUE beats every level.
func TestSuiteOverrideBeatsProjectBeatsTop(t *testing.T) {
	sets := []string{
		"gates.coverage.min=60", "gates.coverage.no-drop=true", "gates.coverage.tolerance=0.5", "gates.findings.worsened=warn",
		"gates.projects.packages/core.coverage.min=70", "gates.projects.packages/core.findings.worsened=fail",
		"gates.projects.packages/core.require=[\"coverage\"]",
		"gates.projects.packages/core.suites.integration.coverage.min=40",
		"gates.projects.packages/core.suites.integration.coverage.no-drop=false",
	}
	type view struct {
		Min, Tolerance any
		NoDrop         bool
		Worsened       string
		Require        []string
	}
	of := func(r config.GateRules) view {
		return view{num(r.Coverage.Min), num(r.Coverage.Tolerance), r.Coverage.NoDrop != nil && *r.Coverage.NoDrop, r.Findings.Worsened, r.Require}
	}
	cases := []struct {
		what           string
		project, suite string
		overrides      []string
		want           view
	}{
		{"another project: the top level", "apps/web", "unit", nil, view{60.0, 0.5, true, "warn", []string{}}},
		{"the project beats the top", "packages/core", "unit", nil, view{70.0, 0.5, true, "fail", []string{"coverage"}}},
		{"the suite beats the project", "packages/core", "integration", nil, view{40.0, 0.5, false, "fail", []string{"coverage"}}},
		{"--gate beats the suite", "packages/core", "integration", []string{"coverage.min=85", "findings.worsened=warn"},
			view{85.0, 0.5, false, "warn", []string{"coverage"}}},
		{"--gate at a project level", "packages/core", "unit", []string{"projects.packages/core.coverage.min=75"},
			view{75.0, 0.5, true, "fail", []string{"coverage"}}},
		{"--gate at another project's level leaves this one", "apps/web", "unit", []string{"projects.packages/core.coverage.min=75"},
			view{60.0, 0.5, true, "warn", []string{}}},
	}
	for _, c := range cases {
		if got := of(rulesOf(t, sets, c.project, c.suite, c.overrides...)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.what, got, c.want)
		}
	}
	// Unset keys keep the defaults: the finding ratchet's rules.
	r := rulesOf(t, nil, ".", "test")
	if r.Findings != (config.FindingsGate{New: "fail", Worsened: "warn", NewlyJudged: "warn", CoverageIgnore: "warn", LoggedError: "fail",
		LoggedWarning: "warn", Swallowed: "fail"}) || r.Coverage.NoDrop != nil {
		t.Fatalf("defaults: %+v %+v", r.Findings, r.Coverage)
	}
	if _, err := Resolve(config.Default().Gates, ".", "test", []string{"coverage.minimum=1"}); err == nil {
		t.Fatal("an unknown --gate key resolved")
	}
}
