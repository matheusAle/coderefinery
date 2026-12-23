package mutate

// Per-test limits (mutants.limits per-test, the default): a mutant run
// narrowed to its covering tests gets a timeout and a memory limit sized from
// the tests it runs, not from the whole suite's canary. Narrowed runs are
// often one to three tests of a few milliseconds; with the suite's limits a
// runaway mutant (an endless loop, an unbounded allocation) ran up to 10 x
// the whole suite's time, and grew to 4 x the whole suite's memory, before
// it was killed.
//
//   - timeout: max(min-timeout, timeout-factor x the selected tests' stored
//     durations + 3 x the group's measured overhead), never above the
//     suite's. The overhead is what the canary took beyond its tests (its
//     wall time minus the sum of its tests' durations, at least 0): the
//     runner starting, collecting, building; mutants.timeout-overhead-s
//     replaces 3 x it;
//   - memory: max(min-memory-mb, memory-factor x the largest stored peak of
//     the selected tests + the runner's baseline), never above the suite's
//     (itself capped by 0.6 x RAM / workers). The baseline is the canary's
//     peak minus the largest peak of any test, at least 0;
//     mutants.memory-overhead-mb replaces it. Peaks are stored where each
//     test runs in a process of its own (store.Test.Peak);
//   - a selected test without a stored duration (peak) gives the run the
//     suite's timeout (memory limit): the run note counts them.
//
// A whole-suite run (no footprints, a command that cannot select, a
// survivor's confirmation) keeps the suite's limits, and so does every run
// under mutants.limits suite. A kill at a per-test limit is confirmed
// (confirmLimits): a <memory> kill runs again with the suite's limits; a
// <timeout> kill runs again with the suite's timeout unless its limit held
// (held: heldMargin x what its run takes by the group's narrowed runs that
// ended, the load and rebuilds they saw) and the same tests on unmutated
// code end within 1/heldMargin of it (fits: their own time now, which a
// stored duration may under-report). A runaway then costs its per-test
// timeout and one short unmutated run, not the suite's timeout.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// mutants.limits values (Request.Limits).
const (
	LimitsPerTest = "per-test"
	LimitsSuite   = "suite"
)

// overheadMargin is how many times the measured per-run overhead a
// narrowed run's timeout adds; heldMargin how many times its run's time
// under this load, predicted (held) and measured on unmutated code (fits), a
// per-test timeout must hold for its kill to stand without a run with the
// suite's timeout. heldMargin < overheadMargin: a run of tests of a few
// milliseconds, its time all overhead, keeps its kill under up to 1.5 x the
// load the canary ran under.
const (
	overheadMargin = 3
	heldMargin     = 2
)

// runLimits are the limits of a pass of a group's mutant runs: suite is a
// whole-suite run's (raised by confirmLimits), sized whether a narrowed
// run's are sized from its tests (perTest).
type runLimits struct {
	suite Limits
	sized bool
}

// sizing is what a group's per-test limits are sized from, set once after
// its canary (sizeGroup).
type sizing struct {
	overhead float64 // seconds a run takes beyond its tests: measured, or mutants.timeout-overhead-s
	extra    float64 // seconds a narrowed run's timeout adds: overheadMargin x the measured overhead, or the override
	base     int64   // the runner's baseline memory, bytes: measured, or mutants.memory-overhead-mb
	// ratios are, for each narrowed run with per-test limits that ended by
	// itself, its seconds over its prediction (its tests' durations + the
	// overhead): the load and rebuilds the group's mutants run under.
	ratios []float64
}

// limitStats counts the narrowed runs' limits for the run's note.
type limitStats struct {
	timeouts    []time.Duration // the sized timeouts
	memories    []int64         // the sized memory limits
	noDurations int             // narrowed runs with the suite's timeout: a selected test has no stored duration
	noPeaks     int             // narrowed runs with the suite's memory limit: a selected test has no stored peak
	// kills at a per-test limit: <timeout> kept (held), <timeout> and
	// <memory> run again with the suite's limits (confirmLimits)
	keptTimeouts, timeoutsAgain, memoryAgain int
}

// perTestTimeout is a narrowed run's timeout: max(least, factor x seconds
// of its tests + extra), never above suite (0 = none: no timeout).
func perTestTimeout(least, factor, seconds, extra float64, suite time.Duration) time.Duration {
	if suite <= 0 {
		return 0
	}
	return min(suite, time.Duration(max(least, factor*seconds+extra)*float64(time.Second)))
}

// perTestMemory is a narrowed run's memory limit: max(least, factor x the
// largest peak of its tests + base), never above suite (0 = no limit).
func perTestMemory(least int64, factor float64, peak, base, suite int64) int64 {
	if suite <= 0 {
		return 0
	}
	return min(suite, max(least, int64(factor*float64(peak))+base))
}

// sizeGroup sets what the group's per-test limits are sized from, after its
// canary: the overhead (the canary's wall time minus its tests' durations,
// parents left out, at least 0) and the runner's baseline memory (the
// canary's peak minus the largest stored peak, at least 0), each replaced by
// its config override when set.
func (e *engine) sizeGroup(g *groupPlan) {
	c := g.canary
	measured := max(0, c.seconds-c.testSeconds)
	g.sizing.overhead, g.sizing.extra = measured, overheadMargin*measured
	if v := e.req.TimeoutOverhead; v != nil {
		g.sizing.overhead, g.sizing.extra = *v, *v
	}
	var largest int64
	for _, p := range e.peaks {
		largest = max(largest, p)
	}
	g.sizing.base = max(0, c.peak-largest)
	if v := e.req.MemoryOverheadMB; v != nil {
		g.sizing.base = int64(*v) << 20
	}
}

// perTest is a narrowed run's limits (mutants.limits per-test) and its
// predicted seconds (its tests' durations + the overhead; 0 when a test has
// no stored duration): the suite's, with the timeout sized when every
// selected test has a stored duration and the memory limit when every one
// has a stored peak.
func (e *engine) perTest(g *groupPlan, tests []string, suite Limits) (Limits, float64) {
	lim, predicted := suite, 0.0
	seconds, timed := 0.0, true
	var peak int64
	peaked := len(e.peaks) > 0
	for _, id := range tests {
		t, ok := e.results[id]
		if timed = timed && ok; timed {
			seconds += t.Duration
		}
		p, ok := e.peaks[id]
		if peaked = peaked && ok; peaked {
			peak = max(peak, p)
		}
	}
	if timed && suite.Timeout > 0 {
		lim.Timeout = perTestTimeout(e.req.MinTimeout, e.req.TimeoutFactor, seconds, g.sizing.extra, suite.Timeout)
		predicted = seconds + g.sizing.overhead
	}
	if peaked && suite.Memory > 0 {
		lim.Memory = perTestMemory(int64(e.req.MinMemoryMB)<<20, e.req.MemoryFactor, peak, g.sizing.base, suite.Memory)
	}
	e.lock.Lock()
	defer e.lock.Unlock()
	switch {
	case timed && suite.Timeout > 0:
		e.limits.timeouts = append(e.limits.timeouts, lim.Timeout)
	case suite.Timeout > 0:
		e.limits.noDurations++
	}
	switch {
	case peaked && suite.Memory > 0:
		e.limits.memories = append(e.limits.memories, lim.Memory)
	case suite.Memory > 0:
		e.limits.noPeaks++
	}
	return lim, predicted
}

// held reports whether a <timeout> kill at a per-test limit may stand
// without a run with the suite's timeout, by the group's own runs: its limit
// holds heldMargin x its prediction scaled by the median ratio of the
// group's narrowed runs that ended (what such a run takes under this load,
// rebuilds included). With no prediction or no run that ended to scale it
// by, it may not.
func (g *groupPlan) held(o *siteOutcome) bool {
	ratio := median(g.sizing.ratios)
	return o.predicted > 0 && ratio > 0 && o.lim.Timeout.Seconds() >= heldMargin*ratio*o.predicted
}

// fits runs, for each <timeout> kill of refs that held, the same tests on
// unmutated code (a worker's copy between mutants, a schemata build with no
// switch on) with that kill's timeout and the suite's memory limits, and
// reports whether they ended within 1/heldMargin of it: the limit then held
// the tests' own time now, and the kill stands. A run cut short or with no
// report does not fit: the kill runs again with the suite's limits.
func (e *engine) fits(ctx context.Context, g *groupPlan, refs []siteRef, suite Limits) ([]bool, error) {
	out := make([]bool, len(refs))
	err := e.parallel(ctx, len(refs), func(worker string, i int) error {
		o := e.out[refs[i]]
		res, _, err := e.once(g, worker, o.tests, Limits{Timeout: o.lim.Timeout, Memory: suite.Memory, Build: suite.Build})
		out[i] = err == nil && !res.CutShort() && res.Seconds*heldMargin <= o.lim.Timeout.Seconds()
		return nil
	})
	return out, err
}

// note is the run note's line on the narrowed runs' limits ("" when
// none ran with per-test limits): how many were sized, their median
// timeout and memory limit, and how many kept the suite's, and why.
func (s *limitStats) note() string {
	n := len(s.timeouts) + s.noDurations
	if n == 0 && len(s.memories) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "limits: per-test for %d narrowed run(s)", len(s.timeouts))
	var medians []string
	if len(s.timeouts) > 0 {
		medians = append(medians, slices.Sorted(slices.Values(s.timeouts))[len(s.timeouts)/2].Round(10*time.Millisecond).String())
	}
	if len(s.memories) > 0 {
		medians = append(medians, fmt.Sprintf("%d MB", slices.Sorted(slices.Values(s.memories))[len(s.memories)/2]>>20))
	}
	if len(medians) > 0 {
		fmt.Fprintf(&b, " (median %s)", strings.Join(medians, ", "))
	}
	if s.noDurations > 0 {
		fmt.Fprintf(&b, ", suite for %d (no durations)", s.noDurations)
	}
	if s.noPeaks > 0 {
		fmt.Fprintf(&b, "; memory: suite for %d (no per-test peaks)", s.noPeaks)
	}
	if s.keptTimeouts+s.timeoutsAgain+s.memoryAgain > 0 {
		fmt.Fprintf(&b, "; kills at a per-test limit: %d <timeout> kept (the limit held %d x the tests' time on unmutated code and "+
			"under this load), %d <timeout> and %d <memory> run again with the suite's limits", s.keptTimeouts, heldMargin, s.timeoutsAgain, s.memoryAgain)
	}
	return b.String()
}
