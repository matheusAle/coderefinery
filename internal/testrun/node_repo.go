package testrun

// Repo-wide coverage of the JS runners (docs/design-monorepo.md §5.3,
// §13.4): every JS/TS source file of the repo, whichever project owns it,
// is in a run's coverage, and a file the run never loads counts at 0%
// where the runner can list it. The include set is the source walk's rule
// (discover.IsSource, discover.SkipDirs) written as globs relative to the
// repo root; each runner gets them anchored where it matches paths:
// absolute for Vitest, c8 and node --test, relative to each project's
// rootDir for Jest (JestWrapperConfig, jestCoverFrom).

import (
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"

	"github.com/matheusAle/coderefinery/internal/discover"
)

// jsRepoGlobs are the repo's JS/TS source files as globs relative to the
// repo root: include, then exclude. Excluded: the walk's pruned dirs and
// test dirs at any depth, test files, declaration files, dotted files and
// dirs (Vitest's default, so a runner's own dotted config never counts),
// the runners' config files (Vitest's default list); the dotted rule
// also drops coderefinery's own dir.
func jsRepoGlobs() (include, exclude []string) {
	var exts []string
	for ext, lang := range discover.Extensions {
		if lang == "typescript" {
			exts = append(exts, strings.TrimPrefix(ext, "."))
		}
	}
	sort.Strings(exts)
	include = []string{"**/*.{" + strings.Join(exts, ",") + "}"}
	dirs := append(append([]string(nil), discover.SkipDirs...), discover.TestDirs...)
	for _, d := range dirs {
		if !strings.HasPrefix(d, ".") {
			exclude = append(exclude, "**/"+d+"/**")
		}
	}
	for _, s := range discover.JSTestSuffixes {
		exclude = append(exclude, "**/*"+s)
	}
	exclude = append(exclude, "**/*.d.ts", "**/.*", "**/.*/**", jsRunnerConfigs)
	return include, exclude
}

// jsRunnerConfigs are the runners' and bundlers' config files (Vitest's
// default coverage exclude): loaded by the runner, never a source.
const jsRunnerConfigs = "**/{karma,rollup,webpack,vite,vitest,jest,ava,babel,nyc,cypress,tsup,build,eslint,prettier}.config.*"

// escapeGlob makes a path literal inside a glob (picomatch, minimatch,
// node's matchesGlob): every glob character gets a backslash.
func escapeGlob(path string) string {
	var b strings.Builder
	for _, r := range filepath.ToSlash(path) {
		if strings.ContainsRune(`*?[]{}()!+@\`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// absoluteGlobs anchors root-relative globs at the resolved repo root.
func absoluteGlobs(root string, globs []string) []string {
	prefix := escapeGlob(discover.Resolve(root)) + "/"
	out := make([]string, len(globs))
	for i, g := range globs {
		out[i] = prefix + g
	}
	return out
}

// VitestRepoCoverage are the Vitest flags of repo-wide coverage: files
// outside the project root count (allowExternal), the include set
// anchored at the repo root plus the same set relative to the project
// root (Vitest 4 lists never-loaded files by globbing the include from the
// project root, and its globber misses the project's own files through an
// absolute pattern), and the exclude set anchored at the repo root, which
// replaces Vitest's default exclude: that drops every path with a dotted
// segment, so a repo under a dotted dir and a mutation worker under
// .coderefinery would collect nothing. node_modules is also excluded
// relative, so the globber prunes it.
func VitestRepoCoverage(root string) []string {
	include, exclude := jsRepoGlobs()
	args := []string{"--coverage.allowExternal=true"}
	for _, g := range append(absoluteGlobs(root, include), include...) {
		args = append(args, "--coverage.include="+g)
	}
	for _, g := range append([]string{"**/node_modules/**"}, absoluteGlobs(root, exclude)...) {
		args = append(args, "--coverage.exclude="+g)
	}
	return args
}

// c8RepoCoverage are c8's flags of repo-wide coverage around a Mocha run:
// every file of the include set, loaded or not (--all over the repo root),
// outside the run's dir too (--allowExternal: c8 then matches absolute
// paths).
func c8RepoCoverage(root string) []string {
	include, exclude := jsRepoGlobs()
	args := []string{"--all", "--allowExternal", "--src=" + discover.Resolve(root)}
	for _, g := range absoluteGlobs(root, include) {
		args = append(args, "--include="+g)
	}
	for _, g := range append([]string{"**/node_modules/**"}, absoluteGlobs(root, exclude)...) {
		args = append(args, "--exclude="+g)
	}
	return args
}

// NodeTestRepoCoverage are node --test's coverage include and exclude
// over the repo (node matches them against absolute paths too). node
// reports only the files a run loads: one it never loads is absent.
func NodeTestRepoCoverage(root string) []string {
	include, exclude := jsRepoGlobs()
	var args []string
	for _, g := range absoluteGlobs(root, include) {
		args = append(args, "--test-coverage-include="+g)
	}
	for _, g := range absoluteGlobs(root, exclude) {
		args = append(args, "--test-coverage-exclude="+g)
	}
	return args
}

// jestCoverFrom is Jest's collectCoverageFrom for the repo at root, for
// a run whose projects have rootDirs. Jest matches the patterns against a
// file's path relative to its project's rootDir: a file under the rootDir
// is a/b.js, one k dirs up is ../ k times then its path from there, and
// `**` never matches a `..` segment. So the set is repeated once per level
// up to the repo root from the deepest rootDir, every include first and
// every exclusion (negated) after, so an exclusion has the last word. Jest
// instruments only files under its cwd (babel-plugin-istanbul's cwd is
// the process's), so another package counts when the run starts from a
// dir holding it.
func jestCoverFrom(root string, rootDirs []string) []string {
	include, exclude := jsRepoGlobs()
	depth := 0
	for _, dir := range rootDirs {
		if rel, ok := discover.RelativeTo(discover.Resolve(dir), discover.Resolve(root)); ok && rel != "." {
			depth = max(depth, strings.Count(rel, "/")+1)
		}
	}
	var in, out []string
	for k := 0; k <= depth; k++ {
		prefix := strings.Repeat("../", k)
		for _, g := range include {
			in = append(in, prefix+g)
		}
		for _, g := range exclude {
			out = append(out, "!"+prefix+g)
		}
	}
	return append(in, out...)
}

// jestCoverFromArg is jestCoverFrom as Jest's CLI flag (a JSON array: the
// flag takes one string).
func jestCoverFromArg(root string, rootDirs []string) string {
	b, _ := json.Marshal(jestCoverFrom(root, rootDirs))
	return "--collectCoverageFrom=" + string(b)
}
