package measure

// The pytest family of docs/design-monorepo.md §5.2 (family.go): the
// user's pytest command (behind uv run, poetry run, python -m ... or none)
// with what the Python plan adds to its own default command appended after
// the user's arguments: the JUnit reporter (xunit1, a fail-fast -x
// cancelled, the store not collected), pytest-cov with one --cov per source
// root of the project dir, branch arcs and per-test contexts, and with
// --per-test the direct-target plugin and the footprint helper as pytest
// plugins. The interpreter is the one the user's command runs pytest with:
// the Check probes it (pythonProbe), and the helper runs inside that pytest
// process (at pytest_unconfigure) instead of as a second command.

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// pytestPlan is the pytest family's plan. Its outputs, for the readers:
// inv.Results (JUnit XML, testresult.Load with "pytest");
// inv.CoverageDir/coverage.json (LoadCoveragePy); with level.PerTest the
// PythonFiles of pytestFiles(inv) for footprint.BuildPython (per-test
// contexts need coverage: PerTest without Coverage adds no hook). The
// plugins it loads are written by Prepare under the raw dir.
func pytestPlan(inv runner.Invocation, level Level, sel runner.Selection) *Plan {
	p := &Plan{Tool: "pytest", Results: inv.Results}
	py, versions, probed := pytestProbe(inv)
	if probed {
		p.Toolchain = pythonToolchain(strings.Join(py, " "), versions)
		if _, ok := versions["pytest"]; !ok {
			p.Hint = fmt.Sprintf("pytest is not installed for %s: install it into the interpreter the command runs", strings.Join(py, " "))
			return p
		}
	}
	ours := pytestReporter(inv.Results, inv.Root)
	var env []string
	var writes []func() error
	files := pytestFiles(inv)
	onPath := false // measure's plugin dir is on the run's PYTHONPATH
	coverage, perTest := level.Coverage, level.PerTest && level.Coverage
	if coverage && probed {
		interpreter := strings.Join(py, " ")
		covVersion, hasCoverage := versions["coverage"]
		pluginVersion, hasPlugin := versions["pytest_cov"]
		switch {
		case !hasCoverage:
			p.Hint = fmt.Sprintf("coverage is not installed for %s: install coverage and pytest-cov into the interpreter the command runs, or pass --no-coverage",
				interpreter)
			return p
		case !versionAtLeast(covVersion, 5, 0):
			p.missing(store.Coverage, fmt.Sprintf("coverage.py %s has no `coverage json` (5.0+ does): run %s -m pip install -U coverage pytest-cov",
				covVersion, interpreter))
			if level.PerTest {
				p.missing(store.Footprints, "no footprints: "+footprint.PythonNoContexts(interpreter).Error())
			}
			coverage, perTest = false, false
		case !hasPlugin: // coverage run around pytest, no per-test contexts
			if level.PerTest {
				p.missing(store.Footprints, "no footprints: "+footprint.PythonNoContexts(interpreter).Error())
			}
			pytestCoverageRun(p, inv, py, covVersion, versions, level, sel)
			return p
		case perTest && !versionAtLeast(pluginVersion, 2, 8):
			p.missing(store.Footprints, "no footprints: "+footprint.PythonNoContexts(interpreter).Error())
			perTest = false
		}
	}
	// pytest-cov writes the JSON report from 4.1; before, it writes none and `coverage json` reads the data file
	covJSON := versionAtLeast(versions["pytest_cov"], 4, 1)
	if coverage {
		// --cov-context needs pytest-cov 2.8 (coverage.py 5.0 is checked above); older ones reject it
		ours = append(ours, pytestCov(pytestCovRoots(inv), versionAtLeast(versions["pytest_cov"], 2, 8))...)
		if covJSON {
			ours = append(ours, "--cov-report=json:"+filepath.Join(inv.CoverageDir, "coverage.json"))
		} else {
			ours = append(ours, "--cov-report=")
		}
		env = append(env, "COVERAGE_FILE="+filepath.Join(inv.CoverageDir, ".coverage"))
		report, prefix := filepath.Join(inv.CoverageDir, "coverage.json"), modulePrefix(projectRel(inv))
		p.Coverage = func() (*Coverage, error) { return LoadCoveragePy(report, inv.Root, prefix) }
		if perTest {
			ours = append(ours, pytestPlugins(footprint.PythonPlugin, footprint.PythonHelperPlugin)...)
			env = append(append(env, files.Env(pytestPythonPath(inv.Runner))...), footprint.PythonContextsEnv+"="+files.Contexts)
			writes, onPath = append(writes, files.Install), true
			interpreter := strings.Join(py, " ")
			if interpreter == "" {
				interpreter = "python"
			}
			p.Footprints = func() (*footprint.Doc, error) {
				return footprint.BuildPython(inv.Root, inv.Dir, report, interpreter, files)
			}
		}
	}
	if level.Logs {
		args, logEnv, write, read, note := pytestLogs(inv, files.Dir, versions)
		ours, env, p.LogRecords, p.Note = append(ours, args...), append(env, logEnv...), read, joinNotes(p.Note, note)
		if write != nil {
			writes = append(writes, write)
			if !onPath {
				env, onPath = append(env, footprint.PythonPath(files.Dir, pytestPythonPath(inv.Runner))), true
			}
		}
	}
	if keys, tests := pytestSelection(sel.Tests); len(keys)+len(tests) > 0 {
		args, selEnv, write := pytestSelect(files.Dir, filepath.Dir(inv.Results), pytestPrefix(inv), keys, tests)
		ours = append(ours, args...)
		env = append(env, selEnv...)
		writes = append(writes, write)
		if !onPath {
			env = append(env, footprint.PythonPath(files.Dir, pytestPythonPath(inv.Runner)))
		}
	}
	p.Steps = []Step{{Argv: pytestAppend(inv.Argv, ours), Env: env}}
	if perTest || coverage && !covJSON {
		// pytest-cov's JSON report has no contexts: coverage json
		// --show-contexts replaces it, so the line tier
		// can read each test's lines when the helper cannot read its arcs;
		// before pytest-cov 4.1 it is the only JSON report
		interpreter := py
		if len(interpreter) == 0 {
			interpreter = []string{"python"}
		}
		data, report := filepath.Join(inv.CoverageDir, ".coverage"), filepath.Join(inv.CoverageDir, "coverage.json")
		json := coverageStep(versions["coverage"], data, append(append([]string(nil), interpreter...), "-m", "coverage", "json", "--show-contexts"))
		json.Argv, json.Optional = append(json.Argv, "-o", report), true
		p.Steps = append(p.Steps, json)
	}
	p.Prepare = func() error {
		for _, stale := range []string{inv.Results, filepath.Join(inv.CoverageDir, "coverage.json"), files.Contexts} {
			_ = os.Remove(stale)
		}
		if err := os.MkdirAll(inv.CoverageDir, 0o777); err != nil {
			return err
		}
		for _, w := range writes {
			if err := w(); err != nil {
				return err
			}
		}
		return nil
	}
	return p
}

// pytestCoverageRun is the plan without pytest-cov: pytest run under `coverage run --branch` with
// one --source per source root, the user's pytest arguments and the
// reporter after `-m pytest`, then `coverage json` read back. No per-test
// contexts.
func pytestCoverageRun(p *Plan, inv runner.Invocation, py []string, covVersion string, versions map[string]string, level Level, sel runner.Selection) {
	data := filepath.Join(inv.CoverageDir, ".coverage")
	report := filepath.Join(inv.CoverageDir, "coverage.json")
	run := coverageStep(covVersion, data, append(append([]string(nil), py...), "-m", "coverage", "run", "--branch"))
	if roots := pytestCovRoots(inv); len(roots) > 0 {
		run.Argv = append(run.Argv, "--source="+strings.Join(roots, ","))
	}
	ours := pytestReporter(inv.Results, inv.Root)
	var writes []func() error
	files := pytestFiles(inv)
	onPath := false
	if level.Logs {
		args, logEnv, write, read, note := pytestLogs(inv, files.Dir, versions)
		ours, run.Env, p.LogRecords, p.Note = append(ours, args...), append(run.Env, logEnv...), read, joinNotes(p.Note, note)
		if write != nil {
			writes = append(writes, write)
			run.Env, onPath = append(run.Env, footprint.PythonPath(files.Dir, pytestPythonPath(inv.Runner))), true
		}
	}
	if keys, tests := pytestSelection(sel.Tests); len(keys)+len(tests) > 0 {
		args, selEnv, write := pytestSelect(files.Dir, filepath.Dir(inv.Results), pytestPrefix(inv), keys, tests)
		ours = append(ours, args...)
		run.Env = append(run.Env, selEnv...)
		if !onPath {
			run.Env = append(run.Env, footprint.PythonPath(files.Dir, pytestPythonPath(inv.Runner)))
		}
		writes = append(writes, write)
	}
	run.Argv = append(append(run.Argv, "-m", "pytest"), pytestAppend(pytestArgs(inv.Argv), ours)...)
	json := coverageStep(covVersion, data, append(append([]string(nil), py...), "-m", "coverage", "json", "--show-contexts"))
	json.Argv, json.Optional = append(json.Argv, "-o", report), true
	p.Steps = []Step{run, json}
	prefix := modulePrefix(projectRel(inv))
	p.Coverage = func() (*Coverage, error) { return LoadCoveragePy(report, inv.Root, prefix) }
	p.Prepare = func() error {
		for _, stale := range []string{inv.Results, report, data} {
			_ = os.Remove(stale)
		}
		if err := os.MkdirAll(inv.CoverageDir, 0o777); err != nil {
			return err
		}
		for _, w := range writes {
			if err := w(); err != nil {
				return err
			}
		}
		return nil
	}
}

// pytestArgs are the user's pytest arguments: the words after the pytest
// word (after `-m pytest`, or the pytest script).
func pytestArgs(argv []string) []string {
	for i, a := range argv {
		if base := filepath.Base(a); (base == "pytest" || base == "py.test") && (i == 0 || argv[i-1] == "-m" || !strings.HasPrefix(argv[i-1], "-")) {
			return append([]string(nil), argv[i+1:]...)
		}
	}
	return nil
}

// pytestProbe runs pythonProbe with the interpreter the command runs
// pytest with: `X -m pytest` probes X (behind the same launchers), `uv run`
// and `poetry run` probe their python, a pytest script its shebang's.
// probed is false when it cannot tell (the run then says what is missing).
func pytestProbe(inv runner.Invocation) (py []string, versions map[string]string, probed bool) {
	py = pytestInterpreter(inv)
	if len(py) == 0 {
		return nil, nil, false
	}
	key := inv.Dir + "\x00" + strings.Join(py, "\x00")
	if got, ok := probes.Load(key); ok {
		r := got.(probeResult)
		return py, r.versions, r.ok
	}
	cmd := exec.Command(py[0], append(append([]string(nil), py[1:]...), "-c", pythonProbe)...)
	cmd.Dir = inv.Dir
	cmd.Env = append(os.Environ(), footprint.PythonPath(probePath, pytestPythonPath(inv.Runner)))
	var out bytes.Buffer
	cmd.Stdout = &out
	ok := cmd.Run() == nil
	var v map[string]string
	if ok {
		v, ok = parseProbe(out.Bytes())
	}
	probes.Store(key, probeResult{v, ok})
	return py, v, ok
}

type probeResult struct {
	versions map[string]string
	ok       bool
}

// probes caches pytestProbe per dir and interpreter: a mutation worker
// builds the plan once per mutant.
var probes sync.Map

// pytestInterpreter is the argv that runs the interpreter of the command
// ("-c <probe>" appended), nil when there is none to probe.
func pytestInterpreter(inv runner.Invocation) []string {
	words := inv.Argv
	r := inv.Runner
	launch := strings.Fields(r.Prefix)
	for len(launch) > 0 && strings.Contains(launch[0], "=") { // the assignments are not in inv.Argv
		launch = launch[1:]
	}
	if n := len(launch); n >= 2 && launch[n-1] == "-m" { // [uv run] python -m pytest
		py := append([]string(nil), launch[:n-1]...)
		if n == 2 && strings.ContainsRune(py[0], filepath.Separator) && !filepath.IsAbs(py[0]) {
			py[0] = filepath.Join(inv.Dir, py[0]) // .venv/bin/python: named in full, as the hints print it
		}
		return py
	}
	if len(launch) > 0 { // uv run pytest, poetry run pytest
		return append(append([]string(nil), launch...), "python")
	}
	if len(words) == 0 {
		return nil
	}
	script := words[0]
	if strings.ContainsRune(script, filepath.Separator) && !filepath.IsAbs(script) {
		script = filepath.Join(inv.Dir, script)
	} else if found, err := exec.LookPath(script); err == nil {
		script = found
	}
	return shebang(script)
}

// shebang is the interpreter argv of a script's #! line (nil when none).
func shebang(script string) []string {
	f, err := os.Open(script)
	if err != nil {
		return nil
	}
	defer f.Close()
	head := make([]byte, 256)
	n, _ := f.Read(head)
	line, _, _ := strings.Cut(string(head[:n]), "\n")
	rest, ok := strings.CutPrefix(line, "#!")
	if !ok {
		return nil
	}
	fields := strings.Fields(rest)
	if len(fields) > 1 && filepath.Base(fields[0]) == "env" {
		fields = fields[1:]
	}
	return fields
}

// pytestFiles is where the wrapped run's footprint collector writes: its
// plugins (and the selection plugin) in footprints/ of the raw dir, the
// targets and the helper's contexts in the coverage dir.
func pytestFiles(inv runner.Invocation) footprint.PythonFiles {
	return footprint.PythonFilesAt(filepath.Join(filepath.Dir(inv.Results), "footprints"), inv.CoverageDir)
}

// pytestCovRoots are the --cov roots of the whole repo (design-monorepo
// §5.3): a run in one project must credit the internal packages of the
// others, and coverage.py reports the files of a source dir the run never
// imported (at 0%). See PythonRepoRoots.
func pytestCovRoots(inv runner.Invocation) []string {
	store := filepath.Join(discover.Resolve(inv.Root), ".coderefinery")
	files := discover.IterFiles([]string{inv.Root}, func(p string) bool {
		return discover.Suffix(p) == ".py" && !discover.IsTestFile(p) && !discover.IsRelativeTo(discover.Resolve(p), store)
	})
	return PythonRepoRoots(inv.Root, files)
}

// pytestPrefix is the repo-relative prefix of canonical ids that pytest's
// node ids lack: the project dir's, pytest's rootdir being the project dir.
func pytestPrefix(inv runner.Invocation) string { return modulePrefix(projectRel(inv)) }

// pytestSelection splits selected canonical ids into test ids and whole
// test files (an id without "::").
func pytestSelection(ids []string) (keys, files []string) {
	for _, id := range ids {
		if strings.Contains(id, "::") {
			keys = append(keys, id)
		} else {
			files = append(files, id)
		}
	}
	return keys, files
}

// pytestPythonPath is the PYTHONPATH the user's command runs with: its
// own leading PYTHONPATH=... (familyPlan moves it into the environment
// before measure's, which would replace it), else measure's.
func pytestPythonPath(r runner.Runner) string {
	for _, w := range strings.Fields(r.Prefix) {
		k, v, ok := strings.Cut(w, "=")
		if !ok {
			break // the launchers: assignments only lead
		}
		if k == "PYTHONPATH" {
			return v
		}
	}
	return os.Getenv("PYTHONPATH")
}

// pytestAppend is the user's argv with measure's arguments after them,
// before a "--" that ends pytest's options (after it every word is a
// path).
func pytestAppend(user, ours []string) []string {
	at := len(user)
	for i, a := range user {
		if a == "--" {
			at = i
			break
		}
	}
	out := append(append([]string(nil), user[:at]...), ours...)
	return append(out, user[at:]...)
}
