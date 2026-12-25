package measure

import (
	"bytes"
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// --mutants --plan lists the sites by file and function (the lister is
// internal/mutate's, wired by cmd/coderefinery), restricted to --lines,
// and runs nothing.
func TestMutantsPlanListsSitesPerFileAndFunction(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, filepath.Join(root, "app", "calc.py"), "x\n")
	testutil.WriteFile(t, filepath.Join(root, "app", "util.py"), "y\n")
	var asked []string
	var noReact bool
	lister := func(_ string, paths []string, nr bool) ([]PlannedSite, error) {
		asked, noReact = paths, nr
		return []PlannedSite{
			{File: "app/calc.py", Function: "app.calc/add", Line: 2, Op: "comparison", Original: ">", Replacement: ">=", Mutation: "> -> >="},
			{File: "app/calc.py", Function: "app.calc/add", Line: 3, Op: "constant", Original: "0", Replacement: "1", Mutation: "0 -> 1"},
			{File: "app/calc.py", Function: "app.calc/sub", Line: 7, Op: "arithmetic", Original: "-", Replacement: "+", Mutation: "- -> +"},
			{File: "app/util.py", Function: "app.util/f", Line: 2, Op: "boolean", Original: "True", Replacement: "False", Mutation: "True -> False"},
		}, nil
	}
	cfg, never := config.Default(), shCall("exit 9") // never runs
	rep, err := Run(context.Background(), Options{Root: root, Config: cfg, Call: never, Mutants: MutantsChanged, PlanOnly: true, Sites: lister,
		Repeat: 1, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(asked, []string{"app/calc.py", "app/util.py"}) || noReact {
		t.Fatalf("lister asked %v noReact %v", asked, noReact)
	}
	sp := rep.Modules[0].Mutants
	type fn struct {
		file, function string
		lines          []int
	}
	var got []fn
	for _, f := range sp.Files {
		for _, g := range f.Functions {
			var lines []int
			for _, s := range g.Sites {
				lines = append(lines, s.Line)
			}
			got = append(got, fn{f.File, g.Function, lines})
		}
	}
	want := []fn{{"app/calc.py", "app.calc/add", []int{2, 3}}, {"app/calc.py", "app.calc/sub", []int{7}}, {"app/util.py", "app.util/f", []int{2}}}
	if rep.Exit != 0 || sp.Sites != 4 || sp.Files[0].Sites != 3 || sp.Files[1].Sites != 1 || !reflect.DeepEqual(got, want) {
		t.Fatalf("sites %+v (exit %d)", sp, rep.Exit)
	}
	var out bytes.Buffer
	rep.WriteText(&out)
	text := out.String()
	for _, line := range []string{
		"  mutant sites: 4 in 2 files (coverage decides which run; --include-uncovered runs them all)\n",
		"    app/calc.py: 3 (app.calc/add 2, app.calc/sub 1)\n",
		"    app/util.py: 1 (app.util/f 1)\n",
	} {
		if !strings.Contains(text, line) {
			t.Errorf("text lacks %q:\n%s", line, text)
		}
	}
	if strings.Contains(text, "> -> >=") {
		t.Errorf("sites are listed only with --verbose:\n%s", text)
	}
	if discover.IsFile(store.DBPath(root)) {
		t.Error("--plan wrote a store")
	}
	// --verbose lists each site; --lines keeps only those lines
	rep, err = Run(context.Background(), Options{Root: root, Config: cfg, Call: never, Mutants: MutantsChanged, PlanOnly: true, Sites: lister,
		Lines: []int{2}, Verbose: true, Repeat: 1, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	rep.WriteText(&out)
	if sp := rep.Modules[0].Mutants; sp.Sites != 2 || !strings.Contains(out.String(), "      2  app.calc/add  comparison: > -> >=\n") ||
		!strings.Contains(out.String(), "      2  app.util/f  boolean: True -> False\n") || strings.Contains(out.String(), "0 -> 1") {
		t.Errorf("--lines 2 --verbose: %+v\n%s", sp, out.String())
	}
	// without --mutants no sites are listed
	if rep, _ = Run(context.Background(), Options{Root: root, Config: cfg, Call: never, PlanOnly: true, Sites: lister, Repeat: 1, Quiet: true}); rep.Modules[0].Mutants != nil {
		t.Errorf("plain --plan listed sites")
	}
}

// A call whose covered sites reach other projects gets a note naming those
// outside the project per project (the nearest manifest dir): under
// mutants.scope project the sites it skipped and the flag that includes
// them (docs/design-monorepo.md §13.12); under covered its sites and the
// positional that narrows it (§9.1).
func TestScopeNoteCountsTheSitesOutsideTheProjectInBothScopes(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"crates/cli/Cargo.toml", "crates/core/Cargo.toml", "crates/raw/Cargo.toml"} {
		testutil.WriteFile(t, filepath.Join(root, f), "[package]\n")
	}
	counts := map[string]int{"crates/cli/src/main.rs": 65, "crates/raw/src/lib.rs": 900, "crates/core/src/lib.rs": 600,
		"crates/core/src/deep/x.rs": 304, "shared/gen.rs": 2}
	var asked [][]string
	lister := func(_ string, paths []string, _ bool) ([]PlannedSite, error) {
		asked = append(asked, paths)
		var out []PlannedSite
		for _, p := range paths {
			for i := 0; i < counts[p]; i++ {
				out = append(out, PlannedSite{File: p, Line: i + 1})
			}
		}
		return out, nil
	}
	abs := func(paths ...string) []string {
		out := make([]string, len(paths))
		for i, p := range paths {
			out[i] = filepath.Join(root, p)
		}
		return out
	}
	own := abs("crates/cli/src/main.rs")
	others := abs("crates/raw/src/lib.rs", "crates/core/src/lib.rs", "crates/core/src/deep/x.rs", "shared/gen.rs")
	project := Options{Root: root, Config: config.Default(), Sites: lister}
	covered := project
	covered.MutantsScope = config.ScopeCovered

	got := scopeNote(project, "crates/cli", own, others)
	want := "mutants: 1,806 covered sites outside crates/cli skipped (crates/core 904, crates/raw 900, . 2): " +
		"pass --mutants-scope covered to mutate them too"
	if got != want {
		t.Errorf("project note\n got %q\nwant %q", got, want)
	}
	if !reflect.DeepEqual(asked, [][]string{{"crates/raw/src/lib.rs", "crates/core/src/lib.rs", "crates/core/src/deep/x.rs", "shared/gen.rs"}}) {
		t.Errorf("under project the lister is asked for the skipped files only, repo-relative: %q", asked)
	}
	asked = nil
	got = scopeNote(covered, "crates/cli", append(append([]string{}, own...), others...), nil)
	want = "mutants: 1,871 sites, 1,806 outside crates/cli (crates/core 904, crates/raw 900, . 2): " +
		"pass crates/cli to mutate this project's files only"
	if got != want {
		t.Errorf("covered note\n got %q\nwant %q", got, want)
	}
	if len(asked) != 1 || len(asked[0]) != 5 || asked[0][0] != "crates/cli/src/main.rs" {
		t.Errorf("under covered the lister is asked for every site file: %q", asked)
	}
	if got := scopeNote(project, "crates/cli", own, abs("shared/gen.rs")[:1]); !strings.HasPrefix(got, "mutants: 2 covered sites outside crates/cli skipped (. 2)") {
		t.Errorf("a small skip still names its project: %q", got)
	}
	if got := scopeNote(project, "crates/cli", nil, abs("crates/raw/src/lib.rs")); strings.Contains(got, "1,806") || !strings.Contains(got, "900 covered sites") {
		t.Errorf("the note counts what was skipped: %q", got)
	}
	// smoke: no note where there is nothing to narrow or widen
	perProject := Options{Root: root, Sites: lister, Config: config.Default()}
	perProject.Config.Mutants.Scope = config.ScopeCovered
	perProject.Config.Projects = map[string]config.Project{"crates/cli": {Mutants: config.ProjectMutants{Scope: config.ScopeProject}}}
	for name, got := range map[string]string{
		"the root project":              scopeNote(project, ".", own, others),
		"the root project, covered":     scopeNote(covered, ".", append(append([]string{}, own...), others...), nil),
		"nothing skipped":               scopeNote(project, "crates/cli", own, nil),
		"only the project's, covered":   scopeNote(covered, "crates/cli", own, nil),
		"paths already named":           scopeNote(Options{Root: root, Config: config.Default(), Sites: lister, Positionals: []string{"crates"}}, "crates/cli", own, others),
		"no site lister":                scopeNote(Options{Root: root, Config: config.Default()}, "crates/cli", own, others),
		"the project's key wins, so no": scopeNote(perProject, "crates/cli", own, nil),
	} {
		if got != "" {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := scopeNote(covered, "crates/c", own, nil); !strings.Contains(got, "65 outside crates/c (") {
		t.Errorf("crates/cli is not under crates/c: %q", got)
	}
}

func TestGroupedPutsACommaEveryThreeDigits(t *testing.T) {
	got := []string{grouped(0), grouped(999), grouped(1000), grouped(1869), grouped(1234567)}
	if want := []string{"0", "999", "1,000", "1,869", "1,234,567"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
