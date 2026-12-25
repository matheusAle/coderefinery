package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/selfupdate"
)

func runCapture(args []string, version string) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	code = run(args, selfupdate.Binary{Version: version, Build: selfupdate.Release}, &out, &errb)
	return code, out.String(), errb.String()
}

func TestVersionFlagPrintsTheVersionOnStdout(t *testing.T) {
	for _, arg := range []string{"--version", "version"} {
		code, stdout, stderr := runCapture([]string{arg}, "v1.2.3")
		if code != 0 || stdout != "coderefinery v1.2.3\n" || stderr != "" {
			t.Fatalf("%s: got code=%d stdout=%q stderr=%q", arg, code, stdout, stderr)
		}
	}
}

func TestHelpMentionsVersionAndNoArgsIsAUsageError(t *testing.T) {
	code, stdout, _ := runCapture([]string{"--help"}, "v1")
	if code != 0 || stdout != usage || !strings.Contains(stdout, `Run "coderefinery --version" to print the version.`) {
		t.Fatalf("help: code=%d stdout=%q", code, stdout)
	}
	code, stdout, stderr := runCapture(nil, "v1")
	if code != 1 || stdout != "" || stderr != usage {
		t.Fatalf("no args: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestUnknownCommandNamesItAndExits1(t *testing.T) {
	for _, cmd := range []string{"--versions", "crap", "dry", "mutate", "test", "tests", "react", "diff"} {
		code, stdout, stderr := runCapture([]string{cmd}, "v1")
		if code != 1 || stdout != "" || stderr != "coderefinery: unknown command \""+cmd+"\"\n\n"+usage {
			t.Fatalf("%s: got code=%d stdout=%q stderr=%q", cmd, code, stdout, stderr)
		}
	}
}

// diff is gone (measure --base REF --gate replaced it, design-monorepo
// §13.1): no alias, whatever its old flags.
func TestDiffIsAnUnknownCommandWithItsOldFlags(t *testing.T) {
	for _, args := range [][]string{{"diff", "--base", "main"}, {"diff", "--base-bundle", "base.db.gz", "--no-measure"}, {"diff", "--help"}} {
		code, stdout, stderr := runCapture(args, "v1")
		if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "coderefinery: unknown command \"diff\"\n") {
			t.Errorf("%v: got code=%d stdout=%q stderr=%q", args, code, stdout, stderr)
		}
	}
}

func TestIdentifyPrefersStampThenGoInstallThenDevel(t *testing.T) {
	goInstalled := &debug.BuildInfo{Main: debug.Module{Version: "v0.4.0", Sum: "h1:abc="}}
	checkout := &debug.BuildInfo{Main: debug.Module{Version: "v0.0.0-20261105145933-cf1fb6a9d8ea+dirty"}}
	cases := []struct {
		name    string
		stamped string
		info    *debug.BuildInfo
		want    selfupdate.Binary
	}{
		{"release stamp wins", "v9.9.9", goInstalled, selfupdate.Binary{Version: "v9.9.9", Build: selfupdate.Release}},
		{"module from the module cache", "", goInstalled, selfupdate.Binary{Version: "v0.4.0", Build: selfupdate.GoInstall}},
		{"go build in a checkout", "", checkout, selfupdate.Binary{Version: "v0.0.0-20261105145933-cf1fb6a9d8ea+dirty", Build: selfupdate.Dev}},
		{"(devel)", "", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, selfupdate.Binary{Version: "(devel)", Build: selfupdate.Dev}},
		{"no version", "", &debug.BuildInfo{}, selfupdate.Binary{Version: "(devel)", Build: selfupdate.Dev}},
		{"no build info", "", nil, selfupdate.Binary{Version: "(devel)", Build: selfupdate.Dev}},
	}
	for _, c := range cases {
		if got := identify(c.stamped, c.info); got != c.want {
			t.Errorf("%s: identify = %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestUpdateIsDispatchedAndListed(t *testing.T) {
	code, stdout, stderr := runCapture([]string{"update", "--help"}, "v1.0.0")
	if code != 0 || stdout != selfupdate.Help || stderr != "" {
		t.Fatalf("update --help: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(usage, "\n  update   ") {
		t.Errorf("usage does not list update:\n%s", usage)
	}
	code, stdout, stderr = runCapture([]string{"update", "--nope"}, "v1.0.0")
	if code != 1 || stdout != "" || stderr != "Unknown option: --nope\n\n"+selfupdate.Help {
		t.Fatalf("update --nope: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

// Smoke: the release recipe's -ldflags stamp reaches `coderefinery --version`.
func TestReleaseLdflagsStampTheBinary(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary")
	}
	bin := filepath.Join(t.TempDir(), "coderefinery")
	build := exec.Command("go", "build", "-trimpath", "-ldflags", "-s -w -X main.version=v7.8.9", "-o", bin, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	out, err := exec.Command(bin, "--version").Output()
	if err != nil || string(out) != "coderefinery v7.8.9\n" {
		t.Fatalf("got %q, %v", out, err)
	}
}

// The usage lists exactly the commands of the new surface, and each one's
// --help is its own.
func TestUsageListsTheCommandsAndEachHelpIsDispatched(t *testing.T) {
	var listed []string
	for _, line := range strings.Split(usage, "\n") {
		if f := strings.Fields(line); strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") && len(f) > 1 {
			listed = append(listed, f[0])
		}
	}
	if want := []string{"measure", "assay", "refine", "stats", "history", "decide", "store", "export", "update", "version"}; !reflect.DeepEqual(listed, want) {
		t.Fatalf("usage lists %v, want %v:\n%s", listed, want, usage)
	}
	for _, cmd := range []string{"measure", "assay", "refine", "stats", "history", "decide", "store", "export"} {
		code, stdout, _ := runCapture([]string{cmd, "--help"}, "v1")
		if code != 0 || !strings.HasPrefix(stdout, "Usage: coderefinery "+cmd+" ") {
			t.Errorf("%s --help: code=%d stdout=%q", cmd, code, stdout[:min(60, len(stdout))])
		}
	}
}

func TestGoExecIsAHiddenCommand(t *testing.T) {
	code, stdout, stderr := runCapture([]string{"__go-exec", "only-one-arg"}, "v1")
	if code != 2 || stdout != "" || !strings.HasPrefix(stderr, "usage: coderefinery __go-exec <tests dir> <module dir> <test binary>") {
		t.Errorf("exit %d stdout %q stderr %q", code, stdout, stderr)
	}
	if _, help, _ := runCapture([]string{"--help"}, "v1"); strings.Contains(help, "go-exec") {
		t.Error("__go-exec is not in the usage")
	}
}

// The help speaks of the CLI as it is: calls of (project, suite), no
// modules. The global flags name --store, the exit text says what a failed
// call leaves stored, and no command's help says "module".
func TestHelpSpeaksOfCallsNotModules(t *testing.T) {
	_, top, _ := runCapture([]string{"--help"}, "v1")
	if !strings.Contains(top, "  measure  run one suite of one project, a call (--project DIR --suite NAME -- <command>),") ||
		!strings.Contains(top, "Global flags: --root PATH  --config FILE  --store PATH  --set KEY=VALUE\n              --json  --verbose  --quiet\n") {
		t.Fatalf("top-level help:\n%s", top)
	}
	_, measure, _ := runCapture([]string{"measure", "--help"}, "v1")
	if !strings.Contains(measure, "  --store PATH       the store every command reads and writes") ||
		!strings.Contains(measure, "the layers the\ncall measured and the other suites are still stored") {
		t.Fatalf("measure --help: global flags and exit text:\n%s", measure)
	}
	for _, cmd := range []string{"", "measure", "assay", "refine", "history", "decide", "store", "export", "update"} {
		args := []string{"--help"}
		if cmd != "" {
			args = []string{cmd, "--help"}
		}
		_, help, _ := runCapture(args, "v1")
		if strings.Contains(strings.ToLower(help), "module") {
			t.Errorf("%q --help says module:\n%s", cmd, help)
		}
	}
}
