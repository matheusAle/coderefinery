package main

// End to end: `coderefinery measure --per-test --mutants` through the
// dispatcher (measure -> cmd's mutantsEngine -> internal/mutate), reading
// the mutants and kills back from the store.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// mutantsSummary is python-footprints' mutants note at --min-timeout 300:
// the counts, then the narrowed runs' limits (pytest stores no peaks).
const mutantsSummary = "6 killed, 1 survived, 0 uncovered (7 run, 0 carried); limits: per-test for 7 narrowed run(s) (median 5m0s); " +
	"memory: suite for 7 (no per-test peaks)"

func TestMeasureMutantsWritesMutantsAndKillsThenCarriesThem(t *testing.T) {
	if testing.Short() {
		t.Skip("runs pytest and mutants")
	}
	root := copyFixture(t, "python-footprints")
	needPython(t, root)
	gitRoot(t, root)

	first := measureRun(t, root, "--per-test", "--mutants", "--min-timeout", "300", "--record")
	if first.code != 0 {
		t.Fatalf("exit %d\nstdout %s\nstderr %s", first.code, first.stdout, first.stderr)
	}
	if got, want := first.layers("."), []string{"results:ok", "coverage:ok", "footprints:ok", "mutants:ok"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("layers = %v, want %v", got, want)
	}
	s := openStore(t, root)
	ctx := context.Background()
	run := runOf(t, s, first.doc.Snapshot.ID, ".", store.Mutants)
	if note := mutantsNote(first); run.Status != store.RunOK || note != mutantsSummary {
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
	// measure's record line (--record) carries the mutants layer: 6 of 7 killed.
	if h := historyFile(t, root); len(h) != 1 || h[0].Event != "record" || h[0].Suite != "test" || h[0].Metrics["mutants"] != 7 || h[0].Metrics["killed"] != 6 ||
		h[0].Metrics["survived"] != 1 || h[0].Metrics["uncovered"] != 0 || h[0].Metrics["kill_rate"] != 85.7 || h[0].Metrics["tests"] != 8 ||
		h[0].Totals["mutation_score"] != 85.7 ||
		!reflect.DeepEqual(h[0].Layers, []string{"coverage", "footprints", "mutants", "results"}) {
		t.Fatalf("history = %+v", h)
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
		mutantsNote(again) != mutantsSummary || strings.Contains(again.stderr, "test session starts") {
		t.Logf("layers %v note %q", got, mutantsNote(again))
		t.Fatalf("a carried measure runs no test:\n%s", again.stderr)
	}

	// --mutants=all re-runs every site into the same verdicts (the replaced run may reuse the row id)
	all := measureRun(t, root, "--per-test", "--mutants=all", "--min-timeout", "300")
	if all.code != 0 {
		t.Fatalf("exit %d\n%s", all.code, all.stderr)
	}
	rerun := runOf(t, s, all.doc.Snapshot.ID, ".", store.Mutants)
	if note := mutantsNote(all); note != mutantsSummary {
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

// reactMutants are the sites of lines 23 and 31-33 of fixtures/react's
// Dashboard.tsx (Sidebar's props, its avatar, the notification badge and
// the button) under the fixture's Testing Library dashboard test: React
// operators by label, the others as "original -> replacement".
var reactMutants = []string{
	"src/Dashboard.tsx:23 Layout drop prop locale from <Sidebar/>: survived",
	"src/Dashboard.tsx:23 Layout drop prop notifications from <Sidebar/>: killed",
	"src/Dashboard.tsx:23 Layout drop prop user from <Sidebar/>: killed",
	"src/Dashboard.tsx:23 Layout noop onLogout: killed",
	"src/Dashboard.tsx:31 Sidebar drop prop alt from <img/>: survived",
	"src/Dashboard.tsx:31 Sidebar drop prop src from <img/>: survived",
	"src/Dashboard.tsx:32 Sidebar && -> ||: killed",
	"src/Dashboard.tsx:32 Sidebar 0 -> 1: survived",
	"src/Dashboard.tsx:32 Sidebar > -> >=: survived",
	"src/Dashboard.tsx:32 Sidebar always render <span>: survived",
	"src/Dashboard.tsx:32 Sidebar drop render <span>: killed",
	"src/Dashboard.tsx:33 Sidebar noop onClick: killed",
}

// React operators (drop prop, noop handler, drop/always render) run with
// the plain ones on files that import react, and every kill is credited
// to the dashboard test (old `mutate --react --attribute`).
func TestMeasureMutantsRunReactOperatorsOnTheReactFixture(t *testing.T) {
	if testing.Short() {
		t.Skip("runs vitest and mutants")
	}
	pinAsdfNode(t)
	root := copyFixture(t, "react", "node_modules")
	m := measureRun(t, root, "--no-coverage", "--include-uncovered", "--mutants=all", "--lines", "23,31,32,33",
		"--max-workers", "4", "--min-timeout", "300", "src/Dashboard.tsx")
	if m.code != 0 {
		t.Fatalf("exit %d\n%s", m.code, m.stderr)
	}
	s := openStore(t, root)
	run := runOf(t, s, m.doc.Snapshot.ID, ".", store.Mutants)
	ms, err := s.Mutants(context.Background(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	funcs, err := s.MutantFuncs(context.Background(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, mu := range ms {
		what := mu.Label
		if what == "" {
			what = mu.Original + " -> " + mu.Replacement
		}
		f := funcs[mu.Func]
		got = append(got, fmt.Sprintf("%s:%d %s %s: %s", f.Path, mu.Line, f.Name, what, mu.Outcome))
		if mu.Outcome == store.Killed && (len(mu.KilledBy) == 0 || !strings.HasPrefix(mu.KilledBy[0], "tests/Dashboard.test.tsx::")) {
			t.Errorf("%s: kill not credited to the dashboard test: %v", what, mu.KilledBy)
		}
	}
	sort.Strings(got)
	if !reflect.DeepEqual(got, reactMutants) {
		t.Fatalf("mutants:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(reactMutants, "\n"))
	}
}

// layerNote is a project's layer note in measure's JSON.
func layerNote(m measured, dir, layer string) string {
	for _, mod := range m.doc.Sections.Modules {
		for _, l := range mod.Layers {
			if mod.Dir == dir && l.Layer == layer {
				return l.Note
			}
		}
	}
	return ""
}

// mutants.engine picks the engine (docs/design-mutants-engine.md); a
// project's projects.<dir>.mutants.engine beats it; an unknown value exits
// 1. Both engines store the same verdicts, and the run's note says which
// one ran. svc's counts take in lib's covered sites (mutants.scope covered).
func TestMutantsEngineIsChosenByConfigPerProject(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test and mutants")
	}
	needTools(t, "go")
	root := copyFixture(t, "monorepo-go")
	gitRoot(t, root)
	lib := []string{"--project", "lib", "--suite", "unit", "--mutants=all", "--min-timeout", "120", "--", "go", "test", "./..."}
	bad := measureRun(t, root, append([]string{"--set", "mutants.engine=warp"}, lib...)...)
	if bad.code != 1 || !strings.Contains(bad.stderr, `config: mutants.engine must be "mirrors" or "schemata", got "warp"`) {
		t.Fatalf("an unknown engine: exit %d %q", bad.code, bad.stderr)
	}
	testutil.WriteFile(t, filepath.Join(root, ".coderefinery", "config.json"),
		`{"mutants": {"engine": "schemata", "scope": "covered"}, "projects": {"svc": {"mutants": {"engine": "mirrors"}}}}`)
	got := map[string]string{}
	for _, project := range []string{"lib", "svc"} {
		m := callOK(t, root, append([]string{"--project", project}, lib[2:]...)...)
		note := layerNote(m, project, "mutants")
		counts, engine, _ := strings.Cut(note, "; ")
		got[project] = counts + " | " + strings.SplitN(engine, ";", 2)[0]
	}
	want := map[string]string{
		"lib": "1 killed, 2 survived, 5 uncovered (3 run, 0 carried) | schemata: 3 site(s) switched, 0 by fallback",
		"svc": "7 killed, 2 survived, 4 uncovered (9 run, 0 carried) | ",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mutants notes\n got %q\nwant %q", got, want)
	}
	m := callOK(t, root, append([]string{"--project", "svc", "--set", "projects.svc.mutants.engine=schemata"}, lib[2:]...)...)
	if note := layerNote(m, "svc", "mutants"); !strings.HasPrefix(note, "7 killed, 2 survived, 4 uncovered (9 run, 0 carried); schemata: 9 site(s) switched") {
		t.Fatalf("--set beats the file: %q", note)
	}
	for _, dir := range []string{"mutants", "workers"} {
		if _, err := os.Stat(filepath.Join(root, ".coderefinery", "work", dir)); !os.IsNotExist(err) {
			t.Errorf("work/%s is left: %v", dir, err)
		}
	}
}
