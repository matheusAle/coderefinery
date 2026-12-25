package footprint

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
)

// symlink makes link (under root) point at target, as written.
func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// design-monorepo §8.3: a web test importing internal packages by name
// targets their functions. The bare specifier goes through the
// node_modules workspace link (npm's root link, a pnpm-style link in the
// project's own node_modules) to the package dir, then exports (a
// condition object, a subpath, a "*" pattern), main, or a built entry's
// src twin, and the barrel reader follows the re-export. A dependency
// (a real dir in node_modules) and a builtin have no target.
func TestTargetsResolveWorkspaceImports(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	for rel, text := range map[string]string{
		"packages/core/package.json": `{"name": "@m/core", "exports": {".": {"types": "./dist/index.d.ts", "import": "./src/index.js"},
  "./money": "./src/money.js", "./util/*": "./src/util/*.js"}}`,
		"packages/core/src/index.js":    "export { clamp } from './clamp.js';\n",
		"packages/core/src/clamp.js":    "export function clamp(n, lo, hi) {\n  return n < lo ? lo : n > hi ? hi : n;\n}\n",
		"packages/core/src/money.js":    "export function toCents(n) {\n  return Math.round(n * 100);\n}\n",
		"packages/core/src/util/pct.js": "export function percentOf(n, p) {\n  return n * p / 100;\n}\n",
		"packages/legacy/package.json":  `{"name": "legacy", "main": "lib/main.js"}`,
		"packages/legacy/lib/main.js":   "function old(x) {\n  return x + 1;\n}\nmodule.exports = { old };\n",
		"packages/built/package.json":   `{"name": "@m/built", "exports": "./dist/index.js"}`,
		"packages/built/dist/index.js":  "export function built() { return 1; }\n",
		"packages/built/src/index.ts":   "export function built(): number {\n  return 2;\n}\n",
		"node_modules/dep/package.json": `{"name": "dep", "main": "index.js"}`,
		"node_modules/dep/index.js":     "export function dep() { return 0; }\n",
		"apps/web/test/w.test.js": `import { clamp } from '@m/core';
import { toCents } from '@m/core/money';
import { percentOf } from '@m/core/util/pct';
import { built } from '@m/built';
import { dep } from 'dep';
import { readFileSync } from 'node:fs';
const { old } = require('legacy');

it('uses the internal packages', () => {
  clamp(1, 0, 2);
  toCents(2.5);
  percentOf(10, 5);
  built();
  old(1);
  dep();
  readFileSync('x');
});
`,
	} {
		writeFile(t, filepath.Join(root, rel), text, 0o666)
	}
	symlink(t, "../../packages/core", filepath.Join(root, "node_modules/@m/core"))
	symlink(t, "../packages/legacy", filepath.Join(root, "node_modules/legacy"))
	symlink(t, "../../../../packages/built", filepath.Join(root, "apps/web/node_modules/@m/built")) // pnpm: the project's own link

	got := newJSTargets(root).of(JSTest{File: filepath.Join(root, "apps/web/test/w.test.js"), Names: []string{"uses the internal packages"}})
	want := []Target{
		{File: "packages/core/src/clamp.js", Line: 1, Name: "clamp"},
		{File: "packages/core/src/money.js", Line: 1, Name: "toCents"},
		{File: "packages/core/src/util/pct.js", Line: 1, Name: "percentOf"},
		{File: "packages/built/src/index.ts", Line: 1, Name: "built"},
		{File: "packages/legacy/lib/main.js", Line: 1, Name: "old"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("targets\n got %+v\nwant %+v", got, want)
	}
}

// The package dir a bare specifier names, read from the link's own place:
// with node_modules itself linked in from another checkout (a scratch copy
// of a fixture), @m/core still names this repo's packages/core.
func TestWorkspaceLinkReadsTheLinkFromItsPlaceInTheRepo(t *testing.T) {
	elsewhere, root := discover.Resolve(t.TempDir()), discover.Resolve(t.TempDir())
	writeFile(t, filepath.Join(root, "packages/core/src/index.js"), "export function clamp() {}\n", 0o666)
	writeFile(t, filepath.Join(root, "packages/core/package.json"), `{"main": "src/index.js"}`, 0o666)
	writeFile(t, filepath.Join(elsewhere, "node_modules/dep/index.js"), "\n", 0o666)
	symlink(t, "../../packages/core", filepath.Join(elsewhere, "node_modules/@m/core"))
	symlink(t, filepath.Join(elsewhere, "node_modules"), filepath.Join(root, "node_modules"))

	core, ok := discover.WorkspaceLink(filepath.Join(root, "node_modules/@m/core"), root)
	if !ok || core != filepath.Join(root, "packages/core") {
		t.Errorf("@m/core: %q %v, want this repo's packages/core", core, ok)
	}
	if dep, ok := discover.WorkspaceLink(filepath.Join(root, "node_modules/dep"), root); ok {
		t.Errorf("a dependency dir is no workspace link: %q", dep)
	}
	got := resolveJSPackage(root, filepath.Join(root, "apps/web/test"), "@m/core")
	if got != "packages/core/src/index.js" {
		t.Errorf("resolveJSPackage: %q", got)
	}
}
