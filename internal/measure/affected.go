package measure

// measure --base REF --affected (docs/design-monorepo.md §10): a call runs
// only the tests of its suite the change since the baseline can affect,
// through the baseline snapshot's repo-wide footprints, and carries the
// rest (impact.go). The suite runs whole, with the reason in a note, when
// the store holds no baseline (§11.4), when the baseline holds no run or no
// footprints of the suite, for an opaque command (§5.4), when the command
// changed, and when a root lockfile or workspace manifest changed; a build
// file (impact.full-run-on) in the suite's scope runs it whole too.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"

	"github.com/matheusAle/coderefinery/internal/change"
	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/impact"
	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/store"
)

// Baseline is a call's baseline of --base REF (docs/design-monorepo.md
// §10.1), located once per call: the --affected selection, the carry of
// the other suites and the gates (--gate) all judge against it.
type Baseline struct {
	MergeBase string       // merge-base(HEAD, REF)
	Base      *impact.Base // the merge base's snapshot, else an ancestor's; nil: the store has none
}

// locateBaseline is the call's baseline of --base ref (impact.Baseline); a
// ref git cannot resolve is a usage error.
func locateBaseline(ctx context.Context, s *store.Store, root, ref string) (*Baseline, error) {
	base, commit, err := impact.Baseline(ctx, s, root, ref)
	if err != nil && commit == "" {
		return nil, &UsageError{fmt.Sprintf("--base %s: %v", ref, err)}
	}
	return &Baseline{MergeBase: commit, Base: base}, err
}

// openAffected is impact mode for an --affected call: the call's baseline
// and the change set since its commit (nil, with a note, when the store has
// no baseline: the suite runs whole). A baseline holding footprints of the
// suite raises the call to --per-test, so the head can carry them and be
// the next call's baseline.
func openAffected(opts *Options, rep *Report, stderr io.Writer) (*impactMode, error) {
	c := opts.Call
	base, commit := rep.Baseline.Base, rep.Baseline.MergeBase
	say := func(note string) {
		rep.Notes = append(rep.Notes, note)
		if !opts.Quiet {
			fmt.Fprintln(stderr, note)
		}
	}
	if base == nil {
		say(fmt.Sprintf("affected: no snapshot of %s or of an ancestor in the store: the suite runs whole", impact.Short(commit)))
		return nil, nil
	}
	changes, err := change.ReadChanges(opts.Root, base.Commit)
	if err != nil {
		return nil, err
	}
	n := len(changes.Files) + len(changes.Deleted)
	of := ""
	if base.Commit != commit {
		of = fmt.Sprintf(" (ancestor of the merge base %s)", impact.Short(commit))
	}
	say(fmt.Sprintf("affected: baseline %s%s, %d changed %s", base.Short(), of, n, plural(n, "file", "files")))
	inv := callInvocation(opts.Root, c)
	if runs, ok := base.Suite(c.Project, inv.Runner.Lang, c.Suite); ok && runs.Has(store.Footprints) && !opts.PerTest && !opts.NoCoverage {
		opts.PerTest = true
		say("affected: the baseline has per-test footprints of the suite: measuring at --per-test")
	}
	return &impactMode{base: base, changes: changes}, nil
}

// wholeNote is the note of a job that runs whole instead of a selection:
// why ("" = the base never measured it).
func wholeNote(j *job, why string) string {
	if j.call == nil {
		if why == "" {
			return "impact: the base snapshot never measured this module: it runs whole"
		}
		return "impact: whole module: " + why
	}
	if why == "" {
		why = "the baseline has no run of this suite"
	}
	return "affected: the suite runs whole: " + why
}

// callScope is which changed paths concern a call's suite (impact.Input's
// Owns), or why the suite runs whole. A path concerns the suite when it
// lies in the project dir (but for a test file of another suite of the
// baseline: a project's dom tests are no helpers of its unit suite), when
// the baseline's run of the suite names it
// (a source file its repo-wide coverage reports, a test file of its
// results), when it is a new source file of the runner's language (the
// run's coverage may report it), or, for a file of no language (a build
// file, data) or a runner's or bundler's config (discover.IsToolConfig:
// no source, so impact.Select runs the suite whole for it), when it lies
// in a dir of a file the suite executed: an
// internal package's package.json runs its dependents' suites whole
// (impact.full-run-on), another project's does not.
func (im *impactMode) callScope(ctx context.Context, opts Options, j *job, runs impact.ModuleRuns) (func(string) bool, string, error) {
	if j.inv.Runner.Lang == runner.Opaque {
		return nil, "an opaque command is never trimmed", nil
	}
	if sha := commandOf(runs.Results.Key.Options); sha != "" && sha != j.call.sha {
		return nil, "the command differs from the baseline run's (a changed command is a new run)", nil
	}
	if p := im.rootChange(opts); p != "" {
		return nil, p + " changed (a root lockfile or workspace manifest runs every suite whole)", nil
	}
	named, ran := map[string]bool{}, map[string]bool{}
	if runs.Has(store.Coverage) {
		rows, err := im.base.Store.Coverage(ctx, runs.Coverage.ID)
		if err != nil {
			return nil, "", err
		}
		for _, r := range rows {
			named[r.Path] = true
			if r.Hit.Count() > 0 {
				for d := path.Dir(r.Path); d != "." && d != "/"; d = path.Dir(d) {
					ran[d] = true
				}
			}
		}
	}
	others, err := im.testFiles(ctx, runs.Results.ID)
	if err != nil {
		return nil, "", err
	}
	if runs.Has(store.Results) {
		tests, err := im.base.Store.Tests(ctx, runs.Results.ID)
		if err != nil {
			return nil, "", err
		}
		for _, t := range tests {
			if t.File != "" {
				named[t.File] = true
			}
		}
	}
	prefix, lang := modulePrefix(j.env.Module.Rel), j.env.Module.Lang
	return func(p string) bool {
		switch {
		case named[p]:
			return true
		case discover.IsTestFile(p):
			return strings.HasPrefix(p, prefix) && !others[p]
		case strings.HasPrefix(p, prefix):
			return true
		case discover.LanguageOf(p) == "" || discover.IsToolConfig(p): // a build file or a runner's config
			return ran[path.Dir(p)]
		}
		f := im.changes.Files[p]
		return f != nil && f.Whole && discover.LanguageOf(p) == lang
	}, "", nil
}

// testFiles are the test files the baseline's results runs name, but for
// the run own.
func (im *impactMode) testFiles(ctx context.Context, own int64) (map[string]bool, error) {
	runs, err := im.base.Store.Runs(ctx, im.base.Snap.ID)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, r := range runs {
		if r.Key.Layer != store.Results || r.ID == own {
			continue
		}
		tests, err := im.base.Store.Tests(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		for _, t := range tests {
			if t.File != "" {
				out[t.File] = true
			}
		}
	}
	return out, nil
}

// staleReuse is the changed build file a stored run of the call's suite
// did not fold into its input hash (design-monorepo §6.3, G2: a file the
// suite loads but never executes): a root build file, or an
// impact.full-run-on file in the suite's scope. Under --affected such a
// suite runs whole rather than being reused ("" when none changed).
func (im *impactMode) staleReuse(ctx context.Context, opts Options, j *job) (string, error) {
	runs, ok := im.runsOf(j)
	if !ok {
		return "", nil
	}
	owns, why, err := im.callScope(ctx, opts, j, runs)
	if err != nil || why != "" {
		return im.rootChange(opts), err
	}
	var paths []string
	for p := range im.changes.Files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	cfg, rel := opts.Config.Impact, j.env.Module.Rel
	for _, p := range paths {
		if owns(p) && !impact.Matches(cfg.Ignore, rel, p) && impact.Matches(cfg.FullRunOn, rel, p) {
			return p, nil
		}
	}
	return "", nil
}

// rootChange is the first changed root input (measure.inputs: lockfiles,
// workspace manifests) or root build file (impact.full-run-on at the
// root), impact.ignore applied; "" when none changed.
func (im *impactMode) rootChange(opts Options) string {
	var paths []string
	for p, f := range im.changes.Files {
		paths = append(paths, p)
		if f.OldPath != "" && f.OldPath != p {
			paths = append(paths, f.OldPath)
		}
	}
	for p := range im.changes.Deleted {
		paths = append(paths, p)
	}
	first := ""
	for _, p := range paths {
		if impact.Matches(opts.Config.Impact.Ignore, ".", p) {
			continue
		}
		root := contains(opts.Config.Measure.Inputs, p) || path.Dir(p) == "." && impact.Matches(opts.Config.Impact.FullRunOn, ".", p)
		if root && (first == "" || p < first) {
			first = p
		}
	}
	return first
}

// commandOf is the command sha256 a call's run options hold ("" when they
// hold none: a run of diff's module path).
func commandOf(options string) string {
	var o struct {
		Command string `json:"command"`
	}
	if json.Unmarshal([]byte(options), &o) != nil {
		return ""
	}
	return o.Command
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
