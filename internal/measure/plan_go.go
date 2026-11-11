package measure

// The Go plan: `go test -json` with a count coverprofile over every package
// of the module, and with --per-test the footprint collector of
// docs/design-footprints.md §6b (a process per test through the -exec
// wrapper) on the same run. Coverage keys are import paths, mapped to files
// through go.mod's module path (bug 6 of docs/design-cli.md §6).

import (
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/testplan"
	"github.com/matheusAle/coderefinery/internal/testrun"
)

func init() { Register(golang{}) }

type golang struct{}

func (golang) Name() string { return "go" }

func (golang) Markers() []string { return testplan.Markers["go"] }

func (golang) Plan(env Env) (*Plan, error) {
	dir := env.Module.Dir
	mp := testrun.PlanModule(env.Root, "go", dir, env.Module.Files, env.Out, env.Level.Coverage, env.Level.PerTest)
	p := fromTestrun(env, mp)
	if p.Hint != "" {
		return p, nil
	}
	if out, err := exec.Command("go", "version").Output(); err == nil {
		p.Toolchain = strings.TrimSpace(string(out))
	}
	p.Inputs = goWorkInputs(env.Root, dir)
	p.Mutate = goMutate()
	if env.Level.Coverage && mp.Coverage != "" {
		profile := mp.Coverage
		p.Coverage = func() (*Coverage, error) {
			files, ran, err := footprint.GoCoverage(env.Root, dir, profile)
			if err != nil {
				return nil, err
			}
			return coverageOf("go test -covermode=count", footprint.GranBlock, files, ran), nil
		}
	}
	if p.Footprints != nil {
		p.Select = func(keys, files []string) { goSelect(p, env, keys, files) }
	}
	return p, nil
}

// goWorkInputs is the go.work (and its sum) between the module and the
// root: it decides which local modules the build uses.
func goWorkInputs(root, dir string) []string {
	var out []string
	for cur := filepath.Dir(dir); ; cur = filepath.Dir(cur) {
		for _, name := range []string{"go.work", "go.work.sum"} {
			if p := filepath.Join(cur, name); fileExists(p) {
				out = append(out, p)
			}
		}
		if cur == root || len(cur) <= len(root) || filepath.Dir(cur) == cur {
			return out
		}
	}
}

// goMutate runs the module's tests with -json, narrowed with -run to the
// top-level tests of the selected ids (import path::TestX[/sub]) in their
// packages.
func goMutate() *MutateCommand {
	return &MutateCommand{Tool: "go", GoJSON: true, Selects: true, Command: func(_, _ string, tests []string) testplan.Command {
		argv := []string{"go", "test", "-json", "-count=1"}
		pkgs := testrun.GoPackages(tests)
		if len(pkgs) == 0 {
			return testplan.Command{Argv: append(argv, "./...")}
		}
		return testplan.Command{Argv: append(append(argv, testplan.GoRunArgs(tests)...), pkgs...)}
	}}
}
