package footprint

import (
	"bytes"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/lang"
)

const (
	javashop      = "testdata/javashop"
	pricingJava   = "src/main/java/shop/pricing/PricingService.java"
	quoteJava     = "src/main/java/shop/quote/QuoteService.java"
	quoteTestID   = "src/test/java/shop/quote/QuoteServiceTest.java::QuoteServiceTest::"
	pricingTest   = "src/test/java/shop/pricing/PricingServiceTest.java::PricingServiceTest::"
	javaPricingID = uint64(0x67081dd04ad432fa)
	javaQuoteID   = uint64(0xe80e7138c89c8a29)
)

// javashopProbeMap is ProbeMap.java's output on javashop's classes (a real
// run on fixtures/java-footprints), plus a test class, which is left out.
const javashopProbeMap = `C	67081dd04ad432fa	shop/pricing/PricingService	shop/pricing	PricingService.java
L	8,9,11,12,13,17,18,20,21,23,28,29,31
P	0	9	0	8,9
P	1	13	0	11,12,13
P	2	17	18	17
P	3	18	0	18
P	4	20	21	17,20
P	5	21	0	21
P	6	23	0	17,20,23
P	7	29	0	28,29
P	8	31	0	28,31
C	22af64c4baa3037e	shop/quote/Quote	shop/quote	Quote.java
L	8,9,10,11
P	0	11	0	8,9,10,11
C	e80e7138c89c8a29	shop/quote/QuoteService	shop/quote	QuoteService.java
L	11,12,13,17,18,20,21,22,23,24,25
P	0	13	0	11,12,13
P	1	18	0	17,18
P	2	20	21	17,20
P	3	21	21	21
P	4	23	21	21,22,23
P	5	24	25	21,24
P	6	25	0	25
C	0000000000000001	shop/quote/QuoteServiceTest	shop/quote	QuoteServiceTest.java
L	14
P	0	14	0	14
`

// execWriter writes the JaCoCo exec format the agent writes.
type execWriter struct{ bytes.Buffer }

func (w *execWriter) header() { w.Write([]byte{0x01, 0xC0, 0xC0, 0x10, 0x07}) }

func (w *execWriter) utf(s string) {
	var enc []byte
	for _, u := range utf16.Encode([]rune(s)) {
		switch {
		case u != 0 && u < 0x80:
			enc = append(enc, byte(u))
		case u < 0x800:
			enc = append(enc, 0xC0|byte(u>>6), 0x80|byte(u&0x3F))
		default:
			enc = append(enc, 0xE0|byte(u>>12), 0x80|byte(u>>6&0x3F), 0x80|byte(u&0x3F))
		}
	}
	_ = binary.Write(w, binary.BigEndian, uint16(len(enc)))
	w.Write(enc)
}

func (w *execWriter) session(id string) {
	w.WriteByte(0x10)
	w.utf(id)
	_ = binary.Write(w, binary.BigEndian, [2]int64{1, 2})
}

func (w *execWriter) class(id uint64, name string, probes ...bool) {
	w.WriteByte(0x11)
	_ = binary.Write(w, binary.BigEndian, id)
	w.utf(name)
	for n := len(probes); ; n >>= 7 { // varint, 7 bits at a time
		if n < 0x80 {
			w.WriteByte(byte(n))
			break
		}
		w.WriteByte(0x80 | byte(n&0x7F))
	}
	for i := 0; i < len(probes); i += 8 {
		var b byte
		for k := 0; k < 8 && i+k < len(probes); k++ {
			if probes[i+k] {
				b |= 1 << k
			}
		}
		w.WriteByte(b)
	}
}

// hits is a probe array of n with the given probes set.
func hits(n int, set ...int) []bool {
	out := make([]bool, n)
	for _, k := range set {
		out[k] = true
	}
	return out
}

func writeExec(t *testing.T, w *execWriter) string {
	path := filepath.Join(t.TempDir(), "jacoco.exec")
	if err := os.WriteFile(path, w.Bytes(), 0o666); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadExecSplitsAppendedDumpsIntoSessions(t *testing.T) {
	var w execWriter
	w.header()
	w.session(javaOutside)
	w.class(javaPricingID, "shop/pricing/PricingService", hits(9, 1)...)
	w.header() // the next dump appends its own header
	w.session("shop.quote.QuoteServiceTest\tcafé😀()\t[engine:junit-jupiter]")
	w.class(javaQuoteID, "shop/quote/QuoteService", hits(130, 0, 7, 8, 129)...)
	w.class(javaPricingID, "shop/pricing/PricingService", hits(9)...)
	sessions, err := readExec(writeExec(t, &w))
	want := []execSession{
		{id: javaOutside, probes: map[uint64][]bool{javaPricingID: hits(9, 1)}},
		{id: "shop.quote.QuoteServiceTest\tcafé😀()\t[engine:junit-jupiter]", probes: map[uint64][]bool{javaQuoteID: hits(130, 0, 7, 8, 129), javaPricingID: hits(9)}},
	}
	if err != nil || !reflect.DeepEqual(sessions, want) {
		t.Fatalf("sessions %v, err %v", sessions, err)
	}
}

func TestReadExecRefusesAnotherFormatOrData(t *testing.T) {
	var old execWriter
	old.Write([]byte{0x01, 0xC0, 0xC0, 0x10, 0x06})
	if _, err := readExec(writeExec(t, &old)); err == nil || !strings.HasSuffix(err.Error(), "not a JaCoCo 0x1007 exec file") {
		t.Errorf("old format: %v", err)
	}
	var orphan execWriter
	orphan.header()
	orphan.class(1, "a/B", true)
	if _, err := readExec(writeExec(t, &orphan)); err == nil || !strings.HasSuffix(err.Error(), "execution data before any session") {
		t.Errorf("data before a session: %v", err)
	}
	var cut execWriter
	cut.header()
	cut.session("x")
	cut.WriteByte(0x11)
	if _, err := readExec(writeExec(t, &cut)); err == nil {
		t.Error("a truncated block is an error")
	}
}

func TestReadProbeMapParsesClassesLinesAndEdges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "probes.txt")
	write := func(text string) { _ = os.WriteFile(path, []byte(text), 0o666) }
	write("C\t00000000000000ff\ta/B\ta\tB.java\nL\t3,4\nP\t0\t3\t4\t3\nP\t1\t4\t0\t\n")
	classes, err := readProbeMap(path)
	want := []*probeClass{{id: 0xff, name: "a/B", pkg: "a", source: "B.java", lines: []int{3, 4},
		probes: []probeEdge{{index: 0, from: 3, to: 4, lines: []int{3}}, {index: 1, from: 4, to: 0}}}}
	if err != nil || !reflect.DeepEqual(classes, want) {
		t.Fatalf("classes %+v, err %v", classes, err)
	}
	write("C\tzz\ta/B\ta\tB.java\n")
	if _, err := readProbeMap(path); err == nil || !strings.Contains(err.Error(), ":1: malformed probe map line") {
		t.Errorf("bad class id: %v", err)
	}
	write("P\t0\t3\t4\t3\n")
	if _, err := readProbeMap(path); err == nil {
		t.Error("a probe before any class is an error")
	}
}

func TestJavaTestNamesTheSurefireClassAndName(t *testing.T) {
	for session, want := range map[string][2]string{
		"shop.QTest\tvip()\t[engine:junit-jupiter]/[class:shop.QTest]/[method:vip()]":                      {"shop.QTest", "vip()"},
		"\tfactory()[1]\t[engine:junit-jupiter]/[class:shop.QTest]/[nested-class:Inner]/[dynamic-test:#1]": {"shop.QTest$Inner", "factory()[1]"},
		"\ttestOld\t[engine:junit-vintage]/[runner:shop.OldTest]/[test:testOld(shop.OldTest)]":             {"shop.OldTest", "testOld"},
	} {
		class, name, ok := javaTest(session)
		if !ok || class != want[0] || name != want[1] {
			t.Errorf("%q: %q %q %v", session, class, name, ok)
		}
	}
	for _, outside := range []string{javaOutside, "host-1234abcd", "\tx\t[engine:e]"} {
		if _, _, ok := javaTest(outside); ok {
			t.Errorf("%q is not a test", outside)
		}
	}
}

func TestJavaIDsAreTheRebasedSurefireResultIDs(t *testing.T) {
	root := discover.Resolve("testdata")
	ids := &javaIDs{moduleDir: filepath.Join(root, "javashop"), moduleRel: "javashop", cache: map[string]Case{}}
	c := ids.test("shop.quote.QuoteServiceTest", "vipQuoteTotal()")
	if c.ID != "javashop/"+quoteTestID+"vipQuoteTotal" || c.File != "javashop/src/test/java/shop/quote/QuoteServiceTest.java" ||
		!reflect.DeepEqual(c.Suite, []string{"QuoteServiceTest"}) || c.Name != "vipQuoteTotal" {
		t.Errorf("plain: %+v", c)
	}
	p := ids.test("shop.pricing.PricingServiceTest", "tiers(String)[2]")
	if p.ID != "javashop/"+pricingTest+"tiers(String)[2]" || p.Base != "javashop/"+pricingTest+"tiers" {
		t.Errorf("parametrized: %+v", p)
	}
	if !reflect.DeepEqual(ids.test("shop.quote.QuoteServiceTest", "vipQuoteTotal()"), c) || len(ids.cache) != 2 {
		t.Error("ids are cached per (class, name)")
	}
}

// javashopDoc builds javashop's standard file from the probe map and three
// test sessions plus what ran outside them.
func javashopDoc(t *testing.T) *Doc {
	path := filepath.Join(t.TempDir(), "probes.txt")
	if err := os.WriteFile(path, []byte(javashopProbeMap), 0o666); err != nil {
		t.Fatal(err)
	}
	classes, err := readProbeMap(path)
	if err != nil {
		t.Fatal(err)
	}
	root := discover.Resolve(javashop)
	sessions := []execSession{
		{id: javaOutside, probes: map[uint64][]bool{javaPricingID: hits(9, 0, 1)}},
		{id: "shop.quote.QuoteServiceTest\tvipQuoteTotal()\t[engine:junit-jupiter]", probes: map[uint64][]bool{
			javaPricingID: hits(9, 0, 1, 4, 5, 7), javaQuoteID: hits(7, 0, 2, 3, 4, 5, 6), 1: hits(1, 0)}},
		{id: "shop.quote.QuoteServiceTest\ttwoItemsAreCounted()\t[engine:junit-jupiter]", probes: map[uint64][]bool{
			javaPricingID: hits(9, 0, 1, 6, 8), javaQuoteID: hits(7, 0, 2, 3, 4, 5, 6)}},
		{id: "shop.pricing.PricingServiceTest\tnegativeTotalsAreRejected()\t[engine:junit-jupiter]", probes: map[uint64][]bool{
			javaPricingID: hits(9, 0, 1, 2, 3)}},
		{id: "shop.gone.GoneTest\tx()\t[engine:junit-jupiter]", probes: map[uint64][]bool{javaPricingID: hits(9, 0)}},
	}
	return buildJava(root, root, root, classes, sessions)
}

func TestBuildJavaTakesTheUniverseFromTheProbeMap(t *testing.T) {
	doc := javashopDoc(t)
	if doc.Language != "java" || doc.Module != "." || doc.Granularity != GranProbe || doc.Targets != TargetFunction ||
		doc.Tool != "JaCoCo 0.8.12 (per-test sessions)" || len(doc.Files) != 3 || doc.Files["src/test/java/shop/quote/QuoteServiceTest.java"] != nil {
		t.Fatalf("doc: %+v files %v", doc, doc.Files)
	}
	pricing := doc.Files[pricingJava]
	if !reflect.DeepEqual(pricing.Lines, []int{8, 9, 11, 12, 13, 17, 18, 20, 21, 23, 28, 29, 31}) {
		t.Errorf("lines: %v", pricing.Lines)
	}
	want := []Unit{
		{ID: "67081dd04ad432fa:0", Kind: KindProbe, Line: 9}, {ID: "67081dd04ad432fa:1", Kind: KindProbe, Line: 13},
		{ID: "67081dd04ad432fa:2", Kind: KindProbe, Line: 17, To: 18}, {ID: "67081dd04ad432fa:3", Kind: KindProbe, Line: 18},
		{ID: "67081dd04ad432fa:4", Kind: KindProbe, Line: 20, To: 21}, {ID: "67081dd04ad432fa:5", Kind: KindProbe, Line: 21},
		{ID: "67081dd04ad432fa:6", Kind: KindProbe, Line: 20, To: 23}, // return total: anchored on if (vip), its chain
		{ID: "67081dd04ad432fa:7", Kind: KindProbe, Line: 28, To: 29}, {ID: "67081dd04ad432fa:8", Kind: KindProbe, Line: 28, To: 31},
	}
	if !reflect.DeepEqual(pricing.Units, want) {
		t.Errorf("units:\n got %+v\nwant %+v", pricing.Units, want)
	}
}

func TestBuildJavaKeysTestsBySurefireIDsWithTheirProbesLinesAndTargets(t *testing.T) {
	doc := javashopDoc(t)
	if len(doc.Tests) != 4 {
		t.Fatalf("tests: %v", doc.Tests)
	}
	// a class with no source file keeps the id the Surefire report gives it
	if gone := doc.Tests["shop.gone.GoneTest::x"]; gone == nil || gone.Targets != nil {
		t.Errorf("GoneTest: %+v", gone)
	}
	vip := doc.Tests[quoteTestID+"vipQuoteTotal"]
	if vip == nil || len(vip.Covered) != 2 {
		t.Fatalf("vipQuoteTotal: %+v", vip)
	}
	if got := vip.Covered[pricingJava]; !reflect.DeepEqual(got.Lines, []int{8, 9, 11, 12, 13, 17, 20, 21, 28, 29}) ||
		!reflect.DeepEqual(got.Units, []string{"67081dd04ad432fa:0", "67081dd04ad432fa:1", "67081dd04ad432fa:4", "67081dd04ad432fa:5", "67081dd04ad432fa:7"}) {
		t.Errorf("pricing as vipQuoteTotal covers it: %+v", got)
	}
	if !reflect.DeepEqual(vip.Targets, []Target{{File: quoteJava, Line: 16, Name: "quote"}}) {
		t.Errorf("targets: %+v", vip.Targets)
	}
	negative := doc.Tests[pricingTest+"negativeTotalsAreRejected"]
	if negative == nil || !reflect.DeepEqual(negative.Covered[pricingJava].Lines, []int{8, 9, 11, 12, 13, 17, 18}) ||
		!reflect.DeepEqual(negative.Targets, []Target{{File: pricingJava, Line: 16, Name: "price"}}) {
		t.Errorf("negativeTotalsAreRejected (its lambda's call is a target): %+v", negative)
	}
}

func TestJavaProbesLocateOnTheArmTheirEdgeOrChainTook(t *testing.T) {
	arms := Arms(discover.Resolve(javashop), []*Doc{javashopDoc(t)})
	got := map[string]string{}
	for _, a := range arms {
		got[a.Unit] = a.Function + " | " + a.BranchPoint + " | " + a.Arm
	}
	for unit, want := range map[string]string{
		"67081dd04ad432fa:0": " |  | ", // the no-argument constructor: not a scored function
		"67081dd04ad432fa:2": "shop.pricing.PricingService/price | if (total < 0) | true",
		"67081dd04ad432fa:3": "shop.pricing.PricingService/price | if (total < 0) | true",
		"67081dd04ad432fa:6": "shop.pricing.PricingService/price | if (vip) | false",
		"67081dd04ad432fa:8": "shop.pricing.PricingService/shipping | if (total >= 100) | false",
		"e80e7138c89c8a29:1": "shop.quote.QuoteService/quote | if (items.size() == 0) | true",
		"e80e7138c89c8a29:2": "shop.quote.QuoteService/quote | if (items.size() == 0) | false",
		"e80e7138c89c8a29:3": "shop.quote.QuoteService/quote |  | ", // the loop's entry is in none of its arms
		"e80e7138c89c8a29:4": "shop.quote.QuoteService/quote | for (double item : items) | body",
		"e80e7138c89c8a29:5": "shop.quote.QuoteService/quote | for (double item : items) | exit",
		"e80e7138c89c8a29:6": "shop.quote.QuoteService/quote |  | ",
	} {
		if got[unit] != want {
			t.Errorf("%s: %q, want %q", unit, got[unit], want)
		}
	}
	for _, a := range arms {
		if a.Unit == "67081dd04ad432fa:8" && !reflect.DeepEqual(a.Tests, []string{quoteTestID + "twoItemsAreCounted"}) {
			t.Errorf("tests of shipping's false arm: %v", a.Tests)
		}
	}
}

// javaSource is a parsed Java file under a fresh root.
func javaSource(t *testing.T, text string) *sourceFile {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "C.java"), []byte(text), 0o666); err != nil {
		t.Fatal(err)
	}
	sf := newIndex(root).file("C.java")
	if sf == nil {
		t.Fatal("C.java does not parse")
	}
	return sf
}

const javaShapes = `package x;
class C {
    int f(int a, boolean b) {
        if (a > 0) return 1;
        switch (a) {
            case -1:
                return 2;
            default:
                break;
        }
        for (int i = 0; i < a; i++) {
            a--;
        }
        int t = b ? 1 : 2;
        return t;
    }
}
`

func TestJavaLocateProbeRules(t *testing.T) {
	sf := javaSource(t, javaShapes)
	for _, c := range []struct {
		unit     Unit
		dec, arm string
	}{
		{Unit{Kind: KindProbe, Line: 4}, "if (a > 0)", "true"},         // an exit on a one-line if: its then arm
		{Unit{Kind: KindProbe, Line: 4, To: 5}, "if (a > 0)", "false"}, // a jump past it: the spanless arm
		{Unit{Kind: KindProbe, Line: 5, To: 7}, "case -1", "case 1"},   // a switch edge: the case holding its target
		{Unit{Kind: KindProbe, Line: 9, To: 11}, "default", "default"}, // a break: inside the default arm
		{Unit{Kind: KindProbe, Line: 11, To: 12}, "for (int i = 0; i < a; i++)", "body"},
		{Unit{Kind: KindProbe, Line: 11, To: 14}, "for (int i = 0; i < a; i++)", "exit"},
		{Unit{Kind: KindProbe, Line: 11, To: 11}, "", ""}, // the loop's entry
		{Unit{Kind: KindProbe, Line: 14, To: 15}, "", ""}, // a ternary's arms share a line: no spanless arm to take
		{Unit{Kind: KindProbe, Line: 15}, "", ""},
	} {
		if dec, arm := sf.locate(c.unit); dec != c.dec || arm != c.arm {
			t.Errorf("%+v: %q %q, want %q %q", c.unit, dec, arm, c.dec, c.arm)
		}
	}
	// anchoring: a for loop's update and back jump stay on its line but
	// credit the body; a return below a branch point is anchored on it
	if line, to := sf.anchorProbe(11, 11, []int{11, 12}); line != 11 || to != 12 {
		t.Errorf("back jump anchored at %d -> %d", line, to)
	}
	if line, to := sf.anchorProbe(15, 0, []int{11, 14, 15}); line != 14 || to != 15 {
		t.Errorf("return anchored at %d -> %d", line, to)
	}
	if line, to := sf.anchorProbe(4, 5, []int{4}); line != 4 || to != 5 {
		t.Errorf("a jump keeps its edge: %d -> %d", line, to)
	}
	var none *sourceFile
	if line, to := none.anchorProbe(4, 0, []int{1, 4}); line != 4 || to != 0 {
		t.Errorf("an unparsed file keeps the edge: %d -> %d", line, to)
	}
}

func TestJavaStraightLineProbesAreNotWeighty(t *testing.T) {
	doc := javashopDoc(t)
	a := &analysis{in: Input{Root: discover.Resolve(javashop), Docs: []*Doc{doc}}, ix: newIndex(discover.Resolve(javashop)), byID: map[string]*testPrint{},
		funcUnits: map[*Func][]string{}, funcArms: map[*Func]int{}, funcLines: map[*Func][]string{}, mutantsOf: map[*Func][]int{}, own: map[*Func][]*testPrint{}}
	a.load(&Report{Granularity: map[string]string{}})
	arms := map[string]int{}
	for fn, n := range a.funcArms {
		arms[fn.Label()] = n
	}
	if !reflect.DeepEqual(arms, map[string]int{"shop.pricing.PricingService/price": 5, "shop.pricing.PricingService/shipping": 2, "shop.quote.QuoteService/quote": 4}) {
		t.Errorf("probes on a branch point per function: %v", arms)
	}
}

// javaModule writes a small Maven module: main classes and one test file.
func javaModule(t *testing.T, test string) string {
	root := discover.Resolve(t.TempDir())
	files := map[string]string{
		"src/main/java/a/b/Pricing.java": "package a.b;\npublic class Pricing {\n    public int price(int x) { if (x > 0) { return x; } return 0; }\n    public static int tax(int x) { return x; }\n    public int quote(int x) { return x; }\n}\n",
		"src/main/java/a/c/Other.java":   "package a.c;\npublic class Other {\n    public int quote(int x) { return x; }\n    public static int fee() { return 1; }\n}\n",
		"src/main/java/a/c/deep/D.java":  "package a.c.deep;\npublic class D {\n    public int quote() { return 2; }\n}\n",
		"src/test/java/a/b/PTest.java":   test,
	}
	for rel, text := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		_ = os.MkdirAll(filepath.Dir(path), 0o777)
		if err := os.WriteFile(path, []byte(text), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const javaTargetTest = `package a.b;

import static a.c.Other.fee;
import static org.junit.jupiter.api.Assertions.assertEquals;

import java.util.List;
import a.c.Other;

class PTest {
    @Test
    void prices() {
        Pricing p = new Pricing();
        assertEquals(1, p.price(List.of(1).size()));
        assertEquals(1, fee());
        check(() -> Pricing.tax(2));
    }

    private void check(Runnable r) {
        r.run();
        Other.fee();
    }

    @Test
    void untouched() {
        assertEquals(2, 2);
    }

    static class Inner {
        @Test
        void quotes() {
            new Other().quote(1);
        }
    }
}
`

func TestJavaTargetsResolveTheCallsOfTheTestMethod(t *testing.T) {
	root := javaModule(t, javaTargetTest)
	targets := newJavaTargets(newIndex(root), root)
	names := func(c Case) []string {
		var out []string
		for _, tg := range targets.of(c) {
			out = append(out, tg.File+":"+tg.Name)
		}
		return out
	}
	file := "src/test/java/a/b/PTest.java"
	// p.price: every price of the visible classes; fee(): the static import;
	// check(): a helper, followed (its Other.fee() too); Pricing.tax in a lambda
	if got := names(Case{File: file, Suite: []string{"PTest"}, Name: "prices"}); !reflect.DeepEqual(got, []string{
		"src/main/java/a/b/Pricing.java:price", "src/main/java/a/b/Pricing.java:tax", "src/main/java/a/c/Other.java:fee"}) {
		t.Errorf("prices: %v", got)
	}
	// x.quote() on an expression: the quote of every visible class (same package, imported), not a.c.deep.D's
	if got := names(Case{File: file, Suite: []string{"PTest", "Inner"}, Name: "quotes"}); !reflect.DeepEqual(got, []string{
		"src/main/java/a/b/Pricing.java:quote", "src/main/java/a/c/Other.java:quote"}) {
		t.Errorf("quotes: %v", got)
	}
	if got := names(Case{File: file, Suite: []string{"PTest"}, Name: "untouched"}); got != nil {
		t.Errorf("untouched: %v", got)
	}
	if got := names(Case{File: file, Suite: []string{"Nope"}, Name: "prices"}); got != nil {
		t.Errorf("unknown class: %v", got)
	}
	if javaMethodName("tiers(String)[1]") != "tiers" || javaMethodName("plain") != "plain" {
		t.Error("javaMethodName strips parameters and the invocation index")
	}
}

const javaAssertionTest = `package a.b;

class PTest {
    @Test
    void checks() {
        Pricing p = new Pricing();
        assertEquals(1, p.price(1));
        assertEquals(2, total);
        Assertions.assertTrue(p.price(2) > 0);
        assertThat(p.price(3)).isEqualTo(3).isPositive();
        assertThat(total).isEqualTo(3);
        assertThat(p.price(4), is(4));
        assertThat("reason", total, is(4));
        assertThrows(IllegalArgumentException.class, () -> p.price(-1));
        list.assertSomething(p.price(5));
        Runnable r = () -> {
            assertEquals(6, p.price(6));
        };
    }
}
`

func TestJavaAssertionsNeedACallAndStayInTheTestMethod(t *testing.T) {
	tree, err := lang.ParseText("java", javaAssertionTest)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, n := range javaAssertions(tree.Root, tree.Source, Case{Suite: []string{"PTest"}, Name: "checks"}) {
		got = append(got, n.Text(tree.Source))
	}
	want := []string{
		"assertEquals(1, p.price(1))",
		"Assertions.assertTrue(p.price(2) > 0)",
		"assertThat(p.price(3)).isEqualTo(3).isPositive()",
		"assertThat(p.price(4), is(4))",
		"assertThrows(IllegalArgumentException.class, () -> p.price(-1))",
		"assertEquals(6, p.price(6))",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("assertions:\n got %q\nwant %q", got, want)
	}
	if javaAssertions(tree.Root, tree.Source, Case{Suite: []string{"PTest"}, Name: "missing"}) != nil {
		t.Error("an unknown method has no assertions")
	}
}

func TestJavaIncludesKeepTheModulesTopPackages(t *testing.T) {
	root := javaModule(t, "package a.b;\nclass PTest {}\n")
	if got := JavaIncludes(root); got != "a.b.*:a.c.*" {
		t.Errorf("includes %q", got)
	}
	_ = os.WriteFile(filepath.Join(root, "src", "main", "java", "Top.java"), []byte("class Top {}\n"), 0o666)
	if got := JavaIncludes(root); got != "" {
		t.Errorf("a class in the default package instruments everything: %q", got)
	}
}

func TestJavaFilesComposeTheMavenRun(t *testing.T) {
	f := javaFilesIn("/r/.coderefinery/work/raw/java")
	want := []string{
		"-Djacoco.propertyName=coderefineryAgent",
		`-DargLine=@{coderefineryAgent},includes=a.*:b.* "-Dcoderefinery.footprints.dir=/r/.coderefinery/work/raw/java/coverage" -Djunit.jupiter.execution.parallel.enabled=false`,
		"-Dmaven.test.additionalClasspath=/r/.coderefinery/work/raw/java/footprints/classes",
		"-Djacoco.destFile=/r/.coderefinery/work/raw/java/coverage/jacoco.exec",
		"-Djacoco.dataFile=/r/.coderefinery/work/raw/java/coverage/jacoco.exec",
	}
	if got := f.MavenArgsFor("a.*:b.*", ""); !reflect.DeepEqual(got, want) {
		t.Errorf("args:\n got %q\nwant %q", got, want)
	}
	if got := f.MavenArgsFor("", ""); !strings.HasPrefix(got[1], `-DargLine=@{coderefineryAgent} "-D`) {
		t.Errorf("no includes: %q", got[1])
	}
	if !reflect.DeepEqual(f.Stale(), []string{f.Exec, f.Runtime, f.Map}) {
		t.Errorf("stale: %v", f.Stale())
	}
}

func TestJavaRuntimeNeedsTheListenersRecordAndJacocoCore(t *testing.T) {
	dir := t.TempDir()
	if _, err := readJavaRuntime(filepath.Join(dir, "runtime.txt")); err == nil || !strings.HasPrefix(err.Error(), "no per-test sessions: the JaCoCo agent or the listener did not run") {
		t.Errorf("missing record: %v", err)
	}
	_ = os.WriteFile(filepath.Join(dir, "runtime.txt"), []byte("localRepository="+dir+"\njava.home=/nowhere\n"), 0o666)
	rt, err := readJavaRuntime(filepath.Join(dir, "runtime.txt"))
	if err != nil || rt.repo != dir || rt.home != "/nowhere" || rt.tool("java") != "java" {
		t.Fatalf("runtime %+v %v", rt, err)
	}
	if _, err := rt.jacocoClasspath(); err == nil || err.Error() != `no org.jacoco.core-0.8.12.jar in the Maven local repository "`+dir+`"` {
		t.Errorf("classpath: %v", err)
	}
}

func TestJavaFilesInstallCompilesTheListenerOnce(t *testing.T) {
	javac, err := exec.LookPath(JavaCompiler())
	if err != nil {
		t.Skip("no javac")
	}
	// A version-manager shim (asdf) can be on PATH with no JDK selected.
	if out, err := exec.Command(javac, "-version").CombinedOutput(); err != nil {
		t.Skipf("javac is not usable: %s", strings.TrimSpace(string(out)))
	}
	f := javaFilesIn(t.TempDir())
	if err := f.Install(javac); err != nil {
		t.Fatal(err)
	}
	services, _ := os.ReadFile(filepath.Join(f.Classes, "META-INF", "services", "org.junit.platform.launcher.TestExecutionListener"))
	entries, _ := os.ReadDir(filepath.Join(f.Classes, "coderefinery", "footprints"))
	if string(services) != "coderefinery.footprints.PerTestListener\n" || len(entries) != 1 || entries[0].Name() != "PerTestListener.class" {
		t.Fatalf("classes: %v services %q (the stubs stay out)", entries, services)
	}
	before, _ := os.Stat(f.classFile("PerTestListener"))
	if err := f.Install("/no/javac"); err != nil {
		t.Errorf("an unchanged source is not compiled again: %v", err)
	}
	if after, _ := os.Stat(f.classFile("PerTestListener")); !after.ModTime().Equal(before.ModTime()) {
		t.Error("class rewritten")
	}
	_ = os.WriteFile(filepath.Join(f.Dir, "coderefinery", "footprints", "PerTestListener.java"), []byte("changed"), 0o666)
	if err := f.Install("/no/javac"); err == nil || !strings.Contains(err.Error(), "PerTestListener.java") {
		t.Errorf("a changed source is compiled again: %v", err)
	}
}
