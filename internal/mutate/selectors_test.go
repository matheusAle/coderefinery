package mutate

import (
	"strings"
	"testing"
)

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
