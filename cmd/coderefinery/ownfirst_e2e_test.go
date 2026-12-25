package main

// End to end: mutants.attribution own-project-first (design-monorepo
// §9.2) on fixtures/monorepo-go: a dependent's call keeps the kills the
// baseline shows the owner's suite making on unchanged functions.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

// §9.2 own-project-first: main's lib unit kills Round2's mutants; svc's
// call (whose suite runs Round2 through Price) keeps those kills instead
// of re-running them, while ToCents, which lib's suite never kills, runs.
// Once Round2 changes, its sites run again. svc's call mutates lib's sites
// at all only under --mutants-scope covered (§13.12).
func TestOwnProjectFirstSkipsUnchangedSitesTheOwnerKills(t *testing.T) {
	if testing.Short() {
		t.Skip("runs mutants")
	}
	needTools(t, "go")
	root := copyFixture(t, "monorepo-go")
	gitRoot(t, root)
	testutil.Git(t, root, "branch", "-M", "main")
	callOK(t, root, append([]string{"--mutants"}, libUnit...)...)
	callOK(t, root, svcUnit...)
	testutil.Git(t, root, "checkout", "-q", "-b", "feature")
	editLine(t, root, "svc/price.go", 1, "package svc // prices")
	commitAll(t, root, "touch svc")
	ownFirst := []string{"--set", "mutants.attribution=own-project-first", "--mutants-scope", "covered"}
	svc := append(append(append([]string{}, ownFirst...), "--base", "main", "--mutants"), svcUnit...)

	m := callOK(t, root, svc...)
	rows := svcMutants(t, root)
	eqCall(t, "Round2's sites: lib's kills kept, not re-run", rows["Round2"], []string{"killed carried by lib unit"})
	eqCall(t, "ToCents' sites, which lib never kills: run by svc", rows["ToCents"], []string{"killed ran by svc unit"})
	note := ""
	for _, mod := range m.doc.Sections.Modules {
		for _, l := range mod.Layers {
			if l.Layer == "mutants" {
				note = l.Note
			}
		}
	}
	if !strings.Contains(note, "own-project-first: ") || !strings.Contains(note, " site(s) other projects' own suites kill in the baseline kept their outcome, not re-run") {
		t.Fatalf("the saving is not reported: %q", note)
	}

	editLine(t, root, "lib/lib.go", 16, "\treturn math.Round(n*100) / 100 // two decimals")
	commitAll(t, root, "edit Round2")
	callOK(t, root, svc...)
	eqCall(t, "a changed Round2 runs again", svcMutants(t, root)["Round2"], []string{"killed ran by svc unit"})
}

// svcMutants is, per lib function, the distinct "<outcome> <carried|ran>
// by <killers' suite>" of svc unit's mutants rows in the working tree's
// snapshot.
func svcMutants(t *testing.T, root string) map[string][]string {
	t.Helper()
	code, stdout, stderr := runCapture([]string{"export", "--root", root, "--json", "-"}, "v0.0.0-test")
	if code != 0 {
		t.Fatalf("export: %s", stderr)
	}
	var doc struct {
		Sections struct {
			Runs []struct {
				ID            int64
				Module, Suite string
				Layer         string
			} `json:"runs"`
			Layers struct {
				Mutants []struct {
					Run      int64    `json:"run"`
					File     string   `json:"file"`
					Form     string   `json:"form"`
					Outcome  string   `json:"outcome"`
					Carried  bool     `json:"carried"`
					KilledBy []string `json:"killed_by"`
				} `json:"mutants"`
			} `json:"layers"`
		} `json:"sections"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatal(err)
	}
	var run int64
	for _, r := range doc.Sections.Runs {
		if r.Module == "svc" && r.Suite == "unit" && r.Layer == "mutants" {
			run = r.ID
		}
	}
	out := map[string][]string{}
	for _, mu := range doc.Sections.Layers.Mutants {
		if mu.Run != run || mu.File != "lib/lib.go" {
			continue
		}
		how, by := "ran", "-"
		if mu.Carried {
			how = "carried"
		}
		if len(mu.KilledBy) > 0 {
			by = "svc unit"
			if strings.HasPrefix(mu.KilledBy[0], "example.com/mono/lib::") {
				by = "lib unit"
			}
		}
		fn := mu.Form[strings.LastIndex(mu.Form, "/")+1:]
		row := mu.Outcome + " " + how + " by " + by
		if !slices.Contains(out[fn], row) {
			out[fn] = append(out[fn], row)
		}
	}
	return out
}
