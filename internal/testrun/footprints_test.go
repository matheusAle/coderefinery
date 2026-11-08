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
// the modules named in missing, and prints no version.
func pythonModule(t *testing.T, missing ...string) (string, module) {
	return pythonModuleAt(t, "", "", missing...)
}

// pythonModuleAt is pythonModule whose coverage and pytest-cov probes print
// these versions.
func pythonModuleAt(t *testing.T, coverage, pytestCov string, missing ...string) (string, module) {
	root := discover.Resolve(t.TempDir())
	body := "#!/bin/sh\n"
	for _, m := range missing {
		body += "case \"$2\" in *" + m + "*) exit 1;; esac\n"
	}
	body += "case \"$2\" in *version_info*) echo " + coverage + ";; *pytest-cov*) echo " + pytestCov + ";; esac\n"
	write(t, filepath.Join(root, ".venv", "bin", "python"), body+"exit 0\n", 0o755)
	write(t, filepath.Join(root, "pyproject.toml"), "[tool.pytest.ini_options]\n", 0o666)
	src := write(t, filepath.Join(root, "app", "a.py"), "x = 1\n", 0o666)
	return root, module{language: "python", dir: root, files: []string{src}}
}

func TestPythonFootprintsAddThePluginTheTracerAndTheHelper(t *testing.T) {
	root, m := pythonModule(t)
	p := preparedPlan(t, root, m, Options{Footprints: true})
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
	plain := preparedPlan(t, root, m, Options{})
	if len(plain.steps) != 3 || plain.footprints != nil || strings.Contains(strings.Join(plain.steps[0].argv, " "), "coderefinery_targets") {
		t.Errorf("plain plan changed: %+v", plain.steps)
	}
}

func TestPythonFootprintsWithoutPytestCovRunTheTestsAndNameTheInstall(t *testing.T) {
	root, m := pythonModule(t, "pytest_cov")
	p := preparedPlan(t, root, m, Options{Footprints: true})
	py := filepath.Join(root, ".venv", "bin", "python")
	if p.hint != "" || p.contexts || len(p.steps) != 3 || strings.Join(p.steps[0].argv[:4], " ") != py+" -m coverage run" {
		t.Fatalf("the run goes on without contexts: hint %q, steps %+v", p.hint, p.steps)
	}
	doc, err := p.footprints()
	if doc != nil || err == nil || err.Error() != "no per-test contexts (they need coverage.py 5+ and pytest-cov 2.8+): run "+py+" -m pip install -U coverage pytest-cov" {
		t.Errorf("doc %v err %v", doc, err)
	}
	if discover.Exists(footprint.NewPythonFiles(p.out).Dir) {
		t.Error("no collector is written when it cannot collect")
	}
}

func TestOldCoverageGetsNoContextFlagAndCOVERAGE_FILE(t *testing.T) {
	// coverage.py 4.5 with pytest-cov 2.10: pytest-cov rejects --cov-context, coverage has no --data-file
	root, m := pythonModuleAt(t, "4.5", "2.10.1")
	p := preparedPlan(t, root, m, Options{Footprints: true})
	data := filepath.Join(p.covDir(), ".coverage")
	run := strings.Join(p.steps[0].argv, " ")
	if p.hint != "" || p.contexts || strings.Contains(run, "--cov-context") || !strings.Contains(run, "--cov-branch --cov-report=") {
		t.Fatalf("pytest argv %s", run)
	}
	report := p.steps[1]
	if strings.Contains(strings.Join(report.argv, " "), "--data-file") || !reflect.DeepEqual(report.env, []string{"COVERAGE_FILE=" + data}) || !report.optional {
		t.Errorf("report step %+v", report)
	}
	if _, err := p.footprints(); err == nil || !strings.HasPrefix(err.Error(), "no per-test contexts") {
		t.Errorf("footprints: %v", err)
	}
	// coverage.py 5.5 with pytest-cov 2.12: contexts and the collector, still COVERAGE_FILE for the reports
	root, m = pythonModuleAt(t, "5.5", "2.12.1")
	p = preparedPlan(t, root, m, Options{Footprints: true})
	if !p.contexts || len(p.steps) != 4 || !strings.Contains(strings.Join(p.steps[0].argv, " "), "--cov-context=test") ||
		p.steps[1].env == nil || strings.Contains(strings.Join(p.steps[2].argv, " "), "--data-file") {
		t.Errorf("5.5 plan: %+v", p.steps)
	}
	// pytest-cov 2.7 predates --cov-context even with coverage.py 7
	root, m = pythonModuleAt(t, "7.17", "2.7.1")
	if p = preparedPlan(t, root, m, Options{}); p.contexts || strings.Contains(strings.Join(p.steps[0].argv, " "), "--cov-context") {
		t.Errorf("pytest-cov 2.7 plan: %+v", p.steps[0])
	}
	// coverage.py 6.2 without pytest-cov: `coverage run` reads COVERAGE_FILE too
	root, m = pythonModuleAt(t, "6.2", "", "pytest_cov")
	p = preparedPlan(t, root, m, Options{})
	if strings.Contains(strings.Join(p.steps[0].argv, " "), "--data-file") || len(p.steps[0].env) != 1 {
		t.Errorf("6.2 coverage run: %+v", p.steps[0])
	}
	// smoke: 6.3 and later keep --data-file and no extra env
	root, m = pythonModuleAt(t, "6.3", "4.0.0")
	p = preparedPlan(t, root, m, Options{})
	if got := p.steps[1].argv; got[len(got)-3] != "--data-file="+filepath.Join(p.covDir(), ".coverage") || p.steps[1].env != nil {
		t.Errorf("6.3 report: %+v", p.steps[1])
	}
}

func TestADegradedCollectorSaysSoInOneLineAndWritesItsFile(t *testing.T) {
	var stderr strings.Builder
	p := &plan{module: module{language: "python"}, out: t.TempDir()}
	p.footprints = func() (*footprint.Doc, error) {
		return &footprint.Doc{Language: "python", Granularity: footprint.GranLine, Note: "line footprints only, no branch arms: why"}, nil
	}
	rec := RunRecord{Module: ".", Results: "r.xml"}
	doc := footprints(t.TempDir(), p, &rec, &stderr)
	if doc == nil || rec.Footprints == "" || stderr.String() != "python .: line footprints only, no branch arms: why\n" {
		t.Errorf("doc %v rec %+v stderr %q", doc, rec, stderr.String())
	}
	if raw, _ := os.ReadFile(filepath.Join(p.out, footprint.FileName)); !strings.Contains(string(raw), `"granularity":"line"`) || strings.Contains(string(raw), "why") {
		t.Errorf("the file is written, the note is not: %s", raw)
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

// preparedPlan is buildPlan followed by its setup writes, as execute runs
// them before the steps.
func preparedPlan(t *testing.T, root string, m module, opts Options) *plan {
	t.Helper()
	p := buildPlan(root, m, opts)
	for _, fn := range p.prepare {
		if err := fn(); err != nil {
			t.Fatalf("prepare: %v", err)
		}
	}
	return p
}

// Building a plan only probes: measure --plan prints it without writing.
func TestBuildPlanWritesNothingUntilPrepare(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "calc.go")
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/calc\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	p := buildPlan(root, module{language: "go", dir: root, files: []string{src}}, Options{Footprints: true})
	if _, err := os.Stat(filepath.Join(root, ".metrics")); !os.IsNotExist(err) || len(p.prepare) == 0 {
		t.Fatalf("buildPlan wrote %v (prepare %d)", err, len(p.prepare))
	}
	preparedPlan(t, root, module{language: "go", dir: root, files: []string{src}}, Options{Footprints: true})
	if _, err := os.Stat(filepath.Join(root, ".metrics", "tests", "go", "footprints", "go-exec.sh")); err != nil {
		t.Fatalf("prepare writes the wrapper: %v", err)
	}
}
