// Package assay is `coderefinery assay` (docs/design-cli.md §2.3): the code
// quality of the working tree, judged from source plus what measure stored.
// It never runs tests. Sections (--only, default all):
//
//   - crap: CRAP per function (crapper's readers and formula); coverage
//     comes from the store's coverage layer, read the way crapper reads its
//     reports (coverage.go). TS/JS React components and hooks are split
//     into their entries (design-react §3) unless react.split is false.
//     Without coverage a function offends at CC ≥ thresholds.crap.
//   - dry: dryer's function pairs (source files; test-file pairs are
//     refine's dup-test).
//   - jsx: duplicated JSX subtrees (dry's JSX engine).
//   - react: component and hook metrics over their limits, and the runtime
//     renders when measure stored them.
//
// Findings get line-free keys (internal/findings) and are written, with the
// sections it could not judge, onto the working tree's snapshot in one
// transaction; findings of sections out of --only scope are kept.
package assay

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/decisions"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// Sections, in report order.
const (
	SectionCrap  = "crap"
	SectionDry   = "dry"
	SectionJSX   = "jsx"
	SectionReact = "react"
)

// Sections is every section, in report order.
var Sections = []string{SectionCrap, SectionDry, SectionJSX, SectionReact}

// sectionKinds is the finding kinds each section writes.
var sectionKinds = map[string]findings.Kind{SectionCrap: findings.Crap, SectionDry: findings.Dup, SectionJSX: findings.JSX,
	SectionReact: findings.React}

// SectionKinds is the finding kinds each assay section writes, by section
// name.
func SectionKinds() map[string][]findings.Kind {
	out := make(map[string][]findings.Kind, len(sectionKinds))
	for name, k := range sectionKinds {
		out[name] = []findings.Kind{k}
	}
	return out
}

// Options is a parsed `coderefinery assay`.
type Options struct {
	Root        string // absolute
	Config      config.Config
	Positionals []string
	Only        []string // nil: every section
	Changed     bool     // list only findings in files changed in the working tree
	Base        string   // list only findings in files changed since the merge base with Base
	ReportOnly  bool
	Tool        string // coderefinery version recorded in the store
	Store       string // the store's file (--store resolved); "" = <root>/.coderefinery/coderefinery.db
	Now         func() time.Time
	Stderr      io.Writer
}

// UsageError is a bad flag value (exit 1).
type UsageError struct{ Msg string }

func (e *UsageError) Error() string { return e.Msg }

// Result is what assay judged.
type Result struct {
	Snapshot  store.Snapshot
	Sections  []string           // in scope, report order
	Findings  []findings.Finding // shown: in scope and, with --changed/--base, in changed files; worst first
	NotJudged []report.NotJudged
	Crap      CrapSummary
	Dry       PairSummary
	JSX       PairSummary
	React     ReactSummary
	Scoped    string // "" or what --changed/--base listed ("changed files", "changed since main")
	// NotRun is the test files no stored suite's results name (advice,
	// design-monorepo §13.3 G1): never gating, never changing Exit.
	NotRun []string
	Exit   int

	decisions *decisions.Set // who accepted which finding and why, for the text notes
}

// Run assays the tree at opts.Root and stores the findings.
func Run(ctx context.Context, opts Options) (*Result, error) {
	sections, err := scope(opts.Only)
	if err != nil {
		return nil, err
	}
	if opts.Changed && opts.Base != "" {
		return nil, &UsageError{"--changed and --base exclude each other"}
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	root := discover.Resolve(opts.Root)
	opts.Root = root
	tree, err := measure.ReadTree(root)
	if err != nil {
		return nil, err
	}
	s, err := store.Open(ctx, root, store.Options{Tool: opts.Tool, Now: opts.Now, Path: opts.Store})
	if err != nil {
		return nil, err
	}
	defer s.Close()
	if moved := s.Rebuilt(); moved != "" && opts.Stderr != nil {
		fmt.Fprintf(opts.Stderr, "coderefinery: the store was unreadable, moved to %s and rebuilt\n", moved)
	}
	w := &work{opts: opts, root: root, tree: tree, s: s}
	if w.cov, err = loadCoverage(ctx, s, tree); err != nil {
		return nil, err
	}
	res := &Result{Sections: sections}
	var fs []findings.Finding
	var njs []report.NotJudged
	var scored *sectionOut // the crap section's rows, nil when out of --only
	analyzed := map[string]bool{}
	for _, sec := range sections {
		out, err := w.section(ctx, sec, res)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", sec, err)
		}
		fs = append(fs, out.findings...)
		njs = append(njs, out.notJudged...)
		for _, f := range out.files {
			analyzed[f] = true
		}
		if sec == SectionCrap {
			scored = &out
		}
	}
	if err := fillAll(fs); err != nil {
		return nil, err
	}
	if res.Snapshot, err = w.write(ctx, sections, fs, njs, analyzed, scored); err != nil {
		return nil, err
	}
	if res.decisions, err = decisions.Load(ctx, s, opts.Now()); err != nil {
		return nil, err
	}
	res.decisions.Apply(fs)
	runsOf := res.Snapshot.ID
	if w.cov.snap != nil {
		runsOf = w.cov.snap.ID
	}
	if res.NotRun, err = NotRunBySuite(ctx, s, root, runsOf, opts.Config.Paths.Exclude); err != nil {
		return nil, err
	}
	shown, scoped, err := w.changedOnly(fs)
	if err != nil {
		return nil, err
	}
	findings.Sort(shown)
	res.Findings, res.NotJudged, res.Scoped = shown, njs, scoped
	res.Exit = report.Exit(shown, njs, required(opts, njs), opts.ReportOnly)
	return res, nil
}

// scope validates --only.
func scope(only []string) ([]string, error) {
	if len(only) == 0 {
		return Sections, nil
	}
	var out []string
	for _, sec := range Sections {
		if slices.Contains(only, sec) {
			out = append(out, sec)
		}
	}
	for _, o := range only {
		if !slices.Contains(Sections, o) {
			return nil, &UsageError{fmt.Sprintf("--only: unknown section %q (one of %s)", o, strings.Join(Sections, ","))}
		}
	}
	return out, nil
}

// required is gates.require plus, for sections named with --only, the
// layers they missed: asking for a section by name requires its data
// (shared with refine).
func required(opts Options, njs []report.NotJudged) []string {
	out := append([]string(nil), opts.Config.Gates.Require...)
	for _, nj := range njs {
		if slices.Contains(opts.Only, nj.Section) {
			for _, l := range nj.Missing {
				out = append(out, string(l))
			}
		}
	}
	return out
}

// work is one run's shared state.
type work struct {
	opts   Options
	root   string
	tree   *measure.Tree
	s      *store.Store
	cov    *covSource
	tsDone bool
	ts     tsAnalysis // React analysis of the selected TS/JS files, shared by crap, jsx and react
}

// call is the (project, suite) of the snapshot assay reads (the coverage
// snapshot, else the working tree's), for the measure hint of a section it
// cannot judge; the zero Call when the snapshot holds several, or none.
func (w *work) call(ctx context.Context) (report.Call, error) {
	snap := w.cov.snap
	if snap == nil {
		cur, ok, err := w.s.FindSnapshot(ctx, w.tree.Commit, w.tree.Hash)
		if err != nil || !ok {
			return report.Call{}, err
		}
		snap = &cur
	}
	runs, err := w.s.Runs(ctx, snap.ID)
	if err != nil {
		return report.Call{}, err
	}
	return report.CallOf(runs), nil
}

// sectionOut is what one section produced. files are the repo-relative
// files it analyzed: stored findings of the section that name none of them
// are kept (a positional narrowed the run).
type sectionOut struct {
	findings  []findings.Finding
	notJudged []report.NotJudged
	files     []string
	crap      []store.CrapRow // crap: every scored function (store.CrapRow), offenders or not
}

func (w *work) section(ctx context.Context, sec string, res *Result) (sectionOut, error) {
	switch sec {
	case SectionCrap:
		return w.crap(ctx, res)
	case SectionDry:
		return w.dry(res)
	case SectionJSX:
		return w.jsx(res)
	}
	return w.react(ctx, res)
}

func fillAll(fs []findings.Finding) error {
	for i := range fs {
		if err := fs[i].Fill(); err != nil {
			return err
		}
	}
	return nil
}

// write replaces assay's findings of the working tree's snapshot: the
// in-scope sections' findings and not-judged rows are this run's; out of
// scope ones, and in-scope findings that name no analyzed file, are kept.
//
// scored (nil when crap is out of scope) is the crap section's scored
// functions: they replace the snapshot's rows of the files it analyzed,
// every row when no positional narrowed the run.
func (w *work) write(ctx context.Context, sections []string, fs []findings.Finding, njs []report.NotJudged,
	analyzed map[string]bool, scored *sectionOut) (store.Snapshot, error) {
	inScope := map[findings.Kind]bool{}
	for _, sec := range sections {
		inScope[sectionKinds[sec]] = true
	}
	var snap store.Snapshot
	err := w.s.Update(ctx, func(tx *store.Tx) error {
		var err error
		if snap, err = tx.Snapshot(w.tree.Commit, w.tree.Hash, w.tree.Dirty); err != nil {
			return err
		}
		all := append([]findings.Finding(nil), fs...)
		old, err := w.s.Findings(ctx, snap.ID)
		if err != nil {
			return err
		}
		keys := map[findings.Key]bool{}
		for _, f := range fs {
			keys[f.Key] = true
		}
		for _, f := range old {
			if f.Layer == findings.Assay && !keys[f.Key] && (!inScope[f.Kind] || !touches(f, analyzed)) {
				all = append(all, f)
			}
		}
		rows := report.ToStore(njs)
		oldNJ, err := w.s.NotJudged(ctx, snap.ID)
		if err != nil {
			return err
		}
		for _, nj := range oldNJ {
			if nj.Layer == findings.Assay && !slices.Contains(sections, nj.Section) {
				rows = append(rows, nj)
			}
		}
		if scored != nil {
			if err := tx.WriteCrapRows(snap.ID, scored.crap, scored.files, len(w.opts.Positionals) == 0); err != nil {
				return err
			}
		}
		return tx.WriteFindings(snap.ID, findings.Assay, all, rows)
	})
	if err != nil {
		return snap, err
	}
	stored, _, err := w.s.FindSnapshot(ctx, w.tree.Commit, w.tree.Hash)
	return stored, err
}

// files is the repo-relative files a finding names: its file and, for a
// pair, both sides.
func files(f findings.Finding) []string {
	out := []string{f.File}
	var pair struct {
		A, B *struct {
			File string `json:"file"`
		}
	}
	if decode(f.Detail, &pair) == nil {
		for _, side := range []*struct {
			File string `json:"file"`
		}{pair.A, pair.B} {
			if side != nil && side.File != "" && side.File != f.File {
				out = append(out, side.File)
			}
		}
	}
	return out
}

func touches(f findings.Finding, set map[string]bool) bool {
	for _, file := range files(f) {
		if set[file] {
			return true
		}
	}
	return false
}

// changedOnly is the findings to list: all of them, or with --changed /
// --base those naming a changed file (the math used the whole tree).
func (w *work) changedOnly(fs []findings.Finding) ([]findings.Finding, string, error) {
	if !w.opts.Changed && w.opts.Base == "" {
		return fs, "", nil
	}
	var changed []string
	var err error
	scoped := "changed files"
	if w.opts.Base != "" {
		changed, err = discover.ChangedSince(w.root, w.opts.Base)
		scoped = "changed since " + w.opts.Base
	} else {
		changed, err = discover.ChangedFiles(w.root)
	}
	if err != nil {
		return nil, "", err
	}
	set := map[string]bool{}
	for _, f := range changed {
		if rel, ok := discover.RelativeTo(f, w.root); ok {
			set[rel] = true
		}
	}
	out := []findings.Finding{}
	for _, f := range fs {
		if touches(f, set) {
			out = append(out, f)
		}
	}
	return out, scoped, nil
}

// selected is the section's files: the selection (positionals, else
// paths.include) minus paths.exclude, as repo-relative paths and the
// absolute ones the engines take.
func (w *work) selected(sel func(positionals []string) ([]string, error)) (abs, rel []string, err error) {
	positionals := w.opts.Positionals
	if len(positionals) == 0 {
		positionals = w.opts.Config.Paths.Include
	}
	files, err := sel(positionals)
	if err != nil {
		return nil, nil, err
	}
	for _, f := range files {
		f = discover.Resolve(f)
		r, ok := discover.RelativeTo(f, w.root)
		if !ok || measure.Excluded(r, w.opts.Config.Paths.Exclude) {
			continue
		}
		abs, rel = append(abs, f), append(rel, r)
	}
	return abs, rel, nil // in the selection's order: the engines' pairing order depends on it
}
