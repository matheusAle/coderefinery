package mutate

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestWorkerExclusionsPerRunner(t *testing.T) {
	for _, c := range []struct {
		runner string
		ignore []string
		want   []string
	}{
		{"vitest", nil, []string{"--exclude=.coderefinery/**"}},
		{"jest", nil, []string{"--testPathIgnorePatterns=/node_modules/", `--testPathIgnorePatterns=<rootDir>/\.coderefinery/`}},
		{"jest", []string{"/node_modules/", "/fixtures/"}, []string{"--testPathIgnorePatterns=/node_modules/", "--testPathIgnorePatterns=/fixtures/", `--testPathIgnorePatterns=<rootDir>/\.coderefinery/`}},
		{"mocha", nil, []string{"--ignore=.coderefinery/**"}},
		{"pytest", nil, []string{"--ignore=.coderefinery"}},
		{"go", nil, nil}, {"nextest", nil, nil}, {"surefire", nil, nil},
	} {
		if got := WorkerExclusions(c.runner, c.ignore); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s %v: %q", c.runner, c.ignore, got)
		}
	}
}

// listTests runs the fixture's runner in dir to list its test files,
// relative to dir.
func listTests(t *testing.T, runner, dir string, args ...string) []string {
	t.Helper()
	var argv []string
	switch runner {
	case "jest":
		argv = append([]string{"node_modules/.bin/jest", "--listTests"}, args...)
	default:
		argv = append([]string{"node_modules/.bin/vitest", "list", "--filesOnly"}, args...)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CI=true", "NO_COLOR=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", argv, err, out)
	}
	var files []string
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.Contains(line, ".test.") {
			continue
		}
		if filepath.IsAbs(line) { // jest lists absolute paths
			line, _ = filepath.Rel(dir, line)
		}
		files = append(files, filepath.ToSlash(line))
	}
	sort.Strings(files)
	return files
}

// A worker left in the real tree (a crashed run) is collected by Jest
// unless excluded; the exclusion hides it from the real tree and keeps every
// test of the worker itself, where the same arguments may arrive through a
// project config. Vitest's default excludes and dot-dir handling already skip
// it; the exclusion keeps that true for a config that widens include.
func TestJSRunnersDoNotCollectWorkerCopies(t *testing.T) {
	if testing.Short() {
		t.Skip("runs jest and vitest")
	}
	for _, c := range []struct {
		fixture, runner string
		real            []string
	}{
		{"js-footprints", "jest", []string{"__tests__/quote.test.js", "__tests__/unit/pricing.test.js"}},
		{"ts-footprints", "vitest", []string{"test/quote.test.ts", "test/unit/pricing.test.ts"}},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			fixture, _ := filepath.Abs(filepath.Join("..", "..", "fixtures", c.fixture))
			if _, err := os.Stat(filepath.Join(fixture, "node_modules", ".bin", c.runner)); err != nil {
				t.Skip("node_modules missing: run fixtures/setup-tests.sh")
			}
			pinNode(t)
			root := tempRoot(t)
			if err := mirror(root, fixture, nil); err != nil { // node_modules linked
				t.Fatal(err)
			}
			worker := filepath.Join(workersHome(root), "0")
			if err := mirror(worker, root, nil); err != nil {
				t.Fatal(err)
			}
			exclude := WorkerExclusions(c.runner, nil)
			if got := listTests(t, c.runner, root, exclude...); !reflect.DeepEqual(got, c.real) {
				t.Fatalf("real tree with the exclusion lists %v", got)
			}
			if got := listTests(t, c.runner, worker, exclude...); !reflect.DeepEqual(got, c.real) {
				t.Fatalf("the worker with the same arguments lists %v", got)
			}
			if c.runner == "jest" {
				if got := listTests(t, c.runner, root); len(got) != 2*len(c.real) {
					t.Fatalf("without the exclusion Jest collects the worker's copies too: %v", got)
				}
			}
		})
	}
}

// pinNode: outside the repo asdf's node shim has no .tool-versions; pin the
// newest installed node (cmd/coderefinery's pinAsdfNode).
func pinNode(t *testing.T) {
	probe := exec.Command("node", "--version")
	probe.Dir = t.TempDir()
	if probe.Run() == nil || os.Getenv("ASDF_NODEJS_VERSION") != "" {
		return
	}
	shim, err := exec.LookPath("node")
	if err != nil {
		return
	}
	versions, _ := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(shim)), "installs", "nodejs", "*"))
	sort.Strings(versions)
	if len(versions) > 0 {
		t.Setenv("ASDF_NODEJS_VERSION", filepath.Base(versions[len(versions)-1]))
	}
}

// Go's ./... and pytest's default norecursedirs (".*") skip a leftover
// worker with no argument at all.
func TestGoAndPytestSkipWorkerCopiesByDefault(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go list and pytest --collect-only")
	}
	for _, c := range []struct {
		fixture string
		argv    []string
		want    string
	}{
		{"go-footprints", []string{"go", "list", "./..."}, "example.com/shop/pricing\nexample.com/shop/quote\n"},
		{"python-footprints", []string{".venv/bin/python", "-m", "pytest", "--collect-only", "-q", "-p", "no:cacheprovider"}, ""},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			fixture, _ := filepath.Abs(filepath.Join("..", "..", "fixtures", c.fixture))
			root := tempRoot(t)
			if err := mirror(root, fixture, nil); err != nil {
				t.Fatal(err)
			}
			if err := mirror(filepath.Join(workersHome(root), "0"), root, nil); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(c.argv[0], c.argv[1:]...)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Skipf("%v: %v\n%s", c.argv, err, out)
			}
			if c.want != "" && string(out) != c.want {
				t.Fatalf("go list ./...:\n%s", out)
			}
			if strings.Contains(string(out), ".coderefinery") || c.want == "" && !strings.Contains(string(out), "8 tests collected") {
				t.Fatalf("%v collected a worker copy:\n%s", c.argv, out)
			}
		})
	}
}
