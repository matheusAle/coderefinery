package footprint

// The Go collector's runner (docs/research/coverage-go.md §2.1, §9): `go test
// -exec` hands each compiled test binary to a generated wrapper that calls
// back `coderefinery __go-exec`. GoExec lists the binary's tests and
// runs each one in its own process with its own coverprofile, so the
// footprint of a test is exactly what it executes (no shared process state,
// no TestMain injection, nothing written into the project). The top-level
// runs' output is the normal `go test -json` stream; a test with subtests is
// run again per leaf subtest, silently, for the leaves' footprints. The
// profile go test asked for is the sum of the top-level runs.
//
// Each test's process reports its peak memory as it ends (peak.go): the
// .prof file records it after the test's name.
//
// Each test process gets GOCOVERDIR too, its own covdata dir: a binary built
// with -cover that the test runs (exec.Command, environment inherited)
// writes its pod there, and that pod's counts join the test's profile
// (childBlocks). The test's own profile leaves them out: it reads only the
// pods of its own binary.

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/coverage"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
)

// GoExecCommand is the hidden command the wrapper runs (not in the usage):
// `coderefinery __go-exec <tests dir> <module dir> <binary> <flags>`.
const GoExecCommand = "__go-exec"

// GoFiles are the Go collector's files under a module's output dir.
type GoFiles struct {
	Dir   string // footprints/: the wrapper
	Exec  string // the `go test -exec` wrapper script
	Tests string // one <package>.prof per test binary: each test's sparse profile
}

// GoFilesAt lays the files out with the wrapper in dir and the per-test
// profiles under coverageDir/tests.
func GoFilesAt(coverageDir, dir string) GoFiles {
	return GoFiles{Dir: dir, Exec: filepath.Join(dir, "go-exec.sh"), Tests: filepath.Join(coverageDir, "tests")}
}

// shellQuote is s in single quotes for /bin/sh.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Install writes the wrapper: it runs exe's hidden __go-exec command for moduleDir.
func (f GoFiles) Install(exe, moduleDir string) error {
	if err := os.MkdirAll(f.Dir, 0o777); err != nil {
		return err
	}
	script := "#!/bin/sh\n# go test -exec wrapper of coderefinery measure --per-test: one process per test.\nexec " +
		shellQuote(exe) + " " + GoExecCommand + " " + shellQuote(f.Tests) + " " + shellQuote(moduleDir) + " \"$@\"\n"
	return os.WriteFile(f.Exec, []byte(script), 0o777)
}

// Stale is the collector's previous outputs (globs), removed before a run.
func (f GoFiles) Stale() []string { return []string{filepath.Join(f.Tests, "*.prof")} }

// profSlug names a package's .prof file: its dir relative to the module,
// / -> __ ("_" for the module's own dir). A call may run packages of other
// modules (lib's `go test ./... ../svc/...` under go.work): theirs keep the
// .. segments ("..__svc"), so no two of the run's packages share a file.
func profSlug(moduleDir, pkgDir string) string {
	rel, err := filepath.Rel(discover.Resolve(moduleDir), discover.Resolve(pkgDir))
	if err != nil || rel == "." {
		return "_"
	}
	return strings.ReplaceAll(filepath.ToSlash(rel), "/", "__")
}

// testName is a listed top-level test, example or fuzz target (benchmarks
// do not run under -test.run).
var testName = regexp.MustCompile(`^(Test|Example|Fuzz)[\p{L}\p{N}_]*$`)

// GoExec is the wrapper's body; args are the tests dir, the module dir, the
// test binary and the flags go test passes it. It runs in the package dir.
func GoExec(args []string, stdout, stderr io.Writer) int {
	if len(args) < 3 {
		fmt.Fprintln(stderr, "usage: coderefinery "+GoExecCommand+" <tests dir> <module dir> <test binary> [flags]")
		return 2
	}
	r := &goRunner{tests: args[0], bin: args[2], stderr: stderr}
	for _, a := range args[3:] {
		switch {
		case strings.HasPrefix(a, "-test.coverprofile="):
			r.merged = strings.TrimPrefix(a, "-test.coverprofile=")
		case strings.HasPrefix(a, "-test.run="): // go test -run (an impact selection): list only those
			r.only, _, _ = strings.Cut(strings.TrimPrefix(a, "-test.run="), "/")
		case strings.HasPrefix(a, "-test.gocoverdir="):
		default:
			r.flags = append(r.flags, a)
		}
	}
	names, err := r.list()
	if err != nil || len(names) == 0 {
		return r.plain(args[3:], stdout) // nothing to split: the binary as go test runs it
	}
	pkgDir, _ := os.Getwd()
	if err := os.MkdirAll(r.tests, 0o777); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	out, err := os.Create(filepath.Join(r.tests, profSlug(args[1], pkgDir)+".prof"))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	defer out.Close()
	fmt.Fprintf(out, "dir %s\n", discover.Resolve(pkgDir))
	r.prof = out
	exit := 0
	for _, name := range names {
		code := r.test(name, stdout)
		if exit == 0 {
			exit = code
		}
	}
	if err := r.writeMerged(); err != nil {
		fmt.Fprintln(stderr, err)
		return max(exit, 1)
	}
	return exit
}

type goRunner struct {
	tests, bin, merged string
	only               string // the top-level part of go test's -run pattern ("" = every test)
	flags              []string
	stderr             io.Writer
	prof               io.Writer
	mode               string
	order              []string       // merged profile keys, first seen first
	sums               map[string]int // key -> summed hits
}

// list is the binary's top-level tests, in its order.
func (r *goRunner) list() ([]string, error) {
	pattern := ".*"
	if r.only != "" {
		pattern = r.only
	}
	raw, err := exec.Command(r.bin, "-test.list", pattern).Output()
	if err != nil {
		return nil, err
	}
	var names []string
	for _, line := range strings.Split(string(raw), "\n") {
		if testName.MatchString(line) {
			names = append(names, line)
		}
	}
	return names, nil
}

// plain runs the binary with go test's own flags.
func (r *goRunner) plain(flags []string, stdout io.Writer) int {
	cmd := exec.Command(r.bin, flags...)
	cmd.Stdout, cmd.Stderr = stdout, r.stderr
	return exitCode(cmd.Run())
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() > 0 {
		return ee.ExitCode()
	}
	return 1
}

// runPattern returns the -test.run pattern selecting exactly one test or
// subtest: each level anchored and quoted.
func runPattern(name string) string {
	parts := strings.Split(name, "/")
	for i, p := range parts {
		parts[i] = "^" + regexp.QuoteMeta(p) + "$"
	}
	return strings.Join(parts, "/")
}

// test runs one top-level test (output to stdout, the results stream), then
// each of its leaf subtests silently, recording every leaf's profile.
func (r *goRunner) test(name string, stdout io.Writer) int {
	var subtests []string
	scan := lineScanner(stdout, func(line string) {
		if _, rest, ok := strings.Cut(line, "=== RUN   "); ok {
			if sub := strings.TrimSpace(rest); strings.HasPrefix(sub, name+"/") {
				subtests = append(subtests, sub)
			}
		}
	})
	code, blocks, peak, err := r.run(name, scan)
	scan.Close()
	if err != nil {
		fmt.Fprintf(r.stderr, "footprint of %s: %v\n", name, err)
		return code
	}
	r.merge(blocks)
	leaves := leafNames(subtests)
	if len(leaves) == 0 {
		r.record(name, blocks, peak)
		return code
	}
	for _, leaf := range leaves {
		if _, sub, peak, err := r.run(leaf, io.Discard); err == nil {
			r.record(leaf, sub, peak)
		}
	}
	return code
}

// leafNames is the subtests that have no subtest of their own, deduplicated.
func leafNames(names []string) []string {
	sort.Strings(names)
	var out []string
	for i, n := range names {
		if i+1 < len(names) && (names[i+1] == n || strings.HasPrefix(names[i+1], n+"/")) {
			continue
		}
		out = append(out, n)
	}
	return out
}

// run runs the binary for one test with a fresh coverprofile and covdata
// dir under the tests dir, and returns its exit code, profile and peak
// memory (peakOf).
func (r *goRunner) run(name string, stdout io.Writer) (int, []coverage.GoBlock, int64, error) {
	scratch, err := os.MkdirTemp(r.tests, "run-")
	if err != nil {
		return 1, nil, 0, err
	}
	defer removeFlat(scratch)
	covdir := filepath.Join(scratch, "covdata")
	if err := os.Mkdir(covdir, 0o777); err != nil {
		return 1, nil, 0, err
	}
	defer removeFlat(covdir)
	profile := filepath.Join(scratch, "profile.out")
	args := append(append([]string{}, r.flags...), "-test.run="+runPattern(name), "-test.gocoverdir="+covdir, "-test.coverprofile="+profile)
	cmd := exec.Command(r.bin, args...)
	cmd.Env = append(os.Environ(), "GOCOVERDIR="+covdir) // the child processes' pods
	cmd.Stdout = stdout
	if stdout != io.Discard {
		// one stream, as go test gives a test binary: the test's stderr
		// (the log package's lines) stays between its === RUN and --- PASS,
		// so go test -json credits it to the test (logged errors)
		cmd.Stderr = stdout
	}
	code := exitCode(cmd.Run())
	peak := peakOf(cmd.ProcessState)
	raw, err := os.ReadFile(profile)
	if err != nil {
		return code, nil, peak, err
	}
	blocks, err := r.parse(string(raw))
	if err != nil {
		return code, nil, peak, err
	}
	if cmd.ProcessState != nil {
		addChildBlocks(blocks, childBlocks(covdir, cmd.ProcessState.Pid()))
	}
	return code, blocks, peak, nil
}

// parse reads a coverprofile's blocks (the first mode line is the run's).
func (r *goRunner) parse(raw string) ([]coverage.GoBlock, error) {
	var blocks []coverage.GoBlock
	for i, line := range coverage.SplitLines(raw) {
		if r.mode == "" && strings.HasPrefix(line, "mode:") {
			r.mode = line
		}
		b, ok, err := coverage.ParseGoBlockLine(line, i+1)
		if err != nil {
			return nil, err
		}
		if ok {
			blocks = append(blocks, b)
		}
	}
	return blocks, nil
}

// childBlocks is what the test's child processes wrote to covdir: the pods
// (covmeta.<hash>, covcounters.<hash>.<pid>.<time>) with counters, minus
// those of a hash the test process (pid) wrote counters for, as `go tool
// covdata textfmt` reads them. The test's own pod is never read (its
// counter mode may clash with a child's): it has the test's pid, or no
// counters when the test ran none of its instrumented code. A child that is
// the test binary again is in the test's own profile already. nil when no
// child wrote a pod, or covdata fails (two children of different counter
// modes).
func childBlocks(covdir string, pid int) []coverage.GoBlock {
	entries, _ := os.ReadDir(covdir)
	own := map[string]bool{}
	pods := map[string][]string{} // hash -> its files
	metas := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if hash, ok := strings.CutPrefix(name, "covmeta."); ok {
			metas[hash] = true
			pods[hash] = append(pods[hash], name)
		} else if rest, ok := strings.CutPrefix(name, "covcounters."); ok {
			parts := strings.Split(rest, ".")
			if len(parts) != 3 {
				continue
			}
			pods[parts[0]] = append(pods[parts[0]], name)
			if parts[1] == strconv.Itoa(pid) {
				own[parts[0]] = true
			}
		}
	}
	children := filepath.Join(covdir, "children")
	if err := os.Mkdir(children, 0o777); err != nil {
		return nil
	}
	defer removeFlat(children)
	found := false
	for hash, files := range pods {
		if own[hash] || !metas[hash] || len(files) < 2 {
			continue
		}
		for _, f := range files {
			if os.Link(filepath.Join(covdir, f), filepath.Join(children, f)) != nil {
				return nil
			}
		}
		found = true
	}
	if !found {
		return nil
	}
	out := filepath.Join(children, "profile.txt")
	// go test puts its GOROOT/bin first on the PATH of what it runs
	if exec.Command("go", "tool", "covdata", "textfmt", "-i="+children, "-o="+out).Run() != nil {
		return nil
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		return nil
	}
	var blocks []coverage.GoBlock
	for i, line := range coverage.SplitLines(string(raw)) {
		if b, ok, err := coverage.ParseGoBlockLine(line, i+1); err == nil && ok {
			blocks = append(blocks, b)
		}
	}
	return blocks
}

// addChildBlocks adds the children's counts to the test's blocks: only to
// blocks of the test's profile (the packages of -coverpkg), so the
// universe stays the run's.
func addChildBlocks(blocks, children []coverage.GoBlock) {
	if len(children) == 0 {
		return
	}
	hits := map[string]int{}
	for _, b := range children {
		hits[blockKey(b)] += b.Hits
	}
	for i := range blocks {
		blocks[i].Hits += hits[blockKey(blocks[i])]
	}
}

// removeFlat removes the files directly inside dir, then dir (never
// recursive: a run leaves only flat files there).
func removeFlat(dir string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !e.IsDir() {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	_ = os.Remove(dir)
}

func blockKey(b coverage.GoBlock) string {
	return fmt.Sprintf("%s:%d.%d,%d.%d %d", b.File, b.Pos[0], b.Pos[1], b.Pos[2], b.Pos[3], b.Stmts)
}

// merge adds a top-level run's counts to the profile go test asked for.
func (r *goRunner) merge(blocks []coverage.GoBlock) {
	if r.sums == nil {
		r.sums = map[string]int{}
	}
	for _, b := range blocks {
		k := blockKey(b)
		if _, ok := r.sums[k]; !ok {
			r.order = append(r.order, k)
		}
		r.sums[k] += b.Hits
	}
}

// record writes one test's sparse profile (executed blocks only), after its
// peak memory when the OS reported one.
func (r *goRunner) record(name string, blocks []coverage.GoBlock, peak int64) {
	fmt.Fprintf(r.prof, "test %s\n", name)
	if peak > 0 {
		fmt.Fprintf(r.prof, "peak %d\n", peak)
	}
	for _, b := range blocks {
		if b.Hits > 0 {
			fmt.Fprintf(r.prof, "%s %d\n", blockKey(b), b.Hits)
		}
	}
}

// writeMerged writes the summed profile where go test reads it.
func (r *goRunner) writeMerged() error {
	if r.merged == "" {
		return nil
	}
	var b strings.Builder
	mode := r.mode
	if mode == "" {
		mode = "mode: count"
	}
	b.WriteString(mode + "\n")
	for _, k := range r.order {
		fmt.Fprintf(&b, "%s %d\n", k, r.sums[k])
	}
	return os.WriteFile(r.merged, []byte(b.String()), 0o666)
}

// lineWriter passes every byte through to w and hands each complete line
// to see.
type lineWriter struct {
	w    io.Writer
	see  func(string)
	part []byte
}

func lineScanner(w io.Writer, see func(string)) *lineWriter { return &lineWriter{w: w, see: see} }

func (l *lineWriter) Write(p []byte) (int, error) {
	n, err := l.w.Write(p)
	l.part = append(l.part, p...)
	for {
		i := strings.IndexByte(string(l.part), '\n')
		if i < 0 {
			break
		}
		l.see(string(l.part[:i]))
		l.part = l.part[i+1:]
	}
	return n, err
}

// Close hands the last unterminated line over.
func (l *lineWriter) Close() {
	if len(l.part) > 0 {
		l.see(string(l.part))
		l.part = nil
	}
}
