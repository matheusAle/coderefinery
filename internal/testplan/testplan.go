// Package testplan holds what a test command is made of: the argument
// vector a mutation worker runs (Command), the runners' test selectors
// (selectors.go), and the marker lookup and quoting their builders share.
// It decides no command: every command is a measure call's (design-monorepo
// §4.4).
package testplan

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/matheusAle/coderefinery/internal/discover"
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

// Nearest is runner.nearest: the first dir from start (a file's parent)
// up to stop that holds marker as a file; "" when none.
func Nearest(start, marker, stop string) string {
	current := start
	if !discover.IsDir(start) {
		current = filepath.Dir(start)
	}
	stop = discover.Resolve(stop)
	current = discover.Resolve(current)
	for {
		if discover.IsFile(filepath.Join(current, marker)) {
			return current
		}
		parent := filepath.Dir(current)
		if current == stop || parent == current {
			return ""
		}
		current = parent
	}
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
