package footprint

// The Python collector (docs/research/coverage-python.md §7): one pytest-cov
// run with --cov-context=test under COVERAGE_CORE=ctrace plus the embedded
// plugin for direct targets, then `coverage json` (the branch universe) and
// the embedded helper (per-test lines and arcs from the .coverage SQLite).
// BuildPython turns their output into the standard file.

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/matheusAle/coderefinery/internal/discover"
)

//go:embed python/coderefinery_targets.py python/coderefinery_footprints.py
var pythonAssets embed.FS

// PythonPlugin is the module name pytest loads with -p.
const PythonPlugin = "coderefinery_targets"

// PythonFiles are the collector's files under a module's output dir.
type PythonFiles struct {
	Dir      string // the plugin and the helper (put on PYTHONPATH for the run)
	Helper   string // run as `<py> -I <Helper> <data file> <module dir> <Contexts>`
	Targets  string // the plugin writes targets-<pid>.json here
	Contexts string // the helper's output
}

// NewPythonFiles lays the files out under out (.metrics/tests/python[/<slug>]).
func NewPythonFiles(out string) PythonFiles {
	dir := filepath.Join(out, "footprints")
	cov := filepath.Join(out, "coverage")
	return PythonFiles{Dir: dir, Helper: filepath.Join(dir, "coderefinery_footprints.py"),
		Targets: filepath.Join(cov, "targets"), Contexts: filepath.Join(cov, "contexts.json")}
}

// Install writes the embedded plugin and helper.
func (f PythonFiles) Install() error {
	if err := os.MkdirAll(f.Dir, 0o777); err != nil {
		return err
	}
	for _, name := range []string{"coderefinery_targets.py", "coderefinery_footprints.py"} {
		data, err := pythonAssets.ReadFile("python/" + name)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(f.Dir, name), data, 0o666); err != nil {
			return err
		}
	}
	return nil
}

// Env is the run's extra environment: the C tracer (sys.monitoring drops
// contexts), the plugin's output dir and its import path.
func (f PythonFiles) Env() []string {
	path := f.Dir
	if old := os.Getenv("PYTHONPATH"); old != "" {
		path += string(os.PathListSeparator) + old
	}
	return []string{"COVERAGE_CORE=ctrace", "CODEREFINERY_TARGETS_DIR=" + f.Targets, "PYTHONPATH=" + path}
}

// Stale is the collector's previous outputs (globs), removed before a run.
func (f PythonFiles) Stale() []string {
	return []string{f.Contexts, filepath.Join(f.Targets, "targets-*.json")}
}

type coveragePyReport struct {
	Meta struct {
		Version        string `json:"version"`
		BranchCoverage bool   `json:"branch_coverage"`
	} `json:"meta"`
	Files map[string]struct {
		ExecutedLines    []int    `json:"executed_lines"`
		MissingLines     []int    `json:"missing_lines"`
		ExecutedBranches [][2]int `json:"executed_branches"`
		MissingBranches  [][2]int `json:"missing_branches"`
	} `json:"files"`
}

type helperOutput struct {
	Helper int                                     `json:"helper"`
	Tests  map[string]map[string]helperFileContext `json:"tests"`
}

type helperFileContext struct {
	Lines []int    `json:"lines"`
	Arcs  [][2]int `json:"arcs"`
}

func readJSON(path string, v any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("%s: %v", path, err)
	}
	return nil
}

func arcID(from, to int) string { return itoa(from) + ">" + itoa(to) }

// BuildPython is the standard file of one Python module: the universe from
// `coverage json` (executed ∪ missing lines and branches; test files left
// out), each test's lines and arcs intersected with it (raw arcs are never
// interpreted: entry/exit pseudo-arcs and self-arcs are not branches), and
// the plugin's targets inside the universe. Paths and ids are made
// repo-relative.
func BuildPython(root, moduleDir, coverageJSON string, f PythonFiles) (*Doc, error) {
	var report coveragePyReport
	if err := readJSON(coverageJSON, &report); err != nil {
		return nil, err
	}
	var helper helperOutput
	if err := readJSON(f.Contexts, &helper); err != nil {
		return nil, err
	}
	if helper.Helper != 1 {
		return nil, fmt.Errorf("%s: helper format %d, want 1", f.Contexts, helper.Helper)
	}
	rootAbs, dirAbs := discover.Resolve(root), discover.Resolve(moduleDir)
	module, ok := discover.RelativeTo(dirAbs, rootAbs)
	if !ok || module == "" {
		module = "."
	}
	prefix := ""
	if module != "." {
		prefix = module + "/"
	}
	doc := &Doc{Format: Format, Language: "python", Module: module, Tool: "coverage.py " + report.Meta.Version + " (pytest-cov contexts)",
		Granularity: GranBranch, Targets: TargetFunction, Files: map[string]*File{}, Tests: map[string]*Test{}}
	lines, arcs := map[string]map[int]bool{}, map[string]map[string]bool{}
	for path, rec := range report.Files {
		rel := prefix + path
		if discover.IsTestFile(rel) {
			continue
		}
		file := &File{Lines: append(append([]int(nil), rec.ExecutedLines...), rec.MissingLines...)}
		lines[rel], arcs[rel] = map[int]bool{}, map[string]bool{}
		for _, l := range file.Lines {
			lines[rel][l] = true
		}
		for _, list := range [][][2]int{rec.ExecutedBranches, rec.MissingBranches} {
			for _, a := range list {
				id := arcID(a[0], a[1])
				if !arcs[rel][id] {
					arcs[rel][id] = true
					file.Units = append(file.Units, Unit{ID: id, Kind: "arc", Line: a[0], To: a[1]})
				}
			}
		}
		doc.Files[rel] = file
	}
	for nodeID, files := range helper.Tests {
		t := &Test{Covered: map[string]*Covered{}}
		for path, ctx := range files {
			rel := prefix + path
			if doc.Files[rel] == nil {
				continue
			}
			c := &Covered{Lines: []int{}, Units: []string{}}
			for _, l := range ctx.Lines {
				if lines[rel][l] {
					c.Lines = append(c.Lines, l)
				}
			}
			for _, a := range ctx.Arcs {
				if id := arcID(a[0], a[1]); arcs[rel][id] {
					c.Units = append(c.Units, id)
				}
			}
			if len(c.Lines)+len(c.Units) > 0 {
				t.Covered[rel] = c
			}
		}
		t.Targets = []Target{}
		doc.Tests[prefix+nodeID] = t
	}
	targets, err := readTargets(f.Targets)
	if err != nil {
		return nil, err
	}
	for nodeID, calls := range targets {
		t := doc.Tests[prefix+nodeID]
		if t == nil {
			t = &Test{Covered: map[string]*Covered{}, Targets: []Target{}}
			doc.Tests[prefix+nodeID] = t
		}
		seen := map[Target]bool{}
		for _, call := range calls {
			rel, ok := discover.RelativeTo(discover.Resolve(call.file), dirAbs)
			if !ok || doc.Files[prefix+rel] == nil {
				continue // outside the module, a test file, or not measured
			}
			target := Target{File: prefix + rel, Line: call.line, Name: call.name}
			if !seen[target] {
				seen[target] = true
				t.Targets = append(t.Targets, target)
			}
		}
	}
	return doc, nil
}

type call struct {
	file, name string
	line       int
}

// readTargets merges the plugin's targets-<pid>.json files (one per pytest
// process: xdist workers write their own).
func readTargets(dir string) (map[string][]call, error) {
	matches, _ := filepath.Glob(filepath.Join(dir, "targets-*.json"))
	sort.Strings(matches)
	out := map[string][]call{}
	for _, m := range matches {
		var doc map[string][][]any
		if err := readJSON(m, &doc); err != nil {
			return nil, err
		}
		for nodeID, calls := range doc {
			for _, c := range calls {
				if len(c) != 3 {
					continue
				}
				file, _ := c[0].(string)
				line, _ := c[1].(float64)
				name, _ := c[2].(string)
				if file != "" && !strings.HasPrefix(name, "<") { // <lambda>, <genexpr>: not functions crap scores
					out[nodeID] = append(out[nodeID], call{file: file, line: int(line), name: name})
				}
			}
		}
	}
	return out, nil
}
