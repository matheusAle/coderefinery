package main

// The Phase 4 done-criterion (docs/design-cli.md §7 "Equivalence", §8):
// on the footprints fixtures, `measure --base` (impact selection, the base
// from a bundle) + assay + refine stores the same layers and findings as a
// full `measure` + assay + refine of the same head, while running fewer
// tests. Each fixture gets four scripted changes: one in a shared
// dependency (many tests selected), a test-only change, a rename, and a new
// source file no test covers.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/matheusAle/coderefinery/internal/store"
	"github.com/matheusAle/coderefinery/internal/testutil"
)

// impactChange is one scripted change and the tests impact must run.
type impactChange struct {
	name  string
	apply func(t *testing.T, root string)
	ran   int // tests the impact run reports (the full suite has 8)
	carry int // tests carried from the base
}

// edit replaces old by new in root/rel (exactly once).
func edit(rel, old, new string) func(*testing.T, string) {
	return func(t *testing.T, root string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		text := testutil.ReadFile(t, p)
		if strings.Count(text, old) != 1 {
			t.Fatalf("%s: %q occurs %d times", rel, old, strings.Count(text, old))
		}
		testutil.WriteFile(t, p, strings.Replace(text, old, new, 1))
	}
}

func gitMove(from, to string) func(*testing.T, string) {
	return func(t *testing.T, root string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, to)), 0o777); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, root, "mv", from, to)
	}
}

func write(rel, content string) func(*testing.T, string) {
	return func(t *testing.T, root string) {
		testutil.WriteFile(t, filepath.Join(root, filepath.FromSlash(rel)), content)
	}
}

func both(fs ...func(*testing.T, string)) func(*testing.T, string) {
	return func(t *testing.T, root string) {
		for _, f := range fs {
			f(t, root)
		}
	}
}

// impactFixtures: per fixture, the changes. "shared" edits a pricing
// function every quote test runs too; the selection runs those tests and
// the unit tests of that function, not the one test of the other function.
var impactFixtures = []struct {
	fixture string
	linked  []string
	flags   []string
	needs   func(t *testing.T)
	changes []impactChange
}{
	{fixture: "python-footprints", flags: []string{"--per-test", "--mutants", "--min-timeout", "120"}, needs: needsDir("fixtures/python-footprints/.venv"), changes: []impactChange{
		{"shared", edit("src/shop/pricing.py", "            return round(total * self.vip_rate, 2)", "            rate = self.vip_rate\n            return round(total * rate, 2)"), 7, 1},
		{"test-only", edit("tests/unit/test_pricing.py", "== 25", "== 25.0"), 4, 4},
		{"rename", gitMove("tests/test_quote.py", "tests/test_quotes.py"), 4, 4},
		{"uncovered", write("src/shop/grade.py", "def grade(n):\n    if n > 90:\n        return \"a\"\n    if n > 80:\n        return \"b\"\n    if n > 70:\n        return \"c\"\n    return \"d\"\n"), 1, 7},
	}},
	{fixture: "go-footprints", flags: []string{"--per-test", "--mutants", "--min-timeout", "120"}, needs: needsTool("go"), changes: []impactChange{
		{"shared", edit("pricing/pricing.go", "\treturn total, nil", "\tt := total\n\treturn t, nil"), 7, 1},
		{"test-only", edit("pricing/pricing_test.go", "!= 0 {", "!= 0.0 {"), 4, 4},
		{"rename", gitMove("pricing/pricing.go", "pricing/prices.go"), 1, 7},
		{"uncovered", write("pricing/grade.go", "package pricing\n\n// Grade grades n.\nfunc Grade(n int) string {\n\tif n > 90 {\n\t\treturn \"a\"\n\t}\n\tif n > 80 {\n\t\treturn \"b\"\n\t}\n\treturn \"c\"\n}\n"), 1, 7},
	}},
	{fixture: "ts-footprints", linked: []string{"node_modules"}, flags: []string{"--per-test"}, needs: needsDir("fixtures/ts-footprints/node_modules"), changes: []impactChange{
		{"shared", edit("src/pricing.ts", "    return total;\n  }\n\n  shipping", "    const t = total;\n    return t;\n  }\n\n  shipping"), 7, 1},
		{"test-only", edit("test/unit/pricing.test.ts", "price(0, false)).toBe(0);", "price(0, false)).toEqual(0);"), 4, 4},
		{"rename", gitMove("test/quote.test.ts", "test/quotes.test.ts"), 4, 4},
		{"uncovered", write("src/grade.ts", "export function grade(n: number): string {\n  if (n > 90) {\n    return \"a\";\n  }\n  if (n > 80) {\n    return \"b\";\n  }\n  return \"c\";\n}\n"), 1, 7},
	}},
	{fixture: "java-footprints", flags: []string{"--per-test"}, needs: func(t *testing.T) {
		if !mavenAvailable(t) {
			t.Skip("Java footprints need mvn and a JDK on PATH (with asdf: ASDF_JAVA_VERSION)")
		}
	}, changes: []impactChange{
		{"shared", edit("src/main/java/shop/pricing/PricingService.java", "        return total;", "        double t = total;\n        return t;"), 7, 1},
		{"test-only", edit("src/test/java/shop/pricing/PricingServiceTest.java", "new PricingService().price(0, false));", "new PricingService().price(0, false), 0.0);"), 4, 4},
		{"rename", both(gitMove("src/test/java/shop/quote/QuoteServiceTest.java", "src/test/java/shop/quotes/QuoteServiceTest.java"),
			edit("src/test/java/shop/quotes/QuoteServiceTest.java", "package shop.quote;", "package shop.quotes;\n\nimport shop.quote.*;")), 4, 4},
		{"uncovered", write("src/main/java/shop/pricing/Grade.java", "package shop.pricing;\n\npublic class Grade {\n    public static String grade(int n) {\n        if (n > 90) {\n            return \"a\";\n        }\n        if (n > 80) {\n            return \"b\";\n        }\n        return \"c\";\n    }\n}\n"), 1, 7},
	}},
	{fixture: "rust-footprints", flags: []string{"--per-test"}, needs: func(t *testing.T) {
		if missing := rustToolchainMissing(); missing != "" {
			t.Skip("Rust footprints need " + missing)
		}
	}, changes: []impactChange{
		{"shared", edit("src/pricing.rs", "        Ok(total)\n", "        let t = total;\n        Ok(t)\n"), 7, 1},
		{"test-only", edit("tests/quote.rs", ".items, 2)", ".items, 2usize)"), 4, 4},
		{"rename", gitMove("tests/quote.rs", "tests/quotes.rs"), 4, 4},
		{"uncovered", both(write("src/grade.rs", "pub fn grade(n: u32) -> &'static str {\n    if n > 90 {\n        return \"a\";\n    }\n    if n > 80 {\n        return \"b\";\n    }\n    \"c\"\n}\n"),
			func(t *testing.T, root string) {
				testutil.WriteFile(t, filepath.Join(root, "src", "lib.rs"), testutil.ReadFile(t, filepath.Join(root, "src", "lib.rs"))+"pub mod grade;\n")
			}), 1, 7},
	}},
}

func needsDir(rel string) func(*testing.T) {
	return func(t *testing.T) {
		if _, err := os.Stat(filepath.Join("..", "..", filepath.FromSlash(rel))); err != nil {
			t.Skip(rel + " missing: run fixtures/setup-tests.sh")
		}
	}
}

func needsTool(name string) func(*testing.T) {
	return func(t *testing.T) {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip(name + " not installed")
		}
	}
}

func TestImpactSelectionIsEquivalentToAFullRun(t *testing.T) {
	if testing.Short() {
		t.Skip("runs every footprints fixture's suite twice per change")
	}
	pinAsdfNode(t)
	for _, fx := range impactFixtures {
		t.Run(fx.fixture, func(t *testing.T) {
			fx.needs(t)
			root := copyFixture(t, fx.fixture, fx.linked...)
			if _, err := os.Stat(filepath.Join(root, "Cargo.toml")); err == nil {
				run := exec.Command("cargo", "generate-lockfile", "-q")
				run.Dir = root
				if out, err := run.CombinedOutput(); err != nil {
					t.Fatalf("cargo generate-lockfile: %v\n%s", err, out)
				}
			}
			testutil.InitRepo(t, root)
			testutil.WriteFile(t, filepath.Join(root, ".gitignore"),
				"/.coderefinery/*\n!/.coderefinery/config.json\n.venv\nnode_modules\ntarget\n__pycache__/\n")
			testutil.Git(t, root, "add", "-A")
			testutil.Git(t, root, "commit", "-qm", "base")
			start := time.Now()
			legacyOK(t, root, fx.flags...)
			baseSeconds := time.Since(start).Seconds()
			baseLayers := heldLayers(t, root)
			bundle := filepath.Join(filepath.Dir(root), "base.db.gz")
			if code, _, stderr := runCapture([]string{"export", "--root", root, "--bundle", bundle}, "v0.0.0-test"); code != 0 {
				t.Fatalf("export --bundle: %s", stderr)
			}
			for _, c := range fx.changes {
				t.Run(c.name, func(t *testing.T) {
					resetTo(t, root)
					c.apply(t, root)
					dropStore(t, root)
					start := time.Now()
					im := legacyMeasure(t, root, append([]string{"--base", "HEAD", "--base-bundle", bundle}, fx.flags...)...)
					impactSeconds := time.Since(start).Seconds()
					if im.code != 0 {
						t.Fatalf("measure --base: exit %d\n%s", im.code, im.stderr)
					}
					impactSide := judged(t, root)
					// the guard of the 2026-11-09 re-benchmark's bug 6: an
					// impact snapshot holds every layer its base held
					for _, layer := range baseLayers {
						if len(impactSide.layers[layer]) == 0 {
							t.Errorf("the impact snapshot lost the base's %s layer (%s)", layer, im.stderr)
						}
					}
					dropStore(t, root)
					start = time.Now()
					full := legacyMeasure(t, root, fx.flags...)
					fullSeconds := time.Since(start).Seconds()
					if full.code != 0 {
						t.Fatalf("measure: exit %d\n%s", full.code, full.stderr)
					}
					fullSide := judged(t, root)

					sel := impactOf(t, im.stdout)
					if sel.Action != "impact" || sel.Impact.Ran != c.ran || sel.Impact.Carried != c.carry || sel.Impact.Total != 8 {
						t.Fatalf("%s: action %s, ran %d carried %d of %d; want ran %d carried %d of 8 (%s)", c.name, sel.Action,
							sel.Impact.Ran, sel.Impact.Carried, sel.Impact.Total, c.ran, c.carry, sel.Note)
					}
					if tests := full.doc.Sections.Modules[0].Tests; tests.Pass != 8 || sel.Impact.Ran >= tests.Pass {
						t.Fatalf("the full run passed %d tests; impact ran %d", tests.Pass, sel.Impact.Ran)
					}
					for _, layer := range []string{"results", "coverage", "methods", "footprints", "targets", "mutants"} {
						if a, b := onlyIn(impactSide.layers[layer], fullSide.layers[layer]); len(a)+len(b) > 0 {
							t.Errorf("layer %s differs:\nimpact only %s\nfull only   %s", layer, a, b)
						}
					}
					if impactSide.shadowed != fullSide.shadowed {
						t.Errorf("shadowed tests: impact %d, full %d", impactSide.shadowed, fullSide.shadowed)
					}
					if a, b := onlyIn(impactSide.findings, fullSide.findings); len(a)+len(b) > 0 {
						t.Errorf("findings differ:\nimpact only %v\nfull only   %v", a, b)
					}
					if imRun, fullRun := mutantsRun(im), mutantsRun(full); fullRun > 0 && imRun >= fullRun {
						t.Errorf("impact mutated %d sites, the full run %d: only changed functions should run", imRun, fullRun)
					} else if fullRun > 0 {
						t.Logf("%s/%s: mutants run %d of %d", fx.fixture, c.name, imRun, fullRun)
					}
					if len(fullSide.layers["results"]) == 0 || len(fullSide.layers["footprints"]) == 0 {
						t.Fatalf("smoke: the full side stored no results or footprints")
					}
					t.Logf("%s/%s: impact ran %d of %d tests (%d carried) in %.1fs; full %.1fs; base %.1fs; %d findings equal",
						fx.fixture, c.name, sel.Impact.Ran, sel.Impact.Total, sel.Impact.Carried, impactSeconds, fullSeconds, baseSeconds,
						len(fullSide.findings))
				})
			}
		})
	}
}

// resetTo puts the working tree back to HEAD (tracked and untracked
// changes; ignored dependency dirs and the store stay).
func resetTo(t *testing.T, root string) {
	t.Helper()
	testutil.Git(t, root, "reset", "-q", "--hard", "HEAD")
	testutil.Git(t, root, "clean", "-qfd")
}

// dropStore removes the store files (the measured data; history and
// decisions stay): each side starts from an empty store.
func dropStore(t *testing.T, root string) {
	t.Helper()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(store.DBPath(root) + suffix); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}

// side is what one measure stored, normalized: each layer's rows without
// run ids, timings, notes or carry marks, sorted; and the findings of
// assay and refine as key, value, over.
type side struct {
	layers   map[string][]string
	findings []string
	shadowed int
}

var volatile = map[string]bool{"run": true, "duration": true, "seconds": true, "created": true, "note": true, "id": true,
	"carried": true, "carried_from": true, "narrowed": true}

func judged(t *testing.T, root string) side {
	t.Helper()
	s := side{layers: map[string][]string{}}
	for _, cmd := range []string{"assay", "refine"} {
		code, stdout, stderr := runCapture([]string{cmd, "--root", root, "--report-only", "--json"}, "v0.0.0-test")
		if code != 0 {
			t.Fatalf("%s: exit %d %s", cmd, code, stderr)
		}
		var doc struct {
			Findings []struct {
				Key   string  `json:"key"`
				Value float64 `json:"value"`
				Over  bool    `json:"over"`
			} `json:"findings"`
		}
		if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
			t.Fatal(err)
		}
		for _, f := range doc.Findings {
			// which of two tests killing the same mutants is shadowed is a
			// tie the covering set breaks by duration, which differs between
			// any two runs (two full runs too): only their number is compared
			if strings.HasPrefix(f.Key, "shadowed:") {
				s.shadowed++
				continue
			}
			s.findings = append(s.findings, fmt.Sprintf("%s=%.4f over=%v", f.Key, f.Value, f.Over))
		}
	}
	sort.Strings(s.findings)
	code, stdout, stderr := runCapture([]string{"export", "--root", root, "--json", "-"}, "v0.0.0-test")
	if code != 0 {
		t.Fatalf("export: %s", stderr)
	}
	var doc struct {
		Sections struct {
			Layers map[string][]map[string]any `json:"layers"`
		} `json:"sections"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	for layer, rows := range doc.Sections.Layers {
		for _, row := range rows {
			for k := range row {
				if volatile[k] {
					delete(row, k)
				}
			}
			raw, _ := json.Marshal(row) // map keys are sorted
			s.layers[layer] = append(s.layers[layer], string(raw))
		}
		sort.Strings(s.layers[layer])
	}
	return s
}

// heldLayers is the layers with rows in the working tree's snapshot.
func heldLayers(t *testing.T, root string) []string {
	t.Helper()
	code, stdout, stderr := runCapture([]string{"export", "--root", root, "--json", "-"}, "v0.0.0-test")
	if code != 0 {
		t.Fatalf("export: %s", stderr)
	}
	var doc struct {
		Sections struct {
			Layers map[string][]json.RawMessage `json:"layers"`
		} `json:"sections"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	var out []string
	for layer, rows := range doc.Sections.Layers {
		if len(rows) > 0 {
			out = append(out, layer)
		}
	}
	sort.Strings(out)
	if len(out) < 3 {
		t.Fatalf("smoke: the base holds only %v", out)
	}
	return out
}

// impactModule is the one module's action and selection in measure's JSON.
type impactModule struct {
	Action string `json:"action"`
	Note   string `json:"note"`
	Impact struct {
		Ran, Carried, Total int
		Selected            []struct{ Key, Why string }
	} `json:"impact"`
}

func impactOf(t *testing.T, stdout string) impactModule {
	t.Helper()
	var doc struct {
		Sections struct {
			Modules []impactModule `json:"modules"`
		} `json:"sections"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil || len(doc.Sections.Modules) != 1 {
		t.Fatalf("measure --base JSON: %v\n%s", err, stdout)
	}
	return doc.Sections.Modules[0]
}

// mutantsRun is the "(N run, …)" count of the module's mutants layer note.
func mutantsRun(m measured) int {
	for _, mod := range m.doc.Sections.Modules {
		for _, l := range mod.Layers {
			if l.Layer != "mutants" {
				continue
			}
			if i := strings.Index(l.Note, " run, "); i > 0 {
				j := strings.LastIndex(l.Note[:i], "(")
				var n int
				fmt.Sscanf(l.Note[j+1:i], "%d", &n)
				return n
			}
		}
	}
	return 0
}

// onlyIn is what each sorted list has that the other lacks (as multisets).
func onlyIn(a, b []string) (onlyA, onlyB []string) {
	count := map[string]int{}
	for _, x := range a {
		count[x]++
	}
	for _, x := range b {
		count[x]--
	}
	for x, n := range count {
		for ; n > 0; n-- {
			onlyA = append(onlyA, x)
		}
		for ; n < 0; n++ {
			onlyB = append(onlyB, x)
		}
	}
	sort.Strings(onlyA)
	sort.Strings(onlyB)
	return onlyA, onlyB
}

// TestDiffMeasuresTheBaseInACheckoutWithTheHeadsVenvAndTheHeadByImpact:
// a Python repository whose .venv is untracked (git worktree has only
// tracked files): diff links it into the base checkout, measures the base
// there, then measures the head against it in impact mode.
func TestDiffMeasuresTheBaseInACheckoutWithTheHeadsVenvAndTheHeadByImpact(t *testing.T) {
	if testing.Short() {
		t.Skip("runs pytest twice")
	}
	needsDir("fixtures/python-footprints/.venv")(t)
	root := copyFixture(t, "python-footprints")
	testutil.InitRepo(t, root)
	testutil.WriteFile(t, filepath.Join(root, ".gitignore"), "/.coderefinery/*\n!/.coderefinery/config.json\n.venv\n__pycache__/\n")
	testutil.Git(t, root, "add", "-A")
	testutil.Git(t, root, "commit", "-qm", "base")
	testutil.Git(t, root, "branch", "-M", "main")
	// measured, not judged: diff still checks the base out (seeded with it)
	legacyOK(t, root, "--per-test")
	testutil.Git(t, root, "checkout", "-qb", "change")
	edit("tests/unit/test_pricing.py", "== 25", "== 25.0")(t, root)
	testutil.Git(t, root, "commit", "-qam", "change")
	d := diffRun(t, root, "--base", "main", "--verbose")
	if d.code != 0 {
		t.Fatalf("diff exit %d\n%s", d.code, d.stderr)
	}
	for _, want := range []string{"measuring the base", "impact: base", "from the checkout", "impact: ran 4 tests, carried 4",
		filepath.Join("work", "base", ".venv", "bin", "python") + " -m pytest"} {
		if !strings.Contains(d.stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, d.stderr)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, ".coderefinery", "work", "base")); !os.IsNotExist(err) {
		t.Errorf("the checkout is removed after the diff: %v", err)
	}
}

// TestRefineBaseListsOnlyFindingsOfFilesChangedSinceTheBase: refine --base
// scopes the listing to the change (the math covers every test), like
// --changed for the working tree.
func TestRefineBaseListsOnlyFindingsOfFilesChangedSinceTheBase(t *testing.T) {
	if testing.Short() {
		t.Skip("runs pytest")
	}
	needsDir("fixtures/python-footprints/.venv")(t)
	root := copyFixture(t, "python-footprints")
	gitRoot(t, root)
	base := strings.TrimSpace(testutil.Git(t, root, "rev-parse", "HEAD"))
	legacyOK(t, root, "--per-test")
	edit("tests/test_quote.py", "def test_two_items_are_counted", "# counted\ndef test_two_items_are_counted")(t, root)
	testutil.Git(t, root, "commit", "-qam", "comment")
	legacyOK(t, root, "--base", base)
	all := refineRun(t, root, "--report-only")
	scoped := refineRun(t, root, "--report-only", "--base", base)
	var keys []string
	for _, f := range scoped.doc.Findings {
		keys = append(keys, f.Key)
		if strings.HasPrefix(f.Key, "arm:src/shop/") || strings.Contains(f.Key, "tests/unit/") {
			t.Errorf("--base listed %s, which concerns no changed file", f.Key)
		}
	}
	if len(keys) == 0 || len(all.doc.Findings) <= len(keys) {
		t.Fatalf("--base listed %v of %d findings", keys, len(all.doc.Findings))
	}
	if code, _, stderr := runCapture([]string{"refine", "--root", root, "--changed", "--base", base}, "v1"); code != 1 ||
		!strings.Contains(stderr, "--changed and --base exclude each other") {
		t.Fatalf("both: exit %d %s", code, stderr)
	}
}
