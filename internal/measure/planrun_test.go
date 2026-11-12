package measure

// A minimal run of one language plan, the way measure runs it (prepare,
// steps in the module dir, collect, results, coverage, footprints), so each
// plan is tested end to end on a fixture without the store.

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/testresult"
)

type planRun struct {
	plan   *Plan
	env    Env
	failed bool // a non-optional step exited non-zero
	output string
	run    *testresult.Run
	cov    *Coverage
	doc    *footprint.Doc
}

// fixturePath is a repo fixture dir.
func fixturePath(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("..", "..", "fixtures", name))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// copyProject copies src into dst (created), linking the named top-level
// entries (node_modules, .venv) instead of copying them.
func copyProject(t *testing.T, src, dst string, linked ...string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		for _, l := range linked {
			if rel == l {
				if d.IsDir() || d.Type()&fs.ModeSymlink != 0 {
					real, err := filepath.EvalSymlinks(p)
					if err != nil {
						return err
					}
					if err := os.Symlink(real, target); err != nil {
						return err
					}
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
			}
		}
		if rel != "." && (d.Name() == ".metrics" || d.Name() == ".coderefinery" || d.Name() == "target" || d.Name() == "node_modules") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			return nil
		case d.IsDir():
			return os.MkdirAll(target, 0o777)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o666)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// moduleFiles is the module's source files of lang (build output and
// dependencies left out), absolute and sorted.
func moduleFiles(dir, lang string) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != dir && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || d.Name() == "target") {
				return filepath.SkipDir
			}
			return nil
		}
		if discover.LanguageOf(p) == lang && !discover.IsTestFile(p) {
			out = append(out, p)
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// planEnv is the Env of the module at rel under root.
func planEnv(root, lang, rel string, level Level) Env {
	root = discover.Resolve(root)
	dir := filepath.Join(root, filepath.FromSlash(rel))
	if rel == "." {
		dir = root
	}
	return Env{Root: root, Out: filepath.Join(root, ".coderefinery", "work", "raw", filepath.FromSlash(Slug(lang, rel))),
		Module: Module{Lang: lang, Dir: dir, Rel: rel, Files: moduleFiles(dir, lang)}, Level: level}
}

// runPlan builds and runs a plan; a Hint skips the test (missing toolchain).
func runPlan(t *testing.T, l Language, env Env) planRun {
	t.Helper()
	p, err := l.Plan(env)
	if err != nil {
		t.Fatal(err)
	}
	if p.Hint != "" {
		t.Skipf("%s toolchain not available: %s", l.Name(), p.Hint)
	}
	return runBuiltPlan(t, p, env)
}

// runBuiltPlan runs a plan the way measure does (prepare, steps in the
// module dir, collect) and reads its results, coverage and footprints.
func runBuiltPlan(t *testing.T, p *Plan, env Env) planRun {
	t.Helper()
	var err error
	r := planRun{plan: p, env: env}
	if err := os.MkdirAll(env.Out, 0o777); err != nil {
		t.Fatal(err)
	}
	if p.Prepare != nil {
		if err := p.Prepare(); err != nil {
			t.Fatalf("prepare: %v", err)
		}
	}
	var log bytes.Buffer
	for _, s := range p.Steps {
		cmd := exec.Command(s.Argv[0], s.Argv[1:]...)
		cmd.Dir = env.Module.Dir
		cmd.Env = append(os.Environ(), s.Env...)
		cmd.Stderr = &log
		cmd.Stdout = &log
		var sink *os.File
		if s.Stdout != "" {
			if sink, err = os.Create(s.Stdout); err != nil {
				t.Fatal(err)
			}
			cmd.Stdout = sink
		}
		err := cmd.Run()
		if sink != nil {
			sink.Close()
		}
		if err != nil && !s.Optional {
			r.failed = true
		}
	}
	r.output = log.String()
	if p.Collect != nil {
		_ = p.Collect()
	}
	if p.LoadResults != nil {
		r.run, err = p.LoadResults()
	} else {
		r.run, err = testresult.Load(p.Results, env.Module.Dir, p.Tool)
		if err == nil {
			r.run.Rebase(env.Module.Rel)
		}
	}
	if err != nil {
		t.Fatalf("results: %v\n%s", err, r.output)
	}
	if p.Coverage != nil {
		if r.cov, err = p.Coverage(); err != nil {
			t.Fatalf("coverage: %v\n%s", err, r.output)
		}
	}
	if env.Level.PerTest && p.Footprints != nil {
		if r.doc, err = p.Footprints(); err != nil {
			t.Fatalf("footprints: %v\n%s", err, r.output)
		}
	}
	return r
}

func caseIDs(r *testresult.Run) []string {
	var out []string
	for _, c := range r.Cases {
		if !c.Parent {
			out = append(out, c.ID)
		}
	}
	return out
}

// sortedIDs is a run's leaf case ids, sorted.
func sortedIDs(r *testresult.Run) []string {
	ids := caseIDs(r)
	sort.Strings(ids)
	return ids
}

func covKeys(c *Coverage) []string {
	var out []string
	for k := range c.Files {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func unitIDsOf(us []footprint.Unit) []string {
	out := make([]string, len(us))
	for i, u := range us {
		out[i] = u.ID
	}
	sort.Strings(out)
	return out
}

// requireTools skips when a command is missing, or is only a version
// manager's shim with no version selected for the test's directory (asdf
// exits 126 with "No version is set for command"), which is as good as
// missing.
func requireTools(t *testing.T, names ...string) {
	t.Helper()
	if testing.Short() {
		t.Skip("runs a real test suite")
	}
	dir := t.TempDir()
	for _, n := range names {
		path, err := exec.LookPath(n)
		if err != nil {
			t.Skipf("no %s on PATH", n)
		}
		probe := exec.Command(path, "--version")
		probe.Dir = dir
		out, _ := probe.CombinedOutput()
		if strings.Contains(string(out), "No version is set for command") {
			t.Skipf("%s is a version-manager shim with no version selected", n)
		}
	}
}

// TestMain lets the test binary stand in for coderefinery as the Go
// footprint collector's `go test -exec` wrapper (`<exe> __go-exec`).
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == footprint.GoExecCommand {
		os.Exit(footprint.GoExec(os.Args[2:], os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}
