// Package matrix reads the harness's case matrices (harness/matrix.txt for
// cmd/compare, harness/oracle.txt for cmd/oracle) and expands the command
// templates both programs run.
package matrix

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// Case is one (tool, fixture, variant) row of a matrix.
type Case struct {
	Tool    string // coderefinery subcommand: crap, dry, mutate
	Fixture string
	Variant string
	Args    []string
}

// Name is "<tool>/<fixture>/<variant>".
func (c Case) Name() string { return c.Tool + "/" + c.Fixture + "/" + c.Variant }

// WithMutateArgs appends extra to a mutate case's args (other tools unchanged).
func (c Case) WithMutateArgs(extra []string) Case {
	if c.Tool != "mutate" || len(extra) == 0 {
		return c
	}
	c.Args = append(append([]string(nil), c.Args...), extra...)
	return c
}

var upstreamNames = map[string]string{"crap": "crapper", "dry": "dryer", "mutate": "mutator"}

// UpstreamTool is the upstream program behind a coderefinery tool name
// (crap → crapper, dry → dryer, mutate → mutator); "" for an unknown tool.
func UpstreamTool(tool string) string { return upstreamNames[tool] }

// Load reads a matrix file. Syntax, one entry per line:
//
//	fixtures <name> <name> ...               names that "*" expands to
//	<tool> <fixture|a,b,...|*> <variant> [args...]   args are shell-quoted words
//
// Blank lines and lines starting with '#' are ignored.
func Load(path string) ([]Case, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var fixtures []string
	var cases []Case
	sc := bufio.NewScanner(f)
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		words, err := SplitWords(text)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %v", path, line, err)
		}
		if words[0] == "fixtures" {
			fixtures = append(fixtures, words[1:]...)
			continue
		}
		if len(words) < 3 {
			return nil, fmt.Errorf("%s:%d: want <tool> <fixture> <variant> [args...]", path, line)
		}
		if _, ok := upstreamNames[words[0]]; !ok {
			return nil, fmt.Errorf("%s:%d: unknown tool %q (want crap, dry or mutate)", path, line, words[0])
		}
		targets := strings.Split(words[1], ",")
		if words[1] == "*" {
			if len(fixtures) == 0 {
				return nil, fmt.Errorf("%s:%d: '*' used before a fixtures line", path, line)
			}
			targets = fixtures
		}
		for _, fx := range targets {
			if fx == "" {
				return nil, fmt.Errorf("%s:%d: empty fixture name in %q", path, line, words[1])
			}
			cases = append(cases, Case{Tool: words[0], Fixture: fx, Variant: words[2], Args: words[3:]})
		}
	}
	return cases, sc.Err()
}

// SplitWords splits a line into shell-like words: whitespace separated,
// with '...' and "..." quoting and backslash escapes outside single quotes.
func SplitWords(s string) ([]string, error) {
	var words []string
	var cur strings.Builder
	inWord := false
	var quote rune
	escaped := false
	for _, r := range s {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped = false
		case quote == '\'':
			if r == '\'' {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case quote == '"':
			if r == '"' {
				quote = 0
			} else if r == '\\' {
				escaped = true
			} else {
				cur.WriteRune(r)
			}
		case r == '\\':
			escaped = true
			inWord = true
		case r == '\'' || r == '"':
			quote = r
			inWord = true
		case r == ' ' || r == '\t':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 || escaped {
		return nil, fmt.Errorf("unterminated quote or escape in %q", s)
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words, nil
}

// ExpandTemplate turns a command template into argv. A word that is exactly
// {args} becomes the case's arguments; {tool}, {upstream_tool}, {upstream},
// {repo_root}, {fixture} and {variant} are substituted inside any word.
func ExpandTemplate(tmpl string, c Case, repoRoot string) ([]string, error) {
	words, err := SplitWords(tmpl)
	if err != nil {
		return nil, err
	}
	repl := strings.NewReplacer(
		"{tool}", c.Tool,
		"{upstream_tool}", upstreamNames[c.Tool],
		"{upstream}", repoRoot+"/upstream",
		"{repo_root}", repoRoot,
		"{fixture}", c.Fixture,
		"{variant}", c.Variant,
	)
	var argv []string
	for _, w := range words {
		if w == "{args}" {
			argv = append(argv, c.Args...)
			continue
		}
		if strings.Contains(w, "{args}") {
			return nil, fmt.Errorf("{args} must be a word of its own in %q", tmpl)
		}
		argv = append(argv, repl.Replace(w))
	}
	if len(argv) == 0 {
		return nil, fmt.Errorf("empty command template")
	}
	return argv, nil
}

// Filter keeps the cases whose tool, fixture and variant are in the comma
// lists ("" or "all" matches everything).
func Filter(cases []Case, tools, fixtures, variants string) []Case {
	var out []Case
	for _, c := range cases {
		if InList(tools, c.Tool) && InList(fixtures, c.Fixture) && InList(variants, c.Variant) {
			out = append(out, c)
		}
	}
	return out
}

// InList reports whether v is in the comma list ("" or "all" matches anything).
func InList(list, v string) bool {
	if list == "" || list == "all" {
		return true
	}
	for _, item := range strings.Split(list, ",") {
		if strings.TrimSpace(item) == v {
			return true
		}
	}
	return false
}
