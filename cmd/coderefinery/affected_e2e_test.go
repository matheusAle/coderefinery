package main

// measure --base REF --affected (docs/design-monorepo.md §10), the real
// binary on copies of the fixtures. The done-criterion of design-cli §7
// "Equivalence", rebuilt from R1's history for calls: per fixture, the
// suites measured --affected against a baseline store, then assay and
// refine, store the same results, coverage, footprints, mutant verdicts
// and findings as the same calls measured whole on the changed tree, while
// running fewer tests.

import (
	"encoding/json"
	"fmt"
	"io"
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

// affectedCall is one (project, suite) call of a fixture.
type affectedCall struct {
	project, suite string
	command        []string
}

// label is "project suite", as measure names the call.
func (c affectedCall) label() string { return c.project + " " + c.suite }

// args is the call's measure arguments with flags before the command.
func (c affectedCall) args(flags ...string) []string {
	out := append([]string{"--project", c.project, "--suite", c.suite}, flags...)
	return append(append(out, "--"), c.command...)
}

// affectedChange is one scripted change, and per call what the --affected
// call must do: "ran R carried C" (a selection, R + C tests in the head),
// "whole: <reason prefix>", or "reused" (its inputs are unchanged).
type affectedChange struct {
	name  string
	apply func(t *testing.T, root string)
	want  map[string]string
	fails []string // the calls the change breaks a test of (exit 2 on both sides)
}

// exit is a call's exit on both sides.
func (ch affectedChange) exit(c affectedCall) int {
	for _, l := range ch.fails {
		if l == c.label() {
			return 2
		}
	}
	return 0
}

// affectedFixture is a fixture, how to copy it, its calls and changes.
type affectedFixture struct {
	fixture string
	copy    func(t *testing.T) string
	flags   []string
	calls   []affectedCall
	changes []affectedChange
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

// copied copies a fixture with its top-level dependency dirs linked,
// skipping the test when one is missing or a tool is not installed.
func copied(name string, tools []string, linked ...string) func(t *testing.T) string {
	return func(t *testing.T) string {
		t.Helper()
		needTools(t, tools...)
		for _, l := range linked {
			needsDir("fixtures/" + name + "/" + l)(t)
		}
		return copyFixture(t, name, linked...)
	}
}

var (
	pytestCall = []string{".venv/bin/python", "-m", "pytest"}
	monoPytest = []string{"../.venv/bin/python", "-m", "pytest"}
	mutantFlag = []string{"--per-test", "--mutants", "--min-timeout", "120"}
)

// affectedFixtures: the monorepos, whose first change is A2 (a change to
// an internal package that breaks a dependent's test), then the
// single-project footprints fixtures of R1's history (one suite "test" at
// the root; "shared" edits a pricing function every quote test runs too).
// The counts are the family plans' narrowing (design-monorepo §13.6, §13.8):
// the JS families narrow by whole test file, so a selected test runs with
// its file; go test, Maven and cargo name tests, not files, so a new or
// changed test file runs the suite whole (a superset is safe; before R1
// the module plans ran 4 of 8 there and ts-footprints 7 and 1).
var affectedFixtures = []affectedFixture{
	{fixture: "monorepo-js", copy: func(t *testing.T) string { needTools(t, "node"); return copyWorkspace(t, "monorepo-js") }, flags: mutantFlag,
		calls: []affectedCall{{"packages/core", "unit", []string{"npx", "vitest", "run"}},
			{"apps/web", "unit", []string{"npx", "vitest", "run", "--project", "unit"}},
			{"apps/web", "dom", []string{"npx", "vitest", "run", "--project", "dom"}}},
		changes: []affectedChange{
			{"A2 internal package breaks a dependent", edit("packages/core/src/index.js", "Math.round(n * 100);\n}\n\nexport function percentOf",
				"Math.round(n * 10);\n}\n\nexport function percentOf"), map[string]string{
				"packages/core unit": "ran 3 carried 0", "apps/web unit": "ran 3 carried 0", "apps/web dom": "ran 3 carried 1"}, []string{"apps/web unit", "apps/web dom"}},
			{"test-only", edit("apps/web/test/render.dom.test.js", "renderPrice(el, 4, 2, 0);", "renderPrice(el, 4, 2, 0); // twice four"),
				map[string]string{"packages/core unit": "reused", "apps/web unit": "ran 0 carried 3", "apps/web dom": "ran 1 carried 3"}, nil},
			{"build file of the internal package", edit("packages/core/package.json", `"name"`, `"description": "core", "name"`),
				map[string]string{"packages/core unit": "whole: packages/core/package.json changed (impact.full-run-on)",
					"apps/web unit": "whole: packages/core/package.json changed", "apps/web dom": "whole: packages/core/package.json changed"}, nil},
		}},
	{fixture: "monorepo-go", copy: copied("monorepo-go", []string{"go"}), flags: mutantFlag,
		calls: []affectedCall{{"lib", "unit", []string{"go", "test", "./..."}}, {"svc", "unit", []string{"go", "test", "./..."}},
			{"svc", "integration", []string{"go", "test", "-tags", "integration", "-run", "TestCheckout", "./..."}}},
		changes: []affectedChange{
			{"A2 internal package breaks a dependent", edit("lib/lib.go", "math.Round(n * 100)", "math.Round(n * 10)"), map[string]string{
				"lib unit": "ran 1 carried 2", "svc unit": "ran 1 carried 2", "svc integration": "ran 1 carried 0"}, []string{"svc unit"}},
			{"shared", edit("lib/lib.go", "return math.Round(n*100) / 100", "r := math.Round(n*100) / 100\n\treturn r"), map[string]string{
				"lib unit": "ran 1 carried 2", "svc unit": "ran 3 carried 0", "svc integration": "ran 1 carried 0"}, nil},
			{"test-only", edit("svc/price_test.go", "!= 27 {", "!= 27.0 {"), map[string]string{
				"lib unit": "reused", "svc unit": "ran 3 carried 0", "svc integration": "ran 0 carried 1"}, nil},
		}},
	{fixture: "monorepo-python", copy: func(t *testing.T) string {
		root := copyFixture(t, "monorepo-python")
		needPython(t, root)
		return root
	}, flags: mutantFlag,
		calls: []affectedCall{{"core", "unit", monoPytest}, {"api", "unit", monoPytest},
			{"api", "integration", append(append([]string(nil), monoPytest...), "-c", "pytest-integration.ini")}},
		changes: []affectedChange{
			{"A2 internal package breaks a dependent", edit("core/src/mcore/__init__.py", "return round(n * 100)\n", "return round(n * 10)\n"), map[string]string{
				"core unit": "ran 1 carried 2", "api unit": "ran 1 carried 2", "api integration": "ran 1 carried 0"}, []string{"api unit"}},
			{"test-only", edit("api/tests/test_price.py", "== 27", "== 27.0"), map[string]string{
				"core unit": "reused", "api unit": "ran 3 carried 0", "api integration": "ran 0 carried 1"}, nil},
		}},
	{fixture: "python-footprints", copy: func(t *testing.T) string {
		root := copyFixture(t, "python-footprints")
		needPython(t, root)
		return root
	}, flags: mutantFlag, calls: []affectedCall{{".", "test", pytestCall}}, changes: []affectedChange{
		{"shared", edit("src/shop/pricing.py", "            return round(total * self.vip_rate, 2)", "            rate = self.vip_rate\n            return round(total * rate, 2)"),
			map[string]string{". test": "ran 7 carried 1"}, nil},
		{"test-only", edit("tests/unit/test_pricing.py", "== 25", "== 25.0"), map[string]string{". test": "ran 4 carried 4"}, nil},
		{"rename", gitMove("tests/test_quote.py", "tests/test_quotes.py"), map[string]string{". test": "ran 4 carried 4"}, nil},
		{"uncovered", write("src/shop/grade.py", "def grade(n):\n    if n > 90:\n        return \"a\"\n    if n > 80:\n        return \"b\"\n    if n > 70:\n        return \"c\"\n    return \"d\"\n"),
			map[string]string{". test": "ran 1 carried 7"}, nil},
	}},
	{fixture: "go-footprints", copy: copied("go-footprints", []string{"go"}), flags: mutantFlag,
		calls: []affectedCall{{".", "test", []string{"go", "test", "./..."}}}, changes: []affectedChange{
			{"shared", edit("pricing/pricing.go", "\treturn total, nil", "\tt := total\n\treturn t, nil"), map[string]string{". test": "ran 7 carried 1"}, nil},
			{"test-only", edit("pricing/pricing_test.go", "!= 0 {", "!= 0.0 {"), map[string]string{". test": "ran 8 carried 0"}, nil},
			{"rename", gitMove("pricing/pricing.go", "pricing/prices.go"), map[string]string{". test": "ran 1 carried 7"}, nil},
			{"uncovered", write("pricing/grade.go", "package pricing\n\n// Grade grades n.\nfunc Grade(n int) string {\n\tif n > 90 {\n\t\treturn \"a\"\n\t}\n\tif n > 80 {\n\t\treturn \"b\"\n\t}\n\treturn \"c\"\n}\n"),
				map[string]string{". test": "ran 1 carried 7"}, nil},
		}},
	{fixture: "ts-footprints", copy: copied("ts-footprints", []string{"node"}, "node_modules"), flags: []string{"--per-test"},
		calls: []affectedCall{{".", "test", []string{"npx", "vitest", "run"}}}, changes: []affectedChange{
			{"shared", edit("src/pricing.ts", "    return total;\n  }\n\n  shipping", "    const t = total;\n    return t;\n  }\n\n  shipping"),
				map[string]string{". test": "ran 8 carried 0"}, nil},
			{"test-only", edit("test/unit/pricing.test.ts", "price(0, false)).toBe(0);", "price(0, false)).toEqual(0);"), map[string]string{". test": "ran 4 carried 4"}, nil},
			{"rename", gitMove("test/quote.test.ts", "test/quotes.test.ts"), map[string]string{". test": "ran 4 carried 4"}, nil},
			{"uncovered", write("src/grade.ts", "export function grade(n: number): string {\n  if (n > 90) {\n    return \"a\";\n  }\n  if (n > 80) {\n    return \"b\";\n  }\n  return \"c\";\n}\n"),
				map[string]string{". test": "ran 4 carried 4"}, nil},
		}},
	{fixture: "java-footprints", copy: func(t *testing.T) string {
		if !mavenAvailable(t) {
			t.Skip("Java footprints need mvn and a JDK on PATH (with asdf: ASDF_JAVA_VERSION)")
		}
		return copyFixture(t, "java-footprints")
	}, flags: []string{"--per-test"}, calls: []affectedCall{{".", "test", []string{"mvn", "-q", "test"}}}, changes: []affectedChange{
		{"shared", edit("src/main/java/shop/pricing/PricingService.java", "        return total;", "        double t = total;\n        return t;"),
			map[string]string{". test": "ran 7 carried 1"}, nil},
		{"test-only", edit("src/test/java/shop/pricing/PricingServiceTest.java", "new PricingService().price(0, false));", "new PricingService().price(0, false), 0.0);"),
			map[string]string{". test": "ran 8 carried 0"}, nil},
		{"rename", both(gitMove("src/test/java/shop/quote/QuoteServiceTest.java", "src/test/java/shop/quotes/QuoteServiceTest.java"),
			edit("src/test/java/shop/quotes/QuoteServiceTest.java", "package shop.quote;", "package shop.quotes;\n\nimport shop.quote.*;")),
			map[string]string{". test": "ran 8 carried 0"}, nil},
		{"uncovered", write("src/main/java/shop/pricing/Grade.java", "package shop.pricing;\n\npublic class Grade {\n    public static String grade(int n) {\n        if (n > 90) {\n            return \"a\";\n        }\n        if (n > 80) {\n            return \"b\";\n        }\n        return \"c\";\n    }\n}\n"),
			map[string]string{". test": "ran 1 carried 7"}, nil},
	}},
	{fixture: "rust-footprints", copy: func(t *testing.T) string {
		if missing := rustToolchainMissing(); missing != "" {
			t.Skip("Rust footprints need " + missing)
		}
		root := copyFixture(t, "rust-footprints")
		run := exec.Command("cargo", "generate-lockfile", "-q")
		run.Dir = root
		if out, err := run.CombinedOutput(); err != nil {
			t.Fatalf("cargo generate-lockfile: %v\n%s", err, out)
		}
		return root
	}, flags: []string{"--per-test"}, calls: []affectedCall{{".", "test", []string{"cargo", "nextest", "run", "--workspace"}}}, changes: []affectedChange{
		{"shared", edit("src/pricing.rs", "        Ok(total)\n", "        let t = total;\n        Ok(t)\n"), map[string]string{". test": "ran 7 carried 1"}, nil},
		{"test-only", edit("tests/quote.rs", ".items, 2)", ".items, 2usize)"), map[string]string{". test": "ran 8 carried 0"}, nil},
		{"rename", gitMove("tests/quote.rs", "tests/quotes.rs"), map[string]string{". test": "ran 8 carried 0"}, nil},
		{"uncovered", both(write("src/grade.rs", "pub fn grade(n: u32) -> &'static str {\n    if n > 90 {\n        return \"a\";\n    }\n    if n > 80 {\n        return \"b\";\n    }\n    \"c\"\n}\n"),
			func(t *testing.T, root string) {
				testutil.WriteFile(t, filepath.Join(root, "src", "lib.rs"), testutil.ReadFile(t, filepath.Join(root, "src", "lib.rs"))+"pub mod grade;\n")
			}), map[string]string{". test": "ran 1 carried 7"}, nil},
	}},
}

func TestImpactSelectionIsEquivalentToAFullRun(t *testing.T) {
	if testing.Short() {
		t.Skip("runs every fixture's suites twice per change")
	}
	pinAsdfNode(t)
	for _, fx := range affectedFixtures {
		t.Run(fx.fixture, func(t *testing.T) {
			root := fx.copy(t)
			testutil.InitRepo(t, root)
			testutil.WriteFile(t, filepath.Join(root, ".gitignore"),
				"/.coderefinery/*\n!/.coderefinery/config.json\n.venv\nnode_modules\ntarget\n__pycache__/\n")
			testutil.Git(t, root, "add", "-A")
			testutil.Git(t, root, "commit", "-qm", "base")
			start := time.Now()
			for _, c := range fx.calls {
				callOK(t, root, c.args(fx.flags...)...)
			}
			baseSeconds := time.Since(start).Seconds()
			baseLayers := heldLayers(t, root)
			baseline := filepath.Join(filepath.Dir(root), "baseline.db")
			copyStore(t, store.DBPath(root), baseline)
			for _, ch := range fx.changes {
				t.Run(ch.name, func(t *testing.T) {
					resetTo(t, root)
					ch.apply(t, root)
					copyStore(t, baseline, store.DBPath(root))
					start := time.Now()
					var affected []measured
					for _, c := range fx.calls {
						m := measureRun(t, root, c.args(append([]string{"--base", "HEAD", "--affected"}, fx.flags...)...)...)
						if m.code != ch.exit(c) {
							t.Fatalf("%s --affected: exit %d, want %d\n%s", c.label(), m.code, ch.exit(c), m.stderr)
						}
						affected = append(affected, m)
					}
					affectedSeconds := time.Since(start).Seconds()
					affectedSide := judged(t, root)
					// the guard of the 2026-11-09 re-benchmark's bug 6: the head
					// holds every layer its baseline held
					for _, layer := range baseLayers {
						if len(affectedSide.layers[layer]) == 0 {
							t.Errorf("the --affected snapshot lost the baseline's %s layer", layer)
						}
					}
					dropStore(t, root)
					start = time.Now()
					var full []measured
					for _, c := range fx.calls {
						m := measureRun(t, root, c.args(fx.flags...)...)
						if m.code != ch.exit(c) {
							t.Fatalf("%s: exit %d, want %d\n%s", c.label(), m.code, ch.exit(c), m.stderr)
						}
						full = append(full, m)
					}
					fullSeconds := time.Since(start).Seconds()
					fullSide := judged(t, root)

					got := map[string]string{}
					ran, total := 0, 0
					for i, c := range fx.calls {
						sel := impactOf(t, affected[i].stdout)
						got[c.label()] = sel.outcome()
						if sel.Impact != nil {
							ran += sel.Impact.Ran
						}
						total += full[i].doc.Sections.Modules[0].Tests.Pass + full[i].doc.Sections.Modules[0].Tests.Fail
					}
					for label, want := range ch.want {
						if g := got[label]; g != want && !(strings.HasPrefix(want, "whole: ") && strings.HasPrefix(g, want)) {
							t.Errorf("%s: %q, want %q", label, g, want)
						}
					}
					for _, layer := range []string{"runs", "results", "coverage", "methods", "footprints", "targets", "mutants"} {
						if a, b := onlyIn(affectedSide.layers[layer], fullSide.layers[layer]); len(a)+len(b) > 0 {
							t.Errorf("layer %s differs:\n--affected only %s\nfull only       %s", layer, a, b)
						}
					}
					if affectedSide.shadowed != fullSide.shadowed {
						t.Errorf("shadowed tests: --affected %d, full %d", affectedSide.shadowed, fullSide.shadowed)
					}
					if a, b := onlyIn(affectedSide.findings, fullSide.findings); len(a)+len(b) > 0 {
						t.Errorf("findings differ:\n--affected only %v\nfull only       %v", a, b)
					}
					affectedMutants, fullMutants := 0, 0
					for i := range fx.calls {
						affectedMutants += mutantsRun(affected[i])
						fullMutants += mutantsRun(full[i])
					}
					if fullMutants > 0 && affectedMutants >= fullMutants {
						t.Errorf("--affected mutated %d sites, the full runs %d: only changed functions should run", affectedMutants, fullMutants)
					}
					if len(fullSide.layers["results"]) == 0 || len(fullSide.layers["footprints"]) == 0 {
						t.Fatalf("smoke: the full side stored no results or footprints")
					}
					t.Logf("%s/%s: --affected ran %d of %d tests, %d of %d mutants, in %.1fs; full %.1fs; baseline %.1fs; %d findings equal; %v",
						fx.fixture, ch.name, ran, total, affectedMutants, fullMutants, affectedSeconds, fullSeconds, baseSeconds, len(fullSide.findings), got)
				})
			}
		})
	}
}

// copyStore copies a store file (its WAL is checkpointed when measure
// closes it) and removes the -wal and -shm files of the target.
func copyStore(t *testing.T, from, to string) {
	t.Helper()
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(to + suffix); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	in, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

// resetTo puts the working tree back to HEAD (tracked and untracked
// changes; ignored dependency dirs and the store stay).
func resetTo(t *testing.T, root string) {
	t.Helper()
	testutil.Git(t, root, "reset", "-q", "--hard", "HEAD")
	testutil.Git(t, root, "clean", "-qfd")
}

// side is what the calls stored, normalized: each layer's rows without
// run ids, timings, notes or carry marks, each named by its run's project,
// suite and layer instead, sorted; the runs' keys (project, suite, layer,
// status, input hash); the findings of assay and refine as key, value,
// over.
type side struct {
	layers   map[string][]string
	findings []string
	shadowed int
}

var volatile = map[string]bool{"run": true, "duration": true, "seconds": true, "created": true, "note": true, "id": true,
	"carried": true, "carried_from": true, "narrowed": true, "tool": true}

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
			Runs   []map[string]any            `json:"runs"`
			Layers map[string][]map[string]any `json:"layers"`
		} `json:"sections"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	owner := map[float64]string{}
	for _, r := range doc.Sections.Runs {
		owner[r["id"].(float64)] = fmt.Sprintf("%v %v %v", r["module"], r["suite"], r["layer"])
		raw, _ := json.Marshal(map[string]any{"run": owner[r["id"].(float64)], "status": r["status"], "input_hash": r["input_hash"]})
		s.layers["runs"] = append(s.layers["runs"], string(raw))
	}
	sort.Strings(s.layers["runs"])
	for layer, rows := range doc.Sections.Layers {
		for _, row := range rows {
			of := owner[row["run"].(float64)]
			for k := range row {
				if volatile[k] {
					delete(row, k)
				}
			}
			row["of"] = of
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
		t.Fatalf("smoke: the baseline holds only %v", out)
	}
	return out
}

// affectedModule is the call's action, note and selection in measure's JSON.
type affectedModule struct {
	Action string `json:"action"`
	Note   string `json:"note"`
	Impact *struct {
		Whole, Fallback     string
		Ran, Carried, Total int
		Selected            []struct{ Key, Why string }
	} `json:"impact"`
}

// outcome is "ran R carried C" for a selection, "whole: <why>" for a
// suite run whole, "<action>: <note>" otherwise.
func (m affectedModule) outcome() string {
	switch {
	case m.Impact == nil && m.Action == "reused":
		return m.Action
	case m.Impact == nil:
		return m.Action + ": " + m.Note
	case m.Impact.Whole != "":
		return "whole: " + m.Impact.Whole
	case m.Impact.Fallback != "":
		return "whole: " + m.Impact.Fallback
	}
	return fmt.Sprintf("ran %d carried %d", m.Impact.Ran, m.Impact.Carried)
}

func impactOf(t *testing.T, stdout string) affectedModule {
	t.Helper()
	var doc struct {
		Sections struct {
			Modules []affectedModule `json:"modules"`
		} `json:"sections"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil || len(doc.Sections.Modules) != 1 {
		t.Fatalf("measure --affected JSON: %v\n%s", err, stdout)
	}
	return doc.Sections.Modules[0]
}

// mutantsRun is the "(N run, …)" count of the call's mutants layer note.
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
