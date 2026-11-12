package measure

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/runner"
	"github.com/matheusAle/coderefinery/internal/store"
)

// wrapStep is the first step of inv's family plan, built without the
// generic Check (the program need not exist): the wrapped command and its
// env.
func wrapStep(t testing.TB, inv runner.Invocation, level Level, sel runner.Selection) (argv, env []string) {
	t.Helper()
	p := buildFamily(inv, level, sel)
	if p.Hint != "" {
		t.Fatalf("%s: %s", strings.Join(inv.Argv, " "), p.Hint)
	}
	return p.Steps[0].Argv, p.Steps[0].Env
}

// familyRun is a family plan run natively: Prepare, the steps, Collect
// and the readers, as measure runs it (execute).
type familyRun struct {
	inv  runner.Invocation
	plan *Plan
	out  outcome
	log  string
}

// runFamily builds inv's family plan at level, narrowed to sel, and runs
// it with measure's own runner; the footprints are read by the caller
// (plan.Footprints).
func runFamily(t *testing.T, inv runner.Invocation, level Level, sel runner.Selection) familyRun {
	t.Helper()
	p := familyPlan(inv, level, sel)
	if p.Hint != "" {
		t.Fatalf("%s: %s", strings.Join(inv.Argv, " "), p.Hint)
	}
	if p.Prepare != nil {
		if err := p.Prepare(); err != nil {
			t.Fatalf("prepare: %v", err)
		}
	}
	var log strings.Builder
	env := callEnv(inv, level)
	o := execute(env, p, 1, &log, io.Discard, false)
	return familyRun{inv: inv, plan: p, out: o, log: log.String()}
}

// footprints reads the run's per-test footprints.
func (r familyRun) footprints(t *testing.T) *footprint.Doc {
	t.Helper()
	if r.plan.Footprints == nil {
		t.Fatal("the plan has no footprint reader")
	}
	doc, err := r.plan.Footprints()
	if err != nil {
		t.Fatalf("footprints: %v\n%s", err, r.log)
	}
	return doc
}

// The env contract of design-monorepo §5.4: an unrecognised command runs as
// given (no shell), its assignments and the contract's variables in its
// env; the coverage dir only with coverage, the selection one id per line.
func TestUnrecognisedCommandGetsTheEnvContract(t *testing.T) {
	argv := []string{"CI=1", "npm", "run", "e2e"}
	r, ok := runner.Recognise(argv)
	eq(t, "recognition: opaque, the assignment stripped", []any{r, ok}, []any{runner.Runner{Name: runner.Opaque, Lang: runner.Opaque, Prefix: "CI=1"}, false})
	raw := "/repo/.coderefinery/work/raw/command/apps__web/e2e"
	inv := runner.Invocation{Runner: r, Argv: argv, Root: "/repo", Dir: "/repo/apps/web", Results: raw + "/results", CoverageDir: raw + "/coverage"}

	p := buildFamily(inv, Level{Coverage: true}, runner.Selection{})
	eq(t, "one step: the command as given, without a shell", []any{len(p.Steps), p.Steps[0].Argv, p.Steps[0].Shell},
		[]any{1, []string{"npm", "run", "e2e"}, ""})
	eq(t, "env: the assignment, results and coverage dir", p.Steps[0].Env, []string{"CI=1",
		"CODEREFINERY_RESULTS=" + raw + "/results", "CODEREFINERY_COVERAGE_DIR=" + raw + "/coverage"})
	eq(t, "what it reads back", []any{p.Tool, p.Results, p.Coverage != nil, p.Footprints == nil}, []any{"", raw + "/results", true, true})

	_, env := wrapStep(t, inv, Level{}, runner.Selection{Tests: []string{"e2e/a.spec.ts::logs in", "e2e/b.spec.ts::pays"}})
	eq(t, "no coverage dir without coverage; the selection one id per line", env, []string{"CI=1",
		"CODEREFINERY_RESULTS=" + raw + "/results", "CODEREFINERY_TESTS=e2e/a.spec.ts::logs in\ne2e/b.spec.ts::pays"})
	eq(t, "the caller's argv is not modified", inv.Argv, []string{"CI=1", "npm", "run", "e2e"})
	p = buildFamily(inv, Level{Coverage: true, PerTest: true}, runner.Selection{})
	eq(t, "per-test: level 0 data, said", p.Note, "an opaque command has no per-test footprints: level 0 data only")
}

// Building a plan never writes a file: every generated file waits for
// Prepare (design-monorepo §13.6).
func TestBuildingAFamilyPlanWritesNothing(t *testing.T) {
	root := t.TempDir()
	testutilWrite(t, filepath.Join(root, "deps.edn"), `{:aliases {:test {:extra-deps {lambdaisland/kaocha-junit-xml {} lambdaisland/kaocha-cloverage {}}}}}`)
	for _, command := range []string{"go test ./...", "python -m pytest", "npx vitest run", "npx jest", "node --test",
		"bin/kaocha", "cargo nextest run", "make test"} {
		argv := strings.Fields(command)
		r, _ := runner.Recognise(argv)
		raw := filepath.Join(root, ".coderefinery", "work", "raw", r.Lang, "test")
		inv := runner.Invocation{Runner: r, Argv: argv, Root: root, Dir: root, Results: filepath.Join(raw, "results"),
			CoverageDir: filepath.Join(raw, "coverage")}
		buildFamily(inv, Level{Coverage: true, PerTest: true}, runner.Selection{Tests: []string{"a_test.go::TestA", "tests/test_a.py::test_a"}})
		if _, err := os.Stat(filepath.Join(root, ".coderefinery")); !os.IsNotExist(err) {
			t.Fatalf("%s: building its plan wrote under .coderefinery (%v)", command, err)
		}
	}
}

// The generic Check: a command whose program is not found cannot run, and
// says so in one line.
func TestFamilyPlanChecksTheProgram(t *testing.T) {
	root := t.TempDir()
	inv := runner.Invocation{Argv: []string{"CI=1", "no-such-runner-xyz", "test"}, Root: root, Dir: root,
		Results: filepath.Join(root, "results"), CoverageDir: filepath.Join(root, "coverage")}
	inv.Runner, _ = runner.Recognise(inv.Argv)
	p := familyPlan(inv, Level{}, runner.Selection{})
	eq(t, "hint", p.Hint, "no-such-runner-xyz is not installed or not on PATH: install it, or check the command after --")
	inv.Argv = []string{"./scripts/test.sh"}
	eq(t, "a path is looked up in the project dir", familyPlan(inv, Level{}, runner.Selection{}).Hint,
		"./scripts/test.sh is not found in the project dir: check the command after --")
	inv.Argv = []string{"A=1"}
	eq(t, "only assignments", familyPlan(inv, Level{}, runner.Selection{}).Hint,
		"the command after -- is only assignments: name the test command")
	testutilWrite(t, filepath.Join(root, "scripts", "test.sh"), "#!/bin/sh\n")
	inv.Argv = []string{"./scripts/test.sh"}
	eq(t, "found: no hint", familyPlan(inv, Level{}, runner.Selection{}).Hint, "")
}

// The raw dir of a call is frozen per (language, project, suite)
// (design-monorepo §13.6).
func TestCallRawDirIsPerLanguageProjectAndSuite(t *testing.T) {
	eq(t, "nested project", callRaw("/r", "typescript", "apps/web", "dom"), filepath.Join("/r", store.DirName, store.WorkDirName, "raw", "typescript", "apps__web", "dom"))
	eq(t, "the root", callRaw("/r", "go", ".", "test"), filepath.Join("/r", store.DirName, store.WorkDirName, "raw", "go", "test"))
	inv := callInvocation("/r", &Call{Project: "apps/web", Suite: "dom", Command: []string{"npx", "vitest", "run", "--project", "dom"}})
	eq(t, "the invocation", []string{inv.Runner.Name, inv.Dir, inv.Results, inv.CoverageDir}, []string{"vitest", "/r/apps/web",
		callRaw("/r", "typescript", "apps/web", "dom") + "/results", callRaw("/r", "typescript", "apps/web", "dom") + "/coverage"})
}

func testutilWrite(t testing.TB, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o777); err != nil {
		t.Fatal(err)
	}
}
