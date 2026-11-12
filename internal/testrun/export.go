package testrun

import (
	"os"
	"path/filepath"

	"github.com/matheusAle/coderefinery/internal/footprint"
)

// ModulePlan is one module's plan as internal/measure consumes it: the
// commands, reporters and collectors, with every output under the dir
// PlanModule was given. Building it only probes tools; setup writes and
// the removal of stale reports wait for Prepare.
type ModulePlan struct {
	Tool        string
	Hint        string // a missing tool or plugin: nothing can run
	Steps       []Step
	Results     string // JUnit file, dir of TEST-*.xml, or the go test -json capture
	Coverage    string // the main coverage report, "" without coverage
	Granularity string
	Prepare     func() error                   // setup writes (collector files, generated configs)
	Collect     func() error                   // copies reports written elsewhere into the output dir; nil when none
	Footprints  func() (*footprint.Doc, error) // per-test footprints; nil when the language has no collector
	Note        string                         // how the plan adapted to the project (one line)
}

// Step is one command of a ModulePlan, run in the module dir.
type Step struct {
	Argv     []string
	Env      []string
	Stdout   string // capture stdout here (go test -json)
	Optional bool   // a report step: its failure does not fail the module
}

// PlanModule plans one module (language as discover names it, dir
// absolute, files its selected source files) with every output under out.
func PlanModule(root, language, dir string, files []string, out string, coverage, footprints bool) *ModulePlan {
	return buildPlanAt(root, module{language: language, dir: dir, files: files}, Options{NoCoverage: !coverage, Footprints: footprints}, out).export()
}

// export is the plan as measure consumes it.
func (p *plan) export() *ModulePlan {
	mp := &ModulePlan{Tool: p.tool, Hint: p.hint, Results: p.results, Coverage: p.coverageRep, Granularity: p.granularity,
		Collect: p.collect, Footprints: p.footprints, Note: p.note}
	for _, s := range p.steps {
		mp.Steps = append(mp.Steps, Step{Argv: s.argv, Env: s.env, Stdout: s.goJSON, Optional: s.optional})
	}
	prepare := p.prepare
	mp.Prepare = func() error {
		// reports a previous run left (target/surefire-reports, nextest's
		// junit.xml, coverage files): a test since deleted must not come back
		for _, pattern := range p.cleanup {
			matches, _ := filepath.Glob(pattern)
			for _, m := range matches {
				_ = os.Remove(m)
			}
		}
		if err := os.MkdirAll(p.covDir(), 0o777); err != nil {
			return err
		}
		for _, fn := range prepare {
			if err := fn(); err != nil {
				return err
			}
		}
		return nil
	}
	return mp
}
