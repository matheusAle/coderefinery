package measure

// Plan.Select per language (impact mode, docs/design-cli.md §4.4 step 3):
// the runner arguments that run only the selected tests, built from the
// same selectors mutant narrowing uses (internal/testplan).

import (
	_ "embed"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/matheusAle/coderefinery/internal/impact"
	"github.com/matheusAle/coderefinery/internal/testplan"
)

//go:embed python/coderefinery_select.py
var pythonSelectPlugin []byte

// pytestSelectPlugin is the selection plugin's module name.
const pytestSelectPlugin = "coderefinery_select"

// pythonSelect loads the selection plugin (collection stays whole, only the
// selected items run) on the run step; ids and files are rootdir-relative
// (the module dir).
func pythonSelect(p *Plan, env Env, dir string, keys, files []string) {
	args, selEnv, write := pytestSelect(dir, env.Out, modulePrefix(env.Module.Rel), keys, files)
	prepare := p.Prepare
	p.Prepare = func() error {
		if err := prepare(); err != nil {
			return err
		}
		return write()
	}
	run := &p.Steps[0]
	run.Argv = append(run.Argv, args...)
	run.Env = append(run.Env, selEnv...)
}

// pytestSelect is the selection plugin's pytest arguments and environment
// (the plugin's import path is the caller's), and write, which installs
// the plugin in dir and the selection under out: keys and files are
// canonical ids and test files, made rootdir-relative by trimming prefix.
func pytestSelect(dir, out, prefix string, keys, files []string) (args, env []string, write func() error) {
	trim := func(list []string) []string {
		out := make([]string, len(list))
		for i, s := range list {
			out[i] = strings.TrimPrefix(s, prefix)
		}
		return out
	}
	selection := filepath.Join(out, "select.json")
	write = func() error {
		raw, err := json.Marshal(map[string][]string{"ids": trim(keys), "files": trim(files)})
		if err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o777); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, pytestSelectPlugin+".py"), pythonSelectPlugin, 0o666); err != nil {
			return err
		}
		return os.WriteFile(selection, raw, 0o666)
	}
	return pytestPlugins(pytestSelectPlugin), []string{"CODEREFINERY_SELECT=" + selection}, write
}

// goTestFunc is a top-level test, example or fuzz target declaration.
var goTestFunc = regexp.MustCompile(`(?m)^func ((?:Test|Example|Fuzz)[\p{L}\p{N}_]*)\(`)

// goSelect adds -run with the top-level names of the ids and of every test
// function the files declare, before the package pattern.
func goSelect(p *Plan, env Env, keys, files []string) {
	ids := append([]string(nil), keys...)
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(env.Root, filepath.FromSlash(f)))
		if err != nil {
			continue
		}
		for _, m := range goTestFunc.FindAllStringSubmatch(string(data), -1) {
			ids = append(ids, f+"::"+m[1])
		}
	}
	args := testplan.GoRunArgs(ids)
	if args == nil {
		args = []string{"-run", "^$"}
	}
	for i := range p.Steps {
		argv := p.Steps[i].Argv
		if len(argv) > 2 && argv[0] == "go" && argv[1] == "test" {
			last := len(argv) - 1
			p.Steps[i].Argv = append(append(append([]string(nil), argv[:last]...), args...), argv[last])
		}
	}
}

// nodeSelect passes the test files (module-relative; Jest takes regexps)
// first on every test run step: after npm test's "--", or after "run".
// Without whole files to run, --testNamePattern keeps only the selected
// titles (a regexp of the leaf titles: a superset when titles repeat). The
// runners match it against the describe path and the title joined by
// spaces: an empty title (dropped from the id, whose last part is then its
// describe) leaves a trailing space, and one outside any describe an empty
// name (an id that is the file alone).
func nodeSelect(p *Plan, env Env, keys, files []string) {
	ids := append([]string(nil), keys...)
	for _, f := range files {
		ids = append(ids, f+"::")
	}
	filters := testplan.NodeTestFiles(p.Tool, env.Module.Rel, ids)
	if len(filters) == 0 {
		return
	}
	if len(files) == 0 {
		titles := map[string]bool{}
		for _, k := range keys {
			parts := strings.Split(k, "::")
			if len(parts) == 1 {
				titles["^"] = true
				continue
			}
			titles[regexp.QuoteMeta(parts[len(parts)-1])] = true
		}
		names := make([]string, 0, len(titles))
		for t := range titles {
			names = append(names, t)
		}
		sort.Strings(names)
		filters = append(filters, "--testNamePattern=("+strings.Join(names, "|")+") ?$")
	}
	for i := range p.Steps {
		argv := p.Steps[i].Argv
		at := -1
		for k, a := range argv {
			if a == "--" || a == "run" {
				at = k + 1
				break
			}
		}
		if at < 0 {
			continue
		}
		p.Steps[i].Argv = append(append(append([]string(nil), argv[:at]...), filters...), argv[at:]...)
	}
}

// javaSelect is Surefire's -Dtest: Class#m1+m2 for selected methods of a
// plain test id (<file>::<Class>::<method>), the whole class for a test
// file and for ids it cannot name a method of (nested classes, parameters).
func javaSelect(p *Plan, keys, files []string) {
	whole := map[string]bool{}
	methods := map[string][]string{}
	for _, f := range files {
		whole[strings.TrimSuffix(filepath.Base(f), ".java")] = true
	}
	for _, k := range keys {
		parts := strings.Split(k, "::")
		class := strings.TrimSuffix(filepath.Base(parts[0]), ".java")
		if len(parts) != 3 || strings.ContainsAny(parts[1]+parts[2], "$([ ") || parts[1] != class {
			if args := testplan.JavaTestArgs([]string{k}); args != nil {
				whole[strings.TrimPrefix(args[0], "-Dtest=")] = true
			}
			continue
		}
		methods[class] = append(methods[class], parts[2])
	}
	var specs []string
	for class := range whole {
		specs = append(specs, class)
	}
	for class, ms := range methods {
		if !whole[class] {
			sort.Strings(ms)
			specs = append(specs, class+"#"+strings.Join(ms, "+"))
		}
	}
	if len(specs) == 0 || len(p.Steps) == 0 {
		return
	}
	sort.Strings(specs)
	p.Steps[0].Argv = append(p.Steps[0].Argv, "-Dtest="+strings.Join(specs, ","), "-Dsurefire.failIfNoSpecifiedTests=false")
}

// rustSelect is a nextest filterset: the ids' names, every test of an
// integration test file (its binary) and of a source file's inline tests
// (its module path), on the nextest step.
func rustSelect(p *Plan, env Env, keys, files []string) {
	var parts []string
	if args := testplan.RustFilterArgs(keys); args != nil {
		parts = append(parts, args[1])
	}
	for _, f := range files {
		rel := strings.TrimPrefix(f, modulePrefix(env.Module.Rel))
		if strings.HasPrefix(rel, "tests/") || strings.Contains(rel, "/tests/") {
			parts = append(parts, "binary(="+strings.TrimSuffix(filepath.Base(rel), ".rs")+")")
			continue
		}
		if mod := impact.RustModulePath(rel); mod != "" {
			parts = append(parts, "test(/^"+regexp.QuoteMeta(mod)+"::/)")
		} else {
			parts = append(parts, "kind(lib)")
		}
	}
	if len(parts) == 0 {
		return
	}
	for i := range p.Steps {
		if strings.Contains(strings.Join(p.Steps[i].Argv, " "), "nextest") {
			p.Steps[i].Argv = append(p.Steps[i].Argv, "-E", strings.Join(parts, " | "))
			break
		}
	}
}
