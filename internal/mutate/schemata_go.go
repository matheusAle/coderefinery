package mutate

// The schemata engine's go test side (schemata.go): read the call, list
// its packages, type-check and instrument the mutated packages
// (schemata_gosrc.go), build one test binary per package with -overlay,
// and run the binaries per mutant through test2json, as go test does.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	goversion "go/version"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/testplan"
)

// goSchemata is one go test call's schemata run.
type goSchemata struct {
	run   *runDir
	cwd   string   // the module dir: where go and the fallback runs start
	env   []string // the call's leading K=V assignments
	goTmp string   // GOTMPDIR of every go command: <run>/gotmp
	call  goCall
	// unsupported is why the call's flags keep every site on the fallback
	// ("" = the binaries can stand in for go test).
	unsupported string
	factor      float64 // Request.TimeoutFactor
	limit       int
	t2j         string // test2json, as go tool -n names it

	ids   map[siteRef]int // the switched sites' ids
	idPkg map[int]string  // a switch id's package (import path)
	bins  []goBinary      // the test binaries, by package

	mu           sync.Mutex
	workers      map[string]*schWorker
	order        []string
	fell         map[siteRef]string // the fallback sites, with why
	next         int                // the last switch id given
	builds       int                // go test -c invocations
	buildSeconds float64            // their wall time
	fallbackRuns int
	skipped      int // binary runs left out: the binary does not link the mutant's package
	prepared     bool
}

// goBinary is one package's test binary.
type goBinary struct {
	importPath, dir, path string
	tests                 map[string]bool // its top-level tests (-test.list); nil = unknown
	// deps are the packages its test build links (go list -test: the test
	// main's Deps, variants unwrapped, and its own package); nil = unknown.
	// A binary without the mutant's package cannot see the mutant.
	deps map[string]bool
}

// newGoSchemata reads the call; its scratch goes in the run's dir.
func newGoSchemata(e *engine) (*goSchemata, error) {
	run := e.run
	s := &goSchemata{run: run, cwd: discover.Resolve(e.req.ModuleDir), env: e.req.Command.GoEnv,
		goTmp: filepath.Join(run.path, "gotmp"), factor: e.req.TimeoutFactor, limit: workerCount(len(e.toRun), e.req.MaxWorkers),
		ids: map[siteRef]int{}, idPkg: map[int]string{}, workers: map[string]*schWorker{}, fell: map[siteRef]string{}}
	if err := os.MkdirAll(s.goTmp, 0o777); err != nil {
		return nil, err
	}
	s.call, s.unsupported = parseGoCall(e.req.Command.GoArgv)
	return s, nil
}

// goCall is a go test command line split as go test splits it.
type goCall struct {
	build    []string // build flags: go list, go test -c
	patterns []string
	test     []string // test flags, as -test.<name>=<value> for the binary
	args     []string // after -args: the binary's own
}

// Flags of go test (go help build, go help testflag) by how the schemata
// engine takes them: build flags go to go list and go test -c; test flags
// to each binary as -test.<name>; dropped ones the engine sets itself.
var (
	goBuildValue = set("p", "asmflags", "buildmode", "compiler", "gccgoflags", "gcflags", "installsuffix", "ldflags",
		"mod", "modfile", "pgo", "pkgdir", "tags", "toolexec")
	goBuildBool = set("a", "race", "msan", "asan", "linkshared", "modcacherw", "trimpath", "buildvcs")
	// goCoverFlags: go 1.26.1 builds a cover-instrumented package from the
	// file on disk, ignoring -overlay (verified): a call with one runs on
	// mirrors (usesCover).
	goCoverFlags = set("cover", "covermode", "coverpkg", "coverprofile")
	goTestValue  = set("run", "skip", "parallel", "cpu", "timeout", "shuffle")
	goTestBool   = set("short", "failfast", "fullpath")
	goDropValue  = set("count", "vet")
	goDropBool   = set("v", "json", "x", "work")
)

func set(names ...string) map[string]bool {
	out := map[string]bool{}
	for _, n := range names {
		out[n] = true
	}
	return out
}

// usesCover reports whether a go test argv asks for coverage, which
// -overlay does not reach.
func usesCover(argv []string) bool {
	for _, a := range argv {
		if a == "-args" || a == "--args" {
			return false
		}
		name, _, _ := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if strings.HasPrefix(a, "-") && goCoverFlags[name] {
			return true
		}
	}
	return false
}

// parseGoCall splits argv ("go", "test", ...); the reason is set when a
// flag has no schemata equivalent (-exec, -c, -o, profiles, benchmarks,
// fuzzing, a user -overlay): every site then takes the fallback.
func parseGoCall(argv []string) (goCall, string) {
	var c goCall
	if len(argv) < 2 || argv[0] != "go" || argv[1] != "test" {
		return c, "not a plain go test command"
	}
	rest := argv[2:]
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if a == "-args" || a == "--args" {
			c.args = append(c.args, rest[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			c.patterns = append(c.patterns, a)
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		takesValue := goBuildValue[name] || goTestValue[name] || goDropValue[name]
		if takesValue && !hasValue {
			if i+1 >= len(rest) {
				return c, "flag -" + name + " has no value"
			}
			i++
			value, hasValue = rest[i], true
		}
		switch {
		case goBuildValue[name]:
			c.build = append(c.build, "-"+name+"="+value)
		case goBuildBool[name]:
			c.build = append(c.build, a)
		case goTestValue[name]:
			c.test = append(c.test, "-test."+name+"="+value)
		case goTestBool[name]:
			if hasValue {
				c.test = append(c.test, "-test."+name+"="+value)
			} else {
				c.test = append(c.test, "-test."+name)
			}
		case goDropValue[name], goDropBool[name]:
		default:
			return c, "go test flag -" + name + " is not supported by the schemata engine"
		}
	}
	if len(c.patterns) == 0 {
		c.patterns = []string{"."}
	}
	return c, ""
}

// goPkg is a go list -json package, the fields the engine reads.
type goPkg struct {
	ImportPath, Dir, Name, Export string
	GoFiles, CgoFiles             []string
	TestGoFiles, XTestGoFiles     []string
	ImportMap                     map[string]string
	Deps                          []string
	DepOnly                       bool
	Module                        *struct{ GoVersion string }
	Error                         *struct{ Err string }
}

// prepare builds the group's binaries once: the sites of refs are
// switched where they can be, every other one falls back. Only an
// interrupted run is an error: a failure of the engine's own steps sends
// sites to the fallback, with the reason in the run's note.
func (s *goSchemata) prepare(ctx context.Context, e *engine, g *groupPlan, refs []siteRef) error {
	if s.prepared {
		return nil
	}
	s.prepared = true
	if s.unsupported != "" {
		s.fallBack(refs, s.unsupported)
		return nil
	}
	err := s.instrumentAndBuild(ctx, e, refs)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		e.note("schemata: %v; every site runs by fallback", err)
		s.fallBack(refs, "the schemata build failed")
		s.ids, s.bins = map[siteRef]int{}, nil
	}
	return nil
}

// fallBack sends refs to the fallback (none of them switched); a site
// keeps the first reason it fell back for.
func (s *goSchemata) fallBack(refs []siteRef, why string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ref := range refs {
		delete(s.ids, ref)
		if s.fell[ref] == "" {
			s.fell[ref] = why
		}
	}
}

// instrumentAndBuild switches what it can and builds the test binaries.
func (s *goSchemata) instrumentAndBuild(ctx context.Context, e *engine, refs []siteRef) error {
	tested, err := s.list(ctx, append([]string{"-e", "-json=ImportPath,Dir,Name,TestGoFiles,XTestGoFiles,Error"}, s.call.patterns...))
	if err != nil {
		return err
	}
	byDir := map[string][]siteRef{}
	var dirs []string
	for _, ref := range refs {
		d := filepath.Dir(e.files[ref.file].abs)
		if _, ok := byDir[d]; !ok {
			dirs = append(dirs, d)
		}
		byDir[d] = append(byDir[d], ref)
	}
	deps, err := s.list(ctx, append([]string{"-e", "-deps", "-export",
		"-json=ImportPath,Dir,Name,Export,GoFiles,CgoFiles,ImportMap,DepOnly,Module,Error", "os", "strconv"}, dirs...)) // the helper's imports too
	if err != nil {
		return err
	}
	exports := map[string]string{}
	pkgOf := map[string]goPkg{}
	for _, p := range deps {
		exports[p.ImportPath] = p.Export
		if !p.DepOnly && p.Dir != "" {
			pkgOf[discover.Resolve(p.Dir)] = p
		}
	}
	overlay := map[string]string{}
	for k, d := range dirs {
		p, ok := pkgOf[d]
		switch {
		case !ok || p.Error != nil:
			s.fallBack(byDir[d], "the file's package does not load")
			continue
		case len(p.CgoFiles) > 0:
			s.fallBack(byDir[d], "cgo package")
			continue
		}
		files, why := s.instrumentPackage(e, p, exports, byDir[d], k)
		if why != "" {
			s.fallBack(byDir[d], why)
			continue
		}
		for orig, src := range files {
			overlay[orig] = src
		}
	}
	if len(s.ids) == 0 {
		return nil // nothing switched: every site runs by fallback, no binaries
	}
	ov := filepath.Join(s.run.path, "overlay.json")
	if err := writeOverlay(ov, overlay); err != nil {
		return err
	}
	return s.build(ctx, tested, ov)
}

// list runs go list with the call's build flags in the module dir.
func (s *goSchemata) list(ctx context.Context, args []string) ([]goPkg, error) {
	argv := append(append([]string{"go", "list"}, s.call.build...), args...)
	out, err := s.goRun(ctx, argv)
	if err != nil {
		return nil, err
	}
	var pkgs []goPkg
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var p goPkg
		if err := dec.Decode(&p); err != nil {
			return nil, fmt.Errorf("reading go list: %v", err)
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}

// goRun runs a go command from the module dir and returns its stdout; it
// is its own session, killed with its tree when ctx ends.
func (s *goSchemata) goRun(ctx context.Context, argv []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = s.cwd
	cmd.Env = append(append(os.Environ(), s.env...), "GOTMPDIR="+s.goTmp)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		killTree(cmd.Process.Pid)
		return nil
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Start()
	if err == nil {
		s.run.record(cmd.Process.Pid) // a kill -9 of measure leaves it to the next run's reaper
		err = cmd.Wait()
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %v\n%s", strings.Join(argv[:min(len(argv), 3)], " "), err, lastLines(stderr.String(), 20))
	}
	return stdout.Bytes(), nil
}

// helperName is the file the overlay adds to each instrumented package.
const helperName = "zz_coderefinery_mutants.go"

// instrumentPackage type-checks package p, switches the sites of refs in
// its files (ids from the group's order), checks the instrumented package
// type-checks, demoting a site whose switch does not, and writes the
// instrumented files under <run>/src/<k>/. It returns the overlay
// entries (original path -> instrumented file) or why the whole package
// falls back.
func (s *goSchemata) instrumentPackage(e *engine, p goPkg, exports map[string]string, refs []siteRef, k int) (map[string]string, string) {
	lookup := func(importPath string) (io.ReadCloser, error) {
		if m, ok := p.ImportMap[importPath]; ok {
			importPath = m
		}
		if exports[importPath] == "" {
			return nil, fmt.Errorf("no export data for %s", importPath)
		}
		return os.Open(exports[importPath])
	}
	version := ""
	if p.Module != nil && p.Module.GoVersion != "" {
		version = "go" + p.Module.GoVersion
		if goversion.Compare(version, "go1.21") < 0 { // generic helpers, inference of untyped arguments
			return nil, "module go version below 1.21"
		}
	}
	check := func(sources map[string][]byte) (*goTyped, []types.Error) {
		fset := token.NewFileSet()
		var files []*ast.File
		byName := map[string]*ast.File{}
		names := append([]string(nil), p.GoFiles...)
		if _, ok := sources[filepath.Join(p.Dir, helperName)]; ok {
			names = append(names, helperName)
		}
		for _, name := range names {
			abs := filepath.Join(p.Dir, name)
			src, ok := sources[abs]
			if !ok {
				var err error
				if src, err = os.ReadFile(abs); err != nil {
					return nil, []types.Error{{Msg: err.Error()}}
				}
			}
			f, err := parser.ParseFile(fset, abs, src, parser.SkipObjectResolution)
			if err != nil {
				return nil, []types.Error{{Msg: err.Error()}}
			}
			files = append(files, f)
			byName[abs] = f
		}
		var errs []types.Error
		conf := types.Config{Importer: importer.ForCompiler(fset, "gc", lookup), GoVersion: version,
			Sizes: types.SizesFor("gc", runtime.GOARCH), Error: func(err error) {
				if te, ok := err.(types.Error); ok {
					errs = append(errs, te)
				}
			}}
		info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{},
			Uses: map[*ast.Ident]types.Object{}}
		pkg, _ := conf.Check(p.ImportPath, fset, files, info)
		return &goTyped{fset: fset, info: info, pkg: pkg, files: byName}, errs
	}
	orig, errs := check(map[string][]byte{})
	if len(errs) > 0 {
		return nil, "the package does not type-check from its export data"
	}
	byFile := map[string][]goSwitch{}
	for _, ref := range refs {
		f := e.files[ref.file]
		s.next++ // unique over the group, in its order
		byFile[f.abs] = append(byFile[f.abs], goSwitch{ref: ref, id: s.next, site: f.sites[ref.site]})
		s.ids[ref] = s.next
		s.idPkg[s.next] = p.ImportPath
	}
	demoted := map[siteRef]string{}
	for round := 0; ; round++ {
		sources := map[string][]byte{}
		spans := map[string][]goSpan{}
		for abs, sw := range byFile {
			file := orig.files[abs]
			if file == nil {
				for _, x := range sw {
					demoted[x.ref] = "file not in the package's build"
				}
				continue
			}
			data := e.files[sw[0].ref.file].data
			var keep []goSwitch
			for _, x := range sw {
				if demoted[x.ref] == "" {
					keep = append(keep, x)
				}
			}
			src, sp, skipped := orig.instrument(file, data, keep)
			for ref, why := range skipped {
				demoted[ref] = why
			}
			if len(sp) > 0 {
				sources[abs], spans[abs] = src, sp
			}
		}
		if len(sources) == 0 {
			break
		}
		sources[filepath.Join(p.Dir, helperName)] = goHelper(p.Name)
		_, errs := check(sources)
		if len(errs) == 0 {
			s.settle(byFile, demoted)
			return s.writeSources(k, sources)
		}
		if round == 20 {
			return nil, "the instrumented package does not type-check"
		}
		for _, te := range errs {
			ref, ok := spanAt(spans, te)
			if !ok {
				return nil, "the instrumented package does not type-check outside the switches"
			}
			demoted[ref] = "the switch does not type-check"
		}
	}
	s.settle(byFile, demoted)
	return nil, ""
}

// settle moves the demoted sites to the fallback.
func (s *goSchemata) settle(byFile map[string][]goSwitch, demoted map[siteRef]string) {
	for _, sw := range byFile {
		for _, x := range sw {
			if why := demoted[x.ref]; why != "" {
				s.fallBack([]siteRef{x.ref}, why)
			}
		}
	}
}

// spanAt is the innermost switch whose instrumented span holds the error.
func spanAt(spans map[string][]goSpan, te types.Error) (siteRef, bool) {
	pos := te.Fset.Position(te.Pos)
	best, found := goSpan{}, false
	for _, sp := range spans[pos.Filename] {
		if sp.lo <= pos.Offset && pos.Offset < sp.hi && (!found || sp.hi-sp.lo < best.hi-best.lo) {
			best, found = sp, true
		}
	}
	return best.ref, found
}

// writeSources writes the instrumented files under <run>/src/<k>/ with
// their own names (a test reading runtime.Caller sees the file's name).
func (s *goSchemata) writeSources(k int, sources map[string][]byte) (map[string]string, string) {
	dir := filepath.Join(s.run.path, "src", strconv.Itoa(k))
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return nil, err.Error()
	}
	out := map[string]string{}
	for abs, src := range sources {
		dst := filepath.Join(dir, filepath.Base(abs))
		if err := os.WriteFile(dst, src, 0o666); err != nil {
			return nil, err.Error()
		}
		out[abs] = dst
	}
	return out, ""
}

// writeOverlay writes go's -overlay file: path -> replacement.
func writeOverlay(file string, replace map[string]string) error {
	data, err := json.Marshal(struct{ Replace map[string]string }{replace})
	if err != nil {
		return err
	}
	return os.WriteFile(file, data, 0o666)
}

// build compiles one test binary per tested package with the overlay
// (go test -c -o <dir>/, one invocation per set of distinct binary names,
// -vet=off: the measured run vetted the code), then lists each binary's
// tests.
func (s *goSchemata) build(ctx context.Context, tested []goPkg, overlay string) error {
	var batches [][]goPkg
	for _, p := range tested {
		if p.Error != nil || len(p.TestGoFiles)+len(p.XTestGoFiles) == 0 {
			continue
		}
		placed := false
		for i, b := range batches {
			clash := false
			for _, q := range b {
				clash = clash || testBinaryName(q.ImportPath) == testBinaryName(p.ImportPath)
			}
			if !clash {
				batches[i], placed = append(b, p), true
				break
			}
		}
		if !placed {
			batches = append(batches, []goPkg{p})
		}
	}
	started := time.Now()
	for i, b := range batches {
		out := filepath.Join(s.run.path, "bin", strconv.Itoa(i)) + string(filepath.Separator)
		argv := append([]string{"go", "test", "-c", "-vet=off", "-overlay=" + overlay, "-o", out}, s.call.build...)
		for _, p := range b {
			argv = append(argv, p.ImportPath)
		}
		s.builds++
		if _, err := s.goRun(ctx, argv); err != nil {
			return err
		}
		for _, p := range b {
			s.bins = append(s.bins, goBinary{importPath: p.ImportPath, dir: discover.Resolve(p.Dir),
				path: filepath.Join(out, testBinaryName(p.ImportPath))})
		}
	}
	s.buildSeconds = time.Since(started).Seconds()
	sort.Slice(s.bins, func(i, j int) bool { return s.bins[i].importPath < s.bins[j].importPath })
	tool, err := s.goRun(ctx, []string{"go", "tool", "-n", "test2json"})
	if err != nil {
		return err
	}
	s.t2j = strings.TrimSpace(string(tool))
	for i := range s.bins {
		s.bins[i].tests = s.listTests(ctx, s.bins[i])
	}
	s.linkDeps(ctx)
	return nil
}

// linkDeps sets each binary's deps from go list -test, whose test main
// (<importpath>.test) lists every package the binary links, test variants
// as "p [x.test]". When go list fails every binary keeps nil deps and runs
// for every mutant, as go test would.
func (s *goSchemata) linkDeps(ctx context.Context) {
	args := []string{"-e", "-test", "-json=ImportPath,Deps"}
	for _, b := range s.bins {
		args = append(args, b.importPath)
	}
	pkgs, err := s.list(ctx, args)
	if err != nil {
		return
	}
	mains := map[string][]string{}
	for _, p := range pkgs {
		if pkg, ok := strings.CutSuffix(p.ImportPath, ".test"); ok {
			mains[pkg] = p.Deps
		}
	}
	for i, b := range s.bins {
		deps, ok := mains[b.importPath]
		if !ok {
			continue
		}
		s.bins[i].deps = map[string]bool{b.importPath: true}
		for _, d := range deps {
			d, _, _ = strings.Cut(d, " [")
			s.bins[i].deps[d] = true
		}
	}
}

// testBinaryName is go test -c's name for a package's binary: the last
// path element (the one before a /vN major version suffix) + ".test".
func testBinaryName(importPath string) string {
	elem := path.Base(importPath)
	if majorVersion.MatchString(elem) && path.Dir(importPath) != "." {
		elem = path.Base(path.Dir(importPath))
	}
	return elem + ".test"
}

var majorVersion = regexp.MustCompile(`^v[0-9]+$`)

// listTests is a binary's top-level tests, examples and fuzz targets
// (-test.list, run from its package dir); nil when it cannot list them
// (the binary then runs for every selection).
func (s *goSchemata) listTests(ctx context.Context, b goBinary) map[string]bool {
	cmd := exec.CommandContext(ctx, b.path, "-test.list", ".")
	cmd.Dir = b.dir
	cmd.Env = append(append(os.Environ(), s.env...), MutantEnv+"=0")
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	names := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "ok ") {
			names[line] = true
		}
	}
	return names
}

// binaries is one run of the test binaries as go test runs them: each from
// its package dir through test2json (-test.v=test2json), go test's own
// flags, the call's test flags, then -test.count=1 and the selection. With
// tests, only the binaries holding one of their top-level names run (go
// test runs the others and they match nothing). With a mutant active
// (its switch id), only the binaries linking its package run: the others
// cannot see it, so their tests pass as they did in the canary. One
// shell, so the runner's timeout and process-tree kill cover the whole run.
func (s *goSchemata) binaries(tests []string, mutant int) Command {
	var names map[string]bool
	var run []string
	if tests != nil {
		names = map[string]bool{}
		for _, id := range tests {
			parts := strings.Split(id, "::")
			if top, _, _ := strings.Cut(parts[len(parts)-1], "/"); top != "" {
				names[top] = true
			}
		}
		if r := testplan.GoRunArgs(tests); len(r) == 2 {
			run = []string{"-test.run=" + r[1]}
		}
	}
	pkg := s.idPkg[mutant]
	var b strings.Builder
	b.WriteString("rc=0\n")
	for _, bin := range s.bins {
		if names != nil && bin.tests != nil && !anyName(bin.tests, names) {
			continue
		}
		if pkg != "" && bin.deps != nil && !bin.deps[pkg] {
			s.countSkipped()
			continue
		}
		argv := []string{s.t2j, "-p", bin.importPath, bin.path, "-test.paniconexit0", "-test.timeout=10m0s", "-test.v=test2json"}
		argv = append(append(append(append(argv, s.call.test...), "-test.count=1"), run...), s.call.args...)
		quoted := make([]string, len(argv))
		for i, a := range argv {
			quoted[i] = testplan.ShellQuote(a)
		}
		fmt.Fprintf(&b, "cd %s && %s || rc=1\n", testplan.ShellQuote(bin.dir), strings.Join(quoted, " "))
	}
	b.WriteString("exit $rc\n")
	return Command{Argv: []string{"sh", "-c", b.String()}}
}

func anyName(have, want map[string]bool) bool {
	for n := range want {
		if have[n] {
			return true
		}
	}
	return false
}
