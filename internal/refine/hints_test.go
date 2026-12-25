package refine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/mutate"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

const fallbackHint = "assert the value this change alters"

func site(op, original, replacement, label string) mutant {
	return mutant{Mutant: store.Mutant{Op: op, Original: original, Replacement: replacement, Label: label}}
}

// Each operator family of internal/mutate gets one line of what a killing
// test must observe.
func TestSurvivorHintPerOperatorFamily(t *testing.T) {
	for _, c := range []struct {
		family string
		sites  []mutant
		want   string
	}{
		{"relational", []mutant{site("comparison", "<", "<=", ""), site("comparison", ">", ">=", ""), site("comparison", ">=", ">", "")},
			"assert at the boundary: an input equal to the compared value"},
		{"equality", []mutant{site("equality", "==", "!=", ""), site("equality", "!==", "===", ""), site("equality", "not=", "=", "")},
			"assert both the equal and the unequal case"},
		{"arithmetic", []mutant{site("arithmetic", "+", "-", ""), site("arithmetic", "*", "/", ""), site("arithmetic", "inc", "dec", "")},
			"assert the computed value, not only that it ran"},
		{"boolean operator", []mutant{site("logical", "&&", "||", ""), site("logical", "or", "and", "")},
			"assert a case where exactly one side is true"},
		{"nullish coalescing", []mutant{site("logical", "??", "||", "")},
			`assert with a falsy left side that is not null (0, "" or false)`},
		{"negation removed", []mutant{site("unary", "!", "", ""), site("unary", "not", "", "")}, "assert the false branch"},
		{"unary minus removed", []mutant{site("unary", "-", "", "")}, "assert with a negative input"},
		{"constant", []mutant{site("constant", "0", "1", ""), site("constant", "1", "0", ""), site("boolean", "true", "false", ""),
			site("boolean", "False", "True", "")}, "assert the value this constant produces"},
		{"optional chaining", []mutant{site("optional", "?.", ".", ""), site("optional", "?.", "", "")},
			"assert with a null or undefined receiver"},
		{"clojure conditional", []mutant{site("conditional", "if", "if-not", ""), site("conditional", "when-not", "when", "")},
			"assert both branches: a case where the test holds and one where it does not"},
		{"clojure coercion", []mutant{site("coercion", "double", "int", "")}, "assert with a fractional value"},
		{"clojure seq", []mutant{site("seq", "first", "second", ""), site("seq", "filter", "remove", "")},
			"assert the exact elements returned, with two or more of them"},
		{"clojure min/max", []mutant{site("numeric", "min", "max", "")}, "assert with two different values"},
		{"clojure predicate", []mutant{site("predicate", "pos?", "neg?", "")}, "assert both an input it matches and one it does not"},
		{"react drop render", []mutant{site("react", "open && <Badge />", "false", "drop render <Badge/>")},
			"assert <Badge/> renders when its condition holds"},
		{"react always render", []mutant{site("react", "open && <Badge />", "<Badge />", "always render <Badge/>")},
			"assert <Badge/> is absent when its condition is false"},
		{"react swap ternary", []mutant{site("react", "<List /> : <Empty />", "<Empty /> : <List />", "swap ternary <List/> : <Empty/>")},
			"assert what renders on each side of the condition (<List/> : <Empty/>)"},
		{"react drop prop", []mutant{site("react", "disabled={!open}", "", "drop prop disabled from <button>")},
			"assert what prop disabled does to <button>"},
		{"react noop handler", []mutant{site("react", "() => onSave()", "() => {}", "noop onClick")}, "fire onClick and assert its effect"},
		{"react drop dep", []mutant{site("react", "open", "", "drop dep open from useEffect")}, "change open and assert useEffect runs again"},
		{"unknown operator", []mutant{site("swizzle", "a", "b", ""), site("react", "x", "y", "rotate <X/>")}, fallbackHint},
	} {
		t.Run(c.family, func(t *testing.T) {
			for _, mu := range c.sites {
				if got := hint(mu); got != c.want {
					t.Errorf("%s %s -> %s %q: hint %q, want %q", mu.Op, mu.Original, mu.Replacement, mu.Label, got, c.want)
				}
			}
		})
	}
}

// Every operator internal/mutate plans on real sources has its own hint:
// the hint table follows the operator table, not a guess of it.
func TestEveryPlannedOperatorHasItsOwnHint(t *testing.T) {
	root := t.TempDir()
	write(t, root, "calc.go", `package calc

func Clamp(n, lo, hi int, strict bool) int {
	if n < lo || n > hi && !strict {
		return -lo + 0
	}
	if n == hi {
		return n * 1
	}
	return n
}
`)
	write(t, root, "fmt.ts", `export function label(u?: { name: string }, n?: number): string {
  const count = n ?? 0;
  return u?.name + String(count === 1 && true);
}
`)
	write(t, root, "Panel.tsx", `import React, { useEffect } from "react";

export function Panel({ open, items, onSave }: { open: boolean; items: string[]; onSave: () => void }) {
  useEffect(() => {
    onSave();
  }, [open, onSave]);
  return (
    <div>
      {open && <Badge />}
      {items.length > 0 ? <List /> : <Empty />}
      <button disabled={open} onClick={() => onSave()}>save</button>
    </div>
  );
}
`)
	write(t, root, "core.clj", `(ns core)

(defn pick [xs n]
  (if (pos? n)
    (first (filter even? xs))
    (min (double n) (inc n))))

(defn same? [a b]
  (when (= a b) true))
`)
	sites, err := mutate.PlanSites(root, []string{"calc.go", "fmt.ts", "Panel.tsx", "core.clj"}, false)
	if err != nil {
		t.Fatal(err)
	}
	ops, labels := map[string]bool{}, map[string]bool{}
	for _, s := range sites {
		ops[s.Category] = true
		for _, h := range reactHints {
			if strings.HasPrefix(s.Label, h.prefix) {
				labels[h.prefix] = true
			}
		}
		mu := site(s.Category, s.Original, s.Mutant, s.Label)
		if h := hint(mu); h == fallbackHint || h == "" {
			t.Errorf("%s:%d %s %s: no hint of its own", s.File, s.Line, s.Category, s.Description())
		}
	}
	// smoke: the sources reach every operator family mutate has
	var got []string
	for op := range ops {
		got = append(got, op)
	}
	sort.Strings(got)
	want := []string{"arithmetic", "boolean", "coercion", "comparison", "conditional", "constant", "equality", "logical", "numeric",
		"optional", "predicate", "react", "seq", "unary"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("planned operators %v, want %v", got, want)
	}
	if len(labels) != len(reactHints) {
		t.Errorf("planned React operators %v, want all %d", labels, len(reactHints))
	}
	for op := range opHints {
		if !slices.Contains(got, op) {
			t.Errorf("operator %s has a hint but the sources plan no site of it", op)
		}
	}
}

// survivorNotes is each gaps row's notes by its function and gap text, and
// the survivors' details by short id.
func survivorNotes(t *testing.T, res *Result) (map[string][]string, map[string]survivorDetail) {
	t.Helper()
	notes := map[string][]string{}
	for _, s := range res.Text {
		if s.Name == Gaps {
			for i, row := range s.Table.Rows {
				notes[row[3]] = s.Table.NotesOf(i)
			}
		}
	}
	details := map[string]survivorDetail{}
	for _, f := range res.Findings {
		if f.Kind == findings.Survivor {
			var d survivorDetail
			if err := json.Unmarshal(f.Detail, &d); err != nil {
				t.Fatal(err)
			}
			details[string(f.Short)] = d
		}
	}
	return notes, details
}

type survivorDetail struct {
	CoveredBy *[]string `json:"covered_by"`
	Hint      string    `json:"hint"`
	Op        string    `json:"op"`
}

// A survivor row names the tests whose footprint runs its line, smallest
// footprint first, three of them and then "+N more", and what a killing
// test must observe; the finding's detail carries every covering test and
// the hint. The section ends with the one way to record an equivalent
// mutant, once.
func TestSurvivorRowsNameTheTestsThatRanTheLineAndWhatToAssert(t *testing.T) {
	core := func(name string) store.Test { return pyTest("core/tests/test_core.py", name) }
	id := func(name string) string { return "core/tests/test_core.py::" + name }
	lt := clampMutant("m1", 2, 20)
	gt := store.Mutant{Site: "m2", Line: 4, StartByte: 50, EndByte: 51, Op: "comparison", Original: ">", Replacement: ">=", Outcome: store.Survived}
	neg := store.Mutant{Site: "m3", Line: 6, StartByte: 85, EndByte: 86, Op: "unary", Original: "-", Outcome: store.Survived}
	unc := store.Mutant{Site: "m4", Line: 5, StartByte: 70, EndByte: 71, Op: "constant", Original: "0", Replacement: "1", Outcome: store.Uncovered}
	w := monoWorld(t)
	seed(t, w, suiteRun{project: "core", name: "unit", tests: []store.Test{core("test_a"), core("test_b"), core("test_c"), core("test_d"), core("test_e")},
		cov: &covRows{hit: []int{1, 2, 3, 4, 6}, taken: clampArcs[:3]}, mutants: []store.Mutant{lt, gt, neg, unc},
		footprints: map[string][]int{id("test_a"): {1, 2, 3}, id("test_b"): {2}, id("test_c"): {1, 2, 4, 5, 9}, id("test_d"): {2, 9, 10},
			id("test_e"): {13}}})
	res := run(t, w, func(o *Options) { o.Only = map[string]bool{Gaps: true} })

	notes, details := survivorNotes(t, res)
	want := map[string][]string{
		"survived: < -> <=": {"covered by: " + id("test_b") + ", " + id("test_a") + ", " + id("test_d") + " +1 more",
			"hint: assert at the boundary: an input equal to the compared value"},
		"survived: > -> >=":                       {"covered by: " + id("test_c"), "hint: assert at the boundary: an input equal to the compared value"},
		"survived: delete -":                      {"covered by: no per-test footprint runs line 6", "hint: assert with a negative input"},
		"uncovered: 0 -> 1 · line never executed": nil,
		"if n > hi · false arm never taken":       nil,
	}
	if !reflect.DeepEqual(notes, want) {
		t.Errorf("gaps notes:\n got %q\nwant %q", notes, want)
	}
	var got []string
	for _, d := range details {
		got = append(got, fmt.Sprintf("%s %v %s", d.Op, *d.CoveredBy, d.Hint))
	}
	sort.Strings(got)
	if wantJSON := []string{
		"comparison [" + id("test_b") + " " + id("test_a") + " " + id("test_d") + " " + id("test_c") + "] assert at the boundary: an input equal to the compared value",
		"comparison [" + id("test_c") + "] assert at the boundary: an input equal to the compared value",
		"unary [] assert with a negative input",
	}; !reflect.DeepEqual(got, wantJSON) {
		t.Errorf("survivor details:\n got %q\nwant %q", got, wantJSON)
	}
	// smoke: the text prints the notes under their row and the equivalent-mutant pointer once, last in its section
	var out bytes.Buffer
	report.Text{Sections: res.Text}.Write(&out)
	text := out.String()
	gaps, _, _ := strings.Cut(text, "\n\n") // the gaps section, before the not-run block
	block := "survived: > -> >=\n          covered by: " + id("test_c") + "\n          hint: assert at the boundary: an input equal to the compared value\n"
	if !strings.Contains(text, block) || strings.Count(text, "decide accept") != 1 || !strings.HasSuffix(gaps, "\n  "+equivalentNote) {
		t.Errorf("text:\n%s", text)
	}
}

// Without footprints a survivor row says how to get them (covered_by is
// null); with them, covered_by names a test two suites of the project run
// with its " @<suite>".
func TestSurvivorCoveringTestsNeedFootprintsAndFollowTheSuiteRule(t *testing.T) {
	x := pyTest("core/tests/test_core.py", "test_x")
	w := monoWorld(t)
	seed(t, w, suiteRun{project: "core", name: "unit", tests: []store.Test{x}, mutants: []store.Mutant{clampMutant("m1", 2, 20)}})
	res := run(t, w, nil)
	notes, details := survivorNotes(t, res)
	if got := notes["survived: < -> <="]; !reflect.DeepEqual(got, []string{noFootprints, "hint: assert at the boundary: an input equal to the compared value"}) {
		t.Errorf("no footprints: notes %q", got)
	}
	for short, d := range details {
		if d.CoveredBy != nil || d.Hint == "" {
			t.Errorf("no footprints: %s covered_by %v hint %q, want null and a hint", short, *d.CoveredBy, d.Hint)
		}
	}

	w = monoWorld(t)
	lines := map[string][]int{x.Key: {1, 2}}
	seed(t, w, suiteRun{project: "core", name: "unit", tests: []store.Test{x}, mutants: []store.Mutant{clampMutant("m1", 2, 20)}, footprints: lines},
		suiteRun{project: "core", name: "slow", tests: []store.Test{x}, mutants: []store.Mutant{clampMutant("m1", 2, 20)}, footprints: lines})
	_, details = survivorNotes(t, run(t, w, nil))
	if len(details) != 1 {
		t.Fatalf("one site over two suites, got %d survivors", len(details))
	}
	for _, d := range details {
		if want := []string{x.Key + " @slow", x.Key + " @unit"}; d.CoveredBy == nil || !reflect.DeepEqual(*d.CoveredBy, want) {
			t.Errorf("two suites: covered_by %v, want %q", d.CoveredBy, want)
		}
	}
}
