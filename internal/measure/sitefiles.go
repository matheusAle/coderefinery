package measure

// The files a call's mutation sites come from (docs/design-monorepo.md
// §9.1): the project's files of the runner's language, plus every source
// file of that language, in any project, that the suite's coverage ran.
// Positionals and paths.exclude narrow both.

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/store"
)

// siteFiles is the call's site files with covRun its coverage run (0:
// none, the project's files only).
func siteFiles(ctx context.Context, s *store.Store, opts Options, j *job, covRun int64) ([]string, error) {
	out := append([]string(nil), j.env.Module.Files...)
	if covRun == 0 || s == nil {
		return out, nil
	}
	rows, err := s.Coverage(ctx, covRun)
	if err != nil {
		return nil, err
	}
	ran := map[string]bool{}
	for _, r := range rows {
		if r.Hit.Count() > 0 {
			ran[r.Path] = true
		}
	}
	if len(ran) == 0 {
		return out, nil
	}
	all, err := SelectFiles(opts.Root, opts.Positionals, opts.Config.Paths.Include, opts.Config.Paths.Exclude)
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, f := range out {
		have[f] = true
	}
	for _, f := range all {
		if have[f] || !ran[rel(opts.Root, f)] || j.env.Module.Lang != CommandLang && discover.LanguageOf(f) != j.env.Module.Lang {
			continue
		}
		out = append(out, f)
	}
	sort.Strings(out)
	return out, nil
}

// scopeNote is the run note of a call whose site files include files outside
// its project dir: the sites, those outside and their projects, and the
// positional that narrows the call to its own files. The default scope
// stays (§9.1); "" when every site is the project's, the call names its
// paths already, or the sites cannot be listed.
func scopeNote(opts Options, project string, files []string) string {
	if project == "." || project == "" || len(opts.Positionals) > 0 || opts.Sites == nil {
		return ""
	}
	paths := make([]string, 0, len(files))
	outsideFile := false
	for _, f := range files {
		p := rel(opts.Root, f)
		paths = append(paths, p)
		outsideFile = outsideFile || !underDir(p, project)
	}
	if !outsideFile {
		return ""
	}
	sites, err := opts.Sites(opts.Root, paths, !opts.Config.Mutants.React)
	if err != nil {
		return ""
	}
	var counts []siteCount
	index := map[string]int{}
	outside := 0
	for _, s := range sites {
		if underDir(s.File, project) {
			continue
		}
		outside++
		dir := manifestDir(opts.Root, s.File)
		if _, ok := index[dir]; !ok {
			index[dir] = len(counts)
			counts = append(counts, siteCount{project: dir})
		}
		counts[index[dir]].sites++
	}
	if outside == 0 {
		return ""
	}
	sort.Slice(counts, func(i, k int) bool {
		if counts[i].sites != counts[k].sites {
			return counts[i].sites > counts[k].sites
		}
		return counts[i].project < counts[k].project
	})
	parts := make([]string, len(counts))
	for i, c := range counts {
		parts[i] = c.project + " " + grouped(c.sites)
	}
	return fmt.Sprintf("mutants: %s sites, %s outside %s (%s): pass %s to mutate this project's files only",
		grouped(len(sites)), grouped(outside), project, strings.Join(parts, ", "), project)
}

type siteCount struct {
	project string
	sites   int
}

// underDir reports whether the repo path p is dir or below it.
func underDir(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

// projectManifests make a dir a project of their language.
var projectManifests = []string{"Cargo.toml", "go.mod", "package.json", "pyproject.toml", "setup.py", "setup.cfg",
	"pom.xml", "build.gradle", "build.gradle.kts", "deps.edn", "project.clj"}

// manifestDir is the project of a repo file for the scope note: the
// nearest dir above it holding a manifest, "." when none below the root
// does.
func manifestDir(root, file string) string {
	for dir := path.Dir(file); dir != "." && dir != "/"; dir = path.Dir(dir) {
		for _, m := range projectManifests {
			if discover.Exists(filepath.Join(root, filepath.FromSlash(dir), m)) {
				return dir
			}
		}
	}
	return "."
}

// grouped writes n with a comma every three digits.
func grouped(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// plannedSiteFiles is siteFiles for --mutants --plan, which runs nothing:
// the coverage run is the suite's latest stored one.
func plannedSiteFiles(ctx context.Context, s *store.Store, opts Options, j *job) ([]string, error) {
	if s == nil {
		return j.env.Module.Files, nil
	}
	mod, ok, err := j.findSuite(ctx, s)
	if err != nil || !ok {
		return j.env.Module.Files, err
	}
	r, ok, err := s.LatestRun(ctx, mod.ID, j.suiteID(), store.Coverage)
	if err != nil || !ok || r.Status == store.RunError {
		return j.env.Module.Files, err
	}
	return siteFiles(ctx, s, opts, j, r.ID)
}

// owners is mutants.attribution own-project-first's owners (design-monorepo
// §9.2): the baseline snapshot's usable mutants runs of suites of other
// projects than the call's, e2e left out (never mutated). None without a
// baseline snapshot.
func owners(ctx context.Context, s *store.Store, b *Baseline, project string) ([]MutantsOwner, error) {
	if b == nil || b.Base == nil || b.Base.Store != s {
		return nil, nil
	}
	runs, err := s.Runs(ctx, b.Base.Snap.ID)
	if err != nil {
		return nil, err
	}
	var out []MutantsOwner
	for _, r := range runs {
		if r.Key.Layer != store.Mutants || r.Module.Dir == project || r.Status == store.RunError || r.Suite.Kind == store.KindE2E {
			continue
		}
		out = append(out, MutantsOwner{Run: r.ID, Project: r.Module.Dir})
	}
	return out, nil
}
