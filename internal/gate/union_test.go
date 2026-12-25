package gate

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/change"
	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/stats"
	"github.com/coderefinery-dev/coderefinery/internal/store"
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
func sitesOf(side stats.Union) []string {
	var out []string
	for _, s := range side.Sites {
		verdict := "not run"
		switch {
		case s.Killed:
			verdict = "killed"
		case s.Ran:
			verdict = "survived"
		}
		killers := slices.Clone(s.Killers)
		slices.Sort(killers)
		out = append(out, fmt.Sprintf("%s:%d %s %s by %v", s.Path, s.Line, s.Mutation, verdict, killers))
	}
	slices.Sort(out)
	return out
}

func scoreTotal(base, head stats.Union) string {
	for _, tot := range totals(Input{Base: Side{Scores: scoresOf(base.Sites)}, Head: Side{Scores: scoresOf(head.Sites)}}) {
		if tot.Name == store.TotalMutationScore {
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
	base, err := stats.ReadUnion(ctx, s, baseRuns, nil)
	must(t, err)
	head, err := stats.ReadUnion(ctx, s, headRuns, nil)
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
	if got := scoresOf(head.Sites); !reflect.DeepEqual(got, wantScores) {
		t.Fatalf("per-function scores\n got %v\nwant %v", got, wantScores)
	}
	// dom's version-1 coverage of index.js is not the changed file's: the
	// union's lines are version 2's (line 20 is no executable line there)
	if got := fmt.Sprint(head.Cov[indexJS].Exec.Ints(), head.Cov[indexJS].Hit.Ints()); got != "[12 16 17 21] [12 16 17]" {
		t.Fatalf("index.js lines (exec, hit): %s", got)
	}

	// smoke: the scope numbers of both sides
	b := stats.TallyUnion(&stats.Snap{}, &base, func(string) bool { return true }).Numbers()
	h := stats.TallyUnion(&stats.Snap{}, &head, func(string) bool { return true }).Numbers()
	if got := fmt.Sprintf("%v %v · %v %v", b["coverage"], b[store.TotalKillRate], h["coverage"], h[store.TotalKillRate]); got != "66.7 100 · 75 100" {
		t.Fatalf("coverage and score, base · head: %s", got)
	}
	if !strings.HasPrefix(sitesOf(head)[0], indexJS) || len(head.Sites) != len(base.Sites) {
		t.Fatalf("site counts: base %d, head %d", len(base.Sites), len(head.Sites))
	}
}

func noChanges() *change.Changes {
	return &change.Changes{Files: map[string]*change.File{}, Deleted: map[string]bool{}, Renames: map[string]string{}}
}

// The ratchet's per-function scores and its Totals mutation score read the
// union: web dom's carried run stands for the sites of its forms that did
// not change, once each, not for every row it holds. Summing the rows of
// every run of the snapshot (the old reading) counted round2 three times,
// toCents' version 1 survivor besides its version 2 verdicts, and
// percentOf's two uncovered sites three times.
func TestAPerCallSideScoresTheUnionNotTheSumOfItsRuns(t *testing.T) {
	ctx := context.Background()
	s, _, _ := unionWorld(t)
	snaps, err := s.Snapshots(ctx)
	must(t, err)
	side, err := ReadSide(ctx, s, snaps[len(snaps)-1], noChanges())
	must(t, err)
	ref := func(form string) string { return findings.Ref(indexJS, "index", form) }
	eq(t, "per-function scores", side.Scores, map[string]Score{ref("defn/round2"): {Killed: 1, Total: 1},
		ref("defn/toCents"): {Killed: 1, Total: 1}, ref("defn/percentOf"): {Total: 2}})
	var total string
	for _, tot := range totals(Input{Head: side}) {
		total = fmt.Sprintf("%s | %s | %.1f", tot.Name, tot.Label, *tot.After)
	}
	eq(t, "Totals", total, "mutation_score | mutation score % (killed / all sites) | 50.0")
	// smoke: the first snapshot (no carried run) reads the same sites it ran
	first, err := ReadSide(ctx, s, snaps[0], nil)
	must(t, err)
	eq(t, "main's sites", len(first.Scores), 3)
	eq(t, "main's round2", first.Scores[ref("defn/round2")], Score{Killed: 1, Total: 1})
}

// A carried run's rows of a file the tree deleted are no site and no
// coverage of the union; a renamed file's rows are the new path's.
func TestTheUnionLeavesOutACarriedRunsRowsOfDeletedFilesAndFollowsRenames(t *testing.T) {
	ctx := context.Background()
	s, _, headRuns := unionWorld(t)

	deleted := noChanges()
	deleted.Deleted[indexJS] = true
	head, err := stats.ReadUnion(ctx, s, headRuns, deleted)
	must(t, err)
	wantKept := []string{
		indexJS + ":12 * → / killed by [apps/web unit packages/core unit]",
		indexJS + ":16 * → / killed by [apps/web unit]",
		indexJS + ":21 / → * not run by []",
		indexJS + ":21 === → !== not run by []",
	}
	eq(t, "without the carried run's rows of the deleted file", sitesOf(head), wantKept)
	eq(t, "web dom hits no line of the union", head.Cov[indexJS].By["apps/web dom"].Ints(), []int(nil))

	renamed := noChanges()
	renamed.Renames[indexJS] = "packages/core/src/main.js"
	head, err = stats.ReadUnion(ctx, s, headRuns, renamed)
	must(t, err)
	const mainJS = "packages/core/src/main.js"
	eq(t, "the carried run's sites sit on the renamed path", sitesOf(head), []string{
		indexJS + ":12 * → / killed by [apps/web unit packages/core unit]",
		indexJS + ":16 * → / killed by [apps/web unit]",
		indexJS + ":21 / → * not run by []",
		indexJS + ":21 === → !== not run by []",
		mainJS + ":12 * → / killed by [apps/web dom]",
		mainJS + ":16 * → / survived by []",
		mainJS + ":20 / → * not run by []",
		mainJS + ":20 === → !== not run by []",
	})
	// smoke: no change set is the old reading, the rows stay where they were
	same, err := stats.ReadUnion(ctx, s, headRuns, nil)
	must(t, err)
	eq(t, "dom counted on index.js", sitesOf(same)[0], indexJS+":12 * → / killed by [apps/web dom apps/web unit packages/core unit]")
}

// A function's span in the head is the tree's: a carried run holds the
// lines of the version it measured, and its functions of a file the own
// runs mutated must not stand over theirs (toCents grew a line, percentOf
// moved down one).
func TestASurvivorsFunctionSpanIsTheTreesNotACarriedRuns(t *testing.T) {
	ctx := context.Background()
	s, _, headRuns := unionWorld(t)
	j := &judgement{s: s, headRuns: headRuns, changes: noChanges()}
	must(t, j.readSpans(ctx))
	ref := func(form string) string { return findings.Ref(indexJS, "index", form) }
	eq(t, "spans", j.spans, map[string]span{ref("defn/round2"): {indexJS, 11, 13}, ref("defn/toCents"): {indexJS, 15, 18},
		ref("defn/percentOf"): {indexJS, 20, 22}})
	// smoke: a carried run of a file no own run mutated reads through the change set
	own := slices.DeleteFunc(slices.Clone(headRuns), func(r store.Run) bool { return !r.Carried })
	shifted := noChanges()
	shifted.Files[indexJS] = &change.File{Path: indexJS, OldPath: indexJS, Hunks: []change.Hunk{{OldStart: 14, OldLines: 0, NewStart: 14, NewLines: 2}}}
	j = &judgement{s: s, headRuns: own, changes: shifted}
	must(t, j.readSpans(ctx))
	eq(t, "dom's spans, two lines inserted above toCents", j.spans[ref("defn/percentOf")], span{indexJS, 21, 23})
	eq(t, "round2 is above the insertion", j.spans[ref("defn/round2")], span{indexJS, 11, 13})
}

func eq(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %#v\nwant %#v", what, got, want)
	}
}

// The rule on killed / (killed + survived) is a kill-rate gate row, not a
// "mutation" one: the Totals line's mutation score (killed / every site,
// an uncovered one not killed) is the other number. Config still writes the
// rule under gates.mutation.
func TestTheKillRateRuleIsAGateRowOfItsOwnName(t *testing.T) {
	ctx := context.Background()
	s, _, headRuns := unionWorld(t)
	head, err := stats.ReadUnion(ctx, s, headRuns, noChanges())
	must(t, err)
	u := &union{j: &judgement{changes: noChanges()}, head: head}
	min := 80.0
	sc := u.scope("repo", "", config.GateRules{Mutation: config.MetricGate{Min: &min}})
	var rows []string
	for _, m := range sc.Metrics {
		rows = append(rows, fmt.Sprintf("%s %s %s %s %s", m.Gate, m.Rule, m.value(), m.rule(), m.Status))
	}
	eq(t, "rows", rows, []string{"kill-rate min 100.0 % min 80 % pass"})
	// smoke: the same sites' mutation score counts the 2 uncovered ones as not killed
	var score string
	for _, tot := range totals(Input{Head: Side{Scores: scoresOf(head.Sites)}}) {
		score = fmt.Sprintf("%s %.1f", tot.Name, *tot.After)
	}
	eq(t, "mutation score", score, "mutation_score 50.0")
}

// A suite's per-call gate counts a changed file its tool never loaded with
// the executable lines another suite's tool reported for the version, not
// our parser's (store.ToolExec): both suites see one denominator.
func TestAPerCallGateReadsTheToolsLinesOfAFileItsToolNeverLoaded(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, t.TempDir(), store.Options{Tool: "vtest", Now: func() time.Time { return time.Unix(0, 0) }})
	must(t, err)
	t.Cleanup(func() { s.Close() })
	var snapID int64
	must(t, s.Update(ctx, func(tx *store.Tx) error {
		snap, err := tx.Snapshot("c1", "tree1", false)
		if err != nil {
			return err
		}
		snapID = snap.ID
		fv, err := tx.FileVersion(indexJS, "blob1", 22)
		if err != nil {
			return err
		}
		for _, su := range []struct {
			project string
			row     store.FileCoverage
		}{
			{"packages/core", store.FileCoverage{FileVersion: fv, Granularity: "branch", Exec: store.BitsOf(12, 16), Hit: store.BitsOf(12)}},
			{"apps/web", store.FileCoverage{FileVersion: fv, Granularity: "line", Exec: store.BitsOf(11, 12, 15, 16, 17), Parsed: true}},
		} {
			mod, err := tx.Module(su.project, "typescript", "vitest")
			if err != nil {
				return err
			}
			u, err := tx.Suite(mod.ID, "unit", "vitest", "")
			if err != nil {
				return err
			}
			rw, err := tx.NewRun(snap.ID, store.RunKey{Module: mod.ID, Suite: u.ID, Layer: store.Coverage, InputHash: "h", Producer: 5, Options: `{"suite":"unit"}`})
			if err != nil {
				return err
			}
			if err := rw.Coverage([]store.FileCoverage{su.row}); err != nil {
				return err
			}
			if err := rw.Finish(store.RunOK, "", 1); err != nil {
				return err
			}
		}
		return nil
	}))
	runs, err := s.Runs(ctx, snapID)
	must(t, err)
	j := &judgement{s: s, headRuns: runs, cov: map[int64]map[string]store.FileCoverage{}}
	var got []string
	for _, r := range runs {
		rows, err := j.coverage(r.ID)
		must(t, err)
		got = append(got, fmt.Sprintf("%s %v %v", r.Module.Dir, rows[indexJS].Exec.Ints(), rows[indexJS].Hit.Ints()))
	}
	slices.Sort(got)
	eq(t, "each suite's rows", got, []string{"apps/web [12 16] []", "packages/core [12 16] [12]"})
}

// A call defers a lost guard another suite of the baseline still guards:
// one that killed its site there (round2: every suite killed it), else one
// that covers its line and may mutate the file (toCents, which web unit
// lost: dom covers line 16). A site no other suite killed or covered
// (percentOf) is not deferred.
func TestALostGuardDefersToTheSuiteThatKilledOrCoversItsSite(t *testing.T) {
	ctx := context.Background()
	s, baseRuns, _ := unionWorld(t)
	snaps, err := s.Snapshots(ctx)
	must(t, err)
	i := slices.IndexFunc(snaps, func(sn store.Snapshot) bool { return sn.Commit == "c1" })
	base := snaps[i] // main's
	call := func(project, suite string) *judgement {
		return &judgement{o: Options{Project: project, Suite: suite, Config: config.Default()}, s: s, base: &base, baseRuns: baseRuns,
			changes: noChanges(), cov: map[int64]map[string]store.FileCoverage{}}
	}
	lost := func(site jsSite, line int) Entry {
		k := findings.MutantKey(findings.LostGuard, indexJS, "index", site.form, "arithmetic", site.original, site.replacement, 0)
		return Entry{Key: k, Kind: findings.LostGuard, Head: &findings.Finding{Key: k, File: indexJS, Line: line}}
	}
	eq(t, "core's round2: killed by another suite", call("packages/core", "unit").deferEntry(lost(round2, 12)),
		"killed by apps/web dom in the baseline")
	eq(t, "web unit's toCents: only web unit killed it, dom covers it", call("apps/web", "unit").deferEntry(lost(toCents, 16)),
		"covered by apps/web dom in the baseline")
	eq(t, "core's percentOf: no other suite guards it", call("packages/core", "unit").deferEntry(lost(percent2, 21)), "")
}
