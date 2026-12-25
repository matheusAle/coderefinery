package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

func eq[T any](t testing.TB, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s\n got %#v\nwant %#v", what, got, want)
	}
}

// mainIn runs Main with root as the working directory.
func mainIn(t *testing.T, root string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Main(args, Env{Version: "v1", Getwd: func() (string, error) { return root, nil }}, &out, &errb)
	return code, out.String(), errb.String()
}

func TestStorePathPrecedence(t *testing.T) {
	root, cwd := "/repo", "/repo/apps/web"
	cases := []struct {
		what, flag, env, configured, want string
	}{
		{"the default", "", "", config.DefaultStorePath, "/repo/.coderefinery/coderefinery.db"},
		{"store.path, relative to the root", "", "", "ci/main.db", "/repo/ci/main.db"},
		{"store.path, absolute", "", "", "/cache/main.db", "/cache/main.db"},
		{"the environment beats the config, relative to the cwd", "", "env.db", "ci/main.db", "/repo/apps/web/env.db"},
		{"--store beats the environment", "flag.db", "/cache/env.db", "ci/main.db", "/repo/apps/web/flag.db"},
		{"--store, absolute and cleaned", "/cache/../cache/flag.db", "env.db", "ci/main.db", "/cache/flag.db"},
	}
	for _, c := range cases {
		if got := storePath(c.flag, c.env, c.configured, root, cwd); got != c.want {
			t.Errorf("%s: storePath(%q, %q, %q) = %q, want %q", c.what, c.flag, c.env, c.configured, got, c.want)
		}
	}

	// Smoke: every command opens the store at the resolved path.
	dir := t.TempDir()
	at := func(rel string) bool { _, err := os.Stat(filepath.Join(dir, rel)); return err == nil }
	run := func(args ...string) {
		t.Helper()
		if code, _, stderr := mainIn(t, dir, args...); code != report.ExitOK {
			t.Fatalf("%v: %d %s", args, code, stderr)
		}
	}
	t.Setenv(EnvStore, "")
	run("history")
	eq(t, "default", at(".coderefinery/coderefinery.db"), true)
	testutil.WriteFile(t, filepath.Join(dir, ".coderefinery", "config.json"), `{"store": {"path": "stores/config.db"}}`)
	run("history")
	eq(t, "store.path", at("stores/config.db"), true)
	t.Setenv(EnvStore, filepath.Join(dir, "stores", "env.db"))
	run("decide", "list")
	eq(t, "$CODEREFINERY_STORE", at("stores/env.db"), true)
	code, _, stderr := mainIn(t, dir, "--store", "stores/flag.db", "export", "--sqlite", filepath.Join(dir, "copy.db"))
	eq(t, "--store beats the environment (export reads only an existing store)", []any{code, stderr},
		[]any{report.ExitError, "coderefinery: no store at " + filepath.Join(dir, "stores", "flag.db") + ": run coderefinery measure --project DIR --suite NAME -- <command>\n"})
	run("--store", "stores/env.db", "export", "--sqlite", filepath.Join(dir, "copy.db"))
	eq(t, "--store: export read it", at("copy.db"), true)
	run("--store", "stores/assay.db", "assay")
	eq(t, "--store: assay wrote its findings there", at("stores/assay.db"), true)
	testutil.WriteFile(t, filepath.Join(dir, "calc.py"), "def add(a, b):\n    return a + b\n")
	run("--store", "stores/measure.db", "measure", "--no-coverage", "--suite", "test", "--", "sh", "-c",
		`printf '<testsuite tests="1"><testcase classname="t" name="adds"/></testsuite>' > "$CODEREFINERY_RESULTS"`)
	eq(t, "--store: measure wrote its runs there", at("stores/measure.db"), true)
	_, stdout, _ := mainIn(t, dir, "--json", "--store", "stores/measure.db", "refine")
	eq(t, "--store: refine read the measured snapshot", strings.Contains(stdout, `"complete": true`), true)
	mainIn(t, dir, "--store", "stores/none.db", "refine")
	eq(t, "refine never creates a store", at("stores/none.db"), false)
}
