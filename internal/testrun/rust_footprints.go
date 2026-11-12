package testrun

// The Rust footprint collector's plan (docs/design-footprints.md §6e): the
// instrumented build goes to its own target dir, the runner and the
// profiles live under the module's .coderefinery/work/raw/<slug>/, the project is never
// edited.

import (
	"fmt"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/matheusAle/coderefinery/internal/footprint"
)

// RustFootprintTarget is the collector's build dir below the target dir:
// --branch instrumentation is invisible to cargo's fingerprints, so it must
// not share artifacts with `cargo llvm-cov` (llvm-cov-target) or plain
// builds. Under a CARGO_TARGET_DIR it gets one subdir per crate dir.
const RustFootprintTarget = "coderefinery-footprints"

// rustCollector is the Rust footprint collector of one module: how its
// run is set up (the instrumented build, the per-test runner) and what the
// run needs after it.
type rustCollector struct {
	run     *footprint.RustRun
	env     []string     // the nextest step's extra environment
	install func() error // writes the runner and resets the profiles
}

// newRustCollector sets up the collector for the module at dir, its files
// under out: the instrumented build goes to its own target dir, the runner
// and the profiles live under out, the project is never edited. Nothing is
// written until install runs.
func newRustCollector(dir, out string) (*rustCollector, error) {
	tools, host, err := footprint.FindRustTools(dir)
	if err != nil {
		return nil, err
	}
	build := filepath.Join(dir, "target", RustFootprintTarget)
	if shared := os.Getenv("CARGO_TARGET_DIR"); shared != "" {
		// cargo names a crate's artifacts the same in every copy of it: one dir per crate dir
		build = filepath.Join(shared, RustFootprintTarget, fmt.Sprintf("%08x", crc32.ChecksumIEEE([]byte(dir))))
	}
	env, err := cargoShowEnv(dir, build)
	if err != nil {
		return nil, err
	}
	env = append(env, "CARGO_TARGET_DIR="+build, "RUSTC_BOOTSTRAP=1")
	files := footprint.NewRustFiles(out)
	c := &rustCollector{run: &footprint.RustRun{Files: files, Tools: tools, Dir: dir, Env: env}}
	chain, cfg := footprint.RustRunner(dir, host, os.Getenv)
	c.install = func() error { return files.Install(chain) }
	if cfg != "" {
		c.run.PerBinary = "the cargo config sets a runner in " + cfg
		c.install = files.Reset
		c.env = append(append([]string{}, env...), "LLVM_PROFILE_FILE="+files.PerBinaryProfile())
	} else {
		c.env = append(append([]string{}, env...), footprint.RustRunnerEnv(host)+"="+files.Runner)
	}
	return c, nil
}

// rustFootprints replaces the `cargo llvm-cov nextest` run with `cargo
// nextest run` under `cargo llvm-cov show-env --branch` and the per-test
// runner (chained to the project's own runner), or the per-binary fallback
// when a cfg(...) runner may apply; the coverage report is the merge of the
// run's profiles.
func rustFootprints(p *plan, root, config string) {
	c, err := newRustCollector(p.dir, p.out)
	if err != nil {
		p.hint = "cannot set up per-test footprints: " + err.Error()
		return
	}
	p.setup(func() error {
		if err := c.install(); err != nil {
			return fmt.Errorf("cannot write the footprint collector: %v", err)
		}
		return nil
	})
	p.steps = []step{{argv: append([]string{"cargo", "nextest", "run"}, NextestArgs(config)...), env: c.env}}
	copyJUnit := p.collect
	p.collect = func() error {
		err := copyJUnit()
		if aggErr := footprint.RustAggregate(c.run, p.coverageRep, filepath.Join(p.covDir(), "lcov.info")); err == nil {
			err = aggErr
		}
		return err
	}
	p.footprints = func() (*footprint.Doc, error) { return footprint.BuildRust(root, c.run, p.coverageRep) }
}

// cargoShowEnv is `cargo llvm-cov show-env --branch` for a build in
// target: the instrumentation variables (RUSTC_WRAPPER and its flags) as
// KEY=VALUE pairs, single-quoted values unquoted.
func cargoShowEnv(dir, target string) ([]string, error) {
	cmd := exec.Command("cargo", "llvm-cov", "show-env", "--branch")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CARGO_TARGET_DIR="+target)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("cargo llvm-cov show-env: %v %s", err, strings.TrimSpace(stderr.String()))
	}
	return ParseShowEnv(string(out)), nil
}

// ParseShowEnv reads show-env's KEY=VALUE lines (an `export ` prefix
// allowed); a single-quoted value is unquoted ('\” is a quote).
func ParseShowEnv(out string) []string {
	var env []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "export ")
		key, value, ok := strings.Cut(line, "=")
		if !ok || key == "" || strings.ContainsAny(key, " \t") {
			continue
		}
		if len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'' {
			value = strings.ReplaceAll(value[1:len(value)-1], `'\''`, `'`)
		}
		env = append(env, key+"="+value)
	}
	return env
}
