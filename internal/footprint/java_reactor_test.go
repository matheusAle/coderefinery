package footprint

// The Java collector across a Maven reactor (docs/design-monorepo.md §8.1,
// §8.3): app's tests record, cover and target core's classes.

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
)

const (
	reactorMathX   = "core/src/main/java/mono/core/MathX.java"
	reactorPricing = "app/src/main/java/mono/app/Pricing.java"
	reactorTestID  = "app/src/test/java/mono/app/PricingTest.java::PricingTest::"
)

// javaReactor is fixtures/monorepo-java's shape: core's MathX, app's
// Pricing using it, and an app test calling both (MathX by its imported
// class, Pricing in its own package).
func javaReactor(t *testing.T) string {
	t.Helper()
	root := discover.Resolve(t.TempDir())
	files := map[string]string{
		"pom.xml":      "<project/>\n",
		"core/pom.xml": "<project/>\n",
		"app/pom.xml":  "<project/>\n",
		reactorMathX: `package mono.core;

public final class MathX {
    private MathX() {
    }

    public static double clamp(double n, double lo, double hi) {
        if (n < lo) {
            return lo;
        }
        if (n > hi) {
            return hi;
        }
        return n;
    }
}
`,
		reactorPricing: `package mono.app;

import mono.core.MathX;

public final class Pricing {
    public static double price(double unit, int qty, double discount) {
        return unit * qty * (100 - MathX.clamp(discount, 0, 50)) / 100;
    }
}
`,
		"app/src/test/java/mono/app/PricingTest.java": `package mono.app;

import static org.junit.jupiter.api.Assertions.assertEquals;

import mono.core.MathX;
import org.junit.jupiter.api.Test;

class PricingTest {
    @Test
    void capsTheDiscount() {
        assertEquals(10, Pricing.price(10, 2, 90));
        assertEquals(50, MathX.clamp(90, 0, 50));
    }
}
`,
	}
	for rel, text := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// reactorProbes is a probe map of the two main classes: clamp's low arm
// (9), its high arm (12) and its fall-through (14); price's one probe.
func reactorProbes() []*probeClass {
	return []*probeClass{
		{id: 0x11, name: "mono/core/MathX", pkg: "mono/core", source: "MathX.java", lines: []int{8, 9, 11, 12, 14},
			probes: []probeEdge{{index: 0, from: 9, lines: []int{8, 9}}, {index: 1, from: 12, lines: []int{11, 12}}, {index: 2, from: 14, lines: []int{14}}}},
		{id: 0x22, name: "mono/app/Pricing", pkg: "mono/app", source: "Pricing.java", lines: []int{7},
			probes: []probeEdge{{index: 0, from: 7, lines: []int{7}}}},
	}
}

// BuildJava from app's project dir over the reactor: core's MathX is in
// the universe, app's test covers its high arm, and the test's direct
// targets resolve the imported core class. The same run read over app's
// dir alone (the old project filter) loses core.
func TestJavaFootprintsCrossTheReactorsModules(t *testing.T) {
	root := javaReactor(t)
	app := filepath.Join(root, "app")
	sessions := []execSession{{id: "mono.app.PricingTest\tcapsTheDiscount()\t[engine:junit-jupiter]/[class:mono.app.PricingTest]",
		probes: map[uint64][]bool{0x11: hits(3, 1), 0x22: hits(1, 0)}}}
	doc := buildJava(root, app, root, reactorProbes(), sessions)
	if doc.Module != "app" || doc.Files[reactorMathX] == nil || doc.Files[reactorPricing] == nil || len(doc.Files) != 2 {
		t.Fatalf("module %q files %v", doc.Module, doc.Files)
	}
	caps := doc.Tests[reactorTestID+"capsTheDiscount"]
	if caps == nil {
		t.Fatalf("tests %v", doc.Tests)
	}
	if got := caps.Covered[reactorMathX]; got == nil || !reflect.DeepEqual(got.Lines, []int{11, 12}) ||
		!reflect.DeepEqual(got.Units, []string{"0000000000000011:1"}) {
		t.Errorf("core's MathX as app's test runs it: %+v", got)
	}
	want := []Target{{File: reactorPricing, Line: 6, Name: "price"}, {File: reactorMathX, Line: 7, Name: "clamp"}}
	if !reflect.DeepEqual(caps.Targets, want) {
		t.Errorf("targets\n got %+v\nwant %+v", caps.Targets, want)
	}
	// smoke: over app's dir alone, core's class has no source
	alone := buildJava(root, app, app, reactorProbes(), sessions)
	if alone.Files[reactorMathX] != nil || alone.Tests[reactorTestID+"capsTheDiscount"].Covered[reactorMathX] != nil {
		t.Errorf("app alone: %v", alone.Files)
	}
}

// The agent's includes and the probe map's class dirs are the reactor's:
// every module's packages and target/classes.
func TestJavaIncludesAndClassDirsSpanTheReactor(t *testing.T) {
	root := javaReactor(t)
	for _, dir := range []string{"core/target/classes", "app/target/classes", "app/target/test-classes"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(dir)), 0o777); err != nil {
			t.Fatal(err)
		}
	}
	if got := JavaIncludes(root); got != "mono.app.*:mono.core.*" {
		t.Errorf("reactor includes %q", got)
	}
	if got := classDirs(root); !reflect.DeepEqual(got, []string{filepath.Join(root, "app", "target", "classes"), filepath.Join(root, "core", "target", "classes")}) {
		t.Errorf("class dirs %q", got)
	}
	// smoke: one module's dir is that module's only
	if got := JavaIncludes(filepath.Join(root, "app")); got != "mono.app.*" {
		t.Errorf("app includes %q", got)
	}
}
