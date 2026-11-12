package measure

// The files a call's mutation sites come from (docs/design-monorepo.md
// §9.1): the project's files of the runner's language, plus every source
// file of that language, in any project, that the suite's coverage ran.
// Positionals and paths.exclude narrow both.

import (
	"context"
	"sort"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/store"
)

// siteFiles is the call's site files with covRun its coverage run (0:
// none, the project's files only). Diff's module path keeps its module's.
func siteFiles(ctx context.Context, s *store.Store, opts Options, j *job, covRun int64) ([]string, error) {
	out := append([]string(nil), j.env.Module.Files...)
	if j.call == nil || covRun == 0 || s == nil {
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

// plannedSiteFiles is siteFiles for --mutants --plan, which runs nothing:
// the coverage run is the suite's latest stored one.
func plannedSiteFiles(ctx context.Context, s *store.Store, opts Options, j *job) ([]string, error) {
	if j.call == nil || s == nil {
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
