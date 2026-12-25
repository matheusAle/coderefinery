package measure

// What a call's passing tests logged (docs/design-cli.md §2.4, "Logged
// errors"; internal/logged): the output each family's reporter captured per
// test (testresult.Case.Stdout and Stderr), what no test owns (the
// reports' suite output), the records a family's own collector wrote
// (Plan.LogRecords: pytest's warnings, the Jest console hook) and the
// runner's report of failures in its own output (logged.Process). Only
// passing tests count: a failing test already fails the run.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/logged"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testresult"
)

// maxProcessOutput is how much of the runner's own output (its last bytes)
// is read for the failures it reports about the whole run.
const maxProcessOutput = 1 << 20

// callLogs is what the call's tests logged: one entry per (test, kind,
// signature), tests by their canonical ids, locations repo-relative.
// dropped counts the messages past logged.MaxEntries of their test.
func callLogs(env Env, p *Plan, o outcome, tree *Tree) (entries []logged.Entry, dropped int) {
	if o.results == nil {
		return nil, 0
	}
	cases := casesOf(o.results)
	var records []logged.Record
	for _, c := range o.results.Cases {
		if c.Status == testresult.Pass && !c.Parent {
			records = append(records, logged.Captured(p.Tool, c.ID, c.Stdout, c.Stderr)...)
		}
	}
	records = append(records, logged.Captured(p.Tool, logged.SuiteTest, o.results.Stdout, o.results.Stderr)...)
	if p.LogRecords != nil {
		records = append(records, p.LogRecords(o.results)...)
	}
	for _, r := range logged.Process(p.Tool, o.output) {
		if r.Hint != (logged.Hint{}) {
			r.Test = cases.hinted(r.Hint, env.Module.Rel)
		}
		records = append(records, r)
	}
	kept := records[:0]
	for _, r := range records {
		switch c, ok := cases.byID[r.Test]; {
		case r.Test == "" || r.Test == logged.SuiteTest:
			r.Test = logged.SuiteTest
		case !ok: // a test the results do not name: the suite's
			r.Test = logged.SuiteTest
		case c.Status != testresult.Pass:
			continue
		}
		kept = append(kept, r)
	}
	return logged.Collect(kept, logLocator(tree, env.Module.Rel))
}

// storeLogs are entries as store rows.
func storeLogs(entries []logged.Entry) []store.Log {
	out := make([]store.Log, len(entries))
	for i, e := range entries {
		out[i] = store.Log{Test: e.Test, Kind: string(e.Kind), Signature: e.Signature, Sample: e.Sample, File: e.File, Line: e.Line,
			Count: e.Count}
	}
	return out
}

// testCases indexes a run's cases for the records that name a test
// loosely: by id, and by file.
type testCases struct {
	byID   map[string]testresult.Case
	byFile map[string][]testresult.Case
}

func casesOf(r *testresult.Run) testCases {
	tc := testCases{byID: map[string]testresult.Case{}, byFile: map[string][]testresult.Case{}}
	for _, c := range r.Cases {
		tc.byID[c.ID] = c
		tc.byFile[c.File] = append(tc.byFile[c.File], c)
	}
	return tc
}

// named is the id of the case of file whose name is name, as runners spell
// a test's full name: its describe path and title joined by sep (Jest's
// currentTestName: " ", Vitest: " > "), or its title alone. SuiteTest when
// no case, or more than one, has it.
func (tc testCases) named(file, name string, seps ...string) string {
	found := ""
	for _, c := range tc.byFile[file] {
		match := c.Name == name
		for _, sep := range seps {
			match = match || strings.Join(append(append([]string(nil), c.Suite...), c.Name), sep) == name
		}
		if !match {
			continue
		}
		if found != "" && found != c.ID {
			return logged.SuiteTest
		}
		found = c.ID
	}
	if found == "" {
		return logged.SuiteTest
	}
	return found
}

// hinted is the test a runner's report names loosely (a file relative to
// the project dir, a test name), SuiteTest when it names none exactly.
func (tc testCases) hinted(h logged.Hint, project string) string {
	if h.File == "" {
		ids := map[string]bool{}
		for id, c := range tc.byID {
			if c.Name == h.Name {
				ids[id] = true
			}
		}
		if len(ids) == 1 {
			for id := range ids {
				return id
			}
		}
		return logged.SuiteTest
	}
	if h.Name == "" {
		return logged.SuiteTest
	}
	return tc.named(projectPath(project, h.File), h.Name, " > ", " ")
}

// projectPath is a path relative to the project dir as a repo-relative one.
func projectPath(project, p string) string {
	if project == "." || project == "" {
		return path.Clean(filepath.ToSlash(p))
	}
	return path.Clean(project + "/" + filepath.ToSlash(p))
}

// logLocator resolves a path a log names onto a file of the measured tree:
// an absolute path inside the root, a path relative to the project dir or
// to the root, else a path or a bare file name that only one tree file ends
// with (preferring the project's). Files outside the tree (dependencies,
// the runtime, build output) resolve to "".
func logLocator(tree *Tree, project string) logged.Locate {
	root := discover.Resolve(tree.Root)
	cache := map[string]string{}
	return func(p string) string {
		p = filepath.ToSlash(strings.TrimPrefix(p, "file://"))
		if p == "" {
			return ""
		}
		if got, ok := cache[p]; ok {
			return got
		}
		got := ""
		if filepath.IsAbs(p) {
			for _, cand := range []string{p, discover.Resolve(p)} {
				if rel, ok := discover.RelativeTo(cand, root); ok && tree.Blobs[filepath.ToSlash(rel)] != "" {
					got = filepath.ToSlash(rel)
					break
				}
				if rel, ok := discover.RelativeTo(cand, tree.Root); ok && tree.Blobs[filepath.ToSlash(rel)] != "" {
					got = filepath.ToSlash(rel)
					break
				}
			}
		} else {
			for _, cand := range []string{projectPath(project, p), path.Clean(p)} {
				if tree.Blobs[cand] != "" {
					got = cand
					break
				}
			}
			if got == "" {
				got = bySuffix(tree, project, strings.TrimPrefix(path.Clean(p), "./"))
			}
		}
		cache[p] = got
		return got
	}
}

// bySuffix is the one tree file that is p or ends with "/" + p, the
// project's first; "" when none or several.
func bySuffix(tree *Tree, project, p string) string {
	if strings.HasPrefix(p, "../") {
		return ""
	}
	var all, own []string
	for f := range tree.Blobs {
		if f == p || strings.HasSuffix(f, "/"+p) {
			all = append(all, f)
			if inProjectDir(f, project) {
				own = append(own, f)
			}
		}
	}
	switch {
	case len(own) == 1:
		return own[0]
	case len(all) == 1:
		return all[0]
	}
	return ""
}

func inProjectDir(p, project string) bool {
	return project == "." || project == "" || strings.HasPrefix(p, project+"/")
}

// readJSONLines decodes each line of the files matching pattern into a
// new T (a line that does not decode is skipped), files in name order.
func readJSONLines[T any](pattern string) []T {
	matches, _ := filepath.Glob(pattern)
	sort.Strings(matches)
	var out []T
	for _, m := range matches {
		f, err := os.Open(m)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 16<<20)
		for sc.Scan() {
			var v T
			if json.Unmarshal(sc.Bytes(), &v) == nil {
				out = append(out, v)
			}
		}
		f.Close()
	}
	return out
}

// LoggedCounts are a call's entries per kind, for its report: how many
// signatures, how many messages.
type LoggedCounts struct {
	Errors    int `json:"errors"`
	Warnings  int `json:"warnings"`
	Swallowed int `json:"swallowed"`
	Messages  int `json:"messages"` // every message, repeats counted
}

// String is the measure line: "logged in passing tests: 2 errors, 1
// warning, 1 swallowed (5 messages)".
func (c LoggedCounts) String() string {
	return fmt.Sprintf("logged in passing tests: %s, %s, %d swallowed (%s)", plural(c.Errors, "1 error", fmt.Sprintf("%d errors", c.Errors)),
		plural(c.Warnings, "1 warning", fmt.Sprintf("%d warnings", c.Warnings)), c.Swallowed,
		plural(c.Messages, "1 message", fmt.Sprintf("%d messages", c.Messages)))
}

// countLogs counts a run's stored log rows: distinct signatures per kind
// (a signature two tests logged counts once) and every message.
func countLogs(logs []store.Log) LoggedCounts {
	var c LoggedCounts
	seen := map[string]bool{}
	for _, l := range logs {
		c.Messages += l.Count
		if k := l.Kind + "\x00" + l.Signature; !seen[k] {
			seen[k] = true
			switch logged.Kind(l.Kind) {
			case logged.Error:
				c.Errors++
			case logged.Warning:
				c.Warnings++
			case logged.Swallowed:
				c.Swallowed++
			}
		}
	}
	return c
}
