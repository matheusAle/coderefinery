package footprint

import (
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// goWork is a go.work repo of two modules and a nested one under testdata
// (never listed); svc's test calls lib directly.
func goWork(t *testing.T) string {
	t.Helper()
	root := discover.Resolve(t.TempDir())
	put := func(rel, text string) { testutil.WriteFile(t, filepath.Join(root, filepath.FromSlash(rel)), text) }
	put("go.work", "go 1.22\n\nuse (\n\t./lib\n\t./svc\n)\n")
	put("lib/go.mod", "module example.com/mono/lib\n\ngo 1.22\n")
	put("lib/lib.go", "package lib\n\nfunc ToCents(n float64) int {\n\treturn int(n * 100)\n}\n")
	put("lib/inner/inner.go", "package inner\n\nfunc Deep() int {\n\treturn 1\n}\n")
	put("svc/go.mod", "module example.com/mono/svc\n\ngo 1.22\n\nrequire example.com/mono/lib v0.0.0\n")
	put("svc/price.go", "package svc\n\nfunc Price() float64 {\n\treturn 1\n}\n")
	put("svc/price_test.go", "package svc\n\nimport (\n\t\"testing\"\n\n\t\"example.com/mono/lib\"\n)\n\nfunc TestCents(t *testing.T) {\n\t_ = lib.ToCents(Price())\n}\n")
	put("svc/testdata/x/go.mod", "module example.com/ignored\n")
	return root
}

func TestGoModulesListsEveryGoModBelowTheRootButNotTestData(t *testing.T) {
	root := goWork(t)
	got := GoModules(root)
	want := []GoModule{{Path: "example.com/mono/lib", Rel: "lib"}, {Path: "example.com/mono/svc", Rel: "svc"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("modules = %+v, want %+v", got, want)
	}
}

func TestGoWorldMapsProfileKeysAndDirsThroughTheModulePaths(t *testing.T) {
	root := goWork(t)
	w := newGoWorld(root)
	for key, want := range map[string]string{
		"example.com/mono/lib/lib.go":         "lib/lib.go",
		"example.com/mono/lib/inner/inner.go": "lib/inner/inner.go",
		"example.com/mono/svc/price.go":       "svc/price.go",
	} {
		if got, ok := w.file(key); !ok || got != want {
			t.Errorf("file(%q) = %q, %v; want %q", key, got, ok, want)
		}
	}
	if got, ok := w.file("example.com/other/x.go"); ok {
		t.Errorf("a key of no module of the repo maps to %q", got)
	}
	if got := w.importPath(filepath.Join(root, "lib", "inner")); got != "example.com/mono/lib/inner" {
		t.Errorf("importPath = %q", got)
	}
	if got := w.packageDir("example.com/mono/lib/inner"); got != filepath.Join(root, "lib", "inner") {
		t.Errorf("packageDir = %q", got)
	}
	if got := w.packageDir("example.com/elsewhere"); got != "" {
		t.Errorf("packageDir outside = %q", got)
	}
}

func TestTargetsResolveGoImportsAcrossModules(t *testing.T) {
	root := goWork(t)
	svc, err := newGoModule(root, filepath.Join(root, "svc"))
	if err != nil {
		t.Fatal(err)
	}
	targets := newGoTargets(newIndex(root), newGoWorld(root)).of(svc.dir, "TestCents")
	sort.Slice(targets, func(i, j int) bool { return targets[i].File < targets[j].File })
	want := []Target{{File: "lib/lib.go", Line: 3, Name: "ToCents"}, {File: "svc/price.go", Line: 3, Name: "Price"}}
	if !reflect.DeepEqual(targets, want) {
		t.Fatalf("targets = %+v, want %+v", targets, want)
	}
}

func TestGoProfileUniverseKeepsTheFilesOfEveryModule(t *testing.T) {
	root := goWork(t)
	profile := testutil.WriteFile(t, filepath.Join(root, "cover.out"), "mode: count\n"+
		"example.com/mono/lib/lib.go:3.30,5.2 1 2\n"+
		"example.com/mono/svc/price.go:3.20,5.2 1 0\n"+
		"example.com/mono/svc/price_test.go:9.1,10.2 1 1\n"+
		"example.com/ignored/y.go:1.1,2.2 1 1\n")
	files, ran, err := GoCoverage(root, filepath.Join(root, "svc"), profile)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for f := range files {
		names = append(names, f)
	}
	sort.Strings(names)
	if want := []string{"lib/lib.go", "svc/price.go"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("files = %v, want %v", names, want)
	}
	if got := ran["lib/lib.go"].Lines; !reflect.DeepEqual(got, []int{3, 4, 5}) {
		t.Errorf("lib's ToCents ran on lines %v", got)
	}
	if r := ran["svc/price.go"]; r != nil && len(r.Lines) != 0 {
		t.Errorf("svc's Price never ran: %v", r.Lines)
	}
}
