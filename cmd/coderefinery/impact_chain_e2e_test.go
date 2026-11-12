package main

// The chain CI's main runs (docs/release.md "Levels"): a publish without
// mutants, then each push measured in impact mode against the previous
// push's bundle. The middle bundle stores only the changed function's sites
// and the module's uncovered ones, so the third step matches every site of
// an unchanged function against a partial base: it must mutate only the
// function the third change touches and carry the rest exactly as a full
// run judges it. Each fixture has a function (clamp) whose covered and
// uncovered sites repeat the same mutation, the shape that let a covered
// site take the key of a stored uncovered one and run again.

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/testutil"
)

type chainFixture struct {
	fixture      string
	needs        func(t *testing.T)
	clamp        map[string]string // extra files: clamp and its test
	changeA      func(t *testing.T, root string)
	changeB      func(t *testing.T, root string)
	formA, formB string // the forms changeA and changeB touch
	formClamp    string
}

var chainFixtures = []chainFixture{
	{
		fixture: "go-footprints", needs: needsTool("go"),
		clamp: map[string]string{
			"pricing/clamp.go": "package pricing\n\n// Clamp keeps n at most limit; a negative n is 0 (or -1 below -1000).\n" +
				"func Clamp(n, limit int) int {\n\tif n > limit {\n\t\treturn limit\n\t}\n\tif n < 0 {\n\t\tif n > -1000 {\n" +
				"\t\t\treturn 0\n\t\t}\n\t\treturn -1\n\t}\n\treturn n\n}\n",
			"pricing/clamp_test.go": "package pricing\n\nimport \"testing\"\n\nfunc TestClampKeepsNAtMostLimit(t *testing.T) {\n" +
				"\tif Clamp(5, 3) != 3 || Clamp(2, 3) != 2 {\n\t\tt.Error(\"clamp\")\n\t}\n}\n",
		},
		changeA: edit("pricing/pricing.go", "\treturn total, nil", "\tt := total\n\treturn t, nil"),
		changeB: edit("pricing/pricing.go", "\treturn 5\n", "\tfee := 5.0\n\treturn fee\n"),
		formA:   "defn/Price", formB: "defn/Shipping", formClamp: "defn/Clamp",
	},
	{
		fixture: "python-footprints", needs: needsDir("fixtures/python-footprints/.venv"),
		clamp: map[string]string{
			"src/shop/clamp.py": "def clamp(n, limit):\n    if n > limit:\n        return limit\n    if n < 0:\n" +
				"        if n > -1000:\n            return 0\n        return -1\n    return n\n",
			"tests/unit/test_clamp.py": "from shop.clamp import clamp\n\n\ndef test_clamp_keeps_n_at_most_limit():\n" +
				"    assert clamp(5, 3) == 3\n    assert clamp(2, 3) == 2\n",
		},
		changeA: edit("src/shop/pricing.py", "            return round(total * self.vip_rate, 2)",
			"            rate = self.vip_rate\n            return round(total * rate, 2)"),
		changeB: edit("src/shop/pricing.py", "        return 5\n", "        fee = 5\n        return fee\n"),
		formA:   "defn/price", formB: "defn/shipping", formClamp: "defn/clamp",
	},
}

// chainSite is one stored mutant of the export, normalized.
type chainSite struct {
	File, Form, Op, Original, Replacement, Outcome, Sentinel string
	Line, StartByte                                          int
	KilledBy                                                 []string `json:"killed_by"`
}

func (s chainSite) key() string {
	raw, _ := json.Marshal(struct {
		File, Form, Op, Original, Replacement, Outcome, Sentinel string
		Line, StartByte                                          int
		KilledBy                                                 []string
	}{s.File, s.Form, s.Op, s.Original, s.Replacement, s.Outcome, s.Sentinel, s.Line, s.StartByte, s.KilledBy})
	return string(raw)
}

func storedMutants(t *testing.T, root string) []chainSite {
	t.Helper()
	code, stdout, stderr := runCapture([]string{"export", "--root", root, "--json", "-"}, "v0.0.0-test")
	if code != 0 {
		t.Fatalf("export: %s", stderr)
	}
	var doc struct {
		Sections struct {
			Layers struct {
				Mutants []struct {
					chainSite
					StartByte int `json:"start_byte"`
				} `json:"mutants"`
			} `json:"layers"`
		} `json:"sections"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	out := make([]chainSite, len(doc.Sections.Layers.Mutants))
	for i, m := range doc.Sections.Layers.Mutants {
		out[i] = m.chainSite
		out[i].StartByte = m.StartByte
		sort.Strings(out[i].KilledBy)
	}
	return out
}

func keys(sites []chainSite, keep func(chainSite) bool) []string {
	var out []string
	for _, s := range sites {
		if keep(s) {
			out = append(out, s.key())
		}
	}
	sort.Strings(out)
	return out
}

// commitChange applies change, commits it and returns the new head.
func commitChange(t *testing.T, root, msg string, change func(*testing.T, string)) string {
	t.Helper()
	change(t, root)
	testutil.Git(t, root, "commit", "-qam", msg)
	return strings.TrimSpace(testutil.Git(t, root, "rev-parse", "HEAD"))
}

// exportBundle writes the store's snapshot to dir/name and returns its path.
func exportBundle(t *testing.T, root, name string) string {
	t.Helper()
	bundle := filepath.Join(filepath.Dir(root), name)
	if code, _, stderr := runCapture([]string{"export", "--root", root, "--bundle", bundle}, "v0.0.0-test"); code != 0 {
		t.Fatalf("export --bundle: %s", stderr)
	}
	return bundle
}

func TestImpactChainMutatesOnlyTheChangedFunctionAgainstAnImpactBase(t *testing.T) {
	if testing.Short() {
		t.Skip("measures each footprints fixture four times, mutants included")
	}
	flags := []string{"--per-test", "--mutants", "--min-timeout", "120", "--verbose"}
	for _, fx := range chainFixtures {
		t.Run(fx.fixture, func(t *testing.T) {
			fx.needs(t)
			root := copyFixture(t, fx.fixture)
			for rel, content := range fx.clamp {
				testutil.WriteFile(t, filepath.Join(root, filepath.FromSlash(rel)), content)
			}
			testutil.InitRepo(t, root)
			testutil.WriteFile(t, filepath.Join(root, ".gitignore"), "/.coderefinery/*\n!/.coderefinery/config.json\n.venv\n__pycache__/\n")
			testutil.Git(t, root, "add", "-A")
			testutil.Git(t, root, "commit", "-qm", "base")
			base := strings.TrimSpace(testutil.Git(t, root, "rev-parse", "HEAD"))

			// 1. the first publish: no previous bundle, no mutants
			legacyOK(t, root, "--per-test")
			first := exportBundle(t, root, "first.db.gz")

			// 2. change A, impact against the first bundle (no mutants there)
			headA := commitChange(t, root, "change A", fx.changeA)
			dropStore(t, root)
			stepA := legacyMeasure(t, root, append([]string{"--base", base, "--base-bundle", first}, flags...)...)
			if stepA.code != 0 {
				t.Fatalf("step A: exit %d\n%s", stepA.code, stepA.stderr)
			}
			sitesA := storedMutants(t, root)
			second := exportBundle(t, root, "second.db.gz")

			// 3. change B, impact against the second (an impact) bundle
			commitChange(t, root, "change B", fx.changeB)
			dropStore(t, root)
			stepB := legacyMeasure(t, root, append([]string{"--base", headA, "--base-bundle", second}, flags...)...)
			if stepB.code != 0 {
				t.Fatalf("step B: exit %d\n%s", stepB.code, stepB.stderr)
			}
			sitesB := storedMutants(t, root)
			gapsB := gapKeys(t, root)

			// the reference: a full mutants run of the same head
			dropStore(t, root)
			full := legacyMeasure(t, root, flags...)
			if full.code != 0 {
				t.Fatalf("full: exit %d\n%s", full.code, full.stderr)
			}
			sitesFull := storedMutants(t, root)
			gapsFull := gapKeys(t, root)

			isForm := func(form string) func(chainSite) bool {
				return func(s chainSite) bool { return s.Form == form }
			}
			covered := func(keep func(chainSite) bool) func(chainSite) bool {
				return func(s chainSite) bool { return keep(s) && s.Outcome != "uncovered" }
			}
			uncovered := func(s chainSite) bool { return s.Outcome == "uncovered" }

			// smoke: the fixture has the shape of the bug, and each step judged something
			coveredA, coveredB := keys(sitesFull, covered(isForm(fx.formA))), keys(sitesFull, covered(isForm(fx.formB)))
			allUncovered := keys(sitesFull, uncovered)
			if len(coveredA) == 0 || len(coveredB) == 0 || len(keys(sitesFull, covered(isForm(fx.formClamp)))) == 0 ||
				!repeatsAcrossCoverage(sitesFull, fx.formClamp) {
				t.Fatalf("smoke: the full run covers %d sites of A, %d of B; clamp must repeat a mutation covered and uncovered:\n%s",
					len(coveredA), len(coveredB), strings.Join(keys(sitesFull, isForm(fx.formClamp)), "\n"))
			}
			if got, want := mutated(stepA.stderr, sitesFull), mutations(sitesFull, covered(isForm(fx.formA))); !equalStrings(got, want) {
				t.Fatalf("step A mutated %v, want the covered sites of %s %v", got, fx.formA, want)
			}
			if got := keys(sitesA, func(s chainSite) bool { return s.Outcome != "uncovered" }); !equalStrings(got, coveredA) {
				t.Fatalf("step A judged %v, want the full run's %v", got, coveredA)
			}

			// step B mutated B's covered sites, nothing else, and carried A's
			if got, want := mutated(stepB.stderr, sitesFull), mutations(sitesFull, covered(isForm(fx.formB))); !equalStrings(got, want) {
				a, b := onlyIn(got, want)
				t.Errorf("step B mutated other sites than %s's covered ones:\nmutated, not B's %s\nB's, not mutated %s", fx.formB, a, b)
			}
			if ran, carried := mutantsRun(stepB), mutantsCarried(stepB); ran != len(coveredB) || carried != len(coveredA) {
				t.Errorf("step B ran %d and carried %d mutants, want %d (%s) and %d (%s)", ran, carried,
					len(coveredB), fx.formB, len(coveredA), fx.formA)
			}
			// what it stored is exactly the full run's outcomes of A, B and every uncovered site
			want := append(append(append([]string(nil), coveredA...), coveredB...), allUncovered...)
			sort.Strings(want)
			if got := keys(sitesB, func(chainSite) bool { return true }); !equalStrings(got, want) {
				a, b := onlyIn(got, want)
				t.Errorf("step B stored %d sites, want %d (A %d, B %d, uncovered %d):\nstep B only %s\nfull run only %s",
					len(got), len(want), len(coveredA), len(coveredB), len(allUncovered), a, b)
			}
			// refine names each stored survivor and uncovered site as the full run does
			named := map[string]bool{}
			for _, k := range gapsFull {
				named[k] = true
			}
			var unknown []string
			for _, k := range gapsB {
				if !named[k] {
					unknown = append(unknown, k)
				}
			}
			uncoveredKeys := func(keys []string) (n int) {
				for _, k := range keys {
					if strings.HasPrefix(k, "uncovered:") {
						n++
					}
				}
				return n
			}
			if len(unknown) > 0 || uncoveredKeys(gapsB) != uncoveredKeys(gapsFull) || uncoveredKeys(gapsB) == 0 {
				t.Errorf("step B's survivor/uncovered keys unlike the full run's (%d vs %d uncovered):\n%s",
					uncoveredKeys(gapsB), uncoveredKeys(gapsFull), strings.Join(unknown, "\n"))
			}
			t.Logf("%s: step A ran %d; step B ran %d, carried %d, stored %d; the full run ran %d", fx.fixture,
				mutantsRun(stepA), mutantsRun(stepB), mutantsCarried(stepB), len(sitesB), mutantsRun(full))
		})
	}
}

// gapKeys is refine's survivor and uncovered finding keys, sorted.
func gapKeys(t *testing.T, root string) []string {
	t.Helper()
	code, stdout, stderr := runCapture([]string{"refine", "--root", root, "--report-only", "--json"}, "v0.0.0-test")
	if code != 0 {
		t.Fatalf("refine: exit %d %s", code, stderr)
	}
	var doc struct {
		Findings []struct {
			Key string `json:"key"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range doc.Findings {
		if strings.HasPrefix(f.Key, "survivor:") || strings.HasPrefix(f.Key, "uncovered:") {
			out = append(out, f.Key)
		}
	}
	sort.Strings(out)
	return out
}

// mutated is the sites a --verbose measure printed as it mutated them
// ("<file>:<line> <description>"), among the files of sites, sorted.
func mutated(stderr string, sites []chainSite) []string {
	files := map[string]bool{}
	for _, s := range sites {
		files[s.File] = true
	}
	var out []string
	for _, line := range strings.Split(stderr, "\n") {
		if file, _, ok := strings.Cut(line, ":"); ok && files[file] && !strings.Contains(line, "Skipped") {
			out = append(out, line)
		}
	}
	sort.Strings(out)
	return out
}

// mutations is how --verbose prints each kept site.
func mutations(sites []chainSite, keep func(chainSite) bool) []string {
	var out []string
	for _, s := range sites {
		if !keep(s) {
			continue
		}
		desc := s.Original + " -> " + s.Replacement
		if s.Replacement == "" {
			desc = "delete " + s.Original
		}
		out = append(out, fmt.Sprintf("%s:%d %s", s.File, s.Line, desc))
	}
	sort.Strings(out)
	return out
}

// mutantsCarried is the "(…, N carried)" count of the mutants layer note.
func mutantsCarried(m measured) int {
	for _, mod := range m.doc.Sections.Modules {
		for _, l := range mod.Layers {
			if l.Layer != "mutants" {
				continue
			}
			if i := strings.Index(l.Note, " carried)"); i > 0 {
				j := strings.LastIndex(l.Note[:i], " ")
				var n int
				fmt.Sscanf(l.Note[j+1:i], "%d", &n)
				return n
			}
		}
	}
	return -1
}

// repeatsAcrossCoverage: the form has one mutation (op, original,
// replacement) at a covered site and at an uncovered one.
func repeatsAcrossCoverage(sites []chainSite, form string) bool {
	seen := map[string]map[bool]bool{}
	for _, s := range sites {
		if s.Form != form {
			continue
		}
		k := s.Op + "\x00" + s.Original + "\x00" + s.Replacement
		if seen[k] == nil {
			seen[k] = map[bool]bool{}
		}
		seen[k][s.Outcome == "uncovered"] = true
		if len(seen[k]) == 2 {
			return true
		}
	}
	return false
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
