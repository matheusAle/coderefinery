package measure

import (
	"bytes"
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/config"
	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/store"
	"github.com/matheusAle/coderefinery/internal/testutil"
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

// A call whose site files reach other projects (the files its coverage
// ran, §9.1) gets a note: the sites, those outside the project per
// project (the nearest manifest dir), and the positional that narrows it.
func TestScopeNoteCountsTheSitesOutsideTheProject(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"crates/cli/Cargo.toml", "crates/core/Cargo.toml", "crates/raw/Cargo.toml"} {
		testutil.WriteFile(t, filepath.Join(root, f), "[package]\n")
	}
	sites := func(file string, n int) []PlannedSite {
		out := make([]PlannedSite, n)
		for i := range out {
			out[i] = PlannedSite{File: file, Line: i + 1}
		}
		return out
	}
	var all []PlannedSite
	for _, s := range [][]PlannedSite{sites("crates/cli/src/main.rs", 65), sites("crates/raw/src/lib.rs", 900),
		sites("crates/core/src/lib.rs", 600), sites("crates/core/src/deep/x.rs", 304), sites("shared/gen.rs", 2)} {
		all = append(all, s...)
	}
	var asked []string
	opts := Options{Root: root, Sites: func(_ string, paths []string, _ bool) ([]PlannedSite, error) {
		asked = paths
		return all, nil
	}}
	files := []string{filepath.Join(root, "crates/cli/src/main.rs"), filepath.Join(root, "crates/raw/src/lib.rs"),
		filepath.Join(root, "crates/core/src/lib.rs"), filepath.Join(root, "crates/core/src/deep/x.rs"), filepath.Join(root, "shared/gen.rs")}
	want := "mutants: 1,871 sites, 1,806 outside crates/cli (crates/core 904, crates/raw 900, . 2): " +
		"pass crates/cli to mutate this project's files only"
	if got := scopeNote(opts, "crates/cli", files); got != want {
		t.Errorf("note\n got %q\nwant %q", got, want)
	}
	if !reflect.DeepEqual(asked, []string{"crates/cli/src/main.rs", "crates/raw/src/lib.rs", "crates/core/src/lib.rs",
		"crates/core/src/deep/x.rs", "shared/gen.rs"}) {
		t.Errorf("the lister is asked for the site files, repo-relative: %q", asked)
	}
	// smoke: no note where there is nothing to narrow
	for name, got := range map[string]string{
		"the root project":    scopeNote(opts, ".", files),
		"only the project's":  scopeNote(opts, "crates/cli", files[:1]),
		"paths already named": scopeNote(Options{Root: root, Sites: opts.Sites, Positionals: []string{"crates"}}, "crates/cli", files),
		"no site lister":      scopeNote(Options{Root: root}, "crates/cli", files),
	} {
		if got != "" {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := scopeNote(opts, "crates/c", files[:1]); !strings.Contains(got, "1,871 outside crates/c (") {
		t.Errorf("crates/cli is not under crates/c: %q", got)
	}
}

func TestGroupedPutsACommaEveryThreeDigits(t *testing.T) {
	got := []string{grouped(0), grouped(999), grouped(1000), grouped(1869), grouped(1234567)}
	if want := []string{"0", "999", "1,000", "1,869", "1,234,567"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
