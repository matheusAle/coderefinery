package measure

// The Go pieces the go test family uses (wrap_go-clojure.go): the go.work
// files above a module, an input of its runs.

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/footprint"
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

// goCoverPackages are the -coverpkg patterns of a go test call run in dir
// (design-monorepo §5.3): "./..." for the module the call runs in, and for
// each other module of the repo that call builds from the working tree (a
// go.work `use` between dir and the root, or a local `replace` of dir's
// go.mod) the module path with /...: a call from svc/ then covers lib by
// module path, which "./..." cannot name. A module the build resolves from
// the module cache is left out: its files are not the repo's.
func goCoverPackages(root, dir string) []string {
	byDir := map[string]footprint.GoModule{}
	for _, m := range footprint.GoModules(root) {
		byDir[filepath.Join(root, filepath.FromSlash(m.Rel))] = m
	}
	own := goOwnModuleDir(root, dir)
	reach := map[string]bool{}
	for _, d := range goWorkUses(root, dir) {
		reach[d] = true
	}
	for _, d := range goLocalReplaces(own) {
		reach[d] = true
	}
	patterns := []string{"./..."}
	var extra []string
	for d := range reach {
		if m, ok := byDir[d]; ok && d != own {
			extra = append(extra, m.Path+"/...")
		}
	}
	sort.Strings(extra)
	return append(patterns, extra...)
}

// goOwnModuleDir is the dir of the go.mod a call in dir builds, "" when
// there is none between dir and the root.
func goOwnModuleDir(root, dir string) string {
	for cur := dir; ; cur = filepath.Dir(cur) {
		if fileExists(filepath.Join(cur, "go.mod")) {
			return cur
		}
		if cur == root || len(cur) <= len(root) || filepath.Dir(cur) == cur {
			return ""
		}
	}
}

// goWorkUses are the absolute module dirs of the nearest go.work from dir
// up to the root (dir itself included).
func goWorkUses(root, dir string) []string {
	for cur := dir; ; cur = filepath.Dir(cur) {
		if text, err := os.ReadFile(filepath.Join(cur, "go.work")); err == nil {
			return goDirectives(string(text), "use", cur)
		}
		if cur == root || len(cur) <= len(root) || filepath.Dir(cur) == cur {
			return nil
		}
	}
}

// goLocalReplaces are the absolute dirs a go.mod's `replace x => ./dir`
// lines point at.
func goLocalReplaces(modDir string) []string {
	if modDir == "" {
		return nil
	}
	text, err := os.ReadFile(filepath.Join(modDir, "go.mod"))
	if err != nil {
		return nil
	}
	return goDirectives(string(text), "replace", modDir)
}

// goDirectives are the dirs named by a directive of a go.mod or go.work
// (`use ./a`, `use ( ./a ./b )`, `replace x => ./a`), made absolute from
// base; a replace target that is not a path (a module version) is skipped.
func goDirectives(text, directive, base string) []string {
	var out []string
	add := func(spec string) {
		spec = strings.TrimSpace(spec)
		if directive == "replace" {
			_, target, ok := strings.Cut(spec, "=>")
			if !ok {
				return
			}
			spec = strings.TrimSpace(target)
			if f := strings.Fields(spec); len(f) == 1 {
				spec = f[0]
			} else {
				return
			}
		}
		spec = strings.Trim(spec, `"`)
		if !strings.HasPrefix(spec, ".") && !filepath.IsAbs(spec) {
			return
		}
		if !filepath.IsAbs(spec) {
			spec = filepath.Join(base, filepath.FromSlash(spec))
		}
		out = append(out, filepath.Clean(spec))
	}
	inBlock := false
	for _, line := range strings.Split(text, "\n") {
		line, _, _ = strings.Cut(line, "//")
		line = strings.TrimSpace(line)
		switch {
		case inBlock && line == ")":
			inBlock = false
		case inBlock:
			add(line)
		case line == directive+" (":
			inBlock = true
		case strings.HasPrefix(line, directive+" "):
			add(strings.TrimPrefix(line, directive+" "))
		}
	}
	return out
}
