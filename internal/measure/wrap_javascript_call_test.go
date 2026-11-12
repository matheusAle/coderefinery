package measure

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/config"
	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/store"
	"github.com/matheusAle/coderefinery/internal/testutil"
)

// pinNode makes the asdf node shim work outside the repo (the go wrapper's
// HOME has no .tool-versions): the newest installed nodejs.
func pinNode(t *testing.T) {
	t.Helper()
	requireTools(t, "node", "npm")
	if os.Getenv("ASDF_NODEJS_VERSION") != "" {
		return
	}
	shim, _ := filepath.Abs(filepath.Join(os.Getenv("HOME"), ".asdf", "shims", "node"))
	versions, _ := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(shim)), "installs", "nodejs", "*"))
	if len(versions) == 0 {
		real := filepath.Join(os.Getenv("ASDF_DATA_DIR"), "installs", "nodejs")
		versions, _ = filepath.Glob(filepath.Join(real, "*"))
	}
	if len(versions) > 0 {
		sort.Strings(versions)
		t.Setenv("ASDF_NODEJS_VERSION", filepath.Base(versions[len(versions)-1]))
	}
}

// nodeFixture copies a fixture with its node_modules linked; skipped when
// fixtures/setup-tests.sh has not installed them.
func nodeFixture(t *testing.T, name string) string {
	t.Helper()
	pinNode(t)
	src := fixturePath(t, name)
	if _, err := os.Stat(filepath.Join(src, "node_modules")); err != nil {
		t.Skipf("fixtures/%s/node_modules missing: run fixtures/setup-tests.sh", name)
	}
	root := t.TempDir()
	copyProject(t, src, root, "node_modules")
	return root
}

// ts-pattern: jest-junit filled its title template with String.replace, so
// `P.string.regex('^[a-z]+$')` was stored as "P.string.regex('^[a-z]+)";
// and repeated titles in one file merged. Copies of the tests under
// .coderefinery (mutation workers) are never collected.
func TestJestCallKeepsTitlesExactRepeatsDistinctAndSkipsTheStoreDir(t *testing.T) {
	root := nodeFixture(t, "js-jest-tests")
	titles := "const { checkout } = require(\"../lib/checkout\");\n" +
		"describe(\"titles\", () => {\n" +
		"  it(\"regex('^[a-z]+$') and $& stay\", () => expect(1).toBe(1));\n" +
		"  it(\"twice\", () => expect(1).toBe(1));\n" +
		"  it(\"twice\", () => expect(2).toBe(2));\n" +
		"});\n"
	testutil.WriteFile(t, filepath.Join(root, "__tests__", "titles.test.js"), titles)
	testutil.WriteFile(t, filepath.Join(root, ".coderefinery", "work", "workers", "1", "__tests__", "copy.test.js"), "it(\"copy\", () => { throw new Error(\"collected a worker copy\"); });\n")
	w := runWrappedJS(t, root, ".", "test", "npx jest", runner.Level{Coverage: true}, runner.Selection{})
	if w.failed {
		t.Fatalf("jest run failed:\n%s", w.output)
	}
	ids := caseIDs(w.results(t, "jest"))
	for _, want := range []string{"__tests__/titles.test.js::titles::regex('^[a-z]+$') and $& stay",
		"__tests__/titles.test.js::titles::twice", "__tests__/titles.test.js::titles::twice #2"} {
		if !contains(ids, want) {
			t.Errorf("no %q in %q", want, ids)
		}
	}
	for _, id := range ids {
		if strings.Contains(id, ".coderefinery") || strings.Contains(id, "copy") {
			t.Errorf("collected %q", id)
		}
	}
	cov := w.istanbul(t)
	eqWrap(t, "coverage files", covKeys(cov), []string{"lib/checkout.js", "lib/pricing.js"})
	f := cov.Files["lib/pricing.js"]
	if len(f.Units) == 0 || !strings.HasPrefix(f.Units[0].ID, "if@") || len(f.Hit) == 0 || cov.Granularity != "branch" {
		t.Errorf("pricing coverage %+v", f)
	}
	if !strings.Contains(w.plan.Toolchain, "node v") || !strings.Contains(w.plan.Toolchain, "jest 30.") {
		t.Errorf("toolchain %q", w.plan.Toolchain)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// B2 with the real runner: a Vitest browser project whose provider is not
// installed makes Vitest exit 1 with no test case.
func TestVitestBrowserProjectWithoutProviderIsAFailedRun(t *testing.T) {
	pinNode(t)
	nm := filepath.Join(fixturePath(t, "typescript"), "node_modules")
	if _, err := os.Stat(nm); err != nil {
		t.Skip("fixtures/typescript/node_modules missing: run fixtures/setup.sh")
	}
	root := t.TempDir()
	src, _ := filepath.Abs(filepath.Join("testdata", "vitest-browser-project"))
	copyProject(t, src, root)
	if err := os.Symlink(nm, filepath.Join(root, "node_modules")); err != nil {
		t.Fatal(err)
	}
	call := &Call{Project: ".", Suite: "test", Command: []string{"npx", "vitest", "run"}}
	rep, err := Run(context.Background(), Options{Root: root, Config: config.Default(), Call: call, NoCoverage: true, Repeat: 1, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Modules) != 1 || len(rep.Modules[0].Layers) == 0 {
		t.Fatalf("modules %+v", rep.Modules)
	}
	l := rep.Modules[0].Layers[0]
	if rep.Exit != 2 || l.Status != store.RunFailed || !strings.Contains(l.Note, "exited 1") {
		t.Fatalf("exit %d layer %+v", rep.Exit, l)
	}
}
