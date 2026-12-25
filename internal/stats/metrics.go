// Package stats is the one definition of coderefinery's numbers
// (docs/design-cli.md §2.6 stats): line and arm coverage, functions and
// CRAP, duplicate pairs, mutants by outcome with the mutation score and the
// kill rate, tests and their offenders, suite seconds. A Tally counts them
// over one scope; Numbers turns it into the named metrics `coderefinery
// stats` prints, a record line stores (internal/history) and the gates
// judge (internal/gate). A metric whose layer the scope lacks is absent,
// never 0.
//
// Scopes: a suite's own numbers (Own: its runs, the coverage of its
// project's files) and the union over suites (Union: project, repository,
// file and function), as assay, refine and `store merge --gate` read a
// snapshot.
package stats

import (
	"math"

	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// Metric names: the keys of stats' rows, a record line's metrics and
// totals, and `history --metric`.
const (
	Coverage      = "coverage"     // line coverage %: hit ÷ executable lines
	ArmCoverage   = "arm_coverage" // branch-arm coverage %: taken ÷ reported arms (branch and branch-count granularity)
	E2ECoverage   = "e2e_coverage" // line coverage % by the e2e suites, kept apart
	Functions     = store.TotalFunctions
	CrapMax       = "crap_max"
	CrapOver      = store.TotalCrapOver // functions at or over thresholds.crap (assay's findings)
	DupPairs      = store.TotalDupPairs // duplicate pairs at or over thresholds.dry
	Mutants       = store.TotalMutants
	Killed        = store.TotalKilled // every kill, the sentinel kills included
	Survived      = store.TotalSurvived
	Uncovered     = "uncovered"
	Timeout       = "timeout" // killed by <timeout>, no test
	Memory        = "memory"  // killed by <memory>, no test
	Build         = "build"   // killed by <build>, no test
	MutationScore = store.TotalMutationScore
	KillRate      = store.TotalKillRate
	Tests         = store.TotalTests
	Failed        = "failed"
	Flaky         = "flaky"
	ZeroKill      = store.TotalZeroKill
	Shadowed      = store.TotalShadowed
	LostGuards    = "lost_guards" // sites the baseline killed that no test runs now (refine's lost-guard findings)
	Seconds       = store.TotalSuiteSeconds
	// What passing tests logged (design-cli §2.4, "Logged errors"): the
	// signatures of each kind, a signature two tests or suites of a project
	// logged counted once, as refine's logs section groups them.
	LoggedErrors   = "logged_errors"
	LoggedWarnings = "logged_warnings"
	Swallowed      = "swallowed"
)

// Def is one metric as stats prints it.
type Def struct {
	Key   string `json:"key"`
	Title string `json:"title"` // the text column
	Unit  string `json:"unit"`  // "%", "s" or "" (a count)
	// Better is the direction of an improvement: "up", "down" or "" (neither:
	// a size). --sort puts the worst first.
	Better string `json:"better"`
	Layer  string `json:"layer"` // what measures it: a measure layer, assay or refine
}

// Defs is every metric in print order.
var Defs = []Def{
	{Coverage, "Cov%", "%", "up", string(store.Coverage)},
	{ArmCoverage, "Arms%", "%", "up", string(store.Coverage)},
	{E2ECoverage, "E2E cov%", "%", "up", string(store.Coverage)},
	{Functions, "Fns", "", "", "assay"},
	{CrapMax, "CRAP max", "", "down", "assay"},
	{CrapOver, "CRAP≥", "", "down", "assay"},
	{DupPairs, "Dups", "", "down", "assay"},
	{Mutants, "Mutants", "", "", string(store.Mutants)},
	{Killed, "Killed", "", "", string(store.Mutants)},
	{Survived, "Survived", "", "down", string(store.Mutants)},
	{Uncovered, "Uncov", "", "down", string(store.Mutants)},
	{Timeout, "<timeout>", "", "", string(store.Mutants)},
	{Memory, "<memory>", "", "", string(store.Mutants)},
	{Build, "<build>", "", "", string(store.Mutants)},
	{MutationScore, "Score%", "%", "up", string(store.Mutants)},
	{KillRate, "Kill%", "%", "up", string(store.Mutants)},
	{Tests, "Tests", "", "", string(store.Results)},
	{Failed, "Failed", "", "down", string(store.Results)},
	{Flaky, "Flaky", "", "down", string(store.Results)},
	{ZeroKill, "Zero-kill", "", "down", "refine"},
	{Shadowed, "Shadowed", "", "down", "refine"},
	{LostGuards, "Lost guards", "", "down", "refine"},
	{Seconds, "Suite s", "s", "down", string(store.Results)},
	{LoggedErrors, "Logged err", "", "down", string(store.Results)},
	{LoggedWarnings, "Logged warn", "", "down", string(store.Results)},
	{Swallowed, "Swallowed", "", "down", string(store.Results)},
}

// DefOf is the metric named key (ok false: no such metric).
func DefOf(key string) (Def, bool) {
	for _, d := range Defs {
		if d.Key == key {
			return d, true
		}
	}
	return Def{}, false
}

// Tally is one scope's counts. Each flag says its layer judged the scope;
// a metric of a layer that did not is absent from Numbers.
type Tally struct {
	Covered    bool // a coverage run of the scope
	Exec, Hit  int
	Armed      bool // its coverage's granularity names branch arms
	Arms, Took int
	E2E        bool // an e2e suite's coverage of the scope
	E2EExec    int
	E2EHit     int

	Assayed   bool // assay judged the snapshot
	Scored    bool // assay stored its scored functions (store.CrapRow)
	Functions int
	CrapMax   *float64 // the highest CRAP of a function whose coverage was judged
	CrapOver  int
	DupPairs  int

	Mutated                              bool
	Mutants, Killed, Survived, Uncovered int
	Timeout, Memory, Build               int
	Ran                                  bool // a results run
	Tests, Failed, Flaky                 int
	Seconds                              float64
	KillsJudged                          bool // refine judged the kills
	ZeroKill, Shadowed                   int
	LostJudged                           bool // refine judged the lost guards against a baseline
	LostGuards                           int
	// LogsJudged: every results run counted captured logs (store.LogsCaptured);
	// logged holds the signatures, "<project>\x00<kind>\x00<signature>"
	// → its kind.
	LogsJudged bool
	logsOld    bool // a results run counted captured none
	logged     map[string]string
}

func round1(v float64) float64 { return math.Round(10*v) / 10 }

// round4 is a difference rounded to 4 places, so float noise (100 - 85.7)
// reads as 14.3.
func round4(v float64) float64 { return math.Round(v*1e4) / 1e4 }

func pct(n, of int) float64 { return round1(100 * float64(n) / float64(of)) }

// Numbers is the tally's metrics: every number its layers judged. A
// percentage is rounded to one place; mutation_score is killed ÷ every
// site, kill_rate killed ÷ (killed + survived), absent when no site ran.
func (t Tally) Numbers() map[string]float64 {
	out := map[string]float64{}
	if t.Covered && t.Exec > 0 {
		out[Coverage] = pct(t.Hit, t.Exec)
	}
	if t.Armed && t.Arms > 0 {
		out[ArmCoverage] = pct(t.Took, t.Arms)
	}
	if t.E2E && t.E2EExec > 0 {
		out[E2ECoverage] = pct(t.E2EHit, t.E2EExec)
	}
	if t.Assayed {
		out[CrapOver], out[DupPairs] = float64(t.CrapOver), float64(t.DupPairs)
	}
	if t.Scored {
		out[Functions] = float64(t.Functions)
		if t.CrapMax != nil {
			out[CrapMax] = round1(*t.CrapMax)
		}
	}
	if t.Mutated && t.Mutants > 0 {
		out[Mutants], out[Killed], out[Survived], out[Uncovered] = float64(t.Mutants), float64(t.Killed), float64(t.Survived), float64(t.Uncovered)
		out[Timeout], out[Memory], out[Build] = float64(t.Timeout), float64(t.Memory), float64(t.Build)
		out[MutationScore] = pct(t.Killed, t.Mutants)
		if judged := t.Killed + t.Survived; judged > 0 {
			out[KillRate] = pct(t.Killed, judged)
		}
	}
	if t.Ran {
		out[Tests], out[Failed], out[Flaky] = float64(t.Tests), float64(t.Failed), float64(t.Flaky)
		out[Seconds] = math.Round(100*t.Seconds) / 100
	}
	if t.KillsJudged {
		out[ZeroKill], out[Shadowed] = float64(t.ZeroKill), float64(t.Shadowed)
	}
	if t.LostJudged {
		out[LostGuards] = float64(t.LostGuards)
	}
	if t.LogsJudged && !t.logsOld {
		out[LoggedErrors], out[LoggedWarnings], out[Swallowed] = 0, 0, 0
		for _, kind := range t.logged {
			switch kind {
			case "error":
				out[LoggedErrors]++
			case "warning":
				out[LoggedWarnings]++
			case "swallowed":
				out[Swallowed]++
			}
		}
	}
	return out
}

// logs adds a results run's logged signatures (nil when it captured none).
func (t *Tally) logs(r store.Run, logs []store.Log) {
	if !store.LogsCaptured(r) {
		t.logsOld = true
		return
	}
	t.LogsJudged = true
	if t.logged == nil {
		t.logged = map[string]string{}
	}
	for _, l := range logs {
		t.logged[r.Module.Dir+"\x00"+l.Kind+"\x00"+l.Signature] = l.Kind
	}
}

// mutant counts one site's outcome: killed (by a test, or only by a
// sentinel), survived or uncovered.
func (t *Tally) mutant(outcome store.Outcome, sentinel string) {
	t.Mutated = true
	t.Mutants++
	switch outcome {
	case store.Killed:
		t.Killed++
		switch sentinel {
		case store.SentinelTimeout:
			t.Timeout++
		case store.SentinelMemory:
			t.Memory++
		case store.SentinelBuild:
			t.Build++
		}
	case store.Survived:
		t.Survived++
	case store.Uncovered:
		t.Uncovered++
	}
}

// crap counts one scored function.
func (t *Tally) crap(r store.CrapRow) {
	t.Functions++
	if r.Crap != nil && (t.CrapMax == nil || *r.Crap > *t.CrapMax) {
		v := *r.Crap
		t.CrapMax = &v
	}
}
