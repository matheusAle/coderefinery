package measure

// The wrapping of cargo test and cargo nextest run (docs/design-monorepo.md
// §5.2), registered with the runner package; the builders live in
// internal/testrun beside the default Rust plan they share code with.

import (
	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/testrun"
)

func init() {
	runner.Register("cargo test", wrapRust)
	runner.Register("cargo nextest", wrapRust)
}

// wrapRust is runner.WrapFunc for the Rust runners. A per-test collector
// that cannot be set up degrades the call to coverage without footprints
// (testrun.WrapRust names the reason to a caller that asks it directly).
func wrapRust(inv runner.Invocation, level runner.Level, sel runner.Selection) (argv, env []string) {
	w, err := testrun.WrapRust(inv, level, sel)
	if err != nil && level.PerTest {
		level.PerTest = false
		w, err = testrun.WrapRust(inv, level, sel)
	}
	if err != nil {
		return inv.Argv, runner.Contract(inv.Results, inv.CoverageDir, sel.Tests)
	}
	return w.Argv, w.Env
}
