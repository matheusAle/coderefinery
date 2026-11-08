// Package cli is the new command surface of docs/design-cli.md §2: the
// global flags (--root --config --set --json --verbose --quiet), one flag
// parser, the exit-code table and the registered commands. The old
// commands (crap, dry, mutate, test, tests, react) keep their own parsers
// beside it until the Phase 2 cut; cmd/coderefinery sends a command line
// here when Handles says it names a new command.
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

	"github.com/matheusAle/coderefinery/internal/config"
	"github.com/matheusAle/coderefinery/internal/measure"
)

// Exit codes (§2.7), the same for every command.
const (
	ExitOK        = 0 // ok; no unaccepted finding at or over a threshold
	ExitError     = 1 // usage, config, git or internal error
	ExitCannot    = 2 // cannot measure: a test or build failed, no results, a tool missing
	ExitGate      = 3 // gate failed (diff: a regression)
	ExitNotJudged = 4 // a layer listed in gate.require is missing or stale
)

// Env is what the binary passes in.
type Env struct {
	Version string
	Mutator measure.Mutator // the mutate engine, nil until wired
	Getwd   func() (string, error)
}

// Globals are the global flags.
type Globals struct {
	Root        string // absolute
	ConfigPath  string
	ConfigGiven bool
	Sets        []string
	JSON        bool
	Verbose     bool
	Quiet       bool
}

// command is one registered command.
type command struct {
	name  string
	usage string
	flags []Flag
	run   func(ctx context.Context, c *Context) int
}

// Context is a parsed invocation.
type Context struct {
	Globals
	Env            Env
	Config         config.Config
	Flags          map[string]string // command flags given, by name ("true" for booleans)
	Positionals    []string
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
)

// Flag is one flag of a command or a global one.
type Flag struct {
	Name    string // without dashes
	Kind    Kind
	Default string // Optional: the value when bare
}

var globalFlags = []Flag{{Name: "root", Kind: Value}, {Name: "config", Kind: Value}, {Name: "set", Kind: List},
	{Name: "json", Kind: Bool}, {Name: "verbose", Kind: Bool}, {Name: "quiet", Kind: Bool}}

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

// parse splits args into globals, the command, its flags and positionals.
// Flags may come before or after the command.
func parse(args []string) (g Globals, cmd *command, flags map[string]string, sets []string, pos []string, help bool, err error) {
	flags = map[string]string{}
	var given = map[string]string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if a == "-h" || a == "--help" {
			help = true
			continue
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			if cmd == nil {
				if cmd = registry[a]; cmd == nil {
					return g, nil, nil, nil, nil, false, &usageError{fmt.Sprintf("unknown command %q", a)}
				}
				continue
			}
			pos = append(pos, a)
			continue
		}
		if !strings.HasPrefix(a, "--") {
			return g, cmd, nil, nil, nil, false, &usageError{"unknown flag " + a}
		}
		name, value, hasValue := strings.Cut(a[2:], "=")
		f, global := find(globalFlags, name)
		if !global && cmd != nil {
			var ok bool
			if f, ok = find(cmd.flags, name); !ok {
				return g, cmd, nil, nil, nil, false, &usageError{"unknown flag --" + name}
			}
		} else if !global {
			return g, cmd, nil, nil, nil, false, &usageError{"unknown flag --" + name}
		}
		switch f.Kind {
		case Bool:
			if hasValue {
				return g, cmd, nil, nil, nil, false, &usageError{"--" + name + " takes no value"}
			}
			value = "true"
		case Optional:
			if !hasValue {
				value = f.Default
			}
		case Value, List:
			if !hasValue {
				if i+1 >= len(args) {
					return g, cmd, nil, nil, nil, false, &usageError{"--" + name + " needs a value"}
				}
				i++
				value = args[i]
			}
		}
		if f.Kind == List && name == "set" {
			sets = append(sets, value)
			continue
		}
		if global {
			given[name] = value
		} else {
			flags[name] = value
		}
	}
	g.Root, g.ConfigPath = given["root"], given["config"]
	g.ConfigGiven = g.ConfigPath != ""
	g.JSON, g.Verbose, g.Quiet = given["json"] == "true", given["verbose"] == "true", given["quiet"] == "true"
	if g.Verbose && g.Quiet {
		return g, cmd, nil, nil, nil, false, &usageError{"--verbose and --quiet exclude each other"}
	}
	return g, cmd, flags, sets, pos, help, nil
}

// Main runs a new command and returns its exit code.
func Main(args []string, env Env, stdout, stderr io.Writer) int {
	g, cmd, flags, sets, pos, help, err := parse(args)
	if err != nil {
		return fail(stderr, err, cmd)
	}
	if cmd == nil {
		return fail(stderr, &usageError{"no command"}, nil)
	}
	if help {
		fmt.Fprint(stdout, cmd.usage+globalUsage)
		return ExitOK
	}
	getwd := env.Getwd
	if getwd == nil {
		getwd = os.Getwd
	}
	if g.Root == "" {
		if g.Root, err = getwd(); err != nil {
			return fail(stderr, err, nil)
		}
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
	warnUnignored(g.Root, stderr)
	return cmd.run(context.Background(), &Context{Globals: g, Env: env, Config: cfg, Flags: flags, Positionals: pos,
		Stdout: stdout, Stderr: stderr})
}

// fail prints the one error line (and for a usage error the help pointer).
func fail(stderr io.Writer, err error, cmd *command) int {
	fmt.Fprintf(stderr, "coderefinery: %v\n", err)
	var ue *usageError
	if errors.As(err, &ue) && cmd != nil {
		fmt.Fprintf(stderr, "Run \"coderefinery %s --help\" for its flags.\n", cmd.name)
	}
	return ExitError
}

const globalUsage = `
Global flags:
  --root PATH        project root (default: the current directory); outputs go to <root>/.coderefinery/
  --config FILE      config file (default: <root>/.coderefinery/config.json; absent = defaults)
  --set KEY=VALUE    override one config key, e.g. --set thresholds.crap=8 (repeatable)
  --json             print one JSON document on stdout instead of text
  --verbose          print each command run
  --quiet            print only results and errors (no test output)
  -h, --help         print this help

Exit status: 0 ok; 1 usage, config, git or internal error; 2 cannot measure (a test
or build failed, the runner wrote no results, or a tool is missing; other modules
are still stored); 3 gate failed; 4 a layer gate.require lists is missing.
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
