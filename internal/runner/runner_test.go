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

// A node option that takes a value is not the script: `node --import tsx
// --test` is node --test (P1's open item, design-monorepo §13.6).
func TestRecognisesNodeTestBehindValueOptions(t *testing.T) {
	for _, command := range []string{"node --import tsx --test", "node -r ts-node/register --test test/",
		"node --import=tsx --test", "node --env-file .env.test --experimental-test-coverage --test"} {
		r, ok := recognise(t, command)
		eq(t, command, []any{r, ok}, []any{Runner{Name: "node --test", Lang: "typescript"}, true})
	}
	r, ok := recognise(t, "node --import tsx script.ts --test")
	eq(t, "after the script, --test is the script's", []any{r.Name, ok}, []any{Opaque, false})
}

// The command's sha256 is of the command without its launcher: the same
// suite run through another launcher keeps its key; any other word moves it.
func TestCommandSHANormalisesThePrefix(t *testing.T) {
	sha := func(command string) string { return CommandSHA(strings.Fields(command)) }
	eq(t, "64 hex digits", len(sha("npx vitest run")), 64)
	eq(t, "npx and pnpm exec", sha("npx vitest run"), sha("pnpm exec vitest run"))
	eq(t, "assignments in any order", sha("A=1 B=2 npx jest"), sha("B=2 A=1 jest"))
	if sha("npx vitest run --project dom") == sha("npx vitest run --project unit") {
		t.Fatal("another argument kept the sha")
	}
	if sha("CI=1 npx jest") == sha("npx jest") {
		t.Fatal("an assignment did not move the sha")
	}
}

func TestContract(t *testing.T) {
	eq(t, "results only", Contract("/o/results", "", nil), []string{"CODEREFINERY_RESULTS=/o/results"})
	eq(t, "empty selection is the whole suite", Contract("/o/results", "/o/cov", []string{}),
		[]string{"CODEREFINERY_RESULTS=/o/results", "CODEREFINERY_COVERAGE_DIR=/o/cov"})
}
