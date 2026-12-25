package measure

// The Clojure reader the kaocha family uses (wrap_go-clojure.go):
// Cloverage's LCOV, lines only (granularity line). The plugins' options
// follow their documented forms (kaocha-cloverage's cli-opts:
// --cov-output, --[no-]lcov, --[no-]cov-html, --[no-]cov-summary); they
// were not run against a live Clojure toolchain (tests use stand-ins).

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/coverage"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
)

// LoadCloverageLcov reads Cloverage's lcov.info: DA lines (Cloverage
// writes no BRDA). SF paths are relative to the module dir (Cloverage
// relativises a source file to its working dir); an older Cloverage's
// classpath-relative path ("app/core.clj") is matched to the one selected
// module file ending in it. Test files are left out.
func LoadCloverageLcov(root string, m Module, path, tool string) (*Coverage, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cov := &Coverage{Tool: tool, Granularity: footprint.GranLine, Files: map[string]*CoverageFile{}}
	parsed := coverage.ParseLcov(string(raw))
	for _, key := range parsed.Keys {
		r, ok := cloverageFile(root, m, filepath.FromSlash(coverage.NormalizePath(key)))
		if !ok || discover.IsTestFile(r) {
			continue
		}
		cov.Files[r] = lcovFile(parsed.Records[key])
	}
	return cov, nil
}

// cloverageFile is an SF path as a repo-relative path.
func cloverageFile(root string, m Module, file string) (string, bool) {
	if !filepath.IsAbs(file) {
		file = filepath.Join(m.Dir, file)
	}
	if discover.IsFile(file) {
		return discover.RelativeTo(discover.Resolve(file), discover.Resolve(root))
	}
	suffix := string(filepath.Separator) + strings.TrimPrefix(file, m.Dir+string(filepath.Separator))
	found := ""
	for _, f := range m.Files {
		if strings.HasSuffix(f, suffix) {
			if found != "" {
				return "", false // ambiguous
			}
			found = f
		}
	}
	if found == "" {
		return "", false
	}
	return discover.RelativeTo(discover.Resolve(found), discover.Resolve(root))
}
