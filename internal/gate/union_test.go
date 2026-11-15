package gate

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/matheusAle/coderefinery/internal/findings"
	"github.com/matheusAle/coderefinery/internal/store"
)

// The documented monorepo example (fixtures/monorepo-js) in miniature:
// main measures packages/core unit, apps/web unit and apps/web dom on
// version 1 of core's index.js; a pull request edits toCents (one more
// line), core's and web unit's calls run on version 2, and web dom is
// carried from main as it was. percentOf did not change but moved down a
// line and 30 bytes; round2 stayed put.
const indexJS = "packages/core/src/index.js"

// jsSite is a mutation of one form: its line and bytes on each version.
type jsSite struct {
	form, original, replacement  string
	line1, start1, line2, start2 int
}

var (
	round2   = jsSite{"defn/round2", "*", "/", 12, 170, 12, 170}
	toCents  = jsSite{"defn/toCents", "*", "/", 16, 238, 16, 238}
	percent1 = jsSite{"defn/percentOf", "===", "!==", 20, 305, 21, 335}
	percent2 = jsSite{"defn/percentOf", "/", "*", 20, 323, 21, 353}
)

// version is one of index.js's versions: its forms' digests and its
// executable lines.
type version struct {
	fv      int64
	digests map[string]string
	funcs   map[string]int64 // form -> func id
	exec    store.Bits
}

// suiteOn is one suite's runs on a version: the lines it hit and each
// site's outcome.
type suiteOn struct {
	project, suite string
	hit            []int
	outcomes       map[jsSite]store.Outcome
}

func writeSuite(t *testing.T, tx *store.Tx, snap int64, v *version, second bool, su suiteOn) {
	t.Helper()
	mod, err := tx.Module(su.project, "typescript", "vitest")
	must(t, err)
	u, err := tx.Suite(mod.ID, su.suite, "vitest", "")
	must(t, err)
	key := func(l store.Layer) store.RunKey {
		return store.RunKey{Module: mod.ID, Suite: u.ID, Layer: l, InputHash: fmt.Sprintf("v%d", v.fv), Producer: 1,
			Options: `{"suite":"` + su.suite + `"}`}
	}
	rw, err := tx.NewRun(snap, key(store.Coverage))
	must(t, err)
	must(t, rw.Coverage([]store.FileCoverage{{FileVersion: v.fv, Granularity: "line", Exec: v.exec, Hit: store.BitsOf(su.hit...)}}))
	must(t, rw.Finish(store.RunOK, "", 1))
	var ms []store.Mutant
	for _, s := range []jsSite{round2, toCents, percent1, percent2} {
		line, start := s.line1, s.start1
		if second {
			line, start = s.line2, s.start2
		}
		ms = append(ms, store.Mutant{Func: v.funcs[s.form], Site: fmt.Sprintf("%s:%d", s.form, start), Line: line, StartByte: start,
			EndByte: start + len(s.original), Op: "arithmetic", Original: s.original, Replacement: s.replacement, Outcome: su.outcomes[s], Nth: 1})
	}
	rw, err = tx.NewRun(snap, key(store.Mutants))
	must(t, err)
	must(t, rw.Mutants(ms))
	must(t, rw.Finish(store.RunOK, "", 1))
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// unionWorld writes main's snapshot and the pull request's, and returns
// their runs.
func unionWorld(t *testing.T) (s *store.Store, base, head []store.Run) {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(ctx, t.TempDir(), store.Options{Tool: "vtest", Now: func() time.Time { return time.Unix(0, 0) }})
	must(t, err)
	t.Cleanup(func() { s.Close() })
	v1 := &version{digests: map[string]string{"defn/round2": "r", "defn/toCents": "t1", "defn/percentOf": "p"},
		exec: store.BitsOf(12, 16, 20)}
	v2 := &version{digests: map[string]string{"defn/round2": "r", "defn/toCents": "t2", "defn/percentOf": "p"},
		exec: store.BitsOf(12, 16, 17, 21)}
	k, sv, un := store.Killed, store.Survived, store.Uncovered
	var snaps [2]store.Snapshot
	must(t, s.Update(ctx, func(tx *store.Tx) error {
		for i, v := range []*version{v1, v2} {
			var err error
			if snaps[i], err = tx.Snapshot(fmt.Sprintf("c%d", i+1), fmt.Sprintf("tree%d", i+1), false); err != nil {
				return err
			}
			if v.fv, err = tx.FileVersion(indexJS, fmt.Sprintf("blob%d", i+1), 22); err != nil {
				return err
			}
			grow := map[bool]int{false: 0, true: 1}[i == 1]
			fs := []store.Func{
				{FileVersion: v.fv, Namespace: "index", Name: "round2", Form: "defn/round2", StartLine: 11, EndLine: 13, Digest: v.digests["defn/round2"]},
				{FileVersion: v.fv, Namespace: "index", Name: "toCents", Form: "defn/toCents", StartLine: 15, EndLine: 17 + grow, Digest: v.digests["defn/toCents"]},
				{FileVersion: v.fv, Namespace: "index", Name: "percentOf", Form: "defn/percentOf", StartLine: 19 + grow, EndLine: 21 + grow, Digest: v.digests["defn/percentOf"]},
			}
			if err := tx.Funcs(fs); err != nil {
				return err
			}
			v.funcs = map[string]int64{}
			for _, f := range fs {
				v.funcs[f.Form] = f.ID
			}
		}
		core := suiteOn{"packages/core", "unit", []int{12}, map[jsSite]store.Outcome{round2: k, toCents: un, percent1: un, percent2: un}}
		unit := suiteOn{"apps/web", "unit", []int{12, 16}, map[jsSite]store.Outcome{round2: k, toCents: k, percent1: un, percent2: un}}
		// dom's toCents verdict on version 1 is a survivor: it must not
		// speak for version 2's toCents, which dom never ran
		dom := suiteOn{"apps/web", "dom", []int{12, 16}, map[jsSite]store.Outcome{round2: k, toCents: sv, percent1: un, percent2: un}}
		for _, su := range []suiteOn{core, unit, dom} {
			writeSuite(t, tx, snaps[0].ID, v1, false, su)
		}
		unit.hit = []int{12, 16, 17}
		for _, su := range []suiteOn{core, unit} {
			writeSuite(t, tx, snaps[1].ID, v2, true, su)
		}
		return nil
	}))
	baseRuns, err := s.Runs(ctx, snaps[0].ID)
	must(t, err)
	must(t, s.Update(ctx, func(tx *store.Tx) error {
		for _, r := range baseRuns {
			if r.Suite.Name == "dom" {
				if err := tx.CarryRun(snaps[1].ID, r.ID); err != nil {
					return err
				}
			}
		}
		for _, sn := range snaps {
			if err := tx.CompleteSnapshot(sn.ID); err != nil {
				return err
			}
		}
		return nil
	}))
	headRuns, err := s.Runs(ctx, snaps[1].ID)
	must(t, err)
	return s, baseRuns, headRuns
}

// sitesOf is each union site as "path:line mutation killed|survived|not
// run by [killers]", sorted.
func sitesOf(side unionSide) []string {
	var out []string
	for _, s := range side.sites {
		verdict := "not run"
		switch {
		case s.killed:
			verdict = "killed"
		case s.ran:
			verdict = "survived"
		}
		killers := slices.Clone(s.killers)
		slices.Sort(killers)
		out = append(out, fmt.Sprintf("%s:%d %s %s by %v", s.path, s.line, s.mutation, verdict, killers))
	}
	slices.Sort(out)
	return out
}

func scoreTotal(base, head unionSide) string {
	for _, tot := range totals(Input{Base: Side{Scores: base.scores()}, Head: Side{Scores: head.scores()}}) {
		if tot.Name == "score" {
			return fmt.Sprintf("%.1f → %.1f", *tot.Before, *tot.After)
		}
	}
	return "no score"
}

// A suite the pull request did not run is carried from main with the
// file versions it measured. Its sites of forms that did not change are
// the same sites as the calls' on the changed tree (percentOf moved, so
// its byte spans and lines did), and its verdicts on a form that changed
// (toCents) are left out: the union of the head is what a run of every
// suite on the changed tree gives, and a change to one function does not
// drop the union's mutation score.
func TestTheUnionReadsACarriedRunOnTheChangedTree(t *testing.T) {
	ctx := context.Background()
	s, baseRuns, headRuns := unionWorld(t)
	base, err := readUnion(ctx, s, baseRuns)
	must(t, err)
	head, err := readUnion(ctx, s, headRuns)
	must(t, err)

	wantBase := []string{
		indexJS + ":12 * → / killed by [apps/web dom apps/web unit packages/core unit]",
		indexJS + ":16 * → / killed by [apps/web unit]",
		indexJS + ":20 / → * not run by []",
		indexJS + ":20 === → !== not run by []",
	}
	if got := sitesOf(base); !reflect.DeepEqual(got, wantBase) {
		t.Fatalf("main's union\n got %q\nwant %q", got, wantBase)
	}
	wantHead := []string{
		indexJS + ":12 * → / killed by [apps/web dom apps/web unit packages/core unit]",
		indexJS + ":16 * → / killed by [apps/web unit]",
		indexJS + ":21 / → * not run by []",
		indexJS + ":21 === → !== not run by []",
	}
	if got := sitesOf(head); !reflect.DeepEqual(got, wantHead) {
		t.Fatalf("the pull request's union: one site per site of the changed tree, on its lines\n got %q\nwant %q", got, wantHead)
	}
	if got := scoreTotal(base, head); got != "50.0 → 50.0" {
		t.Fatalf("Totals mutation score %%: %s, want 50.0 → 50.0", got)
	}
	ref := func(form string) string { return findings.Ref(indexJS, "index", form) }
	wantScores := map[string]Score{ref("defn/round2"): {Killed: 1, Total: 1}, ref("defn/toCents"): {Killed: 1, Total: 1},
		ref("defn/percentOf"): {Total: 2}}
	if got := head.scores(); !reflect.DeepEqual(got, wantScores) {
		t.Fatalf("per-function scores\n got %v\nwant %v", got, wantScores)
	}
	// dom's version-1 coverage of index.js is not the changed file's: the
	// union's lines are version 2's (line 20 is no executable line there)
	if got := fmt.Sprint(head.cov[indexJS].exec.Ints(), head.cov[indexJS].hit.Ints()); got != "[12 16 17 21] [12 16 17]" {
		t.Fatalf("index.js lines (exec, hit): %s", got)
	}

	// smoke: the scope numbers of both sides
	b, h := base.numbers(nil, false, ""), head.numbers(nil, false, "")
	if got := fmt.Sprintf("%v %v · %v %v", b["coverage"], b[store.TotalScore], h["coverage"], h[store.TotalScore]); got != "66.7 100 · 75 100" {
		t.Fatalf("coverage and score, base · head: %s", got)
	}
	if !strings.HasPrefix(sitesOf(head)[0], indexJS) || len(head.sites) != len(base.sites) {
		t.Fatalf("site counts: base %d, head %d", len(base.sites), len(head.sites))
	}
}
