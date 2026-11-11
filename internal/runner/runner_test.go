package runner

import (
	"reflect"
	"strings"
	"testing"
)

func eq[T any](t testing.TB, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s\n got %#v\nwant %#v", what, got, want)
	}
}

func recognise(t *testing.T, command string) (Runner, bool) {
	t.Helper()
	return Recognise(strings.Fields(command))
}

func TestRecognisesVitestBehindPnpmExec(t *testing.T) {
	r, ok := recognise(t, "pnpm exec vitest run --project dom")
	eq(t, "recognised", ok, true)
	eq(t, "runner", r, Runner{Name: "vitest", Lang: "typescript", Prefix: "pnpm exec"})
	eq(t, "as --plan prints it", r.String(), "vitest (behind pnpm exec)")
}

func TestRecognisesPytestBehindUvRun(t *testing.T) {
	r, ok := recognise(t, "uv run pytest -m integration")
	eq(t, "recognised", ok, true)
	eq(t, "runner", r, Runner{Name: "pytest", Lang: "python", Prefix: "uv run"})
	eq(t, "as --plan prints it", r.String(), "pytest (behind uv run)")
}

// Every runner and prefix of design-monorepo §5.1, and the commands it
// names as opaque.
func TestRecogniseTable(t *testing.T) {
	cases := []struct {
		command string
		want    Runner
		ok      bool
	}{
		{"vitest", Runner{Name: "vitest", Lang: "typescript"}, true},
		{"npx vitest run", Runner{Name: "vitest", Lang: "typescript", Prefix: "npx"}, true},
		{"bunx vitest run src/a.test.ts", Runner{Name: "vitest", Lang: "typescript", Prefix: "bunx"}, true},
		{"node_modules/.bin/vitest run", Runner{Name: "vitest", Lang: "typescript"}, true},
		{"pnpm vitest run", Runner{Name: "vitest", Lang: "typescript", Prefix: "pnpm"}, true},
		{"yarn jest --ci", Runner{Name: "jest", Lang: "typescript", Prefix: "yarn"}, true},
		{"npx jest --selectProjects unit", Runner{Name: "jest", Lang: "typescript", Prefix: "npx"}, true},
		{"npx mocha test/", Runner{Name: "mocha", Lang: "typescript", Prefix: "npx"}, true},
		{"node --test", Runner{Name: "node --test", Lang: "typescript"}, true},
		{"node --experimental-test-coverage --test test/", Runner{Name: "node --test", Lang: "typescript"}, true},
		{"pytest", Runner{Name: "pytest", Lang: "python"}, true},
		{"py.test -x", Runner{Name: "pytest", Lang: "python"}, true},
		{".venv/bin/pytest tests/unit", Runner{Name: "pytest", Lang: "python"}, true},
		{"python -m pytest", Runner{Name: "pytest", Lang: "python", Prefix: "python -m"}, true},
		{"python3.12 -m pytest -c pytest-integration.ini", Runner{Name: "pytest", Lang: "python", Prefix: "python3.12 -m"}, true},
		{"poetry run pytest", Runner{Name: "pytest", Lang: "python", Prefix: "poetry run"}, true},
		{"uv run python -m pytest", Runner{Name: "pytest", Lang: "python", Prefix: "uv run python -m"}, true},
		{"go test ./...", Runner{Name: "go test", Lang: "go"}, true},
		{"go test -tags integration ./...", Runner{Name: "go test", Lang: "go"}, true},
		{"mvn -q test", Runner{Name: "mvn", Lang: "java"}, true},
		{"./mvnw -pl app -am verify", Runner{Name: "mvn", Lang: "java"}, true},
		{"gradle test", Runner{Name: "gradle", Lang: "java"}, true},
		{"./gradlew :app:integrationTest", Runner{Name: "gradle", Lang: "java"}, true},
		{"cargo test -p core", Runner{Name: "cargo test", Lang: "rust"}, true},
		{"cargo nextest run --run-ignored all", Runner{Name: "cargo nextest", Lang: "rust"}, true},
		{"kaocha", Runner{Name: "kaocha", Lang: "clojure"}, true},
		{"bin/kaocha --focus unit", Runner{Name: "kaocha", Lang: "clojure"}, true},
		{"CI=1 NODE_ENV=test npx vitest run", Runner{Name: "vitest", Lang: "typescript", Prefix: "CI=1 NODE_ENV=test npx"}, true},

		{"npm test", Runner{Name: Opaque, Lang: Opaque}, false},
		{"npm run e2e", Runner{Name: Opaque, Lang: Opaque}, false},
		{"pnpm test", Runner{Name: Opaque, Lang: Opaque}, false},
		{"yarn e2e", Runner{Name: Opaque, Lang: Opaque}, false},
		{"make test", Runner{Name: Opaque, Lang: Opaque}, false},
		{"tox", Runner{Name: Opaque, Lang: Opaque}, false},
		{"just test", Runner{Name: Opaque, Lang: Opaque}, false},
		{"./scripts/test.sh", Runner{Name: Opaque, Lang: Opaque}, false},
		{"npx playwright test", Runner{Name: Opaque, Lang: Opaque, Prefix: "npx"}, false},
		{"python -m unittest", Runner{Name: Opaque, Lang: Opaque, Prefix: "python -m"}, false},
		{"node script.js --test", Runner{Name: Opaque, Lang: Opaque}, false},
		{"npx vitest watch", Runner{Name: Opaque, Lang: Opaque, Prefix: "npx"}, false},
		{"go vet ./...", Runner{Name: Opaque, Lang: Opaque}, false},
		{"cargo build", Runner{Name: Opaque, Lang: Opaque}, false},
		{"", Runner{Name: Opaque, Lang: Opaque}, false},
	}
	for _, c := range cases {
		got, ok := recognise(t, c.command)
		if got != c.want || ok != c.ok {
			t.Errorf("Recognise(%q)\n got %#v, %v\nwant %#v, %v", c.command, got, ok, c.want, c.ok)
		}
	}
}

func TestUnrecognisedCommandGetsTheEnvContract(t *testing.T) {
	argv := []string{"CI=1", "npm", "run", "e2e"}
	r, ok := Recognise(argv)
	eq(t, "recognition: opaque, the assignment stripped", []any{r, ok}, []any{Runner{Name: Opaque, Lang: Opaque, Prefix: "CI=1"}, false})

	inv := Invocation{Runner: r, Argv: argv, Root: "/repo", Dir: "/repo/apps/web",
		Results: "/repo/.coderefinery/work/raw/apps__web/e2e/results", CoverageDir: "/repo/.coderefinery/work/raw/apps__web/e2e/coverage"}
	got, env := inv.Wrap(Level{Coverage: true}, Selection{})
	eq(t, "argv runs as given, without a shell", got, []string{"npm", "run", "e2e"})
	eq(t, "env: the assignment, results and coverage dir", env, []string{"CI=1",
		"CODEREFINERY_RESULTS=/repo/.coderefinery/work/raw/apps__web/e2e/results",
		"CODEREFINERY_COVERAGE_DIR=/repo/.coderefinery/work/raw/apps__web/e2e/coverage"})

	_, env = inv.Wrap(Level{}, Selection{Tests: []string{"e2e/a.spec.ts::logs in", "e2e/b.spec.ts::pays"}})
	eq(t, "no coverage dir without coverage; the selection one id per line", env, []string{"CI=1",
		"CODEREFINERY_RESULTS=/repo/.coderefinery/work/raw/apps__web/e2e/results",
		"CODEREFINERY_TESTS=e2e/a.spec.ts::logs in\ne2e/b.spec.ts::pays"})
	eq(t, "the caller's argv is not modified", argv, []string{"CI=1", "npm", "run", "e2e"})
}

// Until P1 registers a family, a recognised runner gets the env contract
// too; once registered, its wrapping replaces the contract and never sees
// the leading assignments.
func TestRegisteredFamilyWrapsItsRunner(t *testing.T) {
	inv := Invocation{Argv: []string{"CI=1", "npx", "vitest", "run"}, Results: "/r/results.xml"}
	inv.Runner, _ = Recognise(inv.Argv)
	argv, env := inv.Wrap(Level{}, Selection{})
	eq(t, "unregistered vitest: the contract", []any{argv, env},
		[]any{[]string{"npx", "vitest", "run"}, []string{"CI=1", "CODEREFINERY_RESULTS=/r/results.xml"}})

	t.Cleanup(func() {
		familiesMu.Lock()
		delete(families, "vitest")
		familiesMu.Unlock()
	})
	var seen []string
	Register("vitest", func(inv Invocation, level Level, sel Selection) ([]string, []string) {
		seen = inv.Argv
		return append(append([]string(nil), inv.Argv...), "--reporter=junit", "--outputFile="+inv.Results), []string{"VITEST_HOOK=1"}
	})
	argv, env = inv.Wrap(Level{Coverage: true}, Selection{})
	eq(t, "the family saw the command without the assignment", seen, []string{"npx", "vitest", "run"})
	eq(t, "the user's arguments first, measure's after", argv, []string{"npx", "vitest", "run", "--reporter=junit", "--outputFile=/r/results.xml"})
	eq(t, "the assignment, then the family's env", env, []string{"CI=1", "VITEST_HOOK=1"})

	defer func() {
		if recover() == nil {
			t.Fatal("registering vitest twice did not panic")
		}
	}()
	Register("vitest", nil)
}

func TestContract(t *testing.T) {
	eq(t, "results only", Contract("/o/results", "", nil), []string{"CODEREFINERY_RESULTS=/o/results"})
	eq(t, "empty selection is the whole suite", Contract("/o/results", "/o/cov", []string{}),
		[]string{"CODEREFINERY_RESULTS=/o/results", "CODEREFINERY_COVERAGE_DIR=/o/cov"})
}
