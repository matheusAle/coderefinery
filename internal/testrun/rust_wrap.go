package testrun

// The wrapped Rust command (docs/design-monorepo.md §5.2): the user's
// `cargo nextest run ...` or `cargo test ...` with what measure needs
// appended. `cargo test` has no
// stable JUnit, so it runs as nextest (cargo llvm-cov nextest with
// coverage): doctests do not run.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/testplan"
)

// DoctestNote is said when `cargo test` is run as nextest.
const DoctestNote = "cargo test runs as cargo nextest (JUnit): doctests do not run"

// RustWrap is a wrapped cargo command and what comes before and after its
// run.
type RustWrap struct {
	Argv, Env []string
	// Prepare writes what the run needs: the nextest tool config sending the
	// JUnit file to the results, and with footprints the runner. Building
	// the wrap writes nothing.
	Prepare func() error
	// Report is the llvm-cov JSON report the run leaves ("" without
	// coverage). With footprints it exists only after Aggregate.
	Report string
	// ReportArgv is the step after the run that writes Report over every
	// crate of the workspace ("" per-test: the aggregate already does).
	ReportArgv []string
	// Note is how the wrap adapted the command ("" when it did not).
	Note string
	run  *footprint.RustRun // per-test footprints only
}

// Aggregate writes Report (and an lcov file beside it) from the profiles a
// per-test run left; a no-op without footprints.
func (w *RustWrap) Aggregate() error {
	if w.run == nil {
		return nil
	}
	return footprint.RustAggregate(w.run, w.Report, filepath.Join(filepath.Dir(w.Report), "lcov.info"))
}

// Footprints is the per-test document of the run (after Aggregate); nil
// without footprints.
func (w *RustWrap) Footprints(root string) (*footprint.Doc, error) {
	if w.run == nil {
		return nil, nil
	}
	return footprint.BuildRust(root, w.run, w.Report)
}

// WrapRust wraps inv (runner "cargo test" or "cargo nextest", its argv
// without leading K=V) for level and sel. What the run needs goes under
// inv.CoverageDir when Prepare runs: the nextest tool config that sends the
// JUnit file to inv.Results, and with PerTest the footprint runner. The
// error is a footprint collector that cannot be set up; the caller may
// retry without PerTest.
//
// Nextest takes the user's flags as they are: no --workspace is added (the
// user chose the packages), the generated profile is a tool config, so the
// repo's own nextest config still applies, and a --profile of the user's
// gets the JUnit path in its place. A selection is an -E filterset, or,
// when the user has one (several -E are ORed, which would widen the run),
// name filters, which nextest ANDs with it.
func WrapRust(inv runner.Invocation, level runner.Level, sel runner.Selection) (*RustWrap, error) {
	prog, user := inv.Argv[0], inv.Argv[1:]
	w := &RustWrap{}
	if inv.Runner.Name == "cargo nextest" {
		user = user[min(2, len(user)):] // nextest run
	} else {
		user = user[min(1, len(user)):] // test
		w.Note = DoctestNote
	}
	head, tail := user, []string(nil)
	for i, a := range user {
		if a == "--" {
			head, tail = user[:i], user[i:]
			break
		}
	}
	profile, userProfile := flagValue(head, "--profile", "-P")
	if !userProfile {
		profile = NextestProfile
	}
	config := filepath.Join(inv.CoverageDir, "nextest.toml")
	w.Prepare = func() error {
		if err := os.MkdirAll(inv.CoverageDir, 0o777); err != nil {
			return err
		}
		return os.WriteFile(config, []byte(NextestJUnitConfig(profile, inv.Results, level.Logs)), 0o666)
	}
	args := append([]string(nil), head...)
	if !hasFlag(head, "--no-tests") {
		args = append(args, nextestNoTests)
	}
	args = append(args, "--tool-config-file", NextestProfile+":"+config)
	if !userProfile {
		args = append(args, "--profile", profile)
	}
	if names := testplan.RustTestNames(sel.Tests); len(names) > 0 {
		if hasFlag(head, "-E", "--filterset") {
			args = append(args, names...)
		} else {
			args = append(args, testplan.RustFilterArgs(sel.Tests)...)
		}
	}
	perTest := level.Coverage && level.PerTest
	if level.Coverage {
		w.Report = filepath.Join(inv.CoverageDir, "llvm-cov.json")
	}
	switch {
	case perTest:
		c, err := newRustCollector(inv.Dir, inv.CoverageDir)
		if err != nil {
			return nil, fmt.Errorf("cannot set up per-test footprints: %v", err)
		}
		config := w.Prepare
		w.Prepare = func() error {
			if err := config(); err != nil {
				return err
			}
			if err := c.install(); err != nil {
				return fmt.Errorf("cannot write the footprint collector: %v", err)
			}
			return nil
		}
		w.run, w.Env = c.run, c.env
		w.Argv = append(append([]string{prog, "nextest", "run"}, args...), tail...)
	case level.Coverage:
		// --ignore-run-fail: a failing test is in the results, the report still
		// comes; it excludes the fail-fast flags, which the user's own win
		if !hasFlag(head, "--fail-fast", "--no-fail-fast", "--max-fail") {
			args = append(args, "--ignore-run-fail")
		}
		// the run leaves its profiles (--no-report) and a second step reports
		// them: `cargo llvm-cov nextest -p app` alone reports only app's crate,
		// `report` names every workspace crate the binaries ran (§5.3)
		args = append(args, "--no-report")
		w.Argv = append(append([]string{prog, "llvm-cov", "nextest"}, args...), tail...)
		// --no-report accumulates the profiles of earlier runs, which the
		// report would count: they go before the run
		clean := []string{prog, "llvm-cov", "clean", "--profraw-only"}
		if v, ok := flagValue(head, "--manifest-path"); ok && v != "" {
			clean = append(clean, "--manifest-path", v)
		}
		var cleanEnv []string
		if v, ok := flagValue(head, "--target-dir"); ok && v != "" { // clean has no such flag
			cleanEnv = []string{"CARGO_TARGET_DIR=" + v}
		}
		config := w.Prepare
		w.Prepare = func() error {
			if err := config(); err != nil {
				return err
			}
			cmd := exec.Command(clean[0], clean[1:]...)
			cmd.Dir, cmd.Env = inv.Dir, append(os.Environ(), cleanEnv...)
			_ = cmd.Run() // no earlier run (or no cargo yet): nothing stale
			return nil
		}
		w.ReportArgv = reportArgv(prog, head, w.Report)
	default:
		w.Argv = append(append([]string{prog, "nextest", "run"}, args...), tail...)
	}
	return w, nil
}

// reportArgv is `cargo llvm-cov report --json` into path, with the user's
// flags that decide where the run built (--release, --cargo-profile,
// --target-dir, --manifest-path, --target) and what the report leaves out.
func reportArgv(prog string, head []string, path string) []string {
	argv := []string{prog, "llvm-cov", "report", "--json", "--output-path", path}
	if hasFlag(head, "--release") {
		argv = append(argv, "--release")
	}
	for _, f := range []string{"--cargo-profile", "--target-dir", "--manifest-path", "--target", "--ignore-filename-regex"} {
		if v, ok := flagValue(head, f); ok && v != "" {
			argv = append(argv, f, v)
		}
	}
	return argv
}

// NextestJUnitConfig is a nextest tool config that runs profile without
// fail-fast (the repo's own config wins) and writes its JUnit file to path.
// The profile inherits the repo's default one. With output, the JUnit file
// keeps every test's stdout and stderr, passing tests' too (what they
// logged).
func NextestJUnitConfig(profile, path string, output bool) string {
	key := "[profile." + strconv.Quote(profile)
	junit := key + ".junit]\npath = " + strconv.Quote(path) + "\n"
	if output {
		junit += "store-success-output = true\nstore-failure-output = true\n"
	}
	return key + "]\nfail-fast = false\n\n" + junit
}

// hasFlag reports whether args hold one of the flags ("--name", "--name=v",
// or a short "-X" with its value attached).
func hasFlag(args []string, flags ...string) bool {
	_, ok := flagValue(args, flags...)
	return ok
}

// flagValue is the value of the first of flags in args (a long flag with
// "=" or a following word, a short one with either or attached).
func flagValue(args []string, flags ...string) (string, bool) {
	for i, a := range args {
		for _, f := range flags {
			switch {
			case a == f:
				if i+1 < len(args) {
					return args[i+1], true
				}
				return "", true
			case strings.HasPrefix(f, "--") && strings.HasPrefix(a, f+"="):
				return a[len(f)+1:], true
			case !strings.HasPrefix(f, "--") && strings.HasPrefix(a, f) && !strings.HasPrefix(a, "--"):
				return strings.TrimPrefix(strings.TrimPrefix(a, f), "="), true
			}
		}
	}
	return "", false
}
