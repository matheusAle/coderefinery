// Command coderefinery measures each suite of a project once (a call) and
// judges its code and tests from what it stored: `coderefinery measure`,
// then `assay` (CRAP, duplicates, duplicate JSX, React metrics) and
// `refine` (test relevance), over one store in .coderefinery/
// (docs/design-cli.md).
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/matheusAle/coderefinery/internal/cli"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/selfupdate"
)

const usage = `Usage: coderefinery [global flags] <command> [flags] [path|filter ...]

Commands (measure first; assay and refine read what it stored):
  measure  run one suite of one project, a call (--project DIR --suite NAME -- <command>),
           and store what it does: results and coverage; per-test footprints
           (--per-test), the kill matrix (--mutants), React render counts (--renders)
  assay    judge the code: CRAP, duplicates, duplicate JSX, React metrics
  refine   judge the tests: gaps, kills, footprints, duplicated tests, levels
  stats    the numbers of the latest snapshot, by repo, project, suite, file or function;
           --base REF adds the baseline's and the change (read-only, never gates)
  history  how the totals evolved: one row per snapshot, newest first, and the trend
  decide   accept a finding on the record (who, why, until when), revoke, list, prune
  store    store merge: union parallel jobs' stores of one commit; --gate judges the union
  export   the store as JSON (--json [FILE|-]), a SQLite copy (--sqlite FILE) or a
           single-snapshot bundle (--bundle FILE|URL)
  update   replace this binary with the latest release (--check: only report)
  version  print the version

Global flags: --root PATH  --config FILE  --store PATH  --set KEY=VALUE
              --json  --verbose  --quiet

Run "coderefinery <command> --help" for the command's flags.
Run "coderefinery --version" to print the version.
`

// version is stamped by release builds:
// go build -ldflags "-X main.version=v1.2.3" ./cmd/coderefinery
var version string

func main() {
	info, _ := debug.ReadBuildInfo()
	bin := identify(version, info)
	args := os.Args[1:]
	command := ""
	if len(args) > 0 {
		command = args[0]
	}
	if len(args) == 1 && command == selfupdate.CheckCommand {
		// The detached update check started by StartNotice.
		selfupdate.RunCheck(os.Getenv, nil, time.Now())
		return
	}
	// The update notice goes to stderr after the command, only on a terminal
	// and never under CI; it never changes the exit code.
	notice := selfupdate.StartNotice(selfupdate.NoticeConfig{
		Binary: bin, Command: command, Getenv: os.Getenv, StderrIsTTY: isTerminal(os.Stderr),
	})
	code := run(args, bin, os.Stdout, os.Stderr)
	notice.Finish(os.Stderr)
	os.Exit(code)
}

func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func run(args []string, bin selfupdate.Binary, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 1
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return 0
	case "--version", "version":
		fmt.Fprintf(stdout, "coderefinery %s\n", bin.Version)
		return 0
	case "update":
		return selfupdate.Main(args[1:], stdout, stderr, selfupdate.Options{Binary: bin})
	case footprint.GoExecCommand: // hidden: the Go per-test collector's go test -exec wrapper calls it
		return footprint.GoExec(args[1:], stdout, stderr)
	}
	if !cli.Handles(args) {
		fmt.Fprintf(stderr, "coderefinery: unknown command %q\n\n%s", args[0], usage)
		return 1
	}
	ctx, interrupted, release := interruptible(stderr)
	defer release()
	code := cli.Main(args, cli.Env{Version: bin.Version, Mutator: mutantsEngine, Sites: mutantSites, Context: ctx}, stdout, stderr)
	if sig := interrupted(); sig != 0 {
		return 128 + int(sig)
	}
	return code
}

// interruptGrace is how long an interrupted command has to kill its test
// runs and remove its workers before the process exits anyway.
const interruptGrace = 10 * time.Second

// interruptible is a context the first SIGINT or SIGTERM cancels: the
// command stops, killing the test runs in flight (mutants run each in its
// own process group, which a signal to coderefinery does not reach), and
// exits 128+signal. A second signal, or no return within interruptGrace,
// exits at once. interrupted is the signal received (0 = none); release
// stops listening.
func interruptible(stderr io.Writer) (ctx context.Context, interrupted func() syscall.Signal, release func()) {
	ctx, cancel := context.WithCancel(context.Background())
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	var got atomic.Int32
	go func() {
		select {
		case sig := <-signals:
			got.Store(int32(sig.(syscall.Signal)))
			fmt.Fprintf(stderr, "coderefinery: %v: stopping\n", sig)
			cancel()
		case <-done:
			return
		}
		select {
		case <-signals:
		case <-time.After(interruptGrace):
		case <-done:
			return
		}
		os.Exit(128 + int(got.Load()))
	}()
	return ctx, func() syscall.Signal { return syscall.Signal(got.Load()) }, func() {
		signal.Stop(signals)
		close(done)
		cancel()
	}
}

// identify names the running binary's version and how it was built: the
// -ldflags stamp of a release build; else the module version in the build
// info, which is a go install build when the module came from the module
// cache (it has a checksum) and a development build otherwise (go build in a
// checkout records a VCS pseudo-version, or "(devel)").
func identify(stamped string, info *debug.BuildInfo) selfupdate.Binary {
	if stamped != "" {
		return selfupdate.Binary{Version: stamped, Build: selfupdate.Release}
	}
	if info == nil || info.Main.Version == "" {
		return selfupdate.Binary{Version: "(devel)", Build: selfupdate.Dev}
	}
	if info.Main.Sum != "" {
		return selfupdate.Binary{Version: info.Main.Version, Build: selfupdate.GoInstall}
	}
	return selfupdate.Binary{Version: info.Main.Version, Build: selfupdate.Dev}
}
