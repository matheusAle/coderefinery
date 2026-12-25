package refine

import (
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
)

// commons-cli's parser tests (docs/benchmarks.md 2026-11-07): the
// Basic/Gnu/Posix subclasses override inherited tests with empty disabled
// stubs. 1830 of 1934 test pairs were those stubs paired with each other.
const basicParserTest = `package org.example;

class BasicParserTest extends AbstractParserTestCase {
    @Override
    @Test
    @Disabled("not supported by the BasicParser")
    public void testDoubleDash2() {
        // not supported
    }

    @Override
    @Test
    @Disabled("not supported by the BasicParser")
    public void testLongWithEqualDoubleDash() {
        // not supported
    }

    @Override
    @Test
    public void testShortWithoutEqual() {
    }

    @Test
    public void testAmbiguousPartialLongOption1() throws Exception {
        final String[] args = {"--ver"};
        final Options options = new Options();
        options.addOption(OptionBuilder.withLongOpt("version").create());
        options.addOption(OptionBuilder.withLongOpt("verbose").create());
        final CommandLine cl = parser.parse(options, args);
        assertTrue(cl.hasOption("version"), "Confirm --version is set");
    }

    @Test
    public void testAmbiguousPartialLongOption2() throws Exception {
        final String[] args = {"-ver"};
        final Options options = new Options();
        options.addOption(OptionBuilder.withLongOpt("version").create());
        options.addOption(OptionBuilder.withLongOpt("verbose").create());
        final CommandLine cl = parser.parse(options, args);
        assertTrue(cl.hasOption("version"), "Confirm --version is set");
    }
}
`

const gnuParserTest = `package org.example;

class GnuParserTest extends AbstractParserTestCase {
    @Override
    @Test
    @Disabled("not supported by the GnuParser")
    public void testDoubleDash2() {
        // not supported
    }

    @Override
    @Test
    @Disabled("not supported by the GnuParser")
    public void testLongWithEqualDoubleDash() {
        // not supported
    }
}
`

const pyTests = `import pytest


@pytest.mark.skip(reason="flaky upstream")
def test_old_one():
    app = make_app({"DEBUG": "1"})
    app.route("/", lambda: 200)
    assert app.get("/") == 200
    assert app.get("/x") == 404


@pytest.mark.skip(reason="flaky upstream")
def test_old_two():
    app = make_app({"DEBUG": "1"})
    app.route("/", lambda: 200)
    assert app.get("/") == 200
    assert app.get("/y") == 404


def test_placeholder_a():
    """Not written yet."""
    pass


def test_placeholder_b():
    """Not written yet."""
    pass
`

func TestDupsSkipEmptyAndDisabledStubs(t *testing.T) {
	w := newWorld(t)
	write(t, w.root, "src/test/java/org/example/BasicParserTest.java", basicParserTest)
	write(t, w.root, "src/test/java/org/example/GnuParserTest.java", gnuParserTest)
	write(t, w.root, "tests/test_old.py", pyTests)
	res := run(t, w, func(o *Options) { o.Only = map[string]bool{Dups: true} })
	const file = "src/test/java/org/example/BasicParserTest.java"
	want := []string{string(findings.PairKey(findings.DupTest, file+"#org.example.BasicParserTest/testAmbiguousPartialLongOption1",
		file+"#org.example.BasicParserTest/testAmbiguousPartialLongOption2"))}
	if got := keys(res.Findings); !reflect.DeepEqual(got, want) {
		t.Fatalf("dup-test findings:\n got %v\nwant %v", got, want)
	}
	f := res.Findings[0]
	if f.Value != 1 || f.Threshold != 0.8 || !f.Over || f.Line != 23 || res.Exit != 3 {
		t.Errorf("finding %+v, exit %d", f, res.Exit)
	}
	sec := res.Sections[Dups].(map[string]any)
	// 4 disabled overrides and 2 skipped plus 2 placeholder python tests,
	// minus the ones too small to be dry entries at all (min-lines 4, min-nodes 20)
	if sec["stubs"] != 6 || sec["pairs"] != 1 {
		t.Errorf("section %v", sec)
	}
	// smoke: with stubs counted, the disabled overrides would pair up
	if !isStub("java", strings.Split(basicParserTest, "\n"), 4, 9) || isStub("java", strings.Split(basicParserTest, "\n"), 23, 31) {
		t.Error("isStub: a disabled override is a stub, a real body is not")
	}
}

func TestIsStubShapes(t *testing.T) {
	for _, c := range []struct {
		lang, text string
		stub       bool
	}{
		{"go", "func TestX(t *testing.T) {\n\t// TODO\n}", true},
		{"go", "func TestX(t *testing.T) {\n\tif f() != 1 {\n\t\tt.Fatal(\"x\")\n\t}\n}", false},
		{"rust", "#[test]\n#[ignore]\nfn slow() {\n    assert_eq!(f(), 1);\n}", true},
		{"typescript", "function helper() { /* none */ }", true},
		{"java", "@Test\nvoid x() { assertEquals(1, f()); }", false},
		{"python", "def test_x():\n    ...", true},
		{"python", "def test_x():\n    # nothing\n    pass", true},
		{"python", "def test_x():\n    assert f() == 1", false},
	} {
		lines := strings.Split(c.text, "\n")
		if got := isStub(c.lang, lines, 1, len(lines)); got != c.stub {
			t.Errorf("%s %q: stub %v, want %v", c.lang, c.text, got, c.stub)
		}
	}
}

// A test pasted twice under one name: both sides start on a
// function's first line, so assay's SpanRefs names the first after the
// function and the second as a nested span of its own definition
// ("test_cart#1"); the old local namer said "test_cart" and "test_cart#2".
const pastedHelperTest = `from shop.cart import Cart


def test_cart():
    cart = Cart()
    cart.add("a", 2)
    cart.add("b", 3)
    assert cart.total() == 5
    assert cart.count() == 2


def test_cart():
    cart = Cart()
    cart.add("c", 2)
    cart.add("d", 3)
    assert cart.total() == 5
    assert cart.count() == 2
`

func TestDupTestSidesAreNamedAsAssayNamesDupSides(t *testing.T) {
	w := newWorld(t)
	write(t, w.root, "tests/test_cart.py", pastedHelperTest)
	res := run(t, w, func(o *Options) { o.Only = map[string]bool{Dups: true} })
	want := []string{string(findings.PairKey(findings.DupTest, "tests/test_cart.py#tests.test_cart/test_cart",
		"tests/test_cart.py#tests.test_cart/test_cart#1"))}
	if got := keys(res.Findings); !reflect.DeepEqual(got, want) {
		t.Fatalf("dup-test findings:\n got %v\nwant %v", got, want)
	}
	if f := res.Findings[0]; f.Line != 4 || f.Value != 1 || !f.Over {
		t.Errorf("finding %+v", f)
	}
}

// ripgrep tests/json.rs (2026-11-09 re-benchmark): 10 of 13 dup test pairs
// were the unwrap_* accessors of a helper impl in a test file. Only what
// the runner runs as a test is paired: #[test] fns, it()/test() cases.
const rustHelpersTest = `enum Message { Begin(u8), End(u8) }

impl Message {
    fn unwrap_begin(&self) -> u8 {
        match *self {
            Message::Begin(ref x) => x.clone(),
            ref x => panic!("expected Message::Begin but got {x:?}"),
        }
    }

    fn unwrap_end(&self) -> u8 {
        match *self {
            Message::End(ref x) => x.clone(),
            ref x => panic!("expected Message::End but got {x:?}"),
        }
    }
}

#[test]
fn begin_is_first() {
    let msgs = json_decode(&run(&["--json", "a"]));
    assert_eq!(msgs[0].unwrap_begin(), 1);
    assert_eq!(msgs.len(), 3);
}

#[test]
fn end_is_last() {
    let msgs = json_decode(&run(&["--json", "b"]));
    assert_eq!(msgs[2].unwrap_end(), 2);
    assert_eq!(msgs.len(), 3);
}
`

const jsCasesTest = `function makeA() {
  const store = createStore({ name: 'a' });
  store.add({ id: 1, value: 'x' });
  store.add({ id: 2, value: 'y' });
  return store;
}

function makeB() {
  const store = createStore({ name: 'b' });
  store.add({ id: 3, value: 'z' });
  store.add({ id: 4, value: 'w' });
  return store;
}

describe('store', () => {
  it('counts a', () => {
    const store = createStore({ name: 'a' });
    store.add({ id: 1, value: 'x' });
    expect(store.count()).toBe(1);
  });

  test('counts b', () => {
    const store = createStore({ name: 'b' });
    store.add({ id: 2, value: 'y' });
    expect(store.count()).toBe(1);
  });

  it.skip('counts c', () => {
    const store = createStore({ name: 'c' });
    store.add({ id: 3, value: 'z' });
    expect(store.count()).toBe(1);
  });
});
`

func TestDupsPairOnlyWhatTheRunnerRunsAsATest(t *testing.T) {
	w := newWorld(t)
	write(t, w.root, "tests/json.rs", rustHelpersTest)
	write(t, w.root, "test/store.test.ts", jsCasesTest)
	res := run(t, w, func(o *Options) { o.Only = map[string]bool{Dups: true} })
	var sides []string
	for _, f := range res.Findings {
		sides = append(sides, string(f.Detail))
	}
	got := keys(res.Findings)
	if len(got) != 2 {
		t.Fatalf("dup-test findings: %v\n%v", got, sides)
	}
	if !strings.Contains(got[0]+got[1], "tests/json.rs#") || strings.Contains(got[0]+got[1], "unwrap_") {
		t.Errorf("the #[test] fns pair, the accessors do not: %v", got)
	}
	// smoke: the two it()/test() callbacks pair (lines 16-20 and 22-26); the skipped case and the helpers do not
	ts := res.Findings[0]
	if !strings.HasPrefix(ts.File, "test/") {
		ts = res.Findings[1]
	}
	if ts.Line != 16 || !strings.Contains(string(ts.Detail), "test/store.test.ts:22-26") || strings.Contains(string(ts.Detail), ":28-") {
		t.Errorf("ts pair %+v", ts)
	}
	// a case is named by its describe and test titles
	if want := findings.PairKey(findings.DupTest, "test/store.test.ts#store/counts a", "test/store.test.ts#store/counts b"); ts.Key != want {
		t.Errorf("ts key %s, want %s", ts.Key, want)
	}
}
