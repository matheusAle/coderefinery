package react

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const profileA = `{"renderers":[{"package":"react-dom","version":"19.3.1","bundleType":1}],
 "components":{"Clicker":{"renders":4,"mounts":1,"totalMs":2.5,"maxMs":1.25},
               "TestComponent":{"renders":2,"mounts":1,"totalMs":0.5,"maxMs":0.5}},
 "untimed":false,"error":""}`

const profileB = `{"renderers":[],"components":{"Clicker":{"renders":2,"mounts":1,"totalMs":1,"maxMs":2},
 "Row":{"renders":3,"mounts":3,"totalMs":0.3,"maxMs":0.1}},"untimed":false,"error":""}`

func TestProfileMergeSumsCountsAndKeepsTheMax(t *testing.T) {
	var p Profile
	for _, doc := range []string{profileA, profileB} {
		if err := p.Merge([]byte(doc)); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]RenderStats{
		"Clicker":       {Renders: 6, Mounts: 2, TotalMs: 3.5, MaxMs: 2},
		"TestComponent": {Renders: 2, Mounts: 1, TotalMs: 0.5, MaxMs: 0.5},
		"Row":           {Renders: 3, Mounts: 3, TotalMs: 0.3, MaxMs: 0.1},
	}
	if !reflect.DeepEqual(p.Components, want) {
		t.Fatalf("components = %+v, want %+v", p.Components, want)
	}
	if p.Renderers != 1 || p.Untimed || p.Error != "" || p.Problem() != "" {
		t.Fatalf("renderers=%d untimed=%v error=%q problem=%q", p.Renderers, p.Untimed, p.Error, p.Problem())
	}
	if got := p.Components["Clicker"].Updates(); got != 4 {
		t.Fatalf("Clicker updates = %d, want 4", got)
	}
}

func TestReadProfilesMergesEveryFileAndReportsBadJSON(t *testing.T) {
	dir := t.TempDir()
	for name, doc := range map[string]string{"profile-1.json": profileA, "profile-2.json": profileB, "other.json": "nope"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(doc), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	var p Profile
	if err := p.ReadProfiles(dir); err != nil {
		t.Fatal(err)
	}
	if got := p.Components["Clicker"]; got != (RenderStats{Renders: 6, Mounts: 2, TotalMs: 3.5, MaxMs: 2}) {
		t.Fatalf("Clicker = %+v", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "profile-3.json"), []byte("{"), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := (&Profile{}).ReadProfiles(dir); err == nil || !strings.Contains(err.Error(), "profile-3.json") {
		t.Fatalf("bad JSON error = %v", err)
	}
}

func TestProfileProblemNamesWhyThereAreNoNumbers(t *testing.T) {
	cases := map[string]Profile{
		"React never connected":              {},
		"production React build":             {Renderers: 1, Untimed: true},
		"render profiler hook failed: boom!": {Renderers: 1, Error: "boom!\n    at commitRoot"},
	}
	for want, p := range cases {
		got := p.Problem()
		if got == "" || !strings.Contains(got, want) || strings.Contains(got, "\n") {
			t.Errorf("Problem() = %q, want one line containing %q", got, want)
		}
	}
}

func profiledUnits() []Unit {
	return []Unit{
		{Name: "Clicker", Namespace: "Clicker", Kind: KindComponent, Path: "src/Clicker.tsx", Cost: Cost{InlineFunctions: 2, InlineObjects: 1}},
		{Name: "Label", Namespace: "Clicker", Kind: KindComponent, Path: "src/Clicker.tsx"},
		{Name: "TodoList", Namespace: "TodoList", Kind: KindComponent, Path: "src/TodoList.tsx", Cost: Cost{InlineFunctions: 2}},
		{Name: "TodoList.Row", Namespace: "TodoList", Kind: KindComponent, Path: "src/TodoList.tsx", Cost: Cost{InlineObjects: 1}},
		{Name: "Row", Namespace: "Grid", Kind: KindComponent, Path: "src/Grid.tsx"},
		{Name: "IconButton", Namespace: "IconButton", Kind: KindComponent, Path: "src/IconButton.tsx"},
		{Name: "useClicks", Namespace: "useClicks", Kind: KindHook, Path: "src/useClicks.ts"},
	}
}

func TestJoinRendersJoinsByNameAndFlagsHotInlineProps(t *testing.T) {
	p := Profile{Renderers: 1, Components: map[string]RenderStats{
		"Clicker":       {Renders: 4, Mounts: 1, TotalMs: 2, MaxMs: 1},
		"Label2":        {Renders: 3, Mounts: 1, TotalMs: 1, MaxMs: 0.5},
		"Label":         {Renders: 1, Mounts: 0, TotalMs: 0.25, MaxMs: 0.75},
		"TodoList":      {Renders: 2, Mounts: 1},
		"Row":           {Renders: 3, Mounts: 3},
		"TestComponent": {Renders: 9, Mounts: 1},
		"useClicks":     {Renders: 9, Mounts: 1},
	}}
	rows, notRendered := JoinRenders(profiledUnits(), p)
	want := []RenderRow{
		{Name: "Clicker", Namespace: "Clicker", Path: "src/Clicker.tsx", Stats: p.Components["Clicker"], Inline: 3, Flagged: true},
		{Name: "Label", Namespace: "Clicker", Path: "src/Clicker.tsx", Stats: RenderStats{Renders: 4, Mounts: 1, TotalMs: 1.25, MaxMs: 0.75}},
		{Name: "TodoList", Namespace: "TodoList", Path: "src/TodoList.tsx", Stats: p.Components["TodoList"], Inline: 2},
		{Name: "Row", Ambiguous: 2, Stats: p.Components["Row"]},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("rows:\n%+v\nwant:\n%+v", rows, want)
	}
	if !reflect.DeepEqual(notRendered, []string{"IconButton"}) {
		t.Fatalf("notRendered = %v", notRendered)
	}
}

func TestUpdatesPerMountThresholdIsInclusive(t *testing.T) {
	u := []Unit{{Name: "A", Namespace: "A", Kind: KindComponent, Cost: Cost{InlineObjects: 1}}}
	for _, c := range []struct {
		stats RenderStats
		ratio float64
		flag  bool
	}{
		{RenderStats{Renders: 7, Mounts: 2}, 2.5, false},
		{RenderStats{Renders: 8, Mounts: 2}, 3, true},
		{RenderStats{Renders: 3, Mounts: 0}, 3, true},
	} {
		rows, _ := JoinRenders(u, Profile{Components: map[string]RenderStats{"A": c.stats}})
		if len(rows) != 1 || rows[0].UpdatesPerMount() != c.ratio || rows[0].Flagged != c.flag {
			t.Errorf("%+v: rows = %+v, want ratio %v flagged %v", c.stats, rows, c.ratio, c.flag)
		}
	}
}

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestVitestUserConfigFollowsTheScriptThenTheConfigFiles(t *testing.T) {
	dir := writeTree(t, map[string]string{"package.json": `{"scripts":{"test":"vitest run --config conf/v.ts"}}`,
		"vitest.config.ts": "", "vite.config.ts": ""})
	if got := VitestUserConfig(dir); got != filepath.Join(dir, "conf", "v.ts") {
		t.Fatalf("script config = %q", got)
	}
	dir = writeTree(t, map[string]string{"package.json": `{}`, "vite.config.mjs": "", "vitest.config.mts": ""})
	if got := VitestUserConfig(dir); got != filepath.Join(dir, "vitest.config.mts") {
		t.Fatalf("vitest config = %q", got)
	}
	dir = writeTree(t, map[string]string{"package.json": `{"scripts":{"test":"vitest -c=x"}}`, "vite.config.js": ""})
	if got := VitestUserConfig(dir); got != filepath.Join(dir, "vite.config.js") {
		t.Fatalf("vite config = %q", got)
	}
}

func TestGeneratedFilesPutTheHookFirst(t *testing.T) {
	config := VitestConfig("/p/vitest.config.ts", "/p/.coderefinery/work/raw/typescript/renders/setup.vitest.mjs")
	for _, want := range []string{`import base from "/p/vitest.config.ts";`,
		`const SETUP = "/p/.coderefinery/work/raw/typescript/renders/setup.vitest.mjs";`, "setupFiles: [SETUP, ...files]",
		`typeof base === "function" ? async (env) => extend(await base(env))`} {
		if !strings.Contains(config, want) {
			t.Errorf("vitest config lacks %q:\n%s", want, config)
		}
	}
	if bare := VitestConfig("", "/s.mjs"); !strings.Contains(bare, "const base = {};") || strings.Contains(bare, "import base") {
		t.Errorf("config without a user config:\n%s", bare)
	}
	setup := VitestSetup(`/p/.metrics/react-profile`)
	if !strings.HasSuffix(setup, "\nafterAll(__coderefineryFlush);\n") || !strings.Contains(setup, `var OUT = "/p/.metrics/react-profile";`) ||
		!strings.Contains(setup, "__REACT_DEVTOOLS_GLOBAL_HOOK__") {
		t.Errorf("vitest setup:\n%s", setup)
	}
	jest := JestSetup("/o")
	if !strings.HasSuffix(jest, "\nglobalThis.__coderefineryFlush = __coderefineryFlush;\n") || !strings.Contains(jest, `require("fs")`) {
		t.Errorf("jest setup tail:\n%s", jest[len(jest)-200:])
	}
}

func TestJestArgsKeepTheUserSetupFiles(t *testing.T) {
	show := []byte(`{"configs":[{"setupFiles":["/p/polyfill.js"],"setupFilesAfterEnv":["/p/jest.setup.js"]}],"globalConfig":{}}`)
	got, err := JestArgs(show, "/o/setup.jest.cjs", "/o/after.cjs")
	want := []string{"--ci", "--coverage=false", "--setupFiles", "/o/setup.jest.cjs", "--setupFiles", "/p/polyfill.js",
		"--setupFilesAfterEnv", "/p/jest.setup.js", "--setupFilesAfterEnv", "/o/after.cjs"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %q, %v", got, err)
	}
	if _, err := JestArgs([]byte(`{"configs":[{},{}]}`), "a", "b"); err == nil || err.Error() != "renders: Jest projects (2 configs) are not supported" {
		t.Fatalf("projects error = %v", err)
	}
	if _, err := JestArgs([]byte(`nope`), "a", "b"); err == nil || !strings.HasPrefix(err.Error(), "renders: cannot read jest --showConfig") {
		t.Fatalf("bad JSON error = %v", err)
	}
}

// B1 (docs/design-monorepo.md): Vitest inline projects do not inherit the
// root's setupFiles, so the hook goes into each one that does not say
// `extends: true`; a project named by a path is left as written.
func TestExtendVitestConfigReachesEveryInlineProject(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("no node on PATH")
	}
	dir := writeTree(t, map[string]string{"vitest.config.mjs": `export default { test: { setupFiles: "./u.js", projects: [
  { test: { name: "unit" } },
  { test: { name: "dom", setupFiles: ["./dom.js"] } },
  { extends: true, test: { name: "inherits" } },
  "packages/*",
] } };`})
	generated := filepath.Join(dir, "out", "vitest.config.mjs")
	if err := os.MkdirAll(filepath.Dir(generated), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(generated, []byte(ExtendVitestConfig("test", filepath.Join(dir, "vitest.config.mjs"), "/o/setup.mjs")), 0o666); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("node", "--input-type=module", "-e",
		`const m = await import(process.argv[1]); process.stdout.write(JSON.stringify(await m.default));`, generated).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var cfg struct {
		Test struct {
			SetupFiles []string          `json:"setupFiles"`
			Projects   []json.RawMessage `json:"projects"`
		} `json:"test"`
	}
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if want := []string{"/o/setup.mjs", "./u.js"}; !reflect.DeepEqual(cfg.Test.SetupFiles, want) {
		t.Errorf("root setupFiles %q", cfg.Test.SetupFiles)
	}
	want := []string{`{"test":{"name":"unit","setupFiles":["/o/setup.mjs"]}}`, `{"test":{"name":"dom","setupFiles":["/o/setup.mjs","./dom.js"]}}`,
		`{"extends":true,"test":{"name":"inherits"}}`, `"packages/*"`}
	var got []string
	for _, p := range cfg.Test.Projects {
		got = append(got, string(p))
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("projects\n got %q\nwant %q", got, want)
	}
}
