package measure

import (
	"reflect"
	"testing"

	"github.com/matheusAle/coderefinery/internal/runner"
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
