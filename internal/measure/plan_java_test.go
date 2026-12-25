package measure

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/testrun"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

func TestLoadJacocoXMLKeepsLinesBranchCountsAndMethodCounters(t *testing.T) {
	dir := t.TempDir()
	src := testutil.WriteFile(t, filepath.Join(dir, "svc", "src", "main", "java", "shop", "Calc.java"), "package shop;\n")
	test := testutil.WriteFile(t, filepath.Join(dir, "svc", "src", "test", "java", "shop", "CalcTest.java"), "package shop;\n")
	report := testutil.WriteFile(t, filepath.Join(dir, "jacoco.xml"), `<?xml version="1.0"?><!DOCTYPE report PUBLIC "-//JACOCO//DTD Report 1.1//EN" "report.dtd">
<report name="x"><package name="shop">
 <class name="shop/Calc" sourcefilename="Calc.java">
  <method name="add" desc="(II)I" line="4"><counter type="INSTRUCTION" missed="2" covered="5"/><counter type="BRANCH" missed="1" covered="1"/></method>
  <method name="&lt;init&gt;" desc="()V" line="1"><counter type="INSTRUCTION" missed="0" covered="3"/></method>
 </class>
 <sourcefile name="Calc.java"><line nr="1" mi="0" ci="3" mb="0" cb="0"/><line nr="5" mi="0" ci="2" mb="1" cb="1"/><line nr="6" mi="2" ci="0" mb="0" cb="0"/></sourcefile>
 <sourcefile name="Gone.java"><line nr="1" mi="1" ci="0" mb="0" cb="0"/></sourcefile>
</package></report>`)
	cov, err := loadJacocoXML(report, newJacocoSources(dir, []string{src, test}), "")
	if err != nil {
		t.Fatal(err)
	}
	f := cov.Files["svc/src/main/java/shop/Calc.java"]
	if len(cov.Files) != 1 || f == nil || !reflect.DeepEqual(f.Lines, []int{1, 5, 6}) || !reflect.DeepEqual(f.Hit, []int{1, 5}) {
		t.Fatalf("files %v %+v", covKeys(cov), f)
	}
	if got := unitIDsOf(f.Units); !reflect.DeepEqual(got, []string{"5/0", "5/1"}) || !reflect.DeepEqual(f.Taken, []string{"5/0"}) || f.Units[0].Kind != "branch-count" || f.Units[1].Of != 2 {
		t.Errorf("units %+v taken %v", f.Units, f.Taken)
	}
	want := []MethodCount{{File: "svc/src/main/java/shop/Calc.java", Name: "add", Line: 4, Covered: 5, Missed: 2},
		{File: "svc/src/main/java/shop/Calc.java", Name: "<init>", Line: 1, Covered: 3}}
	if !reflect.DeepEqual(cov.Methods, want) || cov.Note != "1 source files of the JaCoCo report are not among the repo's main sources" {
		t.Errorf("methods %+v note %q", cov.Methods, cov.Note)
	}
}

// design-monorepo §5.3: a reactor's reports resolve against every main
// source of the repo; a package two modules hold resolves in the report's
// own module (its name, JacocoReportName, says which), else the first by
// path.
func TestJacocoReportKeysResolveInTheReportsModuleFirst(t *testing.T) {
	dir := discover.Resolve(t.TempDir())
	var files []string
	for _, rel := range []string{"app/src/main/java/mono/Util.java", "core/src/main/java/mono/Util.java",
		"core/src/main/java/mono/core/MathX.java", "core/src/test/java/mono/core/MathXTest.java"} {
		files = append(files, testutil.WriteFile(t, filepath.Join(dir, filepath.FromSlash(rel)), "package mono;\n"))
	}
	sources := newJacocoSources(dir, files)
	cases := []struct{ key, module, want string }{
		{"mono/Util.java", "core", "core/src/main/java/mono/Util.java"},
		{"mono/Util.java", "app", "app/src/main/java/mono/Util.java"},
		{"mono/Util.java", "", "app/src/main/java/mono/Util.java"},
		{"mono/Util.java", "gradle-app-test", "app/src/main/java/mono/Util.java"},
		{"mono/core/MathX.java", "app", "core/src/main/java/mono/core/MathX.java"},
		{"mono/core/MathXTest.java", "core", ""},
		{"other/Util.java", "core", ""},
	}
	for _, c := range cases {
		if got := sources.resolve(c.key, c.module); got != c.want {
			t.Errorf("%s in %q: %q, want %q", c.key, c.module, got, c.want)
		}
	}
	// smoke: a report named for core reads core's copy through the loader
	report := testutil.WriteFile(t, filepath.Join(dir, "reports", testrun.JacocoReportName(dir, filepath.Join(dir, "core"))),
		`<report name="core"><package name="mono"><sourcefile name="Util.java"><line nr="3" mi="0" ci="1" mb="0" cb="0"/></sourcefile></package></report>`)
	cov, err := loadJacocoReports(filepath.Dir(report), sources)
	if err != nil {
		t.Fatal(err)
	}
	if got := covKeys(cov); !reflect.DeepEqual(got, []string{"core/src/main/java/mono/Util.java"}) {
		t.Errorf("reports: %v", got)
	}
}
