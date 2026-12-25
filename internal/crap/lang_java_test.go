package crap

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/model"
	"github.com/coderefinery-dev/coderefinery/internal/source"
	"github.com/coderefinery-dev/coderefinery/internal/treediff"
)

func javaRows(t *testing.T, source, path string) []fnRow {
	t.Helper()
	fns, err := JavaFunctions(source, path, "/proj")
	if err != nil {
		t.Fatalf("JavaFunctions: %v", err)
	}
	var rows []fnRow
	for _, f := range fns {
		if f.Language != "java" || f.Path != path || f.StartByte != -1 || f.EndByte != -1 {
			t.Fatalf("unexpected metadata %+v", f)
		}
		rows = append(rows, fnRow{f.Namespace, f.Name, f.Complexity})
	}
	return rows
}

// Ported from upstream tests/test_java.py.
const javaScoreSource = `
class Sample {
    int score(boolean a, boolean b, int[] values) {
        for (int i = 0; i < values.length; i++) {
        }
        for (int value : values) {
        }
        while (a) {
            a = false;
        }
        do {
            b = false;
        } while (b);
        if (a && b || values.length > 0) {
        }
        try {
            return a ? 1 : 0;
        } catch (RuntimeException ex) {
            return 2;
        }
    }
}
`

const javaNestedSource = `
class Sample {
    int nested(boolean a, boolean b, int[] values) {
        for (int i = 0; i < values.length; i++) {
            if (a) {
            }
        }
        for (int value : values) {
            if (b) {
            }
        }
        while (a) {
            if (b) {
            }
            a = false;
        }
        do {
            if (a) {
            }
            b = false;
        } while (b);
        try {
            return a ? (b ? 1 : 0) : 2;
        } catch (RuntimeException ex) {
            if (values.length > 0) {
                return values[0];
            }
            return 3;
        }
    }

    int switched(int value) {
        switch (value) {
            case 1:
                if (value > 0) {
                    return 1;
                }
                return 0;
            default:
                return 2;
        }
    }
}
`

func TestJavaCountsTheSameBranchPointsAsCrap4java(t *testing.T) {
	expectRows(t, javaRows(t, javaScoreSource, "Sample.java"), fnRow{"Sample", "score", 10})
	expectRows(t, javaRows(t, javaNestedSource, "Sample.java"),
		fnRow{"Sample", "nested", 13}, fnRow{"Sample", "switched", 4})
}

func TestJavaAnonymousClassMethodsAreNotEntriesAndDoNotRaiseComplexity(t *testing.T) {
	source := `
class Sample {
    int outer() {
        Runnable runnable = new Runnable() {
            @Override
            public void run() {
                if (true) {
                }
            }
        };
        return 1;
    }
}
`
	expectRows(t, javaRows(t, source, "Sample.java"), fnRow{"Sample", "outer", 1})
}

func TestJavaIgnoresConstructorsAndNamesTheClassForUmlViewer(t *testing.T) {
	source := `
    package demo.pkg;
    public class Board {
        Board() { if (true) {} }
        public void place(int x) { if (x > 0 && ready) return; }
        class Inner { void tick() { return; } }
    }
    `
	fns, err := JavaFunctions(source, "src/demo/pkg/Board.java", "/proj")
	if err != nil {
		t.Fatal(err)
	}
	expectRows(t, javaRows(t, source, "src/demo/pkg/Board.java"),
		fnRow{"demo.pkg.Board", "place", 3}, fnRow{"demo.pkg.Board.Inner", "tick", 1})
	if fns[0].JacocoClass != "demo.pkg.Board" || fns[1].JacocoClass != "demo.pkg.Board$Inner" {
		t.Fatalf("jacoco classes = %q, %q", fns[0].JacocoClass, fns[1].JacocoClass)
	}
}

func TestJavaKeywordsInCommentsAndStringsAreNotBranchPoints(t *testing.T) {
	source := `
    class Sample {
        int stable() {
            String text = "if && || ? case default catch";
            // if && || ? case default catch
            /* if && || ? case default catch */
            return 1;
        }
    }
    `
	expectRows(t, javaRows(t, source, "Sample.java"), fnRow{"Sample", "stable", 1})
}

// Spec-crapper §8.4 observations; rows verified against upstream by
// TestJavaReaderMatchesUpstream.
func TestJavaFieldInitialiserEnumInterfaceRecordAndSwitchRules(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "java", "cases", "field_initialisers.java"))
	if err != nil {
		t.Fatal(err)
	}
	fns, err := JavaFunctions(string(data), "S.java", "/proj")
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		Namespace, Name, Jacoco string
		CC, Start, End          int
	}
	var got []row
	for _, f := range fns {
		got = append(got, row{f.Namespace, f.Name, f.JacocoClass, f.Complexity, f.StartLine, f.EndLine})
	}
	want := []row{
		{"a.b.S", "run", "a.b.S", 2, 5, 5},     // anonymous class in a field initialiser (quirk)
		{"a.b.S.E", "f", "a.b.S$E", 2, 10, 10}, // enum constant body
		{"a.b.S.E", "g", "a.b.S$E", 1, 14, 14}, //
		{"a.b.S", "h", "a.b.S", 4, 17, 25},     // starts at the @Override line; 3 labels + default
		{"a.b.S.I", "d", "a.b.S$I", 2, 29, 29}, // interface default method; abstract one skipped
		{"a.b.S.R", "y", "a.b.S$R", 2, 36, 36}, // record method; compact constructor skipped
		{"a.b.S", "l", "a.b.S", 2, 39, 46},     // lambda `if` counts, local class does not
		{"a.b.S", "p", "a.b.S", 7, 48, 58},     // instanceof && + pattern switch with guard
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("functions:\n got  %v\n want %v", got, want)
	}
}

func TestJavaSpecOneLiners(t *testing.T) {
	expectRows(t, javaRows(t, "class Sample { Runnable r = () -> { class Local { int score() { if (true) return 1; return 0; } } return null; }; int outer() { return 1; } }", "S.java"),
		fnRow{"Sample", "outer", 1})
	expectRows(t, javaRows(t, "class A { static { if (a) {} } void m() { new Thread() { public void run() {} }; try (var x = r()) {} catch (A | B e) {} finally {} } }\n@interface Ann { String v() default \"\"; }\n", "A.java"),
		fnRow{"A", "m", 2})
	expectRows(t, javaRows(t, "class G<T extends Comparable<T>> { <U> U m(java.util.List<? extends U> l) { return l.isEmpty() ? null : l.get(0); } }", "G.java"),
		fnRow{"G", "m", 2})
	huge := "class Huge {\n  int huge() { return " + strings.Repeat("1 + ", 1199) + "1; }\n}\n"
	expectRows(t, javaRows(t, huge, "Huge.java"), fnRow{"Huge", "huge", 1})
}

func TestJavaPackageRegexQuirks(t *testing.T) {
	cases := map[string]string{
		"/* package wrong.pkg; */\npackage right.pkg;\nclass A { void m() {} }\n":   "right.pkg.A",
		"/*\npackage wrong.pkg;\n*/\npackage right.pkg;\nclass A { void m() {} }\n": "wrong.pkg.A", // first match, even in a comment
		"package é.ü;\nclass A { void m() {} }\n":                                   "A",           // must start with [a-zA-Z_]
		"package a.é_1;\nclass A { void m() {} }\n":                                 "a.é_1.A",     // Python \w is Unicode
		"\x0b package  x ;\nclass A { void m() {} }\n":                              "x.A",         // Python \s includes \v
		"class A { void m() {} }\n":                                                 "A",
	}
	for src, want := range cases {
		rows := javaRows(t, src, "A.java")
		if len(rows) != 1 || rows[0].Namespace != want {
			t.Errorf("%q: namespace rows %v, want %q", src, rows, want)
		}
	}
}

func TestJavaTopLevelMethodsHaveNoTypeChainAndAreSkipped(t *testing.T) {
	expectRows(t, javaRows(t, "void main() { if (a) {} }\nclass A { int f() { return 1; } }\n", "Main.java"), fnRow{"A", "f", 1})
}

func TestJavaUnparsableSourceIsAnError(t *testing.T) {
	if fns, err := JavaFunctions("class A {", "A.java", "/proj"); err == nil || fns != nil {
		t.Fatalf("JavaFunctions on broken input = %v, %v; want an error", fns, err)
	}
}

func TestJavaIsARegisteredReader(t *testing.T) {
	fns, err := FunctionsInFile("java", javaScoreSource, "Sample.java", "/proj")
	if err != nil || len(fns) != 1 || fns[0].Name != "score" {
		t.Fatalf("FunctionsInFile(java) = %v, %v", fns, err)
	}
}

// upstreamJavaScript prints upstream java.functions_in_source for each
// path on stdin as one JSON array per line.
const upstreamJavaScript = `
import json, sys
from pathlib import Path
from crapper.languages.java import functions_in_source
for line in sys.stdin:
    path = line.rstrip("\n")
    src = Path(path).read_text(encoding="utf-8", errors="replace")
    fns = functions_in_source(src, path)
    print(json.dumps([[f.namespace, f.name, f.complexity, f.start_line, f.end_line, f.jacoco_class] for f in fns]))
`

// TestJavaReaderMatchesUpstream runs upstream crapper's Java reader (its
// venv) over testdata/java, plus any directories listed in
// CODEREFINERY_JAVA_CORPUS (colon-separated), and compares every entry: name,
// namespace, complexity, start/end line and JaCoCo class.
func TestJavaReaderMatchesUpstream(t *testing.T) {
	cwd, _ := os.Getwd()
	root, err := treediff.FindRoot(cwd)
	if err != nil {
		t.Skip("upstream venv not found:", err)
	}
	python := treediff.DefaultConfig(root).Python
	if _, err := os.Stat(python); err != nil {
		t.Skip("upstream venv not found")
	}
	dirs := []string{filepath.Join(root, "testdata", "java")}
	if extra := os.Getenv("CODEREFINERY_JAVA_CORPUS"); extra != "" {
		dirs = append(dirs, strings.Split(extra, ":")...)
	}
	files, err := treediff.Collect(dirs, "java")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(python, "-I", "-c", upstreamJavaScript)
	cmd.Stdin = strings.NewReader(strings.Join(files, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("upstream reader: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	if len(lines) != len(files) {
		t.Fatalf("upstream printed %d lines for %d files", len(lines), len(files))
	}
	entries := 0
	for i, path := range files {
		text, err := source.Read(path)
		if err != nil {
			t.Fatal(err)
		}
		fns, err := JavaFunctions(text, path, root)
		if err != nil {
			t.Errorf("%s: %v", path, err)
			continue
		}
		got, err := json.Marshal(javaTuples(fns))
		if err != nil {
			t.Fatal(err)
		}
		var want []any
		if err := json.Unmarshal([]byte(lines[i]), &want); err != nil {
			t.Fatal(err)
		}
		wantJSON, _ := json.Marshal(want)
		if string(got) != string(wantJSON) {
			t.Errorf("%s:\n got  %s\n want %s", path, got, wantJSON)
		}
		entries += len(fns)
	}
	if entries < 50 {
		t.Fatalf("only %d entries compared; corpus too small", entries)
	}
}

func javaTuples(fns []model.Function) [][]any {
	out := [][]any{}
	for _, f := range fns {
		out = append(out, []any{f.Namespace, f.Name, f.Complexity, f.StartLine, f.EndLine, f.JacocoClass})
	}
	return out
}
