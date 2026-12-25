package mutate

// Mutation workers inside the project (docs/design-cli.md §3.7), for the
// store-backed engine (measure.go). A worker mirrors the project root under
// <root>/.coderefinery/work/workers/<n>/: source and test files are real
// copies, so a test that resolves its own path (flask's test_run_cert_path,
// benchmarks 2026-11-07 bug 5), Vite's fs checks under jsdom and Jest's
// crawler (it skips symlinked files) all see files inside the worker;
// dependency dirs are links; build output, VCS dirs and .coderefinery itself
// are never mirrored, so workers do not nest.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// mirrorNever are never mirrored, at any depth: VCS metadata, the folder the
// workers live in, the old command's output.
var mirrorNever = map[string]bool{".git": true, ".hg": true, ".svn": true, store.DirName: true, ".metrics": true}

// mirrorEntry is how one directory entry of the project enters a worker.
type mirrorEntry int

const (
	mirrorSkip   mirrorEntry = iota
	mirrorLink               // a symlink to the real entry
	mirrorCopy               // a regular file copied, a directory recreated and walked
	mirrorRelink             // a symlink of the project recreated with the same target
)

// classify decides one entry. keep is packageDirs (a skip-listed name that
// holds the language's sources is still copied).
func classify(dir string, e fs.DirEntry, keep func(dir, name string) bool) mirrorEntry {
	name := e.Name()
	switch {
	case mirrorNever[name]:
		return mirrorSkip
	case e.Type()&fs.ModeSymlink != 0:
		return mirrorRelink
	case !e.IsDir():
		if e.Type().IsRegular() {
			return mirrorCopy
		}
		return mirrorSkip // sockets, fifos, devices
	case discover.DependencyDirs[name]:
		return mirrorLink
	case skipLink[name] && (keep == nil || !keep(dir, name)):
		return mirrorSkip // build output and tool caches (target, dist, __pycache__, .pytest_cache ...)
	case strings.HasPrefix(name, "."):
		return mirrorLink // tool config and caches (.mvn, .cargo, .next, .yarn)
	}
	return mirrorCopy
}

// mirrorBytes is what one worker copies: the size of every regular file
// the mirror copies.
func mirrorBytes(root string, keep func(dir, name string) bool) (int64, error) {
	var total int64
	var walk func(dir string) error
	walk = func(dir string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if classify(dir, e, keep) != mirrorCopy {
				continue
			}
			p := filepath.Join(dir, e.Name())
			if e.IsDir() {
				if err := walk(p); err != nil {
					return err
				}
				continue
			}
			info, err := e.Info()
			if err != nil {
				return err
			}
			total += info.Size()
		}
		return nil
	}
	return total, walk(root)
}

// mirror builds the worker dst from the project dir src.
func mirror(dst, src string, keep func(dir, name string) bool) error {
	if err := os.MkdirAll(dst, 0o777); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		from, to := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		switch classify(src, e, keep) {
		case mirrorLink:
			err = os.Symlink(from, to)
		case mirrorRelink:
			var target string
			if target, err = os.Readlink(from); err == nil {
				err = os.Symlink(target, to)
			}
		case mirrorCopy:
			if e.IsDir() {
				err = mirror(to, from, keep)
			} else {
				err = copyFile(to, from)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func copyFile(dst, src string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// workersHome is <root>/.coderefinery/work/workers.
func workersHome(root string) string {
	return filepath.Join(store.Dir(root), store.WorkDirName, "workers")
}

// workerPool is the run's workers. Each is a pristine mirror between
// mutants: a mutant is written into the worker's copy and the original
// bytes put back after its tests ran.
type workerPool struct {
	root  string
	keep  func(dir, name string) bool
	dirs  []string
	limit int // most workers the size cap and --max-workers allow
}

// pool is where a run's tests run: worker i (a dir the run's commands
// see), how many workers run at once, and the cleanup at the end of the run.
// workerPool mirrors the project; goSchemata (schemata.go) mirrors nothing.
type pool interface {
	worker(i int) (string, error)
	size() int
	close() error
}

// newWorkerPool clears leftovers of an earlier run (store.ClearWork: a
// constant path inside root, never a symlink) and sizes the pool: at most
// maxWorkers (0 = cores) and sites, and no more copies than fit in
// maxMB (0 = no cap; one worker always runs, with a warning when it alone
// is over the cap).
func newWorkerPool(root, language string, maxWorkers, sites, maxMB int, stderr io.Writer) (*workerPool, error) {
	if err := store.ClearWork(root, store.Workers); err != nil {
		return nil, err
	}
	p := &workerPool{root: root, keep: packageDirs(root, language)}
	size, err := mirrorBytes(root, p.keep)
	if err != nil {
		return nil, err
	}
	p.limit = workerCount(sites, maxWorkers)
	if maxMB > 0 {
		capBytes := int64(maxMB) << 20
		fit := int(capBytes / max(size, 1))
		if fit < 1 {
			fmt.Fprintf(stderr, "coderefinery: one mutation worker copies %d MB, over work.max-mb %d; running one\n", size>>20, maxMB)
			fit = 1
		}
		p.limit = min(p.limit, fit)
	}
	return p, nil
}

// worker returns worker i, mirroring it on first use.
func (p *workerPool) worker(i int) (string, error) {
	for len(p.dirs) <= i {
		dir := filepath.Join(workersHome(p.root), fmt.Sprint(len(p.dirs)))
		if err := mirror(dir, p.root, p.keep); err != nil {
			return "", err
		}
		if err := relinkNodeModules(dir, p.root); err != nil { // workspace links to the worker's packages (§9.3)
			return "", err
		}
		if _, err := workerTemp(dir, true); err != nil { // what an earlier run left there
			return "", err
		}
		p.dirs = append(p.dirs, dir)
	}
	return p.dirs[i], nil
}

func (p *workerPool) size() int { return p.limit }

// close removes every worker (store.ClearWork, the same constant path)
// and its temp dir.
func (p *workerPool) close() error {
	if p == nil {
		return nil
	}
	var errs []error
	for _, dir := range p.dirs {
		errs = append(errs, removeWorkerTemp(dir))
	}
	return errors.Join(append(errs, store.ClearWork(p.root, store.Workers))...)
}

// isWorkerHome reports whether dir is <x>/.coderefinery/work/workers/<n>.
func isWorkerHome(dir string) bool {
	workers := filepath.Dir(dir)
	work := filepath.Dir(workers)
	return filepath.Base(workers) == "workers" && filepath.Base(work) == store.WorkDirName &&
		filepath.Base(filepath.Dir(work)) == store.DirName
}
