package measure

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// No Clojure toolchain is installed where these were written: stand-in
// `clojure` and `lein` binaries, and Cloverage's report written by hand.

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
