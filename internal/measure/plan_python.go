package measure

// The Python pieces the pytest family uses (wrap_python.go): the
// interpreter probe's versions, the source roots (one --cov each), the
// pytest-cov, JUnit and plugin arguments, and the coverage.py JSON reader
// (branch arcs as units).

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
)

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
