package testrun

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// evalJestConfig loads a generated Jest config with node and returns what
// Jest would get from it.
func evalJestConfig(t *testing.T, path string) map[string]any {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("no node on PATH")
	}
	out, err := exec.Command("node", "-e", `require(process.argv[1])().then((c) => process.stdout.write(JSON.stringify(c)))`, path).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var cfg map[string]any
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return cfg
}

func TestJestWrapperConfigAppendsToEveryProjectOrToTheConfig(t *testing.T) {
	dir := discover.Resolve(t.TempDir())
	user := testutil.WriteFile(t, filepath.Join(dir, "jest.config.js"), `module.exports = { projects: [
  { displayName: "unit" },
  { displayName: "it", testPathIgnorePatterns: ["/slow/"], setupFilesAfterEnv: ["/u/after.js"] },
  "<rootDir>/e2e/*",
] };`)
	setup := "/o/setup.jest.cjs"
	cfg := evalJestConfig(t, testutil.WriteFile(t, filepath.Join(dir, "out", "hook.cjs"), JestWrapperConfig(user, dir, setup, "", "")))
	projects, _ := cfg["projects"].([]any)
	if len(projects) != 3 {
		t.Fatalf("projects %v", cfg["projects"])
	}
	unit, it := projects[0].(map[string]any), projects[1].(map[string]any)
	own := `<rootDir>/\.coderefinery/`
	eq := func(what string, got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %#v, want %#v", what, got, want)
		}
	}
	eq("unit ignores: Jest's default plus ours", unit["testPathIgnorePatterns"], []any{"/node_modules/", own})
	eq("unit setup: the hook", unit["setupFilesAfterEnv"], []any{setup})
	eq("unit rootDir", unit["rootDir"], dir)
	eq("it keeps its own ignores", it["testPathIgnorePatterns"], []any{"/slow/", own})
	eq("it: the user's setup first, the hook last", it["setupFilesAfterEnv"], []any{"/u/after.js", setup})
	eq("a glob project stays as written", projects[2], "<rootDir>/e2e/*")
	eq("the babel provider the hook reads", cfg["coverageProvider"], "babel")

	// no user config, no hook: Jest's defaults with our ignore only
	bare := evalJestConfig(t, testutil.WriteFile(t, filepath.Join(dir, "out", "bare.cjs"), JestWrapperConfig("", dir, "", "", "")))
	eq("bare config", bare, map[string]any{"rootDir": dir, "testPathIgnorePatterns": []any{"/node_modules/", own}})
}

func TestJestRunInWrapsJavaScriptConfigsAndNone(t *testing.T) {
	dir := discover.Resolve(t.TempDir())
	for _, c := range []struct{ user, rootDir string }{{"", dir}, {filepath.Join(dir, "conf", "jest.config.mjs"), filepath.Join(dir, "conf")},
		{filepath.Join(dir, "package.json"), dir}} {
		run, err := JestRunIn(dir, dir, c.user, filepath.Join(dir, "out"), "", "", nil)
		generated := filepath.Join(dir, "out", "jest.config.cjs")
		if err != nil || run.Config != generated || run.Args != nil || run.Files[generated] != JestWrapperConfig(c.user, c.rootDir, "", "", dir) {
			t.Errorf("%q: %+v %v", c.user, run, err)
		}
	}
	testutil.WriteFile(t, filepath.Join(dir, "jest.config.ts"), "export default {};\n")
	if got := JestUserConfig(dir); got != filepath.Join(dir, "jest.config.ts") {
		t.Errorf("a TypeScript config is the user's config too: %q", got)
	}
}

func TestConfigFlagReadsEveryForm(t *testing.T) {
	for argv, want := range map[string]struct {
		value string
		at    int
	}{
		"vitest run --config v.ts": {"v.ts", 3}, "vitest run --config=v.ts": {"v.ts", 2}, "jest -c j.js": {"j.js", 2},
		"jest -c=j.js -i": {"j.js", 1}, "jest --ci": {"", -1}, "jest --config": {"", -1},
	} {
		value, at := ConfigFlag(strings.Fields(argv))
		if value != want.value || at != want.at {
			t.Errorf("%q: %q at %d, want %q at %d", argv, value, at, want.value, want.at)
		}
	}
}
