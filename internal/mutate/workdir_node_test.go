package mutate

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func link(t *testing.T, target, at string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(at), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, at); err != nil {
		t.Fatal(err)
	}
}

// design-monorepo §9.3: in a worker, an internal package reached through
// a workspace link is the worker's copy, so a dependent's test runs the
// mutated package. npm's root links (@m/core, a scoped dir) and a pnpm
// project's own link (apps/web/node_modules/@m/core) point into the
// worker; .pnpm, .bin, the dependencies and a scope with no workspace
// package stay links to the real tree; a node_modules with no workspace
// link stays linked whole.
func TestWorkerSeesTheMutatedInternalPackageThroughWorkspaceLinks(t *testing.T) {
	root := tempRoot(t)
	for _, p := range []string{"packages/core/package.json", "packages/core/src/index.js", "apps/web/src/price.js",
		"node_modules/vitest/package.json", "node_modules/.pnpm/vitest@3/node_modules/vitest/index.js",
		"node_modules/@types/node/index.d.ts", "tools/lint/node_modules/eslint/index.js"} {
		writeFile(t, filepath.Join(root, p), "real")
	}
	link(t, "../../packages/core", filepath.Join(root, "node_modules/@m/core"))
	link(t, "../../apps/web", filepath.Join(root, "node_modules/@m/web"))
	link(t, "../vitest/index.js", filepath.Join(root, "node_modules/.bin/vitest"))
	link(t, "../../../node_modules/.pnpm/vitest@3/node_modules/vitest", filepath.Join(root, "apps/web/node_modules/vitest"))
	link(t, "../../../../packages/core", filepath.Join(root, "apps/web/node_modules/@m/core"))

	pool, err := newWorkerPool(root, "typescript", 1, 1, 0, &strings.Builder{})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.close()
	w, err := pool.worker(0)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, p := range []string{"node_modules", "node_modules/@m", "node_modules/@m/core", "node_modules/@m/web", "node_modules/vitest",
		"node_modules/.pnpm", "node_modules/.bin", "node_modules/@types", "apps/web/node_modules", "apps/web/node_modules/@m/core",
		"apps/web/node_modules/vitest", "tools/lint/node_modules"} {
		got[p] = kindOf(t, filepath.Join(w, p))
	}
	want := map[string]string{
		"node_modules": "dir", "node_modules/@m": "dir",
		"node_modules/@m/core": "link -> ../../packages/core", "node_modules/@m/web": "link -> ../../apps/web",
		"node_modules/vitest":   "link -> " + filepath.Join(root, "node_modules/vitest"),
		"node_modules/.pnpm":    "link -> " + filepath.Join(root, "node_modules/.pnpm"),
		"node_modules/.bin":     "link -> " + filepath.Join(root, "node_modules/.bin"),
		"node_modules/@types":   "link -> " + filepath.Join(root, "node_modules/@types"),
		"apps/web/node_modules": "dir", "apps/web/node_modules/@m/core": "link -> ../../../../packages/core",
		"apps/web/node_modules/vitest": "link -> " + filepath.Join(root, "apps/web/node_modules/vitest"),
		"tools/lint/node_modules":      "link -> " + filepath.Join(root, "tools/lint/node_modules"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("worker node_modules\n got %v\nwant %v", got, want)
	}

	// smoke: a mutant written into the worker's core is what web's import sees
	writeFile(t, filepath.Join(w, "packages/core/src/index.js"), "mutated")
	for _, through := range []string{"node_modules/@m/core/src/index.js", "apps/web/node_modules/@m/core/src/index.js"} {
		data, err := os.ReadFile(filepath.Join(w, through))
		if err != nil || string(data) != "mutated" {
			t.Errorf("%s reads %q (%v), want the worker's mutant", through, data, err)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(root, "packages/core/src/index.js")); string(data) != "real" {
		t.Errorf("the real core changed: %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(w, "apps/web/node_modules/vitest/index.js")); string(data) != "real" {
		t.Errorf("a pnpm dependency through the worker: %q", data)
	}
}
