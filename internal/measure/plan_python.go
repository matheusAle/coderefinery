package measure

// The Python plan, the reference implementation of Language (adapted from
// internal/testrun's pythonPlan): pytest with a JUnit reporter, coverage.py
// with branch arcs through pytest-cov (else `coverage run -m pytest`), and
// with --per-test the footprint collector of docs/design-footprints.md §6 on
// the same run (per-test contexts, the direct-target plugin, the helper).

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/store"
	"github.com/matheusAle/coderefinery/internal/testplan"
)

func init() { Register(python{}) }

type python struct{}

func (python) Name() string { return "python" }

func (python) Markers() []string { return testplan.Markers["python"] }

// pythonProbe prints the interpreter's version and the versions of the
// packages the plan needs; a package that does not import is absent.
const pythonProbe = `import json, sys
out = {"python": "%d.%d.%d" % sys.version_info[:3]}
try:
    import importlib.metadata as md
except Exception:
    md = None
for mod, dist in (("pytest", "pytest"), ("coverage", "coverage"), ("pytest_cov", "pytest-cov")):
    try:
        m = __import__(mod)
    except Exception:
        continue
    v = ""
    try:
        v = md.version(dist) if md else ""
    except Exception:
        v = getattr(m, "__version__", "")
    out[mod] = v
print(json.dumps(out))
`

// pythonVersions is what pythonProbe found; ok is false when py did not run.
func pythonVersions(py, dir string) (map[string]string, bool) {
	cmd := exec.Command(py, "-c", pythonProbe)
	cmd.Dir = dir
	raw, err := cmd.Output()
	if err != nil {
		return nil, false
	}
	return parseProbe(raw)
}

// parseProbe reads pythonProbe's output.
func parseProbe(raw []byte) (map[string]string, bool) {
	var out map[string]string
	if json.Unmarshal(raw, &out) != nil {
		return nil, false
	}
	return out, true
}

// versionAtLeast compares a "x.y[.z]" version with major.minor; an unknown
// version ("") counts as recent.
func versionAtLeast(version string, major, minor int) bool {
	if version == "" {
		return true
	}
	parts := strings.SplitN(version, ".", 3)
	if len(parts) < 2 {
		return false
	}
	ma, err1 := strconv.Atoi(parts[0])
	minorDigits := parts[1]
	if i := strings.IndexFunc(minorDigits, func(r rune) bool { return r < '0' || r > '9' }); i >= 0 {
		minorDigits = minorDigits[:i]
	}
	mi, err2 := strconv.Atoi(minorDigits)
	if err1 != nil || err2 != nil {
		return false
	}
	return ma > major || ma == major && mi >= minor
}

// pythonToolchain is the versions line of the input hash.
func pythonToolchain(py string, v map[string]string) string {
	parts := []string{py, "python " + v["python"]}
	for _, k := range []string{"pytest", "coverage", "pytest_cov"} {
		if ver, ok := v[k]; ok {
			parts = append(parts, k+" "+ver)
		}
	}
	return strings.Join(parts, "; ")
}

// PythonSourceRoots are the top-level packages (or modules) of the
// module's source files (test files left out), sorted: one --cov
// per root (bug 1 of design-cli §6: a single comma-joined --cov=docs,src
// measures nothing).
func PythonSourceRoots(dir string, files []string) []string {
	dir = discover.Resolve(dir)
	set := map[string]bool{}
	for _, f := range files {
		if discover.Suffix(f) != ".py" || discover.IsTestFile(f) {
			continue
		}
		rel, ok := discover.RelativeTo(discover.Resolve(f), dir)
		if !ok {
			continue
		}
		top, _, nested := strings.Cut(rel, "/")
		if !nested {
			if i := strings.LastIndexByte(top, '.'); i > 0 {
				top = top[:i]
			}
		}
		set[top] = true
	}
	if len(set) == 0 {
		return nil
	}
	roots := make([]string, 0, len(set))
	for r := range set {
		roots = append(roots, r)
	}
	sort.Strings(roots)
	return roots
}

func (python) Plan(env Env) (*Plan, error) {
	dir := env.Module.Dir
	py := testplan.ProjectInterpreter(dir, env.Root)
	p := &Plan{Tool: "pytest", Results: filepath.Join(env.Out, "results.xml")}
	versions, ran := pythonVersions(py, dir)
	if !ran {
		p.Hint = fmt.Sprintf("cannot run %s: install Python 3 or create the project's .venv", py)
		return p, nil
	}
	p.Toolchain = pythonToolchain(py, versions)
	if _, ok := versions["pytest"]; !ok {
		if testplan.UsesPytest(dir) {
			p.Hint = fmt.Sprintf("pytest is not installed for %s: run %s -m pip install pytest", py, py)
		} else {
			p.Hint = "unittest has no JUnit reporter: install pytest (it runs unittest suites) or pass --test-command"
		}
		return p, nil
	}
	reporter := pytestReporter(p.Results, env.Root)
	p.Mutate = pythonMutate(py, env.Module.Rel, env.Root)
	if !env.Level.Coverage {
		p.Steps = []Step{{Argv: append([]string{py, "-m", "pytest"}, reporter...)}}
		return p, nil
	}
	covVersion, hasCoverage := versions["coverage"]
	if !hasCoverage {
		p.Hint = fmt.Sprintf("coverage is not installed for %s: run %s -m pip install coverage", py, py)
		return p, nil
	}
	if !versionAtLeast(covVersion, 5, 0) {
		pythonWithoutJSON(p, env, py, covVersion, reporter)
		return p, nil
	}
	covDir := filepath.Join(env.Out, "coverage")
	data := filepath.Join(covDir, ".coverage")
	jsonRep := filepath.Join(covDir, "coverage.json")
	roots := PythonSourceRoots(dir, env.Module.sources())
	pluginVersion, hasPlugin := versions["pytest_cov"]
	// --cov-context needs coverage.py 5.0 and pytest-cov 2.8; older ones reject it
	contexts := hasPlugin && versionAtLeast(covVersion, 5, 0) && versionAtLeast(pluginVersion, 2, 8)
	if hasPlugin {
		args := append([]string{py, "-m", "pytest"}, pytestCov(roots, contexts)...)
		args = append(append(args, "--cov-report="), reporter...)
		p.Steps = []Step{{Argv: args, Env: []string{"COVERAGE_FILE=" + data}}}
	} else {
		run := coverageStep(covVersion, data, []string{py, "-m", "coverage", "run", "--branch"})
		if len(roots) > 0 {
			run.Argv = append(run.Argv, "--source="+strings.Join(roots, ","))
		}
		run.Argv = append(append(run.Argv, "-m", "pytest"), reporter...)
		p.Steps = []Step{run}
	}
	jsonStep := coverageStep(covVersion, data, []string{py, "-m", "coverage", "json", "--show-contexts"})
	jsonStep.Argv, jsonStep.Optional = append(jsonStep.Argv, "-o", jsonRep), true
	p.Steps = append(p.Steps, jsonStep)
	prefix := modulePrefix(env.Module.Rel)
	p.Coverage = func() (*Coverage, error) { return LoadCoveragePy(jsonRep, prefix) }
	p.Prepare = func() error { return os.MkdirAll(covDir, 0o777) }
	if env.Level.PerTest {
		pythonFootprints(p, env, py, data, jsonRep, contexts)
	}
	return p, nil
}

// pythonWithoutJSON is the plan under coverage.py < 5.0, which has no
// `coverage json` (and no per-test contexts): the plain pytest run, its
// results stored, coverage (and at --per-test footprints) Missing with
// the upgrade line. The Python tiers of docs/design-footprints.md §6:
// degrade, never fail the module.
func pythonWithoutJSON(p *Plan, env Env, py, version string, reporter []string) {
	p.Steps = []Step{{Argv: append([]string{py, "-m", "pytest"}, reporter...)}}
	p.missing(store.Coverage, fmt.Sprintf("coverage.py %s has no `coverage json` (5.0+ does): run %s -m pip install -U coverage pytest-cov", version, py))
	if env.Level.PerTest {
		p.missing(store.Footprints, "no footprints: "+footprint.PythonNoContexts(py).Error())
	}
}

// pytestReporter makes pytest write xunit1 JUnit (node ids) to results,
// cancels a fail-fast -x in addopts and leaves the store under root out of
// collection.
func pytestReporter(results, root string) []string {
	return []string{"--junitxml=" + results, "-o", "junit_family=xunit1", "--maxfail=0",
		"--ignore=" + filepath.Join(root, ".coderefinery")}
}

// pytestCov is pytest-cov's flags: one --cov per source root (a bare --cov
// measures the run's directory when there is none), branch arcs and, with
// contexts, the per-test contexts. The report flag is the caller's.
func pytestCov(roots []string, contexts bool) []string {
	var args []string
	if len(roots) == 0 {
		args = append(args, "--cov")
	}
	for _, r := range roots {
		args = append(args, "--cov="+r)
	}
	args = append(args, "--cov-branch")
	if contexts {
		args = append(args, "--cov-context=test")
	}
	return args
}

// pytestPlugins loads each of measure's pytest plugins (modules on the
// run's PYTHONPATH).
func pytestPlugins(names ...string) []string {
	var args []string
	for _, n := range names {
		args = append(args, "-p", n)
	}
	return args
}

// coverageStep is a `coverage` command on data: the commands take
// --data-file from coverage.py 6.3, older ones read COVERAGE_FILE.
func coverageStep(version, data string, argv []string) Step {
	if !versionAtLeast(version, 6, 3) {
		return Step{Argv: argv, Env: []string{"COVERAGE_FILE=" + data}}
	}
	return Step{Argv: append(argv, "--data-file="+data)}
}

// pythonFootprints adds the collector to the run: the direct-target plugin
// and the C tracer on pytest, then the helper reading the per-test contexts
// out of the data file. Without contexts the module keeps level 0 data and
// Footprints says what to install.
func pythonFootprints(p *Plan, env Env, py, data, jsonRep string, contexts bool) {
	if !contexts {
		p.Footprints = func() (*footprint.Doc, error) { return nil, footprint.PythonNoContexts(py) }
		return
	}
	files := footprint.NewPythonFiles(env.Out)
	p.Select = func(keys, tests []string) { pythonSelect(p, env, files.Dir, keys, tests) }
	run := &p.Steps[0]
	run.Argv = append(run.Argv, pytestPlugins(footprint.PythonPlugin)...)
	run.Env = append(run.Env, files.Env(os.Getenv("PYTHONPATH"))...)
	p.Steps = append(p.Steps, Step{Argv: []string{py, "-I", files.Helper, data, env.Module.Dir, files.Contexts}, Optional: true})
	prepare := p.Prepare
	p.Prepare = func() error {
		if err := prepare(); err != nil {
			return err
		}
		return files.Install()
	}
	p.Footprints = func() (*footprint.Doc, error) {
		return footprint.BuildPython(env.Root, env.Module.Dir, jsonRep, py, files)
	}
}

// pythonMutate runs pytest with the reporter, narrowed to node ids.
func pythonMutate(py, rel, root string) *MutateCommand {
	prefix := modulePrefix(rel)
	return &MutateCommand{Tool: "pytest", Selects: true, Command: func(_, results string, tests []string) testplan.Command {
		argv := append([]string{py, "-m", "pytest"}, pytestReporter(results, root)...)
		for _, t := range tests {
			argv = append(argv, strings.TrimPrefix(t, prefix))
		}
		return testplan.Command{Argv: argv}
	}}
}

// modulePrefix is the repo-relative prefix of a module's paths ("" at the root).
func modulePrefix(rel string) string {
	if rel == "." || rel == "" {
		return ""
	}
	return rel + "/"
}

type coveragePyFile struct {
	ExecutedLines    []int     `json:"executed_lines"`
	MissingLines     []int     `json:"missing_lines"`
	ExecutedBranches *[][2]int `json:"executed_branches"` // nil before coverage.py 6.5
	MissingBranches  *[][2]int `json:"missing_branches"`
}

// LoadCoveragePy reads a `coverage json` report: lines executed ∪ missing,
// and with --branch the arcs as units (ids "from>to", the Python footprint
// collector's), executed arcs taken. Paths are the report's keys with
// prefix (the module dir) prepended; test files are left out.
func LoadCoveragePy(path, prefix string) (*Coverage, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var report struct {
		Meta struct {
			Version        string `json:"version"`
			BranchCoverage bool   `json:"branch_coverage"`
		} `json:"meta"`
		Files map[string]coveragePyFile `json:"files"`
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	cov := &Coverage{Tool: "coverage.py " + report.Meta.Version, Granularity: footprint.GranBranch, Files: map[string]*CoverageFile{}}
	arcs := report.Meta.BranchCoverage
	for _, rec := range report.Files {
		if rec.ExecutedBranches == nil || rec.MissingBranches == nil {
			arcs = false
		}
	}
	if !arcs {
		cov.Granularity = footprint.GranLine
		cov.Note = "line coverage only: coverage.py " + report.Meta.Version + " reported no branch arcs (6.5+ with --branch does)"
	}
	for key, rec := range report.Files {
		rel := prefix + filepath.ToSlash(key)
		if discover.IsTestFile(rel) {
			continue
		}
		f := &CoverageFile{Lines: sortedUnion(rec.ExecutedLines, rec.MissingLines), Hit: sortedUnion(rec.ExecutedLines)}
		if arcs {
			seen := map[string]bool{}
			add := func(list [][2]int, taken bool) {
				for _, a := range list {
					id := strconv.Itoa(a[0]) + ">" + strconv.Itoa(a[1])
					if seen[id] {
						continue
					}
					seen[id] = true
					f.Units = append(f.Units, footprint.Unit{ID: id, Kind: "arc", Line: a[0], To: a[1]})
					if taken {
						f.Taken = append(f.Taken, id)
					}
				}
			}
			add(*rec.ExecutedBranches, true)
			add(*rec.MissingBranches, false)
			sort.Slice(f.Units, func(i, j int) bool {
				a, b := f.Units[i], f.Units[j]
				if a.Line != b.Line {
					return a.Line < b.Line
				}
				return a.To < b.To
			})
			sort.Strings(f.Taken)
		}
		cov.Files[rel] = f
	}
	return cov, nil
}

// sortedUnion is the sorted distinct values of the lists.
func sortedUnion(lists ...[]int) []int {
	seen := map[int]bool{}
	var out []int
	for _, l := range lists {
		for _, v := range l {
			if !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
	}
	sort.Ints(out)
	return out
}
