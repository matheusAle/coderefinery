package stats

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/change"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// killWorld is a baseline whose unit suite mutated three files: a.go's Add
// (killed by TestAdd), b.go's Sub (killed by TestSub) and c.go's Mul (its
// `*` survived, its `+` killed only by <timeout>); its e2e suite killed
// a.go's site again.
func killWorld(t *testing.T) (*store.Store, int64) {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(ctx, t.TempDir(), store.Options{Tool: "vtest", Now: func() time.Time { return time.Unix(0, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	var snapID int64
	err = s.Update(ctx, func(tx *store.Tx) error {
		snap, err := tx.Snapshot("c1", "tree1", false)
		if err != nil {
			return err
		}
		snapID = snap.ID
		fns := map[string]*store.Func{}
		for _, f := range []struct{ path, name string }{{"a.go", "Add"}, {"b.go", "Sub"}, {"c.go", "Mul"}} {
			fv, err := tx.FileVersion(f.path, "blob-"+f.path, 5)
			if err != nil {
				return err
			}
			fn := []store.Func{{FileVersion: fv, Namespace: "pkg", Name: f.name, Form: "defn/" + f.name, StartLine: 3, EndLine: 5,
				StartByte: 10, EndByte: 60, Complexity: 1, Digest: "d-" + f.name}}
			if err := tx.Funcs(fn); err != nil {
				return err
			}
			fns[f.path] = &fn[0]
		}
		site := func(path, op, from, to string, outcome store.Outcome, sentinel string, killers ...string) store.Mutant {
			return store.Mutant{Func: fns[path].ID, Site: path + from, Line: 4, StartByte: 30, EndByte: 31, Op: op, Original: from,
				Replacement: to, Outcome: outcome, Sentinel: sentinel, KilledBy: killers, Nth: 1}
		}
		for _, su := range []struct {
			name, kind string
			mutants    []store.Mutant
		}{
			{"unit", "", []store.Mutant{site("a.go", "arithmetic", "+", "-", store.Killed, "", "pkg::TestAdd"),
				site("b.go", "arithmetic", "-", "+", store.Killed, "", "pkg::TestSub"),
				site("c.go", "arithmetic", "*", "/", store.Survived, ""),
				site("c.go", "arithmetic", "+", "-", store.Killed, store.SentinelTimeout)}},
			{"e2e", store.KindE2E, []store.Mutant{site("a.go", "arithmetic", "+", "-", store.Killed, "", "pkg::TestFlow")}},
		} {
			mod, err := tx.Module(".", "go", "go")
			if err != nil {
				return err
			}
			u, err := tx.Suite(mod.ID, su.name, "go", su.kind)
			if err != nil {
				return err
			}
			rw, err := tx.NewRun(snap.ID, store.RunKey{Module: mod.ID, Suite: u.ID, Layer: store.Mutants, InputHash: "h", Producer: 7,
				Options: `{"suite":"` + su.name + `"}`})
			if err != nil {
				return err
			}
			if err := rw.Mutants(su.mutants); err != nil {
				return err
			}
			if err := rw.Finish(store.RunOK, "", 1); err != nil {
				return err
			}
		}
		return tx.CompleteSnapshot(snapID)
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, snapID
}

// killLines is "<lost-guard key> by <tests> in <suites>" per kill.
func killLines(kills map[string]*Kill) []string {
	var out []string
	for _, k := range kills {
		out = append(out, string(k.Key(findings.LostGuard))+" by "+strings.Join(k.Tests, ", ")+" in "+strings.Join(k.Suites, ", "))
	}
	sort.Strings(out)
	return out
}

// A lost guard is judged against these kills: every killed site once, with
// the tests and suites that killed it (a sentinel when no test did), on the
// later tree's paths. A renamed file's kills follow it (store.Current.Follow);
// a deleted file's are left out; a survivor is no kill.
func TestKillsFollowARenameAndLeaveOutADeletedFile(t *testing.T) {
	s, snap := killWorld(t)
	ctx := context.Background()

	same, err := Kills(ctx, s, snap, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"lost-guard:a.go#pkg/defn/Add#arithmetic:+→-#0 by pkg::TestAdd, pkg::TestFlow in . e2e, . unit",
		"lost-guard:b.go#pkg/defn/Sub#arithmetic:-→+#0 by pkg::TestSub in . unit",
		"lost-guard:c.go#pkg/defn/Mul#arithmetic:+→-#0 by <timeout> in . unit",
	}
	if got := killLines(same); !reflect.DeepEqual(got, want) {
		t.Fatalf("the same tree's kills\n got %q\nwant %q", got, want)
	}

	moved, err := Kills(ctx, s, snap, &change.Changes{Files: map[string]*change.File{}, Deleted: map[string]bool{"b.go": true},
		Renames: map[string]string{"a.go": "sum/add.go"}})
	if err != nil {
		t.Fatal(err)
	}
	want = []string{
		"lost-guard:c.go#pkg/defn/Mul#arithmetic:+→-#0 by <timeout> in . unit",
		"lost-guard:sum/add.go#pkg/defn/Add#arithmetic:+→-#0 by pkg::TestAdd, pkg::TestFlow in . e2e, . unit",
	}
	if got := killLines(moved); !reflect.DeepEqual(got, want) {
		t.Fatalf("after a rename and a delete\n got %q\nwant %q", got, want)
	}
	// smoke: the site keys are the renamed tree's, as the head's mutants name them
	for k, kill := range moved {
		if kill.Func.Path == "sum/add.go" && k != store.SiteKey(kill.Func, kill.Mutant) {
			t.Fatalf("key %q is not the head's site key", k)
		}
	}
}

// lost_guards counts refine's lost guards in the scope's files once refine
// judged them against a baseline; a refine with no baseline stores the
// lost-guards not-judged row, and the number is absent with the reason,
// never 0.
func TestLostGuardsIsANumberOnlyWhenRefineHadABaseline(t *testing.T) {
	ctx := context.Background()
	s, snapID := killWorld(t)
	snap, ok, err := s.SnapshotByID(ctx, snapID)
	if err != nil || !ok {
		t.Fatalf("snapshot %d: %v", snapID, err)
	}
	lost := findings.Finding{Key: findings.MutantKey(findings.LostGuard, "a.go", "pkg", "defn/Add", "arithmetic", "+", "-", 0),
		File: "a.go", Line: 4, Over: true}
	tally := func(t *testing.T, njs []store.NotJudged) (map[string]float64, map[string]float64, string) {
		t.Helper()
		if err := s.Update(ctx, func(tx *store.Tx) error {
			return tx.WriteFindings(snapID, findings.Refine, []findings.Finding{lost}, njs)
		}); err != nil {
			t.Fatal(err)
		}
		sn, err := Load(ctx, s, snap)
		if err != nil {
			t.Fatal(err)
		}
		repo, err := sn.Tally(ctx, s, Repo())
		if err != nil {
			t.Fatal(err)
		}
		other, err := sn.Tally(ctx, s, Scope{In: func(p string) bool { return p == "b.go" }})
		if err != nil {
			t.Fatal(err)
		}
		numbers := repo.Numbers()
		return numbers, other.Numbers(), sn.reasons(repo, numbers, report.Call{}, ByRepo)[LostGuards]
	}

	repo, other, why := tally(t, nil)
	if repo[LostGuards] != 1 || other[LostGuards] != 0 || why != "" {
		t.Fatalf("judged: repo %v, b.go %v, reason %q", repo[LostGuards], other[LostGuards], why)
	}
	_, inB := other[LostGuards]
	if !inB {
		t.Fatal("judged: b.go's lost guards absent, want 0")
	}

	repo, _, why = tally(t, []store.NotJudged{{Layer: findings.Refine, Section: LostGuardsSection, Reason: "no baseline"}})
	if _, ok := repo[LostGuards]; ok || why != "refine had no baseline: run coderefinery refine --base REF, or a gate" {
		t.Fatalf("not judged: repo %v, reason %q", repo, why)
	}
}
