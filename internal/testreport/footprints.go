package testreport

// The footprint sections (docs/design-footprints.md §5): when `coderefinery
// test --footprints` recorded per-test footprints, cross them with the kill
// matrix. Always per case, over the whole matrix; --changed only narrows
// what is shown.

import (
	"fmt"
	"io"
	"path/filepath"

	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/testrun"
)

// loadFootprints reads every footprints file runs.edn lists. A file that
// cannot be read gets one line on stderr and is left out.
func loadFootprints(root string, stderr io.Writer) []*footprint.Doc {
	runs, err := testrun.ReadRuns(root)
	if err != nil {
		return nil
	}
	var docs []*footprint.Doc
	for _, r := range runs {
		if r.Footprints == "" {
			continue
		}
		doc, err := footprint.Read(filepath.Join(root, filepath.FromSlash(r.Footprints)))
		if err != nil {
			fmt.Fprintf(stderr, "footprints left out: %v\n", err)
			continue
		}
		docs = append(docs, doc)
	}
	return docs
}

// footprints is the footprint report over the case matrix m, narrowed to
// the shown rows; nil when there are no footprints.
func footprints(root string, m *Matrix, opts Options, shown []Row, stderr io.Writer) *footprint.Report {
	docs := loadFootprints(root, stderr)
	if len(docs) == 0 {
		return nil
	}
	in := footprint.Input{Root: root, Docs: docs, Cases: []footprint.Case{}, Kills: m.Kills, Thresholds: opts.Thresholds}
	base := map[string]string{}
	for _, c := range m.Tests {
		base[c.ID] = c.Base
		if !m.Flaky[c.ID] {
			in.Cases = append(in.Cases, footprint.Case{ID: c.ID, Base: c.Base, File: c.File, Suite: c.Suite, Name: c.Name})
		}
	}
	for _, mu := range m.Mutants {
		in.Mutants = append(in.Mutants, footprint.Mutant{ID: mu.ID, File: mu.File, Namespace: mu.Namespace, Form: mu.Form,
			Original: mu.Original, Mutant: mu.Mutant, Start: mu.Start})
	}
	rep := footprint.Analyze(in)
	if opts.Changed {
		keep := map[string]bool{}
		for _, r := range shown {
			keep[r.ID] = true
		}
		rep.Keep(func(id string) bool { return keep[id] || keep[base[id]] })
	}
	return rep
}
