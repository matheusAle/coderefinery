// Package testplan holds what a test command is made of: the argument
// vector a mutation worker runs (Command), the runners' test selectors
// (selectors.go), and the file reading and quoting their builders share.
// It decides no command: every command is a measure call's (design-monorepo
// §4.4).
package testplan

import (
	"os"
	"strings"
)

// Command is an argument vector and its extra environment.
type Command struct {
	Argv []string
	Env  []string // extra KEY=VALUE for the child (the family's reporters)
	// Prepare and Collect, when set, run in the caller's process right
	// before and after the command (a measure call's family plan: its
	// generated files, its reports copied into the results).
	Prepare, Collect func() error
}

// Call is a measure call's own command as the mutants schemata engine
// reads it (internal/mutate schemata.go): its runner (runner.Runner.Name:
// "go test", "cargo test", "cargo nextest"), its argv from the program on
// and its leading K=V assignments.
type Call struct {
	Runner    string
	Argv, Env []string
}

// Display is runner.display_command.
func (c Command) Display() string {
	var prefix string
	for _, kv := range c.Env {
		prefix += ShellQuote(kv) + " "
	}
	quoted := make([]string, len(c.Argv))
	for i, a := range c.Argv {
		quoted[i] = ShellQuote(a)
	}
	return prefix + strings.Join(quoted, " ")
}

// ReadOrEmpty is a file's text, "" when it cannot be read.
func ReadOrEmpty(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(raw)
}

// ShellQuote is shlex.quote.
func ShellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("_@%+=:,./-", c)) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}
