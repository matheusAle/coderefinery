package footprint

// The Rust collector's runner and LLVM plumbing (docs/research/coverage-rust.md
// §3, §7): `cargo nextest run` under `cargo llvm-cov show-env` runs every test
// in its own process through a generated cargo target runner, which gives the
// process its own profraw. Each test's profraw is merged and exported on its
// own (llvm-profdata merge + llvm-cov export on the binary that ran it) by a
// bounded pool of workers; the export JSON is decoded from the pipe and only
// the executed spans are kept, so no per-test JSON is ever written. The
// run's coverage report is the merge of every test's profraw.
//
// A process the test spawns inherits LLVM_PROFILE_FILE: an instrumented
// child (an integration test running CARGO_BIN_EXE_<name>) writes its own
// <test>-<pid>.profraw beside the test's, so the test's merge holds it. Its
// code is in another binary, though: a test with more than one profile is
// exported with the bin targets cargo built beside the test binaries as
// objects too (rustBins), and so is the run's report when any test was.
//
// The runner runs each test through `coderefinery __peak` (peak.go), which
// writes the test process's peak memory to <test>.peak beside its profiles.

import (
	"bytes"
	"debug/elf"
	"debug/macho"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/coderefinery-dev/coderefinery/internal/coverage"
)

// RustFiles are the Rust collector's files under a module's output dir.
type RustFiles struct {
	Dir    string // footprints/: the runner
	Runner string // the cargo target runner script
	Prof   string // coverage/prof: <binary id>/<test>-<pid>.profraw, <test>.bin (the binary that ran it) and <test>.peak
}

// NewRustFiles lays the files out under out (the module's .coderefinery/work/raw/<slug>).
func NewRustFiles(out string) RustFiles {
	dir := filepath.Join(out, "footprints")
	return RustFiles{Dir: dir, Runner: filepath.Join(dir, "runner.sh"), Prof: filepath.Join(out, "coverage", "prof")}
}

// perBinary is the per-binary fallback's profile dir: one %m (binary
// signature) profile per test binary, merged online by the LLVM runtime.
func (f RustFiles) perBinary() string { return filepath.Join(f.Prof, "binaries") }

// PerBinaryProfile is LLVM_PROFILE_FILE for the per-binary fallback.
func (f RustFiles) PerBinaryProfile() string { return filepath.Join(f.perBinary(), "%m.profraw") }

// Reset deletes the previous run's profiles.
func (f RustFiles) Reset() error {
	clearTree(f.Prof)
	return os.MkdirAll(f.Prof, 0o777)
}

// Install resets the profiles and writes the runner. chain is the
// project's own target runner, which the runner execs the test with; exe
// (coderefinery, "" = none) runs each test through PeakCommand, its peak
// memory to <test>.peak.
func (f RustFiles) Install(exe string, chain []string) error {
	if err := f.Reset(); err != nil {
		return err
	}
	if err := os.MkdirAll(f.Dir, 0o777); err != nil {
		return err
	}
	run := ""
	for _, a := range chain {
		run += shellQuote(a) + " "
	}
	test := run
	if exe != "" {
		test = shellQuote(exe) + " " + PeakCommand + " \"$d/$NEXTEST_TEST_NAME.peak\" " + run
	}
	script := "#!/bin/sh\n# cargo target runner of coderefinery measure --per-test: one profile per test process, and its peak memory.\n" +
		"# nextest lists tests through the runner too (no NEXTEST_TEST_NAME): that profile is dropped.\n" +
		"if [ -z \"$NEXTEST_TEST_NAME\" ]; then\n  export LLVM_PROFILE_FILE=/dev/null\n  exec " + run + "\"$@\"\nfi\n" +
		"d=" + shellQuote(f.Prof) + "/\"$NEXTEST_BINARY_ID\"\nmkdir -p \"$d\"\n" +
		"printf '%s\\n' \"$1\" > \"$d/$NEXTEST_TEST_NAME.bin\"\n" +
		"export LLVM_PROFILE_FILE=\"$d/$NEXTEST_TEST_NAME-%p.profraw\"\nexec " + test + "\"$@\"\n"
	return os.WriteFile(f.Runner, []byte(script), 0o777)
}

// clearTree deletes the files under dir, then its empty directories, one
// path at a time.
func clearTree(dir string) {
	var dirs []string
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		_ = os.Remove(path)
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i])
	}
}

// RustTools are the toolchain's llvm-profdata and llvm-cov (the
// llvm-tools-preview component cargo-llvm-cov needs), located once.
type RustTools struct{ Profdata, Cov string }

// FindRustTools asks the toolchain that builds dir for its sysroot and host.
func FindRustTools(dir string) (RustTools, string, error) {
	run := func(args ...string) (string, error) {
		cmd := exec.Command("rustc", args...)
		cmd.Dir = dir
		out, err := cmd.Output()
		return string(out), err
	}
	sysroot, err := run("--print", "sysroot")
	if err != nil {
		return RustTools{}, "", fmt.Errorf("rustc --print sysroot: %v", err)
	}
	version, err := run("-vV")
	if err != nil {
		return RustTools{}, "", fmt.Errorf("rustc -vV: %v", err)
	}
	host := ""
	for _, line := range strings.Split(version, "\n") {
		if h, ok := strings.CutPrefix(line, "host: "); ok {
			host = strings.TrimSpace(h)
		}
	}
	bin := filepath.Join(strings.TrimSpace(sysroot), "lib", "rustlib", host, "bin")
	t := RustTools{Profdata: filepath.Join(bin, "llvm-profdata"), Cov: filepath.Join(bin, "llvm-cov")}
	if _, err := os.Stat(t.Cov); host == "" || err != nil {
		return t, host, fmt.Errorf("no llvm-cov in %s: rustup component add llvm-tools-preview", bin)
	}
	return t, host, nil
}

// rustIgnore is the export's -ignore-filename-regex: the standard library,
// registry and git dependencies, and test/example/bench dirs (as
// cargo-llvm-cov reports by default).
const rustIgnore = `(^|/)(rustc/[0-9a-f]+|\.cargo/(registry|git)|\.rustup|tests|examples|benches)/`

// rustProfile is one test's (or, per binary, one binary's) profiles and the
// binary that ran them.
type rustProfile struct {
	binary, name string   // nextest binary id and test name ("" per binary)
	tests        []string // per binary: the binary's tests
	object       string
	profraws     []string
	peak         int64 // the test process's peak memory (<test>.peak), 0 = none
}

// readRustProfiles walks the runner's tree: <binary id>/<test>-<pid>.profraw
// with <test>.bin naming the binary and <test>.peak its peak memory. A test
// with a profile but no .bin, or the reverse, has no footprint.
func readRustProfiles(prof string) []*rustProfile {
	byKey := map[string]*rustProfile{}
	_ = filepath.WalkDir(prof, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Dir(path) == filepath.Clean(prof) {
			return nil
		}
		rel, _ := filepath.Rel(prof, filepath.Dir(path))
		binary := filepath.ToSlash(rel)
		if binary == "binaries" || binary == "probe" {
			return nil
		}
		base := filepath.Base(path)
		var name string
		switch {
		case strings.HasSuffix(base, ".profraw"):
			stem := strings.TrimSuffix(base, ".profraw")
			if i := strings.LastIndexByte(stem, '-'); i > 0 {
				name = stem[:i]
			}
		case strings.HasSuffix(base, ".bin"):
			name = strings.TrimSuffix(base, ".bin")
		case strings.HasSuffix(base, ".peak"):
			name = strings.TrimSuffix(base, ".peak")
		default:
			return nil
		}
		if name == "" {
			return nil
		}
		k := binary + "\x00" + name
		p := byKey[k]
		if p == nil {
			p = &rustProfile{binary: binary, name: name}
			byKey[k] = p
		}
		switch {
		case strings.HasSuffix(base, ".bin"):
			raw, _ := os.ReadFile(path)
			p.object = strings.TrimSpace(string(raw))
		case strings.HasSuffix(base, ".peak"):
			p.peak = readPeak(path)
		default:
			p.profraws = append(p.profraws, path)
		}
		return nil
	})
	out := make([]*rustProfile, 0, len(byKey))
	for _, p := range byKey {
		if p.object != "" && len(p.profraws) > 0 {
			sort.Strings(p.profraws)
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].binary != out[j].binary {
			return out[i].binary < out[j].binary
		}
		return out[i].name < out[j].name
	})
	return out
}

// merge writes the indexed profile of profraws to out.
func (t RustTools) merge(profraws []string, out string) error {
	list := out + ".list"
	if err := os.WriteFile(list, []byte(strings.Join(profraws, "\n")+"\n"), 0o666); err != nil {
		return err
	}
	defer os.Remove(list)
	var stderr bytes.Buffer
	cmd := exec.Command(t.Profdata, "merge", "-sparse", "-f", list, "-o", out)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("llvm-profdata merge: %v %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// exportArgs is llvm-cov export over objects (the first one the main binary).
func (t RustTools) exportArgs(format, profdata string, objects []string) []string {
	args := []string{"export", "-format=" + format, "-instr-profile=" + profdata, "-ignore-filename-regex=" + rustIgnore, objects[0]}
	for _, o := range objects[1:] {
		args = append(args, "-object", o)
	}
	return args
}

// spawned reports whether a process other than the test wrote a profile of
// the test: a child it ran (or a retry of the test, which costs only a
// wider export).
func (p *rustProfile) spawned() bool { return p.name != "" && len(p.profraws) > 1 }

// objects is what the export of p maps: its binary, and the bins when a
// child process of the test wrote a profile.
func (p *rustProfile) objects(bins []string) []string {
	if !p.spawned() {
		return []string{p.object}
	}
	objects := []string{p.object}
	for _, b := range bins {
		if b != p.object {
			objects = append(objects, b)
		}
	}
	return objects
}

// rustBins is the bin targets cargo built beside the test binaries: the
// instrumented executables of each profile dir (<target>/<profile>, above
// a test binary's deps/). An integration test's CARGO_BIN_EXE_<name> is
// one of them.
func rustBins(objects []string) []string {
	var bins []string
	seen := map[string]bool{}
	for _, o := range objects {
		deps := filepath.Dir(o)
		dir := filepath.Dir(deps)
		if filepath.Base(deps) != "deps" || seen[dir] {
			continue
		}
		seen[dir] = true
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			path := filepath.Join(dir, e.Name())
			if info, err := e.Info(); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 &&
				filepath.Ext(e.Name()) == "" && instrumented(path) {
				bins = append(bins, path)
			}
		}
	}
	sort.Strings(bins)
	return bins
}

// instrumented reports whether the executable at path holds a coverage
// map (-C instrument-coverage): llvm-cov export fails on an object
// without one.
func instrumented(path string) bool {
	if f, err := macho.Open(path); err == nil {
		defer f.Close()
		return f.Section("__llvm_covmap") != nil
	}
	if f, err := elf.Open(path); err == nil {
		defer f.Close()
		return f.Section("__llvm_covmap") != nil
	}
	return false
}

// units merges one test's profiles and decodes the export straight from the
// pipe: the spans of every file its objects map, with their counts
// (starts: coverage.ReadLlvmUnits).
func (t RustTools) units(p *rustProfile, bins []string, starts coverage.LlvmStarts) (map[string]*coverage.LlvmUnits, error) {
	profdata := strings.TrimSuffix(p.profraws[0], ".profraw") + ".profdata"
	if err := t.merge(p.profraws, profdata); err != nil {
		return nil, err
	}
	defer os.Remove(profdata)
	cmd := exec.Command(t.Cov, t.exportArgs("text", profdata, p.objects(bins))...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	units, decodeErr := coverage.ReadLlvmUnits(pipe, starts)
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("llvm-cov export %s: %v %s", p.object, err, strings.TrimSpace(stderr.String()))
	}
	return units, decodeErr
}

// eachProfile runs fn over the profiles on a pool of NumCPU workers. A
// profile fn fails on (a test killed while writing it) is skipped; the
// first error is returned only when every profile failed.
func eachProfile(profiles []*rustProfile, fn func(*rustProfile) error) error {
	jobs := make(chan *rustProfile)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var first error
	done := 0
	for w := 0; w < max(1, min(runtime.NumCPU(), len(profiles))); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range jobs {
				err := fn(p)
				mu.Lock()
				if err == nil {
					done++
				} else if first == nil {
					first = err
				}
				mu.Unlock()
			}
		}()
	}
	for _, p := range profiles {
		jobs <- p
	}
	close(jobs)
	wg.Wait()
	if done > 0 {
		return nil
	}
	return first
}

// RustAggregate writes the run's coverage report from every profile the
// run left (per test, or per binary in the fallback): the llvm-cov export
// JSON (what `cargo llvm-cov report --json` writes) and LCOV. The bins are
// objects too when a test spawned a process.
func RustAggregate(r *RustRun, jsonOut, lcovOut string) error {
	profiles, err := r.profiles()
	if err != nil {
		return err
	}
	var profraws, objects []string
	seen := map[string]bool{}
	for _, p := range profiles {
		profraws = append(profraws, p.profraws...)
		for _, o := range p.objects(r.bins) {
			if !seen[o] {
				seen[o] = true
				objects = append(objects, o)
			}
		}
	}
	if len(profraws) == 0 {
		return fmt.Errorf("no test wrote a profile under %s", r.Files.Prof)
	}
	sort.Strings(objects)
	profdata := filepath.Join(r.Files.Prof, "all.profdata")
	if err := r.Tools.merge(profraws, profdata); err != nil {
		return err
	}
	defer os.Remove(profdata)
	for format, out := range map[string]string{"text": jsonOut, "lcov": lcovOut} {
		if err := r.Tools.exportTo(format, profdata, objects, out); err != nil {
			return err
		}
	}
	return nil
}

func (t RustTools) exportTo(format, profdata string, objects []string, out string) error {
	file, err := os.Create(out)
	if err != nil {
		return err
	}
	defer file.Close()
	var stderr bytes.Buffer
	cmd := exec.Command(t.Cov, t.exportArgs(format, profdata, objects)...)
	cmd.Stdout, cmd.Stderr = file, &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("llvm-cov export: %v %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// RustRun is how a module's footprint run was set up, for what comes after
// the run: the coverage report (RustAggregate) and the footprints (BuildRust).
type RustRun struct {
	Files     RustFiles
	Tools     RustTools
	Dir       string   // the module dir, where cargo runs
	Env       []string // the nextest step's extra environment
	PerBinary string   // why the runner is not installed (the fallback), "" per test

	once  sync.Once
	found []*rustProfile
	bins  []string // the bin targets, found when a test spawned a process
	err   error
}

// profiles is the run's profiles, read once: per test, or per binary. A
// test that spawned a process has its run look up the bins.
func (r *RustRun) profiles() ([]*rustProfile, error) {
	r.once.Do(func() {
		if r.PerBinary != "" {
			r.found, r.err = r.readPerBinary()
			return
		}
		r.found = readRustProfiles(r.Files.Prof)
		var objects []string
		spawned := false
		for _, p := range r.found {
			objects = append(objects, p.object)
			spawned = spawned || p.spawned()
		}
		if spawned {
			r.bins = rustBins(objects)
		}
	})
	return r.found, r.err
}

// rustSuite is a test binary of `cargo nextest list --message-format json`.
type rustSuite struct {
	ID        string                     `json:"binary-id"`
	Path      string                     `json:"binary-path"`
	Testcases map[string]json.RawMessage `json:"testcases"`
}

// readPerBinary pairs each binary's %m profile with the binary: nextest
// lists the binaries and their tests (the build is cached), and each binary
// run alone with --list names its own signature, the %m of its profile.
func (r *RustRun) readPerBinary() ([]*rustProfile, error) {
	cmd := exec.Command("cargo", "nextest", "list", "--message-format", "json")
	cmd.Dir = r.Dir
	cmd.Env = append(append(os.Environ(), r.Env...), "LLVM_PROFILE_FILE=/dev/null")
	raw, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("cargo nextest list: %v", err)
	}
	var list struct {
		Suites map[string]rustSuite `json:"rust-suites"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("cargo nextest list: %v", err)
	}
	var out []*rustProfile
	for _, s := range list.Suites {
		sig, err := r.signature(s.Path)
		if err != nil {
			continue // a binary that cannot run here (cross-compiled) has no footprint
		}
		matches, _ := filepath.Glob(filepath.Join(r.Files.perBinary(), sig+"_*.profraw"))
		if len(matches) == 0 {
			continue
		}
		p := &rustProfile{binary: s.ID, object: s.Path, profraws: matches}
		for name := range s.Testcases {
			p.tests = append(p.tests, name)
		}
		sort.Strings(p.tests)
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].binary < out[j].binary })
	return out, nil
}

// signature runs binary --list with a %m profile in a probe dir of its own:
// the file it writes is named after the binary's signature.
func (r *RustRun) signature(binary string) (string, error) {
	probe := filepath.Join(r.Files.Prof, "probe")
	clearTree(probe)
	defer clearTree(probe)
	if err := os.MkdirAll(probe, 0o777); err != nil {
		return "", err
	}
	cmd := exec.Command(binary, "--list")
	cmd.Env = append(os.Environ(), "LLVM_PROFILE_FILE="+filepath.Join(probe, "%m.profraw"))
	if err := cmd.Run(); err != nil {
		return "", err
	}
	entries, _ := os.ReadDir(probe)
	for _, e := range entries {
		if sig, _, ok := strings.Cut(e.Name(), "_"); ok && strings.HasSuffix(e.Name(), ".profraw") {
			return sig, nil
		}
	}
	return "", fmt.Errorf("%s wrote no profile", binary)
}
