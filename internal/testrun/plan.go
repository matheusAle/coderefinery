package testrun

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
)

// ModuleRel is the module dir relative to root, "." at the root.
func ModuleRel(root, module string) string {
	rel, ok := discover.RelativeTo(discover.Resolve(module), discover.Resolve(root))
	if !ok || rel == "" {
		return "."
	}
	return rel
}

// module is one project to test.
type module struct {
	language string
	dir      string // absolute
}

// step is one command of a plan.
type step struct {
	argv     []string
	env      []string // extra KEY=VALUE
	goJSON   string   // capture stdout (go test -json) into this file, echo the test output
	optional bool     // a report step: its failure does not fail the run
}

// plan is how one module runs.
type plan struct {
	module
	tool        string
	out         string // the module's raw dir: .coderefinery/work/raw/<lang>[/<slug>]
	cov         string // the coverage dir; "" is out/coverage (a wrapped command's is the call's, design-monorepo §5.2)
	results     string // the results file or dir under out
	coverageRep string // main coverage report under out, "" without
	granularity string
	steps       []step
	collect     func() error                   // copies reports the tool wrote elsewhere into out
	hint        string                         // a missing tool/plugin: print and exit 1
	cleanup     []string                       // files under out removed before the run (globs)
	footprints  func() (*footprint.Doc, error) // --footprints: the standard file, nil when the language has no collector
	prepare     []func() error                 // setup writes (collectors, generated configs), run before the steps
	note        string                         // how the plan adapted to the project (one line)
}

// setup defers a setup write to before the steps: building a plan only
// probes, it never writes.
func (p *plan) setup(fn func() error) { p.prepare = append(p.prepare, fn) }

func (p *plan) covDir() string {
	if p.cov != "" {
		return p.cov
	}
	return filepath.Join(p.out, "coverage")
}

func onPath(name string) bool { _, err := exec.LookPath(name); return err == nil }

// nodeModule finds node_modules/<name> from dir up to root.
func nodeModule(dir, root, name string) string {
	stop := discover.Resolve(root)
	for cur := discover.Resolve(dir); ; cur = filepath.Dir(cur) {
		cand := filepath.Join(cur, "node_modules", name)
		if discover.IsFile(filepath.Join(cand, "package.json")) {
			return cand
		}
		if cur == stop || filepath.Dir(cur) == cur {
			return ""
		}
	}
}

func packageVersion(dir string) string {
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return ""
	}
	var pkg struct{ Version string }
	_ = json.Unmarshal(raw, &pkg)
	return pkg.Version
}

// atLeast compares a semver-ish "x.y.z" with major.minor.
func atLeast(version string, major, minor int) bool {
	parts := strings.SplitN(version, ".", 3)
	if len(parts) < 2 {
		return false
	}
	ma, err1 := strconv.Atoi(parts[0])
	mi, err2 := strconv.Atoi(strings.TrimLeftFunc(parts[1], func(r rune) bool { return r < '0' || r > '9' }))
	if err1 != nil || err2 != nil {
		return false
	}
	return ma > major || ma == major && mi >= minor
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o777); err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o666)
}

// copyGlob copies dir/pattern files into dest (a dir), returning how many.
func copyGlob(dir, pattern, dest string) int {
	matches, _ := filepath.Glob(filepath.Join(dir, pattern))
	n := 0
	for _, m := range matches {
		if copyFile(m, filepath.Join(dest, filepath.Base(m))) == nil {
			n++
		}
	}
	return n
}

// javaFootprints adds the collector (docs/design-footprints.md §6d): the
// listener, compiled under files.Dir, on the test classpath; the JaCoCo
// agent, extended through a composed argLine, writes into our exec file,
// which the report goal reads. The agent records, and the footprints read,
// the classes of every module of the reactor (design-monorepo §8.1).
func javaFootprints(p *plan, root, reactor string, args []string, property string, files footprint.JavaFiles) []string {
	javac := footprint.JavaCompiler()
	if !onPath(javac) {
		p.hint = "per-test footprints need javac (a JDK): set JAVA_HOME or put javac on PATH"
		return args
	}
	p.setup(func() error {
		if err := files.Install(javac); err != nil {
			return fmt.Errorf("cannot set up per-test footprints: %v", err)
		}
		return nil
	})
	p.cleanup = append(p.cleanup, files.Stale()...)
	p.footprints = func() (*footprint.Doc, error) { return footprint.BuildJava(root, p.dir, reactor, files) }
	return append(args, files.MavenArgsFor(footprint.JavaIncludes(reactor), property)...)
}

// NextestProfile is the generated nextest profile's name.
const NextestProfile = "coderefinery"

// NextestConfig is the generated nextest profile (§2.1): its JUnit file is
// junit.xml in the profile's store dir.
const NextestConfig = "[profile." + NextestProfile + "]\nfail-fast = false\n\n[profile." + NextestProfile + ".junit]\npath = \"junit.xml\"\n"

// RustToolsHint names the Rust tool the run needs and is missing ("" when
// all are there): cargo-nextest, and cargo-llvm-cov with coverage.
func RustToolsHint(coverage bool) string {
	switch {
	case !onPath("cargo-nextest"):
		return "install cargo-nextest: cargo install cargo-nextest --locked"
	case coverage && !onPath("cargo-llvm-cov"):
		return "install cargo-llvm-cov: cargo install cargo-llvm-cov --locked"
	}
	return ""
}
