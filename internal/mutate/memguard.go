package mutate

// The memory guard of every test run (CommandRunner). On 2026-12-20 a
// measure --mutants of a Rust crate (schemata engine, a worker per core)
// panicked a 32 GB Mac twice: mutants that turned a loop bound or a size
// into an unbounded allocation grew five test binaries to 15-40 GB each,
// the kernel's compressor filled and the watchdog panicked. The timeout
// fires far too late for that, and macOS enforces neither RLIMIT_AS nor
// RLIMIT_DATA, so the guard watches and kills:
//
//   - one sampler goroutine lists the process table (one ps, or /proc,
//     per tick for every run) about every 200 ms while a run is alive, and
//     sums the resident memory of each run's tree (its descendants, its
//     session and its group: treeOf, what killTree kills);
//   - a run whose tree outgrows its limit is killed with that tree, as the
//     timeout kills: the engine stores the mutant as a <memory> kill;
//   - before a run starts and on every tick it reads the system's available
//     memory: under 10% of RAM, new runs wait, and the run with the largest
//     tree is killed (never the last one running: a run alone is bounded by
//     its own limit). The engine runs it again alone (Limits.Alone), and only
//     its own limit can kill it then.
//
// Resident memory leaves out what the compressor or swap took, so a tree
// may hold more than the guard sees; the system guard is the backstop.

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"
)

// Limits bound one test run.
type Limits struct {
	Timeout time.Duration // 0 = none
	// Memory is the most resident bytes the run's process tree may hold
	// (0 = no limit); Build is the limit of a run that also builds (a
	// schemata fallback, schemataEngine.command), 0 = Memory.
	Memory, Build int64
	// Alone runs it with no other run beside it, and the system guard
	// never kills it: the run again of a run the guard killed for the
	// system's sake.
	Alone bool
}

// sysMemory is the system's free and available memory in bytes
// (systemMemory, per OS).
type sysMemory struct{ free, available int64 }

// The guard's shares of RAM: the runs of a group share memBudget of it,
// and under memFloor available, new runs wait and the largest is killed.
const (
	memBudget = 0.6
	memFloor  = 0.1
	memTick   = 200 * time.Millisecond
)

// machineRAM is the machine's RAM (a test may replace it).
var machineRAM = physicalMemory

// memGuard watches the memory of every run of one mutants run.
type memGuard struct {
	ram    int64                     // physical RAM in bytes; 0 = unknown: no budget, no system guard
	system func() (sysMemory, error) // the system's free and available memory
	list   func() []proc             // one listing of the process table, resident sizes included
	tick   time.Duration
	stderr io.Writer

	alone sync.RWMutex // a run that must run alone holds it; every other run shares it

	mu      sync.Mutex
	wake    *sync.Cond // after each sample, and when a run ends
	runs    map[int]*watch
	ticking bool // the sampler is running
	holding bool // new runs are waiting (one message per episode)
	held    int  // episodes new runs waited
	evicted int  // runs killed for the system's sake
}

// watch is one watched run.
type watch struct {
	leader  int
	limit   int64 // 0 = none
	shared  bool  // the system guard may kill it (a run beside others)
	size    int64 // its tree's resident bytes at the last sample
	peak    int64
	over    bool // killed: it outgrew limit
	evicted bool // killed for the system's sake
}

func newMemGuard(ram int64, system func() (sysMemory, error), list func() []proc, tick time.Duration, stderr io.Writer) *memGuard {
	g := &memGuard{ram: ram, system: system, list: list, tick: tick, stderr: stderr, runs: map[int]*watch{}}
	g.wake = sync.NewCond(&g.mu)
	return g
}

// budget is the memory a group's runs share: memBudget of RAM (0 when RAM
// is unknown).
func (g *memGuard) budget() int64 { return int64(float64(g.ram) * memBudget) }

// low reports whether the system's available memory is under memFloor of
// RAM, and how much is available (a reading that fails is not low).
func (g *memGuard) low() (bool, int64) {
	if g.ram == 0 {
		return false, 0
	}
	m, err := g.system()
	if err != nil {
		return false, 0
	}
	return m.available < int64(float64(g.ram)*memFloor), m.available
}

// enter waits until a run may start and returns what ends its turn: a run
// Alone waits until no other runs, and none starts beside it; any other
// waits while the system's available memory is low and another run is
// alive (with none alive it starts: waiting would wait forever).
func (g *memGuard) enter(ctx context.Context, alone bool) func() {
	if alone {
		g.alone.Lock()
		return g.alone.Unlock
	}
	g.mu.Lock()
	for ctx.Err() == nil && g.active() > 0 {
		low, avail := g.low()
		if !low {
			g.holding = false
			break
		}
		if !g.holding {
			g.holding = true
			g.held++
			fmt.Fprintf(g.stderr, "coderefinery: memory: %d MB available, under %.0f%% of RAM: new test runs wait\n", avail>>20, memFloor*100)
		}
		g.wake.Wait()
	}
	g.mu.Unlock()
	g.alone.RLock()
	return g.alone.RUnlock
}

// active is how many watched runs are alive and not being killed.
func (g *memGuard) active() int {
	n := 0
	for _, w := range g.runs {
		if !w.over && !w.evicted {
			n++
		}
	}
	return n
}

// watch starts watching the run leader leads; limit 0 = none, shared = the
// system guard may kill it.
func (g *memGuard) watch(leader int, limit int64, shared bool) *watch {
	w := &watch{leader: leader, limit: limit, shared: shared}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.runs[leader] = w
	if !g.ticking {
		g.ticking = true
		go g.sample()
	}
	return w
}

// done stops watching w's run (it ended) and returns it as sampled.
func (g *memGuard) done(w *watch) watch {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.runs[w.leader] == w {
		delete(g.runs, w.leader)
	}
	g.wake.Broadcast()
	return *w
}

// sample is the sampler: a tick while any run is watched.
func (g *memGuard) sample() {
	t := time.NewTicker(g.tick)
	defer t.Stop()
	for range t.C {
		if !g.once() {
			return
		}
	}
}

// once is one tick: one listing for every run, its tree's size, a run
// over its limit killed, and the system guard. False when no run is
// watched (the sampler stops; the next watch starts it).
func (g *memGuard) once() bool {
	g.mu.Lock()
	if len(g.runs) == 0 {
		g.ticking = false
		g.mu.Unlock()
		return false
	}
	g.mu.Unlock()
	procs := g.list()
	low, avail := g.low()
	g.mu.Lock()
	defer g.mu.Unlock()
	var kill []int
	if len(procs) > 0 { // a failed listing measures nothing
		children := childrenOf(procs)
		byPid := map[int]proc{}
		for _, p := range procs {
			byPid[p.pid] = p
		}
		for _, w := range g.runs {
			w.size = byPid[w.leader].rss
			for _, p := range treeOf(procs, children, w.leader) {
				w.size += p.rss
			}
			w.peak = max(w.peak, w.size)
			if w.limit > 0 && w.size > w.limit && !w.over && !w.evicted {
				w.over = true
				kill = append(kill, w.leader)
			}
		}
	}
	if v := g.victim(low); v != nil {
		v.evicted = true
		g.evicted++
		kill = append(kill, v.leader)
		fmt.Fprintf(g.stderr, "coderefinery: memory: %d MB available, under %.0f%% of RAM: killed the largest test run (%d MB) to run it again alone\n",
			avail>>20, memFloor*100, v.size>>20)
	}
	for _, leader := range kill {
		go killTree(leader)
	}
	g.wake.Broadcast()
	return true
}

// victim is the run the system guard kills when available memory is low:
// the largest shared run, while another run is alive beside it.
func (g *memGuard) victim(low bool) *watch {
	if !low || g.active() < 2 {
		return nil
	}
	var v *watch
	for _, w := range g.runs {
		if w.shared && !w.over && !w.evicted && (v == nil || w.size > v.size) {
			v = w
		}
	}
	return v
}

// summary is the guard's line for the run's note ("" when the system guard
// never acted).
func (g *memGuard) summary() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.evicted == 0 && g.held == 0 {
		return ""
	}
	return fmt.Sprintf("memory: available memory fell under %.0f%% of RAM: %d test run(s) killed and run again alone, "+
		"new runs waited %d time(s)", memFloor*100, g.evicted, g.held)
}

// memoryLimit is a run's memory limit before the budget: max(min, factor ×
// peak) bytes, peak the canary's tree at its largest.
func memoryLimit(min int64, factor float64, peak int64) int64 {
	return max(min, int64(factor*float64(peak)))
}

// memoryWorkers is how many runs of limit bytes each fit the budget:
// min(workers, budget / limit), at least one (budget 0 = no cap).
func memoryWorkers(workers int, budget, limit int64) int {
	if budget <= 0 || limit <= 0 {
		return workers
	}
	return max(1, min(workers, int(budget/limit)))
}

// capLimit is limit capped by the budget shared by workers runs (budget 0
// = no cap).
func capLimit(limit, budget int64, workers int) int64 {
	if budget <= 0 {
		return limit
	}
	return min(limit, budget/int64(max(1, workers)))
}
