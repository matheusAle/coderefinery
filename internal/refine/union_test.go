package refine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// fixtures/monorepo-python's core: clamp (1-6), round2 (9-10), to_cents
// (13-14), percent_of (17-18).
const coreInit = `def clamp(n, lo, hi):
    if n < lo:
        return lo
    if n > hi:
        return hi
    return n


def round2(n):
    return round(n * 100) / 100


def to_cents(n):
    return round(n * 100)


def percent_of(part, total):
    return 0 if total == 0 else part / total * 100
`

const corePath = "core/src/mcore/__init__.py"

// clampArcs are clamp's branch arcs (coverage.py ids "from>to"): the low
// arm 2>3, past it 2>4, the high arm 4>5, the middle 4>6.
var clampArcs = []string{"2>3", "2>4", "4>5", "4>6"}

// covRows is one suite's coverage of corePath: hit lines and taken arcs.
type covRows struct {
	hit   []int
	taken []string
}

// suiteRun is one (project, suite) of a seeded snapshot: its tests (the
// results run), its coverage of corePath, its mutants and its tests'
// footprints on corePath (test key -> lines; nil: no footprints run).
// scope is the mutants run key's (measure.MutantsRequest.Scope).
type suiteRun struct {
	project, name, kind string
	scope               string
	tests               []store.Test
	cov                 *covRows
	mutants             []store.Mutant
	footprints          map[string][]int
}

// seed writes one complete snapshot of the world's tree with each suite's
// runs (language python); every mutant is in clamp.
func seed(t *testing.T, w *world, suites ...suiteRun) {
	t.Helper()
	tree, err := measure.ReadTree(w.root)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(w.ctx, w.root, store.Options{Tool: "vtest"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	err = s.Update(w.ctx, func(tx *store.Tx) error {
		snap, err := tx.Snapshot(tree.Commit, tree.Hash, tree.Dirty)
		if err != nil {
			return err
		}
		fv, err := tx.FileVersion(corePath, tree.Blobs[corePath], 18)
		if err != nil {
			return err
		}
		var units []store.Unit
		for _, a := range clampArcs {
			var from, to int
			if _, err := fmt.Sscanf(a, "%d>%d", &from, &to); err != nil {
				return err
			}
			units = append(units, store.Unit{UID: a, Kind: "arc", Line: from, To: to})
		}
		ords, err := tx.Units(fv, units)
		if err != nil {
			return err
		}
		digest := w.digest
		if digest == "" {
			digest = "d"
		}
		fns := []store.Func{{FileVersion: fv, Namespace: "mcore", Name: "clamp", Form: "defn/clamp", StartLine: 1, EndLine: 6,
			StartByte: 0, EndByte: 90, Complexity: 3, Digest: digest}}
		if err := tx.Funcs(fns); err != nil {
			return err
		}
		exec := store.BitsOf(1, 2, 3, 4, 5, 6, 9, 10, 13, 14, 17, 18)
		for _, su := range suites {
			mod, err := tx.Module(su.project, "python", "pytest")
			if err != nil {
				return err
			}
			u, err := tx.Suite(mod.ID, su.name, "pytest", su.kind)
			if err != nil {
				return err
			}
			key := func(l store.Layer) store.RunKey {
				producer := 1
				if l == store.Results {
					producer = store.LogsProducer
				}
				return store.RunKey{Module: mod.ID, Suite: u.ID, Layer: l, InputHash: "h", Producer: producer, Options: `{"suite":"` + su.name + `"}`}
			}
			rw, err := tx.NewRun(snap.ID, key(store.Results))
			if err != nil {
				return err
			}
			if err := rw.Tests(su.tests); err != nil {
				return err
			}
			if err := rw.Finish(store.RunOK, "", 1); err != nil {
				return err
			}
			if su.cov != nil {
				var all, taken store.Bits
				for _, a := range clampArcs {
					all.Set(ords[a])
				}
				for _, a := range su.cov.taken {
					taken.Set(ords[a])
				}
				rw, err := tx.NewRun(snap.ID, key(store.Coverage))
				if err != nil {
					return err
				}
				if err := rw.Coverage([]store.FileCoverage{{FileVersion: fv, Granularity: "branch", Exec: exec, Hit: store.BitsOf(su.cov.hit...),
					Units: all, Taken: taken}}); err != nil {
					return err
				}
				if err := rw.Finish(store.RunOK, "", 1); err != nil {
					return err
				}
			}
			if su.footprints != nil {
				rw, err := tx.NewRun(snap.ID, key(store.Footprints))
				if err != nil {
					return err
				}
				if err := rw.Tests(su.tests); err != nil {
					return err
				}
				var fps []store.Footprint
				for _, id := range sortedKeys(su.footprints) {
					fps = append(fps, store.Footprint{Test: id, FileVersion: fv, Lines: store.BitsOf(su.footprints[id]...)})
				}
				if err := rw.Footprints(fps); err != nil {
					return err
				}
				if err := rw.Finish(store.RunOK, "", 1); err != nil {
					return err
				}
			}
			if su.mutants != nil {
				for i := range su.mutants {
					su.mutants[i].Func = fns[0].ID
				}
				mk := key(store.Mutants)
				if su.scope != "" {
					mk.Options = `{"scope":"` + su.scope + `","suite":"` + su.name + `"}`
				}
				rw, err := tx.NewRun(snap.ID, mk)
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
		}
		return tx.CompleteSnapshot(snap.ID)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func monoWorld(t *testing.T) *world {
	t.Helper()
	root := t.TempDir()
	write(t, root, corePath, coreInit)
	write(t, root, "core/tests/test_core.py", "def test_x():\n    pass\n")
	write(t, root, "api/tests/test_price.py", "def test_y():\n    pass\n")
	return &world{root: root, ctx: context.Background()}
}

func pyTest(file, name string) store.Test {
	id := file + "::" + name
	return store.Test{Key: id, Locator: file, File: file, Name: name, Base: id, Status: store.TestPass, Duration: 0.01}
}

// gapTexts is the gaps rows of a kind, "function: text".
func gapTexts(t *testing.T, res *Result, kind findings.Kind) []string {
	t.Helper()
	var out []string
	for _, s := range res.Text {
		if s.Name != Gaps || s.Table == nil {
			continue
		}
		index := findings.Index(res.Findings)
		for _, row := range s.Table.Rows {
			for _, f := range index {
				if string(f.Short) == row[0] && f.Kind == kind {
					out = append(out, row[2]+": "+row[3])
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

func gapKeys(res *Result, kind findings.Kind) []string {
	var out []string
	for _, f := range res.Findings {
		if f.Kind == kind {
			out = append(out, string(f.Key))
		}
	}
	sort.Strings(out)
	return out
}

// design-monorepo §8.2: an arm is untested only when every suite that is
// not e2e misses it. core's own suite misses clamp's high arm (4>5) and
// api's takes it, so the union has no untested arm; core alone, or core
// with an e2e suite that takes it, leaves 4>5 untested.
func TestUntestedArmNeedsEverySuiteToMissIt(t *testing.T) {
	core := suiteRun{project: "core", name: "unit", tests: []store.Test{pyTest("core/tests/test_core.py", "test_x")},
		cov: &covRows{hit: []int{1, 2, 3, 4, 6, 9, 10, 13, 17}, taken: []string{"2>3", "2>4", "4>6"}}}
	api := suiteRun{project: "api", name: "unit", tests: []store.Test{pyTest("api/tests/test_price.py", "test_y")},
		cov: &covRows{hit: []int{1, 2, 4, 5, 6, 9, 10, 13, 14, 17}, taken: []string{"2>4", "4>5", "4>6"}}}
	e2e := suiteRun{project: "api", name: "e2e", kind: store.KindE2E, tests: []store.Test{pyTest("api/e2e/test_buy.py", "test_buy")},
		cov: &covRows{hit: []int{1, 2, 4, 5, 6, 13, 17, 18}, taken: []string{"2>4", "4>5", "4>6"}}}
	cases := []struct {
		name   string
		suites []suiteRun
		want   []string
	}{
		{"core alone", []suiteRun{core}, []string{"4>5"}},
		{"core and api: the union takes every arm", []suiteRun{core, api}, nil},
		{"core and an e2e suite: e2e never counts", []suiteRun{core, e2e}, []string{"4>5"}},
	}
	for _, c := range cases {
		w := monoWorld(t)
		seed(t, w, c.suites...)
		res := run(t, w, func(o *Options) { o.Only = map[string]bool{Gaps: true} })
		var got []string
		for _, f := range res.Findings {
			if f.Kind == findings.Arm {
				var d struct {
					Unit     string `json:"unit"`
					Function string `json:"function"`
				}
				if err := json.Unmarshal(f.Detail, &d); err != nil {
					t.Fatal(err)
				}
				got = append(got, d.Unit)
				if d.Function != "mcore/clamp" || f.File != corePath || f.Line != 4 {
					t.Errorf("%s: arm %+v %+v", c.name, f, d)
				}
			}
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: untested arms %v, want %v", c.name, got, c.want)
		}
		if n := res.Sections[Gaps].(map[string]any)["arms"]; n != len(c.want) {
			t.Errorf("%s: arms %v, want %d", c.name, n, len(c.want))
		}
	}
	// smoke: the text of the high arm
	w := monoWorld(t)
	seed(t, w, core)
	if got := gapTexts(t, run(t, w, nil), findings.Arm); !reflect.DeepEqual(got, []string{"mcore/clamp: if n > hi · true arm never taken"}) {
		t.Errorf("text %v", got)
	}
}

// design-monorepo §8.4, §12.4: to_cents runs only in api's suite (tested by
// dependents only, naming both projects); percent_of runs only in an e2e
// suite (only covered by e2e); clamp and round2 run in core's own suite.
func TestOnlyCoveredByE2eIsListed(t *testing.T) {
	w := monoWorld(t)
	seed(t, w,
		suiteRun{project: "core", name: "unit", tests: []store.Test{pyTest("core/tests/test_core.py", "test_x")},
			cov: &covRows{hit: []int{1, 2, 3, 4, 6, 9, 10, 13, 17}, taken: []string{"2>3", "2>4", "4>6"}}},
		suiteRun{project: "api", name: "unit", tests: []store.Test{pyTest("api/tests/test_price.py", "test_y")},
			cov: &covRows{hit: []int{1, 2, 4, 5, 6, 9, 10, 13, 14, 17}, taken: []string{"2>4", "4>5", "4>6"}}},
		suiteRun{project: "api", name: "e2e", kind: store.KindE2E, tests: []store.Test{pyTest("api/e2e/test_buy.py", "test_buy")},
			cov: &covRows{hit: []int{1, 13, 17, 18}}},
	)
	res := run(t, w, nil)
	if got, want := gapKeys(res, findings.E2EOnly), []string{"e2e-only:" + corePath + "#mcore/percent_of"}; !reflect.DeepEqual(got, want) {
		t.Errorf("e2e only %v, want %v", got, want)
	}
	if got, want := gapTexts(t, res, findings.E2EOnly), []string{"mcore/percent_of: only covered by e2e (api e2e): add a unit or integration test"}; !reflect.DeepEqual(got, want) {
		t.Errorf("e2e only text %v, want %v", got, want)
	}
	if got, want := gapTexts(t, res, findings.DependentsOnly), []string{
		"mcore/to_cents: tested by dependents only: core to_cents ← api unit: push a test down into core"}; !reflect.DeepEqual(got, want) {
		t.Errorf("dependents only %v, want %v", got, want)
	}
	sec := res.Sections[Gaps].(map[string]any)
	if sec["e2e_only"] != 1 || sec["dependents_only"] != 1 || sec["arms"] != 0 {
		t.Errorf("gaps section %v", sec)
	}
	// smoke: the summary names both, and they are advice (no exit 3)
	var out bytes.Buffer
	report.Text{Sections: res.Text}.Write(&out)
	if !strings.Contains(out.String(), "1 only covered by e2e, 1 tested by dependents only") || res.Exit != report.ExitOK {
		t.Errorf("exit %d text:\n%s", res.Exit, out.String())
	}
}

// design-monorepo §8.4: the dependents named are the suites that run the
// function. api's integration suite runs round2 of the same file (and its
// def lines on import) but not to_cents' body, so only api unit is named.
func TestDependentsOnlyNamesTheSuitesThatRunTheFunction(t *testing.T) {
	w := monoWorld(t)
	seed(t, w,
		suiteRun{project: "core", name: "unit", tests: []store.Test{pyTest("core/tests/test_core.py", "test_x")},
			cov: &covRows{hit: []int{1, 2, 3, 4, 6, 9, 10, 13, 17}, taken: []string{"2>3", "2>4", "4>6"}}},
		suiteRun{project: "api", name: "unit", tests: []store.Test{pyTest("api/tests/test_price.py", "test_y")},
			cov: &covRows{hit: []int{1, 2, 4, 5, 6, 9, 10, 13, 14, 17}, taken: []string{"2>4", "4>5", "4>6"}}},
		suiteRun{project: "api", name: "integration", kind: store.KindIntegration, tests: []store.Test{pyTest("api/tests/test_checkout.py", "test_z")},
			cov: &covRows{hit: []int{1, 9, 10, 13, 17}}},
	)
	res := run(t, w, nil)
	if got, want := gapTexts(t, res, findings.DependentsOnly), []string{
		"mcore/to_cents: tested by dependents only: core to_cents ← api unit: push a test down into core"}; !reflect.DeepEqual(got, want) {
		t.Errorf("dependents only %v, want %v", got, want)
	}
	// smoke: one finding, whose detail names the one dependent suite
	var d struct {
		Dependents []string `json:"dependents"`
	}
	for _, f := range res.Findings {
		if f.Kind == findings.DependentsOnly {
			if err := json.Unmarshal(f.Detail, &d); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !reflect.DeepEqual(d.Dependents, []string{"api unit"}) || res.Sections[Gaps].(map[string]any)["dependents_only"] != 1 {
		t.Errorf("detail %v, section %v", d.Dependents, res.Sections[Gaps])
	}
}

// design-tests §4, design-monorepo §2: a suite's declared kind is the
// level of each of its tests, over the path rule and fan-out inference;
// without one the level stays inferred. Both suites kill clamp's mutant:
// declared, the kinds differ and levels advises keeping the unit test.
func TestKindOverridesInferredLevel(t *testing.T) {
	// app, not api: an api/ dir is the api level by the path rule
	coreTest, apiTest := pyTest("core/tests/test_core.py", "test_x"), pyTest("app/tests/test_price.py", "test_y")
	m := func(killer string) []store.Mutant {
		return []store.Mutant{mut("s1", 4, 50, ">", ">=", store.Killed, killer)}
	}
	for _, c := range []struct {
		kind      string
		apiLevel  string
		inferred  bool
		levelKeys []string
	}{
		{"", "unit", true, nil},
		{store.KindIntegration, "integration", false, []string{"level:" + corePath + "#mcore/defn/clamp"}},
	} {
		w := monoWorld(t)
		seed(t, w,
			suiteRun{project: "core", name: "unit", tests: []store.Test{coreTest}, mutants: m(coreTest.Key)},
			suiteRun{project: "app", name: "it", kind: c.kind, tests: []store.Test{apiTest}, mutants: m(apiTest.Key)})
		res := run(t, w, nil)
		rows := killRows(t, res)
		api, core := rows[apiTest.Key], rows[coreTest.Key]
		if api.Level != c.apiLevel || api.LevelInferred != c.inferred || core.Level != "unit" || !core.LevelInferred {
			t.Errorf("kind %q: api %s inferred %v, core %s inferred %v", c.kind, api.Level, api.LevelInferred, core.Level, core.LevelInferred)
		}
		if got := gapKeys(res, findings.Level); !reflect.DeepEqual(got, c.levelKeys) {
			t.Errorf("kind %q: levels %v, want %v", c.kind, got, c.levelKeys)
		}
	}
}

// design-monorepo §13.1 decision 6: an e2e suite is never mutated, so its
// tests are left out of the kill matrix (never zero-kill), listed apart.
func TestE2eTestsAreLeftOutOfTheKillMatrix(t *testing.T) {
	w := monoWorld(t)
	coreTest, e2eTest := pyTest("core/tests/test_core.py", "test_x"), pyTest("api/e2e/test_buy.py", "test_buy")
	seed(t, w,
		suiteRun{project: "core", name: "unit", tests: []store.Test{coreTest}, mutants: []store.Mutant{mut("s1", 4, 50, ">", ">=", store.Killed, coreTest.Key)}},
		suiteRun{project: "api", name: "e2e", kind: store.KindE2E, tests: []store.Test{e2eTest}})
	res := run(t, w, func(o *Options) { o.Config = config.Default() })
	if _, ok := killRows(t, res)[e2eTest.Key]; ok {
		t.Error("an e2e test is no kills row")
	}
	if lo := res.Sections[Kills].(map[string]any)["left_out"].(map[string][]string); !reflect.DeepEqual(lo["e2e"], []string{e2eTest.Key}) {
		t.Errorf("left out %v", lo)
	}
	if got := gapKeys(res, findings.ZeroKill); len(got) != 0 {
		t.Errorf("zero-kill %v", got)
	}
}

// design-monorepo §13.4: a pragma in a covered file is a coverage-ignore
// finding keyed by file and line, advice until the gates judge it.
func TestCoverageIgnorePragmaIsAFinding(t *testing.T) {
	w := monoWorld(t)
	write(t, w.root, corePath, strings.Replace(coreInit, "def percent_of(part, total):", "def percent_of(part, total):  # pragma: no cover", 1))
	seed(t, w, suiteRun{project: "core", name: "unit", tests: []store.Test{pyTest("core/tests/test_core.py", "test_x")},
		cov: &covRows{hit: []int{1, 2, 3, 4, 6, 9, 10, 13}, taken: []string{"2>3", "2>4", "4>6"}}})
	res := run(t, w, func(o *Options) { o.Only = map[string]bool{Gaps: true} })
	if got, want := gapKeys(res, findings.CoverageIgnore), []string{"coverage-ignore:" + corePath + ":17"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("coverage-ignore %v, want %v", got, want)
	}
	f := findings.Index(res.Findings)[findings.CoverageIgnoreKey(corePath, 17)]
	if f.Severity != findings.Advice || f.Line != 17 || string(f.Detail) != `{"lines":2,"pragma":"# pragma: no cover"}` {
		t.Errorf("finding %+v %s", f, f.Detail)
	}
}

// design-monorepo §8.4: a footprint finding whose test and dependency are
// in different projects names both; within one project it is unchanged.
func TestFootprintAdviceAcrossProjectsNamesBoth(t *testing.T) {
	j := &judge{d: &data{projects: []string{"apps/web", "packages/core"}},
		testFile: map[string]string{"web": "apps/web/test/price.test.js", "core": "packages/core/test/core.test.js"}}
	g := footprint.OnlyGuard{Test: "web", Function: "index/clamp", File: "packages/core/src/index.js", Mutants: []string{"m1"}}
	what, d := j.across("only guard", g.File, g.Function, g.Test, g)
	eq := func(what string, got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %#v\nwant %#v", what, got, want)
		}
	}
	eq("text", what, "only guard: packages/core clamp ← apps/web test/price.test.js")
	m := d.(map[string]any)
	eq("detail", []any{m["projects"], m["Test"], m["File"]}, []any{[]string{"packages/core", "apps/web"}, "web", "packages/core/src/index.js"})
	// smoke: core's own test on core is no cross-project finding
	g.Test = "core"
	what, d = j.across("re-tested dependency", g.File, g.Function, g.Test, g)
	eq("same project", []any{what, d}, []any{"re-tested dependency", any(g)})
}

// carryDom links the api dom suite's runs of the snapshot of tree into the
// working tree's snapshot, as a call that did not run api dom carries them.
func carryDom(t *testing.T, w *world, from *measure.Tree) {
	t.Helper()
	to, err := measure.ReadTree(w.root)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(w.ctx, w.root, store.Options{Tool: "vtest"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	old, _, err := s.FindSnapshot(w.ctx, from.Commit, from.Hash)
	if err != nil {
		t.Fatal(err)
	}
	snap, _, err := s.FindSnapshot(w.ctx, to.Commit, to.Hash)
	if err != nil {
		t.Fatal(err)
	}
	runs, err := s.Runs(w.ctx, old.ID)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Update(w.ctx, func(tx *store.Tx) error {
		for _, r := range runs {
			if r.Suite.Name == "dom" {
				if err := tx.CarryRun(snap.ID, r.ID); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// design-monorepo §9.2: a call that does not run api dom carries its runs
// from the snapshot it measured, on clamp as it was then. A line added
// above clamp moves its mutant down a line and 16 bytes: dom's kill is
// still the kill of the one site there is while clamp's text is the same,
// and it speaks for nothing once clamp changed (its digest), where only
// core's survivor on the new tree counts.
func TestACarriedSuiteKillsOnlyInTheFormsThatDidNotChange(t *testing.T) {
	price := pyTest("api/tests/test_price.py", "test_y")
	coreTest := pyTest("core/tests/test_core.py", "test_x")
	// clamp's `<` (killed by whom killers name, else a survivor) and its
	// `>`, which no test reaches, line rows below it
	clampSites := func(line, start int, killers ...string) []store.Mutant {
		lt := clampMutant("m1", line, start, killers...)
		gt := store.Mutant{Site: "m2", Line: line + 2, StartByte: start + 30, EndByte: start + 31, Op: "comparison", Original: ">",
			Replacement: ">=", Outcome: store.Uncovered}
		lt.Nth, gt.Nth = 1, 1
		return []store.Mutant{lt, gt}
	}
	for _, c := range []struct {
		what, digest string
		gaps         []string
	}{
		{"clamp unchanged", "d", nil},
		{"clamp changed", "d2", []string{"mcore/clamp: survived: < -> <="}},
	} {
		w := monoWorld(t)
		seed(t, w,
			suiteRun{project: "core", name: "unit", tests: []store.Test{coreTest}, mutants: clampSites(2, 20)},
			suiteRun{project: "api", name: "dom", tests: []store.Test{price}, mutants: clampSites(2, 20, price.Key)})
		before, err := measure.ReadTree(w.root)
		if err != nil {
			t.Fatal(err)
		}
		write(t, w.root, corePath, "# money helpers\n"+coreInit)
		w.digest = c.digest
		seed(t, w, suiteRun{project: "core", name: "unit", tests: []store.Test{coreTest}, mutants: clampSites(3, 36)})
		carryDom(t, w, before)

		res := run(t, w, nil)
		if got := gapTexts(t, res, findings.Survivor); !reflect.DeepEqual(got, c.gaps) {
			t.Errorf("%s: survivors %q, want %q", c.what, got, c.gaps)
		}
		var uncovered []string
		for _, f := range res.Findings {
			if f.Kind == findings.Uncovered {
				uncovered = append(uncovered, fmt.Sprintf("%s:%d", f.File, f.Line))
			}
		}
		if want := []string{corePath + ":5"}; !reflect.DeepEqual(uncovered, want) {
			t.Errorf("%s: uncovered %q, want %q: once, on the line the tree has it", c.what, uncovered, want)
		}
		// smoke: one site in the gaps' and the kills' math, whichever run named it
		var out bytes.Buffer
		report.Text{Sections: res.Text}.Write(&out)
		killed := map[string]string{"d": "2 tests, 1 killed mutant (", "d2": "2 tests, 0 killed mutants"}[c.digest]
		if survived := len(c.gaps); res.Sections[Gaps].(map[string]any)["survived"] != survived || !strings.Contains(out.String(), killed) {
			t.Errorf("%s: gaps %v\n%s", c.what, res.Sections[Gaps], out.String())
		}
	}
}
