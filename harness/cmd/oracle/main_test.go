package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The smoke tests run the whole program (matrix, fixture copies, the
// command, projection, comparison, report, exit status) on
// testdata/repo: one fixture, one case per tool, fake tools that copy canned
// .metrics files (fake.sh) or print canned export documents
// (fake-store.sh). outputs/seeded changes exactly one value per tool.

var pkgDir, _ = os.Getwd()

func oracle(t *testing.T, args ...string) (int, string) {
	t.Helper()
	defer os.Chdir(pkgDir) // run() chdirs to the repo root
	repo := filepath.Join(pkgDir, "testdata/repo")
	var stdout, stderr bytes.Buffer
	code := run(append([]string{"-repo-root", repo}, args...), &stdout, &stderr)
	if _, err := os.Stat(filepath.Join(repo, scratchDir)); !os.IsNotExist(err) {
		t.Errorf("scratch %s left behind (stat: %v)", scratchDir, err)
	}
	return code, stdout.String() + stderr.String()
}

func expectLines(t *testing.T, out string, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if !strings.Contains(out, l) {
			t.Errorf("output lacks %q\n--- output ---\n%s", l, out)
		}
	}
}

func TestSmokeGoldenModePassesWhenOursPrintsUpstreamsValues(t *testing.T) {
	code, out := oracle(t, "-adapter", "metrics", "-ours", "{repo_root}/fake.sh clean {tool} {variant}")
	if code != 0 {
		t.Fatalf("exit %d, want 0\n%s", code, out)
	}
	expectLines(t, out,
		"mode=golden adapter=metrics cases=4 tolerance=exact at upstream rounding",
		"SUMMARY mode=golden adapter=metrics cases=4 PASS=4 FAIL=0 ERROR=0 | crap 1/1 dry 1/1 mutate 2/2 | rows=9 diffs=0 flakes=0")
}

func TestSmokeASeededValueChangeFailsEachTool(t *testing.T) {
	code, out := oracle(t, "-adapter", "metrics", "-ours", "{repo_root}/fake.sh seeded {tool} {variant}")
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, out)
	}
	expectLines(t, out,
		"=== FAIL crap/mini/coverage",
		"value    mini grade crap: want 32.244, got 32.2441",
		"=== FAIL dry/mini/default",
		"value    mini.py:1-11 | mini.py:13-23 score: want 0.821428571429, got 0.821428571428",
		"=== FAIL mutate/mini/full",
		`value    mini.py mini defn/grade [10,11) ">"->">=" outcome: want killed, got survived`,
		"SUMMARY mode=golden adapter=metrics cases=4 PASS=1 FAIL=3 ERROR=0 | crap 0/1 dry 0/1 mutate 1/2 | rows=9 diffs=3 flakes=0")
	if strings.Contains(out, "=== FAIL mutate/mini/include-uncovered") {
		t.Errorf("the universe case was not seeded but failed:\n%s", out)
	}
}

func TestSmokeFloatTolExcusesSmallNumbersButNeverOutcomes(t *testing.T) {
	code, out := oracle(t, "-adapter", "metrics", "-float-tol", "1e-3", "-ours", "{repo_root}/fake.sh seeded {tool} {variant}")
	if code != 1 {
		t.Fatalf("exit %d, want 1 (the mutant outcome still differs)\n%s", code, out)
	}
	expectLines(t, out, "tolerance=abs 0.001",
		"SUMMARY mode=golden adapter=metrics cases=4 PASS=3 FAIL=1 ERROR=0 | crap 1/1 dry 1/1 mutate 1/2 | rows=9 diffs=1 flakes=0")
}

func TestSmokeLiveModeComparesTwoRunningSides(t *testing.T) {
	code, out := oracle(t, "-adapter", "metrics", "-live", "-upstream", "{repo_root}/fake.sh clean {tool} {variant}", "-ours", "{repo_root}/fake.sh seeded {tool} {variant}", "-tool", "crap")
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, out)
	}
	expectLines(t, out, "mode=live adapter=metrics cases=1", "value    mini grade crap: want 32.244, got 32.2441")
}

func TestSmokeStoreAdapterReadsTheExportDocument(t *testing.T) {
	code, out := oracle(t, "-adapter", "store", "-bin", "{repo_root}/fake-store.sh clean {tool} {variant}")
	if code != 0 {
		t.Fatalf("exit %d, want 0: unrounded store numbers, swapped dup spans, a timeout kill and a React mutant must all match\n%s", code, out)
	}
	expectLines(t, out, "SUMMARY mode=golden adapter=store cases=4 PASS=4 FAIL=0 ERROR=0 | crap 1/1 dry 1/1 mutate 2/2 | rows=9 diffs=0 flakes=0")
}

func TestSmokeTimeoutFlakesAreFailuresUnlessExcused(t *testing.T) {
	flaky := []string{"-adapter", "store", "-bin", "{repo_root}/fake-store.sh flake {tool} {variant}", "-tool", "mutate"}
	code, out := oracle(t, flaky...)
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, out)
	}
	expectLines(t, out, `value    mini.py mini defn/grade [20,21) "0"->"1" outcome: want survived, got killed`)

	code, out = oracle(t, append(flaky, "-timeout-flakes")...)
	if code != 0 {
		t.Fatalf("exit %d, want 0 with -timeout-flakes\n%s", code, out)
	}
	expectLines(t, out,
		"=== PASS mutate/mini/full",
		`flake    mini.py mini defn/grade [20,21) "0"->"1" outcome: want survived, got killed (timeout, excused by -timeout-flakes)`,
		"SUMMARY mode=golden adapter=store cases=2 PASS=2 FAIL=0 ERROR=0 | mutate 2/2 | rows=6 diffs=0 flakes=1")
}

func TestSmokeAFullCaseBringsItsUniverseCase(t *testing.T) {
	code, out := oracle(t, "-list", "-variant", "full")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	var got []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		got = append(got, strings.Join(strings.Fields(l), " "))
	}
	if want := []string{"mutate/mini/include-uncovered --no-coverage", "mutate/mini/full"}; !slices.Equal(got, want) {
		t.Fatalf("list %q, want the universe case first: %q", got, want)
	}
}

func TestSmokeAToolThatFailsIsAnErrorNotAnEmptySet(t *testing.T) {
	code, out := oracle(t, "-adapter", "metrics", "-ours", "{repo_root}/missing-tool {tool}", "-tool", "dry")
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, out)
	}
	expectLines(t, out, "dry/mini/default", "ERROR", "ours: ")
}

func TestSmokeRecordRewritesTheGoldenValuesByteForByte(t *testing.T) {
	repo := filepath.Join(pkgDir, "testdata/repo")
	dir := filepath.Join(repo, ".local", "record")
	t.Cleanup(func() { removeTree(t, dir) })
	code, out := oracle(t, "-record", "-values", dir, "-upstream", "{repo_root}/fake.sh clean {tool} {variant}")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	expectLines(t, out, "SUMMARY recorded=4 errors=0")
	for _, rel := range []string{"crap/mini/coverage.json", "dry/mini/default.json", "mutate/mini/include-uncovered.json", "mutate/mini/full.json"} {
		got, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(filepath.Join(repo, "harness/values", rel))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s re-recorded differs:\n%s\nwant:\n%s", rel, got, want)
		}
	}
}

// removeTree deletes the files a test wrote under dir, one by one, deepest
// directories last (no recursive delete of a computed path).
func removeTree(t *testing.T, dir string) {
	var dirs []string
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		os.Remove(p)
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		os.Remove(dirs[i])
	}
}

func TestSmokeListedDeviationsPassOnlyWithTheDiffsTheirRuleAllows(t *testing.T) {
	devs := []string{"-adapter", "store", "-tool", "mutate", "-deviations", filepath.Join(pkgDir, "testdata/repo/deviations.txt")}
	code, out := oracle(t, append(devs, "-bin", "{repo_root}/fake-store.sh deviant {tool} {variant}")...)
	if code != 0 {
		t.Fatalf("exit %d, want 0: the only diff is an uncovered site ours ran\n%s", code, out)
	}
	expectLines(t, out,
		"=== DEVIATION mutate/mini/full",
		"listed deviation (want-uncovered, 1 diffs allowed): ours covers what upstream cannot (smoke test)",
		"SUMMARY mode=golden adapter=store cases=2 PASS=1 DEVIATION=1 FAIL=0 ERROR=0 | mutate 2/2 | rows=6 diffs=1 flakes=0")

	code, out = oracle(t, append(devs, "-bin", "{repo_root}/fake-store.sh clean {tool} {variant}")...)
	if code != 1 {
		t.Fatalf("exit %d, want 1: a listed deviation that does not occur fails\n%s", code, out)
	}
	expectLines(t, out, "=== FAIL mutate/mini/full", "listed deviation (want-uncovered) did not occur: ours now matches upstream")

	code, out = oracle(t, append(devs, "-bin", "{repo_root}/fake-store.sh flake {tool} {variant}")...)
	if code != 1 {
		t.Fatalf("exit %d, want 1: a killed/survived flip is not an uncovered site\n%s", code, out)
	}
	expectLines(t, out, "listed deviation (want-uncovered) does not cover every diff",
		`value    mini.py mini defn/grade [20,21) "0"->"1" outcome: want survived, got killed`)

	code, out = oracle(t, "-adapter", "metrics", "-tool", "mutate", "-deviations", filepath.Join(pkgDir, "testdata/repo/deviations.txt"),
		"-ours", "{repo_root}/fake.sh clean {tool} {variant}")
	if code != 0 || strings.Contains(out, "DEVIATION") {
		t.Fatalf("a store deviation must not apply to the metrics adapter: exit %d\n%s", code, out)
	}
}

func TestLoadDeviationsRejectsMalformedLines(t *testing.T) {
	dir := t.TempDir()
	for body, want := range map[string]string{
		"store mutate/go/full want-uncovered":       "want <adapter> <case> <rule> <reason>",
		"other mutate/go/full want-uncovered x":     `adapter "other"`,
		"store mutate/go/full anything-goes reason": `unknown rule "anything-goes"`,
	} {
		path := filepath.Join(dir, "d.txt")
		if err := os.WriteFile(path, []byte("# comment\n\n"+body+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := loadDeviations(path, "store"); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "d.txt:3") {
			t.Errorf("%q: error %v, want one at d.txt:3 containing %q", body, err, want)
		}
	}
	got, err := loadDeviations(filepath.Join(dir, "absent.txt"), "store")
	if err != nil || len(got) != 0 {
		t.Fatalf("absent file: %v %v", got, err)
	}
}

func TestDeviationRulesAllowOnlyTheirOutcomeChange(t *testing.T) {
	outcome := func(want, got string) Diff {
		return Diff{Kind: "value", Key: "site", Field: "outcome", Want: want, Got: got}
	}
	cases := []struct {
		rule string
		d    Diff
		want bool
	}{
		{"want-uncovered", outcome(Uncovered, Killed), true},
		{"want-uncovered", outcome(Uncovered, Survived), true},
		{"want-uncovered", outcome(Survived, Killed), false},
		{"want-uncovered", Diff{Kind: "missing", Key: "site", Want: "outcome=uncovered"}, false},
		{"want-survived", outcome(Survived, Killed), true},
		{"want-survived", outcome(Killed, Survived), false},
		{"want-survived", outcome(Survived, Uncovered), false},
		{"want-survived", Diff{Kind: "value", Key: "f", Field: "crap", Want: Survived, Got: Killed}, false},
		{"coverage-values", Diff{Kind: "value", Key: "ns f", Field: "coverage", Want: "60", Got: "50"}, true},
		{"coverage-values", Diff{Kind: "value", Key: "ns f", Field: "crap", Want: "2", Got: "nil"}, true},
		{"coverage-values", Diff{Kind: "value", Key: "ns f", Field: "cc", Want: "2", Got: "3"}, false},
		{"coverage-values", Diff{Kind: "missing", Key: "ns f", Want: "cc=1"}, false},
		{"coverage-values", outcome(Survived, Killed), false},
	}
	for _, c := range cases {
		if got := (Deviation{Rule: c.rule}).Allows(c.d); got != c.want {
			t.Errorf("%s allows %+v = %v, want %v", c.rule, c.d, got, c.want)
		}
	}
}

func TestStoreIsTheDefaultAdapterAndTheSelfTestReadsUpstreamsMetrics(t *testing.T) {
	code, out := oracle(t, "-bin", "{repo_root}/fake-store.sh clean {tool} {variant}")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	expectLines(t, out, "mode=golden adapter=store cases=4")
	// The test repo has no upstream checkout: the self-test errors, but on
	// the metrics adapter.
	_, out = oracle(t, "-ours", "upstream", "-tool", "crap")
	expectLines(t, out, "mode=golden adapter=metrics cases=1", "upstream/crapper/crapper")
	if code, out = oracle(t, "-ours", "upstream", "-adapter", "store"); code != 2 || !strings.Contains(out, "-ours upstream needs -adapter metrics") {
		t.Fatalf("self-test with -adapter store: exit %d\n%s", code, out)
	}
	// the metrics adapter reads a tool's .metrics/: it needs one named
	if code, out = oracle(t, "-adapter", "metrics"); code != 2 || !strings.Contains(out, "oracle: -adapter metrics needs -ours (a command template, or upstream)") {
		t.Fatalf("-adapter metrics without -ours: exit %d\n%s", code, out)
	}
}
