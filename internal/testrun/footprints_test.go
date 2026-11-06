package testrun

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
)

func TestFootprintsFlagAndItsConflicts(t *testing.T) {
	if o := ParseArgs([]string{"--footprints"}); !o.Footprints || o.ExitCode != 0 {
		t.Fatalf("%+v", o)
	}
	for msg, args := range map[string][]string{
		"--no-coverage cannot be combined with --footprints":  {"--footprints", "--no-coverage"},
		"--test-command cannot be combined with --footprints": {"--test-command", "make t", "--footprints"},
	} {
		if o := ParseArgs(args); o.ExitCode != 1 || o.Message != msg+"\n\n"+Help {
			t.Errorf("%v: %q", args, o.Message[:min(60, len(o.Message))])
		}
	}
}

// pythonModule is a project whose .venv python imports everything except
// the modules named in missing.
func pythonModule(t *testing.T, missing ...string) (string, module) {
	root := discover.Resolve(t.TempDir())
	body := "#!/bin/sh\n"
	for _, m := range missing {
		body += "case \"$2\" in *" + m + "*) exit 1;; esac\n"
	}
	write(t, filepath.Join(root, ".venv", "bin", "python"), body+"exit 0\n", 0o755)
	write(t, filepath.Join(root, "pyproject.toml"), "[tool.pytest.ini_options]\n", 0o666)
	src := write(t, filepath.Join(root, "app", "a.py"), "x = 1\n", 0o666)
	return root, module{language: "python", dir: root, files: []string{src}}
}

func TestPythonFootprintsAddThePluginTheTracerAndTheHelper(t *testing.T) {
	root, m := pythonModule(t)
	p := buildPlan(root, m, Options{Footprints: true})
	if p.hint != "" || p.footprints == nil || len(p.steps) != 4 {
		t.Fatalf("plan: hint %q, %d steps", p.hint, len(p.steps))
	}
	run, helper := p.steps[0], p.steps[3]
	if !strings.HasSuffix(strings.Join(run.argv, " "), "--maxfail=0 -p coderefinery_targets") || !strings.Contains(strings.Join(run.argv, " "), "--cov-context=test") {
		t.Errorf("pytest argv: %v", run.argv)
	}
	files := footprint.NewPythonFiles(p.out)
	wantEnv := append([]string{"COVERAGE_FILE=" + filepath.Join(p.covDir(), ".coverage")}, files.Env()...)
	if !reflect.DeepEqual(run.env, wantEnv) {
		t.Errorf("env: %v", run.env)
	}
	if !reflect.DeepEqual(helper.argv, []string{filepath.Join(root, ".venv", "bin", "python"), "-I", files.Helper,
		filepath.Join(p.covDir(), ".coverage"), root, files.Contexts}) || !helper.optional {
		t.Errorf("helper step: %+v", helper)
	}
	if !discover.IsFile(filepath.Join(files.Dir, footprint.PythonPlugin+".py")) || !discover.IsFile(files.Helper) {
		t.Error("the collector is written under .metrics, never into the project")
	}
	// smoke: without the flag the plan is today's
	plain := buildPlan(root, m, Options{})
	if len(plain.steps) != 3 || plain.footprints != nil || strings.Contains(strings.Join(plain.steps[0].argv, " "), "coderefinery_targets") {
		t.Errorf("plain plan changed: %+v", plain.steps)
	}
}

func TestPythonFootprintsNeedPytestCov(t *testing.T) {
	root, _ := pythonModule(t, "pytest_cov")
	code, _, stderr := runTest(t, "--root", root, "--footprints")
	py := filepath.Join(root, ".venv", "bin", "python")
	if code != 1 || stderr != "per-test footprints need pytest-cov for "+py+": run "+py+" -m pip install pytest-cov\n" {
		t.Fatalf("exit %d %q", code, stderr)
	}
}

func TestRunsEDNCarriesFootprintsOnlyWhenRecorded(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	rec := RunRecord{Language: "python", Module: ".", Tool: "pytest", Results: "r.xml", Coverage: "c.json", Footprints: ".metrics/tests/python/footprints.json", Granularity: "branch"}
	text := RenderRuns([]RunRecord{rec, {Language: "go", Module: "."}})
	if !strings.Contains(text, ` :coverage "c.json" :footprints ".metrics/tests/python/footprints.json" :granularity`) ||
		strings.Count(text, ":footprints") != 1 {
		t.Fatalf("rendered:\n%s", text)
	}
	write(t, filepath.Join(root, ".metrics", "tests", "runs.edn"), text, 0o666)
	got, err := ReadRuns(root)
	if err != nil || got[0].Footprints != rec.Footprints || got[1].Footprints != "" {
		t.Fatalf("read back %+v %v", got, err)
	}
	if summaryLine(rec) != "python .: pytest 0 passed, 0 failed, 0 skipped (branch coverage, footprints)" {
		t.Errorf("summary: %s", summaryLine(rec))
	}
}

func TestNoCollectorIsOneLineAndNoFile(t *testing.T) {
	var stderr strings.Builder
	p := &plan{module: module{language: "go"}, out: t.TempDir()}
	rec := RunRecord{Module: ".", Results: "r.json"}
	if doc := footprints(t.TempDir(), p, &rec, &stderr); doc != nil || rec.Footprints != "" ||
		stderr.String() != "go .: no per-test footprints for go yet\n" {
		t.Errorf("doc %v rec %+v stderr %q", doc, rec, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(p.out, footprint.FileName)); !os.IsNotExist(err) {
		t.Error("no footprints.json")
	}
}
