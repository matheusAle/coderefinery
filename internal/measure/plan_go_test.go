package measure

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// E2 (monorepo audit): -coverpkg was added only with --per-test, so plain
// measure and --per-test stored different coverage for a module of several
// packages. In go-footprints only quote's tests reach pricing's
// "return 5" (a cart under 100 pays shipping): level 0 must cover it too.
func TestGoLevelZeroCoversOtherPackagesOfTheModule(t *testing.T) {
	requireTools(t, "go")
	root := discoverTemp(t)
	copyProject(t, fixturePath(t, "go-footprints"), root)
	plain := runGoCall(t, root, ".", "go test ./...", runner.Level{Coverage: true})
	if !plain.hit(t, "pricing/pricing.go", "return 5") {
		t.Fatalf("pricing.go's shipping line, tested from quote, is not hit at level 0\n%s", plain.log)
	}
	// smoke: --per-test stores the same hit lines
	perTest := runGoCall(t, root, ".", "go test ./...", runner.Level{Coverage: true, PerTest: true})
	if got, want := perTest.ran["pricing/pricing.go"], plain.ran["pricing/pricing.go"]; got == nil || !reflect.DeepEqual(got.Lines, want.Lines) {
		t.Errorf("per-test hit lines %v, level 0 %v", got, want)
	}
}

func containsInt(list []int, n int) bool {
	for _, x := range list {
		if x == n {
			return true
		}
	}
	return false
}

func TestGoCoverPackagesNamesTheModulesTheCallBuildsFromTheTree(t *testing.T) {
	put := func(root, rel, text string) {
		testutil.WriteFile(t, filepath.Join(root, filepath.FromSlash(rel)), text)
	}
	mod := func(root, rel, path, extra string) {
		put(root, rel+"/go.mod", "module "+path+"\n\ngo 1.22\n"+extra)
	}
	t.Run("go.work: a call from svc names lib by module path", func(t *testing.T) {
		root := t.TempDir()
		put(root, "go.work", "go 1.22\n\nuse (\n\t./lib // core\n\t./svc\n)\n")
		mod(root, "lib", "example.com/mono/lib", "")
		mod(root, "svc", "example.com/mono/svc", "")
		eq(t, "from svc", goCoverPackages(root, filepath.Join(root, "svc")), []string{"./...", "example.com/mono/lib/..."})
		eq(t, "from lib", goCoverPackages(root, filepath.Join(root, "lib")), []string{"./...", "example.com/mono/svc/..."})
		eq(t, "from the go.work dir: every module", goCoverPackages(root, root), []string{"./...", "example.com/mono/lib/...", "example.com/mono/svc/..."})
	})
	t.Run("a local replace is the working tree; a versioned one is not", func(t *testing.T) {
		root := t.TempDir()
		mod(root, "app", "example.com/app", "replace example.com/core => ../core\nreplace example.com/cached => example.com/fork v1.0.0\n")
		mod(root, "core", "example.com/core", "")
		mod(root, "cached", "example.com/cached", "")
		eq(t, "app", goCoverPackages(root, filepath.Join(root, "app")), []string{"./...", "example.com/core/..."})
	})
	t.Run("a lone module, or no go.mod at all, is ./...", func(t *testing.T) {
		root := t.TempDir()
		mod(root, "a", "example.com/a", "")
		mod(root, "b", "example.com/b", "")
		eq(t, "no workspace", goCoverPackages(root, filepath.Join(root, "a")), []string{"./..."})
		eq(t, "no go.mod", goCoverPackages(root, root), []string{"./..."})
	})
}
