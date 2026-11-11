package measure

// The command plan: `measure --test-command CMD` (one module "command" at
// the root) and config measure.test-command (a module's own steps replaced
// by a shell command in its dir). The command writes JUnit XML or go test
// -json to $CODEREFINERY_RESULTS and may write coverage to
// $CODEREFINERY_COVERAGE_DIR: coverage.json (coverage.py), coverage.out (a
// Go coverprofile) or lcov.info (any LCOV tool).

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/matheusAle/coderefinery/internal/coverage"
	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/testplan"
)

// CommandLang is the language of the --test-command module: an opaque
// command's (design-monorepo §11.1).
const CommandLang = runner.Opaque

// commandPlan runs shell in env.Module.Dir (no per-test footprints).
func commandPlan(env Env, shell string) *Plan {
	results := filepath.Join(env.Out, "results")
	covDir := filepath.Join(env.Out, "coverage")
	contractDir := ""
	if env.Level.Coverage {
		contractDir = covDir
	}
	p := &Plan{Steps: []Step{{Shell: shell, Env: runner.Contract(results, contractDir, nil)}}, Results: results, Toolchain: "sh -c " + shell,
		Prepare: func() error { return os.MkdirAll(covDir, 0o777) }}
	if env.Level.Coverage {
		p.Coverage = func() (*Coverage, error) { return LoadCoverageDir(env.Root, env.Module.Rel, covDir) }
	}
	if env.Level.PerTest {
		p.Note = "no per-test footprints with a test command"
	}
	p.Mutate = &MutateCommand{Command: func(_, results string, _ []string) testplan.Command {
		return testplan.Command{Shell: shell, Env: runner.Contract(results, "", nil)}
	}}
	return p
}

// LoadCoverageDir reads every report a command wrote to dir. Report paths
// are made repo-relative: absolute ones below root, relative ones from the
// module dir (moduleRel); Go import paths through the go.mod files below
// root. No report is an error.
func LoadCoverageDir(root, moduleRel, dir string) (*Coverage, error) {
	cov := &Coverage{Files: map[string]*CoverageFile{}}
	var tools []string
	if py := filepath.Join(dir, "coverage.json"); discover.IsFile(py) {
		got, err := LoadCoveragePy(py, modulePrefix(moduleRel))
		if err != nil {
			return nil, err
		}
		mergeCoverage(cov, got)
		tools = append(tools, got.Tool)
	}
	if profile := filepath.Join(dir, "coverage.out"); discover.IsFile(profile) {
		got, err := LoadGoProfile(root, profile)
		if err != nil {
			return nil, err
		}
		mergeCoverage(cov, got)
		tools = append(tools, got.Tool)
	}
	if lcov := filepath.Join(dir, "lcov.info"); discover.IsFile(lcov) {
		got, err := LoadLcovLines(root, moduleRel, lcov)
		if err != nil {
			return nil, err
		}
		mergeCoverage(cov, got)
		tools = append(tools, got.Tool)
	}
	if len(tools) == 0 {
		return nil, fmt.Errorf("the test command wrote no coverage.json, coverage.out or lcov.info to $CODEREFINERY_COVERAGE_DIR")
	}
	cov.Tool = strings.Join(tools, " + ")
	return cov, nil
}

// mergeCoverage adds got's files (the first report of a file wins), with
// their method counters.
func mergeCoverage(into, got *Coverage) {
	if into.Granularity == "" {
		into.Granularity = got.Granularity
	}
	for path, f := range got.Files {
		if _, dup := into.Files[path]; dup {
			continue
		}
		if f.Granularity == "" && got.Granularity != into.Granularity {
			f.Granularity = got.Granularity
		}
		into.Files[path] = f
	}
	for _, m := range got.Methods {
		if into.Files[m.File] == got.Files[m.File] {
			into.Methods = append(into.Methods, m)
		}
	}
	if got.Note != "" {
		into.Note = strings.TrimPrefix(into.Note+"; "+got.Note, "; ")
	}
}

// goModules maps each module path of a go.mod below root to its dir
// (repo-relative).
func goModules(root string) map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != root && (ignoredDirs[d.Name()] || d.Name() == "vendor" || d.Name() == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != "go.mod" {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if mod, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "module "); ok {
				out[strings.Trim(strings.TrimSpace(mod), `"`)] = rel(root, filepath.Dir(p))
				break
			}
		}
		return nil
	})
	return out
}

// goFile is a coverprofile key (import path + file name) as a repo path.
func goFile(mods map[string]string, key string) (string, bool) {
	best := ""
	for mod := range mods {
		if (key == mod || strings.HasPrefix(key, mod+"/")) && len(mod) > len(best) {
			best = mod
		}
	}
	if best == "" {
		return "", false
	}
	return modulePrefix(mods[best]) + strings.TrimPrefix(key, best+"/"), true
}

// LoadGoProfile reads a Go coverprofile: blocks with statements are units
// (ids "line.col-line.col", the Go footprint collector's), their lines the
// executable lines; a line is hit when a block over it ran. Keys outside
// every go.mod below root and test files are left out.
func LoadGoProfile(root, path string) (*Coverage, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	mods := goModules(root)
	cov := &Coverage{Tool: "go coverprofile", Granularity: footprint.GranBlock, Files: map[string]*CoverageFile{}}
	type acc struct {
		lines, hit map[int]bool
		hits       map[string]int
		units      map[string]footprint.Unit
	}
	files := map[string]*acc{}
	for i, line := range coverage.SplitLines(string(raw)) {
		b, ok, err := coverage.ParseGoBlockLine(line, i+1)
		if err != nil {
			return nil, fmt.Errorf("%s: %v", path, err)
		}
		if !ok || b.Stmts == 0 {
			continue
		}
		file, in := goFile(mods, b.File)
		if !in || discover.IsTestFile(file) {
			continue
		}
		a := files[file]
		if a == nil {
			a = &acc{lines: map[int]bool{}, hit: map[int]bool{}, hits: map[string]int{}, units: map[string]footprint.Unit{}}
			files[file] = a
		}
		id := fmt.Sprintf("%d.%d-%d.%d", b.Pos[0], b.Pos[1], b.Pos[2], b.Pos[3])
		a.units[id] = footprint.Unit{ID: id, Kind: "block", Line: b.Pos[0], Column: b.Pos[1], EndLine: b.Pos[2], EndColumn: b.Pos[3]}
		a.hits[id] += b.Hits
		for l := b.Pos[0]; l <= b.Pos[2]; l++ {
			a.lines[l] = true
			if b.Hits > 0 {
				a.hit[l] = true
			}
		}
	}
	for file, a := range files {
		f := &CoverageFile{Lines: keys(a.lines), Hit: keys(a.hit)}
		for id, u := range a.units {
			f.Units = append(f.Units, u)
			if a.hits[id] > 0 {
				f.Taken = append(f.Taken, id)
			}
		}
		sort.Slice(f.Units, func(i, j int) bool {
			x, y := f.Units[i], f.Units[j]
			if x.Line != y.Line {
				return x.Line < y.Line
			}
			return x.Column < y.Column
		})
		sort.Strings(f.Taken)
		cov.Files[file] = f
	}
	return cov, nil
}

// LoadLcovLines reads an LCOV report: DA lines and BRDA branch counts
// (lcovFile).
func LoadLcovLines(root, moduleRel, path string) (*Coverage, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cov := &Coverage{Tool: "lcov", Granularity: footprint.GranLine, Files: map[string]*CoverageFile{}}
	parsed := coverage.ParseLcov(string(raw))
	for _, key := range parsed.Keys {
		file := filepath.FromSlash(coverage.NormalizePath(key))
		if !filepath.IsAbs(file) {
			file = filepath.Join(root, filepath.FromSlash(moduleRel), file)
		}
		r, ok := discover.RelativeTo(discover.Resolve(file), discover.Resolve(root))
		if !ok || discover.IsTestFile(r) {
			continue
		}
		cov.Files[r] = lcovFile(parsed.Records[key])
	}
	return cov, nil
}

// lcovFile is one LCOV record as a coverage file: DA lines, and BRDA arms
// as branch counts per line (kind branch-count, id "<line>/<k>", the first
// taken of a line's arms counted taken: crapper reads LCOV branches per
// line, not which arm ran).
func lcovFile(rec *coverage.FileCoverage) *CoverageFile {
	f := &CoverageFile{}
	for line, h := range rec.Lines {
		f.Lines = append(f.Lines, line)
		if h.Covered > 0 {
			f.Hit = append(f.Hit, line)
		}
	}
	sort.Ints(f.Lines)
	sort.Ints(f.Hit)
	if len(rec.Branches) == 0 {
		return f
	}
	f.Granularity = footprint.GranBranchCount
	for _, line := range sortedKeys(rec.Branches) {
		h := rec.Branches[line]
		for k := 0; k < h.Total; k++ {
			id := strconv.Itoa(line) + "/" + strconv.Itoa(k)
			f.Units = append(f.Units, footprint.Unit{ID: id, Kind: footprint.GranBranchCount, Line: line, Arm: k + 1, Of: h.Total})
			if k < h.Covered {
				f.Taken = append(f.Taken, id)
			}
		}
	}
	sort.Strings(f.Taken)
	return f
}

func sortedKeys(m map[int]coverage.Hits) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Ints(out)
	return out
}

func keys(m map[int]bool) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Ints(out)
	return out
}
