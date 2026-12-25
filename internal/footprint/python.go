package footprint

// The Python collector (docs/research/coverage-python.md §7): one pytest-cov
// run with --cov-context=test under COVERAGE_CORE=ctrace plus the embedded
// plugin for direct targets, then `coverage json` (the branch universe) and
// the embedded helper (per-test lines and arcs from the .coverage SQLite, or
// the CoverageData API). BuildPython turns their output into the standard
// file, falling back to line footprints (docs/design-footprints.md §6, tiers)
// when the per-test arcs cannot be read or the report has no branch arcs.

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
)

//go:embed python/coderefinery_targets.py python/coderefinery_footprints.py
var pythonAssets embed.FS

// PythonPlugin is the module name pytest loads with -p.
const PythonPlugin = "coderefinery_targets"

// PythonHelperPlugin is the helper's module name: a wrapped pytest run
// (internal/measure wrap_python.go) loads it with -p too, and once pytest
// has run it writes PythonContextsEnv's file from the data file
// $COVERAGE_FILE, as `<py> -I <Helper>` does after a plan's run.
const PythonHelperPlugin = "coderefinery_footprints"

// PythonContextsEnv names the helper plugin's output (PythonFiles.Contexts).
const PythonContextsEnv = "CODEREFINERY_CONTEXTS"

// PythonFiles are the collector's files under a module's output dir.
type PythonFiles struct {
	Dir      string // the plugin and the helper (put on PYTHONPATH for the run)
	Helper   string // run as `<py> -I <Helper> <data file> <module dir> <Contexts>`
	Targets  string // the plugin writes targets-<pid>.json here
	Contexts string // the helper's output
}

// PythonFilesAt lays the plugins and the helper out under dir and their
// outputs (targets, the helper's contexts) under cov (a wrapped command's
// coverage dir, design-monorepo §5.2).
func PythonFilesAt(dir, cov string) PythonFiles {
	return PythonFiles{Dir: dir, Helper: filepath.Join(dir, PythonHelperPlugin+".py"),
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
// contexts), the plugin's output dir and its import path before
// pythonPath, the run's PYTHONPATH otherwise.
func (f PythonFiles) Env(pythonPath string) []string {
	return []string{"COVERAGE_CORE=ctrace", "CODEREFINERY_TARGETS_DIR=" + f.Targets, PythonPath(f.Dir, pythonPath)}
}

// PythonPath is the PYTHONPATH assignment that puts dir (measure's pytest
// plugins) before old, the run's PYTHONPATH otherwise ("" when unset).
func PythonPath(dir, old string) string {
	if old != "" {
		dir += string(os.PathListSeparator) + old
	}
	return "PYTHONPATH=" + dir
}

type coveragePyReport struct {
	Meta struct {
		Version        string `json:"version"`
		BranchCoverage bool   `json:"branch_coverage"`
	} `json:"meta"`
	Files map[string]struct {
		ExecutedLines    []int               `json:"executed_lines"`
		MissingLines     []int               `json:"missing_lines"`
		ExecutedBranches *[][2]int           `json:"executed_branches"` // nil before coverage.py 6.5
		MissingBranches  *[][2]int           `json:"missing_branches"`
		Contexts         map[string][]string `json:"contexts"` // --show-contexts: line -> context labels
	} `json:"files"`
}

// hasArcs is whether the report lists branch arcs: it was measured with
// --branch by a coverage.py that writes them per file (6.5+).
func (r *coveragePyReport) hasArcs() bool {
	if !r.Meta.BranchCoverage {
		return false
	}
	for _, rec := range r.Files {
		if rec.ExecutedBranches == nil || rec.MissingBranches == nil {
			return false
		}
	}
	return true
}

// contextLines is the per-test lines of the report's per-line contexts
// (`coverage json --show-contexts`), in the helper's shape without arcs:
// phases merged per node id, the import-time context "" dropped.
func (r *coveragePyReport) contextLines() map[string]map[string]helperFileContext {
	seen := map[string]map[string]map[int]bool{} // line -> whether the test's body (not a fixture) ran it
	for path, rec := range r.Files {
		for key, labels := range rec.Contexts {
			line, err := strconv.Atoi(key)
			if err != nil {
				continue
			}
			for _, label := range labels {
				test := pythonNodeID(label)
				if test == "" {
					continue
				}
				if seen[test] == nil {
					seen[test] = map[string]map[int]bool{}
				}
				if seen[test][path] == nil {
					seen[test][path] = map[int]bool{}
				}
				seen[test][path][line] = seen[test][path][line] || !pythonSetupPhase(label)
			}
		}
	}
	out := map[string]map[string]helperFileContext{}
	for test, files := range seen {
		out[test] = map[string]helperFileContext{}
		for path, lines := range files {
			ctx := helperFileContext{Arcs: [][2]int{}}
			for l, body := range lines {
				ctx.Lines = append(ctx.Lines, l)
				if !body {
					ctx.SetupLines = append(ctx.SetupLines, l)
				}
			}
			sort.Ints(ctx.Lines)
			sort.Ints(ctx.SetupLines)
			out[test][path] = ctx
		}
	}
	return out
}

// pythonNodeID is the pytest node id of a pytest-cov context label.
func pythonNodeID(label string) string {
	for _, phase := range []string{"|setup", "|run", "|teardown"} {
		if strings.HasSuffix(label, phase) {
			return strings.TrimSuffix(label, phase)
		}
	}
	return label
}

// pythonSetupPhase is whether a context label is a fixture phase (setup
// or teardown) rather than the test's own body.
func pythonSetupPhase(label string) bool {
	return strings.HasSuffix(label, "|setup") || strings.HasSuffix(label, "|teardown")
}

type helperOutput struct {
	Helper int                                     `json:"helper"`
	Reader string                                  `json:"reader"` // sqlite, api, or none when neither could read the arcs
	Error  string                                  `json:"error"`  // reader none: why
	Tests  map[string]map[string]helperFileContext `json:"tests"`
}

// PythonNoContexts is why a module gets no footprints at all: its coverage
// data has no per-test contexts (pytest-cov missing, or too old a coverage.py
// or pytest-cov for --cov-context).
func PythonNoContexts(py string) error {
	return fmt.Errorf("no per-test contexts (they need coverage.py 5+ and pytest-cov 2.8+): run %s -m pip install -U coverage pytest-cov", py)
}

// pythonTests is each test's lines and arcs: the helper's when it read
// them, else the report's per-line contexts (why says what failed, "" on
// the helper's output).
func pythonTests(report *coveragePyReport, f PythonFiles, py string) (tests map[string]map[string]helperFileContext, why string, err error) {
	var helper helperOutput
	switch err := readJSON(f.Contexts, &helper); {
	case os.IsNotExist(err):
		why = "the helper wrote no " + filepath.Base(f.Contexts)
	case err != nil:
		return nil, "", err
	case helper.Helper != 1:
		return nil, "", fmt.Errorf("%s: helper format %d, want 1", f.Contexts, helper.Helper)
	case helper.Reader == "none":
		why = helper.Error
	default:
		return helper.Tests, "", nil
	}
	tests = report.contextLines()
	if len(tests) == 0 {
		return nil, "", PythonNoContexts(py)
	}
	return tests, why, nil
}

type helperFileContext struct {
	Lines []int    `json:"lines"`
	Arcs  [][2]int `json:"arcs"`
	// SetupLines and SetupArcs are the lines and arcs only a setup or
	// teardown phase (fixtures) executed, never the test's own body.
	SetupLines []int    `json:"setup_lines"`
	SetupArcs  [][2]int `json:"setup_arcs"`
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
// repo-relative. Granularity "line" (no units, Doc.Note says why) when the
// helper read no arcs (the report's per-line contexts give the lines) or the
// report lists no branch arcs; PythonNoContexts(py) when no test context
// exists at all.
func BuildPython(root, moduleDir, coverageJSON, py string, f PythonFiles) (*Doc, error) {
	var report coveragePyReport
	if err := readJSON(coverageJSON, &report); err != nil {
		return nil, err
	}
	tests, why, err := pythonTests(&report, f, py)
	if err != nil {
		return nil, err
	}
	gran, note := GranBranch, ""
	switch {
	case why != "":
		gran, note = GranLine, "line footprints only, no branch arms: the per-test arcs are unreadable ("+why+"), the lines come from coverage json --show-contexts"
	case !report.hasArcs():
		gran, note = GranLine, "line footprints only, no branch arms: coverage.py "+report.Meta.Version+"'s JSON report lists no branch arcs (6.5+ does): run "+py+" -m pip install -U coverage pytest-cov"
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
	// repoPath is a report or helper key as a repo-relative path: coverage.py
	// keys files below the run's directory relative to it and the rest by
	// absolute path, the helper's are relative to the run's directory
	// (../core/src/x.py); a file outside the repo is not the repo's.
	repoPath := func(key string) (string, bool) {
		abs := key
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(dirAbs, filepath.FromSlash(key))
		}
		rel, ok := discover.RelativeTo(discover.Resolve(abs), rootAbs)
		return rel, ok && rel != "."
	}
	doc := &Doc{Format: Format, Language: "python", Module: module, Tool: "coverage.py " + report.Meta.Version + " (pytest-cov contexts)",
		Granularity: gran, Targets: TargetFunction, Files: map[string]*File{}, Tests: map[string]*Test{}, Note: note}
	lines, arcs := map[string]map[int]bool{}, map[string]map[string]bool{}
	for path, rec := range report.Files {
		rel, ok := repoPath(path)
		if !ok || discover.IsTestFile(rel) {
			continue
		}
		file := &File{Lines: append(append([]int(nil), rec.ExecutedLines...), rec.MissingLines...)}
		lines[rel], arcs[rel] = map[int]bool{}, map[string]bool{}
		for _, l := range file.Lines {
			lines[rel][l] = true
		}
		for _, list := range []*[][2]int{rec.ExecutedBranches, rec.MissingBranches} {
			if gran != GranBranch || list == nil {
				continue // line footprints: no arc is claimed
			}
			for _, a := range *list {
				id := arcID(a[0], a[1])
				if !arcs[rel][id] {
					arcs[rel][id] = true
					file.Units = append(file.Units, Unit{ID: id, Kind: "arc", Line: a[0], To: a[1]})
				}
			}
		}
		doc.Files[rel] = file
	}
	for nodeID, files := range tests {
		t := &Test{Covered: map[string]*Covered{}}
		for path, ctx := range files {
			rel, ok := repoPath(path)
			if !ok || doc.Files[rel] == nil {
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
			for _, l := range ctx.SetupLines {
				if lines[rel][l] {
					c.SetupLines = append(c.SetupLines, l)
				}
			}
			for _, a := range ctx.SetupArcs {
				if id := arcID(a[0], a[1]); arcs[rel][id] {
					c.SetupUnits = append(c.SetupUnits, id)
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
			rel, ok := repoPath(call.file)
			if !ok || doc.Files[rel] == nil {
				continue // outside the repo, a test file, or not measured
			}
			target := Target{File: rel, Line: call.line, Name: call.name}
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
