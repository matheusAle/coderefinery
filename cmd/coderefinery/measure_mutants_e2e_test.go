package main

// End to end: `coderefinery measure --per-test --mutants` through the
// dispatcher (measure -> cmd's mutantsEngine -> internal/mutate), reading
// the mutants and kills back from the store.

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/store"
)

func TestMeasureMutantsWritesMutantsAndKillsThenCarriesThem(t *testing.T) {
	if testing.Short() {
		t.Skip("runs pytest and mutants")
	}
	root := copyFixture(t, "python-footprints")
	needPython(t, root)
	gitRoot(t, root)

	first := measureRun(t, root, "--per-test", "--mutants", "--min-timeout", "300")
	if first.code != 0 {
		t.Fatalf("exit %d\nstdout %s\nstderr %s", first.code, first.stdout, first.stderr)
	}
	if got, want := first.layers("."), []string{"results:ok", "coverage:ok", "footprints:ok", "mutants:ok"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("layers = %v, want %v", got, want)
	}
	s := openStore(t, root)
	ctx := context.Background()
	run := runOf(t, s, first.doc.Snapshot.ID, ".", store.Mutants)
	if note := mutantsNote(first); run.Status != store.RunOK || note != "6 killed, 1 survived, 0 uncovered (7 run, 0 carried)" {
		t.Fatalf("mutants run %+v, layer note %q", run, note)
	}
	ms, err := s.Mutants(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	funcs, err := s.MutantFuncs(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	narrowed := 0
	for _, m := range ms {
		k := fmt.Sprintf("%s:%d %s -> %s @%d", funcs[m.Func].Path, m.Line, m.Original, m.Replacement, m.StartByte)
		got[k] = string(m.Outcome) + " " + strings.Join(m.KilledBy, ",")
		if m.Narrowed {
			narrowed++
		}
	}
	for k, want := range map[string]string{
		"src/shop/pricing.py:16 >= -> > @405": "killed tests/test_quote.py::test_shipping_is_free_from_100",
		"src/shop/pricing.py:12 * -> / @315":  "killed tests/test_quote.py::test_vip_quote_total,tests/unit/test_pricing.py::test_vip_customers_get_their_rate",
		"src/shop/quote.py:12 + -> - @302":    "survived ",
	} {
		if got[k] != want {
			t.Errorf("%s = %q, want %q (have %v)", k, got[k], want, got)
		}
	}
	if len(ms) != 7 || narrowed != 6 {
		t.Fatalf("%d mutants, %d narrowed: %v", len(ms), narrowed, got)
	}
	if f := funcs[ms[0].Func]; f.Form == "" || len(f.Digest) != 64 {
		t.Fatalf("func rows carry the form and digest: %+v", f)
	}

	// same tree: the mutants run is carried with the other layers, no mutant runs
	again := measureRun(t, root, "--per-test", "--mutants")
	if again.code != 0 || again.doc.Snapshot.ID != first.doc.Snapshot.ID {
		t.Fatalf("exit %d snapshot %d\n%s", again.code, again.doc.Snapshot.ID, again.stderr)
	}
	if r := runOf(t, s, again.doc.Snapshot.ID, ".", store.Mutants); r.ID != run.ID {
		t.Fatalf("mutants run %d, want the stored %d", r.ID, run.ID)
	}
	if got := again.layers("."); !reflect.DeepEqual(got, []string{"results:ok", "coverage:ok", "footprints:ok", "mutants:ok"}) ||
		mutantsNote(again) != "6 killed, 1 survived, 0 uncovered (7 run, 0 carried)" || strings.Contains(again.stderr, "test session starts") {
		t.Logf("layers %v note %q", got, mutantsNote(again))
		t.Fatalf("a carried measure runs no test:\n%s", again.stderr)
	}

	// --mutants=all re-runs every site into the same verdicts (the replaced run may reuse the row id)
	all := measureRun(t, root, "--per-test", "--mutants=all", "--min-timeout", "300")
	if all.code != 0 {
		t.Fatalf("exit %d\n%s", all.code, all.stderr)
	}
	rerun := runOf(t, s, all.doc.Snapshot.ID, ".", store.Mutants)
	if note := mutantsNote(all); note != "6 killed, 1 survived, 0 uncovered (7 run, 0 carried)" {
		t.Fatalf("--mutants=all run %+v, layer note %q", rerun, note)
	}
}

// mutantsNote is the root module's mutants layer note in measure's JSON.
func mutantsNote(m measured) string {
	for _, mod := range m.doc.Sections.Modules {
		for _, l := range mod.Layers {
			if mod.Dir == "." && l.Layer == "mutants" {
				return l.Note
			}
		}
	}
	return ""
}
