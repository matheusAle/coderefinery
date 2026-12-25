package measure

// The Jest family's log capture (logs.go): Jest's reporters do not tell
// which test a console call came from, so a setup hook
// (testrun.JestLogsHook) records each console.error and console.warn with
// the running test. Vitest's JUnit reporter keeps each test's console
// output itself, and both runners' reports of unhandled errors and open
// handles are read from their output (logged.Process).

import (
	"os"
	"path/filepath"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/logged"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/testresult"
	"github.com/coderefinery-dev/coderefinery/internal/testrun"
)

// jestLogs is where a Jest call's log hook lives (under a node_modules
// dir: Jest's code frames skip it), where it writes, and its install.
type jestLogs struct {
	hook, dir string
}

func jestLogsOf(inv runner.Invocation) jestLogs {
	work := jsWork(inv)
	return jestLogs{hook: filepath.Join(work, "node_modules", "coderefinery", "logs.cjs"), dir: filepath.Join(work, "logs")}
}

// install writes the hook and removes what an earlier run recorded.
func (l jestLogs) install() error {
	if err := os.RemoveAll(l.dir); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(l.hook), 0o777); err != nil {
		return err
	}
	return os.WriteFile(l.hook, []byte(testrun.JestLogsHook(l.dir)), 0o666)
}

// jestLogLine is one line of the hook.
type jestLogLine struct {
	Level   string `json:"level"`
	File    string `json:"file"`
	Test    string `json:"test"`
	Message string `json:"message"`
	Stack   string `json:"stack"`
}

// records are the hook's lines as records: each names its test by the
// file and the name Jest gives it (describe titles and the test's, joined
// by spaces); a console.warn is a warning, a console.error what its text
// says.
func (l jestLogs) records(inv runner.Invocation) func(*testresult.Run) []logged.Record {
	root := discover.Resolve(inv.Root)
	return func(r *testresult.Run) []logged.Record {
		cases := casesOf(r)
		var out []logged.Record
		for _, line := range readJSONLines[jestLogLine](filepath.Join(l.dir, "logs-*.jsonl")) {
			test := logged.SuiteTest
			if rel, ok := discover.RelativeTo(discover.Resolve(line.File), root); ok && line.Test != "" {
				test = cases.named(filepath.ToSlash(rel), line.Test, " ")
			}
			kind := logged.Kind("")
			if line.Level == "warn" {
				kind = logged.Warning
			}
			out = append(out, logged.Record{Test: test, Stream: logged.Stderr, Kind: kind, Text: line.Message, Trace: line.Stack})
		}
		return out
	}
}
