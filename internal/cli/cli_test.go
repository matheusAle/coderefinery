package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/report"
	"github.com/matheusAle/coderefinery/internal/testutil"
)

func TestHandlesOnlyNewCommandsAfterGlobalFlags(t *testing.T) {
	cases := map[string]bool{
		"measure":                     true,
		"--json measure --per-test":   true,
		"--root /x --set a=b measure": true,
		"--root=/x measure":           true,
		"crap --root .":               false,
		"--version":                   false,
		"--root /x crap":              false,
		"":                            false,
		"--per-test measure":          false, // a command flag before the command is not a global
	}
	for line, want := range cases {
		if got := Handles(strings.Fields(line)); got != want {
			t.Errorf("Handles(%q) = %v, want %v", line, got, want)
		}
	}
}

func TestParseTakesGlobalsAnywhereAndCommandFlagsAfterTheCommand(t *testing.T) {
	g, cmd, flags, sets, pos, help, err := parse(strings.Fields(
		"--json measure --set a.b=1 src --mutants --repeat 3 --root=/r --set c=2 --lines=4,5 -- --not-a-flag"))
	if err != nil || cmd == nil || cmd.name != "measure" || help {
		t.Fatalf("parse: %v %v", cmd, err)
	}
	if !g.JSON || g.Root != "/r" || g.Verbose || g.ConfigGiven {
		t.Fatalf("globals = %+v", g)
	}
	if want := map[string]string{"mutants": "changed", "repeat": "3", "lines": "4,5"}; !reflect.DeepEqual(flags, want) {
		t.Fatalf("flags = %v", flags)
	}
	if !reflect.DeepEqual(sets, []string{"a.b=1", "c=2"}) || !reflect.DeepEqual(pos, []string{"src", "--not-a-flag"}) {
		t.Fatalf("sets %v pos %v", sets, pos)
	}
	for line, want := range map[string]string{
		"measure --json=1":          "--json takes no value",
		"measure --repeat":          "--repeat needs a value",
		"measure -x":                "unknown flag -x",
		"measure --verbose --quiet": "--verbose and --quiet exclude each other",
		"nope":                      `unknown command "nope"`,
	} {
		if _, _, _, _, _, _, err := parse(strings.Fields(line)); err == nil || err.Error() != want {
			t.Errorf("parse(%q) = %v, want %q", line, err, want)
		}
	}
}

func TestMainExitCodesAndHelp(t *testing.T) {
	root := t.TempDir()
	run := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := Main(args, Env{Version: "v1", Getwd: func() (string, error) { return root, nil }}, &out, &errb)
		return code, out.String(), errb.String()
	}
	code, stdout, _ := run("measure", "--help")
	if code != report.ExitOK || !strings.HasPrefix(stdout, "Usage: coderefinery measure") || !strings.Contains(stdout, "Global flags:") ||
		!strings.Contains(stdout, "4 a layer gate.require lists is missing") {
		t.Fatalf("help: %d %q", code, stdout)
	}
	code, stdout, stderr := run("--root", filepath.Join(root, "absent"), "measure")
	if code != report.ExitError || stdout != "" || !strings.Contains(stderr, "is not a directory") {
		t.Fatalf("bad root: %d %q", code, stderr)
	}
	testutil.WriteFile(t, filepath.Join(root, ".coderefinery", "config.json"), `{"thresholds":{"crap":"x"}}`)
	code, _, stderr = run("measure", "--plan")
	if code != report.ExitError || !strings.HasSuffix(stderr, "config.json: thresholds.crap: want a number, got string\n") {
		t.Fatalf("bad config: %d %q", code, stderr)
	}
	if err := os.Remove(filepath.Join(root, ".coderefinery", "config.json")); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, filepath.Join(root, "x.py"), "X = 1\n")
	code, stdout, stderr = run("measure", "--plan", "--json", "--test-command", "true")
	if code != report.ExitOK || !strings.Contains(stdout, `"command": "measure --plan"`) || !strings.Contains(stdout, `"action": "would run"`) {
		t.Fatalf("plan json: %d %q %q", code, stdout, stderr)
	}
}

func TestUnignoredStoreWarnsInGitOnly(t *testing.T) {
	root := t.TempDir()
	var buf bytes.Buffer
	warnUnignored(root, &buf)
	if buf.Len() != 0 {
		t.Fatalf("outside git: %q", buf.String())
	}
	testutil.InitRepo(t, root)
	warnUnignored(root, &buf)
	if buf.String() != gitignoreBlock {
		t.Fatalf("unignored: %q", buf.String())
	}
	buf.Reset()
	testutil.WriteFile(t, filepath.Join(root, ".gitignore"), "/.coderefinery/*\n")
	warnUnignored(root, &buf)
	if buf.Len() != 0 {
		t.Fatalf("ignored: %q", buf.String())
	}
}
