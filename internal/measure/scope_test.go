package measure

// mutants.scope (docs/design-monorepo.md §13.12): which files a call
// mutates, through Run with the mutate engine and the site lister faked.

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// scopeRepo is a repo of two projects, svc and lib (a pyproject.toml each),
// whose suites' coverage runs svc/app.py and lib/core.py, not lib/unrun.py.
func scopeRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, f := range []string{"svc/pyproject.toml", "lib/pyproject.toml"} {
		testutil.WriteFile(t, filepath.Join(root, f), "[project]\n")
	}
	for _, f := range []string{"svc/app.py", "lib/core.py", "lib/unrun.py"} {
		testutil.WriteFile(t, filepath.Join(root, f), "def f(x):\n    return x + 1\n")
	}
	return root
}

// scopeCall is project's opaque suite unit: one passing test, and lcov over
// the three files (absolute paths, so any project dir reads them alike).
func scopeCall(root, project string) *Call {
	lcov := ""
	for _, f := range []string{"svc/app.py", "lib/core.py", "lib/unrun.py"} {
		hit := 1
		if f == "lib/unrun.py" {
			hit = 0
		}
		lcov += fmt.Sprintf(`SF:%s\nDA:2,%d\nend_of_record\n`, filepath.Join(root, f), hit)
	}
	cmd := `printf '<testsuite><testcase classname="t" name="test_f" file="test_app.py"/></testsuite>' > "$CODEREFINERY_RESULTS"
printf '` + lcov + `' > "$CODEREFINERY_COVERAGE_DIR/lcov.info"`
	return &Call{Project: project, Suite: "unit", Command: []string{"sh", "-c", cmd}}
}

// oneSitePerFile is a SiteLister with one site per file.
func oneSitePerFile(_ string, paths []string, _ bool) ([]PlannedSite, error) {
	out := make([]PlannedSite, len(paths))
	for i, p := range paths {
		out[i] = PlannedSite{File: p, Function: "f", Line: 2, Op: "arithmetic", Original: "+", Replacement: "-", Mutation: "+ -> -"}
	}
	return out, nil
}

// scoped is what one --mutants call asked the mutate engine for.
type scoped struct {
	files []string // repo-relative
	scope string   // MutantsRequest.Scope
	notes []string
}

// mutateWith measures the call once (coverage), then runs --mutants=all with
// a fake engine, and returns what the engine was asked.
func mutateWith(t *testing.T, root string, opts Options) scoped {
	t.Helper()
	plain := opts
	plain.Mutants, plain.Positionals = "", nil
	if rep, err := Run(context.Background(), plain); err != nil || rep.Exit != 0 {
		t.Fatalf("measure: %v %+v", err, rep)
	}
	var got scoped
	opts.Mutants, opts.Sites = MutantsAll, oneSitePerFile
	opts.Mutator = func(_ context.Context, _ *store.Store, r MutantsRequest) (MutantsResult, error) {
		for _, f := range r.Files {
			got.files = append(got.files, f.Path)
		}
		got.scope = r.Scope
		return MutantsResult{Status: store.RunOK, Note: "faked"}, nil
	}
	rep, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	got.notes = rep.Notes
	return got
}

func scopeOptions(root, project string, cfg config.Config) Options {
	return Options{Root: root, Config: cfg, Call: scopeCall(root, project), Repeat: 1, Quiet: true}
}

// The default (project) mutates the call's own project's files only and
// says how many covered sites of other projects it skipped; covered also
// mutates every other project's file the coverage ran.
func TestMutantsScopeProjectLeavesOtherProjectsOutAndCoveredTakesThemIn(t *testing.T) {
	root := scopeRepo(t)
	got := mutateWith(t, root, scopeOptions(root, "svc", config.Default()))
	want := scoped{files: []string{"svc/app.py"}, scope: config.ScopeProject,
		notes: []string{"mutants: 1 covered site outside svc skipped (lib 1): pass --mutants-scope covered to mutate them too"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("project scope\n got %+v\nwant %+v", got, want)
	}

	covered := scopeOptions(root, "svc", config.Default())
	covered.MutantsScope = config.ScopeCovered
	got = mutateWith(t, root, covered)
	want = scoped{files: []string{"lib/core.py", "svc/app.py"}, scope: "",
		notes: []string{"mutants: 2 sites, 1 outside svc (lib 1): pass svc to mutate this project's files only"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("--mutants-scope covered\n got %+v\nwant %+v", got, want)
	}
	// smoke: the uncovered file of the other project is never mutated
	if strings.Contains(strings.Join(got.files, " "), "unrun") {
		t.Errorf("covered took an uncovered file in: %v", got.files)
	}
}

// projects.<dir>.mutants.scope beats mutants.scope both ways, and the flag
// beats both.
func TestMutantsScopeOfTheProjectBeatsTheTopLevelAndTheFlagBeatsBoth(t *testing.T) {
	root := scopeRepo(t)
	topProject := config.Default()
	topProject.Projects = map[string]config.Project{"svc": {Mutants: config.ProjectMutants{Scope: config.ScopeCovered}}}
	topCovered := config.Default()
	topCovered.Mutants.Scope = config.ScopeCovered
	topCovered.Projects = map[string]config.Project{"svc": {Mutants: config.ProjectMutants{Scope: config.ScopeProject}}}
	otherProject := config.Default()
	otherProject.Mutants.Scope = config.ScopeCovered
	otherProject.Projects = map[string]config.Project{"lib": {Mutants: config.ProjectMutants{Scope: config.ScopeProject}}}

	got := map[string][]string{}
	for name, cfg := range map[string]config.Config{"svc covered, top project": topProject, "svc project, top covered": topCovered,
		"lib project, top covered": otherProject} {
		got[name] = mutateWith(t, root, scopeOptions(root, "svc", cfg)).files
	}
	flag := scopeOptions(root, "svc", topProject)
	flag.MutantsScope = config.ScopeProject
	got["--mutants-scope project over svc covered"] = mutateWith(t, root, flag).files
	want := map[string][]string{
		"svc covered, top project":                 {"lib/core.py", "svc/app.py"},
		"svc project, top covered":                 {"svc/app.py"},
		"lib project, top covered":                 {"lib/core.py", "svc/app.py"},
		"--mutants-scope project over svc covered": {"svc/app.py"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("files\n got %v\nwant %v", got, want)
	}
}

// The root project's files are the whole repo: every file of the call's
// language, covered or not, whatever the scope, and no note.
func TestMutantsScopeOfTheRootProjectIsTheWholeRepo(t *testing.T) {
	root := scopeRepo(t)
	for _, scope := range []string{config.ScopeProject, config.ScopeCovered} {
		opts := scopeOptions(root, ".", config.Default())
		opts.MutantsScope = scope
		got := mutateWith(t, root, opts)
		if want := []string{"lib/core.py", "lib/unrun.py", "svc/app.py"}; !reflect.DeepEqual(got.files, want) || len(got.notes) != 0 {
			t.Errorf("%s: files %v notes %q, want %v and no note", scope, got.files, got.notes, want)
		}
	}
}

// A positional outside the project is honoured under project: an explicit
// path wins, and the call names its paths, so there is no note.
func TestMutantsScopeProjectHonoursAPathOutsideTheProject(t *testing.T) {
	root := scopeRepo(t)
	opts := scopeOptions(root, "svc", config.Default())
	opts.Positionals = []string{filepath.Join(root, "lib", "core.py")}
	got := mutateWith(t, root, opts)
	if want := (scoped{files: []string{"lib/core.py"}, scope: config.ScopeProject}); !reflect.DeepEqual(got, want) {
		t.Errorf("a path outside the project\n got %+v\nwant %+v", got, want)
	}
	// smoke: a path inside the project still narrows to it alone
	opts.Positionals = []string{filepath.Join(root, "svc")}
	if got := mutateWith(t, root, opts); !reflect.DeepEqual(got.files, []string{"svc/app.py"}) || len(got.notes) != 0 {
		t.Errorf("a path inside the project: %+v", got)
	}
}

// --mutants --plan prints the scope above the sites, with the covered sites
// of other projects project skips.
func TestMutantsPlanShowsTheScope(t *testing.T) {
	root := scopeRepo(t)
	plan := func(project, scope string, positionals ...string) (*SitesPlan, string) {
		t.Helper()
		opts := scopeOptions(root, project, config.Default())
		if rep, err := Run(context.Background(), opts); err != nil || rep.Exit != 0 { // the coverage the plan reads
			t.Fatalf("measure: %v %+v", err, rep)
		}
		opts.Mutants, opts.PlanOnly, opts.Sites, opts.MutantsScope, opts.Positionals = MutantsChanged, true, oneSitePerFile, scope, positionals
		rep, err := Run(context.Background(), opts)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		rep.WriteText(&out)
		return rep.Modules[0].Mutants, out.String()
	}
	cases := []struct {
		project, scope string
		positionals    []string
		plan           SitesPlan
		line           string
	}{
		{"svc", "", nil, SitesPlan{Sites: 1, Scope: "project", Project: "svc", Skipped: 1},
			"  mutant scope: project: svc's files; 1 covered site of other projects skipped (--mutants-scope covered mutates them)\n"},
		{"svc", config.ScopeCovered, nil, SitesPlan{Sites: 2, Scope: "covered", Project: "svc"},
			"  mutant scope: covered: svc's files and every other project's file its coverage ran\n"},
		{".", "", nil, SitesPlan{Sites: 3, Scope: "project", Project: "."},
			"  mutant scope: project: the whole repo (the root project)\n"},
		{"svc", "", []string{filepath.Join(root, "lib")}, SitesPlan{Sites: 1, Scope: "project", Project: "svc", Named: true},
			"  mutant scope: project: the paths named (one outside svc brings in the files under it its coverage ran)\n"},
	}
	for _, c := range cases {
		sp, text := plan(c.project, c.scope, c.positionals...)
		got := *sp
		got.Files = nil
		if !reflect.DeepEqual(got, c.plan) || !strings.Contains(text, c.line) {
			t.Errorf("%s %q %v: plan %+v, want %+v\n%s", c.project, c.scope, c.positionals, got, c.plan, text)
		}
		// smoke: the scope line comes before the sites line
		if i, k := strings.Index(text, "mutant scope:"), strings.Index(text, "mutant sites:"); i < 0 || k < i {
			t.Errorf("scope line missing or after the sites:\n%s", text)
		}
	}
}
