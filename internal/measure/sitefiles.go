package measure

// The files a call's mutation sites come from (docs/design-monorepo.md
// §9.1, §13.12): the project's files of the runner's language; under
// mutants.scope covered, also every source file of that language, in any
// project, that the suite's coverage ran. Positionals and paths.exclude
// narrow both, and a positional outside the project brings in the covered
// files under it whatever the scope: an explicit path wins.

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// siteFiles is the call's site files with covRun its coverage run (0:
// none, the project's files only), and the covered files of other
// projects mutants.scope project left out (skipped).
func siteFiles(ctx context.Context, s *store.Store, opts Options, j *job, covRun int64) (files, skipped []string, err error) {
	out := append([]string(nil), j.env.Module.Files...)
	if covRun == 0 || s == nil {
		return out, nil, nil
	}
	rows, err := s.Coverage(ctx, covRun)
	if err != nil {
		return nil, nil, err
	}
	ran := map[string]bool{}
	for _, r := range rows {
		if r.Hit.Count() > 0 {
			ran[r.Path] = true
		}
	}
	if len(ran) == 0 {
		return out, nil, nil
	}
	all, err := SelectFiles(opts.Root, opts.Positionals, opts.Config.Paths.Include, opts.Config.Paths.Exclude)
	if err != nil {
		return nil, nil, err
	}
	// every file of all outside have lies outside the project dir; the
	// positionals narrowed all, so with them each is a path the call named
	covered := opts.mutantsScope(j.call.call.Project) == config.ScopeCovered || len(opts.Positionals) > 0
	have := map[string]bool{}
	for _, f := range out {
		have[f] = true
	}
	for _, f := range all {
		if have[f] || !ran[rel(opts.Root, f)] || j.env.Module.Lang != CommandLang && discover.LanguageOf(f) != j.env.Module.Lang {
			continue
		}
		if covered {
			out = append(out, f)
		} else {
			skipped = append(skipped, f)
		}
	}
	sort.Strings(out)
	sort.Strings(skipped)
	return out, skipped, nil
}

// mutantsScope is the call's mutants scope: --mutants-scope, else
// projects.<dir>.mutants.scope, else mutants.scope.
func (o Options) mutantsScope(project string) string {
	if o.MutantsScope != "" {
		return o.MutantsScope
	}
	return o.Config.MutantsScope(project)
}

// scopeNote is the run note of a call whose covered sites reach outside
// its project dir: under mutants.scope project, the covered sites of other
// projects it skipped and the flag that includes them; under covered, its
// sites, those outside and the positional that narrows the call to its own
// files. Each names the sites outside per project. "" for the root
// project, when nothing is outside, when the call names its paths, or when
// the sites cannot be listed.
func scopeNote(opts Options, project string, files, skipped []string) string {
	if project == "." || project == "" || len(opts.Positionals) > 0 || opts.Sites == nil {
		return ""
	}
	if opts.mutantsScope(project) == config.ScopeProject {
		if len(skipped) == 0 {
			return ""
		}
		_, outside, per, ok := sitesOutside(opts, project, skipped)
		if !ok || outside == 0 {
			return ""
		}
		return fmt.Sprintf("mutants: %s covered %s outside %s skipped (%s): pass --mutants-scope covered to mutate them too",
			grouped(outside), plural(outside, "site", "sites"), project, per)
	}
	total, outside, per, ok := sitesOutside(opts, project, files)
	if !ok || outside == 0 {
		return ""
	}
	return fmt.Sprintf("mutants: %s sites, %s outside %s (%s): pass %s to mutate this project's files only",
		grouped(total), grouped(outside), project, per, project)
}

// sitesOutside lists the sites of files (absolute): how many, how many lie
// outside project, and those per project ("crates/core 904, crates/raw
// 900", most first); ok false when they cannot be listed.
func sitesOutside(opts Options, project string, files []string) (total, outside int, per string, ok bool) {
	paths := make([]string, 0, len(files))
	for _, f := range files {
		paths = append(paths, rel(opts.Root, f))
	}
	sites, err := opts.Sites(opts.Root, paths, !opts.Config.Mutants.React)
	if err != nil {
		return 0, 0, "", false
	}
	var counts []siteCount
	index := map[string]int{}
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
	return len(sites), outside, strings.Join(parts, ", "), true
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
func plannedSiteFiles(ctx context.Context, s *store.Store, opts Options, j *job) (files, skipped []string, err error) {
	if s == nil {
		return j.env.Module.Files, nil, nil
	}
	mod, ok, err := j.findSuite(ctx, s)
	if err != nil || !ok {
		return j.env.Module.Files, nil, err
	}
	r, ok, err := s.LatestRun(ctx, mod.ID, j.suiteID(), store.Coverage)
	if err != nil || !ok || r.Status == store.RunError {
		return j.env.Module.Files, nil, err
	}
	return siteFiles(ctx, s, opts, j, r.ID)
}

// ProjectScoped reports whether a stored mutants run of a project other
// than the root mutated its project's files only (mutants.scope project,
// "scope" in its key): it ran no site of the other projects its suite
// covers, so it cannot have killed one (docs/design-monorepo.md §13.12).
func ProjectScoped(r store.Run) bool {
	var o struct {
		Scope string `json:"scope"`
	}
	if r.Key.Layer != store.Mutants || r.Module.Dir == "." || json.Unmarshal([]byte(r.Key.Options), &o) != nil {
		return false
	}
	return o.Scope == config.ScopeProject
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
