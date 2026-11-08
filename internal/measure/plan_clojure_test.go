package measure

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/testutil"
)

// No Clojure toolchain is installed where these were written: a stand-in
// `clojure` / `lein` answers --version, so the plans are built (never run)
// against the documented commands.

const kaochaDeps = `{:paths ["src"]
 :aliases {:test {:extra-paths ["test"]
                  :extra-deps {lambdaisland/kaocha {:mvn/version "1.91.1392"}
                               lambdaisland/kaocha-junit-xml {:mvn/version "1.17.101"}
                               lambdaisland/kaocha-cloverage {:mvn/version "1.1.89"}}
                  :main-opts ["-m" "kaocha.runner"]}}}
`

// cljProject is a module dir holding these files, with stand-in runners on PATH.
func cljProject(t *testing.T, files map[string]string, level Level) Env {
	t.Helper()
	root := discover.Resolve(t.TempDir())
	bin := filepath.Join(root, "bin")
	for _, tool := range []string{"clojure", "lein"} {
		writeMode(t, filepath.Join(bin, tool), "#!/bin/sh\necho '"+tool+" 1.12.0'\n", 0o755)
	}
	t.Setenv("PATH", bin+string(filepath.ListSeparator)+"/usr/bin:/bin")
	dir := filepath.Join(root, "app")
	for name, text := range files {
		testutil.WriteFile(t, filepath.Join(dir, name), text)
	}
	src := testutil.WriteFile(t, filepath.Join(dir, "src", "demo", "core.clj"), "(ns demo.core)\n")
	return Env{Root: root, Out: filepath.Join(root, ".coderefinery", "work", "raw", "clojure"),
		Module: Module{Lang: "clojure", Dir: dir, Rel: "app", Files: []string{src}}, Level: level}
}

func TestClojurePlanRunsKaochaWithJUnitAndCloverageInOneRun(t *testing.T) {
	env := cljProject(t, map[string]string{"deps.edn": kaochaDeps}, Level{Coverage: true})
	p, err := clojure{}.Plan(env)
	if err != nil || p.Hint != "" {
		t.Fatalf("plan %+v (%v)", p, err)
	}
	results, covDir := filepath.Join(env.Out, "results.xml"), filepath.Join(env.Out, "coverage")
	want := []string{"clojure", "-M:test", "--plugin", "kaocha.plugin/junit-xml", "--junit-xml-file", results,
		"--plugin", "cloverage", "--cov-output", covDir, "--lcov", "--no-cov-html", "--no-cov-summary"}
	if len(p.Steps) != 1 || !reflect.DeepEqual(p.Steps[0].Argv, want) || p.Tool != "kaocha" || p.Results != results ||
		p.Toolchain != "clojure 1.12.0" || p.Coverage == nil || p.Note != "" {
		t.Fatalf("plan: tool %q toolchain %q steps %+v note %q", p.Tool, p.Toolchain, p.Steps, p.Note)
	}
	mut := p.Mutate.Command("/w/app", "/w/r.xml", []string{"app/test/demo/core_test.clj::demo.core-test::grade-test"}).Argv
	if p.Mutate.Tool != "kaocha" || p.Mutate.Selects ||
		!reflect.DeepEqual(mut, []string{"clojure", "-M:test", "--plugin", "kaocha.plugin/junit-xml", "--junit-xml-file", "/w/r.xml"}) {
		t.Errorf("mutant command %v", mut)
	}
	if discover.Exists(covDir) {
		t.Error("planning writes nothing")
	}
	// --no-coverage: the reporter only
	env.Level.Coverage = false
	if p, _ = (clojure{}).Plan(env); len(p.Steps) != 1 || p.Coverage != nil || !reflect.DeepEqual(p.Steps[0].Argv, want[:6]) {
		t.Errorf("--no-coverage plan %+v", p.Steps)
	}
}

func TestClojurePlanFallsBackToTheCovAliasInASecondRun(t *testing.T) {
	deps := `{:paths ["src"]
 :aliases {:test {:extra-deps {lambdaisland/kaocha {:mvn/version "1.91.1392"}
                               lambdaisland/kaocha-junit-xml {:mvn/version "1.17.101"}}
                  :main-opts ["-m" "kaocha.runner"]}
           :cov {:extra-deps {cloverage/cloverage {:mvn/version "1.2.4"}}
                 :main-opts ["-m" "cloverage.coverage" "-p" "src" "-s" "test"]}}}
`
	env := cljProject(t, map[string]string{"deps.edn": deps}, Level{Coverage: true})
	p, _ := clojure{}.Plan(env)
	covDir := filepath.Join(env.Out, "coverage")
	if p.Hint != "" || len(p.Steps) != 2 || strings.Contains(strings.Join(p.Steps[0].Argv, " "), "cloverage") ||
		!reflect.DeepEqual(p.Steps[1], Step{Argv: []string{"clojure", "-M:cov", "--lcov", "--no-html", "--no-summary", "--output", covDir}, Optional: true}) ||
		!strings.HasPrefix(p.Note, "coverage from a second run (the :cov alias)") {
		t.Fatalf("plan: hint %q steps %+v note %q", p.Hint, p.Steps, p.Note)
	}
}

func TestClojurePlanHintsNameWhatIsMissing(t *testing.T) {
	noJUnit := strings.Replace(kaochaDeps, "lambdaisland/kaocha-junit-xml", "x/y", 1)
	noCov := strings.Replace(kaochaDeps, "lambdaisland/kaocha-cloverage", "x/y", 1)
	cases := []struct {
		files map[string]string
		path  bool // stand-in runners on PATH
		want  string
	}{
		{map[string]string{"deps.edn": `{:aliases {:test {:main-opts ["-m" "cognitect.test-runner"]}}}`}, true,
			"only Kaocha (a deps.edn :test alias running kaocha.runner) has a measure plan for Clojure: pass --test-command"},
		{map[string]string{"deps.edn": noJUnit}, true, "add lambdaisland/kaocha-junit-xml to the test alias (the JUnit reporter) or pass --test-command"},
		{map[string]string{"deps.edn": noCov}, true, "add lambdaisland/kaocha-cloverage to the test alias (coverage), or pass --no-coverage"},
		{map[string]string{"deps.edn": kaochaDeps}, false, "clojure is not installed: install it or pass --test-command"},
		{map[string]string{"bb.edn": `{:tasks {test (shell "bb test")}}`}, true, "bb test has no JUnit reporter: run Kaocha from deps.edn or pass --test-command"},
		{map[string]string{"project.clj": `(defproject demo "0.1.0")`}, true, "lein test has no JUnit reporter: add a kaocha alias (lein kaocha) or pass --test-command"},
	}
	for _, c := range cases {
		env := cljProject(t, c.files, Level{Coverage: true})
		if !c.path {
			t.Setenv("PATH", "/usr/bin:/bin")
		}
		if p, err := (clojure{}).Plan(env); err != nil || p.Hint != c.want || len(p.Steps) != 0 {
			t.Errorf("%v: hint %q (%v), want %q", c.files, p.Hint, err, c.want)
		}
	}
	// smoke: Leiningen with a kaocha alias runs `lein kaocha`
	lein := "(defproject demo \"0.1.0\" :profiles {:kaocha {:dependencies [[lambdaisland/kaocha \"1.91.1392\"] [lambdaisland/kaocha-junit-xml \"1.17.101\"] [lambdaisland/kaocha-cloverage \"1.1.89\"]]}} :aliases {\"kaocha\" [\"with-profile\" \"+kaocha\" \"run\" \"-m\" \"kaocha.runner\"]})\n"
	env := cljProject(t, map[string]string{"project.clj": lein}, Level{Coverage: true})
	if p, _ := (clojure{}).Plan(env); p.Hint != "" || len(p.Steps) != 1 || !reflect.DeepEqual(p.Steps[0].Argv[:3], []string{"lein", "kaocha", "--plugin"}) {
		t.Errorf("lein plan: hint %q steps %+v", p.Hint, p.Steps)
	}
}

// Cloverage's lcov.info: DA lines, no BRDA; SF relative to the module dir
// (current Cloverage) or classpath-relative (older ones, a JAR resource).
func TestLoadCloverageLcovResolvesModuleAndClasspathPaths(t *testing.T) {
	env := cljProject(t, map[string]string{"deps.edn": kaochaDeps}, Level{Coverage: true})
	util := testutil.WriteFile(t, filepath.Join(env.Module.Dir, "src", "demo", "util.clj"), "(ns demo.util)\n")
	testutil.WriteFile(t, filepath.Join(env.Module.Dir, "test", "demo", "core_test.clj"), "(ns demo.core-test)\n")
	env.Module.Files = append(env.Module.Files, util)
	lcov := testutil.WriteFile(t, filepath.Join(env.Out, "coverage", "lcov.info"), `TN:
SF:src/demo/core.clj
DA:3,2
DA:4,0
DA:5,1
LF:3
LH:2
end_of_record
TN:
SF:demo/util.clj
DA:2,0
LF:1
LH:0
end_of_record
TN:
SF:test/demo/core_test.clj
DA:4,1
LF:1
LH:1
end_of_record
TN:
SF:clojure/core.clj
DA:1,1
LF:1
LH:1
end_of_record
`)
	cov, err := LoadCloverageLcov(env.Root, env.Module, lcov, "cloverage (kaocha)")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]*CoverageFile{
		"app/src/demo/core.clj": {Lines: []int{3, 4, 5}, Hit: []int{3, 5}},
		"app/src/demo/util.clj": {Lines: []int{2}},
	}
	if cov.Tool != "cloverage (kaocha)" || cov.Granularity != footprint.GranLine || !reflect.DeepEqual(cov.Files, want) {
		t.Fatalf("coverage %s %s %v", cov.Tool, cov.Granularity, cov.Files)
	}
	if _, err := LoadCloverageLcov(env.Root, env.Module, filepath.Join(env.Out, "none.info"), "x"); err == nil {
		t.Error("a missing report is an error (the coverage run says why)")
	}
}
