package main

import (
	"coderefinery/harness/internal/matrix"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func canned(t *testing.T, set, tool, variant string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	base := "testdata/repo/outputs/" + set + "/" + tool + "/" + variant
	for _, rel := range map[string][]string{
		"crap": {"crap.edn"}, "dry": {"dry.edn"}, "mutate": {"mutate/mini.edn"},
	}[tool] {
		b, err := os.ReadFile(base + "/" + rel)
		if err != nil {
			t.Fatal(err)
		}
		out[".metrics/"+rel] = b
	}
	return out
}

func TestMetricsCrapRowsKeepNilCoverage(t *testing.T) {
	v, err := projectCrap(map[string][]byte{".metrics/crap.edn": []byte(`{:entries [
  {:name "_grade", :namespace "shop.reports", :complexity 6, :coverage nil, :crap nil}
  {:name "GET /users#2", :namespace "routes", :complexity 2, :coverage 20.0, :crap 4.048}]}`)})
	if err != nil {
		t.Fatal(err)
	}
	want := []CrapRow{{NS: "shop.reports", Name: "_grade", CC: 6}, {NS: "routes", Name: "GET /users#2", CC: 2, Coverage: f(20), Crap: f(4.048)}}
	if !reflect.DeepEqual(v.Crap, want) {
		t.Fatalf("rows %+v, want %+v", v.Crap, want)
	}
}

func TestMetricsCrapRefusesAMissingOrMalformedFile(t *testing.T) {
	for name, files := range map[string]map[string][]byte{
		"no file":         {},
		"no entries":      {".metrics/crap.edn": []byte(`{:candidates []}`)},
		"string coverage": {".metrics/crap.edn": []byte(`{:entries [{:name "f", :namespace "n", :complexity 1, :coverage "x", :crap nil}]}`)},
	} {
		if _, err := projectCrap(files); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestMetricsDryNoFileIsEmptyOnlyAfterACleanExit(t *testing.T) {
	v, err := projectDry(map[string][]byte{}, 0)
	if err != nil || v.Dry == nil || len(v.Dry) != 0 {
		t.Fatalf("exit 0 without dry.edn: %+v, %v; want an empty set", v.Dry, err)
	}
	if _, err := projectDry(map[string][]byte{}, 1); err == nil {
		t.Fatal("exit 1 without dry.edn: want an error, not an empty set")
	}
	v, err = projectDry(canned(t, "clean", "dry", "default"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if want := []DryPair{{A: Span{"mini.py", 1, 11}, B: Span{"mini.py", 13, 23}, Score: 0.821428571429}}; !reflect.DeepEqual(v.Dry, want) {
		t.Fatalf("pairs %+v, want %+v", v.Dry, want)
	}
}

func TestMetricsMutateUniverseNamesTheUncoveredSites(t *testing.T) {
	universe, err := projectMutate(canned(t, "clean", "mutate", "include-uncovered"), nil)
	if err != nil {
		t.Fatal(err)
	}
	full, err := projectMutate(canned(t, "clean", "mutate", "full"), universe.Mutants)
	if err != nil {
		t.Fatal(err)
	}
	full.sortValues()
	site := func(form string, s, e int, o, r, outcome string) Mutant {
		return Mutant{File: "mini.py", NS: "mini", Form: form, Start: s, End: e, Original: o, Replacement: r, Outcome: outcome}
	}
	want := []Mutant{
		site("defn/grade", 10, 11, ">", ">=", Killed),
		site("defn/grade", 20, 21, "0", "1", Survived),
		site("defn/add", 40, 41, "+", "-", Uncovered),
	}
	if !reflect.DeepEqual(full.Mutants, want) {
		t.Fatalf("sites:\n  got  %+v\n  want %+v", full.Mutants, want)
	}
}

func TestMetricsMutateRefusesUncoveredSitesThatDoNotAddUp(t *testing.T) {
	universe, err := projectMutate(canned(t, "clean", "mutate", "include-uncovered"), nil)
	if err != nil {
		t.Fatal(err)
	}
	full := canned(t, "clean", "mutate", "full")
	var withoutARunSite []Mutant
	for _, m := range universe.Mutants {
		if m.Start != 10 {
			withoutARunSite = append(withoutARunSite, m)
		}
	}
	cases := map[string]struct {
		metrics  map[string][]byte
		universe []Mutant
		want     string
	}{
		"no universe":                     {full, nil, "has no universe"},
		"universe misses a site that ran": {full, withoutARunSite, "is not in the universe"},
		"count differs": {map[string][]byte{".metrics/mutate/mini.edn": []byte(strings.Replace(string(full[".metrics/mutate/mini.edn"]), ":uncovered 1", ":uncovered 2", 1))}, universe.Mutants,
			"mini.py mini defn/add: snapshot says 2 uncovered, universe minus outcomes gives 1"},
		"bad outcome": {map[string][]byte{".metrics/mutate/mini.edn": []byte(`{:namespace "mini" :outcomes {"[\"a\",\"b\",\"c\",1,2,\"<\",\">\"]" :timeout} :forms []}`)}, nil, "neither killed nor survived"},
		"bad id":      {map[string][]byte{".metrics/mutate/mini.edn": []byte(`{:namespace "mini" :outcomes {"[1,2]" :killed} :forms []}`)}, nil, "is not a mutation id"},
	}
	for name, c := range cases {
		_, err := projectMutate(c.metrics, c.universe)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want one containing %q", name, err, c.want)
		}
	}
}

func TestStoreExportProjectsFindingsAndTheMutantLayer(t *testing.T) {
	read := func(name string) []byte {
		b, err := os.ReadFile("testdata/repo/outputs/store/clean/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	crap, err := projectExport("crap", read("crap-coverage.json"))
	if err != nil {
		t.Fatal(err)
	}
	if want := []CrapRow{{NS: "mini", Name: "grade", CC: 6, Coverage: f(10.00001), Crap: f(32.24404)}, {NS: "mini.Cart", Name: "add", CC: 1, Coverage: f(100), Crap: f(1)}}; !reflect.DeepEqual(crap.Crap, want) {
		t.Fatalf("crap rows %+v, want %+v", crap.Crap, want)
	}
	dry, err := projectExport("dry", read("dry-default.json"))
	if err != nil {
		t.Fatal(err)
	}
	if want := []DryPair{{A: Span{"mini.py", 1, 11}, B: Span{"mini.py", 13, 23}, Score: 0.8214285714285714}}; !reflect.DeepEqual(dry.Dry, want) {
		t.Fatalf("dry pairs %+v, want %+v (crap findings in the same document are not pairs)", dry.Dry, want)
	}
	mut, err := projectExport("mutate", read("mutate-full.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(mut.Mutants) != 3 || !mut.Mutants[0].Timeout || mut.Mutants[1].Timeout || mut.Mutants[2].Outcome != Uncovered {
		t.Fatalf("mutants %+v: want 3 (React row dropped), the first a timeout kill, the third uncovered", mut.Mutants)
	}
	if want := []string{"1 React-operator mutant(s) left out (upstream has none)"}; !reflect.DeepEqual(mut.Notes, want) {
		t.Fatalf("notes %q, want %q", mut.Notes, want)
	}
}

func TestStoreExportRefusesADocumentItCannotRead(t *testing.T) {
	for name, c := range map[string]struct{ tool, doc, want string }{
		"schema":       {"crap", `{"schema":2}`, "schema 2"},
		"crap detail":  {"crap", `{"schema":1,"findings":[{"kind":"crap","key":"crap:a#n/f","detail":{"ns":"n"}}]}`, "detail needs ns, name and cc"},
		"dup detail":   {"dry", `{"schema":1,"findings":[{"kind":"dup","key":"dup:a|b","value":1,"detail":{}}]}`, "detail needs a and b"},
		"byte span":    {"mutate", `{"schema":1,"sections":{"layers":{"mutants":[{"outcome":"killed"}]}}}`, "no start_byte/end_byte"},
		"outcome":      {"mutate", `{"schema":1,"sections":{"layers":{"mutants":[{"start_byte":1,"end_byte":2,"outcome":"timeout"}]}}}`, `outcome "timeout"`},
		"not json":     {"dry", `measure: ok`, "export --json"},
		"unknown tool": {"test", `{"schema":1}`, "unknown tool"},
	} {
		_, err := projectExport(c.tool, []byte(c.doc))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want one containing %q", name, err, c.want)
		}
	}
}

func TestStoreStepsTranslateUpstreamFlagsToTheNewSurface(t *testing.T) {
	goCall := suiteCall{Project: ".", Suite: "test", Command: []string{"go", "test", "./..."}}
	call := []string{"--project", ".", "--suite", "test", "--", "go", "test", "./..."}
	cat := func(lists ...[]string) []string {
		var out []string
		for _, l := range lists {
			out = append(out, l...)
		}
		return out
	}
	crapSets := []string{"--set", "react.split=false", "--set", "thresholds.crap=1"}
	cases := []struct {
		tool string
		args []string
		call suiteCall
		want [][]string
	}{
		{"crap", []string{"--no-coverage"}, goCall, [][]string{
			cat([]string{"assay", "--only", "crap", "--report-only"}, crapSets),
			{"export", "--json", "-"}}},
		{"crap", nil, goCall, [][]string{
			cat([]string{"measure"}, crapSets, call),
			cat([]string{"assay", "--only", "crap", "--report-only"}, crapSets),
			{"export", "--json", "-"}}},
		{"crap", nil, suiteCall{Project: ".", Suite: "test", Command: []string{"sh", "-c", "npx c8 npm test"}}, [][]string{
			cat([]string{"measure"}, crapSets, []string{"--project", ".", "--suite", "test", "--", "sh", "-c", "npx c8 npm test"}),
			cat([]string{"assay", "--only", "crap", "--report-only"}, crapSets),
			{"export", "--json", "-"}}},
		{"crap", nil, suiteCall{Project: ".", Suite: "test"}, [][]string{ // no call: judged without coverage
			cat([]string{"assay", "--only", "crap", "--report-only"}, crapSets),
			{"export", "--json", "-"}}},
		{"dry", []string{"--min-lines", "3", "--min-nodes", "5", "--threshold", "0.8"}, goCall, [][]string{
			{"assay", "--only", "dry", "--report-only", "--set", "react.split=false", "--set", "dry.min-lines=3", "--set", "dry.min-nodes=5", "--set", "thresholds.dry=0.8"},
			{"export", "--json", "-"}}},
		{"mutate", []string{"--no-coverage"}, goCall, [][]string{
			cat([]string{"measure", "--mutants=all", "--include-uncovered", "--min-timeout", "300", "--set", "react.split=false"}, call),
			{"export", "--json", "-"}}},
		{"mutate", nil, goCall, [][]string{
			cat([]string{"measure", "--mutants=all", "--min-timeout", "300", "--set", "react.split=false"}, call),
			{"export", "--json", "-"}}},
	}
	for _, c := range cases {
		got, err := storeSteps(c.tool, c.args, "300", c.call)
		if err != nil {
			t.Fatalf("%s %q: %v", c.tool, c.args, err)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s %q:\n  got  %q\n  want %q", c.tool, c.args, got, c.want)
		}
	}
	for _, bad := range [][]string{{"crap", "--threshold"}, {"dry", "--min-lines"}, {"mutate", "--scan"}} {
		if _, err := storeSteps(bad[0], bad[1:], "", goCall); err == nil || !strings.Contains(err.Error(), "has no store translation") {
			t.Errorf("%q: error %v, want no store translation", bad, err)
		}
	}
	if _, err := storeSteps("mutate", nil, "", suiteCall{Project: ".", Suite: "test"}); err == nil || !strings.Contains(err.Error(), "needs a measure call") {
		t.Errorf("mutate without a call: %v", err)
	}
}

// Every fixture of the oracle matrix has its measure call, read from the
// table the store adapter uses; the upstream-coverage variant runs its
// shell command opaque in the fixture's place.
func TestEveryOracleFixtureHasItsMeasureCall(t *testing.T) {
	suites, err := loadSuites(filepath.Join("..", "..", "suites.txt"))
	if err != nil {
		t.Fatal(err)
	}
	cases, err := matrix.Load(filepath.Join("..", "..", "oracle.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		call, err := callOf(suites, c.Fixture, "")
		if err != nil {
			t.Errorf("%s: %v", c.Name(), err)
			continue
		}
		if c.Tool == "mutate" && call.Command == nil {
			t.Errorf("%s: a mutate case needs a command", c.Name())
		}
	}
	got := map[string]string{}
	for fx, c := range suites {
		got[fx] = c.Project + " " + c.Suite + " " + strings.Join(c.Command, " ")
	}
	for fx, want := range map[string]string{
		"python":          ". test .venv/bin/python -m pytest",
		"typescript":      ". test npx vitest run",
		"javascript":      ". test node --test",
		"js-jest-tests":   ". test npx jest",
		"go":              ". test go test ./...",
		"react-jsx":       ". test ",
		"java-footprints": ". test mvn -q test",
		"rust-footprints": ". test cargo nextest run --workspace",
	} {
		if got[fx] != want {
			t.Errorf("%s: got %q, want %q", fx, got[fx], want)
		}
	}
	up, err := callOf(suites, "typescript", "npx c8 npm test")
	if err != nil || !reflect.DeepEqual(up.Command, []string{"sh", "-c", "npx c8 npm test"}) {
		t.Errorf("upstream-coverage: %q %v", up.Command, err)
	}
	if _, err := callOf(suites, "absent", ""); err == nil {
		t.Error("a fixture with no row has a call")
	}
}

// TestStoreAdapterReadsTheRealExportDocument projects the golden document
// internal/export writes (the producer's own test pins it), so the
// adapter and `coderefinery export --json` cannot drift apart.
func TestStoreAdapterReadsTheRealExportDocument(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("..", "..", "..", "internal", "export", "testdata", "export.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	crap, err := projectExport("crap", doc)
	if err != nil {
		t.Fatal(err)
	}
	cov, score := 100.0, 1.0
	if want := []CrapRow{{NS: "calc", Name: "add", CC: 1, Coverage: &cov, Crap: &score}}; !reflect.DeepEqual(crap.Crap, want) {
		t.Fatalf("crap rows %+v, want %+v", crap.Crap, want)
	}
	dry, err := projectExport("dry", doc)
	if err != nil {
		t.Fatal(err)
	}
	if want := []DryPair{{A: Span{"src/calc.py", 1, 2}, B: Span{"src/calc.py", 4, 5}, Score: 0.9}}; !reflect.DeepEqual(dry.Dry, want) {
		t.Fatalf("dry pairs %+v, want %+v", dry.Dry, want)
	}
	mut, err := projectExport("mutate", doc)
	if err != nil {
		t.Fatal(err)
	}
	want := []Mutant{
		{File: "src/calc.py", NS: "calc", Form: "defn/add", Start: 28, End: 29, Original: "+", Replacement: "*", Outcome: Survived},
		{File: "src/calc.py", NS: "calc", Form: "defn/add", Start: 28, End: 29, Original: "+", Replacement: "-", Outcome: Killed},
	}
	if !reflect.DeepEqual(mut.Mutants, want) || len(mut.Notes) != 1 {
		t.Fatalf("mutants %+v notes %q, want %+v and the React row left out", mut.Mutants, mut.Notes, want)
	}
}

func TestUpstreamCoverageCommandIsCrappersOwnRunner(t *testing.T) {
	write := func(t *testing.T, root, rel, body string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stub := ` && printf '%s' '` + junitStub + `' > "$CODEREFINERY_RESULTS"`

	vitest := t.TempDir()
	write(t, vitest, "package.json", `{"scripts":{"test":"vitest run"}}`)
	for _, f := range []string{"src/b.tsx", "src/a.ts", "src/a.test.ts", "src/types.d.ts", "node_modules/x/i.js", ".cache/c.js", "README.md"} {
		write(t, vitest, f, "")
	}
	got, err := upstreamCoverageCommand(vitest)
	want := `node_modules/.bin/vitest run --coverage --coverage.reporter=lcov --coverage.reportsDirectory="$CODEREFINERY_COVERAGE_DIR" ` +
		`--coverage.reportOnFailure=true '--coverage.include=src/a.ts' '--coverage.include=src/b.tsx'` + stub
	if err != nil || got != want {
		t.Fatalf("vitest:\n got %s (%v)\nwant %s", got, err, want)
	}

	configOnly := t.TempDir()
	write(t, configOnly, "package.json", `{"scripts":{"test":"node run.js"}}`)
	write(t, configOnly, "vitest.config.mts", "")
	if got, _ := upstreamCoverageCommand(configOnly); !strings.HasPrefix(got, "node_modules/.bin/vitest run") {
		t.Fatalf("a vitest config means vitest: %s", got)
	}

	c8 := t.TempDir()
	write(t, c8, "package.json", `{"scripts":{"test":"jest"}}`)
	if got, err := upstreamCoverageCommand(c8); err != nil || got != `npx --yes c8 --reporter=lcov --reports-dir "$CODEREFINERY_COVERAGE_DIR" npm test`+stub {
		t.Fatalf("c8: %s (%v)", got, err)
	}

	script := t.TempDir()
	write(t, script, "package.json", `{"scripts":{"coverage":"x","test":"jest"}}`)
	if _, err := upstreamCoverageCommand(script); err == nil || !strings.Contains(err.Error(), "coverage script") {
		t.Fatalf("coverage script: %v", err)
	}
	if _, err := upstreamCoverageCommand(t.TempDir()); err == nil || !strings.Contains(err.Error(), "needs a package.json") {
		t.Fatalf("no package.json: %v", err)
	}
}
