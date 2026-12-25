// Package merge is `coderefinery store merge` (docs/design-monorepo.md
// §11.3, §13.3 G5, G12; docs/design-cli.md §2.6, §4.5): it unions the head
// snapshots of parallel CI jobs' stores, each holding the (project, suite)
// calls of one job for the same commit, into one store whose head
// snapshot holds every suite's runs, and with --base REF --gate judges the
// union (internal/gate JudgeUnion).
//
// The same command builds main's one baseline store from a matrix of
// jobs (no --gate), and with no input judges the store at --into as it is
// (a pipeline that runs its calls one after another into one store).
// History is never written here: it is a local action (§13.3 G6).
package merge

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/assay"
	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/export"
	"github.com/coderefinery-dev/coderefinery/internal/gate"
	"github.com/coderefinery-dev/coderefinery/internal/impact"
	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// Options is a parsed `coderefinery store merge`.
type Options struct {
	Root   string // absolute
	Config config.Config
	// Inputs are the jobs' stores: SQLite files, or gzipped bundles
	// (export --bundle) by path or HTTP(S) URL. None: judge Into alone.
	Inputs []string
	// Names are the inputs as the output names them (as typed); nil: Inputs.
	Names []string
	Into  string // the merged store (absolute); created from the first input when absent
	// IntoName is --into as typed, for the output; "": Into.
	IntoName string
	Base     string // --base REF: the baseline the gates judge against
	// Gate is --gate's KEY=VALUE overrides (keys below gates); nil: no
	// judgement, only the merge.
	Gate   []string
	Judge  bool
	Tool   string
	Now    func() time.Time
	Stderr io.Writer
	Client *http.Client // bundle URLs; nil = http.DefaultClient
}

// UsageError is a bad command line (exit 1).
type UsageError struct{ Msg string }

func (e *UsageError) Error() string { return e.Msg }

// Suite is one (project, suite) of the merged head and where its runs
// came from.
type Suite struct {
	Project string   `json:"project"`
	Suite   string   `json:"suite"`
	Lang    string   `json:"lang"`
	Kind    string   `json:"kind,omitempty"`
	From    string   `json:"from"`    // the store its runs were taken from
	Layers  []string `json:"layers"`  // the layers of its runs
	Carried bool     `json:"carried"` // every run was carried in its store (the baseline's)
	Status  string   `json:"status"`  // ok, or the worst run status (failed, error)
}

// Result is a merge.
type Result struct {
	Snapshot *report.Snapshot   `json:"-"`
	Into     string             `json:"into"`
	Inputs   []string           `json:"inputs"`
	Suites   []Suite            `json:"suites"`
	Notes    []string           `json:"notes"`
	NotRun   []string           `json:"not_run"` // test files no merged suite's results name (advice)
	Gates    *gate.UnionVerdict `json:"-"`
	Exit     int                `json:"-"`
}

// source is a store whose head snapshot is merged.
type source struct {
	name string // as given (the --into store is "--into")
	s    *store.Store
	head store.Snapshot
}

// candidate is one source's runs of a (project, suite).
type candidate struct {
	src      *source
	runs     []store.Run
	measured bool      // some run was measured in that store's head, not carried
	newest   time.Time // its newest run
}

// Run merges the inputs into Into and, with Judge, judges the union.
func Run(ctx context.Context, opts Options) (*Result, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Stderr == nil {
		opts.Stderr = io.Discard
	}
	if len(opts.Names) != len(opts.Inputs) {
		opts.Names = opts.Inputs
	}
	if opts.Judge && opts.Base == "" {
		return nil, &UsageError{"--gate needs --base REF: the gates judge the union against the baseline"}
	}
	for _, in := range opts.Inputs {
		if !export.IsURL(in) && sameFile(in, opts.Into) {
			return nil, &UsageError{fmt.Sprintf("input %s is the --into store: --into's head is merged anyway", in)}
		}
	}
	tree, err := measure.ReadTree(opts.Root)
	if err != nil {
		return nil, err
	}
	if opts.IntoName == "" {
		opts.IntoName = opts.Into
	}
	res := &Result{Into: opts.IntoName, Inputs: append([]string{}, opts.Names...), Suites: []Suite{}, Notes: []string{}, NotRun: []string{}}
	paths, cleanup, err := localInputs(ctx, opts)
	defer cleanup()
	if err != nil {
		return nil, err
	}
	inputs, err := openInputs(ctx, opts, paths)
	defer func() {
		for _, src := range inputs {
			src.s.Close()
		}
	}()
	if err != nil {
		return nil, err
	}
	if len(inputs) > 0 {
		if err := sameCommit(inputs, tree); err != nil {
			return nil, err
		}
	}
	seeded, err := seedInto(ctx, opts, inputs)
	if err != nil {
		return nil, err
	}
	into, err := store.Open(ctx, opts.Root, store.Options{Tool: opts.Tool, Now: opts.Now, Path: opts.Into})
	if err != nil {
		return nil, err
	}
	defer into.Close()
	sources := inputs
	if !seeded {
		own, ok, err := intoHead(ctx, into, tree)
		if err != nil {
			return nil, err
		}
		if ok {
			sources = append([]*source{own}, inputs...)
		}
	}
	if len(sources) == 0 {
		return nil, fmt.Errorf("store merge: %s holds no snapshot of the checkout (%s): measure into it, or name the jobs' stores",
			opts.IntoName, report.ShortHash(tree.Commit))
	}
	if err := sameCommit(sources, tree); err != nil {
		return nil, err
	}
	for _, src := range sources {
		if src.head.Tree != tree.Hash {
			res.Notes = append(res.Notes, fmt.Sprintf("%s measured tree %s, the checkout is tree %s: merged under the checkout's",
				src.name, report.ShortHash(src.head.Tree), report.ShortHash(tree.Hash)))
		}
	}
	picked, notes, err := pick(ctx, sources)
	if err != nil {
		return nil, err
	}
	res.Notes = append(res.Notes, notes...)
	snap, err := write(ctx, into, tree, picked)
	if err != nil {
		return nil, err
	}
	res.Snapshot = report.SnapshotOf(snap)
	res.Suites = describe(picked)
	var verdict *gate.UnionVerdict
	var protect []int64
	if opts.Judge {
		base, mergeBase, err := impact.Baseline(ctx, into, opts.Root, opts.Base)
		if err != nil {
			return nil, &UsageError{fmt.Sprintf("--base %s: %v", opts.Base, err)}
		}
		o := gate.Options{Root: opts.Root, Config: opts.Config, Overrides: opts.Gate, Base: opts.Base, MergeBase: mergeBase,
			Snapshot: snap.ID, Tool: opts.Tool, Store: opts.Into, Now: opts.Now, Stderr: opts.Stderr}
		if base != nil {
			o.BaseSnapshot = base.Snap.ID
			protect = append(protect, base.Snap.ID)
		}
		if verdict, err = gate.JudgeUnion(ctx, o); err != nil {
			return nil, err
		}
	}
	if _, err := into.GC(ctx, store.GCOptions{Keep: opts.Config.Store.Keep, Protect: append(protect, snap.ID),
		MaxBytes: int64(opts.Config.Store.MaxMB) << 20}); err != nil {
		return nil, err
	}
	if res.NotRun, err = assay.NotRunBySuite(ctx, into, opts.Root, snap.ID, opts.Config.Paths.Exclude); err != nil {
		return nil, err
	}
	res.Gates = verdict
	res.Exit = exit(res)
	return res, nil
}

// exit is 2 when a merged suite failed or could not measure (a failing
// suite is fixed first; design-cli §2.7), else the gates' code; without
// --gate a merge that wrote its store is 0.
func exit(res *Result) int {
	if res.Gates == nil {
		return report.ExitOK
	}
	for _, s := range res.Suites {
		if s.Status != string(store.RunOK) {
			return report.ExitCannot
		}
	}
	return res.Gates.Exit
}

// sameFile reports whether two paths name the same file (both may be
// absent).
func sameFile(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ia, errA := os.Stat(a)
	ib, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ia, ib)
}

// workDir is where gzipped inputs are unpacked: <root>/.coderefinery/work/merge.
func workDir(root string) string {
	return filepath.Join(store.Dir(root), store.WorkDirName, "merge")
}

// localInputs is every input as a SQLite file: a store as given, a
// gzipped bundle (export --bundle, by path or URL; design-monorepo §13.3
// G12) unpacked by export.ReadBundle under the work dir. cleanup removes
// what it unpacked, file by file.
func localInputs(ctx context.Context, opts Options) ([]string, func(), error) {
	var made []string
	cleanup := func() {
		for _, p := range made {
			for _, suffix := range []string{"", "-wal", "-shm"} {
				os.Remove(p + suffix)
			}
		}
		os.Remove(workDir(opts.Root)) // only when empty
	}
	var out []string
	for i, in := range opts.Inputs {
		bundle := export.IsURL(in)
		if !bundle {
			gz, err := isGzip(in)
			if err != nil {
				return nil, cleanup, err
			}
			bundle = gz
		}
		if !bundle {
			out = append(out, in)
			continue
		}
		path := filepath.Join(workDir(opts.Root), fmt.Sprintf("input-%d.db", i+1))
		made = append(made, path)
		if err := export.ReadBundle(ctx, in, path, opts.Client); err != nil {
			return nil, cleanup, err
		}
		out = append(out, path)
	}
	return out, cleanup, nil
}

// isGzip reports whether the file starts with gzip's magic bytes.
func isGzip(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, fmt.Errorf("store merge: %w", err)
	}
	defer f.Close()
	magic := make([]byte, 2)
	n, _ := io.ReadFull(bufio.NewReader(f), magic)
	return n == 2 && magic[0] == 0x1f && magic[1] == 0x8b, nil
}

// seedInto creates an absent --into as a copy of the first input
// (export.SQLite) and reports whether it did: the jobs restored one
// baseline cache, so the copy brings the baseline snapshot the gates
// judge against.
func seedInto(ctx context.Context, opts Options, inputs []*source) (bool, error) {
	if _, err := os.Stat(opts.Into); err == nil || !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if len(inputs) == 0 {
		return false, &UsageError{fmt.Sprintf("--into %s does not exist: name the jobs' stores to merge into it", opts.IntoName)}
	}
	if err := os.MkdirAll(filepath.Dir(opts.Into), 0o777); err != nil {
		return false, err
	}
	return true, export.SQLite(ctx, inputs[0].s, opts.Into)
}

// intoHead is the --into store as a source: its snapshot of the checkout,
// else its newest of the checkout's commit (ok = false when none).
func intoHead(ctx context.Context, into *store.Store, tree *measure.Tree) (*source, bool, error) {
	snap, ok, err := into.FindSnapshot(ctx, tree.Commit, tree.Hash)
	if err != nil || ok {
		return &source{name: "--into", s: into, head: snap}, ok, err
	}
	snaps, err := into.Snapshots(ctx)
	if err != nil {
		return nil, false, err
	}
	for _, c := range snaps {
		if tree.Commit != "" && c.Commit == tree.Commit {
			return &source{name: "--into", s: into, head: c}, true, nil
		}
	}
	return nil, false, nil
}

// openInputs opens each input and finds its head: its newest snapshot.
func openInputs(ctx context.Context, opts Options, paths []string) ([]*source, error) {
	var out []*source
	for i, p := range paths {
		s, err := store.Open(ctx, opts.Root, store.Options{Tool: opts.Tool, Now: opts.Now, Path: p})
		if err != nil {
			return out, fmt.Errorf("%s: %w", opts.Names[i], err)
		}
		src := &source{name: opts.Names[i], s: s}
		out = append(out, src)
		head, ok, err := s.HeadSnapshot(ctx)
		if err != nil {
			return out, err
		}
		if !ok {
			return out, fmt.Errorf("store merge: %s holds no snapshot", opts.Names[i])
		}
		src.head = head
	}
	return out, nil
}

// sameCommit refuses stores of different commits, and stores of a commit
// the checkout is not at (assay and refine read the checkout's source).
func sameCommit(sources []*source, tree *measure.Tree) error {
	byCommit := map[string][]string{}
	var commits []string
	for _, src := range sources {
		if byCommit[src.head.Commit] == nil {
			commits = append(commits, src.head.Commit)
		}
		byCommit[src.head.Commit] = append(byCommit[src.head.Commit], src.name)
	}
	if len(commits) > 1 {
		var parts []string
		for _, c := range commits {
			parts = append(parts, fmt.Sprintf("%s (%s)", report.ShortHash(c), strings.Join(byCommit[c], ", ")))
		}
		return fmt.Errorf("store merge: the stores measured different commits: %s; merge the jobs of one commit",
			strings.Join(parts, " and "))
	}
	if commits[0] != tree.Commit {
		return fmt.Errorf("store merge: the stores measured %s, the checkout is at %s: check out the commit the jobs measured",
			report.ShortHash(commits[0]), report.ShortHash(tree.Commit))
	}
	return nil
}

// suiteKey is a (project, suite) across stores: the project dir, its
// runner's language and the suite's name.
type suiteKey struct{ dir, lang, suite string }

// picked is the runs the merged head takes for one (project, suite).
type picked struct {
	key suiteKey
	candidate
}

// pick chooses each (project, suite)'s runs: from the one store that
// measured it (the other stores carry it from the baseline); when two
// measured it, the newest run wins, with a note; when every store
// carried it, the newest carried runs.
func pick(ctx context.Context, sources []*source) ([]picked, []string, error) {
	byKey := map[suiteKey][]candidate{}
	var keys []suiteKey
	for _, src := range sources {
		runs, err := src.s.Runs(ctx, src.head.ID)
		if err != nil {
			return nil, nil, err
		}
		of := map[suiteKey]*candidate{}
		var order []suiteKey
		for _, r := range runs {
			k := suiteKey{r.Module.Dir, r.Module.Lang, r.Suite.Name}
			c := of[k]
			if c == nil {
				c = &candidate{src: src}
				of[k] = c
				order = append(order, k)
			}
			c.runs = append(c.runs, r)
			c.measured = c.measured || !r.Carried
			if r.Created.After(c.newest) {
				c.newest = r.Created
			}
		}
		for _, k := range order {
			if byKey[k] == nil {
				keys = append(keys, k)
			}
			byKey[k] = append(byKey[k], *of[k])
		}
	}
	sort.Slice(keys, func(a, b int) bool {
		x, y := keys[a], keys[b]
		if x.dir != y.dir {
			return x.dir < y.dir
		}
		if x.suite != y.suite {
			return x.suite < y.suite
		}
		return x.lang < y.lang
	})
	var out []picked
	var notes []string
	for _, k := range keys {
		cands := byKey[k]
		var measured []candidate
		for _, c := range cands {
			if c.measured {
				measured = append(measured, c)
			}
		}
		pool := measured
		if len(pool) == 0 {
			pool = cands
		}
		best := pool[0]
		for _, c := range pool[1:] {
			if !c.newest.Before(best.newest) {
				best = c
			}
		}
		if len(measured) > 1 && !sameRuns(measured) {
			var names []string
			for _, c := range measured {
				names = append(names, c.src.name)
			}
			notes = append(notes, fmt.Sprintf("%s %s: measured in %s; the newest run (%s, %s) wins", k.dir, k.suite,
				strings.Join(names, " and "), best.src.name, best.newest.UTC().Format(time.RFC3339)))
		}
		out = append(out, picked{key: k, candidate: best})
	}
	return out, notes, nil
}

// sameRuns reports whether every candidate holds the same runs (by run
// key): one measurement reached two stores (a merge run twice), no
// conflict.
func sameRuns(cs []candidate) bool {
	ids := func(c candidate) string {
		var out []string
		for _, r := range c.runs {
			out = append(out, fmt.Sprint(r.Key.Layer, r.Key.InputHash, r.Key.Producer, r.Key.Options))
		}
		sort.Strings(out)
		return strings.Join(out, "\n")
	}
	for _, c := range cs[1:] {
		if ids(c) != ids(cs[0]) {
			return false
		}
	}
	return true
}

// write rebuilds the --into store's snapshot of the checkout from the
// picked runs (copied from their stores, or linked when --into holds them)
// and completes it.
func write(ctx context.Context, into *store.Store, tree *measure.Tree, ps []picked) (store.Snapshot, error) {
	var snap store.Snapshot
	err := into.Update(ctx, func(tx *store.Tx) error {
		var err error
		if snap, err = tx.Snapshot(tree.Commit, tree.Hash, tree.Dirty); err != nil {
			return err
		}
		if err := tx.UnlinkSnapshot(snap.ID); err != nil {
			return err
		}
		for _, p := range ps {
			for _, r := range p.runs {
				if _, err := tx.CopyRun(p.src.s, r, snap.ID); err != nil {
					return fmt.Errorf("%s: %w", p.src.name, err)
				}
			}
		}
		return tx.CompleteSnapshot(snap.ID)
	})
	if err != nil {
		return snap, err
	}
	stored, _, err := into.SnapshotByID(ctx, snap.ID)
	return stored, err
}

// describe is the merged suites as the output lists them.
func describe(ps []picked) []Suite {
	rank := map[store.RunStatus]int{store.RunOK: 0, store.RunFailed: 1, store.RunError: 2}
	out := []Suite{}
	for _, p := range ps {
		s := Suite{Project: p.key.dir, Suite: p.key.suite, Lang: p.key.lang, From: p.src.name, Carried: !p.measured,
			Status: string(store.RunOK), Layers: []string{}}
		for _, r := range p.runs {
			s.Kind = r.Suite.Kind
			s.Layers = append(s.Layers, string(r.Key.Layer))
			if r.Key.Layer != store.Footprints && rank[r.Status] > rank[store.RunStatus(s.Status)] {
				s.Status = string(r.Status)
			}
		}
		sort.Strings(s.Layers)
		out = append(out, s)
	}
	return out
}
