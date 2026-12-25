package testrun

import (
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

const jsExts = "**/*.{cjs,cts,js,jsx,mjs,mts,ts,tsx}"

// design-monorepo §5.3: Vitest collects every source file of the repo,
// outside the project root too, anchored at the repo root (a glob
// character in the path is escaped); its default exclude, which drops
// dotted paths (a repo under .local, a worker under .coderefinery), is
// replaced by the walk's rule anchored at the root.
func TestVitestRepoCoverageAnchorsTheSourceGlobsAtTheRoot(t *testing.T) {
	root := filepath.Join(discover.Resolve(t.TempDir()), "a(b)", ".local", "repo")
	args := VitestRepoCoverage(root)
	esc := escapeGlob(root)
	if esc == filepath.ToSlash(root) || !slices.Contains([]rune(esc), '\\') {
		t.Fatalf("the parentheses are escaped: %s", esc)
	}
	eq := func(what string, got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s\n got %#v\nwant %#v", what, got, want)
		}
	}
	eq("allowExternal, the include anchored and relative, node_modules pruned", args[:4], []string{"--coverage.allowExternal=true",
		"--coverage.include=" + esc + "/" + jsExts, "--coverage.include=" + jsExts, "--coverage.exclude=**/node_modules/**"})
	for _, want := range []string{esc + "/**/node_modules/**", esc + "/**/test/**", esc + "/**/__tests__/**", esc + "/**/*.test.ts",
		esc + "/**/*.spec.jsx", esc + "/**/*.d.ts", esc + "/**/.*", esc + "/**/.*/**", esc + "/**/dist/**",
		esc + "/**/{ava,babel,build,cypress,eslint,jest,karma,next,nuxt,nyc,playwright,postcss,prettier,rollup,svelte,tailwind,tsup,vite,vitest,webpack}.config.*",
		esc + "/**/karma.conf.*"} {
		if !slices.Contains(args, "--coverage.exclude="+want) {
			t.Errorf("no exclude %s", want)
		}
	}
	for _, a := range args[4:] {
		if a == "--coverage.exclude=**/[.]**" || a == "--coverage.exclude=**/.*/**" {
			t.Errorf("an unanchored dotted exclude drops the repo itself: %s", a)
		}
	}
}

// Jest matches collectCoverageFrom against paths relative to each
// project's rootDir: one set per level from the deepest rootDir up to the
// repo root, includes first, negated exclusions after.
func TestJestCoverFromSeesTheRepoFromEachRootDir(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	got := jestCoverFrom(root, []string{root, filepath.Join(root, "apps", "web")})
	_, exclude := jsRepoGlobs()
	if len(got) != 3*(1+len(exclude)) {
		t.Fatalf("three levels: %d patterns", len(got))
	}
	if !reflect.DeepEqual(got[:3], []string{jsExts, "../" + jsExts, "../../" + jsExts}) {
		t.Errorf("includes: %v", got[:3])
	}
	if got[3] != "!**/venv/**" || got[len(got)-1] != "!../../"+exclude[len(exclude)-1] {
		t.Errorf("exclusions after, per level: %s ... %s", got[3], got[len(got)-1])
	}
	if one := jestCoverFrom(root, []string{root}); len(one) != 1+len(exclude) || one[0] != jsExts {
		t.Errorf("a project at the root: one level, %v", one[:1])
	}
}

// The generated config sets collectCoverageFrom from the config's and the
// projects' rootDirs (smoke: node loads it).
func TestJestWrapperConfigCollectsTheRepoFromEveryProject(t *testing.T) {
	repo := discover.Resolve(t.TempDir())
	dir := filepath.Join(repo, "apps", "web")
	user := testutil.WriteFile(t, filepath.Join(dir, "jest.config.js"), `module.exports = { projects: [{ displayName: "unit" }] };`)
	cfg := evalJestConfig(t, testutil.WriteFile(t, filepath.Join(dir, "out", "w.cjs"), JestWrapperConfig(user, dir, "", "", repo)))
	from, _ := cfg["collectCoverageFrom"].([]any)
	var got []string
	for _, p := range from {
		got = append(got, p.(string))
	}
	if !reflect.DeepEqual(got, jestCoverFrom(repo, []string{dir})) {
		t.Errorf("collectCoverageFrom\n got %v\nwant %v", got, jestCoverFrom(repo, []string{dir}))
	}
	bare := evalJestConfig(t, testutil.WriteFile(t, filepath.Join(dir, "out", "bare.cjs"), JestWrapperConfig(user, dir, "", "", "")))
	if _, ok := bare["collectCoverageFrom"]; ok {
		t.Error("without a repo the user's config keeps its own")
	}
}
