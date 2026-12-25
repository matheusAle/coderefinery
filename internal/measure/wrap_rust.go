package measure

// The cargo test and cargo nextest families (docs/design-monorepo.md
// §5.2, family.go); the builders live in internal/testrun beside the
// default Rust plan they share code with.

import (
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testrun"
)

// rustWrapPlan is the Rust families' plan: testrun.WrapRust's argv (the
// Check names cargo-nextest and, with coverage, cargo-llvm-cov when
// missing), its Prepare (the nextest tool config, the per-test runner),
// Collect aggregating the per-test profiles into the llvm-cov report, and
// the llvm-cov and footprint readers. A per-test collector that cannot be set
// up leaves the footprints Missing with the reason.
func rustWrapPlan(inv runner.Invocation, level Level, sel runner.Selection) *Plan {
	p := &Plan{Tool: "nextest", Results: inv.Results}
	if p.Hint = testrun.RustToolsHint(level.Coverage); p.Hint != "" {
		return p
	}
	p.Toolchain = rustToolchain(inv.Dir)
	w, err := testrun.WrapRust(inv, level, sel)
	if err != nil && level.PerTest {
		p.missing(store.Footprints, oneLine(err.Error())+" (level 0 data only)")
		level.PerTest = false
		w, err = testrun.WrapRust(inv, level, sel)
	}
	if err != nil {
		p.Hint = oneLine(err.Error())
		return p
	}
	p.Note = w.Note
	p.Steps = []Step{{Argv: w.Argv, Env: w.Env}}
	if w.ReportArgv != nil {
		p.Steps = append(p.Steps, Step{Argv: w.ReportArgv, Env: w.Env, Optional: true})
	}
	p.Prepare, p.Collect = w.Prepare, w.Aggregate
	if level.Coverage {
		p.Coverage = func() (*Coverage, error) {
			files, ran, err := footprint.RustCoverage(inv.Root, inv.Dir, w.Report)
			if err != nil {
				return nil, err
			}
			return coverageOf("cargo llvm-cov", footprint.GranRegion, files, ran), nil
		}
	}
	if level.PerTest && level.Coverage {
		p.Footprints = func() (*footprint.Doc, error) { return w.Footprints(inv.Root) }
	}
	return p
}
