package measure

// The Rust plan: cargo nextest with its JUnit file and cargo llvm-cov
// (regions and branch outcomes), and with --per-test the profile-per-test
// collector of docs/design-footprints.md §6e on the same run. A crate's
// module is its cargo workspace (bug 4 of docs/design-cli.md §6: nextest
// writes the JUnit file under the workspace's target/, so a member crate
// measured alone recorded no results).

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/testplan"
	"github.com/matheusAle/coderefinery/internal/testrun"
)

func init() { Register(rust{}) }

type rust struct{}

func (rust) Name() string { return "rust" }

func (rust) Markers() []string { return testplan.Markers["rust"] }

// ModuleOf is the cargo workspace of the file's crate (the crate itself
// outside a workspace); the root when no Cargo.toml is above the file.
func (rust) ModuleOf(root, file string) (string, string) {
	crate := testplan.Nearest(file, "Cargo.toml", root)
	if crate == "" {
		return root, ""
	}
	return testrun.RustWorkspaceRoot(crate, root), ""
}

func (rust) Plan(env Env) (*Plan, error) {
	dir := env.Module.Dir
	mp := testrun.PlanModule(env.Root, "rust", dir, env.Module.Files, env.Out, env.Level.Coverage, env.Level.PerTest)
	p := fromTestrun(env, mp)
	if p.Hint != "" {
		return p, nil
	}
	p.Toolchain = rustToolchain(dir)
	p.Inputs = rustPathDeps(dir)
	config := filepath.Join(env.Out, "coverage", "nextest.toml")
	p.Mutate = &MutateCommand{Tool: "nextest", ReportFile: filepath.Join("target", "nextest", "coderefinery", "junit.xml"), Selects: true,
		Command: func(dir, _ string, tests []string) testplan.Command {
			if !fileExists(config) { // a later measure may carry the results and skip Prepare
				_ = os.MkdirAll(filepath.Dir(config), 0o777)
				_ = os.WriteFile(config, []byte(testrun.NextestConfig), 0o666)
			}
			// each worker builds into its own target dir: a shared one (a
			// CARGO_TARGET_DIR or a .cargo/config target-dir, linked into the
			// worker) would let parallel workers run each other's mutant
			argv := append(append([]string{"cargo", "nextest", "run"}, testrun.NextestArgs(config)...), testplan.RustFilterArgs(tests)...)
			return testplan.Command{Argv: argv,
				Env: []string{"CARGO_TARGET_DIR=" + filepath.Join(dir, "target")}}
		}}
	if env.Level.Coverage && mp.Coverage != "" {
		report := mp.Coverage
		p.Coverage = func() (*Coverage, error) {
			files, ran, err := footprint.RustCoverage(env.Root, dir, report)
			if err != nil {
				return nil, err
			}
			return coverageOf("cargo llvm-cov", footprint.GranRegion, files, ran), nil
		}
	}
	if p.Footprints != nil {
		p.Select = func(keys, files []string) { rustSelect(p, env, keys, files) }
	}
	return p, nil
}

// rustToolchain is rustc's and cargo-nextest's versions.
func rustToolchain(dir string) string {
	var parts []string
	for _, argv := range [][]string{{"rustc", "--version"}, {"cargo", "nextest", "--version"}} {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir = dir
		if out, err := cmd.Output(); err == nil {
			line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
			parts = append(parts, line)
		}
	}
	return strings.Join(parts, "; ")
}

var cargoPathDep = regexp.MustCompile(`\bpath\s*=\s*"([^"]+)"`)

// rustPathDeps are the manifests and sources of local path dependencies
// outside the module dir (Cargo `path = "../x"`), for the input hash.
func rustPathDeps(dir string) []string {
	var out []string
	seen := map[string]bool{}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != dir && (d.Name() == "target" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != "Cargo.toml" {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		for _, m := range cargoPathDep.FindAllSubmatch(raw, -1) {
			dep := filepath.Clean(filepath.Join(filepath.Dir(p), string(m[1])))
			if _, inside := discover.RelativeTo(dep, dir); inside || seen[dep] {
				continue
			}
			seen[dep] = true
			_ = filepath.WalkDir(dep, func(q string, e fs.DirEntry, err error) error {
				if err == nil && e.IsDir() && q != dep && (e.Name() == "target" || strings.HasPrefix(e.Name(), ".")) {
					return filepath.SkipDir
				}
				if err == nil && !e.IsDir() && (strings.HasSuffix(q, ".rs") || e.Name() == "Cargo.toml") {
					out = append(out, q)
				}
				return nil
			})
		}
		return nil
	})
	return out
}
