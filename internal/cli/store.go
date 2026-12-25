package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/coderefinery-dev/coderefinery/internal/export"
	"github.com/coderefinery-dev/coderefinery/internal/merge"
)

func init() {
	register(&command{name: "store", usage: storeUsage, run: runStore, flags: []Flag{
		{Name: "into", Kind: Value}, {Name: "base", Kind: Value}, {Name: "gate", Kind: OptionalList}}})
}

const storeUsage = `Usage: coderefinery store merge [STORE ...] --into STORE [--base REF --gate [KEY=VALUE]]

Merges the stores of parallel jobs that measured the same commit, each holding
its own (project, suite) calls, into one store whose snapshot of the checkout
holds every suite's runs (docs/design-monorepo.md §11.3). A suite one store
measured and the others carried from the baseline is taken from the store that
measured it; when two stores measured the same suite, the newest run wins (a
note says so). Stores of different commits are refused, and the checkout must be
at the commit they measured. A STORE may be a gzipped bundle (export --bundle),
by path or URL.

  --into STORE        the merged store; when absent it starts as a copy of the
                      first STORE (the baseline the jobs restored comes with
                      it). With no STORE, --into is judged as it is: the calls
                      of one job run one after another into one store.
  --base REF          the baseline: the store's snapshot of merge-base(HEAD, REF)
  --gate [KEY=VALUE]  judge the union against the baseline (needs --base): each
                      project's metrics over every suite, the repository's
                      totals, the finding ratchet over the union (a mutant one
                      suite left alive and another killed is killed), and every
                      item a call deferred. Exits 3 when a gate fails, 4 when a
                      gates.require layer is missing, 2 when a merged suite
                      failed (2 wins over 3, 3 over 4). KEY=VALUE as measure's.

Without --gate it only merges: main's parallel jobs build one baseline store
this way. It writes no history (history is recorded locally with measure
--record). The test files no merged suite ran are listed as advice.
`

func runStore(ctx context.Context, c *Context) int {
	if len(c.Positionals) == 0 || c.Positionals[0] != "merge" {
		return fail(c.Stderr, &usageError{"store needs a subcommand: store merge STORE... --into STORE"}, registry["store"])
	}
	into, ok := c.Flags["into"]
	if !ok || into == "" {
		return fail(c.Stderr, &usageError{"store merge needs --into STORE"}, registry["store"])
	}
	getwd := c.Env.Getwd
	if getwd == nil {
		getwd = os.Getwd
	}
	cwd, err := getwd()
	if err != nil {
		return fail(c.Stderr, err, nil)
	}
	abs := func(p string) string {
		if export.IsURL(p) || filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(cwd, p)
	}
	opts := merge.Options{Root: c.Root, Config: c.Config, Into: abs(into), IntoName: into, Base: c.Flags["base"], Tool: c.Env.Version, Stderr: c.Stderr,
		Names: c.Positionals[1:]}
	for _, in := range opts.Names {
		opts.Inputs = append(opts.Inputs, abs(in))
	}
	if _, given := c.Flags["base"]; given && opts.Base == "" {
		return fail(c.Stderr, &usageError{"--base needs a ref"}, registry["store"])
	}
	if overrides, given := c.Lists["gate"]; given {
		opts.Judge = true
		for _, kv := range overrides {
			if kv == "" {
				continue
			}
			cfg := c.Config
			if err := cfg.Set("gates." + kv); err != nil {
				return fail(c.Stderr, &usageError{"--gate " + kv + ": " + err.Error()}, registry["store"])
			}
			opts.Gate = append(opts.Gate, kv)
		}
	}
	res, err := merge.Run(ctx, opts)
	if err != nil {
		var ue *merge.UsageError
		if errors.As(err, &ue) {
			return fail(c.Stderr, &usageError{ue.Msg}, registry["store"])
		}
		return fail(c.Stderr, err, nil)
	}
	if c.JSON {
		if err := res.WriteJSON(c.Stdout); err != nil {
			return fail(c.Stderr, err, nil)
		}
		return res.Exit
	}
	res.WriteText(c.Stdout, c.Verbose, c.Quiet)
	return res.Exit
}
