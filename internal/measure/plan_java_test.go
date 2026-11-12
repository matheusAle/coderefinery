package measure

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/matheusAle/coderefinery/internal/testutil"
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
	cov, err := LoadJacocoXML(report, dir, []string{src, test})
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
	if !reflect.DeepEqual(cov.Methods, want) || cov.Note != "1 source files of the JaCoCo report are not among the module's sources" {
		t.Errorf("methods %+v note %q", cov.Methods, cov.Note)
	}
}
