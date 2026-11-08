package mutate

import (
	"reflect"
	"strings"
	"testing"
)

func TestSelectorsNarrowEachRunnerToTheCoveringTests(t *testing.T) {
	eq := func(name string, got, want []string) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %q want %q", name, got, want)
		}
	}
	eq("go top-level names, quoted",
		goRunArgs([]string{"example.com/m/pricing::TestTotal/empty cart", "example.com/m/pricing::TestTotal/one", "example.com/m/quote::TestQuote.v2"}),
		[]string{"-run", `^(TestQuote\.v2|TestTotal)$`})
	eq("go nothing", goRunArgs(nil), nil)
	ids := []string{"web/src/a.test.ts::Cart::adds", "web/src/a.test.ts::Cart::drops", "web/test/b+c.spec.js::x"}
	eq("vitest files under the module", nodeTestFiles("vitest", "web", ids), []string{"src/a.test.ts", "test/b+c.spec.js"})
	eq("jest files as escaped regexps", nodeTestFiles("jest", "web", ids), []string{`src/a\.test\.ts`, `test/b\+c\.spec\.js`})
	eq("mocha is never narrowed", nodeTestFiles("mocha", "web", ids), nil)
	eq("surefire classes", javaTestArgs([]string{"src/test/java/x/CalcTest.java::CalcTest::adds", "src/test/java/x/CalcTest.java::CalcTest$Inner::m",
		"x.y.OtherTest::m"}), []string{"-Dtest=CalcTest,OtherTest", "-Dsurefire.failIfNoSpecifiedTests=false"})
	eq("nextest exact names, every split", rustFilterArgs([]string{"tests/buf.rs::get_u8", "bytes::tests::slice"}),
		[]string{"-E", "test(=get_u8) | test(=slice) | test(=tests::slice)"})
	eq("nextest nothing", rustFilterArgs(nil), nil)
}

func TestAttributedBuildsAppendTheSelection(t *testing.T) {
	root := tempRoot(t)
	g, _ := newAttribution(root, root+"/p/x.go", "go", Command{Argv: []string{"go", "test", "-count=1", "./p"}}, root, "")
	if got := strings.Join(g.build("", []string{"m/p::TestA/sub"}).Argv, " "); got != "go test -json -count=1 -run ^(TestA)$ ./p" || !g.selects {
		t.Fatalf("go %q", got)
	}
	writeFile(t, root+"/package.json", `{"scripts":{"test":"vitest run"}}`)
	v, _ := newAttribution(root, root+"/a.ts", "typescript", Command{Argv: []string{"npm", "test"}}, root, "")
	if got := strings.Join(v.build("/w/r.xml", []string{"src/a.test.ts::x"}).Argv, " "); got != "npm test -- src/a.test.ts --reporter=default --reporter=junit --outputFile.junit=/w/r.xml" || !v.selects {
		t.Fatalf("vitest %q", got)
	}
	j, _ := newAttribution(root, root+"/A.java", "java", Command{Argv: []string{"mvn", "-q", "test"}}, root, "")
	if got := strings.Join(j.build("", []string{"x.ATest::m"}).Argv, " "); got != "mvn -q test -Dsurefire.skipAfterFailureCount=0 -Dtest=ATest -Dsurefire.failIfNoSpecifiedTests=false" {
		t.Fatalf("java %q", got)
	}
	sh, _ := newAttribution(root, root+"/a.py", "python", Command{Shell: "make test"}, root, "make test")
	if sh.selects {
		t.Fatal("--test-command cannot be narrowed")
	}
}
