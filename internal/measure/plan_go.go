package measure

// The Go pieces the go test family uses (wrap_go-clojure.go): the go.work
// files above a module, an input of its runs.

import (
	"path/filepath"
)

// goWorkInputs is the go.work (and its sum) between the module and the
// root: it decides which local modules the build uses.
func goWorkInputs(root, dir string) []string {
	var out []string
	for cur := filepath.Dir(dir); ; cur = filepath.Dir(cur) {
		for _, name := range []string{"go.work", "go.work.sum"} {
			if p := filepath.Join(cur, name); fileExists(p) {
				out = append(out, p)
			}
		}
		if cur == root || len(cur) <= len(root) || filepath.Dir(cur) == cur {
			return out
		}
	}
}
