package testrun

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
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
// subcommands, and rustc with a sysroot holding llvm-cov and llvm-profdata.
func rustToolchain(t *testing.T, showEnv string) (string, module) {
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
	src := write(t, filepath.Join(dir, "src", "lib.rs"), "pub fn a() {}\n", 0o666)
	return root, module{language: "rust", dir: dir, files: []string{src}}
}

const fakeShowEnv = `[ "$*" = "llvm-cov show-env --branch" ] && echo "RUSTC_WRAPPER='/bin/cargo-llvm-cov'" && echo "TARGET_SEEN=$CARGO_TARGET_DIR"`

func TestRustFootprintsRunNextestThroughTheRunnerUnderShowEnv(t *testing.T) {
	root, m := rustToolchain(t, fakeShowEnv)
	p := preparedPlan(t, root, m, Options{Footprints: true})
	if p.hint != "" || p.footprints == nil || len(p.steps) != 1 {
		t.Fatalf("plan: hint %q, %d steps", p.hint, len(p.steps))
	}
	cov := filepath.Join(root, ".coderefinery", "work", "raw", "rust", "shop", "coverage")
	if want := []string{"cargo", "nextest", "run", "--workspace", "--no-fail-fast", "--no-tests=pass", "--config-file", filepath.Join(cov, "nextest.toml"), "--profile", "coderefinery"}; !reflect.DeepEqual(p.steps[0].argv, want) {
		t.Errorf("argv %v", p.steps[0].argv)
	}
	build := filepath.Join(m.dir, "target", RustFootprintTarget)
	files := footprint.NewRustFiles(p.out)
	if want := []string{"RUSTC_WRAPPER=/bin/cargo-llvm-cov", "TARGET_SEEN=" + build, "CARGO_TARGET_DIR=" + build, "RUSTC_BOOTSTRAP=1",
		"CARGO_TARGET_X86_64_UNKNOWN_FAKE_RUNNER=" + files.Runner}; !reflect.DeepEqual(p.steps[0].env, want) {
		t.Errorf("env %q", p.steps[0].env)
	}
	if script, err := os.ReadFile(files.Runner); err != nil || !strings.HasSuffix(string(script), "\nexec \"$@\"\n") ||
		!strings.HasPrefix(files.Runner, filepath.Join(root, ".coderefinery", "work", "raw", "rust")+string(filepath.Separator)) {
		t.Errorf("the runner is written under .coderefinery/work: %v\n%s", err, script)
	}
	if p.coverageRep != filepath.Join(cov, "llvm-cov.json") || p.granularity != "region" || p.collect == nil ||
		!reflect.DeepEqual(p.cleanup, []string{filepath.Join(cov, "llvm-cov.json"), filepath.Join(cov, "lcov.info"), filepath.Join(m.dir, "target", "nextest", "coderefinery", "junit.xml")}) {
		t.Errorf("report %s %s cleanup %v", p.coverageRep, p.granularity, p.cleanup)
	}
	t.Setenv("CARGO_TARGET_DIR", "/shared/target")
	shared := preparedPlan(t, root, m, Options{Footprints: true})
	if env := strings.Join(shared.steps[0].env, "\n"); !strings.Contains(env, "\nCARGO_TARGET_DIR=/shared/target/"+RustFootprintTarget+"/") ||
		strings.Contains(env, "CARGO_TARGET_DIR="+build) {
		t.Errorf("a shared target dir gets one build per crate dir: %q", shared.steps[0].env)
	}
	t.Setenv("CARGO_TARGET_DIR", "")
	// smoke: without the flag the plan is today's
	plain := preparedPlan(t, root, m, Options{})
	if len(plain.steps) != 3 || plain.footprints != nil || strings.Join(plain.steps[0].argv[:3], " ") != "cargo llvm-cov nextest" || plain.steps[0].env != nil {
		t.Errorf("plain plan changed: %+v", plain.steps)
	}
}

func TestRustFootprintsFallBackPerBinaryUnderACfgRunner(t *testing.T) {
	root, m := rustToolchain(t, fakeShowEnv)
	write(t, filepath.Join(m.dir, ".cargo", "config.toml"), "[target.'cfg(unix)']\nrunner = \"sudo -E\"\n", 0o666)
	p := preparedPlan(t, root, m, Options{Footprints: true})
	files := footprint.NewRustFiles(p.out)
	env := strings.Join(p.steps[0].env, "\n")
	if p.hint != "" || !strings.HasSuffix(env, "\nLLVM_PROFILE_FILE="+files.PerBinaryProfile()) || strings.Contains(env, "_RUNNER=") || discover.Exists(files.Runner) {
		t.Errorf("per binary: no runner, one %%m profile per binary: %q", p.steps[0].env)
	}
	t.Setenv("CARGO_TARGET_X86_64_UNKNOWN_FAKE_RUNNER", "valgrind -q")
	p = preparedPlan(t, root, m, Options{Footprints: true})
	if script, _ := os.ReadFile(files.Runner); !strings.HasSuffix(string(script), "\nexec 'valgrind' '-q' \"$@\"\n") {
		t.Errorf("the host's own runner is chained instead:\n%s", script)
	}
}

func TestRustFootprintsNeedShowEnv(t *testing.T) {
	root, m := rustToolchain(t, `echo "no such command: llvm-cov" >&2; exit 101`)
	if p := preparedPlan(t, root, m, Options{Footprints: true}); p.hint != "cannot set up per-test footprints: cargo llvm-cov show-env: exit status 101 no such command: llvm-cov" {
		t.Errorf("hint %q", p.hint)
	}
}
