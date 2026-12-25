package main

// End to end: what assay and refine read across suites and projects
// (design-monorepo §8, §9, §13.4, P3-core and P4) on fixtures/monorepo-go.
// lib's suite is the go test runner; svc's suite is an opaque command that
// names lib in -coverpkg, so its coverage crosses the project boundary
// whatever the Go family appends (P3-go's part).

import (
	"encoding/json"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// svcCrossModule is svc's unit suite as an opaque command: go test -json
// to the results, a coverprofile over lib and svc when asked for coverage.
const svcCrossModule = `go test -json -count=1 -covermode=count -coverpkg=example.com/mono/lib,./... ` +
	`${CODEREFINERY_COVERAGE_DIR:+-coverprofile=$CODEREFINERY_COVERAGE_DIR/coverage.out} ./... > "$CODEREFINERY_RESULTS"`

// crapCov is each crap row's coverage percent ("-" when not judged) by
// "file#name", from assay --json at threshold 0.5 (every function a row).
func crapCov(t *testing.T, root string) (map[string]string, []string) {
	t.Helper()
	code, stdout, stderr := runCapture([]string{"assay", "--root", root, "--json", "--only", "crap"}, "v0.0.0-test")
	if code != 0 && code != 3 {
		t.Fatalf("assay: exit %d %s", code, stderr)
	}
	var doc struct {
		Sections struct {
			Crap struct {
				Suites []string `json:"suites"`
				E2E    []string `json:"e2e"`
			} `json:"crap"`
		} `json:"sections"`
		Findings []struct {
			File   string `json:"file"`
			Detail struct {
				Name     string   `json:"name"`
				Coverage *float64 `json:"coverage"`
			} `json:"detail"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range doc.Findings {
		v := "-"
		if f.Detail.Coverage != nil {
			v = strconv.FormatFloat(*f.Detail.Coverage, 'f', -1, 64)
		}
		out[f.File+"#"+f.Detail.Name] = v
	}
	return out, append(doc.Sections.Crap.Suites, doc.Sections.Crap.E2E...)
}

// refineFindings is refine --json's findings by kind: key -> detail.
func refineFindings(t *testing.T, root string) map[string]map[string]json.RawMessage {
	t.Helper()
	code, stdout, stderr := runCapture([]string{"refine", "--root", root, "--json"}, "v0.0.0-test")
	if code != 0 && code != 3 {
		t.Fatalf("refine: exit %d %s", code, stderr)
	}
	var doc struct {
		Findings []struct {
			Kind   string          `json:"kind"`
			Key    string          `json:"key"`
			Detail json.RawMessage `json:"detail"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]json.RawMessage{}
	for _, f := range doc.Findings {
		if out[f.Kind] == nil {
			out[f.Kind] = map[string]json.RawMessage{}
		}
		out[f.Kind][f.Key] = f.Detail
	}
	return out
}

func keysOf(m map[string]json.RawMessage) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func lowCrapThreshold(t *testing.T, root string) {
	t.Helper()
	testutil.WriteFile(t, filepath.Join(root, ".coderefinery", "config.json"), `{"thresholds": {"crap": 0.5}}`)
}

// The README's cross-project facts, read as the union over the suites:
// ToCents is covered only by the dependent (100 % in the union), Clamp's
// high arm only by the dependent (Clamp 100 %: no untested arm), PercentOf
// by nothing. svc's mutants run, under --mutants-scope covered (§13.12),
// covers lib's sites too: ToCents' mutant,
// uncovered in lib's run, is killed by svc's test; PercentOf's survive
// every suite as uncovered.
func TestCrossProjectFactsOnMonorepoGo(t *testing.T) {
	needTools(t, "go")
	root := copyFixture(t, "monorepo-go")
	lowCrapThreshold(t, root)
	gitRoot(t, root)
	callOK(t, root, "--project", "lib", "--suite", "unit", "--mutants=all", "--min-timeout", "120", "--", "go", "test", "./...")
	only := refineFindings(t, root)
	eqCall(t, "lib alone: Clamp's high arm is untested", len(only["arm"]), 1)
	callOK(t, root, "--project", "svc", "--suite", "unit", "--mutants=all", "--mutants-scope", "covered", "--min-timeout", "120",
		"--", "sh", "-c", svcCrossModule)

	cov, suites := crapCov(t, root)
	eqCall(t, "the union's suites", suites, []string{"lib unit", "svc unit"})
	eqCall(t, "coverage per function over the union", []string{cov["lib/lib.go#Clamp"], cov["lib/lib.go#Round2"], cov["lib/lib.go#ToCents"],
		cov["lib/lib.go#PercentOf"], cov["svc/checkout.go#CheckoutTotal"], cov["svc/price.go#PriceInCents"]},
		[]string{"100", "100", "100", "0", "0", "100"})

	got := refineFindings(t, root)
	eqCall(t, "Clamp's high arm: taken by svc, so no untested arm", keysOf(got["arm"]), []string(nil))
	eqCall(t, "ToCents: tested by dependents only", keysOf(got["dependents-only"]),
		[]string{"dependents-only:lib/lib.go#example.com/mono/lib/ToCents"})
	var dep struct {
		Project    string   `json:"project"`
		Dependents []string `json:"dependents"`
	}
	if err := json.Unmarshal(got["dependents-only"]["dependents-only:lib/lib.go#example.com/mono/lib/ToCents"], &dep); err != nil {
		t.Fatal(err)
	}
	eqCall(t, "both projects named", []string{dep.Project, strings.Join(dep.Dependents, ",")}, []string{"lib", "svc unit"})
	for k := range got["uncovered"] {
		if !strings.Contains(k, "/PercentOf#") {
			t.Errorf("only PercentOf's mutants are uncovered in every suite: %s", k)
		}
	}
	eqCall(t, "PercentOf's 4 mutants are uncovered in every suite", len(got["uncovered"]), 4)
	// smoke: the mutants runs of both suites hold ToCents' site; only svc's kills it
	outcomes := map[string]string{}
	for _, run := range exportedMutantRuns(t, root) {
		for _, m := range run.mutants {
			if m.File == "lib/lib.go" && m.Line == 20 {
				outcomes[run.suite] = m.Outcome
			}
		}
	}
	eqCall(t, "ToCents' mutant per suite", outcomes, map[string]string{"lib unit": "uncovered", "svc unit": "killed"})
}

type mutantRun struct {
	suite   string
	mutants []exportedMutant
}

// exportedMutantRuns is the snapshot's mutants rows per (project, suite).
func exportedMutantRuns(t *testing.T, root string) []mutantRun {
	t.Helper()
	code, stdout, stderr := runCapture([]string{"export", "--root", root, "--json", "-"}, "v0.0.0-test")
	if code != 0 {
		t.Fatalf("export: %s", stderr)
	}
	var doc struct {
		Sections struct {
			Runs []struct {
				ID     int64  `json:"id"`
				Module string `json:"module"`
				Suite  string `json:"suite"`
				Layer  string `json:"layer"`
			} `json:"runs"`
			Layers struct {
				Mutants []struct {
					exportedMutant
					Run int64 `json:"run"`
				} `json:"mutants"`
			} `json:"layers"`
		} `json:"sections"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	var out []mutantRun
	for _, r := range doc.Sections.Runs {
		if r.Layer != "mutants" {
			continue
		}
		mr := mutantRun{suite: r.Module + " " + r.Suite}
		for _, m := range doc.Sections.Layers.Mutants {
			if m.Run == r.ID {
				mr.mutants = append(mr.mutants, m.exportedMutant)
			}
		}
		out = append(out, mr)
	}
	return out
}

// design-monorepo §13.1 decision 6 (P4): an e2e suite's coverage is stored
// and shown apart; it never lowers CRAP, never closes a gap, and the suite
// is never mutated. Its lines show up as "only covered by e2e".
func TestE2eKindFeedsNeitherCrapNorMutants(t *testing.T) {
	needTools(t, "go")
	root := copyFixture(t, "monorepo-go")
	lowCrapThreshold(t, root)
	gitRoot(t, root)
	callOK(t, root, "--project", "lib", "--suite", "unit", "--", "go", "test", "./...")
	// the e2e suite runs PercentOf (lines 24-27) and nothing else
	e2e := `printf '<testsuite><testcase classname="e2e" name="reports" file="e2e/report.spec.js"/></testsuite>' > "$CODEREFINERY_RESULTS"
printf 'SF:../lib/lib.go\nDA:24,1\nDA:25,0\nDA:27,1\nend_of_record\n' > "$CODEREFINERY_COVERAGE_DIR/lcov.info"`
	callOK(t, root, "--project", "svc", "--suite", "e2e", "--kind", "e2e", "--", "sh", "-c", e2e)

	cov, suites := crapCov(t, root)
	eqCall(t, "lib's suite in the union, the e2e one apart", suites, []string{"lib unit", "svc e2e"})
	eqCall(t, "PercentOf: e2e ran it, CRAP still reads 0 %", cov["lib/lib.go#PercentOf"], "0")
	got := refineFindings(t, root)
	eqCall(t, "only covered by e2e", keysOf(got["e2e-only"]), []string{"e2e-only:lib/lib.go#example.com/mono/lib/PercentOf"})
	eqCall(t, "the e2e test is no zero-kill test", keysOf(got["zero-kill"]), []string(nil))

	m := measureRun(t, root, "--project", "svc", "--suite", "e2e", "--kind", "e2e", "--mutants=all", "--", "sh", "-c", e2e)
	eqCall(t, "--kind e2e --mutants is a usage error", m.code, 1)
	if !strings.Contains(m.stderr, "--kind e2e is never mutated") {
		t.Errorf("stderr: %s", m.stderr)
	}
	// smoke: the assay text names the e2e suite apart
	_, stdout, _ := runCapture([]string{"assay", "--root", root, "--only", "crap"}, "v0.0.0-test")
	if !strings.Contains(stdout, "coverage: lib unit (e2e reported apart: svc e2e)") {
		t.Errorf("assay text:\n%s", stdout)
	}
}
