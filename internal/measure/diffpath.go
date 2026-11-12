package measure

// R3: deleted with diff. The module path diff still measures each side
// with. diff has no call to repeat (a measure call's command is never
// stored, design-monorepo §6.3), so RunDiff groups the selected source
// files into modules by their marker files and runs each module's default
// command through its runner's family (family.go), in impact mode against
// the base diff located. Nothing else reaches this file: every CLI measure
// is a call (call.go), and the gates of P5 replace diff.

import (
	"context"
	"path/filepath"
	"sort"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/store"
	"github.com/matheusAle/coderefinery/internal/testplan"
	"github.com/matheusAle/coderefinery/internal/testrun"
)

// RunDiff measures opts.Root the way diff does (opts.Call is ignored): a
// module per (language, marker dir), its default command, in impact mode
// when opts.BaseFrom is set. R3: deleted with diff.
func RunDiff(ctx context.Context, opts Options) (*Report, error) {
	opts.Call = nil
	s, tree, rep, stderr, err := open(ctx, &opts)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	var im *impactMode
	if opts.BaseFrom != nil {
		if im, err = openImpact(opts, stderr); err != nil {
			return nil, err
		}
		if layers := opts.BaseFrom.Layers(); layers[store.Footprints] && !opts.PerTest {
			opts.PerTest = true
			rep.Notes = append(rep.Notes, "impact: the base has per-test footprints: measuring at --per-test")
		}
	}
	files, err := SelectFiles(opts.Root, nil, opts.Config.Paths.Include, opts.Config.Paths.Exclude)
	if err != nil {
		return nil, err
	}
	ro, err := opts.runOptions()
	if err != nil {
		return nil, err
	}
	level := Level{Coverage: !opts.NoCoverage, PerTest: opts.PerTest}
	var jobs []*job
	for _, m := range diffModules(opts.Root, files) {
		j := diffJob(opts, m, level)
		j.opts = ro
		jobs = append(jobs, j)
		if im != nil {
			im.modules = append(im.modules, m)
		}
	}
	if err := store.ClearWork(opts.Root, store.Raw); err != nil {
		return nil, err
	}
	for _, j := range jobs {
		j.hash = tree.InputHash(j.env.Module, j.plan, opts.Config.Measure.Inputs)
		mr, err := measureModule(ctx, s, tree, opts, j, stderr, im)
		if err != nil {
			return nil, err
		}
		rep.Modules = append(rep.Modules, mr)
	}
	if err := finish(ctx, s, tree, opts, rep, jobs, stderr, im); err != nil {
		return nil, err
	}
	rep.Exit = exitOf(rep, opts)
	return rep, nil
}

// selectsFiles are the families whose selection may name a whole test
// file (pytest node ids, the JS runners' files). R3: deleted with diff.
var selectsFiles = map[string]bool{"pytest": true, "vitest": true, "jest": true, "node --test": true}

// diffJob is a module's default command, recognised and planned by its
// family. Its plan narrows to the tests impact mode selects, and the new
// or changed test files where the family can name a file; elsewhere such a
// selection runs the module whole (a superset is fine). R3: deleted with
// diff.
func diffJob(opts Options, m Module, level Level) *job {
	out := filepath.Join(store.Dir(opts.Root), store.WorkDirName, "raw", filepath.FromSlash(Slug(m.Lang, m.Rel)))
	argv := diffCommand(opts.Root, m.Lang, m.Dir)
	r, _ := runner.Recognise(argv)
	inv := runner.Invocation{Runner: r, Argv: argv, Root: opts.Root, Dir: m.Dir,
		Results: filepath.Join(out, "results"), CoverageDir: filepath.Join(out, "coverage")}
	p := invocationPlan(inv, level)
	if p.Hint == "" && selects[r.Name] {
		p.Select = func(keys, files []string) {
			tests := keys
			if len(files) > 0 {
				if !selectsFiles[r.Name] {
					return
				}
				tests = append(append([]string(nil), keys...), files...)
			}
			narrowed := familyPlan(inv, level, runner.Selection{Tests: tests})
			narrowed.Mutate, narrowed.Select = p.Mutate, p.Select
			*p = *narrowed
		}
	}
	return &job{env: Env{Root: opts.Root, Module: m, Out: out, Level: level, Verbose: opts.Verbose}, inv: inv, plan: p}
}

// diffMarkers are each language's project marker files, in lookup order:
// a file's module is the nearest dir holding the first marker found above
// it, else the root. R3: deleted with diff.
var diffMarkers = map[string][]string{
	"python":     {"pyproject.toml", "pytest.ini", "setup.cfg"},
	"go":         {"go.mod"},
	"typescript": {"package.json"},
	"java":       {"pom.xml", "build.gradle", "build.gradle.kts"},
	"rust":       {"Cargo.toml"},
	"clojure":    {"deps.edn", "bb.edn", "project.clj"},
}

// diffLangOrder sorts diff's modules: Python, Go, TypeScript, Java, Rust,
// Clojure. R3: deleted with diff.
var diffLangOrder = map[string]int{"python": 0, "go": 1, "typescript": 2, "java": 3, "rust": 4, "clojure": 5}

// diffModules groups the files (absolute) into modules by language and
// marker dir, sorted by language then dir. A TypeScript file with no
// package.json above it, and a file of no known language, is left out; a
// Rust crate's module is its cargo workspace. R3: deleted with diff.
func diffModules(root string, files []string) []Module {
	byKey := map[string]*Module{}
	for _, f := range files {
		lang := discover.LanguageOf(f)
		markers, ok := diffMarkers[lang]
		if !ok {
			continue
		}
		dir := ""
		for _, marker := range markers {
			if dir = testplan.Nearest(f, marker, root); dir != "" {
				break
			}
		}
		switch {
		case dir == "" && lang == "typescript":
			continue
		case dir == "":
			dir = root
		case lang == "rust":
			dir = testrun.RustWorkspaceRoot(dir, root)
		}
		dir = discover.Resolve(dir)
		k := lang + "\x00" + dir
		if byKey[k] == nil {
			byKey[k] = &Module{Lang: lang, Dir: dir, Rel: rel(root, dir)}
		}
		byKey[k].Files = append(byKey[k].Files, f)
	}
	out := make([]Module, 0, len(byKey))
	for _, m := range byKey {
		sort.Strings(m.Files)
		out = append(out, *m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Lang != out[j].Lang {
			return diffLangOrder[out[i].Lang] < diffLangOrder[out[j].Lang]
		}
		return out[i].Dir < out[j].Dir
	})
	return out
}

// diffCommand is the default test command of a module: what measure ran
// before calls were required (design-monorepo §4.4), in the words a call
// would pass. R3: deleted with diff.
func diffCommand(root, lang, dir string) []string {
	has := func(d, name string) bool { return discover.IsFile(filepath.Join(d, name)) }
	switch lang {
	case "go":
		return []string{"go", "test", "./..."}
	case "python":
		for _, d := range []string{dir, root} {
			if py := filepath.Join(d, ".venv", "bin", "python"); discover.IsFile(py) {
				return []string{py, "-m", "pytest"}
			}
		}
		return []string{"python3", "-m", "pytest"}
	case "typescript":
		for _, d := range []string{dir, root} {
			for _, r := range [][]string{{"vitest", "run"}, {"jest"}, {"mocha"}} {
				if has(filepath.Join(d, "node_modules", ".bin"), r[0]) {
					return append([]string{"npx"}, r...)
				}
			}
		}
		return []string{"node", "--test"}
	case "java":
		switch {
		case has(dir, "pom.xml"):
			return []string{"mvn", "-q", "test"}
		case has(dir, "gradlew"):
			return []string{"./gradlew", "test"}
		}
		return []string{"gradle", "test"}
	case "rust":
		return []string{"cargo", "nextest", "run", "--workspace"}
	}
	if has(dir, filepath.Join("bin", "kaocha")) {
		return []string{"bin/kaocha"}
	}
	return []string{"clojure", "-M:test"}
}
