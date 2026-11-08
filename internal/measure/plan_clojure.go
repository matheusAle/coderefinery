package measure

// The Clojure plan: Kaocha with the kaocha-junit-xml reporter (a deps.edn
// :test alias, or `lein kaocha`) and, for coverage, the kaocha-cloverage
// plugin writing LCOV in the same run. Without that plugin a deps.edn :cov
// alias running Cloverage's own main (what crapper ran: `clj -M:cov
// --lcov`) measures coverage in a second run. Cloverage reports lines,
// not arms (granularity line). bb test and speclj have no JUnit reporter:
// --test-command. The commands follow the plugins' documented options
// (kaocha-cloverage's cli-opts: --cov-output, --[no-]lcov,
// --[no-]cov-html, --[no-]cov-summary; Cloverage's args.clj: --output,
// --[no-]lcov, --[no-]html, --[no-]summary); they were not run against a
// live Clojure toolchain (tests use a stand-in `clojure`).

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/matheusAle/coderefinery/internal/coverage"
	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/testplan"
)

func init() { Register(clojure{}) }

type clojure struct{}

func (clojure) Name() string { return "clojure" }

// Markers add Leiningen's project.clj to the Clojure CLI and Babashka files.
func (clojure) Markers() []string { return []string{"deps.edn", "bb.edn", "project.clj"} }

// covAlias is a :cov alias in deps.edn (Cloverage's own main).
var covAlias = regexp.MustCompile(`:cov\s*\{`)

func (clojure) Plan(env Env) (*Plan, error) {
	dir := env.Module.Dir
	deps := testplan.ReadOrEmpty(filepath.Join(dir, "deps.edn"))
	lein := testplan.ReadOrEmpty(filepath.Join(dir, "project.clj"))
	p := &Plan{Tool: "kaocha", Results: filepath.Join(env.Out, "results.xml")}
	var runner []string
	switch {
	case deps != "":
		if !strings.Contains(deps, "kaocha") {
			p.Hint = "only Kaocha (a deps.edn :test alias running kaocha.runner) has a measure plan for Clojure: pass --test-command"
			return p, nil
		}
		runner = []string{"clojure", "-M:test"}
	case lein != "":
		if !strings.Contains(lein, "kaocha") {
			p.Hint = "lein test has no JUnit reporter: add a kaocha alias (lein kaocha) or pass --test-command"
			return p, nil
		}
		runner = []string{"lein", "kaocha"}
	default:
		p.Hint = "bb test has no JUnit reporter: run Kaocha from deps.edn or pass --test-command"
		return p, nil
	}
	version, err := exec.Command(runner[0], "--version").Output()
	if err != nil {
		p.Hint = fmt.Sprintf("%s is not installed: install it or pass --test-command", runner[0])
		return p, nil
	}
	p.Toolchain = strings.TrimSpace(string(version))
	setup := deps + lein
	if !strings.Contains(setup, "kaocha-junit-xml") {
		p.Hint = "add lambdaisland/kaocha-junit-xml to the test alias (the JUnit reporter) or pass --test-command"
		return p, nil
	}
	reporter := func(results string) []string {
		return []string{"--plugin", "kaocha.plugin/junit-xml", "--junit-xml-file", results}
	}
	run := append(append([]string(nil), runner...), reporter(p.Results)...)
	p.Mutate = &MutateCommand{Tool: "kaocha", Command: func(_, results string, _ []string) testplan.Command {
		return testplan.Command{Argv: append(append([]string(nil), runner...), reporter(results)...)}
	}}
	if !env.Level.Coverage {
		p.Steps = []Step{{Argv: run}}
		return p, nil
	}
	covDir := filepath.Join(env.Out, "coverage")
	lcov := filepath.Join(covDir, "lcov.info")
	tool := "cloverage (kaocha)"
	switch {
	case strings.Contains(setup, "kaocha-cloverage"):
		p.Steps = []Step{{Argv: append(run, "--plugin", "cloverage", "--cov-output", covDir, "--lcov", "--no-cov-html", "--no-cov-summary")}}
	case deps != "" && covAlias.MatchString(deps):
		tool = "cloverage (:cov)"
		p.Steps = []Step{{Argv: run},
			{Argv: []string{"clojure", "-M:cov", "--lcov", "--no-html", "--no-summary", "--output", covDir}, Optional: true}}
		p.Note = "coverage from a second run (the :cov alias): add lambdaisland/kaocha-cloverage to the test alias to measure in one run"
	default:
		p.Hint = "add lambdaisland/kaocha-cloverage to the test alias (coverage), or pass --no-coverage"
		return p, nil
	}
	p.Prepare = func() error { return os.MkdirAll(covDir, 0o777) }
	p.Coverage = func() (*Coverage, error) { return LoadCloverageLcov(env.Root, env.Module, lcov, tool) }
	return p, nil
}

// LoadCloverageLcov reads Cloverage's lcov.info: DA lines (Cloverage
// writes no BRDA). SF paths are relative to the module dir (Cloverage
// relativises a source file to its working dir); an older Cloverage's
// classpath-relative path ("app/core.clj") is matched to the one selected
// module file ending in it. Test files are left out.
func LoadCloverageLcov(root string, m Module, path, tool string) (*Coverage, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cov := &Coverage{Tool: tool, Granularity: footprint.GranLine, Files: map[string]*CoverageFile{}}
	parsed := coverage.ParseLcov(string(raw))
	for _, key := range parsed.Keys {
		r, ok := cloverageFile(root, m, filepath.FromSlash(coverage.NormalizePath(key)))
		if !ok || discover.IsTestFile(r) {
			continue
		}
		cov.Files[r] = lcovFile(parsed.Records[key])
	}
	return cov, nil
}

// cloverageFile is an SF path as a repo-relative path.
func cloverageFile(root string, m Module, file string) (string, bool) {
	if !filepath.IsAbs(file) {
		file = filepath.Join(m.Dir, file)
	}
	if discover.IsFile(file) {
		return discover.RelativeTo(discover.Resolve(file), discover.Resolve(root))
	}
	suffix := string(filepath.Separator) + strings.TrimPrefix(file, m.Dir+string(filepath.Separator))
	found := ""
	for _, f := range m.Files {
		if strings.HasSuffix(f, suffix) {
			if found != "" {
				return "", false // ambiguous
			}
			found = f
		}
	}
	if found == "" {
		return "", false
	}
	return discover.RelativeTo(discover.Resolve(found), discover.Resolve(root))
}
