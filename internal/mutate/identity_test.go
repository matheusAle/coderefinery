package mutate

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/store"
)

// cover replaces the demo's coverage run: only lines are hit.
func (d *demoStore) cover(t *testing.T, lines ...int) {
	t.Helper()
	ctx := context.Background()
	source := readFile(t, filepath.Join(d.root, "src", "demo.py"))
	fv, ok, err := d.s.FindFileVersion(ctx, "src/demo.py", gitBlob([]byte(source)))
	if err != nil || !ok {
		t.Fatalf("file version: %v %v", ok, err)
	}
	err = d.s.Update(ctx, func(tx *store.Tx) error {
		rw, err := tx.NewRun(d.snap, store.RunKey{Module: d.mod, Layer: store.Coverage, InputHash: fmt.Sprint("cover ", fv.ID, lines), Producer: 1})
		if err != nil {
			return err
		}
		if err := rw.Coverage([]store.FileCoverage{{FileVersion: fv.ID, Exec: store.BitsRange(1, strings.Count(source, "\n")),
			Hit: store.BitsOf(lines...)}}); err != nil {
			return err
		}
		d.cov = rw.ID()
		return rw.Finish(store.RunOK, "", 1)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// impact is the demo request in impact mode against base (0 = a base
// without mutants), no function changed.
func (d *demoStore) impact(runner Runner, base int64) Request {
	req := d.request(runner, ModeChanged)
	req.Changed = func(string, int, int) bool { return false }
	req.BaseStore, req.BaseMutants = d.s, base
	return req
}

// The demo's add has `a + b` on lines 3 and 4. With line 4 uncovered, an
// impact run against a base without mutants stores line 4's site only; the
// next impact run must not take line 3's site for it (the old key numbered
// repeats over the stored sites of the function, so line 3 became "the
// first + -> -", matched line 4's uncovered row and ran again).
func TestAPartialBaseLeavesUnjudgedSitesOut(t *testing.T) {
	d := newDemoStore(t, true)
	d.cover(t, 1, 2, 3)
	suite := &demoSuite{}
	partial, err := Measure(context.Background(), d.s, d.impact(suite, 0))
	if err != nil {
		t.Fatal(err)
	}
	only4 := map[string]string{"4 + -> -": "uncovered"}
	if got := outcomesByLine(partial.Mutants); !reflect.DeepEqual(got, only4) || len(suite.runs) != 0 {
		t.Fatalf("a base without mutants stores the uncovered site only: %v, %d runs", got, len(suite.runs))
	}
	// numbered over every site: line 4's is add's second `+ -> -` (refine's key #1, as in a full run)
	if partial.Mutants[0].Nth != 2 {
		t.Fatalf("line 4's nth %d, want 2", partial.Mutants[0].Nth)
	}
	stored, err := d.s.Mutants(context.Background(), partial.Run)
	if err != nil || len(stored) != 1 || stored[0].Nth != 2 {
		t.Fatalf("stored nth: %v %+v", err, stored)
	}

	next, err := Measure(context.Background(), d.s, d.impact(suite, partial.Run))
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomesByLine(next.Mutants); !reflect.DeepEqual(got, only4) {
		t.Fatalf("against the partial base: %v, want line 4 uncovered only", got)
	}
	if len(suite.runs) != 0 || next.Ran != 0 || next.Carried != 0 || next.Uncovered != 1 {
		t.Fatalf("nothing runs or carries: %d runs, %+v", len(suite.runs), next)
	}

	// smoke: line 3 does run when its function changes
	changed := d.impact(suite, partial.Run)
	changed.Changed = func(_ string, lo, hi int) bool { return lo <= 3 && 3 <= hi }
	rep, err := Measure(context.Background(), d.s, changed)
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomesByLine(rep.Mutants); got["3 + -> -"] != "killed "+demoID("test_pos") || rep.Ran != 3 {
		t.Fatalf("a changed function runs: %v ran %d", got, rep.Ran)
	}
}

// A base that judged every site carries each one to its own site: line 3's
// kill stays line 3's, line 4 stays uncovered, after a line is added above.
func TestAFullBaseCarriesEachSiteToItself(t *testing.T) {
	d := newDemoStore(t, true)
	d.cover(t, 1, 2, 3)
	full, err := Measure(context.Background(), d.s, d.request(&demoSuite{}, ModeAll))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"2 > -> >=": "survived", "2 0 -> 1": "survived", "3 + -> -": "killed " + demoID("test_pos"),
		"4 + -> -": "uncovered"}
	if got := outcomesByLine(full.Mutants); !reflect.DeepEqual(got, want) {
		t.Fatalf("full %v", got)
	}

	shifted := "import os\n" + addSource
	d.layers(t, shifted, true)
	d.cover(t, 2, 3, 4)
	suite := &demoSuite{}
	rep, err := Measure(context.Background(), d.s, d.impact(suite, full.Run))
	if err != nil {
		t.Fatal(err)
	}
	moved := map[string]string{"3 > -> >=": "survived", "3 0 -> 1": "survived", "4 + -> -": "killed " + demoID("test_pos"),
		"5 + -> -": "uncovered"}
	if got := outcomesByLine(rep.Mutants); !reflect.DeepEqual(got, moved) {
		t.Fatalf("carried %v, want %v", got, moved)
	}
	if len(suite.runs) != 0 || rep.Carried != 3 || rep.Ran != 0 {
		t.Fatalf("every covered site carries: %d runs, %+v", len(suite.runs), rep)
	}
}

// identities: a site's identity is its function, its line within it and
// the mutation, numbered per line; moving the function keeps it, and a
// partial previous run makes an ambiguous repeat match nothing.
func TestSiteIdentitiesAreRelativeToTheirFunction(t *testing.T) {
	root := tempRoot(t)
	two := "def add(a, b):\n    return a + b + 1\n\n\ndef sub(a, b):\n    return a + b\n"
	unit := func(source string) (*fileUnit, []Site) {
		writeFile(t, filepath.Join(root, "src", "m.py"), source)
		u := newFileUnit(source, filepath.Join(root, "src", "m.py"), root, "src/m.py")
		return u, u.sites()
	}
	u, sites := unit(two)
	ids := u.identities("src/m.py", sites)
	byDesc := map[string]identity{}
	for i, s := range sites {
		byDesc[s.FormID+" "+s.Description()+" "+string(rune('0'+ids[i].n))] = ids[i]
	}
	plus0, plus1, sub := byDesc["defn/add + -> - 0"], byDesc["defn/add + -> - 1"], byDesc["defn/sub + -> - 0"]
	if plus0.line != 1 || plus1.line != 1 || plus0.n != 0 || plus1.n != 1 || sub.line != 1 || sub.fn != 0 || sub.form != "defn/sub" {
		t.Fatalf("identities %+v", byDesc)
	}

	// sub moved down and add edited: sub's identities are unchanged
	u2, sites2 := unit("import os\n\n\ndef add(a, b):\n    x = a\n    return x + b + 1\n\n\ndef sub(a, b):\n    return a + b\n")
	var moved []identity
	for i, id := range u2.identities("src/m.py", sites2) {
		if sites2[i].FormID == "defn/sub" {
			moved = append(moved, id)
		}
	}
	var before []identity
	for i, id := range ids {
		if sites[i].FormID == "defn/sub" {
			before = append(before, id)
		}
	}
	if len(before) == 0 || !reflect.DeepEqual(moved, before) {
		t.Fatalf("sub moved: %+v, before %+v", moved, before)
	}

	// a previous run with one of add's two `+ -> -`: neither is matched
	writeFile(t, filepath.Join(root, "src", "m.py"), two)
	e := &engine{req: Request{IncludeUncovered: true, Mode: ModeChanged, Coverage: 0}, root: root, prev: map[identity]store.Mutant{},
		prevKeys: map[siteKey]int{plus0.siteKey: 1}, cov: map[string]store.FileCoverage{}, ctx: context.Background(), stderr: &strings.Builder{}}
	e.prev[plus0] = store.Mutant{Outcome: store.Killed}
	if err := e.addFile(File{Path: "src/m.py"}); err != nil {
		t.Fatal(err)
	}
	f := e.files[0]
	var ambiguous, matched int
	for i, id := range f.ident {
		if id.siteKey == plus0.siteKey && id.n < 0 {
			ambiguous++
		}
		if _, ok := e.prev[f.ident[i]]; ok {
			matched++
		}
	}
	if ambiguous != 2 || matched != 0 {
		t.Fatalf("partial repeat: %d ambiguous, %d matched; %+v", ambiguous, matched, f.ident)
	}
}
