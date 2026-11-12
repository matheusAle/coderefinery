package testplan

import (
	"reflect"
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
		GoRunArgs([]string{"example.com/m/pricing::TestTotal/empty cart", "example.com/m/pricing::TestTotal/one", "example.com/m/quote::TestQuote.v2"}),
		[]string{"-run", `^(TestQuote\.v2|TestTotal)$`})
	eq("go nothing", GoRunArgs(nil), nil)
	ids := []string{"web/src/a.test.ts::Cart::adds", "web/src/a.test.ts::Cart::drops", "web/test/b+c.spec.js::x"}
	eq("vitest files under the module", NodeTestFiles("vitest", "web", ids), []string{"src/a.test.ts", "test/b+c.spec.js"})
	eq("jest files as escaped regexps", NodeTestFiles("jest", "web", ids), []string{`src/a\.test\.ts`, `test/b\+c\.spec\.js`})
	eq("mocha is never narrowed", NodeTestFiles("mocha", "web", ids), nil)
	eq("surefire classes", JavaTestArgs([]string{"src/test/java/x/CalcTest.java::CalcTest::adds", "src/test/java/x/CalcTest.java::CalcTest$Inner::m",
		"x.y.OtherTest::m"}), []string{"-Dtest=CalcTest,OtherTest", "-Dsurefire.failIfNoSpecifiedTests=false"})
	eq("nextest exact names, every split", RustFilterArgs([]string{"tests/buf.rs::get_u8", "bytes::tests::slice"}),
		[]string{"-E", "test(=get_u8) | test(=slice) | test(=tests::slice)"})
	eq("nextest nothing", RustFilterArgs(nil), nil)
	eq("nextest names for positional filters", RustTestNames([]string{"tests/buf.rs::get_u8", "bytes::tests::slice"}), []string{"get_u8", "slice", "tests::slice"})
}
