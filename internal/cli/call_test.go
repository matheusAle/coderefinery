package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/config"
	"github.com/matheusAle/coderefinery/internal/measure"
	"github.com/matheusAle/coderefinery/internal/report"
	"github.com/matheusAle/coderefinery/internal/testutil"
)

// --gate is bare or takes KEY=VALUE (attached or as the next argument),
// repeatable; a next argument without "=" is a positional.
func TestParseGateIsAnOptionalList(t *testing.T) {
	p, err := parse(strings.Fields("measure --suite unit --gate --gate coverage.min=80 src --gate=crap.max=3 --gate lib -- go test ./..."))
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "gate values in order, bare ones empty", p.lists["gate"], []string{"", "coverage.min=80", "crap.max=3", ""})
	eq(t, "positionals", p.pos, []string{"src", "lib"})
	eq(t, "the command after --", p.argv, []string{"go", "test", "./..."})
	eq(t, "the suite", p.flags["suite"], "unit")
}

// The flags of a (project, suite) call parse into measure.Call.
func TestMeasureFlagsParseIntoTheCall(t *testing.T) {
	p, err := parse(strings.Fields("measure --project apps/web --suite dom --kind unit --base main --affected " +
		"--gate --gate coverage.min=80 --gate=projects.apps/web.mutation.min=70 --record --per-test src -- pnpm exec vitest run --project dom"))
	if err != nil {
		t.Fatal(err)
	}
	opts, err := measureOptions(&Context{Globals: Globals{Root: "/repo"}, Config: config.Default(), Flags: p.flags, Lists: p.lists,
		Positionals: p.pos, Command: p.argv})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "the call", *opts.Call, measure.Call{Project: "apps/web", Suite: "dom", Kind: "unit",
		Command: []string{"pnpm", "exec", "vitest", "run", "--project", "dom"}, Base: "main", Affected: true,
		Gate: &measure.Gate{Overrides: []string{"coverage.min=80", "projects.apps/web.mutation.min=70"}}, Record: true})
	eq(t, "--base moved into the call", opts.Base, "")
	eq(t, "level flags and positionals stay options", []any{opts.PerTest, opts.Positionals}, []any{true, []string{"src"}})

	p, err = parse(strings.Fields("measure --suite test -- go test ./..."))
	if err != nil {
		t.Fatal(err)
	}
	opts, err = measureOptions(&Context{Globals: Globals{Root: "/repo"}, Config: config.Default(), Flags: p.flags, Lists: p.lists, Command: p.argv})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "defaults: project ., no gate", *opts.Call, measure.Call{Project: ".", Suite: "test", Command: []string{"go", "test", "./..."}})
}

// design-monorepo §4.3, one line per mistake, exit 1; a valid call asking
// for --affected or --gate is "not implemented yet (P5/P6)", also exit 1.
func TestMeasureCallValidation(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "apps", "web"), 0o777); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, filepath.Join(root, "apps", "web", "price.js"), "export const price = (n) => n\n")
	guidance := measure.NeedsCall
	cases := []struct{ args, want string }{
		{"measure --project apps/web", "--project needs --suite: " + guidance},
		{"measure --kind unit", "--kind needs --suite: " + guidance},
		{"measure --affected --base main", "--affected needs --suite: " + guidance},
		{"measure --gate", "--gate needs --suite: " + guidance},
		{"measure --record", "--record needs --suite: " + guidance},
		{"measure -- npm test", "a command after -- needs --suite: " + guidance},
		{"measure --suite unit", guidance},
		{"measure --suite unit --", guidance},
		{"measure --suite Unit -- go test ./...", `--suite "Unit" is not a suite name: [a-z0-9][a-z0-9_.-]*`},
		{"measure --suite= -- go test ./...", `--suite "" is not a suite name`},
		{"measure --suite unit --project apps/api -- go test ./...", `--project "apps/api" is not a dir under the root`},
		{"measure --suite unit --project ../x -- go test ./...", `--project "../x" is not a dir under the root`},
		{"measure --suite unit --project apps/web/price.js -- go test ./...", `--project "apps/web/price.js" is not a dir under the root`},
		{"measure --suite unit --project ./apps/web/ --gate -- go test ./...", "measure --gate: not implemented yet (P5/P6)"},
		{"measure --suite unit --kind smoke -- go test ./...", `--kind needs unit, integration or e2e, got "smoke"`},
		{"measure --suite unit --affected -- go test ./...", "--affected needs --base REF"},
		{"measure --suite e2e --kind e2e --mutants -- npx playwright test", "--kind e2e is never mutated: drop --mutants (and --lines)"},
		{"measure --suite e2e --kind e2e --lines 3 -- npx playwright test", "--kind e2e is never mutated"},
		{"measure --suite unit --gate coverage.minimum=1 -- go test ./...", "--gate coverage.minimum=1: unknown key gates.coverage.minimum"},
		{"measure --suite unit --gate coverage.min=120 -- go test ./...", "--gate: gates.coverage.min must be a percentage in [0, 100]"},
		{"measure --suite unit --test-command true -- go test ./...", "--test-command does not combine with --suite: the command after -- replaces it"},
		{"measure --suite unit --changed -- go test ./...", "--changed does not combine with --suite: use --base HEAD --affected"},
		{"measure --project apps/web --suite dom --kind unit --gate coverage.min=80 --record -- pnpm exec vitest run --project dom",
			"measure --gate: not implemented yet (P5/P6)"},
		{"measure --suite e2e --kind e2e --base main --affected -- npm run e2e", "measure --affected: not implemented yet (P5/P6)"},
		{"measure --suite unit --base main --affected --gate -- go test ./...", "measure --affected and --gate: not implemented yet (P5/P6)"},
	}
	for _, c := range cases {
		code, stdout, stderr := mainIn(t, root, strings.Fields(c.args)...)
		if code != report.ExitError || stdout != "" || !strings.HasPrefix(stderr, "coderefinery: "+c.want) {
			t.Errorf("%s:\n got %d %q\nwant 1 %q", c.args, code, stderr, "coderefinery: "+c.want)
		}
	}

	for _, args := range []string{"measure", "measure --plan", "measure --per-test --mutants src", "measure --base main"} {
		code, stdout, stderr := mainIn(t, root, strings.Fields(args)...)
		if code != report.ExitError || stdout != "" || stderr != "coderefinery: "+guidance+"\nRun \"coderefinery measure --help\" for its flags.\n" {
			t.Errorf("%s without --suite: %d %q", args, code, stderr)
		}
	}
}
