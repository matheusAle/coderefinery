package assay

// The coverage of a snapshot read as a union over its suites
// (docs/design-monorepo.md §8.2): a file's coverage is every coverage run
// of the snapshot whose suite is not e2e that names the file's version,
// hit lines OR'ed and taken units OR'ed. Unit ids are per file version, so
// the same ordinal means the same unit in every run. refine reads its gaps
// through the same functions.

import (
	"context"
	"sort"
	"strings"

	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/measure"
	"github.com/matheusAle/coderefinery/internal/store"
)

// CoverageRun is one coverage run of a snapshot: its suite and, when the
// run stored coverage (not an error run), its rows by path.
type CoverageRun struct {
	Project string // the suite's project dir (module dir)
	Lang    string // the module's language ("command" for an opaque command)
	Suite   string
	Kind    string // the suite's kind: "", unit, integration or e2e
	Run     int64
	OK      bool   // the run stored coverage (status not error)
	Note    string // the run's note: why it is an error run
	Files   map[string]store.FileCoverage
}

// E2E is whether the run belongs to an e2e suite: its coverage is stored
// and shown apart, never in CRAP or gaps (design-monorepo §13.1 decision 6).
func (r *CoverageRun) E2E() bool { return r.Kind == store.KindE2E }

// Label is "project suite".
func (r *CoverageRun) Label() string { return r.Project + " " + r.Suite }

// holds is whether the run can measure a file of language lang: its own
// language, or an opaque command (any language).
func (r *CoverageRun) holds(lang string) bool { return r.Lang == lang || r.Lang == measure.CommandLang }

// SnapshotCoverage is a snapshot's coverage runs with their rows, the
// project dirs its suites name (every layer) and whether it holds a
// results layer.
func SnapshotCoverage(ctx context.Context, s *store.Store, snapshot int64) (runs []CoverageRun, projects []string, results bool, err error) {
	all, err := s.Runs(ctx, snapshot)
	if err != nil {
		return nil, nil, false, err
	}
	seen := map[string]bool{}
	for _, r := range all {
		if !seen[r.Module.Dir] {
			seen[r.Module.Dir] = true
			projects = append(projects, r.Module.Dir)
		}
		results = results || r.Key.Layer == store.Results
		if r.Key.Layer != store.Coverage {
			continue
		}
		c := CoverageRun{Project: r.Module.Dir, Lang: r.Module.Lang, Suite: r.Suite.Name, Kind: r.Suite.Kind, Run: r.ID,
			OK: r.Status != store.RunError, Note: r.Note}
		if c.OK {
			rows, err := s.Coverage(ctx, r.ID)
			if err != nil {
				return nil, nil, false, err
			}
			c.Files = make(map[string]store.FileCoverage, len(rows))
			for _, row := range rows {
				c.Files[row.Path] = row
			}
		}
		runs = append(runs, c)
	}
	sort.Strings(projects)
	return runs, projects, results, nil
}

// ProjectOf is the project a file belongs to (design-monorepo §3 rule 4):
// the deepest project dir that holds it, else ".".
func ProjectOf(rel string, projects []string) string {
	best := "."
	for _, p := range projects {
		if p != "." && strings.HasPrefix(rel, p+"/") && len(p) > len(best) {
			best = p
		}
	}
	return best
}

// UnionOf is the union of one file version's rows: executable and hit
// lines, reported and taken units, each OR'ed. The granularity is the
// first row's that has units (a line-only tool adds lines, no units).
// JaCoCo branch counts union as a max: a line's taken units are its first
// k branches, so OR keeps the larger k (design-monorepo §8.2).
func UnionOf(rows []store.FileCoverage) store.FileCoverage {
	if len(rows) == 0 {
		return store.FileCoverage{}
	}
	out := rows[0]
	for _, r := range rows[1:] {
		if len(out.Units) == 0 && len(r.Units) > 0 || out.Granularity == "" {
			out.Granularity = r.Granularity
		}
		out.Exec, out.Hit = store.Or(out.Exec, r.Exec), store.Or(out.Hit, r.Hit)
		out.Units, out.Taken = store.Or(out.Units, r.Units), store.Or(out.Taken, r.Taken)
	}
	return out
}

// BranchCountMaxNote is the note of a file whose JaCoCo branch counts come
// from more than one suite.
const BranchCountMaxNote = "JaCoCo branch counts of a line covered by several suites union as a max: " +
	"coverage is understated when the suites took different branches of one line"

// branchCounted is whether more than one row has JaCoCo branch counts.
func branchCounted(rows []store.FileCoverage) bool {
	n := 0
	for _, r := range rows {
		if r.Granularity == footprint.GranBranchCount && len(r.Units) > 0 {
			n++
		}
	}
	return n > 1
}

// suites is the snapshot's coverage suites ("project suite", sorted): those
// the union reads, and the e2e ones shown apart.
func (c *covSource) suites() (union, e2e []string) {
	for i := range c.runs {
		r := &c.runs[i]
		if !r.OK {
			continue
		}
		if r.E2E() {
			e2e = append(e2e, r.Label())
		} else {
			union = append(union, r.Label())
		}
	}
	sort.Strings(union)
	sort.Strings(e2e)
	return union, e2e
}
