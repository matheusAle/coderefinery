package config

// The gates section (docs/design-monorepo.md §11.3, docs/design-cli.md
// §2.8): metric thresholds and the finding ratchet, with per-project and
// per-suite overrides. Parsed and validated; P5 judges with it.

import (
	"path/filepath"
	"regexp"
	"strings"
)

// Gates is the gates section: the top-level rules and the overrides.
// Precedence (P5): gates.projects.<dir>.suites.<name> > gates.projects.<dir>
// > gates; measure's --gate KEY=VALUE beats all.
type Gates struct {
	GateRules
	Projects map[string]ProjectGates `json:"projects"`
}

// ProjectGates are one project's overrides (keyed by its dir) and its
// suites' (keyed by suite name).
type ProjectGates struct {
	GateRules
	Suites map[string]GateRules `json:"suites"`
}

// GateRules are the keys every level may set. A nil pointer, an empty
// findings rule or a nil require list is unset: at the top level the
// default (a metric gate off, tolerance 0), below it the level above's.
type GateRules struct {
	Coverage    MetricGate   `json:"coverage"`
	Mutation    MetricGate   `json:"mutation"`
	Crap        CountGate    `json:"crap"`
	Duplication CountGate    `json:"duplication"`
	Findings    FindingsGate `json:"findings"`
	Require     []string     `json:"require"` // layers that must be judged (exit 4)
}

// MetricGate is a percentage gate: line coverage, or the mutation score.
type MetricGate struct {
	NoDrop       *bool    `json:"no-drop"`       // not below the baseline by more than Tolerance points
	Tolerance    *float64 `json:"tolerance"`     // points
	Min          *float64 `json:"min"`           // at least, %
	ChangedLines *float64 `json:"changed-lines"` // at least, % of the executable lines the change adds or edits
}

// CountGate is a count gate: functions at or over thresholds.crap, or
// duplicate pairs at or over thresholds.dry.
type CountGate struct {
	NoDrop    *bool    `json:"no-drop"`   // not above the baseline's count + Tolerance
	Tolerance *float64 `json:"tolerance"` // a count
	Max       *int     `json:"max"`       // at most
}

// FindingsGate is the finding ratchet: "fail" or "warn" per class, and per
// kind of what passing tests logged (design-cli §2.4, "Logged errors"): a
// new signature of a kind gates only when both new and its kind's rule
// fail; "warn" lists it, and refine alone does not exit 3 on it either.
type FindingsGate struct {
	New            string `json:"new"`
	Worsened       string `json:"worsened"`
	NewlyJudged    string `json:"newly-judged"`
	CoverageIgnore string `json:"coverage-ignore"` // an ignore pragma added on a changed line (§13.4)
	LoggedError    string `json:"logged-error"`    // an error a passing test logged: fail by default
	LoggedWarning  string `json:"logged-warning"`  // a warning a passing test logged: warn by default
	Swallowed      string `json:"swallowed"`       // a failure a passing test swallowed: fail by default
}

// Kind is the rule of a finding kind of its own (the logged kinds:
// "logged-error", "logged-warning", "swallowed"); "" for every other kind,
// which only its class's rule judges.
func (f FindingsGate) Kind(kind string) string {
	switch kind {
	case "logged-error":
		return f.LoggedError
	case "logged-warning":
		return f.LoggedWarning
	case "swallowed":
		return f.Swallowed
	}
	return ""
}

// Finding rule values.
const (
	Fail = "fail"
	Warn = "warn"
)

func defaultGates() Gates {
	return Gates{GateRules: GateRules{Findings: FindingsGate{New: Fail, Worsened: Warn, NewlyJudged: Warn, CoverageIgnore: Warn,
		LoggedError: Fail, LoggedWarning: Warn, Swallowed: Fail}, Require: []string{}}}
}

var suiteName = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]*$`)

// IsSuiteName says whether name is a valid suite name (design-monorepo
// §4.1: [a-z0-9][a-z0-9_.-]*).
func IsSuiteName(name string) bool { return suiteName.MatchString(name) }

// IsProjectDir says whether dir names a project: a clean path relative to
// the root, "." the root itself.
func IsProjectDir(dir string) bool {
	return dir != "" && !filepath.IsAbs(dir) && filepath.Clean(dir) == dir && dir != ".." && !strings.HasPrefix(dir, "../")
}

func (g Gates) validate(bad func(string, ...any)) {
	g.GateRules.validate("gates", true, bad)
	for dir, p := range g.Projects {
		key := "gates.projects." + dir
		if !IsProjectDir(dir) {
			bad("gates.projects: %q must be a clean dir relative to the root", dir)
		}
		p.GateRules.validate(key, false, bad)
		for name, s := range p.Suites {
			if !IsSuiteName(name) {
				bad("%s.suites: %q is not a suite name ([a-z0-9][a-z0-9_.-]*)", key, name)
			}
			s.validate(key+".suites."+name, false, bad)
		}
	}
}

// validate checks one level; top requires every findings rule.
func (r GateRules) validate(key string, top bool, bad func(string, ...any)) {
	for name, m := range map[string]MetricGate{"coverage": r.Coverage, "mutation": r.Mutation} {
		tolerance(key+"."+name, m.Tolerance, bad)
		for field, v := range map[string]*float64{"min": m.Min, "changed-lines": m.ChangedLines} {
			if v != nil && (*v < 0 || *v > 100) {
				bad("%s.%s.%s must be a percentage in [0, 100] or null (off), got %v", key, name, field, *v)
			}
		}
	}
	for name, c := range map[string]CountGate{"crap": r.Crap, "duplication": r.Duplication} {
		tolerance(key+"."+name, c.Tolerance, bad)
		if c.Max != nil && *c.Max < 0 {
			bad("%s.%s.max must be ≥ 0 or null (off), got %d", key, name, *c.Max)
		}
	}
	for field, v := range map[string]string{"new": r.Findings.New, "worsened": r.Findings.Worsened,
		"newly-judged": r.Findings.NewlyJudged, "coverage-ignore": r.Findings.CoverageIgnore, "logged-error": r.Findings.LoggedError,
		"logged-warning": r.Findings.LoggedWarning, "swallowed": r.Findings.Swallowed} {
		if v != Fail && v != Warn && (top || v != "") {
			bad(`%s.findings.%s must be "fail" or "warn", got %q`, key, field, v)
		}
	}
	for _, l := range r.Require {
		if !contains(Layers, l) {
			bad("%s.require: unknown layer %q (one of %s)", key, l, strings.Join(Layers, ", "))
		}
	}
}

func tolerance(key string, v *float64, bad func(string, ...any)) {
	if v != nil && *v < 0 {
		bad("%s.tolerance must be ≥ 0, got %v", key, *v)
	}
}

// gateFields are the keys of a GateRules level; projectFields a project's.
var (
	gateFields    = map[string]bool{"coverage": true, "mutation": true, "crap": true, "duplication": true, "findings": true, "require": true}
	projectFields = map[string]bool{"coverage": true, "mutation": true, "crap": true, "duplication": true, "findings": true, "require": true, "suites": true}
)
