package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"coderefinery/harness/internal/matrix"
)

// suiteCall is a fixture's measure call (harness/suites.txt): the project,
// the suite and the test command after `--`; a nil Command means the
// fixture has no call.
type suiteCall struct {
	Project, Suite string
	Command        []string
}

// args are the call's measure arguments, the command last.
func (c suiteCall) args() []string {
	return append([]string{"--project", c.Project, "--suite", c.Suite, "--"}, c.Command...)
}

// loadSuites reads harness/suites.txt: one call per fixture.
func loadSuites(path string) (map[string]suiteCall, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]suiteCall{}
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		words, err := matrix.SplitWords(line)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %v", path, n, err)
		}
		if len(words) < 4 {
			return nil, fmt.Errorf("%s:%d: want <fixture> <project> <suite> <command...>", path, n)
		}
		if _, dup := out[words[0]]; dup {
			return nil, fmt.Errorf("%s:%d: fixture %s listed twice", path, n, words[0])
		}
		c := suiteCall{Project: words[1], Suite: words[2]}
		if !(len(words) == 4 && words[3] == "-") {
			c.Command = words[3:]
		}
		out[words[0]] = c
	}
	return out, sc.Err()
}

// callOf is the measure call of a case: the fixture's, with the
// upstream-coverage variant's shell command run opaque in its place.
func callOf(suites map[string]suiteCall, fixture, testCommand string) (suiteCall, error) {
	c, ok := suites[fixture]
	if !ok {
		return suiteCall{}, fmt.Errorf("fixture %s has no measure call in harness/suites.txt", fixture)
	}
	if testCommand != "" {
		c.Command = []string{"sh", "-c", testCommand}
	}
	return c, nil
}
