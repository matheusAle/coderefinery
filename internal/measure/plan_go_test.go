package measure

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestGoIsRegisteredWithGoMod(t *testing.T) {
	l, ok := Lookup("go")
	if !ok || !reflect.DeepEqual(l.Markers(), []string{"go.mod"}) {
		t.Fatalf("go plan: %v %v", ok, l)
	}
}

// Bug 6 of docs/design-cli.md §6: Go coverprofile keys are import paths
// (example.com/gotests/pricing/pricing.go). Attribution needed the opt-in
// --fix-go-coverage to map them to files; the plan maps them through
// go.mod's module path, here for a module two dirs below the repo root
// whose path mirrors none of its dirs.
func TestGoPlanMapsImportPathsToRepoFilesAndMeasuresEveryPackage(t *testing.T) {
	requireTools(t, "go")
	root := t.TempDir()
	copyProject(t, fixturePath(t, "go-tests"), filepath.Join(root, "services", "billing"))
	r := runPlan(t, golang{}, planEnv(root, "go", "services/billing", Level{Coverage: true}))
	if r.plan.Tool != "go" || !strings.HasPrefix(r.plan.Toolchain, "go version go1.") {
		t.Fatalf("plan %+v", r.plan)
	}
	if got, want := strings.Join(r.plan.Steps[0].Argv, " "), "go test -json -count=1 -covermode=count -coverpkg=./... -coverprofile="; !strings.HasPrefix(got, want) || !strings.HasSuffix(got, " ./...") {
		t.Errorf("step %q", got)
	}
	if want := []string{"services/billing/pricing/checkout.go", "services/billing/pricing/pricing.go"}; !reflect.DeepEqual(covKeys(r.cov), want) {
		t.Fatalf("coverage files %v, want %v\n%s", covKeys(r.cov), want, r.output)
	}
	f := r.cov.Files["services/billing/pricing/pricing.go"]
	if len(f.Hit) == 0 || len(f.Taken) == 0 || len(f.Units) < len(f.Taken) || f.Units[0].Kind != "block" || !strings.Contains(f.Units[0].ID, ".") {
		t.Fatalf("pricing.go coverage %+v", f)
	}
	if r.cov.Granularity != "block" {
		t.Errorf("granularity %q", r.cov.Granularity)
	}
	if ids := caseIDs(r.run); len(ids) == 0 || !strings.HasPrefix(ids[0], "example.com/gotests/pricing::Test") {
		t.Errorf("ids %q", ids)
	}
	if r.run.Cases[0].File == "" || !strings.HasPrefix(r.run.Cases[0].File, "services/billing/pricing/") {
		t.Errorf("test files are repo-relative: %+v", r.run.Cases[0])
	}
}

func TestGoPerTestSharesUnitIDsWithTheCoverageLayer(t *testing.T) {
	requireTools(t, "go")
	root := t.TempDir()
	copyProject(t, fixturePath(t, "go-footprints"), root)
	r := runPlan(t, golang{}, planEnv(root, "go", ".", Level{Coverage: true, PerTest: true}))
	if r.doc == nil || len(r.doc.Tests) == 0 {
		t.Fatalf("no footprints\n%s", r.output)
	}
	for path, f := range r.doc.Files {
		cf := r.cov.Files[path]
		if cf == nil || !reflect.DeepEqual(unitIDsOf(cf.Units), unitIDsOf(f.Units)) {
			t.Errorf("%s: coverage units %v, footprint units %v", path, cf, unitIDsOf(f.Units))
		}
	}
	for id := range r.doc.Tests {
		found := false
		for _, c := range r.run.Cases {
			found = found || c.ID == id
		}
		if !found {
			t.Errorf("footprint %q has no result", id)
		}
	}
}

func TestGoMutateNarrowsToTheSelectedTopLevelTests(t *testing.T) {
	m := goMutate()
	cmd := m.Command("/w", "", []string{"example.com/shop/quote::TestQuote/vip", "example.com/shop/pricing::TestPrice", "example.com/shop/quote::TestQuote/plain"})
	if got := strings.Join(cmd.Argv, " "); got != "go test -json -count=1 -run ^(TestPrice|TestQuote)$ example.com/shop/pricing example.com/shop/quote" {
		t.Errorf("narrowed %q", got)
	}
	if got := strings.Join(m.Command("/w", "", nil).Argv, " "); got != "go test -json -count=1 ./..." || !m.GoJSON || !m.Selects {
		t.Errorf("full %q", got)
	}
}

// E2 (monorepo audit): -coverpkg was added only with --per-test, so plain
// measure and --per-test stored different coverage for a module of several
// packages. In go-footprints only quote's tests reach pricing's
// "return 5" (a cart under 100 pays shipping): level 0 must cover it too.
func TestGoLevelZeroCoversOtherPackagesOfTheModule(t *testing.T) {
	requireTools(t, "go")
	root := t.TempDir()
	copyProject(t, fixturePath(t, "go-footprints"), root)
	src, err := os.ReadFile(filepath.Join(root, "pricing", "pricing.go"))
	if err != nil {
		t.Fatal(err)
	}
	shipping := 0
	for i, l := range strings.Split(string(src), "\n") {
		if strings.TrimSpace(l) == "return 5" {
			shipping = i + 1
		}
	}
	if shipping == 0 {
		t.Fatal("no `return 5` in pricing.go")
	}
	plain := runPlan(t, golang{}, planEnv(root, "go", ".", Level{Coverage: true}))
	if got := strings.Join(plain.plan.Steps[0].Argv, " "); !strings.Contains(got, "-coverpkg=./...") {
		t.Errorf("level 0 step %q has no -coverpkg", got)
	}
	f := plain.cov.Files["pricing/pricing.go"]
	if f == nil || !containsInt(f.Hit, shipping) {
		t.Fatalf("pricing.go hit lines %v do not include %d (shipping, tested from quote)\n%s", f, shipping, plain.output)
	}
	// smoke: --per-test stores the same hit lines
	perTest := runPlan(t, golang{}, planEnv(root, "go", ".", Level{Coverage: true, PerTest: true}))
	if g := perTest.cov.Files["pricing/pricing.go"]; g == nil || !reflect.DeepEqual(g.Hit, f.Hit) {
		t.Errorf("per-test hit lines %v, level 0 %v", g, f.Hit)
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
