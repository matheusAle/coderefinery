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

func goModuleDir(t *testing.T) (string, module) {
	root := discover.Resolve(t.TempDir())
	write(t, filepath.Join(root, "go.mod"), "module example.com/m\n\ngo 1.22\n", 0o666)
	src := write(t, filepath.Join(root, "a", "a.go"), "package a\n", 0o666)
	return root, module{language: "go", dir: root, files: []string{src}}
}

func TestGoFootprintsRunEachTestThroughTheWrapper(t *testing.T) {
	root, m := goModuleDir(t)
	p := preparedPlan(t, root, m, Options{Footprints: true})
	if p.hint != "" || p.footprints == nil || len(p.steps) != 1 {
		t.Fatalf("plan: hint %q, %d steps", p.hint, len(p.steps))
	}
	files := footprint.NewGoFiles(p.out)
	profile := filepath.Join(p.covDir(), "coverage.out")
	want := []string{"go", "test", "-json", "-count=1", "-covermode=count", "-coverprofile=" + profile, "-coverpkg=./...", "-exec", files.Exec, "./..."}
	if !reflect.DeepEqual(p.steps[0].argv, want) || p.steps[0].goJSON != p.results {
		t.Errorf("argv: %v", p.steps[0].argv)
	}
	exe, _ := os.Executable()
	script, err := os.ReadFile(files.Exec)
	if err != nil || !strings.Contains(string(script), "exec '"+exe+"' test --go-exec '"+files.Tests+"' '"+root+"' \"$@\"") {
		t.Errorf("the wrapper is written under .metrics and calls this binary back: %v\n%s", err, script)
	}
	if !strings.HasPrefix(files.Exec, filepath.Join(root, ".metrics", "tests", "go")+string(filepath.Separator)) {
		t.Errorf("wrapper path %s", files.Exec)
	}
	if !reflect.DeepEqual(p.cleanup, append([]string{profile}, files.Stale()...)) {
		t.Errorf("cleanup: %v", p.cleanup)
	}
	// smoke: without the flag the plan is today's
	plain := preparedPlan(t, root, m, Options{})
	if !reflect.DeepEqual(plain.steps[0].argv, []string{"go", "test", "-json", "-count=1", "-covermode=count", "-coverprofile=" + profile, "./..."}) ||
		plain.footprints != nil || !reflect.DeepEqual(plain.cleanup, []string{profile}) {
		t.Errorf("plain plan changed: %+v", plain.steps)
	}
}

func TestGoExecIsAHiddenModeOfTest(t *testing.T) {
	code, stdout, stderr := runTest(t, footprint.GoExecFlag, "only-one-arg")
	if code != 2 || stdout != "" || !strings.HasPrefix(stderr, "usage: coderefinery test --go-exec <tests dir> <module dir> <test binary>") {
		t.Errorf("exit %d stdout %q stderr %q", code, stdout, stderr)
	}
	if strings.Contains(Help, "--go-exec") {
		t.Error("--go-exec is not in the help")
	}
}
