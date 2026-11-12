package measure

// Selecting files and grouping them into modules.

import (
	"path"
	"sort"
	"strings"

	"github.com/matheusAle/coderefinery/internal/crap"
	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/testplan"
)

// Unmeasured is a source file no module measures, and why.
type Unmeasured struct {
	File string `json:"file"` // repo-relative
	Note string `json:"note"`
}

// langOrder sorts modules: Python, Go, TypeScript, Java, Rust, Clojure.
var langOrder = map[string]int{"python": 0, "go": 1, "typescript": 2, "java": 3, "rust": 4, "clojure": 5}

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

// moduleOf is a file's module dir for language l ("" = unmeasured, note says why).
func moduleOf(root, file string, l Language) (string, string) {
	if f, ok := l.(ModuleFinder); ok {
		return f.ModuleOf(root, file)
	}
	return testplan.NearestMarker(file, root, l.Markers()...), ""
}

// placeOf is a file's language and module dir, or (dir "") why measure
// leaves it out: no plan for its language, or its plan finds no module.
// lang is "" for a file of no language.
func placeOf(root, file string) (lang, dir, note string) {
	lang = discover.LanguageOf(file)
	if lang == "" {
		return "", "", ""
	}
	l, ok := Lookup(lang)
	if !ok {
		return lang, "", "no measure plan for " + lang + " yet: pass --test-command"
	}
	dir, note = moduleOf(root, file, l)
	return lang, dir, note
}

// Unmeasurable is why measure leaves a source file (absolute) out of every
// module, as it lists it under "not measured"; "" when a module holds it.
// assay names it instead of asking for a measure that would change nothing
// (2026-11-09 re-benchmark, bug 9).
func Unmeasurable(root, file string) string {
	if lang, dir, note := placeOf(root, file); lang != "" && dir == "" {
		return note
	}
	return ""
}

// group puts files into modules by (language, module dir), sorted by
// language then dir; files of languages with no plan, or that their plan
// leaves out, are Unmeasured.
func group(root string, files []string) ([]Module, []Unmeasured) {
	byKey := map[string]*Module{}
	var unmeasured []Unmeasured
	for _, f := range files {
		lang, dir, note := placeOf(root, f)
		if lang == "" {
			continue
		}
		if dir == "" {
			unmeasured = append(unmeasured, Unmeasured{File: rel(root, f), Note: note})
			continue
		}
		dir = discover.Resolve(dir)
		k := lang + "\x00" + dir
		m := byKey[k]
		if m == nil {
			m = &Module{Lang: lang, Dir: dir, Rel: rel(root, dir)}
			byKey[k] = m
		}
		m.Files = append(m.Files, f)
	}
	out := make([]Module, 0, len(byKey))
	for _, m := range byKey {
		sort.Strings(m.Files)
		out = append(out, *m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Lang != out[j].Lang {
			return langOrder[out[i].Lang] < langOrder[out[j].Lang]
		}
		return out[i].Dir < out[j].Dir
	})
	return out, unmeasured
}

// addSources sets each module's Sources for a measure of some files only:
// the module's files a whole-project measure selects, plus its own
// (2026-11-09 re-benchmark, bug 8: `measure CommandLine.java` stored the
// JaCoCo coverage of that file alone, and assay scored the others 0%).
func addSources(root string, include, exclude []string, modules []Module) error {
	all, err := SelectFiles(root, nil, include, exclude)
	if err != nil {
		return err
	}
	whole, _ := group(root, all)
	byKey := map[string][]string{}
	for _, m := range whole {
		byKey[moduleKey(m)] = m.Files
	}
	for i := range modules {
		set := map[string]bool{}
		for _, f := range append(append([]string(nil), byKey[moduleKey(modules[i])]...), modules[i].Files...) {
			set[f] = true
		}
		modules[i].Sources = make([]string, 0, len(set))
		for f := range set {
			modules[i].Sources = append(modules[i].Sources, f)
		}
		sort.Strings(modules[i].Sources)
	}
	return nil
}

// changedModules is the keys (lang + "\x00" + dir) of the modules holding
// a changed file (git status: added, modified, untracked; test files and
// non-source files too): the module with the deepest dir containing it.
func changedModules(root string, modules []Module) (map[string]bool, error) {
	changed, err := discover.ChangedFiles(root)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, f := range changed {
		f = discover.Resolve(f)
		deepest := ""
		for _, m := range modules {
			if discover.IsRelativeTo(f, m.Dir) && len(m.Dir) > len(deepest) {
				deepest = m.Dir
			}
		}
		for _, m := range modules {
			if m.Dir == deepest {
				out[moduleKey(m)] = true
			}
		}
	}
	return out, nil
}

func moduleKey(m Module) string { return m.Lang + "\x00" + m.Dir }
