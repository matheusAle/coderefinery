package diff

// `coderefinery diff` end to end (docs/design-cli.md §2.6, §4.4): resolve
// the base commit, make sure both snapshots are measured and judged, read
// them, classify, append a history line.
//
// Where the base snapshot comes from, first match wins:
//  1. the project's store: a clean, complete snapshot of the base commit
//     that assay and refine judged (history lines, or finding rows);
//  2. --base-bundle FILE|URL: a gzipped single-snapshot store (export
//     --bundle), unpacked into .coderefinery/work/basestore/;
//  3. .coderefinery/work/basestore/ left by an earlier diff of the same
//     base, tool and config;
//  4. a temporary checkout: `git worktree add` of the base commit at
//     .coderefinery/work/base, seeded with the store's snapshot of that
//     commit when there is one (measure then reuses its runs), measured,
//     assayed and refined there with the head's config, bundled into
//     basestore/ and removed (`git worktree remove`, then ClearWork).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/matheusAle/coderefinery/internal/assay"
	"github.com/matheusAle/coderefinery/internal/change"
	"github.com/matheusAle/coderefinery/internal/config"
	"github.com/matheusAle/coderefinery/internal/decisions"
	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/export"
	"github.com/matheusAle/coderefinery/internal/findings"
	"github.com/matheusAle/coderefinery/internal/history"
	"github.com/matheusAle/coderefinery/internal/impact"
	"github.com/matheusAle/coderefinery/internal/measure"
	"github.com/matheusAle/coderefinery/internal/refine"
	"github.com/matheusAle/coderefinery/internal/report"
	"github.com/matheusAle/coderefinery/internal/store"
)

// Options is a parsed `coderefinery diff`.
type Options struct {
	Root       string // absolute
	Config     config.Config
	Base       string // ref; "" = config diff.base (falling back to main)
	BaseGiven  bool   // --base was given (no fallback)
	BaseBundle string // file or URL
	NoMeasure  bool
	ReportOnly bool
	Tool       string
	Store      string // the head's store file (--store resolved); "" = <root>/.coderefinery/coderefinery.db
	Mutator    measure.Mutator
	Verbose    bool
	Quiet      bool
	Stderr     io.Writer
	Now        func() time.Time
	Client     *http.Client // bundle GET; nil = http.DefaultClient
}

// UsageError is a bad flag value or an impossible request (exit 1).
type UsageError struct{ Msg string }

func (e *UsageError) Error() string { return e.Msg }

// Base sources.
const (
	FromStore    = "store"
	FromBundle   = "bundle"
	FromCache    = "cache"
	FromCheckout = "checkout"
)

// Result is a finished diff.
type Result struct {
	Ref        string           `json:"ref"`         // what --base named
	BaseCommit string           `json:"base_commit"` // merge-base(HEAD, ref)
	BaseFrom   string           `json:"base_from"`   // store, bundle, cache or checkout ("" when none)
	Base       *report.Snapshot `json:"base"`
	Head       *report.Snapshot `json:"head"`
	Outcome    *Outcome         `json:"ratchet"`
	Hint       string           `json:"hint,omitempty"` // why the diff could not judge, and what to run
	Exit       int              `json:"exit"`
	// HeadNotJudged is the head snapshot's not-judged sections (the
	// envelope's not_judged); Outcome.NotJudged compares both sides.
	HeadNotJudged []report.NotJudged `json:"-"`
}

// Run diffs the working tree at opts.Root against its base.
func Run(ctx context.Context, opts Options) (*Result, error) {
	if opts.Stderr == nil {
		opts.Stderr = io.Discard
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	root := discover.Resolve(opts.Root)
	opts.Root = root
	if inside, err := change.Git(root, "rev-parse", "--is-inside-work-tree"); err != nil || strings.TrimSpace(inside) != "true" {
		return nil, &UsageError{"diff needs a git repository: " + root + " is not inside one"}
	}
	ref, commit, err := resolveBase(root, opts)
	if err != nil {
		return nil, err
	}
	res := &Result{Ref: ref, BaseCommit: commit}
	d := &run{opts: opts, root: root, commit: commit}
	local, err := store.Open(ctx, root, store.Options{Tool: opts.Tool, Now: opts.Now, Path: opts.Store})
	if err != nil {
		return nil, err
	}
	defer local.Close()
	d.local = local

	base, err := d.locateBase(ctx)
	if err != nil {
		return nil, err
	}
	levels, err := d.levels(ctx, base)
	if err != nil {
		return nil, err
	}
	if base == nil && !opts.NoMeasure { // the base first: the head is measured against it (impact mode)
		if base, err = d.checkout(ctx, levels); err != nil {
			return nil, err
		}
	}
	if base != nil {
		defer base.close()
	}
	if exit, err := d.judgeHead(ctx, levels, base); err != nil || exit != 0 {
		res.Exit = exit
		return res, err
	}
	if base == nil { // --no-measure
		res.Hint = "the base commit " + short(commit) + " has no judged snapshot in the store: run diff without --no-measure, or pass --base-bundle"
		res.Exit = report.ExitNotJudged
		if opts.ReportOnly {
			res.Exit = report.ExitOK
		}
		return res, nil
	}
	res.BaseFrom = base.from
	res.Base = report.SnapshotOf(base.snap)

	tree, err := measure.ReadTree(root)
	if err != nil {
		return nil, err
	}
	headSnap, ok, err := local.FindSnapshot(ctx, tree.Commit, tree.Hash)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("diff: assay and refine stored no snapshot for the working tree")
	}
	res.Head = report.SnapshotOf(headSnap)
	headSide, err := ReadSide(ctx, local, headSnap)
	if err != nil {
		return nil, err
	}
	res.HeadNotJudged = headSide.NotJudged
	baseSide, err := ReadSide(ctx, base.s, base.snap)
	if err != nil {
		return nil, err
	}
	changes, err := change.ReadChanges(root, commit)
	if err != nil {
		return nil, err
	}
	set, err := decisions.Load(ctx, local, opts.Now())
	if err != nil {
		return nil, err
	}
	th := opts.Config.Thresholds
	res.Outcome = Classify(Input{Base: baseSide, Head: headSide, Changes: changes, Decisions: set,
		Worsened: opts.Config.Ratchet.Worsened, Require: opts.Config.Gate.Require,
		Labels: DefaultLabels(th.Crap, th.Dry, th.JSX)})
	res.Exit = res.Outcome.Exit
	if opts.ReportOnly {
		res.Exit = report.ExitOK
	}
	if err := appendHistory(ctx, local, headSnap, opts.Tool, res.Outcome); err != nil {
		return nil, err
	}
	return res, nil
}

// resolveBase is the ref and merge-base(HEAD, ref). Without --base the
// config's diff.base is used, and when that is the default origin/main
// and does not resolve, main.
func resolveBase(root string, opts Options) (string, string, error) {
	ref := opts.Base
	if ref == "" {
		ref = opts.Config.Diff.Base
	}
	commit, err := change.MergeBase(root, ref)
	if err != nil && !opts.BaseGiven && ref == "origin/main" {
		if c, err2 := change.MergeBase(root, "main"); err2 == nil {
			return "main", c, nil
		}
	}
	if err != nil {
		return "", "", fmt.Errorf("diff: no merge base with %s (%v); name the base with --base REF", ref, err)
	}
	return ref, commit, nil
}

type run struct {
	opts   Options
	root   string
	commit string
	local  *store.Store
	seed   *store.Snapshot // the store's unjudged snapshot of the base commit
}

// baseStore is the base snapshot and the store holding it.
type baseStore struct {
	s     *store.Store
	snap  store.Snapshot
	from  string
	owned bool // opened here: close it
}

func (b *baseStore) close() {
	if b.owned {
		b.s.Close()
	}
}

// locateBase finds the base snapshot without measuring (nil when it
// needs a checkout).
func (d *run) locateBase(ctx context.Context) (*baseStore, error) {
	snap, ok, err := cleanSnapshot(ctx, d.local, d.commit)
	if err != nil {
		return nil, err
	}
	if ok {
		judged, err := assayedAndRefined(ctx, d.local, snap)
		if err != nil {
			return nil, err
		}
		if judged {
			return &baseStore{s: d.local, snap: snap, from: FromStore}, nil
		}
		d.seed = &snap
	}
	if d.opts.BaseBundle != "" {
		fmt.Fprintf(d.opts.Stderr, "diff: base from bundle %s\n", d.opts.BaseBundle)
		if err := store.ClearWork(d.root, store.BaseStore); err != nil {
			return nil, err
		}
		if err := export.ReadBundle(ctx, d.opts.BaseBundle, store.DBPath(store.BaseStore.Path(d.root)), d.opts.Client); err != nil {
			return nil, err
		}
		b, err := d.openBaseStore(ctx, FromBundle)
		if err != nil {
			return nil, err
		}
		if b.snap.Commit != d.commit {
			b.close()
			return nil, &UsageError{fmt.Sprintf("--base-bundle holds a snapshot of %s, but the merge base is %s",
				short(b.snap.Commit), short(d.commit))}
		}
		return b, nil
	}
	if cached, ok := d.readCacheKey(); ok && cached == d.cacheKey() {
		b, err := d.openBaseStore(ctx, FromCache)
		if err == nil && b.snap.Commit == d.commit {
			fmt.Fprintf(d.opts.Stderr, "diff: base %s from the last diff's checkout\n", short(d.commit))
			return b, nil
		}
		if err == nil {
			b.close()
		}
	}
	return nil, nil
}

// cleanSnapshot is the newest complete, clean snapshot of commit.
func cleanSnapshot(ctx context.Context, s *store.Store, commit string) (store.Snapshot, bool, error) {
	snaps, err := s.Snapshots(ctx)
	if err != nil {
		return store.Snapshot{}, false, err
	}
	for _, snap := range snaps {
		if snap.Commit == commit && !snap.Dirty && snap.Complete {
			return snap, true, nil
		}
	}
	return store.Snapshot{}, false, nil
}

// assayedAndRefined reports whether both judging layers ran on snap: a
// history line of each for its (commit, tree), or stored rows of each.
func assayedAndRefined(ctx context.Context, s *store.Store, snap store.Snapshot) (bool, error) {
	ran := map[findings.Layer]bool{}
	lines, err := s.History(ctx)
	if err != nil {
		return false, err
	}
	for _, l := range lines {
		if l.Commit == snap.Commit && l.Tree == snap.Tree && (l.Event == history.Assay || l.Event == history.Refine) {
			ran[findings.Layer(l.Event)] = true // the event names are the layers'
		}
	}
	fs, err := s.Findings(ctx, snap.ID)
	if err != nil {
		return false, err
	}
	for _, f := range fs {
		ran[f.Layer] = true
	}
	njs, err := s.NotJudged(ctx, snap.ID)
	if err != nil {
		return false, err
	}
	for _, nj := range njs {
		ran[nj.Layer] = true
	}
	return ran[findings.Assay] && ran[findings.Refine], nil
}

// openBaseStore opens basestore/ and its one snapshot.
func (d *run) openBaseStore(ctx context.Context, from string) (*baseStore, error) {
	s, err := store.Open(ctx, store.BaseStore.Path(d.root), store.Options{Tool: d.opts.Tool, Now: d.opts.Now})
	if err != nil {
		return nil, err
	}
	snaps, err := s.Snapshots(ctx)
	if err != nil || len(snaps) != 1 {
		s.Close()
		if err == nil {
			err = fmt.Errorf("diff: the base store holds %d snapshots, want 1", len(snaps))
		}
		return nil, err
	}
	return &baseStore{s: s, snap: snaps[0], from: from, owned: true}, nil
}

// levels is what measure collects on each side: the layers of the base
// snapshot when it is known, else those of the working tree's last
// snapshot, else level 0.
func (d *run) levels(ctx context.Context, base *baseStore) (map[store.Layer]bool, error) {
	if base != nil {
		return layersOf(ctx, base.s, base.snap)
	}
	tree, err := measure.ReadTree(d.root)
	if err != nil {
		return nil, err
	}
	snap, ok, err := d.local.FindSnapshot(ctx, tree.Commit, tree.Hash)
	if err != nil || !ok {
		return map[store.Layer]bool{}, err
	}
	return layersOf(ctx, d.local, snap)
}

func layersOf(ctx context.Context, s *store.Store, snap store.Snapshot) (map[store.Layer]bool, error) {
	runs, err := s.Runs(ctx, snap.ID)
	if err != nil {
		return nil, err
	}
	out := map[store.Layer]bool{}
	for _, r := range runs {
		out[r.Key.Layer] = true
	}
	return out, nil
}

// judgeHead measures the working tree at levels (unless --no-measure),
// then assays and refines it. A nonzero exit is measure's "cannot measure".
func (d *run) judgeHead(ctx context.Context, levels map[store.Layer]bool, base *baseStore) (int, error) {
	if !d.opts.NoMeasure {
		if exit, err := d.measure(ctx, d.root, levels, base); err != nil || exit != 0 {
			return exit, err
		}
	}
	return 0, d.judge(ctx, d.root)
}

// measure runs measure on root at levels, on diff's module path
// (measure.RunDiff: diff has no call to repeat); its report goes to stderr.
func (d *run) measure(ctx context.Context, root string, levels map[store.Layer]bool, base *baseStore) (int, error) {
	opts := measure.Options{Root: root, Config: d.opts.Config, PerTest: levels[store.Footprints], Renders: levels[store.Renders],
		Verbose: d.opts.Verbose, Quiet: d.opts.Quiet, Tool: d.opts.Tool, Store: d.storeOf(root), Stderr: d.opts.Stderr,
		Mutator: d.opts.Mutator, Repeat: 1, TimeoutFactor: 10, MinTimeout: 2}
	if levels[store.Mutants] {
		opts.Mutants = measure.MutantsChanged
	}
	if base != nil { // impact mode: run only what the change can affect, carry the rest from the base
		b, err := impact.NewBase(ctx, base.s, base.snap, base.from)
		if err != nil {
			return 0, err
		}
		opts.BaseFrom = b
	}
	rep, err := measure.RunDiff(ctx, opts)
	if err != nil {
		return 0, err
	}
	if !d.opts.Quiet {
		rep.WriteText(d.opts.Stderr)
	}
	return rep.Exit, nil
}

// storeOf is the store file of root: the head's is --store's, a base
// checkout keeps its own default store.
func (d *run) storeOf(root string) string {
	if root == d.root {
		return d.opts.Store
	}
	return ""
}

// judge runs assay and refine on root (their reports are not printed:
// the diff is the report).
func (d *run) judge(ctx context.Context, root string) error {
	if _, err := assay.Run(ctx, assay.Options{Root: root, Config: d.opts.Config, Tool: d.opts.Tool, Store: d.storeOf(root),
		Now: d.opts.Now, Stderr: d.opts.Stderr}); err != nil {
		return fmt.Errorf("assay %s: %w", root, err)
	}
	res, err := refine.Run(ctx, refine.Options{Root: root, Config: d.opts.Config, Tool: d.opts.Tool, Store: d.storeOf(root),
		Now: d.opts.Now, Stderr: d.opts.Stderr})
	if err != nil {
		return fmt.Errorf("refine %s: %w", root, err)
	}
	if d.opts.Verbose {
		for _, n := range res.Notes {
			fmt.Fprintln(d.opts.Stderr, n)
		}
	}
	return nil
}

// cacheKey names what a checkout measured: the base commit, the tool and
// the config (thresholds change findings).
func (d *run) cacheKey() string {
	raw, _ := json.Marshal(d.opts.Config)
	sum := sha256.Sum256(raw)
	return d.commit + " " + d.opts.Tool + " " + hex.EncodeToString(sum[:8])
}

func cacheKeyPath(root string) string { return filepath.Join(store.BaseStore.Path(root), "key") }

func (d *run) readCacheKey() (string, bool) {
	raw, err := os.ReadFile(cacheKeyPath(d.root))
	return strings.TrimSpace(string(raw)), err == nil
}

// checkout measures the base commit in a temporary git worktree and keeps
// its snapshot in basestore/.
func (d *run) checkout(ctx context.Context, levels map[store.Layer]bool) (*baseStore, error) {
	wt := store.Base.Path(d.root)
	fmt.Fprintf(d.opts.Stderr, "diff: measuring the base %s in a temporary checkout (%s); slow, kept for the next diff\n",
		short(d.commit), wt)
	if err := d.removeWorktree(); err != nil {
		return nil, err
	}
	if err := store.ClearWork(d.root, store.BaseStore); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(wt), 0o777); err != nil {
		return nil, err
	}
	if _, err := change.Git(d.root, "worktree", "add", "--detach", "--quiet", wt, d.commit); err != nil {
		return nil, err
	}
	defer func() {
		if err := d.removeWorktree(); err != nil {
			fmt.Fprintf(d.opts.Stderr, "coderefinery: %v\n", err)
		}
	}()
	prefix, err := change.Git(d.root, "rev-parse", "--show-prefix")
	if err != nil {
		return nil, err
	}
	wtRoot := filepath.Join(wt, filepath.FromSlash(strings.TrimSuffix(strings.TrimSpace(prefix), "/")))
	if err := LinkDependencies(d.root, wtRoot); err != nil {
		return nil, err
	}
	if d.seed != nil {
		if err := os.MkdirAll(store.Dir(wtRoot), 0o777); err != nil {
			return nil, err
		}
		if err := d.local.BundleSnapshot(ctx, d.seed.ID, store.DBPath(wtRoot)); err != nil {
			return nil, err
		}
	}
	exit, err := d.measure(ctx, wtRoot, levels, nil)
	if err != nil {
		return nil, fmt.Errorf("measuring the base: %w", err)
	}
	if exit != 0 {
		return nil, fmt.Errorf("measuring the base %s: a test or build failed there (exit %d)", short(d.commit), exit)
	}
	if err := d.judge(ctx, wtRoot); err != nil {
		return nil, err
	}
	if err := d.keepBase(ctx, wtRoot); err != nil {
		return nil, err
	}
	return d.openBaseStore(ctx, FromCheckout)
}

// keepBase bundles the checkout's snapshot into basestore/ with its key.
func (d *run) keepBase(ctx context.Context, wtRoot string) error {
	tree, err := measure.ReadTree(wtRoot)
	if err != nil {
		return err
	}
	s, err := store.Open(ctx, wtRoot, store.Options{Tool: d.opts.Tool, Now: d.opts.Now})
	if err != nil {
		return err
	}
	defer s.Close()
	snap, ok, err := s.FindSnapshot(ctx, tree.Commit, tree.Hash)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("diff: the base checkout stored no snapshot of %s", short(d.commit))
	}
	dbPath := store.DBPath(store.BaseStore.Path(d.root))
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o777); err != nil {
		return err
	}
	if err := s.BundleSnapshot(ctx, snap.ID, dbPath); err != nil {
		return err
	}
	return os.WriteFile(cacheKeyPath(d.root), []byte(d.cacheKey()+"\n"), 0o666)
}

// removeWorktree removes the base checkout: `git worktree remove --force`
// on the constant path, then store.ClearWork for what git left, then
// `git worktree prune` so git forgets a checkout removed by hand.
func (d *run) removeWorktree() error {
	wt := store.Base.Path(d.root)
	if _, err := os.Lstat(wt); err == nil {
		_, _ = change.Git(d.root, "worktree", "remove", "--force", "--force", wt)
	}
	if err := store.ClearWork(d.root, store.Base); err != nil {
		return err
	}
	_, err := change.Git(d.root, "worktree", "prune")
	return err
}

// ReadSide reads what the ratchet compares from one snapshot.
func ReadSide(ctx context.Context, s *store.Store, snap store.Snapshot) (Side, error) {
	var side Side
	var err error
	if side.Findings, err = s.Findings(ctx, snap.ID); err != nil {
		return side, err
	}
	rows, err := s.NotJudged(ctx, snap.ID)
	if err != nil {
		return side, err
	}
	for _, r := range rows {
		side.NotJudged = append(side.NotJudged, report.FromStore(r))
	}
	runs, err := s.Runs(ctx, snap.ID)
	if err != nil {
		return side, err
	}
	for _, r := range runs {
		switch r.Key.Layer {
		case store.Results:
			tests, err := s.Tests(ctx, r.ID)
			if err != nil {
				return side, err
			}
			if side.Tests == nil {
				side.Tests = map[string]bool{}
			}
			for _, t := range tests {
				side.Tests[t.Key] = true
			}
		case store.Mutants:
			if err := addScores(ctx, s, r.ID, &side); err != nil {
				return side, err
			}
		}
	}
	return side, nil
}

// addScores adds a mutants run's per-function counts.
func addScores(ctx context.Context, s *store.Store, runID int64, side *Side) error {
	ms, err := s.Mutants(ctx, runID)
	if err != nil {
		return err
	}
	funcs, err := s.MutantFuncs(ctx, runID)
	if err != nil {
		return err
	}
	if side.Scores == nil {
		side.Scores = map[string]Score{}
	}
	for _, m := range ms {
		f, ok := funcs[m.Func]
		if !ok {
			continue
		}
		ref := findings.Ref(f.Path, f.Namespace, f.Form)
		sc := side.Scores[ref]
		sc.Total++
		if m.Outcome == store.Killed {
			sc.Killed++
		}
		side.Scores[ref] = sc
	}
	return nil
}

// appendHistory appends the diff's history line (§4.1): the head's
// totals (a kind judged on the head only), the regressions and the
// count of each class.
func appendHistory(ctx context.Context, s *store.Store, snap store.Snapshot, tool string, o *Outcome) error {
	totals := map[string]float64{store.TotalRegressions: float64(o.Regressions)}
	for _, t := range o.Totals {
		key := history.TotalKey(findings.Kind(t.Name))
		if t.Name == "score" {
			key = store.TotalScore
		}
		if key != "" && t.After != nil {
			totals[key] = *t.After
		}
	}
	for _, c := range []findings.Status{findings.New, findings.NewlyJudged, findings.Worsened, findings.Improved, findings.Fixed} {
		totals[string(c)] = float64(o.Count(c))
	}
	return history.Append(ctx, s, history.Entry{Event: history.Diff, Commit: snap.Commit, Tree: snap.Tree, Snapshot: snap.ID,
		Totals: totals, Tool: tool})
}

func short(commit string) string {
	if len(commit) > 10 {
		return commit[:10]
	}
	return commit
}

// LinkDependencies links the head's untracked dependency dirs
// (discover.DependencyDirs: node_modules, .venv, venv) into the base
// checkout at the same place, as mutation workers do: a git worktree has
// only tracked files, so TS and Python modules could not run there. A dir
// the checkout lacks the parent of, or already has, is left alone; the
// walk never enters .git, .coderefinery or a dependency dir.
func LinkDependencies(head, checkout string) error {
	return filepath.WalkDir(head, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable: nothing to link there
		}
		name := e.Name()
		if p != head && (name == ".git" || name == store.DirName) {
			return filepath.SkipDir
		}
		if !discover.DependencyDirs[name] || !e.IsDir() && e.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		rel, err := filepath.Rel(head, p)
		if err != nil {
			return err
		}
		dst := filepath.Join(checkout, rel)
		if _, err := os.Lstat(dst); err == nil || !discover.IsDir(filepath.Dir(dst)) {
			return skipDir(e)
		}
		if err := os.Symlink(p, dst); err != nil {
			return err
		}
		return skipDir(e)
	})
}

func skipDir(e fs.DirEntry) error {
	if e.IsDir() {
		return filepath.SkipDir
	}
	return nil
}
