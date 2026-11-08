package measure

import (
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
	if got, want := strings.Join(r.plan.Steps[0].Argv, " "), "go test -json -count=1 -covermode=count -coverprofile="; !strings.HasPrefix(got, want) || !strings.HasSuffix(got, " ./...") {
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
