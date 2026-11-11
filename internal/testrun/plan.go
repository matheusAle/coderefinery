package testrun

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/testplan"
	"github.com/matheusAle/coderefinery/internal/testresult"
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
	dir      string   // absolute
	files    []string // selected files inside it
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
	results     string // the results file or dir under out
	coverageRep string // main coverage report under out, "" without
	granularity string
	contexts    bool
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

func (p *plan) covDir() string { return filepath.Join(p.out, "coverage") }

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

func testScript(dir string) (string, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return "", false
	}
	var pkg struct{ Scripts map[string]string }
	if json.Unmarshal(raw, &pkg) != nil {
		return "", false
	}
	s, ok := pkg.Scripts["test"]
	return s, ok
}

// Options are what a module's plan depends on: the level measure asked for.
type Options struct {
	NoCoverage bool // results only
	Footprints bool // per-test footprints (measure --per-test)
}

// loadResults parses the module's report with IDs relative to the repo.
func loadResults(root string, p *plan) (*testresult.Run, error) {
	if !discover.Exists(p.results) {
		return nil, fmt.Errorf("no results at %s", p.results)
	}
	run, err := testresult.Load(p.results, p.dir, p.tool)
	if err != nil {
		return nil, err
	}
	run.Rebase(ModuleRel(root, p.dir))
	return run, nil
}

// buildPlanAt decides the commands for one module, every output under out.
func buildPlanAt(root string, m module, opts Options, out string) *plan {
	p := &plan{module: m, out: out}
	noCov := opts.NoCoverage
	switch m.language {
	case "go":
		goPlan(p, root, noCov, opts.Footprints)
	case "typescript":
		nodePlan(p, root, noCov, opts.Footprints)
	case "java":
		javaPlan(p, root, noCov, opts.Footprints)
	case "rust":
		rustPlan(p, root, noCov, opts.Footprints)
	default:
		p.hint = "no test runner for " + m.language + ": pass --test-command"
	}
	if noCov {
		p.coverageRep, p.granularity, p.contexts = "", "none", false
	}
	return p
}

func goPlan(p *plan, root string, noCov, footprints bool) {
	p.tool = "go"
	if !onPath("go") {
		p.hint = "go is not installed: install Go or pass --test-command"
		return
	}
	p.results = filepath.Join(p.out, "results.json")
	args := []string{"go", "test", "-json", "-count=1"}
	if !noCov {
		profile := filepath.Join(p.covDir(), "coverage.out")
		// -coverpkg at every level (E2): a package is covered by every package's tests
		args = append(args, "-covermode=count", "-coverpkg=./...", "-coverprofile="+profile)
		p.coverageRep, p.granularity = profile, "block"
		p.cleanup = []string{profile}
		if footprints {
			args = goFootprints(p, root, profile, args)
		}
	}
	p.steps = []step{{argv: append(args, "./..."), goJSON: p.results}}
}

// goFootprints adds the collector (docs/design-footprints.md §6b): each test
// binary runs through the generated wrapper, which runs one process per test.
func goFootprints(p *plan, root, profile string, args []string) []string {
	exe, err := os.Executable()
	if err != nil {
		p.hint = fmt.Sprintf("cannot write the footprint collector: %v", err)
		return args
	}
	files := footprint.NewGoFiles(p.out)
	p.setup(func() error {
		if err := files.Install(exe, p.dir); err != nil {
			return fmt.Errorf("cannot write the footprint collector: %v", err)
		}
		return nil
	})
	p.cleanup = append(p.cleanup, files.Stale()...)
	p.footprints = func() (*footprint.Doc, error) { return footprint.BuildGo(root, p.dir, profile, files) }
	return append(args, "-exec", files.Exec)
}

func nodePlan(p *plan, root string, noCov, footprints bool) {
	runner, hint := NodeRunner(p.dir)
	if hint == "" {
		hint = NodePluginHint(runner, p.dir, root)
	}
	if hint != "" {
		p.hint = hint
		return
	}
	p.tool = runner
	p.results = filepath.Join(p.out, "results.xml")
	cd := p.covDir()
	reporter, env := NodeReporter(runner, p.results)
	args := append([]string{"npm", "test", "--"}, reporter...)
	if !noCov {
		p.coverageRep, p.granularity = filepath.Join(cd, "coverage-final.json"), "branch"
		p.cleanup = []string{filepath.Join(cd, "coverage-final.json"), filepath.Join(cd, "lcov.info")}
		switch runner {
		case "vitest":
			vitest := nodeModule(p.dir, root, "vitest")
			if nodeModule(p.dir, root, "@vitest/coverage-v8") == "" && nodeModule(p.dir, root, "@vitest/coverage-istanbul") == "" {
				version := packageVersion(vitest)
				if version == "" {
					version = "latest"
				}
				p.hint = "install the Vitest coverage provider: npm i -D @vitest/coverage-v8@" + version
				return
			}
			args = append(args, "--coverage", "--coverage.reporter=json", "--coverage.reporter=lcov",
				"--coverage.reportsDirectory="+cd, "--coverage.reportOnFailure=true")
			if atLeast(packageVersion(vitest), 3, 2) {
				args = append(args, "--coverage.experimentalAstAwareRemapping=true")
			}
		case "jest":
			args = append(args, "--coverage", "--coverageReporters=json", "--coverageReporters=lcov", "--coverageDirectory="+cd)
		case "mocha":
			if nodeModule(p.dir, root, "c8") == "" {
				p.hint = "install c8: npm i -D c8"
				return
			}
			args = append([]string{"npx", "--no-install", "c8", "--reporter=json", "--reporter=lcov", "--reports-dir=" + cd}, args...)
		}
	}
	p.steps = []step{{argv: args, env: env}}
	if footprints && p.hint == "" {
		nodeFootprints(p, root, runner)
	}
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

func javaPlan(p *plan, root string, noCov, footprints bool) {
	p.results = filepath.Join(p.out, "results")
	p.cleanup = []string{filepath.Join(p.results, "*.xml")}
	if discover.IsFile(filepath.Join(p.dir, "pom.xml")) {
		p.tool = "surefire"
		if !onPath("mvn") {
			p.hint = "mvn is not installed: install Maven or pass --test-command"
			return
		}
		reports := filepath.Join(p.dir, "target", "surefire-reports")
		p.cleanup = append(p.cleanup, filepath.Join(reports, "TEST-*.xml"))
		var own jacocoAgent
		hasOwn := false
		if !noCov {
			own, hasOwn = javaOwnAgent(p.dir)
		}
		args := []string{"mvn", "-q"}
		if !noCov && !hasOwn {
			args = append(args, "org.jacoco:jacoco-maven-plugin:0.8.12:prepare-agent")
		}
		args = append(args, "test")
		if !noCov {
			report := "org.jacoco:jacoco-maven-plugin:0.8.12:report"
			if hasOwn {
				report = own.reportGoal()
				p.note = "the project binds JaCoCo's prepare-agent: its agent is reused"
			}
			args = append(args, report)
			p.coverageRep, p.granularity = filepath.Join(p.covDir(), "jacoco.xml"), "branch-count"
			p.cleanup = append(p.cleanup, p.coverageRep)
		}
		args = append(args, "-Dmaven.test.failure.ignore=true", "-Dsurefire.skipAfterFailureCount=0")
		if footprints && !noCov {
			args = javaFootprints(p, root, args, own.PropertyName)
		}
		p.steps = []step{{argv: args}}
		p.collect = func() error {
			copyGlob(reports, "TEST-*.xml", p.results)
			if p.coverageRep != "" {
				_ = copyFile(filepath.Join(p.dir, "target", "site", "jacoco", "jacoco.xml"), p.coverageRep)
			}
			return nil
		}
		return
	}
	p.tool = "gradle"
	gradle := "gradle"
	if discover.IsFile(filepath.Join(p.dir, "gradlew")) {
		gradle = "./gradlew"
	} else if !onPath("gradle") {
		p.hint = "gradle is not installed: install Gradle or pass --test-command"
		return
	}
	p.cleanup = append(p.cleanup, filepath.Join(p.dir, "build", "test-results", "test", "TEST-*.xml"))
	args := []string{gradle, "test", "--continue"}
	if !noCov {
		build := testplan.ReadOrEmpty(filepath.Join(p.dir, "build.gradle")) + testplan.ReadOrEmpty(filepath.Join(p.dir, "build.gradle.kts"))
		if !strings.Contains(build, "jacoco") {
			p.hint = "apply the jacoco plugin to get coverage, or pass --no-coverage"
			return
		}
		args = []string{gradle, "test", "jacocoTestReport", "--continue"}
		p.coverageRep, p.granularity = filepath.Join(p.covDir(), "jacoco.xml"), "branch-count"
		p.cleanup = append(p.cleanup, p.coverageRep)
	}
	p.steps = []step{{argv: args}}
	if footprints {
		p.footprints = func() (*footprint.Doc, error) {
			return nil, errors.New("Gradle footprints not supported yet (Maven only)")
		}
	}
	p.collect = func() error {
		copyGlob(filepath.Join(p.dir, "build", "test-results", "test"), "TEST-*.xml", p.results)
		if p.coverageRep != "" {
			_ = copyFile(filepath.Join(p.dir, "build", "reports", "jacoco", "test", "jacocoTestReport.xml"), p.coverageRep)
		}
		return nil
	}
}

// javaFootprints adds the collector (docs/design-footprints.md §6d): the
// listener, compiled under the raw dir, on the test classpath; the JaCoCo
// agent, extended through a composed argLine, writes into our exec file,
// which the report goal reads.
func javaFootprints(p *plan, root string, args []string, property string) []string {
	javac := footprint.JavaCompiler()
	if !onPath(javac) {
		p.hint = "per-test footprints need javac (a JDK): set JAVA_HOME or put javac on PATH"
		return args
	}
	files := footprint.NewJavaFiles(p.out)
	p.setup(func() error {
		if err := files.Install(javac); err != nil {
			return fmt.Errorf("cannot set up per-test footprints: %v", err)
		}
		return nil
	})
	p.cleanup = append(p.cleanup, files.Stale()...)
	p.footprints = func() (*footprint.Doc, error) { return footprint.BuildJava(root, p.dir, files) }
	return append(args, files.MavenArgsFor(footprint.JavaIncludes(p.dir), property)...)
}

// NextestProfile is the generated nextest profile's name.
const NextestProfile = "coderefinery"

// NextestConfig is the generated nextest profile (§2.1): its JUnit file is
// junit.xml in the profile's store dir.
const NextestConfig = "[profile." + NextestProfile + "]\nfail-fast = false\n\n[profile." + NextestProfile + ".junit]\npath = \"junit.xml\"\n"

// rustToolsHint names the Rust tool the run needs and is missing ("" when
// all are there): cargo-nextest, and cargo-llvm-cov with coverage.
func rustToolsHint(coverage bool) string {
	switch {
	case !onPath("cargo-nextest"):
		return "install cargo-nextest: cargo install cargo-nextest --locked"
	case coverage && !onPath("cargo-llvm-cov"):
		return "install cargo-llvm-cov: cargo install cargo-llvm-cov --locked"
	}
	return ""
}

func rustPlan(p *plan, root string, noCov, footprints bool) {
	p.tool = "nextest"
	if p.hint = rustToolsHint(!noCov); p.hint != "" {
		return
	}
	p.results = filepath.Join(p.out, "results.xml")
	config := filepath.Join(p.covDir(), "nextest.toml")
	if noCov {
		p.steps = []step{{argv: append([]string{"cargo", "nextest", "run"}, NextestArgs(config)...)}}
	} else {
		jsonRep := filepath.Join(p.covDir(), "llvm-cov.json")
		lcov := filepath.Join(p.covDir(), "lcov.info")
		p.coverageRep, p.granularity = jsonRep, "region"
		p.cleanup = []string{jsonRep, lcov}
		p.steps = []step{
			{argv: append([]string{"cargo", "llvm-cov", "nextest", "--no-report"}, NextestArgs(config)...)},
			{argv: []string{"cargo", "llvm-cov", "report", "--json", "--output-path", jsonRep}, optional: true},
			{argv: []string{"cargo", "llvm-cov", "report", "--lcov", "--output-path", lcov}, optional: true},
		}
	}
	p.setup(func() error {
		if err := os.MkdirAll(filepath.Dir(config), 0o777); err != nil {
			return err
		}
		return os.WriteFile(config, []byte(NextestConfig), 0o666)
	})
	// nextest's store dir is target/nextest below the workspace, whatever CARGO_TARGET_DIR says
	junit := filepath.Join(p.dir, "target", "nextest", "coderefinery", "junit.xml")
	p.cleanup = append(p.cleanup, junit)
	p.collect = func() error { return copyFile(junit, p.results) }
	if footprints && !noCov {
		rustFootprints(p, root, config)
	}
}
