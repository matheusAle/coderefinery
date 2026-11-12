package measure

// The pytest family of docs/design-monorepo.md §5.2: the user's pytest
// command (behind uv run, poetry run, python -m ... or none) with what the
// Python plan adds to its own default command appended after the user's
// arguments: the JUnit reporter (xunit1, a fail-fast -x cancelled, the
// store not collected), pytest-cov with one --cov per source root of the
// project dir, branch arcs and per-test contexts, and with --per-test the
// direct-target plugin and the footprint helper as pytest plugins. The
// interpreter is the one the user's command runs pytest with: nothing is
// looked up, and the helper runs inside that pytest process (at
// pytest_unconfigure) instead of as a second command.

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/runner"
)

func init() { runner.Register("pytest", wrapPytest) }

// wrapPytest is the pytest WrapFunc. Its outputs, for the loaders:
// inv.Results (JUnit XML, testresult.Load with "pytest");
// inv.CoverageDir/coverage.json (LoadCoveragePy or LoadCoverageDir); with
// level.PerTest the PythonFiles of pytestFiles(inv) for
// footprint.BuildPython (per-test contexts need coverage: PerTest without
// Coverage adds no hook). It writes the plugins it loads under the raw
// dir (the dir of inv.Results) and creates inv.CoverageDir; when that
// fails, pytest fails loading the plugin and the run is failed.
func wrapPytest(inv runner.Invocation, level runner.Level, sel runner.Selection) (argv, env []string) {
	ours := pytestReporter(inv.Results, inv.Root)
	var writes []func() error
	files := pytestFiles(inv)
	onPath := false // measure's plugin dir is on the run's PYTHONPATH
	if level.Coverage {
		ours = append(ours, pytestCov(pytestCovRoots(inv), true)...)
		ours = append(ours, "--cov-report=json:"+filepath.Join(inv.CoverageDir, "coverage.json"))
		env = append(env, "COVERAGE_FILE="+filepath.Join(inv.CoverageDir, ".coverage"))
		writes = append(writes, func() error { return os.MkdirAll(inv.CoverageDir, 0o777) })
		if level.PerTest {
			ours = append(ours, pytestPlugins(footprint.PythonPlugin, footprint.PythonHelperPlugin)...)
			env = append(append(env, files.Env(pytestPythonPath(inv.Runner))...), footprint.PythonContextsEnv+"="+files.Contexts)
			writes, onPath = append(writes, files.Install), true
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
	for _, w := range writes {
		if w() != nil {
			break
		}
	}
	return pytestAppend(inv.Argv, ours), env
}

// pytestFiles is where the wrapped run's footprint collector writes: its
// plugins (and the selection plugin) in footprints/ of the raw dir, the
// targets and the helper's contexts in the coverage dir.
func pytestFiles(inv runner.Invocation) footprint.PythonFiles {
	dir := filepath.Join(filepath.Dir(inv.Results), "footprints")
	return footprint.PythonFiles{Dir: dir, Helper: filepath.Join(dir, footprint.PythonHelperPlugin+".py"),
		Targets: filepath.Join(inv.CoverageDir, "targets"), Contexts: filepath.Join(inv.CoverageDir, "contexts.json")}
}

// pytestCovRoots are the source roots of the project dir's Python files
// (the store left out): one --cov each, as the plan's module roots.
func pytestCovRoots(inv runner.Invocation) []string {
	store := filepath.Join(discover.Resolve(inv.Root), ".coderefinery")
	files := discover.IterFiles([]string{inv.Dir}, func(p string) bool {
		return discover.Suffix(p) == ".py" && !discover.IsRelativeTo(discover.Resolve(p), store)
	})
	return PythonSourceRoots(inv.Dir, files)
}

// pytestPrefix is the repo-relative prefix of canonical ids that pytest's
// node ids lack: the project dir's, pytest's rootdir being the project dir.
func pytestPrefix(inv runner.Invocation) string {
	rel, ok := discover.RelativeTo(discover.Resolve(inv.Dir), discover.Resolve(inv.Root))
	if !ok {
		return ""
	}
	return modulePrefix(rel)
}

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
// own leading PYTHONPATH=... (runner.Invocation.Wrap moves it into the
// environment before measure's, which would replace it), else measure's.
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
