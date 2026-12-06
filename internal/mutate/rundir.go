package mutate

// A mutants run's own dir (docs/design-mutants-engine.md §9), for every
// engine: <root>/.coderefinery/work/mutants/<run>/, locked by its owner
// (an exclusive flock on <run>/lock for the run's whole life) and removed
// when the run ends. It holds only the lock: everything else the run
// writes goes in its scratch dir under the system temp, named from the run
// dir's path (scratchPath), so the run dir alone says what to remove. The
// scratch holds the sessions file (every test run, and every go command of
// the schemata engine, is its own session, and its leader's pid and start
// time are appended there the moment it starts) and the schemata engine's
// files (schemata.go). Nothing is written inside the project while tests
// run: cargo fingerprints a package whose build script prints no
// rerun-if-changed by every file git lists in its dir, untracked ones
// included, so a file the run wrote under .coderefinery/work rebuilt the
// package for every mutant (benchmark v0.2.0, finding 3: ripgrep's rg, 208
// cargo builds instead of 2).
//
// A run whose owner died (kill -9, a crash) runs nothing at exit: its test
// sessions run on as orphans and its dir stays. The next run in the root
// reaps it (reapRuns): every recorded session still alive is killed with
// its process tree, then the dir is removed. A session counts as still
// alive when its leader's pid lives with the recorded start time (a pid
// reused by another process has another start time), or when the leader
// is gone and processes of its session or group are left (a session or
// group id is not reused while one member lives).

import (
	"bufio"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/matheusAle/coderefinery/internal/store"
)

// mutantsHome is <root>/.coderefinery/work/mutants.
func mutantsHome(root string) string {
	return filepath.Join(store.Dir(root), store.WorkDirName, "mutants")
}

// runName is a run dir's name: r<pid>-<start, hex nanoseconds>; a dir
// being opened is named .r<...> until its lock is held (pendingName).
var (
	runName     = regexp.MustCompile(`^r[0-9]+-[0-9a-f]+$`)
	pendingName = regexp.MustCompile(`^\.r[0-9]+-[0-9a-f]+$`)
)

// sessionsName is the file of a run dir listing its sessions.
const sessionsName = "sessions"

// runDir is one mutants run's dir, locked for the run's life, and its
// scratch dir.
type runDir struct {
	root, name, path string
	scratch          string // scratchPath(path): the sessions file and the schemata engine's files
	lock             *os.File
	mu               sync.Mutex
	sessions         *os.File // append-only: "<leader pid> <start, unix nanoseconds>" per line
}

// openRunDir makes this run's dir and locks it. The dir is made under a
// pending name and renamed once locked, so a concurrent reaper never sees
// it unlocked.
func openRunDir(root string) (*runDir, error) {
	home := mutantsHome(root)
	if err := os.MkdirAll(home, 0o777); err != nil {
		return nil, err
	}
	name := fmt.Sprintf("r%d-%x", os.Getpid(), time.Now().UnixNano())
	pending := filepath.Join(home, "."+name)
	if err := os.Mkdir(pending, 0o777); err != nil {
		return nil, err
	}
	r := &runDir{root: root, name: name, path: filepath.Join(home, name)}
	lock, err := os.OpenFile(filepath.Join(pending, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err == nil {
		if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			_ = lock.Close()
		}
	}
	if err == nil {
		r.lock = lock
		err = os.Rename(pending, r.path)
	}
	if err == nil {
		r.scratch = scratchPath(r.path)
		if err = removeTemp(r.scratch); err == nil { // a run of the same path that died
			err = os.MkdirAll(r.scratch, 0o700)
		}
	}
	if err == nil {
		r.sessions, err = os.OpenFile(filepath.Join(r.scratch, sessionsName), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	}
	if err != nil {
		if r.lock != nil {
			_ = r.lock.Close()
		}
		if r.scratch != "" {
			_ = removeTemp(r.scratch)
		}
		_ = store.ClearWorkEntry(root, store.MutantRuns, "."+name)
		_ = store.ClearWorkEntry(root, store.MutantRuns, name)
		return nil, fmt.Errorf("opening the mutants run dir: %v", err)
	}
	return r, nil
}

// scratchPath is the scratch dir of the run dir at path: under the system
// temp, named from the path (as the worker temps are), outside every
// cargo package and workspace of the project.
func scratchPath(path string) string {
	sum := sha1.Sum([]byte(path))
	return filepath.Join(os.TempDir(), "coderefinery-run-"+hex.EncodeToString(sum[:6]))
}

// record appends a session leader that just started, with the time it
// started (CommandRunner.Started): written at once, so a kill -9 a moment
// later still leaves it for the next run's reaper.
func (r *runDir) record(leader int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, _ = fmt.Fprintf(r.sessions, "%d %d\n", leader, time.Now().UnixNano())
}

// close removes the run dir and its workers' temp dirs, then drops the lock.
func (r *runDir) close() error {
	if r == nil {
		return nil
	}
	if r.sessions != nil {
		_ = r.sessions.Close()
	}
	err := removeRun(r.root, r.name)
	_ = r.lock.Close()                 // closing drops the flock
	_ = os.Remove(mutantsHome(r.root)) // when no other run is in it
	return err
}

// reapRuns removes every run dir under root whose owner is gone, after
// killing the sessions it recorded that are still alive. An owner is gone
// when its lock can be taken (the flock dies with its process), or, for a
// dir with no lock file or a pending one, when it is over a minute old
// (its owner died opening it). It reports the dirs removed and the
// processes killed.
func reapRuns(root string) (dirs, killed int) {
	home := mutantsHome(root)
	entries, err := os.ReadDir(home)
	if err != nil {
		return 0, 0
	}
	for _, e := range entries {
		dir := filepath.Join(home, e.Name())
		switch {
		case !e.IsDir():
			continue
		case pendingName.MatchString(e.Name()):
			if info, err := e.Info(); err != nil || time.Since(info.ModTime()) <= time.Minute {
				continue
			}
		case !runName.MatchString(e.Name()) || !ownerGone(dir):
			continue
		}
		// the sessions are in its scratch (in the run dir itself in earlier versions)
		killed += killSessions(append(readSessions(scratchPath(dir)), readSessions(dir)...))
		if removeRun(root, e.Name()) == nil {
			dirs++
		}
	}
	return dirs, killed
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
	return syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil // held: its run is alive
}

// session is one recorded session leader.
type session struct {
	pid   int
	start time.Time
}

// readSessions is a run dir's sessions file; a torn last line (the owner
// died writing it) is skipped.
func readSessions(dir string) []session {
	f, err := os.Open(filepath.Join(dir, sessionsName))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []session
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) != 2 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		nanos, err2 := strconv.ParseInt(fields[1], 10, 64)
		if err1 == nil && err2 == nil && pid > 1 {
			out = append(out, session{pid: pid, start: time.Unix(0, nanos)})
		}
	}
	return out
}

// startSlack is how far a live leader's start time (as the process table
// gives it: ps has a resolution of one second) may be from the recorded
// one for the leader to be the recorded process.
const startSlack = 3 * time.Second

// killSessions kills every recorded session still alive with its process
// tree (killTree), from one process listing: a leader alive with the
// recorded start time, or a gone leader whose session or group still has
// a member. A live pid with another start time is another process (the
// pid was reused) and is left alone. It reports how many processes it
// killed.
func killSessions(recorded []session) int {
	if len(recorded) == 0 {
		return 0
	}
	byPid := map[int]proc{}
	held := map[int]bool{} // session and group ids with a live member
	self := os.Getpid()
	for _, p := range processes() {
		if p.zombie || p.pid == self {
			continue
		}
		byPid[p.pid] = p
		if sid, err := syscall.Getsid(p.pid); err == nil {
			held[sid] = true
		}
		if g, err := syscall.Getpgid(p.pid); err == nil {
			held[g] = true
		}
	}
	n := 0
	seen := map[int]bool{}
	for _, s := range recorded {
		if seen[s.pid] {
			continue
		}
		seen[s.pid] = true
		p, alive := byPid[s.pid]
		switch {
		case alive && sameStart(p.start, s.start):
			n += 1 + killTree(s.pid)
		case !alive && held[s.pid]:
			n += killTree(s.pid)
		}
	}
	return n
}

// sameStart reports whether a listed start time (zero = unknown) is the
// recorded one.
func sameStart(listed, recorded time.Time) bool {
	if listed.IsZero() {
		return false
	}
	d := listed.Sub(recorded)
	return d < startSlack && d > -startSlack
}

// removeRun removes run dir name (store.ClearWorkEntry: a listed name
// below the constant mutants home, no symlink on the way) after its
// scratch (removeTemp: emptied through an os.Root on it) and the temp dirs
// of its schemata workers (w<i>, each named from the worker's path; in the
// run dir itself in earlier versions).
func removeRun(root, name string) error {
	dir := filepath.Join(mutantsHome(root), name)
	scratch := scratchPath(dir)
	var errs []error
	for _, d := range []string{scratch, dir} {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() && workerName.MatchString(e.Name()) {
				errs = append(errs, removeTemp(schemataTemp(filepath.Join(d, e.Name()))))
			}
		}
	}
	errs = append(errs, removeTemp(scratch))
	return errors.Join(append(errs, store.ClearWorkEntry(root, store.MutantRuns, name))...)
}
