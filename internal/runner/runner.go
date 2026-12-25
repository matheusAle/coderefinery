// Package runner reads the test command of a measure call (the argv after
// `--`, docs/design-monorepo.md §5): Recognise strips the known launcher
// prefixes and names the runner, an Invocation is the command with where its
// run writes, and Contract is the env contract (§5.4) of a command no family
// wraps. How each runner family is wrapped (its plan: check, prepare, steps,
// collect) lives in internal/measure, beside the readers of what it writes.
package runner

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Runner is what Recognise read from a command.
type Runner struct {
	// Name is the runner as --plan prints it: vitest, jest, mocha,
	// "node --test", pytest, "go test", mvn (also ./mvnw), gradle (also
	// ./gradlew), "cargo test", "cargo nextest", kaocha; Opaque for a
	// command no runner was recognised in. The store's suite.runner.
	Name string
	// Lang is the store's module language of the runner (typescript,
	// python, go, java, rust, clojure; Opaque for an opaque command).
	Lang string
	// Prefix is what was stripped before the runner, as typed: leading
	// K=V assignments and launchers ("npx", "pnpm exec", "uv run",
	// "poetry run", "python -m", "CI=1 npx" ...); "" when none.
	Prefix string
}

// Opaque is the runner name and language of a command no runner was
// recognised in (`npm test`, `make test`, a script).
const Opaque = "command"

// Recognise reads the runner of argv (design-monorepo §5.1): leading K=V
// assignments, then launcher prefixes (npx, bunx, pnpm exec, pnpm or yarn
// running a runner binary, uv run, poetry run, python -m), then the runner
// from the first words left. ok = false means opaque: the Runner is then
// Opaque with the prefix that was stripped. measure never reads
// package.json scripts or Makefiles to look inside a command.
func Recognise(argv []string) (Runner, bool) {
	assigns, rest := SplitAssignments(argv)
	prefix := assigns
	for {
		n := launcherLen(rest)
		if n == 0 {
			break
		}
		prefix = append(prefix, rest[:n]...)
		rest = rest[n:]
	}
	r := Runner{Name: Opaque, Lang: Opaque, Prefix: strings.Join(prefix, " ")}
	name, lang, ok := runnerOf(rest)
	if ok {
		r.Name, r.Lang = name, lang
	}
	return r, ok
}

// String is how --plan names a runner: "vitest (behind pnpm exec)".
func (r Runner) String() string {
	if r.Prefix == "" {
		return r.Name
	}
	return r.Name + " (behind " + r.Prefix + ")"
}

var assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// SplitAssignments splits leading K=V words off argv: the command runs
// without a shell, so they become the child's environment.
func SplitAssignments(argv []string) (assigns, rest []string) {
	i := 0
	for i < len(argv) && assignment.MatchString(argv[i]) {
		i++
	}
	return append([]string(nil), argv[:i]...), argv[i:]
}

var python = regexp.MustCompile(`^python(\d+(\.\d+)?)?$`)

// launcherLen is the number of words of the launcher prefix argv starts
// with, 0 when none.
func launcherLen(argv []string) int {
	if len(argv) == 0 {
		return 0
	}
	second := ""
	if len(argv) > 1 {
		second = argv[1]
	}
	switch base := filepath.Base(argv[0]); {
	case base == "npx" || base == "bunx":
		return 1
	case base == "pnpm" && second == "exec":
		return 2
	case base == "pnpm" || base == "yarn":
		// A binary, not a package.json script: only when a runner follows.
		if _, _, ok := runnerOf(argv[1:]); ok {
			return 1
		}
	case (base == "uv" || base == "poetry") && second == "run":
		return 2
	case python.MatchString(base) && second == "-m":
		return 2
	}
	return 0
}

// vitestNotARun are Vitest commands that do not run the suite once.
var vitestNotARun = map[string]bool{"watch": true, "dev": true, "bench": true, "list": true, "init": true, "typecheck": true}

// runnerOf names the runner argv starts with.
func runnerOf(argv []string) (name, lang string, ok bool) {
	if len(argv) == 0 {
		return "", "", false
	}
	args := argv[1:]
	at := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	switch filepath.Base(argv[0]) {
	case "vitest":
		if sub := firstWord(args); vitestNotARun[sub] {
			return "", "", false
		}
		return "vitest", "typescript", true
	case "jest":
		return "jest", "typescript", true
	case "mocha":
		return "mocha", "typescript", true
	case "node":
		for i := 0; i < len(args); i++ {
			a := args[i]
			if !strings.HasPrefix(a, "-") {
				break // the script: later flags are its own
			}
			if a == "--test" {
				return "node --test", "typescript", true
			}
			if nodeValueOptions[a] {
				i++ // `--import tsx`: the value is not the script
			}
		}
	case "pytest", "py.test":
		return "pytest", "python", true
	case "go":
		if at(0) == "test" {
			return "go test", "go", true
		}
	case "mvn", "mvnw":
		return "mvn", "java", true
	case "gradle", "gradlew":
		return "gradle", "java", true
	case "cargo":
		if at(0) == "test" {
			return "cargo test", "rust", true
		}
		if at(0) == "nextest" && at(1) == "run" {
			return "cargo nextest", "rust", true
		}
	case "kaocha":
		return "kaocha", "clojure", true
	}
	return "", "", false
}

// nodeValueOptions are node's options whose value is the next word (the
// `--opt=value` form needs no entry).
var nodeValueOptions = map[string]bool{
	"--import": true, "-r": true, "--require": true, "--loader": true, "--experimental-loader": true,
	"--env-file": true, "--env-file-if-exists": true, "-C": true, "--conditions": true, "--input-type": true,
	"--test-reporter": true, "--test-reporter-destination": true, "--test-name-pattern": true,
	"--test-skip-pattern": true, "--test-concurrency": true, "--test-timeout": true, "--test-shard": true,
	"--watch-path": true, "--title": true, "--inspect-port": true, "--disable-warning": true,
	"--experimental-config-file": true, "--max-http-header-size": true, "--stack-trace-limit": true,
}

// CommandSHA is the sha256 of a call's command after prefix normalisation
// (design-monorepo §6.3): its leading K=V assignments sorted, the launcher
// prefix dropped (`npx vitest run` and `pnpm exec vitest run` run the same
// suite), the rest as given. The command text itself is never stored.
func CommandSHA(argv []string) string {
	assigns, rest := SplitAssignments(argv)
	for {
		n := launcherLen(rest)
		if n == 0 {
			break
		}
		rest = rest[n:]
	}
	words := append(append([]string(nil), assigns...), rest...)
	sort.Strings(words[:len(assigns)])
	sum := sha256.Sum256([]byte(strings.Join(words, "\x00")))
	return hex.EncodeToString(sum[:])
}

// firstWord is the first argument that is not a flag ("" when none).
func firstWord(args []string) string {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			return a
		}
	}
	return ""
}

// The env contract (design-monorepo §5.4): what a command no family wraps
// is told through its environment.
const (
	// EnvResults is where the command must write JUnit XML or go test -json.
	EnvResults = "CODEREFINERY_RESULTS"
	// EnvCoverageDir is where it may write coverage.json (coverage.py),
	// coverage.out (a Go coverprofile), lcov.info, Istanbul
	// coverage-final.json or a JaCoCo XML; set only when the call collects
	// coverage.
	EnvCoverageDir = "CODEREFINERY_COVERAGE_DIR"
	// EnvTests is the canonical ids of the tests the call selected, one per
	// line; set only when the call narrows (--affected, a mutant's covering
	// tests). A command may honour it; one that ignores it runs whole,
	// which is always correct: measure stores what the results name.
	EnvTests = "CODEREFINERY_TESTS"
)

// Contract is the env contract's variables: results always, the coverage
// dir when not "", the selected tests when any.
func Contract(results, coverageDir string, tests []string) []string {
	env := []string{EnvResults + "=" + results}
	if coverageDir != "" {
		env = append(env, EnvCoverageDir+"="+coverageDir)
	}
	if len(tests) > 0 {
		env = append(env, EnvTests+"="+strings.Join(tests, "\n"))
	}
	return env
}

// Level is the data a run collects (design-cli §2.2).
type Level struct {
	Coverage bool // line and branch coverage (false with --no-coverage)
	PerTest  bool // level 1: per-test footprints (--per-test)
	// Logs: capture what each test logs (docs/design-cli.md §2.4, "Logged
	// errors"): the reporters keep passing tests' output. A measure call
	// sets it; the mutants engine's runs never do, so they record no logs.
	Logs bool
}

// Selection narrows a run to some tests (design-monorepo §10, §9.1).
type Selection struct {
	// Tests are canonical test ids (design-tests §1.1); nil or empty runs
	// the whole suite.
	Tests []string
}

// Invocation is one call's command, recognised, with where its run writes.
type Invocation struct {
	Runner Runner
	// Argv is the command after --, as given (leading K=V included); a
	// family's plan sees it without them (they become every step's env).
	Argv []string
	// Root and Dir are absolute: the repo root and the project dir, the
	// command's working directory.
	Root, Dir string
	// Results is the file the results go to; CoverageDir the dir coverage
	// reports go to (the call's raw-output dir, design-monorepo §6.1).
	Results, CoverageDir string
}
