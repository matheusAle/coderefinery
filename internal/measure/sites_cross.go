package measure

// Mutation sites across projects (docs/design-monorepo.md §9.1): a call
// mutates the functions of any project its suite's coverage executes, so a
// core mutant only web's tests kill is judged by web's call. The project's
// own files come from callFiles; these are the others.

import (
	"context"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/store"
)

// crossProjectFiles are the repo-relative source files outside the call's
// project dir that its coverage run (coverage) executed: of the runner's
// language (any language for an opaque command), selected as the project's
// own are (positionals, paths.include and paths.exclude).
func crossProjectFiles(ctx context.Context, s *store.Store, opts Options, inv runner.Invocation, coverage int64) ([]string, error) {
	if s == nil || coverage == 0 {
		return nil, nil
	}
	rows, err := s.Coverage(ctx, coverage)
	if err != nil {
		return nil, err
	}
	ran := map[string]bool{}
	for _, c := range rows {
		if c.Hit.Count() > 0 {
			ran[c.Path] = true
		}
	}
	files, err := SelectFiles(opts.Root, opts.Positionals, opts.Config.Paths.Include, opts.Config.Paths.Exclude)
	if err != nil {
		return nil, err
	}
	dir := discover.Resolve(inv.Dir)
	var out []string
	for _, f := range files {
		p := rel(opts.Root, f)
		if !ran[p] || discover.IsRelativeTo(discover.Resolve(f), dir) {
			continue
		}
		if inv.Runner.Lang != runner.Opaque && discover.LanguageOf(f) != inv.Runner.Lang {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}
