package dry

import (
	"path/filepath"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
)

// File selection: upstream dryer/discover.py and cli.select_files
// (spec-dryer §2). Dryer's language table differs from crapper's: .cljd is
// clojure and JavaScript is not supported. The walk, path resolution and
// git plumbing are shared with crapper (internal/discover).

var extensions = map[string]string{
	".clj": "clojure", ".cljc": "clojure", ".cljs": "clojure", ".cljd": "clojure", ".bb": "clojure",
	".java": "java",
	".go":   "go",
	".ts":   "typescript", ".tsx": "typescript", ".mts": "typescript", ".cts": "typescript",
	".rs": "rust",
	".py": "python",
}

var testSuffixes = []string{
	"_test.go",
	"_test.clj", "_test.cljc", "_test.cljs", "_test.cljd", "_test.bb",
	".test.ts", ".spec.ts", ".test.tsx", ".spec.tsx", ".test.mts", ".spec.mts", ".test.cts", ".spec.cts",
	"_test.py",
}

// LanguageOf is dryer discover.language_of ("" for none).
func LanguageOf(path string) string {
	if strings.HasSuffix(filepath.Base(path), ".d.ts") {
		return ""
	}
	return extensions[discover.Suffix(path)]
}

// IsTestFile is dryer discover.is_test_file. Any component of the path as
// given that is a test directory counts, ancestors of the root included.
func IsTestFile(path string) bool {
	name := filepath.Base(path)
	for _, s := range testSuffixes {
		if strings.HasSuffix(name, s) {
			return true
		}
	}
	if name == "conftest.py" || strings.HasPrefix(name, "test_") && strings.HasSuffix(name, ".py") {
		return true
	}
	return anyIn(discover.Parts(path), discover.TestDirs)
}

func anyIn(parts, names []string) bool {
	for _, p := range parts {
		for _, n := range names {
			if p == n {
				return true
			}
		}
	}
	return false
}

func isSource(path string) bool {
	return LanguageOf(path) != "" && !IsTestFile(path) && !discover.IsToolConfig(path)
}

// IterSourceFiles is dryer discover.iter_source_files.
func IterSourceFiles(roots []string) []string { return discover.IterFiles(roots, isSource) }

// trackedSource is cli._tracked_source(path, root) for a resolved path:
// its components below root must not meet SKIP_DIRS (test directories are
// caught by the test-file check on the absolute path). keep is isSource
// (hasLanguage under --tests).
func trackedSource(path, root string, keep func(string) bool) bool {
	rel, ok := discover.RelativeTo(path, discover.Resolve(root))
	if !ok || anyIn(discover.Parts(rel), discover.SkipDirs) {
		return false
	}
	return keep(path)
}

// Options select the files dryer reads (dryer's cli.select_files rules).
type Options struct {
	ProjectRoot string
	SourceRoots []string
	Positionals []string
	Changed     bool
	Tests       bool       // test files too
	JSX         JSXOptions // JSX files too when Enabled
}

// SelectFiles is cli.select_files: sorted, deduplicated, resolved paths.
func SelectFiles(opts Options) ([]string, error) {
	walk, keep := IterSourceFiles, isSource
	if opts.Tests {
		walk, keep = iterWithTests, hasLanguage
	}
	keepFile := func(p string) bool { return LanguageOf(p) != "" }
	if opts.JSX.Enabled {
		walk, keep = withJSXFiles(opts.Tests, keep)
		keepFile = func(p string) bool { return LanguageOf(p) != "" || isJSXFile(p) }
	}
	return discover.Select(discover.Selection{
		ProjectRoot: opts.ProjectRoot,
		SourceRoots: opts.SourceRoots,
		Positionals: opts.Positionals,
		Changed:     opts.Changed,
		Walk:        walk,
		KeepChanged: func(p, root string) bool { return trackedSource(p, root, keep) },
		KeepFile:    keepFile,
	})
}
