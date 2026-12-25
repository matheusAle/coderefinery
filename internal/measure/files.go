package measure

// Selecting files.

import (
	"path"
	"sort"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/crap"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
)

// rel is p relative to root ("." for the root itself), POSIX.
func rel(root, p string) string {
	r, ok := discover.RelativeTo(discover.Resolve(p), discover.Resolve(root))
	if !ok || r == "" {
		return "."
	}
	return r
}

// SelectFiles is crap's selection (a path, else a substring filter) minus
// paths.exclude; paths.include stands in for absent positionals. Measure and
// assay select the same files.
func SelectFiles(root string, positionals, include, exclude []string) ([]string, error) {
	if len(positionals) == 0 {
		positionals = include
	}
	files, err := crap.SelectFiles(crap.Options{ProjectRoot: root, Positionals: positionals})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range files {
		if !Excluded(rel(root, f), exclude) {
			out = append(out, discover.Resolve(f))
		}
	}
	sort.Strings(out)
	return out, nil
}

// Excluded is whether rel matches a pattern: a path prefix (dir or file)
// or a glob (path.Match on the path, or ** for any depth below a prefix).
func Excluded(rel string, patterns []string) bool {
	for _, p := range patterns {
		p = strings.TrimSuffix(p, "/")
		if rel == p || strings.HasPrefix(rel, p+"/") {
			return true
		}
		if prefix, ok := strings.CutSuffix(p, "/**"); ok && strings.HasPrefix(rel, prefix+"/") {
			return true
		}
		if ok, _ := path.Match(p, rel); ok {
			return true
		}
	}
	return false
}
