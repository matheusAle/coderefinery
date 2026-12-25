package gate

// The gates of one (project, suite) (design-monorepo §11.3): the top-level
// gates, then gates.projects.<dir>, then its suites.<name>, each level
// overriding the keys it sets; measure's --gate KEY=VALUE beats them all.

import (
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/config"
)

// Resolve is the gate rules of (project, suite) under g and the --gate
// overrides (keys below gates, as --set addresses them). An override of
// projects.<dir>… sets that level before the levels merge; any other key
// is applied to the merged rules, so it beats every level.
func Resolve(g config.Gates, project, suite string, overrides []string) (config.GateRules, error) {
	cfg := config.Default()
	cfg.Gates = g
	var top []string
	for _, kv := range overrides {
		if strings.HasPrefix(kv, "projects.") {
			if err := cfg.Set("gates." + kv); err != nil {
				return config.GateRules{}, err
			}
			continue
		}
		top = append(top, kv)
	}
	r := cfg.Gates.GateRules
	if p, ok := cfg.Gates.Projects[project]; ok {
		r = merge(r, p.GateRules)
		if s, ok := p.Suites[suite]; ok {
			r = merge(r, s)
		}
	}
	if len(top) == 0 {
		return r, nil
	}
	out := config.Default()
	out.Gates = config.Gates{GateRules: r}
	for _, kv := range top {
		if err := out.Set("gates." + kv); err != nil {
			return config.GateRules{}, err
		}
	}
	return out.Gates.GateRules, nil
}

// merge is r with every key over sets replaced.
func merge(r, over config.GateRules) config.GateRules {
	r.Coverage = mergeMetric(r.Coverage, over.Coverage)
	r.Mutation = mergeMetric(r.Mutation, over.Mutation)
	r.Crap = mergeCount(r.Crap, over.Crap)
	r.Duplication = mergeCount(r.Duplication, over.Duplication)
	for _, f := range []struct{ to, from *string }{{&r.Findings.New, &over.Findings.New}, {&r.Findings.Worsened, &over.Findings.Worsened},
		{&r.Findings.NewlyJudged, &over.Findings.NewlyJudged}, {&r.Findings.CoverageIgnore, &over.Findings.CoverageIgnore},
		{&r.Findings.LoggedError, &over.Findings.LoggedError}, {&r.Findings.LoggedWarning, &over.Findings.LoggedWarning},
		{&r.Findings.Swallowed, &over.Findings.Swallowed}} {
		if *f.from != "" {
			*f.to = *f.from
		}
	}
	if over.Require != nil {
		r.Require = over.Require
	}
	return r
}

func mergeMetric(m, over config.MetricGate) config.MetricGate {
	if over.NoDrop != nil {
		m.NoDrop = over.NoDrop
	}
	if over.Tolerance != nil {
		m.Tolerance = over.Tolerance
	}
	if over.Min != nil {
		m.Min = over.Min
	}
	if over.ChangedLines != nil {
		m.ChangedLines = over.ChangedLines
	}
	return m
}

func mergeCount(c, over config.CountGate) config.CountGate {
	if over.NoDrop != nil {
		c.NoDrop = over.NoDrop
	}
	if over.Tolerance != nil {
		c.Tolerance = over.Tolerance
	}
	if over.Max != nil {
		c.Max = over.Max
	}
	return c
}
