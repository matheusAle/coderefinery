package mutate

// The schemata engine (docs/design-mutants-engine.md), a spike behind
// CODEREFINERY_MUTANTS_ENGINE=schemata for go test calls: no worker
// mirrors the project. Every site of the group's mutated files is compiled
// into one instrumented copy of its file, each behind a switch on a mutant
// id read once from CODEREFINERY_MUTANT (schemata_go.go); the copies reach
// the build through go's -overlay, so the project is never written. One
// go test -c per package serves every mutant; a run executes the test
// binaries with the mutant's id. A site the switch cannot hold (a constant
// expression, a type it cannot name, a switch that does not type-check)
// runs today's way without a mirror: go test with a per-worker overlay
// holding the file with that one mutant applied.
//
// Everything the run writes lives under one dir,
// <root>/.coderefinery/work/mutants/<run>/ (overlays, instrumented
// files, binaries, go's own temp dir), plus each worker's TMPDIR under
// the system temp, named from the worker's path in it. The run removes it
// when it ends; a run whose owner died (kill -9, a crash) is removed by the
// next run's reap: the owner holds an exclusive flock on <run>/lock for
// its whole life.
//
// The decisions of measure.go (canary, decide, confirmTimeouts,
// confirmKills, uncredit, confirm-survivors, narrowing, carry and
// own-project-first) are untouched: only once and mutated dispatch here.

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/matheusAle/coderefinery/internal/store"
)

// Opt-in and switch variables of the schemata engine.
const (
	EngineEnv      = "CODEREFINERY_MUTANTS_ENGINE" // "schemata" selects the engine
	EngineSchemata = "schemata"
	MutantEnv      = "CODEREFINERY_MUTANT" // the active mutant's switch id; 0 or unset = none
)

// schemataWanted: the engine is opted into and the call is go test
// without coverage flags (-overlay does not reach -cover's build).
func schemataWanted(tc *TestCommand) bool {
	return os.Getenv(EngineEnv) == EngineSchemata && tc != nil && tc.GoArgv != nil && !usesCover(tc.GoArgv)
}

// mutantsHome is <root>/.coderefinery/work/mutants.
func mutantsHome(root string) string {
	return filepath.Join(store.Dir(root), store.WorkDirName, "mutants")
}

// runName is a run dir's name: r<pid>-<start, hex nanoseconds>.
var runName = regexp.MustCompile(`^r[0-9]+-[0-9a-f]+$`)

// runDir is one mutants run's scratch dir, locked for the run's life.
type runDir struct {
	root, name, path string
	lock             *os.File
}

// openRunDir reaps the run dirs whose owner is gone, then makes this
// run's and locks it.
func openRunDir(root string) (*runDir, int, error) {
	reaped := reapRuns(root)
	home := mutantsHome(root)
	if err := os.MkdirAll(home, 0o777); err != nil {
		return nil, reaped, err
	}
	name := fmt.Sprintf("r%d-%x", os.Getpid(), time.Now().UnixNano())
	r := &runDir{root: root, name: name, path: filepath.Join(home, name)}
	if err := os.Mkdir(r.path, 0o777); err != nil {
		return nil, reaped, err
	}
	lock, err := os.OpenFile(filepath.Join(r.path, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err == nil {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	}
	if err != nil {
		_ = store.ClearWorkEntry(root, store.MutantRuns, name)
		return nil, reaped, fmt.Errorf("locking the mutants run dir: %v", err)
	}
	r.lock = lock
	return r, reaped, nil
}

// close removes the run dir and its workers' temp dirs, then drops the lock.
func (r *runDir) close() error {
	if r == nil {
		return nil
	}
	err := removeRun(r.root, r.name)
	_ = r.lock.Close()                 // closing drops the flock
	_ = os.Remove(mutantsHome(r.root)) // when no other run is in it
	return err
}

// reapRuns removes every run dir under root whose owner is gone: its lock
// can be taken (the flock dies with its process), or it has no lock file
// and is over a minute old (its owner died before taking it). It reports
// how many it removed.
func reapRuns(root string) int {
	entries, err := os.ReadDir(mutantsHome(root))
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() || !runName.MatchString(e.Name()) || !ownerGone(filepath.Join(mutantsHome(root), e.Name())) {
			continue
		}
		if removeRun(root, e.Name()) == nil {
			n++
		}
	}
	return n
}

// ownerGone reports whether no live process holds the run dir's lock.
func ownerGone(dir string) bool {
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		info, serr := os.Stat(dir)
		return serr == nil && time.Since(info.ModTime()) > time.Minute
	}
	if err != nil {
		return false
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return false // held: its run is alive
	}
	return true
}

// removeRun removes run dir name (store.ClearWorkEntry: a listed name
// below the constant mutants home, no symlink on the way) after the temp
// dirs of its workers (w<i>, each named from the worker's path).
func removeRun(root, name string) error {
	dir := filepath.Join(mutantsHome(root), name)
	var errs []error
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if e.IsDir() && workerName.MatchString(e.Name()) {
				errs = append(errs, removeTemp(schemataTemp(filepath.Join(dir, e.Name()))))
			}
		}
	}
	return errors.Join(append(errs, store.ClearWorkEntry(root, store.MutantRuns, name))...)
}

// workerName is a schemata worker dir's name inside its run dir.
var workerName = regexp.MustCompile(`^w[0-9]+$`)

// schemataTemp is a schemata worker's TMPDIR: under the system temp (a
// test's temp project inside the repo would sit in the user's git
// repository, design-cli §3.7), named from the worker's path.
func schemataTemp(worker string) string {
	sum := sha1.Sum([]byte(worker))
	return filepath.Join(os.TempDir(), "coderefinery-mutants-"+hex.EncodeToString(sum[:6]))
}

// removeTemp empties a temp dir through an os.Root (emptyDir) and removes
// it; a missing one is not an error.
func removeTemp(dir string) error {
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := emptyDir(dir); err != nil {
		return err
	}
	return os.Remove(dir)
}

// schWorker is one worker: no copy of the project, only its run state.
type schWorker struct {
	dir     string // <run>/w<i>: the fallback's mutated file and overlay
	tmp     string // its TMPDIR
	mutant  int    // the switch id of the active mutant (0 = none)
	overlay string // the fallback's overlay of the active mutant ("" = none)
}

// worker is worker i, made on first use (pool).
func (s *goSchemata) worker(i int) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.order) <= i {
		dir := filepath.Join(s.run.path, "w"+strconv.Itoa(len(s.order)))
		w := &schWorker{dir: dir, tmp: schemataTemp(dir)}
		if err := os.MkdirAll(dir, 0o777); err != nil {
			return "", err
		}
		if err := removeTemp(w.tmp); err != nil {
			return "", err
		}
		if err := os.MkdirAll(w.tmp, 0o700); err != nil {
			return "", err
		}
		s.workers[dir] = w
		s.order = append(s.order, dir)
	}
	return s.order[i], nil
}

func (s *goSchemata) size() int { return s.limit }

// close removes the run dir with everything in it.
func (s *goSchemata) close() error { return s.run.close() }

func (s *goSchemata) get(worker string) *schWorker {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.workers[worker]
}

// mutated calls fn with the site active in the worker: its switch id, or
// (a fallback site) an overlay replacing its file with the mutant applied.
func (s *goSchemata) mutated(worker string, ref siteRef, f *fileSites, fn func()) error {
	w := s.get(worker)
	if id, ok := s.ids[ref]; ok {
		w.mutant = id
		defer func() { w.mutant = 0 }()
		fn()
		return nil
	}
	site := f.sites[ref.site]
	src := filepath.Join(w.dir, "src", filepath.Base(f.abs))
	if err := os.MkdirAll(filepath.Dir(src), 0o777); err != nil {
		return err
	}
	if err := os.WriteFile(src, applySite(f.data, site.Start, site.End, site.Mutant), 0o666); err != nil {
		return err
	}
	overlay := filepath.Join(w.dir, "overlay.json")
	if err := writeOverlay(overlay, map[string]string{f.abs: src}); err != nil {
		return err
	}
	w.overlay = overlay
	defer func() { w.overlay = "" }()
	s.countFallbackRun()
	fn()
	return nil
}

// command is a run of tests (nil = all) in the worker: the test binaries
// with the active switch, or the call's own go test with the worker's
// overlay (a fallback site, or no binaries at all), from the module dir.
// It returns the report path and the timeout to use.
func (s *goSchemata) command(g *groupPlan, worker string, tests []string, timeout time.Duration) (Command, string, time.Duration) {
	w := s.get(worker)
	results := filepath.Join(w.dir, "results")
	var cmd Command
	if w.overlay != "" || len(s.bins) == 0 {
		cmd = g.tc.Command(s.cwd, results, tests)
		if w.overlay != "" {
			cmd.Argv = withOverlay(cmd.Argv, w.overlay)
		}
		if len(s.bins) > 0 { // the canary timed the binaries: a fallback run builds too
			timeout += time.Duration(s.factor * s.buildSeconds * float64(time.Second))
		}
	} else {
		cmd = s.binaries(tests)
	}
	env := append([]string(nil), s.env...)
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		env = append(env, k+"="+w.tmp)
	}
	env = append(env, "GOTMPDIR="+s.goTmp, MutantEnv+"="+strconv.Itoa(w.mutant))
	cmd.Env = append(cmd.Env, env...)
	return cmd, results, timeout
}

// withOverlay is a go test argv with -overlay after the subcommand.
func withOverlay(argv []string, overlay string) []string {
	for i, a := range argv {
		if a == "test" {
			out := append(append([]string(nil), argv[:i+1]...), "-overlay="+overlay)
			return append(out, argv[i+1:]...)
		}
	}
	return argv
}

// countFallbackRun counts one run that rebuilds (a fallback site).
func (s *goSchemata) countFallbackRun() {
	s.mu.Lock()
	s.fallbackRuns++
	s.mu.Unlock()
}

// stats is the run's engine summary for the run's note.
func (s *goSchemata) stats() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := map[string]int{}
	for _, reason := range s.fell {
		count[reason]++
	}
	why := make([]string, 0, len(count))
	for reason, n := range count {
		why = append(why, fmt.Sprintf("%d %s", n, reason))
	}
	sort.Strings(why)
	out := fmt.Sprintf("schemata: %d site(s) switched, %d by fallback; %d build(s) of test binaries, %d fallback run(s)",
		len(s.ids), len(s.fell), s.builds, s.fallbackRuns)
	if len(why) > 0 {
		out += " (fallback: " + strings.Join(why, ", ") + ")"
	}
	return out
}
