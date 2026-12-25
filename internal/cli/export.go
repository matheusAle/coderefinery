package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/coderefinery-dev/coderefinery/internal/export"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

func init() {
	register(&command{name: "export", usage: exportUsage, run: runExport, flags: []Flag{
		{Name: "sqlite", Kind: Value}, {Name: "bundle", Kind: Value}, {Name: "snapshot", Kind: Value}}})
}

const exportUsage = `Usage: coderefinery export --json [FILE|-] | --sqlite FILE | --bundle FILE|URL  [--snapshot ID]

Export what the store holds. The default snapshot is the working tree's (the one
measure, assay and refine wrote for the files as they are now); --snapshot picks
another by id.

  --json [FILE|-]     the snapshot as one JSON document: {"schema", "command": "export",
                      "snapshot", "sections": {"runs", "layers": {"results", "coverage",
                      "methods", "footprints", "targets", "mutants", "renders"}},
                      "findings", "not_judged"}; on stdout by default
  --sqlite FILE       a compacted copy of the whole store (VACUUM INTO) for ad-hoc SQL
  --bundle FILE|URL   the snapshot alone as a gzipped SQLite store, to a file or an
                      HTTP(S) PUT (a CI cache: gunzipped, it is a store for --store)
  --snapshot ID       export this snapshot instead of the working tree's

A FILE written inside the project is part of the next working tree (unless git
ignores it), so later commands see a new snapshot; write exports outside it or
under .coderefinery/.
`

func runExport(ctx context.Context, c *Context) int {
	usage := func(msg string) int { return fail(c.Stderr, &usageError{msg}, registry["export"]) }
	sqlite, bundle := c.Flags["sqlite"], c.Flags["bundle"]
	modes := 0
	for _, on := range []bool{c.JSON, sqlite != "", bundle != ""} {
		if on {
			modes++
		}
	}
	if modes != 1 {
		return usage("export takes exactly one of --json, --sqlite FILE, --bundle FILE|URL")
	}
	jsonTo := "-"
	switch {
	case c.JSON && len(c.Positionals) == 1:
		jsonTo = c.Positionals[0]
	case len(c.Positionals) > 0:
		return usage(fmt.Sprintf("unexpected arguments %q", c.Positionals))
	}
	var id int64
	if v, ok := c.Flags["snapshot"]; ok {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1 {
			return usage(fmt.Sprintf("--snapshot needs a snapshot id, got %q", v))
		}
		id = n
	}
	if _, err := os.Stat(c.Store); errors.Is(err, os.ErrNotExist) {
		return fail(c.Stderr, fmt.Errorf("no store at %s: run coderefinery measure --project DIR --suite NAME -- <command>", c.Store), nil)
	}
	s, err := store.Open(ctx, c.Root, store.Options{Tool: c.Env.Version, Path: c.Store})
	if err != nil {
		return fail(c.Stderr, err, nil)
	}
	defer s.Close()
	if sqlite != "" {
		if err := export.SQLite(ctx, s, sqlite); err != nil {
			return fail(c.Stderr, err, nil)
		}
		return report.ExitOK
	}
	snap, err := export.Resolve(ctx, s, c.Root, id)
	if err != nil {
		return fail(c.Stderr, err, nil)
	}
	if bundle != "" {
		if err := export.Bundle(ctx, s, snap.ID, bundle, nil); err != nil {
			return fail(c.Stderr, err, nil)
		}
		return report.ExitOK
	}
	doc, err := export.Document(ctx, s, snap)
	if err != nil {
		return fail(c.Stderr, err, nil)
	}
	if jsonTo == "-" {
		err = doc.Write(c.Stdout)
	} else {
		err = export.WriteFile(jsonTo, func(w io.Writer) error { return doc.Write(w) })
	}
	if err != nil {
		return fail(c.Stderr, err, nil)
	}
	return report.ExitOK
}
