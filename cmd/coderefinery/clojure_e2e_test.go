package main

// End to end: measure's Clojure plan through the dispatcher. No Clojure
// toolchain is installed where this was written, so a stand-in `clojure`
// on PATH plays Kaocha: it answers --version and writes what
// kaocha-junit-xml and kaocha-cloverage write (a JUnit file at
// --junit-xml-file, lcov.info under --cov-output) from the argv the plan
// builds. It proves the plan, the reporters' paths and the readers, not
// Kaocha itself.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/assay"
	"github.com/matheusAle/coderefinery/internal/testutil"
)

const standInKaocha = `#!/bin/sh
if [ "$1" = "--version" ]; then echo "Clojure CLI version 1.12.0.1530"; exit 0; fi
[ "$1" = "-M:test" ] || { echo "unexpected $*" >&2; exit 64; }
junit=; cov=
while [ $# -gt 0 ]; do
  case "$1" in
    --junit-xml-file) junit=$2; shift ;;
    --cov-output) cov=$2; shift ;;
  esac
  shift
done
[ -n "$junit" ] && [ -n "$cov" ] || { echo "no reporter or coverage dir" >&2; exit 64; }
cat > "$junit" <<'XML'
<?xml version="1.0" encoding="UTF-8"?>
<testsuites><testsuite errors="0" failures="0" tests="2" name="unit">
<testcase name="demo.core-test/grade-a-test" classname="demo.core-test" time="0.002"></testcase>
<testcase name="demo.core-test/grade-f-test" classname="demo.core-test" time="0.001"></testcase>
</testsuite></testsuites>
XML
mkdir -p "$cov"
printf 'TN:\nSF:src/demo/core.clj\nDA:3,2\nDA:4,2\nDA:5,1\nDA:6,0\nDA:7,1\nLF:5\nLH:4\nend_of_record\n' > "$cov/lcov.info"
`

const demoCore = `(ns demo.core)

(defn grade [score]
  (cond
    (>= score 90) :a
    (>= score 80) :b
    :else :f))
`

func TestMeasureRunsTheClojurePlanWithAStandInKaocha(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, ".bin")
	testutil.WriteFile(t, filepath.Join(bin, "clojure"), standInKaocha)
	if err := os.Chmod(filepath.Join(bin, "clojure"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(filepath.ListSeparator)+os.Getenv("PATH"))
	testutil.WriteFile(t, filepath.Join(root, "deps.edn"), `{:paths ["src"]
 :aliases {:test {:extra-paths ["test"]
                  :extra-deps {lambdaisland/kaocha {:mvn/version "1.91.1392"}
                               lambdaisland/kaocha-junit-xml {:mvn/version "1.17.101"}
                               lambdaisland/kaocha-cloverage {:mvn/version "1.1.89"}}
                  :main-opts ["-m" "kaocha.runner"]}}}
`)
	testutil.WriteFile(t, filepath.Join(root, "src", "demo", "core.clj"), demoCore)
	testutil.WriteFile(t, filepath.Join(root, "test", "demo", "core_test.clj"),
		"(ns demo.core-test (:require [clojure.test :refer [deftest is]] [demo.core :refer [grade]]))\n(deftest grade-a-test (is (= :a (grade 95))))\n(deftest grade-f-test (is (= :f (grade 10))))\n")
	m := measureRun(t, root)
	if m.code != 0 || !reflect.DeepEqual(m.layers("."), []string{"results:ok", "coverage:ok"}) {
		t.Fatalf("exit %d layers %v:\n%s\n%s", m.code, m.layers("."), m.stdout, m.stderr)
	}
	mod := m.doc.Sections.Modules[0]
	if mod.Lang != "clojure" || mod.Tool != "kaocha" || mod.Tests.Pass != 2 || len(m.doc.Sections.Unmeasured) != 0 ||
		!strings.HasPrefix(mod.Commands[0], "clojure -M:test --plugin kaocha.plugin/junit-xml --junit-xml-file ") {
		t.Fatalf("module %+v", mod)
	}
	s := openStore(t, root)
	tests, _ := s.Tests(t.Context(), mod.Layers[0].Run)
	var ids []string
	for _, tc := range tests {
		ids = append(ids, tc.Key)
	}
	if want := []string{"test/demo/core_test.clj::grade-a-test", "test/demo/core_test.clj::grade-f-test"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("test ids %v", ids)
	}
	cov, _ := s.Coverage(t.Context(), mod.Layers[1].Run)
	if len(cov) != 1 || cov[0].Path != "src/demo/core.clj" || !reflect.DeepEqual(cov[0].Exec.Ints(), []int{3, 4, 5, 6, 7}) ||
		!reflect.DeepEqual(cov[0].Hit.Ints(), []int{3, 4, 5, 7}) || cov[0].Granularity != "line" {
		t.Fatalf("coverage %+v", cov)
	}
	// assay scores CRAP from that coverage: grade has CC 4, 4 of 5 lines covered
	a := assayRun(t, root, "--json", "--only", "crap", "--set", "thresholds.crap=1")
	if a.code != 3 || len(a.doc.Findings) != 1 || a.doc.Findings[0].Key != "crap:src/demo/core.clj#demo.core/grade" {
		t.Fatalf("assay exit %d findings %+v:\n%s", a.code, a.doc.Findings, a.stdout)
	}
	var d assay.CrapDetail
	if err := json.Unmarshal(a.doc.Findings[0].Detail, &d); err != nil || d.CC != 4 || d.Coverage == nil || *d.Coverage != 80 ||
		d.Crap == nil || *d.Crap != 4.128 || a.doc.Findings[0].Value != 4.128 { // 4² × (1 − 0.8)³ + 4
		t.Errorf("grade: %+v (%v)", d, err)
	}
}
