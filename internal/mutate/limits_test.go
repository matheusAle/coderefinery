package mutate

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/store"
)

func TestPerTestLimitsAreSizedFromTheTestsAndCappedByTheSuites(t *testing.T) {
	suite := 30 * time.Second
	for _, c := range []struct {
		name                          string
		least, factor, seconds, extra float64
		want                          time.Duration
	}{
		{"10 x the tests + the overhead", 2, 10, 0.5, 1.5, 6500 * time.Millisecond},
		{"tests of milliseconds: the minimum", 2, 10, 0.003, 0.9, 2 * time.Second},
		{"never above the suite's", 2, 10, 4, 1, suite},
		{"an override of 0 adds nothing", 0.5, 10, 0.2, 0, 2 * time.Second},
	} {
		if got := perTestTimeout(c.least, c.factor, c.seconds, c.extra, suite); got != c.want {
			t.Errorf("%s: timeout %s, want %s", c.name, got, c.want)
		}
	}
	if got := perTestTimeout(2, 10, 1, 1, 0); got != 0 {
		t.Errorf("no suite timeout, no per-test one: %s", got)
	}
	const mb = 1 << 20
	for _, c := range []struct {
		name                     string
		least, peak, base, suite int64
		want                     int64
	}{
		{"4 x the largest peak + the baseline", 100 * mb, 300 * mb, 50 * mb, 4000 * mb, 1250 * mb},
		{"small tests: the minimum", 1024 * mb, 20 * mb, 40 * mb, 4000 * mb, 1024 * mb},
		{"never above the suite's (its 0.6 x RAM cap included)", 100 * mb, 900 * mb, 0, 2000 * mb, 2000 * mb},
	} {
		if got := perTestMemory(c.least, 4, c.peak, c.base, c.suite); got != c.want {
			t.Errorf("%s: memory %d MB, want %d MB", c.name, got/mb, c.want/mb)
		}
	}
	if got := perTestMemory(100*mb, 4, 10*mb, 0, 0); got != 0 {
		t.Errorf("no suite memory limit (no guard), no per-test one: %d", got)
	}
}

// The overhead is the canary's time beyond its tests (at least 0), 3 x of
// it added to a timeout; the baseline the canary's peak beyond the largest
// test's (at least 0); a config value replaces each.
func TestAGroupsOverheadsAreMeasuredOrTakenFromTheConfig(t *testing.T) {
	const mb = 1 << 20
	e := &engine{peaks: map[string]int64{"a": 40 * mb, "b": 90 * mb}}
	g := &groupPlan{canary: &canary{seconds: 1.5, testSeconds: 0.25, peak: 400 * mb}}
	e.sizeGroup(g)
	if got, want := g.sizing, (sizing{overhead: 1.25, extra: 3.75, base: 310 * mb}); !reflect.DeepEqual(got, want) {
		t.Fatalf("measured %+v, want %+v", got, want)
	}
	g.canary = &canary{seconds: 0.4, testSeconds: 2.5, peak: 50 * mb} // tests in parallel; a canary the sampler saw small
	e.sizeGroup(g)
	if got, want := g.sizing, (sizing{}); !reflect.DeepEqual(got, want) {
		t.Fatalf("clamped at 0: %+v", got)
	}
	s, m := 0.75, 64
	e.req.TimeoutOverhead, e.req.MemoryOverheadMB = &s, &m
	e.sizeGroup(g)
	if got, want := g.sizing, (sizing{overhead: 0.75, extra: 0.75, base: 64 * mb}); !reflect.DeepEqual(got, want) {
		t.Fatalf("the config's, as given: %+v, want %+v", got, want)
	}
}

// A narrowed run's timeout is sized when every test it runs has a stored
// duration, its memory limit when every one has a stored peak; otherwise
// the suite's, counted for the note.
func TestPerTestFallsBackToTheSuitesLimitPerMissingNumber(t *testing.T) {
	const mb = 1 << 20
	e := &engine{req: Request{MinTimeout: 2, TimeoutFactor: 10, MinMemoryMB: 100, MemoryFactor: 4},
		results: map[string]store.Test{"a": {Key: "a", Duration: 0.4}, "b": {Key: "b", Duration: 0.1}, "c": {Key: "c"}},
		peaks:   map[string]int64{"a": 30 * mb, "b": 60 * mb}}
	g := &groupPlan{sizing: sizing{overhead: 0.5, extra: 1.5, base: 20 * mb}}
	suite := Limits{Timeout: 20 * time.Second, Memory: 2000 * mb, Build: 3000 * mb}
	type got struct {
		lim       Limits
		predicted float64
	}
	run := func(tests ...string) got {
		lim, p := e.perTest(g, tests, suite)
		return got{lim, p}
	}
	for _, c := range []struct {
		tests []string
		want  got
	}{
		{[]string{"a", "b"}, got{Limits{Timeout: 6500 * time.Millisecond, Memory: 260 * mb, Build: 3000 * mb}, 1}},
		{[]string{"a", "c"}, got{Limits{Timeout: 5500 * time.Millisecond, Memory: 2000 * mb, Build: 3000 * mb}, 0.9}}, // c: no peak
		{[]string{"a", "x"}, got{Limits{Timeout: 20 * time.Second, Memory: 2000 * mb, Build: 3000 * mb}, 0}},          // x: nothing stored
	} {
		if g := run(c.tests...); !reflect.DeepEqual(g, c.want) {
			t.Errorf("%v: %+v, want %+v", c.tests, g, c.want)
		}
	}
	want := limitStats{timeouts: []time.Duration{6500 * time.Millisecond, 5500 * time.Millisecond}, memories: []int64{260 * mb}, noDurations: 1, noPeaks: 2}
	if !reflect.DeepEqual(e.limits, want) {
		t.Fatalf("stats %+v, want %+v", e.limits, want)
	}
	if note := e.limits.note(); note != "limits: per-test for 2 narrowed run(s) (median 6.5s, 260 MB), suite for 1 (no durations); memory: suite for 2 (no per-test peaks)" {
		t.Fatalf("smoke: note %q", note)
	}
}

func TestTheLimitsNoteCountsThePerTestRunsAndTheirFallbacks(t *testing.T) {
	for _, c := range []struct {
		s    limitStats
		want string
	}{
		{limitStats{}, ""},
		{limitStats{timeouts: []time.Duration{3 * time.Second, time.Second, 1800 * time.Millisecond}},
			"limits: per-test for 3 narrowed run(s) (median 1.8s)"},
		{limitStats{noDurations: 4}, "limits: per-test for 0 narrowed run(s), suite for 4 (no durations)"},
		{limitStats{timeouts: []time.Duration{2 * time.Second}, keptTimeouts: 1, timeoutsAgain: 2, memoryAgain: 3},
			"limits: per-test for 1 narrowed run(s) (median 2s); kills at a per-test limit: 1 <timeout> kept (the limit held 2 x " +
				"the tests' time on unmutated code and under this load), 2 <timeout> and 3 <memory> run again with the suite's limits"},
	} {
		if got := c.s.note(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.s, got, c.want)
		}
	}
}

// demoRunaway is a timed hook: every run takes 0.6 s (its runner's
// overhead), the mutant of line 2 holding a >= 0 never ends, and a run of
// test_neg alone takes 3 s on any code (its stored 0.01 s under-reports it:
// the slow-but-honest test). runs records, per mutant of interest, the
// timeout of each of its runs.
func demoRunaway(mu *sync.Mutex, runs map[string][]time.Duration) func([]string, []string, time.Duration) (float64, bool) {
	return func(tests, lines []string, timeout time.Duration) (float64, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(lines[1], "a >= 0"):
			runs["runaway"] = append(runs["runaway"], timeout)
			return timeout.Seconds(), true
		case slices.Equal(tests, []string{demoID("test_neg")}):
			if strings.Contains(lines[3], "a - b") {
				runs["slow"] = append(runs["slow"], timeout)
			}
			return min(3, timeout.Seconds()), timeout < 3*time.Second
		}
		return 0.6, false
	}
}

// Narrowed to its covering tests, a mutant that never ends is killed at
// its per-test timeout (2 s: max(min-timeout, 10 x 0.02 s + 3 x the
// canary's 0.57 s beyond its tests)), a third of the suite's 6 s (10 x the
// canary's 0.6 s), and its kill stands: the narrowed runs that ended took
// what their tests predict, and the same tests on unmutated code end in
// 0.6 s. Under mutants.limits suite it runs to the suite's 6 s; every
// verdict is the same.
func TestARunawayIsKilledAtItsPerTestTimeout(t *testing.T) {
	var mu sync.Mutex
	verdicts := map[string]map[string]string{}
	for _, limits := range []string{LimitsPerTest, LimitsSuite} {
		runs := map[string][]time.Duration{}
		d := newDemoStore(t, true)
		req := d.request(&demoSuite{timed: demoRunaway(&mu, runs)}, ModeAll)
		req.Limits = limits
		rep, err := Measure(context.Background(), d.s, req)
		if err != nil {
			t.Fatal(err)
		}
		verdicts[limits] = outcomesByLine(rep.Mutants)
		want := map[string][]time.Duration{"runaway": {2 * time.Second}, "slow": {2 * time.Second, 6 * time.Second}}
		note := "limits: per-test for 4 narrowed run(s) (median 2s); kills at a per-test limit: 1 <timeout> kept"
		if limits == LimitsSuite {
			want, note = map[string][]time.Duration{"runaway": {6 * time.Second}, "slow": {6 * time.Second}}, ""
		}
		if !reflect.DeepEqual(runs, want) {
			t.Errorf("%s: timeouts %v, want %v", limits, runs, want)
		}
		if note != "" && !strings.Contains(rep.Note, note) || note == "" && strings.Contains(rep.Note, "limits:") {
			t.Errorf("%s: note %q, want %q", limits, rep.Note, note)
		}
	}
	want := maps.Clone(demoWant)
	want["2 > -> >="] = "killed " + store.SentinelTimeout
	if !reflect.DeepEqual(verdicts[LimitsPerTest], want) || !reflect.DeepEqual(verdicts[LimitsSuite], want) {
		t.Fatalf("verdicts per-test %v suite %v, want both %v", verdicts[LimitsPerTest], verdicts[LimitsSuite], want)
	}
}

// A test slower alone than its stored duration says (3 s against 0.01 s)
// outlasts its per-test timeout on line 4's mutant; its tests on unmutated
// code outlast it too, so the kill runs again with the suite's timeout,
// ends, and is test_neg's, as under mutants.limits suite.
func TestASlowButHonestTestIsNotKilledAtItsPerTestTimeout(t *testing.T) {
	var mu sync.Mutex
	runs := map[string][]time.Duration{}
	d := newDemoStore(t, true)
	rep, err := Measure(context.Background(), d.s, d.request(&demoSuite{timed: demoRunaway(&mu, runs)}, ModeAll))
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomesByLine(rep.Mutants)["4 + -> -"]; got != "killed "+demoID("test_neg") {
		t.Fatalf("line 4's mutant %q, want killed by test_neg", got)
	}
	if !slices.Equal(runs["slow"], []time.Duration{2 * time.Second, 6 * time.Second}) {
		t.Fatalf("smoke: line 4's mutant ran with timeouts %v, want 2s (per-test, cut short) then 6s (the suite's)", runs["slow"])
	}
	for _, part := range []string{"1 <timeout> kept", "1 <timeout> and 0 <memory> run again with the suite's limits",
		"1 <timeout> kill(s) not confirmed: the mutant ended when run again with a 6s timeout"} {
		if !strings.Contains(rep.Note, part) {
			t.Errorf("note %q lacks %q", rep.Note, part)
		}
	}
}

// With no narrowed run that ended there is no load to judge a per-test
// timeout by: its kill runs again with the suite's timeout.
func TestAPerTestTimeoutWithNoRunThatEndedIsJudgedByTheSuites(t *testing.T) {
	g := &groupPlan{}
	o := &siteOutcome{lim: Limits{Timeout: 2 * time.Second}, predicted: 0.5}
	if g.held(o) {
		t.Fatal("no ratio: not held")
	}
	g.sizing.ratios = []float64{1, 1.2, 5}
	if !g.held(o) {
		t.Fatal("smoke: 2s holds 2 x 1.2 x 0.5s")
	}
	g.sizing.ratios = []float64{2.5}
	if g.held(o) || g.held(&siteOutcome{lim: o.lim}) {
		t.Fatal("2s does not hold 2 x 2.5 x 0.5s, nor a run with no prediction")
	}
}

// timedRunner is the real runner that records, for each run of a source
// holding mark, its timeout and how long it took.
type timedRunner struct {
	*CommandRunner
	mark string
	mu   sync.Mutex
	runs [][2]time.Duration
}

func (r *timedRunner) Run(ctx context.Context, c Command, cwd string, lim Limits) CommandResult {
	res := r.CommandRunner.Run(ctx, c, cwd, lim)
	if src, _ := os.ReadFile(filepath.Join(cwd, "src", "demo.py")); strings.Contains(string(src), r.mark) {
		r.mu.Lock()
		r.runs = append(r.runs, [2]time.Duration{lim.Timeout, time.Duration(res.Seconds * float64(time.Second))})
		r.mu.Unlock()
	}
	return res
}

// demoScript is the demo suite as a shell script (argv: results file,
// selected test ids): every run first takes overhead; a source holding
// runaway hangs; with $ALLOC it allocates $MB_<n> MB per mutation n of
// line 2 ("a >= 0" 1, "a > 1" 2, anything else 0) before its tests run.
const demoScript = `results=$1; shift
sleep "$OVERHEAD"
src=src/demo.py
mb=$MB_0
if grep -q 'a >= 0' $src; then mb=$MB_1; fi
if grep -q 'a > 1' $src; then mb=$MB_2; fi
if [ -n "$RUNAWAY" ] && grep -q "$RUNAWAY" $src; then exec sleep 600; fi
if [ "${mb:-0}" -gt 0 ]; then CODEREFINERY_TEST_ALLOC_MB=$mb "$ALLOC"; fi
l3=$(sed -n 3p $src); l4=$(sed -n 4p $src)
code=0
mkdir -p "$(dirname "$results")"
{
  printf '<testsuites><testsuite name="pytest">'
  for n in test_neg test_pos; do
    if [ $# -gt 0 ]; then
      sel=0; for a in "$@"; do [ "$a" = "tests/test_demo.py::$n" ] && sel=1; done
      [ $sel = 1 ] || continue
    fi
    fail=0
    case $n in
      test_pos) case "$l3" in *"a - b"*) fail=1 ;; esac ;;
      test_neg) case "$l4" in *"a - b"*) fail=1 ;; esac ;;
    esac
    printf '<testcase classname="tests.test_demo" name="%s" file="tests/test_demo.py" time="0.01">' $n
    if [ $fail = 1 ]; then printf '<failure message="assert">boom</failure>'; code=1; fi
    printf '</testcase>'
  done
  printf '</testsuite></testsuites>'
} > "$results"
exit $code`

// demoScriptCommand runs demoScript with env (OVERHEAD, RUNAWAY, MB_n).
func demoScriptCommand(t *testing.T, env ...string) *TestCommand {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env = append([]string{"ALLOC=" + self, holdEnv + "=1s"}, env...)
	return &TestCommand{Tool: "pytest", Selects: true, Command: func(_, results string, tests []string) Command {
		return Command{Argv: append([]string{"sh", "-c", demoScript, "sh", results}, tests...), Env: env}
	}}
}

// The whole engine with a real runner: line 2's >= hangs. Narrowed to its
// covering tests it is killed at its per-test timeout (max(0.5 s, 10 x
// 0.02 s + 3 x the canary's ~0.5 s beyond its tests), ~1.7 s), well under
// the suite's (10 x the canary's ~0.5 s, ~5 s), and runs once; under
// mutants.limits suite it runs to the suite's timeout (and again when the
// mutants' median run is a hair over the canary's: confirmLimits raises
// the timeout past the suite's). Both store the same verdicts.
func TestARealRunawayIsKilledAtItsPerTestTimeoutWellUnderTheSuites(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the demo suite as a script, twice")
	}
	got := map[string][][2]time.Duration{}
	verdicts := map[string]map[string]string{}
	took := map[string]time.Duration{}
	for _, limits := range []string{LimitsPerTest, LimitsSuite} {
		d := newDemoStore(t, true)
		r := &timedRunner{CommandRunner: &CommandRunner{Stderr: &strings.Builder{}}, mark: "a >= 0"}
		req := d.request(r, ModeAll)
		req.Command, req.MinTimeout, req.Limits = demoScriptCommand(t, "OVERHEAD=0.5", "RUNAWAY=a >= 0"), 0.5, limits
		started := time.Now()
		rep, err := Measure(context.Background(), d.s, req)
		if err != nil {
			t.Fatal(err)
		}
		took[limits] = time.Since(started)
		got[limits], verdicts[limits] = r.runs, outcomesByLine(rep.Mutants)
		t.Logf("%s: %s, the runaway's runs (timeout, took) %v; note %s", limits, took[limits].Round(time.Millisecond), r.runs, rep.Note)
	}
	want := map[string]string{"2 > -> >=": "killed " + store.SentinelTimeout, "2 0 -> 1": "survived",
		"3 + -> -": "killed " + demoID("test_pos"), "4 + -> -": "killed " + demoID("test_neg")}
	if !reflect.DeepEqual(verdicts[LimitsPerTest], want) || !reflect.DeepEqual(verdicts[LimitsSuite], want) {
		t.Fatalf("verdicts per-test %v suite %v, want both %v", verdicts[LimitsPerTest], verdicts[LimitsSuite], want)
	}
	pt, st := got[LimitsPerTest], got[LimitsSuite]
	if len(pt) != 1 || len(st) == 0 {
		t.Fatalf("the runaway runs once at its per-test timeout: per-test %v suite %v", pt, st)
	}
	if limit, ran := pt[0][0], pt[0][1]; limit < time.Second || limit > 3*time.Second || ran > limit+time.Second {
		t.Errorf("per-test: the runaway ran %s against a %s timeout, want about 1.7 s", ran, limit)
	}
	for _, run := range st {
		if limit, ran := run[0], run[1]; limit < 2*pt[0][0] || ran < limit {
			t.Errorf("smoke: under the suite's limits the runaway ran %s against a %s timeout, over twice the per-test one", ran, limit)
		}
	}
	if took[LimitsSuite]-took[LimitsPerTest] < 2*time.Second {
		t.Errorf("the per-test run took %s, the suite's %s: the runaway's suite timeout is not saved", took[LimitsPerTest], took[LimitsSuite])
	}
}

// A real run's memory: the canary holds ~60 MB (the suite's limit is 4 x
// its peak, ~250 MB), each test's stored peak is 8 MB (a narrowed run may
// hold max(100 MB, 4 x 8 MB + the canary's peak beyond it), 100 MB). Line
// 2's >= allocates 400 MB: cut at 100 MB, run again with the suite's limit,
// a <memory> kill. Its 0 -> 1 holds 150 MB, honestly: cut at 100 MB too, it
// fits the suite's limit when run again and survives, as under
// mutants.limits suite.
func TestARealPerTestMemoryKillIsConfirmedWithTheSuitesLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("allocates in real test runs, twice")
	}
	peaks := map[string]int64{demoID("test_neg"): 8 << 20, demoID("test_pos"): 8 << 20, demoID("test_path"): 8 << 20}
	notes := map[string]string{}
	verdicts := map[string]map[string]string{}
	for _, limits := range []string{LimitsPerTest, LimitsSuite} {
		d := newPeakedDemoStore(t, true, peaks)
		req := d.request(nil, ModeAll)
		req.Command = demoScriptCommand(t, "OVERHEAD=0", "MB_0=60", "MB_1=400", "MB_2=150")
		req.MinMemoryMB, req.MinTimeout, req.Limits = 100, 120, limits // the memory limits decide, not the timeout
		rep, err := Measure(context.Background(), d.s, req)
		if err != nil {
			t.Fatal(err)
		}
		notes[limits], verdicts[limits] = rep.Note, outcomesByLine(rep.Mutants)
	}
	want := map[string]string{"2 > -> >=": "killed " + store.SentinelMemory, "2 0 -> 1": "survived",
		"3 + -> -": "killed " + demoID("test_pos"), "4 + -> -": "killed " + demoID("test_neg")}
	if !reflect.DeepEqual(verdicts[LimitsPerTest], want) || !reflect.DeepEqual(verdicts[LimitsSuite], want) {
		t.Fatalf("verdicts per-test %v suite %v, want both %v\nnotes %q", verdicts[LimitsPerTest], verdicts[LimitsSuite], want, notes)
	}
	for _, re := range []string{`limits: per-test for 4 narrowed run\(s\) \(median [^,]+, [0-9]+ MB\)`,
		`0 <timeout> and 2 <memory> run again with the suite's limits`,
		`1 <memory> kill\(s\) not confirmed: the run fit the suite's [0-9]+ MB limit when run again`} {
		if !regexp.MustCompile(re).MatchString(notes[LimitsPerTest]) {
			t.Errorf("per-test note %q lacks %s", notes[LimitsPerTest], re)
		}
	}
	if strings.Contains(notes[LimitsSuite], "limits:") || strings.Contains(notes[LimitsSuite], "<memory> kill(s) not confirmed") {
		t.Errorf("smoke: under the suite's limits no run is cut at a per-test limit: %q", notes[LimitsSuite])
	}
}
