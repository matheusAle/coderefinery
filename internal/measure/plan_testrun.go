package measure

// The adapter the Go, JS/TS, Java and Rust plans share: internal/testrun's
// module plans (commands, reporters, footprint collectors) with every output
// under Env.Out, plus each language's coverage reader.

import (
	"os"
	"sort"

	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/testrun"
)

// fromTestrun is the Plan of testrun's module plan for env: steps, results,
// setup writes, collection and the footprint collector (PerTest only).
func fromTestrun(env Env, mp *testrun.ModulePlan) *Plan {
	p := &Plan{Tool: mp.Tool, Hint: mp.Hint, Results: mp.Results, Prepare: mp.Prepare, Collect: mp.Collect, Note: mp.Note}
	if p.Hint != "" {
		return p
	}
	for _, s := range mp.Steps {
		p.Steps = append(p.Steps, Step{Argv: s.Argv, Env: s.Env, Stdout: s.Stdout, Optional: s.Optional})
	}
	if env.Level.PerTest {
		p.Footprints = mp.Footprints
	}
	return p
}

// coverageOf turns a reader's per-file universe and executed set into the
// coverage layer: units keep the collector's ids, so the coverage and the
// footprints of a file share unit rows.
func coverageOf(tool, granularity string, files map[string]*footprint.File, ran map[string]*footprint.Covered) *Coverage {
	cov := &Coverage{Tool: tool, Granularity: granularity, Files: map[string]*CoverageFile{}}
	for rel, f := range files {
		cf := &CoverageFile{Granularity: f.Granularity, Lines: append([]int(nil), f.Lines...), Units: append([]footprint.Unit(nil), f.Units...)}
		if c := ran[rel]; c != nil {
			cf.Hit = append([]int(nil), c.Lines...)
			cf.Taken = append([]string(nil), c.Units...)
		}
		sort.Ints(cf.Lines)
		sort.Ints(cf.Hit)
		sort.Strings(cf.Taken)
		cov.Files[rel] = cf
	}
	return cov
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
