package measure

// The measure call of docs/design-monorepo.md §4 and §6: one (project,
// suite) and the command that runs it, wrapped by its runner's family
// (family.go), run from the project dir and stored as runs of the suite.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/matheusAle/coderefinery/internal/config"
	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/store"
)

// Call is one call: `measure [--project DIR] --suite NAME [--kind K]
// [--base REF] [--affected] [--gate [KEY=VALUE]] [--record] -- <command>`.
// Options.Call nil is the module path measure ran before suites, which
// only diff still takes (until R1 and R3).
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

// ErrNotYet is a valid call asking for what later phases build: --affected
// (P6) and --gate (P5) parse and validate, then stop here.
var ErrNotYet = errors.New("not implemented yet (P5/P6)")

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

// notYet is the error of a valid call that asks for a later phase.
func (c *Call) notYet() error {
	var flags []string
	if c.Affected {
		flags = append(flags, "--affected")
	}
	if c.Gate != nil {
		flags = append(flags, "--gate")
	}
	if len(flags) == 0 {
		return nil
	}
	return fmt.Errorf("measure %s: %w", strings.Join(flags, " and "), ErrNotYet)
}

// errorMsg is a config error without its source (the caller names --gate).
func errorMsg(err error) string {
	var ce *config.Error
	if errors.As(err, &ce) {
		return ce.Msg
	}
	return err.Error()
}

// callJob is what a job of a call carries beyond the module path's.
type callJob struct {
	call  *Call
	inv   runner.Invocation
	sha   string // the command's sha256 (runner.CommandSHA)
	suite int64  // the suite's store id; 0 until the store has it
}

// label names the job in progress lines and notes: "lang dir" on the
// module path, "project suite" for a call.
func (j *job) label() string {
	if j.call != nil {
		return j.call.call.Project + " " + j.call.call.Suite
	}
	return j.env.Module.Lang + " " + j.env.Module.Rel
}

// suiteID is the run key's suite: the call's, 0 on the module path.
func (j *job) suiteID() int64 {
	if j.call == nil {
		return 0
	}
	return j.call.suite
}

// callPlan is the job of a call: its runner's family plan at the asked
// level from the project dir, the module of the project and the runner's
// language, and the call's run options (suite name and command sha256,
// design-monorepo §11.1).
func callPlan(opts Options) (*job, error) {
	c := opts.Call
	inv := callInvocation(opts.Root, c)
	level := Level{Coverage: !opts.NoCoverage, PerTest: opts.PerTest}
	p := familyPlan(inv, level, runner.Selection{})
	if p.Hint == "" {
		p.Mutate = callMutate(inv)
		if level.PerTest && p.Footprints == nil && p.Missing[store.Footprints] == "" && p.Note == "" {
			p.Note = "no per-test footprints for " + inv.Runner.Name + " yet: level 0 data only"
		}
	}
	files, err := callFiles(opts, inv)
	if err != nil {
		return nil, err
	}
	m := Module{Lang: inv.Runner.Lang, Dir: inv.Dir, Rel: c.Project, Files: files}
	j := &job{env: Env{Root: opts.Root, Module: m, Out: filepath.Dir(inv.Results), Level: level, Verbose: opts.Verbose},
		plan: p, changed: true, call: &callJob{call: c, inv: inv, sha: runner.CommandSHA(c.Command)}}
	base := map[string]any{"suite": c.Suite, "command": j.call.sha}
	res, cov, fp := map[string]any{}, map[string]any{}, map[string]any{}
	for k, v := range base {
		res[k], cov[k], fp[k] = v, v, v
	}
	if opts.Repeat > 1 {
		res["repeat"] = opts.Repeat
	}
	for _, o := range []struct {
		to   *string
		from map[string]any
	}{{&j.opts.results, res}, {&j.opts.coverage, cov}, {&j.opts.footprints, fp}} {
		if *o.to, err = store.CanonicalJSON(o.from); err != nil {
			return nil, err
		}
	}
	return j, nil
}

// callFiles are the call's source files: those of the runner's language
// (every language for an opaque command) under the project dir, narrowed
// by the positionals (they only narrow mutation sites, design-monorepo
// §4.1). Mutants and --mutants --plan take their sites from them.
func callFiles(opts Options, inv runner.Invocation) ([]string, error) {
	files, err := SelectFiles(opts.Root, opts.Positionals, opts.Config.Paths.Include, opts.Config.Paths.Exclude)
	if err != nil {
		return nil, err
	}
	dir := discover.Resolve(inv.Dir)
	var out []string
	for _, f := range files {
		if !discover.IsRelativeTo(discover.Resolve(f), dir) {
			continue
		}
		if inv.Runner.Lang != runner.Opaque && discover.LanguageOf(f) != inv.Runner.Lang {
			continue
		}
		out = append(out, f)
	}
	return out, nil
}

// clearCallRaw empties the call's raw-output dir: the raw reports of other
// calls stay (design-monorepo §6.1).
func clearCallRaw(j *job) error {
	if err := os.RemoveAll(j.env.Out); err != nil {
		return err
	}
	return os.MkdirAll(j.env.Out, 0o777)
}

// removeCallRaw removes the call's raw-output dir, then each parent left
// empty up to the raw dir (other calls' raw outputs stay).
func removeCallRaw(root, out string) error {
	if err := os.RemoveAll(out); err != nil {
		return err
	}
	raw := filepath.Join(store.Dir(root), store.WorkDirName, "raw")
	for dir := filepath.Dir(out); len(dir) > len(raw) && strings.HasPrefix(dir, raw); dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil {
			break // not empty: another call's
		}
	}
	return nil
}

// storeSuite finds or creates the call's suite inside tx and takes the
// suite's other runs out of the snapshot (UnlinkSuite): the head
// snapshot holds one run set per (project, suite).
func (j *job) storeSuite(tx *store.Tx, snap, module int64, layers []store.Layer) error {
	if j.call == nil {
		return nil
	}
	c := j.call.call
	u, err := tx.Suite(module, c.Suite, j.call.inv.Runner.Name, c.Kind)
	if err != nil {
		return err
	}
	j.call.suite = u.ID
	return tx.UnlinkSuite(snap, u.ID, j.hash, layers)
}

// findSuite reads the call's suite id from the store (0 when the suite was
// never stored).
func (j *job) findSuite(ctx context.Context, s *store.Store) (store.Module, bool, error) {
	if s == nil {
		return store.Module{}, false, nil
	}
	mod, ok, err := s.FindModule(ctx, j.env.Module.Rel, j.env.Module.Lang)
	if err != nil || !ok || j.call == nil {
		return mod, ok, err
	}
	u, found, err := s.FindSuite(ctx, mod.ID, j.call.call.Suite)
	if err != nil || !found {
		return mod, false, err
	}
	j.call.suite = u.ID
	return mod, true, nil
}

// runCall measures one call (design-monorepo §6.1): its family plan from
// the project dir, reuse or run, the runs stored under (project, suite),
// mutants with the call's own command, then the head snapshot completed
// with the other suites.
func runCall(ctx context.Context, s *store.Store, tree *Tree, opts Options, rep *Report, stderr io.Writer) (*Report, error) {
	j, err := callPlan(opts)
	if err != nil {
		return nil, err
	}
	rep.Unmeasured = []Unmeasured{}
	if !opts.PlanOnly {
		if err := clearCallRaw(j); err != nil {
			return nil, err
		}
	}
	if err := resolveCallHash(ctx, s, tree, opts, j); err != nil {
		return nil, err
	}
	mr, err := measureModule(ctx, s, tree, opts, j, stderr, nil)
	if err != nil {
		return nil, err
	}
	rep.Modules = append(rep.Modules, mr)
	if !opts.PlanOnly {
		if err := finish(ctx, s, tree, opts, rep, []*job{j}, stderr, nil); err != nil {
			return nil, err
		}
	}
	rep.Exit = exitOf(rep, opts)
	return rep, nil
}
