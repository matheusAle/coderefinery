package measure

// The pytest family's log capture (logs.go): the JUnit report keeps every
// test's captured log records, stdout and stderr (junit_logging=all, also
// for passing tests), and a plugin writes each warning pytest records with
// its test (pytest_warning_recorded, pytest 6.0+).

import (
	_ "embed"
	"os"
	"path/filepath"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/logged"
	"github.com/coderefinery-dev/coderefinery/internal/runner"
	"github.com/coderefinery-dev/coderefinery/internal/testresult"
)

//go:embed python/coderefinery_logs.py
var pythonLogsPlugin []byte

// pytestLogsPlugin is the log plugin's module name.
const pytestLogsPlugin = "coderefinery_logs"

// pytestLogs is the pytest arguments and environment that capture what
// tests log, the write that installs the plugin into dir (on the run's
// PYTHONPATH) and the reader of its records. versions is the probe's:
// before pytest 6.0 nothing is captured, and an interpreter that does not
// see the run's PYTHONPATH (or one the probe could not run) gets no plugin,
// only the JUnit output (note says which).
func pytestLogs(inv runner.Invocation, dir string, versions map[string]string) (args, env []string, write func() error, read func(*testresult.Run) []logged.Record, note string) {
	if version := versions["pytest"]; !versionAtLeast(version, 6, 0) {
		return nil, nil, nil, nil, "logs: pytest " + version + " captures none (6.0+ does)"
	}
	junit := []string{"-o", "junit_logging=all", "-o", "junit_log_passing_tests=true"}
	if versions["pythonpath"] != "ok" {
		return junit, nil, nil, nil, "logs: the interpreter does not see the run's PYTHONPATH: pytest's recorded warnings are not read (its log records, stdout and stderr are)"
	}
	out := filepath.Join(filepath.Dir(inv.Results), "logs.jsonl")
	write = func() error {
		_ = os.Remove(out)
		if err := os.MkdirAll(dir, 0o777); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, pytestLogsPlugin+".py"), pythonLogsPlugin, 0o666)
	}
	prefix := pytestPrefix(inv)
	read = func(*testresult.Run) []logged.Record {
		var recs []logged.Record
		for _, w := range readJSONLines[pytestWarning](out) {
			kind := logged.Warning
			if strings.HasPrefix(w.Category, "PytestUnraisableException") || strings.HasPrefix(w.Category, "PytestUnhandledThreadException") {
				kind = logged.Swallowed
			}
			test := ""
			if w.NodeID != "" {
				test = prefix + w.NodeID
			}
			recs = append(recs, logged.Record{Test: test, Stream: logged.Stderr, Kind: kind, Text: w.Category + ": " + w.Message,
				File: w.Filename, Line: w.Lineno})
		}
		return recs
	}
	return append(junit, "-p", pytestLogsPlugin), []string{"CODEREFINERY_LOGS=" + out}, write, read, ""
}

// pytestWarning is one line of the log plugin.
type pytestWarning struct {
	NodeID   string `json:"nodeid"`
	Category string `json:"category"`
	Message  string `json:"message"`
	Filename string `json:"filename"`
	Lineno   int    `json:"lineno"`
}
