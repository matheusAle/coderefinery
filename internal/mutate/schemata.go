package mutate

// The schemata engine (docs/design-mutants-engine.md), opted into with
// mutants.engine "schemata" (per project: projects.<dir>.mutants.engine)
// for go test calls: no worker mirrors the project. Every site of the
// group's mutated files is compiled into one instrumented copy of its
// file, each behind a switch on a mutant id read once from
// CODEREFINERY_MUTANT (schemata_go.go); the copies reach
// the build through go's -overlay, so the project is never written. One
// go test -c per package serves every mutant; a run executes the test
// binaries with the mutant's id. A site the switch cannot hold (a constant
// expression, a type it cannot name, a switch that does not type-check)
// runs today's way without a mirror: go test with a per-worker overlay
// holding the file with that one mutant applied.
//
// Everything the run writes lives under the run's own dir (rundir.go,
// <root>/.coderefinery/work/mutants/<run>/: overlays, instrumented files,
// binaries, go's own temp dir), plus each worker's TMPDIR under the system
// temp, named from the worker's path in it. The run removes it when it
// ends; a run whose owner died (kill -9, a crash) is removed by the next
// run's reaper, with the test processes it left.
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
	"time"
)

// The engines (Request.Engine, config mutants.engine) and the switch
// variable of the schemata engine.
const (
	EngineMirrors  = "mirrors"             // a copy of the project per worker (workdir.go); the default
	EngineSchemata = "schemata"            // go test calls: one build behind switches, no copy
	MutantEnv      = "CODEREFINERY_MUTANT" // the active mutant's switch id; 0 or unset = none
)

// schemataFor reports whether the call runs on the schemata engine: it is
// asked for and the call is go test without coverage flags (-overlay does
// not reach -cover's build). Otherwise it runs on mirrors; why says why
// when schemata was asked for.
func schemataFor(engine string, tc *TestCommand) (ok bool, why string) {
	switch {
	case engine != EngineSchemata:
		return false, ""
	case tc == nil || tc.GoArgv == nil:
		return false, "the call is not go test"
	case usesCover(tc.GoArgv):
		return false, "the call has a coverage flag, which go test -overlay does not reach"
	}
	return true, ""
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

// close is a no-op: everything a worker holds is in the run dir (and its
// temp, named from it), which the engine removes when the run ends.
func (s *goSchemata) close() error { return nil }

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
		cmd = s.binaries(tests, w.mutant)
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

// countSkipped counts one binary run left out (binaries).
func (s *goSchemata) countSkipped() {
	s.mu.Lock()
	s.skipped++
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
	out := fmt.Sprintf("schemata: %d site(s) switched, %d by fallback; %d build(s) of test binaries, %d fallback run(s), "+
		"%d binary run(s) skipped (no link to the mutant's package)", len(s.ids), len(s.fell), s.builds, s.fallbackRuns, s.skipped)
	if len(why) > 0 {
		out += " (fallback: " + strings.Join(why, ", ") + ")"
	}
	return out
}
