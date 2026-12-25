package mutate

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// allocEnv makes this test binary a test that allocates: allocEnv MB in 8
// MB steps every 25 ms, then exits 0, after holding it 20 s with holdEnv
// set (a guard that samples late under load still finds it there; a
// duration, e.g. 1s, holds it that long). Never more than the MB asked for:
// a test asks for twice the limit it checks, so a guard that fails
// exhausts nothing.
const (
	allocEnv = "CODEREFINERY_TEST_ALLOC_MB"
	holdEnv  = "CODEREFINERY_TEST_ALLOC_HOLD"
)

func TestMain(m *testing.M) {
	if mb, _ := strconv.Atoi(os.Getenv(allocEnv)); mb > 0 {
		hold, err := time.ParseDuration(os.Getenv(holdEnv))
		if err != nil && os.Getenv(holdEnv) != "" {
			hold = 20 * time.Second
		}
		allocate(mb, hold)
		return
	}
	os.Exit(m.Run())
}

func allocate(mb int, hold time.Duration) {
	var keep [][]byte
	for total := 0; total < mb; total += 8 {
		b := make([]byte, 8<<20)
		for i := 0; i < len(b); i += 4096 {
			b[i] = 1 // resident: touched
		}
		keep = append(keep, b)
		time.Sleep(25 * time.Millisecond)
	}
	time.Sleep(hold)
	runtime.KeepAlive(keep)
	os.Exit(0)
}

// allocCommand is a shell running script with $ALLOC the allocating test
// (allocEnv mb, holdEnv when hold).
func allocCommand(t *testing.T, script string, mb int, hold bool) Command {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"ALLOC=" + self, allocEnv + "=" + strconv.Itoa(mb)}
	if hold {
		env = append(env, holdEnv+"=1")
	}
	return Command{Argv: []string{"sh", "-c", script}, Env: env}
}

// plenty is a system that always has memory available.
func plenty() (sysMemory, error) { return sysMemory{free: 64 << 30, available: 64 << 30}, nil }

// guardedRunner is a CommandRunner whose guard reads the real process
// table and a system with memory to spare.
func guardedRunner() *CommandRunner {
	return &CommandRunner{Guard: newMemGuard(64<<30, plenty, listProcesses, memTick, &strings.Builder{})}
}

func TestARunThatAllocatesWithoutBoundIsKilledOverItsMemoryLimit(t *testing.T) {
	dir := tempRoot(t)
	const limit = 200 << 20
	cmd := allocCommand(t, `exec "$ALLOC"`, 2*limit>>20, false)

	smoke := guardedRunner().Run(context.Background(), cmd, dir, Limits{Timeout: 30 * time.Second})
	if smoke.Code != 0 || smoke.OverMemory || smoke.Peak < limit {
		t.Fatalf("smoke: with no memory limit the run allocates past %d MB and ends: %+v", limit>>20, smoke)
	}

	started := time.Now()
	held := allocCommand(t, `exec "$ALLOC"`, 2*limit>>20, true)
	res := guardedRunner().Run(context.Background(), held, dir, Limits{Timeout: 60 * time.Second, Memory: limit})
	took := time.Since(started)
	if !res.OverMemory || res.TimedOut || res.Evicted || res.Code != -9 {
		t.Fatalf("over its limit the run is killed by the guard: %+v", res)
	}
	if res.Peak <= limit || res.Peak > 2*limit+64<<20 || took > 20*time.Second {
		t.Fatalf("killed past %d MB, before it could hold more than %d: peak %d MB after %s", limit>>20, 2*limit>>20, res.Peak>>20, took)
	}
	if !res.CutShort() {
		t.Fatal("a run the memory limit ended is cut short: no verdict on its tests")
	}
}

// The test binary under cargo nextest or go test is a grandchild of the
// run: the tree's sum counts it. Two of them hold 120 MB each, under the
// 200 MB limit alone, over it together.
func TestTheTreeSumCountsGrandchildren(t *testing.T) {
	dir := tempRoot(t)
	const limit = 200 << 20
	cmd := allocCommand(t, `sh -c '"$ALLOC" & "$ALLOC" & wait'; exit 0`, 120, true)
	var leader atomic.Int64
	r := guardedRunner()
	r.Started = func(pid int) { leader.Store(int64(pid)) }

	smoke := r.Run(context.Background(), cmd, dir, Limits{Timeout: 5 * time.Second, Memory: 2 * limit})
	if !smoke.TimedOut || smoke.OverMemory || smoke.Peak < limit || smoke.Peak >= 2*limit {
		t.Fatalf("smoke: under a %d MB limit the two hold %d+ MB together until the timeout: %+v", 2*limit>>20, limit>>20, smoke)
	}

	res := r.Run(context.Background(), cmd, dir, Limits{Timeout: 30 * time.Second, Memory: limit})
	if !res.OverMemory || res.TimedOut || res.Peak <= limit {
		t.Fatalf("the grandchildren's sum is over the limit: %+v (peak %d MB)", res, res.Peak>>20)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		alive := 0
		for _, p := range listProcesses() {
			if p.sid == int(leader.Load()) && !p.zombie {
				alive++
			}
		}
		if alive == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d process(es) of the killed run alive", alive)
		}
	}
}

func TestTheLimitIsAFactorOfTheCanaryOverAFloorCappedByTheBudget(t *testing.T) {
	const mb = int64(1) << 20
	cases := []struct {
		name           string
		peak           int64
		workers        int
		limit          int64
		fit            int
		capped         int64
		budget, factor float64
	}{
		{"a small canary: the floor", 50 * mb, 10, 1024 * mb, 10, 1024 * mb, 19660, 4},
		{"a large canary: factor x peak", 600 * mb, 10, 2400 * mb, 8, 2400 * mb, 19660, 4},
		{"over the budget alone: one worker, the budget", 6000 * mb, 10, 24000 * mb, 1, 19660 * mb, 19660, 4},
		{"no budget (RAM unknown): no cap", 6000 * mb, 10, 24000 * mb, 10, 24000 * mb, 0, 4},
		{"a factor of 1", 2000 * mb, 4, 2000 * mb, 4, 2000 * mb, 19660, 1},
	}
	for _, c := range cases {
		limit := memoryLimit(1024*mb, c.factor, c.peak)
		fit := memoryWorkers(c.workers, int64(c.budget)*mb, limit)
		capped := capLimit(limit, int64(c.budget)*mb, fit)
		if got, want := []int64{limit, int64(fit), capped}, []int64{c.limit, int64(c.fit), c.capped}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: limit, workers, capped %v, want %v", c.name, got, want)
		}
	}
	if got := capLimit(4096*mb, 19660*mb, 10); got != 1966*mb {
		t.Errorf("an explicit worker count caps the limit at the budget over it: %d MB", got>>20)
	}
}

// The engine's side: a 32 GB machine with ten workers; a canary of 3 GB
// leaves room for one run of 12 GB, noted; one of 100 MB changes nothing.
func TestTheWorkersAreCappedByMemoryOnceTheCanaryPeakIsKnown(t *testing.T) {
	const mb = int64(1) << 20
	newEngine := func() *engine {
		return &engine{req: Request{MemoryFactor: 4, MinMemoryMB: 1024}, pool: &workerPool{limit: 10},
			guard: newMemGuard(32<<30, plenty, nil, memTick, &strings.Builder{})}
	}
	small := newEngine()
	run, build := small.memoryLimits(&groupPlan{canary: &canary{peak: 100 * mb}})
	if run != 1024*mb || build != 0 || small.size() != 10 || small.notes != nil {
		t.Fatalf("smoke: a small canary: limit %d MB, build %d, %d workers, notes %q", run>>20, build, small.size(), small.notes)
	}
	big := newEngine()
	run, _ = big.memoryLimits(&groupPlan{canary: &canary{peak: 3000 * mb}})
	want := []string{"memory: 1 worker(s), not 10: a run may hold 12000 MB (max(mutants.min-memory-mb 1024, 4 x the canary's peak 3000 MB)) " +
		"and the runs share 0.6 x RAM, 19660 MB"}
	if run != 12000*mb || big.size() != 1 || !reflect.DeepEqual(big.notes, want) {
		t.Fatalf("limit %d MB, %d workers, notes %q", run>>20, big.size(), big.notes)
	}
}

// fakeTable is the real process table with each watched run's leader
// holding the resident size the test gives it.
type fakeTable struct {
	mu   sync.Mutex
	size map[int]int64
}

func (f *fakeTable) set(pid int, size int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.size[pid] = size
}

func (f *fakeTable) list() []proc {
	procs := listProcesses()
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, p := range procs {
		if s, ok := f.size[p.pid]; ok {
			procs[i].rss = s
		} else {
			procs[i].rss = 0
		}
	}
	return procs
}

// Available memory under 10% of RAM: the largest run is killed (Evicted,
// to run again alone), the other keeps running, and a new run waits until
// memory is back.
func TestLowSystemMemoryHoldsNewRunsAndKillsTheLargest(t *testing.T) {
	dir := tempRoot(t)
	const ram = 10 << 30
	var avail atomic.Int64
	avail.Store(8 << 30)
	system := func() (sysMemory, error) { return sysMemory{free: avail.Load(), available: avail.Load()}, nil }
	table := &fakeTable{size: map[int]int64{}}
	var stderr strings.Builder
	g := newMemGuard(ram, system, table.list, 50*time.Millisecond, &stderr)
	started := make(chan int, 3)
	r := &CommandRunner{Guard: g, Started: func(pid int) { started <- pid }}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	results := make(chan CommandResult, 3)
	run := func() { results <- r.Run(ctx, shell("sleep 30"), dir, Limits{Timeout: 60 * time.Second}) }
	go run()
	small := <-started
	go run()
	large := <-started
	table.set(small, 100<<20)
	table.set(large, 300<<20)

	avail.Store(512 << 20) // under 1 GB, 10% of RAM
	select {
	case res := <-results:
		if !res.Evicted || res.OverMemory || res.TimedOut || res.Peak != 300<<20 {
			t.Fatalf("the largest run is killed for the system's sake: %+v", res)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no run was killed under low memory")
	}
	go run()
	select {
	case pid := <-started:
		t.Fatalf("a new run (pid %d) started under low memory", pid)
	case res := <-results:
		t.Fatalf("the last run alive is never killed for the system: %+v", res)
	case <-time.After(500 * time.Millisecond):
	}

	avail.Store(8 << 30)
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the waiting run never started once memory was back")
	}
	cancel()
	<-results
	<-results
	if got, want := g.summary(), "memory: available memory fell under 10% of RAM: 1 test run(s) killed and run again alone, new runs waited 1 time(s)"; got != want {
		t.Fatalf("summary %q, want %q", got, want)
	}
	if want := []string{
		"coderefinery: memory: 512 MB available, under 10% of RAM: killed the largest test run (300 MB) to run it again alone",
		"coderefinery: memory: 512 MB available, under 10% of RAM: new test runs wait",
	}; !reflect.DeepEqual(strings.Split(strings.TrimSpace(stderr.String()), "\n"), want) {
		t.Fatalf("stderr %q", stderr.String())
	}
}

// A run Alone starts once no other run is alive, and none starts beside it.
func TestARunAloneWaitsForTheOthersAndHoldsThemOff(t *testing.T) {
	dir := tempRoot(t)
	type start struct {
		pid int
		at  time.Time
	}
	started := make(chan start, 3)
	r := &CommandRunner{Guard: newMemGuard(64<<30, plenty, listProcesses, memTick, &strings.Builder{}),
		Started: func(pid int) { started <- start{pid, time.Now()} }}
	run := func(script string, alone bool) {
		go r.Run(context.Background(), shell(script), dir, Limits{Timeout: 30 * time.Second, Alone: alone})
	}
	run("sleep 1", false)
	first := <-started
	run("sleep 1", true)
	alone := <-started
	run("true", false)
	next := <-started
	if alone.at.Sub(first.at) < 900*time.Millisecond || next.at.Sub(alone.at) < 900*time.Millisecond {
		t.Fatalf("a run beside the run alone: it started %s after the first, the next %s after it", alone.at.Sub(first.at), next.at.Sub(alone.at))
	}
}

// demoMemory is the guard's verdicts for the demo suite: a run of line 3's
// a - b outgrows its limit; with evictOnce, the first such run is instead
// killed for the system's sake.
func demoMemory(evictOnce bool) func(lines []string, lim Limits) (bool, bool) {
	evicted := false
	return func(lines []string, lim Limits) (bool, bool) {
		if !strings.Contains(lines[2], "a - b") || lim.Alone {
			return false, false
		}
		if evictOnce && !evicted {
			evicted = true
			return false, true
		}
		return !evictOnce, false
	}
}

func TestAMutantThatOutgrowsItsMemoryLimitIsKilledByMemory(t *testing.T) {
	d := newDemoStore(t, false)
	rep, err := Measure(context.Background(), d.s, d.request(&demoSuite{memory: demoMemory(false)}, ModeAll))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for k, v := range demoWant {
		want[k] = v
	}
	want["3 + -> -"] = "killed " + store.SentinelMemory
	if got := outcomesByLine(rep.Mutants); !reflect.DeepEqual(got, want) {
		t.Fatalf("outcomes %v, want %v", got, want)
	}
	if rep.Killed != 2 || rep.Survived != 2 || rep.Status != store.RunOK {
		t.Fatalf("killed %d survived %d status %s", rep.Killed, rep.Survived, rep.Status)
	}
}

// A run the guard killed for the system's sake says nothing of the
// mutant: it runs again alone, and the kill is its tests'.
func TestARunKilledForTheSystemRunsAgainAlone(t *testing.T) {
	d := newDemoStore(t, false)
	suite := &demoSuite{memory: demoMemory(true)}
	rep, err := Measure(context.Background(), d.s, d.request(suite, ModeAll))
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomesByLine(rep.Mutants); !reflect.DeepEqual(got, demoWant) {
		t.Fatalf("outcomes %v, want %v", got, demoWant)
	}
	alone := 0
	for _, l := range suite.limits {
		if l.Alone {
			alone++
		}
	}
	if alone != 1 || len(suite.runs) != 9 {
		t.Fatalf("%d run(s) alone of %d, want 1 of 9 (the 8 of a clean run and the run again)", alone, len(suite.runs))
	}
}

// The whole engine with a real runner: a mutant that makes the suite
// allocate without bound is a <memory> kill, well before a few GB (the
// fake caps itself at twice the 200 MB floor).
func TestARealRunThatAllocatesWithoutBoundIsAMemoryKill(t *testing.T) {
	d := newDemoStore(t, false)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	junit := `<testsuites><testsuite name="pytest">` +
		`<testcase classname="tests.test_demo" name="test_pos" file="` + demoFile + `" time="0.01"/>` +
		`<testcase classname="tests.test_demo" name="test_neg" file="` + demoFile + `" time="0.01"/>` +
		`</testsuite></testsuites>`
	script := `if grep -q 'a - b' src/demo.py; then exec "$ALLOC"; fi; mkdir -p "$(dirname "$1")"; printf '%s' '` + junit + `' > "$1"`
	tc := &TestCommand{Tool: "pytest", Command: func(dir, results string, _ []string) Command {
		return Command{Argv: []string{"sh", "-c", script, "sh", results}, Env: []string{"ALLOC=" + self, allocEnv + "=400", holdEnv + "=1"}}
	}}
	req := d.request(nil, ModeAll)
	req.Command, req.MinMemoryMB, req.MinTimeout = tc, 200, 120 // the memory limit decides, not the timeout, however late the sampler
	started := time.Now()
	rep, err := Measure(context.Background(), d.s, req)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"2 > -> >=": "survived",
		"2 0 -> 1":  "survived",
		"3 + -> -":  "killed " + store.SentinelMemory,
		"4 + -> -":  "killed " + store.SentinelMemory,
	}
	if got := outcomesByLine(rep.Mutants); !reflect.DeepEqual(got, want) || rep.Status != store.RunOK {
		t.Fatalf("outcomes %v (status %s, note %q), want %v", got, rep.Status, rep.Note, want)
	}
	if took := time.Since(started); took > 60*time.Second {
		t.Fatalf("the run took %s", took)
	}
	if src := readFile(t, filepath.Join(d.root, "src", "demo.py")); src != addSource {
		t.Errorf("the real source is never written: %q", src)
	}
}

// A canary over the budget (0.6 x RAM, 120 MB on a fake 200 MB machine)
// stops the group: no mutant runs, the run is an error (measure exits 2).
func TestACanaryOverTheBudgetStopsTheRun(t *testing.T) {
	saved := machineRAM
	machineRAM = func() (int64, error) { return 200 << 20, nil }
	defer func() { machineRAM = saved }()
	d := newDemoStore(t, false)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tc := &TestCommand{Tool: "pytest", Command: func(dir, results string, _ []string) Command {
		return Command{Argv: []string{"sh", "-c", `exec "$ALLOC"`}, Env: []string{"ALLOC=" + self, allocEnv + "=240", holdEnv + "=1"}}
	}}
	req := d.request(nil, ModeAll)
	req.Command = tc
	var stderr strings.Builder
	req.Stderr = &stderr
	rep, err := Measure(context.Background(), d.s, req)
	if err != nil {
		t.Fatal(err)
	}
	line := "canary (module) outgrew 120 MB, 0.6 x RAM: the unmutated suite alone holds more memory than mutants can safely run with; no mutant ran"
	if rep.Status != store.RunError || rep.Ran != 0 || !strings.Contains(rep.Note, line) || !strings.Contains(stderr.String(), "coderefinery: "+line+"\n") {
		t.Fatalf("status %s ran %d note %q stderr %q", rep.Status, rep.Ran, rep.Note, stderr.String())
	}
}

func TestTheProcessTableCarriesGroupsSessionsAndResidentSizes(t *testing.T) {
	now := time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)
	ps := "  10     1    10   2048 Ss   01:02\n  11    10    10      0 Z    00:01\n bad line\n"
	got := parsePS(ps, now, func(pid int) (int, error) { return pid - pid%10, nil })
	want := []proc{{pid: 10, ppid: 1, pgid: 10, sid: 10, rss: 2 << 20, start: now.Add(-62 * time.Second)},
		{pid: 11, ppid: 10, pgid: 10, sid: 10, zombie: true, start: now.Add(-time.Second)}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ps rows %+v", got)
	}
	stat := []byte("42 (a (b) c) S 7 40 39 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 500 1000 25 0 0")
	p, ok := parseStat(stat, now, 4096)
	if want := (proc{pid: 42, ppid: 7, pgid: 40, sid: 39, rss: 25 * 4096, start: now.Add(5 * time.Second)}); !ok || p != want {
		t.Fatalf("stat %+v, want %+v", p, want)
	}
	procs := []proc{{pid: 5, ppid: 1, sid: 5, pgid: 5, rss: 10}, {pid: 6, ppid: 5, sid: 5, pgid: 6, rss: 20},
		{pid: 7, ppid: 1, sid: 5, pgid: 7, rss: 40}, {pid: 8, ppid: 6, sid: 8, pgid: 8, rss: 80}, {pid: 9, ppid: 1, sid: 9, pgid: 9, rss: 160}}
	var pids []int
	for _, p := range treeOf(procs, childrenOf(procs), 5) {
		pids = append(pids, p.pid)
	}
	if !reflect.DeepEqual(pids, []int{6, 7, 8}) {
		t.Fatalf("the tree of 5 is its child, its session's orphan and its grandchild in a session of its own: %v", pids)
	}
}

func TestThisMachinesMemoryIsRead(t *testing.T) {
	ram, err := physicalMemory()
	if err != nil || ram < 256<<20 {
		t.Fatalf("RAM %d: %v", ram, err)
	}
	m, err := systemMemory()
	if err != nil || m.free <= 0 || m.available < m.free || m.available > ram {
		t.Fatalf("system %+v of %d: %v", m, ram, err)
	}
	t.Logf("RAM %d MB, free %d MB, available %d MB", ram>>20, m.free>>20, m.available>>20)
}
