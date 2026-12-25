package testrun

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
)

func TestParseShowEnvUnquotesValues(t *testing.T) {
	out := "LLVM_PROFILE_FILE='/t/x-%p-%10m.profraw'\nexport RUSTC_WRAPPER=/bin/cargo-llvm-cov\n" +
		"__CARGO_LLVM_COV_RUSTC_WRAPPER_RUSTFLAGS='-C\x1finstrument-coverage\x1f--cfg=it'\\''s'\nnot a pair\n\n"
	want := []string{"LLVM_PROFILE_FILE=/t/x-%p-%10m.profraw", "RUSTC_WRAPPER=/bin/cargo-llvm-cov",
		"__CARGO_LLVM_COV_RUSTC_WRAPPER_RUSTFLAGS=-C\x1finstrument-coverage\x1f--cfg=it's"}
	if got := ParseShowEnv(out); !reflect.DeepEqual(got, want) {
		t.Errorf("got %q", got)
	}
}

// rustToolchain fakes cargo (show-env), the nextest and llvm-cov
// subcommands, and rustc with a sysroot holding llvm-cov and llvm-profdata;
// it returns the root and the crate dir.
func rustToolchain(t *testing.T, showEnv string) (string, string) {
	t.Helper()
	root := discover.Resolve(t.TempDir())
	sysroot := filepath.Join(root, "sysroot")
	for _, tool := range []string{"llvm-cov", "llvm-profdata"} {
		write(t, filepath.Join(sysroot, "lib", "rustlib", "x86_64-unknown-fake", "bin", tool), "#!/bin/sh\n", 0o755)
	}
	fakeTools(t, map[string]string{
		"cargo-nextest":  "exit 0",
		"cargo-llvm-cov": "exit 0",
		"rustc":          `case "$1" in --print) echo '` + sysroot + `' ;; -vV) printf 'rustc 1.99.1\nhost: x86_64-unknown-fake\n' ;; esac`,
		"cargo":          showEnv,
	})
	t.Setenv("CARGO_HOME", filepath.Join(root, "cargo-home"))
	t.Setenv("CARGO_TARGET_DIR", "")
	t.Setenv("CARGO_TARGET_X86_64_UNKNOWN_FAKE_RUNNER", "")
	dir := filepath.Join(root, "shop")
	write(t, filepath.Join(dir, "Cargo.toml"), "[package]\nname = \"shop\"\n", 0o666)
	write(t, filepath.Join(dir, "src", "lib.rs"), "pub fn a() {}\n", 0o666)
	return root, dir
}

const fakeShowEnv = `[ "$*" = "llvm-cov show-env --branch" ] && echo "RUSTC_WRAPPER='/bin/cargo-llvm-cov'" && echo "TARGET_SEEN=$CARGO_TARGET_DIR"`

// perTestWrap wraps `cargo nextest run` of the crate dir at the per-test
// level and prepares it; cov is the call's coverage dir.
func perTestWrap(t *testing.T, root, dir string) (w *RustWrap, cov string, err error) {
	t.Helper()
	raw := filepath.Join(root, ".coderefinery", "work", "raw", "rust", "shop", "test")
	cov = filepath.Join(raw, "coverage")
	inv := runner.Invocation{Runner: runner.Runner{Name: "cargo nextest", Lang: "rust"}, Argv: []string{"cargo", "nextest", "run"},
		Root: root, Dir: dir, Results: filepath.Join(raw, "results"), CoverageDir: cov}
	if w, err = WrapRust(inv, runner.Level{Coverage: true, PerTest: true}, runner.Selection{}); err == nil {
		err = w.Prepare()
	}
	return w, cov, err
}

func TestRustFootprintsRunNextestThroughTheRunnerUnderShowEnv(t *testing.T) {
	root, dir := rustToolchain(t, fakeShowEnv)
	w, cov, err := perTestWrap(t, root, dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"cargo", "nextest", "run", "--no-tests=pass", "--tool-config-file", "coderefinery:" + filepath.Join(cov, "nextest.toml"),
		"--profile", "coderefinery"}; !reflect.DeepEqual(w.Argv, want) {
		t.Errorf("argv %q", w.Argv)
	}
	build := filepath.Join(dir, "target", RustFootprintTarget)
	files := footprint.NewRustFiles(cov)
	if want := []string{"RUSTC_WRAPPER=/bin/cargo-llvm-cov", "TARGET_SEEN=" + build, "CARGO_TARGET_DIR=" + build, "RUSTC_BOOTSTRAP=1",
		"CARGO_TARGET_X86_64_UNKNOWN_FAKE_RUNNER=" + files.Runner}; !reflect.DeepEqual(w.Env, want) {
		t.Errorf("env %q", w.Env)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if script, err := os.ReadFile(files.Runner); err != nil || !strings.Contains(string(script), "\n  exec \"$@\"\nfi\n") ||
		!strings.HasSuffix(string(script), "\nexec '"+exe+"' __peak \"$d/$NEXTEST_TEST_NAME.peak\" \"$@\"\n") ||
		!strings.HasPrefix(files.Runner, cov+string(filepath.Separator)) {
		t.Errorf("the runner is written under the call's coverage dir: %v\n%s", err, script)
	}
	if w.Report != filepath.Join(cov, "llvm-cov.json") {
		t.Errorf("report %s", w.Report)
	}
	t.Setenv("CARGO_TARGET_DIR", "/shared/target")
	shared, _, err := perTestWrap(t, root, dir)
	if err != nil {
		t.Fatal(err)
	}
	if env := strings.Join(shared.Env, "\n"); !strings.Contains(env, "\nCARGO_TARGET_DIR=/shared/target/"+RustFootprintTarget+"/") ||
		strings.Contains(env, "CARGO_TARGET_DIR="+build) {
		t.Errorf("a shared target dir gets one build per crate dir: %q", shared.Env)
	}
}

func TestRustFootprintsFallBackPerBinaryUnderACfgRunner(t *testing.T) {
	root, dir := rustToolchain(t, fakeShowEnv)
	write(t, filepath.Join(dir, ".cargo", "config.toml"), "[target.'cfg(unix)']\nrunner = \"sudo -E\"\n", 0o666)
	w, cov, err := perTestWrap(t, root, dir)
	if err != nil {
		t.Fatal(err)
	}
	files := footprint.NewRustFiles(cov)
	env := strings.Join(w.Env, "\n")
	if !strings.HasSuffix(env, "\nLLVM_PROFILE_FILE="+files.PerBinaryProfile()) || strings.Contains(env, "_RUNNER=") || discover.Exists(files.Runner) {
		t.Errorf("per binary: no runner, one %%m profile per binary: %q", w.Env)
	}
	t.Setenv("CARGO_TARGET_X86_64_UNKNOWN_FAKE_RUNNER", "valgrind -q")
	if _, _, err := perTestWrap(t, root, dir); err != nil {
		t.Fatal(err)
	}
	if script, _ := os.ReadFile(files.Runner); !strings.HasSuffix(string(script), " __peak \"$d/$NEXTEST_TEST_NAME.peak\" 'valgrind' '-q' \"$@\"\n") ||
		!strings.Contains(string(script), "\n  exec 'valgrind' '-q' \"$@\"\nfi\n") {
		t.Errorf("the host's own runner is chained instead:\n%s", script)
	}
}

func TestRustFootprintsNeedShowEnv(t *testing.T) {
	root, dir := rustToolchain(t, `echo "no such command: llvm-cov" >&2; exit 101`)
	_, _, err := perTestWrap(t, root, dir)
	if err == nil || err.Error() != "cannot set up per-test footprints: cargo llvm-cov show-env: exit status 101 no such command: llvm-cov" {
		t.Errorf("error %v", err)
	}
}
