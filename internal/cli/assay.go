package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/assay"
)

func init() {
	register(&command{name: "assay", usage: assayUsage, run: runAssay, flags: []Flag{
		{Name: "only", Kind: Value}, {Name: "changed", Kind: Bool}, {Name: "base", Kind: Value},
		{Name: "top", Kind: Value}, {Name: "report-only", Kind: Bool}}})
}

const assayUsage = `Usage: coderefinery assay [flags] [path|filter ...]

Judge the code's quality from its source and what measure stored in
.coderefinery/coderefinery.db; never runs tests. Findings get a stable key and a
short id, and are stored on the working tree's snapshot.

Sections (--only, default all):
  crap     CRAP = CC² × (1 − coverage)³ + CC per function, offending at
           thresholds.crap (default 10); coverage is the stored coverage layer.
           React components and hooks are split into their hook callbacks and
           handlers (react.split=false: one row per function, as crapper).
           Without coverage a function offends at CC ≥ thresholds.crap.
  dry      duplicated functions (structure, Jaccard score ≥ thresholds.dry,
           default 0.8; dry.min-lines / dry.min-nodes); test-file pairs are refine's
  jsx      duplicated JSX subtrees (thresholds.jsx; jsx.min-elements / jsx.min-nodes)
  react    component and hook metrics over their react.<metric> limits, and the
           runtime renders when measure --renders stored them

Flags:
  --only S,...     run only these sections (crap,dry,jsx,react); a named section
                   whose measure layer is missing makes the exit 4, unless a
                   finding over its threshold already makes it 3
  --changed        list only findings in files changed in the working tree
  --base REF       list only findings in files changed since the merge base with REF
  --top N          print at most N rows per table (0 = all, the default); findings
                   are never truncated in the store or in --json
  --report-only    exit 0 even with findings

A section that could not be judged says why and which measure command adds the
missing layer; gates.require turns that into exit 4.
`

func runAssay(ctx context.Context, c *Context) int {
	opts := assay.Options{Root: c.Root, Config: c.Config, Positionals: c.Positionals, Changed: c.Flags["changed"] == "true",
		Base: c.Flags["base"], ReportOnly: c.Flags["report-only"] == "true", Tool: c.Env.Version, Store: c.Store, Stderr: c.Stderr}
	if only, ok := c.Flags["only"]; ok {
		for _, s := range strings.Split(only, ",") {
			if s = strings.TrimSpace(s); s != "" {
				opts.Only = append(opts.Only, s)
			}
		}
		if len(opts.Only) == 0 {
			return fail(c.Stderr, &usageError{"--only needs a section: crap,dry,jsx,react"}, registry["assay"])
		}
	}
	if _, ok := c.Flags["base"]; ok && opts.Base == "" {
		return fail(c.Stderr, &usageError{"--base needs a ref"}, registry["assay"])
	}
	top, _, err := intFlag(c, "top", 0)
	if err != nil {
		return fail(c.Stderr, err, registry["assay"])
	}
	res, err := assay.Run(ctx, opts)
	if err != nil {
		var ue *assay.UsageError
		if errors.As(err, &ue) {
			return fail(c.Stderr, &usageError{ue.Msg}, registry["assay"])
		}
		return fail(c.Stderr, err, nil)
	}
	if c.JSON {
		if err := res.WriteJSON(c.Stdout); err != nil {
			return fail(c.Stderr, err, nil)
		}
	} else {
		res.WriteText(c.Stdout, top, c.Quiet)
	}
	return res.Exit
}
