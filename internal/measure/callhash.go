package measure

// A call's input hash, its reuse and the carry of the other suites
// (docs/design-monorepo.md §6.1, §6.3).
//
// The hash has two halves of 32 hex digits. The files half folds every
// file under the project dir, measure.inputs, the family's inputs
// (familyInputs) and every file of the repo outside the project dir that
// the run's results or coverage name: a change to an internal package a
// dependent suite ran re-runs that suite (A2). The tool half folds the
// runner's language and name, the toolchain line, the command's sha256 and
// the missing layers. The carry of another suite recomputes only the files
// half: its command lives in another call.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/matheusAle/coderefinery/internal/change"
	"github.com/matheusAle/coderefinery/internal/impact"
	"github.com/matheusAle/coderefinery/internal/store"
)

// hashHalf is the length of each half of a call's input hash.
const hashHalf = 32

// reuseCandidates bounds how many stored runs of a suite a call checks.
const reuseCandidates = 8

// callFilesDigest is the files half of a call's input hash: the files
// under the project dir rel, the extra inputs (absolute) and root inputs
// (root-relative), and the named repo files outside rel.
func callFilesDigest(t *Tree, rel string, inputs, rootInputs, named []string) string {
	h := sha256.New()
	fmt.Fprintf(h, "coderefinery-call-files 1\n%s\n", rel)
	for _, path := range t.Under(rel) {
		fmt.Fprintf(h, "%s\x00%s\n", path, t.Blobs[path])
	}
	extra := map[string]bool{}
	for _, in := range rootInputs {
		extra[filepath.Join(t.Root, filepath.FromSlash(in))] = true
	}
	for _, in := range inputs {
		extra[in] = true
	}
	list := make([]string, 0, len(extra))
	for in := range extra {
		list = append(list, in)
	}
	sort.Strings(list)
	for _, abs := range list {
		// a file inside the root by its repo path whether or not the tree
		// holds it yet (a lockfile the run itself wrote), so the stored hash
		// and a later carry's agree
		r, err := filepath.Rel(t.Root, abs)
		r = filepath.ToSlash(r)
		if err == nil && r != ".." && !strings.HasPrefix(r, "../") {
			if blob, err := t.BlobOf(r); err == nil {
				fmt.Fprintf(h, "+%s\x00%s\n", r, blob)
			}
		} else if content, err := os.ReadFile(abs); err == nil {
			fmt.Fprintf(h, "+%s\x00%s\n", abs, blobOf(content, false))
		}
	}
	prefix := modulePrefix(rel)
	seen := map[string]bool{}
	outside := []string{}
	for _, p := range named {
		if p == "" || seen[p] || strings.HasPrefix(p, prefix) || strings.HasPrefix(p, store.DirName+"/") {
			continue
		}
		seen[p] = true
		outside = append(outside, p)
	}
	sort.Strings(outside)
	for _, p := range outside {
		blob, err := t.BlobOf(p)
		if err != nil {
			blob = "-" // gone: the run is stale
		}
		fmt.Fprintf(h, "=%s\x00%s\n", p, blob)
	}
	return hex.EncodeToString(h.Sum(nil))[:hashHalf]
}

// callToolDigest is the tool half of a call's input hash.
func (j *job) callToolDigest() string {
	h := sha256.New()
	fmt.Fprintf(h, "coderefinery-call-tool 1\n%s\n%s\n%s\n%s\n%s\n", j.env.Module.Lang, j.inv.Runner.Name, j.plan.Tool,
		j.plan.Toolchain, j.call.sha)
	for _, l := range j.plan.missingLayers() {
		fmt.Fprintf(h, "missing %s: %s\n", l, j.plan.Missing[l])
	}
	return hex.EncodeToString(h.Sum(nil))[:hashHalf]
}

// callHash is the call's input hash with the repo files named the run
// named.
func (j *job) callHash(t *Tree, opts Options, named []string) string {
	return callFilesDigest(t, j.env.Module.Rel, j.plan.Inputs, opts.Config.Measure.Inputs, named) + j.callToolDigest()
}

// outcomeFiles are the repo files a run's results name and its coverage
// hit (store.RunFiles: a file with no hit line is no input of the run).
func outcomeFiles(o outcome) []string {
	var out []string
	if o.results != nil {
		for _, c := range o.results.Cases {
			out = append(out, c.File)
		}
	}
	if o.coverage != nil {
		for p, f := range o.coverage.Files {
			if len(f.Hit) > 0 {
				out = append(out, p)
			}
		}
	}
	return out
}

// storedFiles are the repo files a stored call run and the coverage run of
// its input hash name (runs: the suite's, newest first).
func storedFiles(ctx context.Context, s *store.Store, r store.Run, runs []store.Run) ([]string, error) {
	named, err := s.RunFiles(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	for _, c := range runs {
		if c.Key.Layer == store.Coverage && c.Key.InputHash == r.Key.InputHash {
			more, err := s.RunFiles(ctx, c.ID)
			if err != nil {
				return nil, err
			}
			return append(named, more...), nil
		}
	}
	return named, nil
}

// resolveCallHash sets the call's input hash before it runs: the hash of
// a stored run of its suite, options and producer whose files are unchanged
// (reusable then finds every layer), else the hash over the project's files
// alone; a new run rehashes with what it ran (run).
func resolveCallHash(ctx context.Context, s *store.Store, t *Tree, opts Options, j *job) error {
	j.hash = j.callHash(t, opts, nil)
	if _, ok, err := j.findSuite(ctx, s); err != nil || !ok {
		return err
	}
	runs, err := s.SuiteRuns(ctx, j.call.suite)
	if err != nil {
		return err
	}
	tried := 0
	for _, r := range runs {
		if r.Key.Layer != store.Results || r.Key.Producer != ProducerResults || r.Key.Options != j.opts.results {
			continue
		}
		if tried++; tried > reuseCandidates {
			break
		}
		named, err := storedFiles(ctx, s, r, runs)
		if err != nil {
			return err
		}
		if h := j.callHash(t, opts, named); h == r.Key.InputHash {
			j.hash = h
			return nil
		}
	}
	return nil
}

// carryOtherSuites completes the head snapshot with every other (project,
// suite) of the store it lacks (design-monorepo §6.1 step 5): with --base,
// the baseline snapshot's runs of the suite; without it (or with no
// baseline snapshot in the store), the newest stored run of the suite
// whose files half still matches, with every layer of its input hash. It
// returns the suites carried ("project suite") and notes.
func carryOtherSuites(ctx context.Context, s *store.Store, t *Tree, opts Options, j *job, snap int64) ([]string, []string, error) {
	head, err := s.Runs(ctx, snap)
	if err != nil {
		return nil, nil, err
	}
	present := map[int64]bool{j.call.suite: true}
	for _, r := range head {
		present[r.Suite.ID] = true
	}
	var notes []string
	var baseRuns []store.Run
	if ref := j.call.call.Base; ref != "" {
		commit, err := change.MergeBase(opts.Root, ref)
		if err != nil {
			return nil, nil, &UsageError{fmt.Sprintf("--base %s: %v", ref, err)}
		}
		base, err := impact.Locate(ctx, s, commit)
		if err != nil {
			return nil, nil, err
		}
		if base == nil {
			notes = append(notes, fmt.Sprintf("baseline: no snapshot of %s in the store: the other suites are carried by their input hash",
				impact.Short(commit)))
		} else {
			if baseRuns, err = s.Runs(ctx, base.Snap.ID); err != nil {
				return nil, nil, err
			}
		}
	}
	suites, err := s.Suites(ctx)
	if err != nil {
		return nil, nil, err
	}
	var carried []string
	for _, u := range suites {
		if present[u.ID] {
			continue
		}
		var runs []store.Run
		if baseRuns != nil {
			for _, r := range baseRuns {
				if r.Suite.ID == u.ID {
					runs = append(runs, r)
				}
			}
		} else if runs, err = matchingRuns(ctx, s, t, opts, u); err != nil {
			return nil, nil, err
		}
		if len(runs) == 0 {
			continue
		}
		if err := s.Update(ctx, func(tx *store.Tx) error {
			for _, r := range runs {
				if err := tx.CarryRun(snap, r.ID); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return nil, nil, err
		}
		carried = append(carried, u.Module.Dir+" "+u.Name)
	}
	sort.Strings(carried)
	return carried, notes, nil
}

// matchingRuns is the newest stored run set of suite u whose files half
// matches the tree: the results run and, per other layer, the newest run
// of its input hash. nil when none matches.
func matchingRuns(ctx context.Context, s *store.Store, t *Tree, opts Options, u store.SuiteOf) ([]store.Run, error) {
	runs, err := s.SuiteRuns(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(opts.Root, filepath.FromSlash(u.Module.Dir))
	inputs := familyInputs(u.Runner, opts.Root, dir)
	tried := 0
	for _, r := range runs {
		if r.Key.Layer != store.Results || len(r.Key.InputHash) != 2*hashHalf {
			continue
		}
		if tried++; tried > reuseCandidates {
			break
		}
		named, err := storedFiles(ctx, s, r, runs)
		if err != nil {
			return nil, err
		}
		if callFilesDigest(t, u.Module.Dir, inputs, opts.Config.Measure.Inputs, named) != r.Key.InputHash[:hashHalf] {
			continue
		}
		out := []store.Run{r}
		layers := map[store.Layer]bool{store.Results: true}
		for _, o := range runs {
			if o.Key.InputHash == r.Key.InputHash && !layers[o.Key.Layer] {
				layers[o.Key.Layer] = true
				out = append(out, o)
			}
		}
		return out, nil
	}
	return nil, nil
}
