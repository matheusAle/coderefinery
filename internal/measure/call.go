package measure

// The measure call of docs/design-monorepo.md §4: one (project, suite) and
// the command that runs it. Day 0 freezes the call and validates it; the
// call model itself is P2, so a valid call stops at notYet.

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/matheusAle/coderefinery/internal/config"
	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/store"
)

// Call is one call: `measure [--project DIR] --suite NAME [--kind K]
// [--base REF] [--affected] [--gate [KEY=VALUE]] [--record] -- <command>`.
// Options.Call nil is the module path measure ran before suites.
type Call struct {
	Project  string   // the project dir, relative to the root ("." the root): its name and the command's working directory
	Suite    string   // the suite's name ([a-z0-9][a-z0-9_.-]*)
	Kind     string   // "" (inferred per file), store.KindUnit, store.KindIntegration or store.KindE2E
	Command  []string // the test command after --; never stored (the run key holds its sha256)
	Base     string   // --base REF: the baseline, the store's snapshot of merge-base(HEAD, REF)
	Affected bool     // --affected: only the tests the change can affect (needs Base)
	Gate     *Gate    // --gate: judge this (project, suite) against the gates; nil = off
	Record   bool     // --record: append this call's history line
}

// Gate is --gate.
type Gate struct {
	// Overrides are its KEY=VALUE arguments in order, keys below gates as
	// --set addresses them (coverage.min=80,
	// projects.packages/core.mutation.min=85); they beat every gates.*
	// level (design-monorepo §11.3).
	Overrides []string
}

// NeedsCall is the guidance of a measure missing --suite or its command
// (design-monorepo §4.3).
const NeedsCall = "measure needs --suite NAME and the test command after --, e.g. " +
	"coderefinery measure --suite unit -- npx vitest run (see the skill's Measure section)"

// validate checks the call (design-monorepo §4.3) against the root and
// the other options.
func (c *Call) validate(root string, o Options) error {
	kinds := map[string]bool{"": true, store.KindUnit: true, store.KindIntegration: true, store.KindE2E: true}
	switch {
	case !config.IsSuiteName(c.Suite):
		return &UsageError{fmt.Sprintf("--suite %q is not a suite name: [a-z0-9][a-z0-9_.-]*", c.Suite)}
	case len(c.Command) == 0:
		return &UsageError{NeedsCall}
	case !config.IsProjectDir(c.Project) || !discover.IsDir(filepath.Join(root, filepath.FromSlash(c.Project))):
		return &UsageError{fmt.Sprintf("--project %q is not a dir under the root", c.Project)}
	case !kinds[c.Kind]:
		return &UsageError{fmt.Sprintf("--kind needs unit, integration or e2e, got %q", c.Kind)}
	case c.Affected && c.Base == "":
		return &UsageError{"--affected needs --base REF"}
	case c.Kind == store.KindE2E && o.Mutants != "":
		return &UsageError{"--kind e2e is never mutated: drop --mutants (and --lines)"}
	case o.TestCommand != "":
		return &UsageError{"--test-command does not combine with --suite: the command after -- replaces it"}
	case o.Changed:
		return &UsageError{"--changed does not combine with --suite: use --base HEAD --affected"}
	case o.BaseBundle != "":
		return &UsageError{"--base-bundle does not combine with --suite: point --store at the baseline's store"}
	}
	if c.Gate != nil {
		cfg := o.Config
		for _, kv := range c.Gate.Overrides {
			if err := cfg.Set("gates." + kv); err != nil {
				return &UsageError{"--gate " + kv + ": " + errorMsg(err)}
			}
		}
		if err := cfg.Validate(); err != nil {
			return &UsageError{"--gate: " + err.Error()}
		}
	}
	return nil
}

// errorMsg is a config error without its source (the caller names --gate).
func errorMsg(err error) string {
	var ce *config.Error
	if errors.As(err, &ce) {
		return ce.Msg
	}
	return err.Error()
}

// notYet is Day 0's answer to a valid call: what it would run, and that
// running it is P2's.
func (c *Call) notYet() error {
	r, _ := runner.Recognise(c.Command)
	return fmt.Errorf("measure --suite is not implemented yet (P2): %s %s would run %s; without --suite, measure runs every module as before",
		c.Project, c.Suite, r)
}
