package measure

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/testutil"
)

func TestJavaIsRegisteredWithMavenAndGradleMarkers(t *testing.T) {
	l, ok := Lookup("java")
	if !ok || !reflect.DeepEqual(l.Markers(), []string{"pom.xml", "build.gradle", "build.gradle.kts"}) {
		t.Fatalf("java plan %v", l)
	}
}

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

// fixtures/java-footprints with Maven: results, JaCoCo coverage and, with
// --per-test, footprints whose ids are the Surefire cases.
func TestJavaPlanMeasuresTheMavenFixture(t *testing.T) {
	requireTools(t, "mvn", "javac")
	if os.Getenv("MAVEN_OPTS") == "" && os.Getenv("MAVEN_ARGS") == "" {
		t.Skip("set MAVEN_OPTS=-Dmaven.repo.local=... (the repo's .local/m2) to run Maven offline-friendly")
	}
	root := t.TempDir()
	copyProject(t, fixturePath(t, "java-footprints"), root)
	r := runPlan(t, java{}, planEnv(root, "java", ".", Level{Coverage: true, PerTest: true}))
	if r.failed || r.plan.Tool != "surefire" {
		t.Fatalf("mvn failed:\n%s", r.output)
	}
	ids := caseIDs(r.run)
	if len(ids) == 0 || !strings.HasPrefix(ids[0], "src/test/java/shop/") {
		t.Fatalf("ids %q", ids)
	}
	if want := []string{"src/main/java/shop/pricing/PricingService.java", "src/main/java/shop/quote/Quote.java", "src/main/java/shop/quote/QuoteService.java"}; !reflect.DeepEqual(covKeys(r.cov), want) {
		t.Errorf("coverage files %v", covKeys(r.cov))
	}
	if len(r.cov.Methods) == 0 || len(r.cov.Files["src/main/java/shop/pricing/PricingService.java"].Hit) == 0 {
		t.Errorf("coverage %+v", r.cov)
	}
	if r.doc == nil || len(r.doc.Tests) != len(ids) {
		t.Fatalf("footprints %v for %d cases", r.doc, len(ids))
	}
	for id := range r.doc.Tests {
		if !contains(ids, id) {
			t.Errorf("footprint %q has no result", id)
		}
	}
	if got := strings.Join(r.plan.Mutate.Command(root, "", nil).Argv, " "); got != "mvn -q test -Dsurefire.skipAfterFailureCount=0 -Djacoco.skip=true" || r.plan.Mutate.ReportDir != "target/surefire-reports" {
		t.Errorf("mutate %q", got)
	}
	narrowed := strings.Join(r.plan.Mutate.Command(root, "", []string{"src/test/java/shop/CalcTest.java::CalcTest::adds"}).Argv, " ")
	if !r.plan.Mutate.Selects || !strings.HasSuffix(narrowed, " -Dtest=CalcTest -Dsurefire.failIfNoSpecifiedTests=false") {
		t.Errorf("mutants are narrowed to the covering classes: %q", narrowed)
	}
}
