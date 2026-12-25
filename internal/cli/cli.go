// Package cli is the command surface of docs/design-cli.md §2: the global
// flags (--root --config --set --json --verbose --quiet), one flag parser,
// the exit-code table and the registered commands (measure, assay, refine,
// history, decide, export); cmd/coderefinery sends a command line here when
// Handles says it names one.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// Env is what the binary passes in.
type Env struct {
	Version string
	Mutator measure.Mutator    // the mutate engine, nil until wired
	Sites   measure.SiteLister // the mutation sites for measure --mutants --plan, nil until wired
	Getwd   func() (string, error)
	// Context is the commands' context: main cancels it on SIGINT or
	// SIGTERM, which kills the test runs in flight. nil = Background.
	Context context.Context
}

// Globals are the global flags.
type Globals struct {
	Root        string // absolute
	ConfigPath  string
	ConfigGiven bool
	// Store is the store's file, absolute: --store > $CODEREFINERY_STORE >
	// store.path > <root>/.coderefinery/coderefinery.db (storePath).
	Store   string
	Sets    []string
	JSON    bool
	Verbose bool
	Quiet   bool
}

// command is one registered command.
type command struct {
	name  string
	usage string
	flags []Flag
	// takesCommand: the arguments after -- are a command to run (measure),
	// not positionals.
	takesCommand bool
	run          func(ctx context.Context, c *Context) int
}

// Context is a parsed invocation.
type Context struct {
	Globals
	Env         Env
	Config      config.Config
	Flags       map[string]string   // command flags given, by name ("true" for booleans; a list flag's last value)
	Lists       map[string][]string // every value of a List or OptionalList flag, in order ("" for a bare one)
	Positionals []string
	// Command is the argv after -- of a command that takes one (measure).
	Command        []string
	Stdout, Stderr io.Writer
}

var registry = map[string]*command{}

func register(c *command) { registry[c.name] = c }

// Kind is how a flag takes its value.
type Kind int

// Flag kinds.
const (
	Bool     Kind = iota // --x
	Value                // --x V or --x=V
	Optional             // --x or --x=V (Default when bare)
	List                 // --x V, repeatable
	// OptionalList is --x, --x=K=V or --x K=V (the next argument when it
	// holds "=" and is not a flag), repeatable: measure's --gate.
	OptionalList
)

// Flag is one flag of a command or a global one.
type Flag struct {
	Name    string // without dashes
	Kind    Kind
	Default string // Optional: the value when bare
}

var globalFlags = []Flag{{Name: "root", Kind: Value}, {Name: "config", Kind: Value}, {Name: "store", Kind: Value},
	{Name: "set", Kind: List}, {Name: "json", Kind: Bool}, {Name: "verbose", Kind: Bool}, {Name: "quiet", Kind: Bool}}

func find(flags []Flag, name string) (Flag, bool) {
	for _, f := range flags {
		if f.Name == name {
			return f, true
		}
	}
	return Flag{}, false
}

// Handles is whether args (after any global flags) name a new command.
func Handles(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") || a == "--" {
			_, ok := registry[a]
			return ok
		}
		name, _, hasValue := strings.Cut(a[2:], "=")
		f, ok := find(globalFlags, name)
		if !ok {
			return false
		}
		if (f.Kind == Value || f.Kind == List) && !hasValue {
			i++
		}
	}
	return false
}

// usageError is a bad command line (exit 1).
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

// parsed is a split command line.
type parsed struct {
	g          Globals
	storeGiven bool // --store was given (g.Store is its value until Main resolves it)
	cmd        *command
	flags      map[string]string
	lists      map[string][]string
	sets       []string
	pos        []string
	argv       []string // after --
	help       bool
}

// parse splits args into globals, the command, its flags, positionals and
// what follows --. Flags may come before or after the command.
func parse(args []string) (p parsed, err error) {
	p.flags, p.lists = map[string]string{}, map[string][]string{}
	var given = map[string]string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			p.argv = append([]string{}, args[i+1:]...)
			break
		}
		if a == "-h" || a == "--help" {
			p.help = true
			continue
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			if p.cmd == nil {
				if p.cmd = registry[a]; p.cmd == nil {
					return p, &usageError{fmt.Sprintf("unknown command %q", a)}
				}
				continue
			}
			p.pos = append(p.pos, a)
			continue
		}
		if !strings.HasPrefix(a, "--") {
			return p, &usageError{"unknown flag " + a}
		}
		name, value, hasValue := strings.Cut(a[2:], "=")
		f, global := find(globalFlags, name)
		if !global && p.cmd != nil {
			var ok bool
			if f, ok = find(p.cmd.flags, name); !ok {
				return p, &usageError{"unknown flag --" + name}
			}
		} else if !global {
			return p, &usageError{"unknown flag --" + name}
		}
		switch f.Kind {
		case Bool:
			if hasValue {
				return p, &usageError{"--" + name + " takes no value"}
			}
			value = "true"
		case Optional:
			if !hasValue {
				value = f.Default
			}
		case OptionalList:
			if next := i + 1; !hasValue && next < len(args) && !strings.HasPrefix(args[next], "-") && strings.Contains(args[next], "=") {
				i, value = next, args[next]
			}
		case Value, List:
			if !hasValue {
				if i+1 >= len(args) {
					return p, &usageError{"--" + name + " needs a value"}
				}
				i++
				value = args[i]
			}
		}
		switch {
		case name == "set":
			p.sets = append(p.sets, value)
		case global:
			given[name] = value
		default:
			p.flags[name] = value
			if f.Kind == List || f.Kind == OptionalList {
				p.lists[name] = append(p.lists[name], value)
			}
		}
	}
	p.g.Root, p.g.ConfigPath = given["root"], given["config"]
	p.g.ConfigGiven = p.g.ConfigPath != ""
	p.g.Store, p.storeGiven = given["store"]
	p.g.JSON, p.g.Verbose, p.g.Quiet = given["json"] == "true", given["verbose"] == "true", given["quiet"] == "true"
	if p.g.Verbose && p.g.Quiet {
		return p, &usageError{"--verbose and --quiet exclude each other"}
	}
	if p.storeGiven && p.g.Store == "" {
		return p, &usageError{"--store needs a path"}
	}
	return p, nil
}

// EnvStore names the store when --store does not (design-cli §2.1).
const EnvStore = "CODEREFINERY_STORE"

// storePath is the store's file, absolute (design-cli §3.2): --store, else
// $CODEREFINERY_STORE (both relative to the working directory, as paths
// typed in a shell are), else store.path (relative to the root, as the
// committed config is), whose default is .coderefinery/coderefinery.db.
func storePath(flag, env, configured, root, cwd string) string {
	in := func(base, path string) string {
		if filepath.IsAbs(path) {
			return filepath.Clean(path)
		}
		return filepath.Join(base, path)
	}
	switch {
	case flag != "":
		return in(cwd, flag)
	case env != "":
		return in(cwd, env)
	}
	return in(root, configured)
}

// Main runs a new command and returns its exit code.
func Main(args []string, env Env, stdout, stderr io.Writer) int {
	p, err := parse(args)
	g, cmd, sets := p.g, p.cmd, p.sets
	if err != nil {
		return fail(stderr, err, cmd)
	}
	if cmd == nil {
		return fail(stderr, &usageError{"no command"}, nil)
	}
	if p.help {
		fmt.Fprint(stdout, cmd.usage+globalUsage)
		return report.ExitOK
	}
	if !cmd.takesCommand { // -- only ends the flags
		p.pos, p.argv = append(p.pos, p.argv...), nil
	}
	getwd := env.Getwd
	if getwd == nil {
		getwd = os.Getwd
	}
	cwd, err := getwd()
	if err != nil {
		return fail(stderr, err, nil)
	}
	if g.Root == "" {
		g.Root = cwd
	}
	if g.Root, err = filepath.Abs(g.Root); err != nil {
		return fail(stderr, err, nil)
	}
	if info, err := os.Stat(g.Root); err != nil || !info.IsDir() {
		return fail(stderr, &usageError{"--root " + g.Root + " is not a directory"}, nil)
	}
	if !g.ConfigGiven {
		g.ConfigPath = config.Path(g.Root)
	}
	cfg, err := config.Load(g.ConfigPath, g.ConfigGiven, sets)
	if err != nil {
		return fail(stderr, err, nil)
	}
	g.Sets = sets
	g.Store = storePath(g.Store, os.Getenv(EnvStore), cfg.Store.Path, g.Root, cwd)
	if g.Store == store.DBPath(g.Root) {
		warnUnignored(g.Root, stderr)
	}
	ctx := env.Context
	if ctx == nil {
		ctx = context.Background()
	}
	return cmd.run(ctx, &Context{Globals: g, Env: env, Config: cfg, Flags: p.flags, Lists: p.lists, Positionals: p.pos,
		Command: p.argv, Stdout: stdout, Stderr: stderr})
}

// fail prints the one error line (and for a usage error the help pointer).
func fail(stderr io.Writer, err error, cmd *command) int {
	fmt.Fprintf(stderr, "coderefinery: %v\n", err)
	var ue *usageError
	if errors.As(err, &ue) && cmd != nil {
		fmt.Fprintf(stderr, "Run \"coderefinery %s --help\" for its flags.\n", cmd.name)
	}
	return report.ExitError
}

const globalUsage = `
Global flags:
  --root PATH        project root (default: the current directory); outputs go to <root>/.coderefinery/
  --config FILE      config file (default: <root>/.coderefinery/config.json; absent = defaults)
  --store PATH       the store every command reads and writes (default: $CODEREFINERY_STORE,
                     else config store.path, else <root>/.coderefinery/coderefinery.db)
  --set KEY=VALUE    override one config key, e.g. --set thresholds.crap=8 (repeatable)
  --json             print one JSON document on stdout instead of text
  --verbose          print each command run
  --quiet            print only results and errors (no test output)
  -h, --help         print this help

Exit status: 0 ok; 1 usage, config, git or internal error; 2 cannot measure (a test
or build failed, the runner wrote no results, or a tool is missing; the layers the
call measured and the other suites are still stored); 3 gate failed;
4 a layer gates.require lists is missing (3 wins when both apply).
`

// gitignoreBlock is the .gitignore the skill prescribes (§3.2).
const gitignoreBlock = `coderefinery: .coderefinery/coderefinery.db is not git-ignored; add to .gitignore:
  /.coderefinery/*
  !/.coderefinery/config.json
  !/.coderefinery/history/
  !/.coderefinery/decisions/
`

// warnUnignored prints the .gitignore block when root is in git and the
// store path is not ignored.
func warnUnignored(root string, stderr io.Writer) {
	if _, err := exec.LookPath("git"); err != nil {
		return
	}
	inside := exec.Command("git", "-C", root, "rev-parse", "--is-inside-work-tree")
	if out, err := inside.Output(); err != nil || strings.TrimSpace(string(out)) != "true" {
		return
	}
	check := exec.Command("git", "-C", root, "check-ignore", "-q", "--no-index", ".coderefinery/coderefinery.db")
	if err := check.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			fmt.Fprint(stderr, gitignoreBlock)
		}
	}
}

// intFlag parses an integer flag (ok = false when absent).
func intFlag(c *Context, name string, min int) (int, bool, error) {
	v, ok := c.Flags[name]
	if !ok {
		return 0, false, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < min {
		return 0, true, &usageError{fmt.Sprintf("--%s needs an integer ≥ %d, got %q", name, min, v)}
	}
	return n, true, nil
}

// floatFlag parses a positive number flag.
func floatFlag(c *Context, name string) (float64, bool, error) {
	v, ok := c.Flags[name]
	if !ok {
		return 0, false, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f <= 0 {
		return 0, true, &usageError{fmt.Sprintf("--%s needs a positive number, got %q", name, v)}
	}
	return f, true, nil
}
