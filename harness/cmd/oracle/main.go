// Command oracle checks coderefinery's VALUES against the upstream crapper,
// dryer and mutator (docs/design-cli.md §7): per function complexity,
// coverage and CRAP; per duplicate pair the similarity score; per mutation
// site the outcome. Formats, stdout, stderr and exit codes are not judged.
//
//	oracle -record           run upstream, write harness/values/<tool>/<fixture>/<variant>.json
//	oracle                   run ours, compare with the recorded values (golden mode)
//	oracle -live [-serial]   run upstream and ours on separate fixture copies and compare
//	oracle -ours upstream    self-test: "ours" is upstream itself
//	oracle -pair -tool T -metrics DIR -export FILE
//	                         compare one upstream .metrics with one coderefinery
//	                         export made elsewhere (bench/run.sh parity; pair.go)
//
// -adapter picks how ours is read: store (the default: coderefinery's
// measure/assay and `export --json`) or metrics (a -ours template of a
// crap/dry/mutate-style tool writing .metrics/ EDN, which is how upstream
// itself is read; the self-test uses it). See harness/README.md.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"coderefinery/harness/internal/fixture"
	"coderefinery/harness/internal/matrix"
)

const upstreamTemplate = "{upstream}/{upstream_tool}/{upstream_tool} {args}"

// scratchDir holds every fixture copy of a run, relative to the repo root
// (the program chdirs there). It is a literal on purpose: it is the only
// path the oracle ever removes recursively.
var scratchDir = ".local/scratch/oracle"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// config is everything a run needs, from the flags.
type config struct {
	repoRoot     string
	fixtures     string
	values       string
	ours         string // metrics adapter template, or upstreamTemplate in self-test
	bin          string // store adapter binary
	upstream     string
	adapter      string
	oursMutArgs  []string
	upMutArgs    []string
	minTimeout   string
	deviations   map[string]Deviation // listed deviations of the adapter, by case
	tol          Tolerance
	timeout      time.Duration
	maxDiffs     int
	keep         bool
	verbose      bool
	record, live bool
	serial       bool
	stderr       io.Writer
}

func run(args []string, stdout, stderr io.Writer) int {
	if isPair(args) {
		return runPair(args, stdout, stderr)
	}
	fs := flag.NewFlagSet("oracle", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoRoot := fs.String("repo-root", envOr("REPO_ROOT", "/Users/matheusale/workspaces/ub-mode"), "repository root (scratch copies go to <root>/"+scratchDir+")")
	var (
		matrixF  = fs.String("matrix", "", "oracle matrix (default <root>/harness/oracle.txt)")
		devsF    = fs.String("deviations", "", "listed oracle deviations (default <root>/harness/oracle-deviations.txt; absent = none)")
		values   = fs.String("values", "", "golden values directory (default <root>/harness/values)")
		fixtures = fs.String("fixtures", "", "pristine fixture projects (default <root>/fixtures)")
		tools    = fs.String("tool", "all", "comma list of tools: crap,dry,mutate")
		fixtureF = fs.String("fixture", "all", "comma list of fixtures")
		variants = fs.String("variant", "all", "comma list of variants")
		adapter  = fs.String("adapter", "store", "how ours is read: store (measure/assay + export --json) or metrics (-ours template, .metrics/ EDN; the self-test's default)")
		ours     = fs.String("ours", "", "metrics adapter: command template of a crapper/dryer/mutator-style tool; 'upstream' = the upstream tool (self-test)")
		bin      = fs.String("bin", "{repo_root}/bin/coderefinery", "store adapter: the coderefinery binary")
		upstream = fs.String("upstream", upstreamTemplate, "command template for upstream")
		record   = fs.Bool("record", false, "run upstream and write the golden values")
		live     = fs.Bool("live", false, "run upstream and ours side by side instead of reading golden values")
		serial   = fs.Bool("serial", false, "with -live: run upstream, then ours (no CPU contention)")
		floatTol = fs.Float64("float-tol", 0, "absolute tolerance for numbers; 0 = exact at upstream's rounding (CRAP and coverage 4 places, dry scores 12)")
		flakes   = fs.Bool("timeout-flakes", false, "excuse killed-by-timeout vs survived disagreements (store adapter only: it records timeouts)")
		oursMut  = fs.String("ours-mutate-args", "--min-timeout 300", "metrics adapter: args appended to ours on mutate cases")
		minTO    = fs.String("min-timeout", "300", "store adapter: measure --min-timeout for mutate cases ('' = the default)")
		upMut    = fs.String("upstream-mutate-args", "--timeout-factor 1000", "args appended to upstream on mutate cases, record included")
		maxDiffs = fs.Int("max-diffs", 10, "print at most this many value diffs per failing case")
		timeout  = fs.Duration("timeout", 10*time.Minute, "per-command timeout")
		keep     = fs.Bool("keep", false, "keep the scratch copies under <root>/"+scratchDir)
		list     = fs.Bool("list", false, "print the selected cases and exit")
		verbose  = fs.Bool("v", false, "print each command")
	)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	usage := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "oracle: "+format+"\n", a...)
		return 2
	}
	if fs.NArg() > 0 {
		return usage("unexpected arguments %q", fs.Args())
	}
	if *record && *live {
		return usage("-record and -live are exclusive")
	}
	if *adapter != "metrics" && *adapter != "store" {
		return usage("-adapter %q: want metrics or store", *adapter)
	}
	root, err := filepath.Abs(*repoRoot)
	if err != nil {
		return usage("%v", err)
	}
	cfg := config{
		repoRoot: root, fixtures: orDefault(*fixtures, filepath.Join(root, "fixtures")),
		values: orDefault(*values, filepath.Join(root, "harness/values")),
		ours:   *ours, bin: *bin, upstream: *upstream, adapter: *adapter, minTimeout: *minTO,
		tol:     Tolerance{FloatTol: *floatTol, TimeoutFlakes: *flakes},
		timeout: *timeout, maxDiffs: *maxDiffs, keep: *keep, verbose: *verbose,
		record: *record, live: *live, serial: *serial, stderr: stderr,
	}
	if cfg.ours == "upstream" {
		adapterGiven := false
		fs.Visit(func(f *flag.Flag) { adapterGiven = adapterGiven || f.Name == "adapter" })
		if adapterGiven && cfg.adapter == "store" {
			return usage("-ours upstream needs -adapter metrics")
		}
		cfg.adapter = "metrics" // upstream is read from its .metrics/ files
		cfg.ours = upstreamTemplate
		*oursMut = *upMut // the self-test's "ours" is upstream: give it upstream's args
	}
	if cfg.adapter == "metrics" && cfg.ours == "" {
		return usage("-adapter metrics needs -ours (a command template, or upstream)")
	}
	if cfg.oursMutArgs, err = matrix.SplitWords(*oursMut); err != nil {
		return usage("-ours-mutate-args: %v", err)
	}
	if cfg.upMutArgs, err = matrix.SplitWords(*upMut); err != nil {
		return usage("-upstream-mutate-args: %v", err)
	}
	if !cfg.record {
		devAdapter := cfg.adapter
		if cfg.ours == upstreamTemplate {
			devAdapter = "self-test" // upstream against itself: no deviation applies
		}
		if cfg.deviations, err = loadDeviations(orDefault(*devsF, filepath.Join(root, "harness/oracle-deviations.txt")), devAdapter); err != nil {
			return usage("%v", err)
		}
	}
	all, err := matrix.Load(orDefault(*matrixF, filepath.Join(root, "harness/oracle.txt")))
	if err != nil {
		return usage("%v", err)
	}
	cases, err := withUniverses(all, matrix.Filter(all, *tools, *fixtureF, *variants))
	if err != nil {
		return usage("%v", err)
	}
	if len(cases) == 0 {
		return usage("no cases selected")
	}
	if *list {
		for _, c := range cases {
			fmt.Fprintf(stdout, "%-40s %s\n", c.Name(), strings.Join(c.Args, " "))
		}
		return 0
	}
	if err := os.Chdir(root); err != nil {
		return usage("%v", err)
	}
	release, err := claimScratch()
	if err != nil {
		fmt.Fprintln(stderr, "oracle:", err)
		return 2
	}
	defer release(cfg.keep)
	if cfg.record {
		return doRecord(cfg, cases, stdout)
	}
	return doCompare(cfg, cases, stdout)
}

// isUniverse reports whether a mutate case runs every site (--no-coverage):
// its outcomes name every site of the fixture.
func isUniverse(c matrix.Case) bool {
	return c.Tool == "mutate" && slices.Contains(c.Args, "--no-coverage")
}

// withUniverses returns the selected cases with, before each mutate case
// measured with coverage, the fixture's universe case (added when the
// filters left it out): the metrics adapter needs it to name uncovered sites.
func withUniverses(all, selected []matrix.Case) ([]matrix.Case, error) {
	var out []matrix.Case
	have := map[string]bool{}
	add := func(c matrix.Case) {
		if !have[c.Name()] {
			have[c.Name()] = true
			out = append(out, c)
		}
	}
	for _, c := range selected {
		if c.Tool == "mutate" && !isUniverse(c) {
			i := slices.IndexFunc(all, func(u matrix.Case) bool { return u.Fixture == c.Fixture && isUniverse(u) })
			if i < 0 {
				return nil, fmt.Errorf("%s: the matrix has no mutate --no-coverage case for fixture %s (it names the uncovered sites)", c.Name(), c.Fixture)
			}
			add(all[i])
		}
		add(c)
	}
	return out, nil
}

// side runs one tool on one fixture copy and projects the values.
type side struct {
	cfg       config
	name      string // "upstream" or "ours"
	tmpl      string
	mutArgs   []string
	adapter   string
	mu        sync.Mutex
	universes map[string][]Mutant // fixture → every site, from its universe case
}

func newSide(cfg config, name string) *side {
	s := &side{cfg: cfg, name: name, universes: map[string][]Mutant{}, adapter: "metrics"}
	if name == "upstream" {
		s.tmpl, s.mutArgs = cfg.upstream, cfg.upMutArgs
	} else {
		s.tmpl, s.mutArgs, s.adapter = cfg.ours, cfg.oursMutArgs, cfg.adapter
	}
	return s
}

// outcome of one side on one case.
type outcome struct {
	values   Values
	argv     []string
	err      error
	duration time.Duration
}

func (s *side) run(c matrix.Case) outcome {
	start := time.Now()
	root := filepath.Join(scratchDir, s.name, c.Tool+"__"+c.Fixture+"__"+c.Variant, c.Fixture)
	if err := fixture.Copy(filepath.Join(s.cfg.fixtures, c.Fixture), root); err != nil {
		return outcome{err: fmt.Errorf("copy fixture: %v", err)}
	}
	var o outcome
	if s.adapter == "store" {
		o = s.runStore(c, root)
	} else {
		o = s.runMetrics(c, root)
	}
	o.duration = time.Since(start)
	if o.err == nil {
		o.values.Tool, o.values.Fixture, o.values.Variant = c.Tool, c.Fixture, c.Variant
		if isUniverse(c) {
			s.mu.Lock()
			s.universes[c.Fixture] = o.values.Mutants
			s.mu.Unlock()
		}
	}
	return o
}

func (s *side) runMetrics(c matrix.Case, root string) outcome {
	argv, err := matrix.ExpandTemplate(s.tmpl, c.WithMutateArgs(s.mutArgs), s.cfg.repoRoot)
	if err != nil {
		return outcome{err: err}
	}
	r := fixture.Exec(argv, root, s.cfg.timeout, s.cfg.verbose)
	o := outcome{argv: argv}
	if err := checkExit(c, r); err != nil {
		o.err = err
		return o
	}
	var universe []Mutant
	if c.Tool == "mutate" && !isUniverse(c) {
		s.mu.Lock()
		u, ok := s.universes[c.Fixture]
		s.mu.Unlock()
		if !ok {
			o.err = fmt.Errorf("no universe for fixture %s: its --no-coverage case did not run or failed", c.Fixture)
			return o
		}
		universe = u
	}
	o.values, o.err = projectMetrics(c.Tool, fixture.ReadMetrics(root), r.Exit, universe)
	return o
}

func (s *side) runStore(c matrix.Case, root string) outcome {
	testCommand := ""
	if c.Tool == "crap" && c.Variant == upstreamCoverageVariant {
		var err error
		if testCommand, err = upstreamCoverageCommand(root); err != nil {
			return outcome{err: err}
		}
	}
	steps, err := storeSteps(c.Tool, c.Args, s.cfg.minTimeout, testCommand)
	if err != nil {
		return outcome{err: err}
	}
	binv, err := matrix.ExpandTemplate(s.cfg.bin, c, s.cfg.repoRoot)
	if err != nil {
		return outcome{err: err}
	}
	var o outcome
	var last fixture.Run
	for i, step := range steps {
		argv := append(slices.Clone(binv), step...)
		o.argv = argv
		last = fixture.Exec(argv, root, s.cfg.timeout, s.cfg.verbose)
		ok := []int{0, 3} // 3 = a gate failed: not an error when collecting values
		if i == len(steps)-1 {
			ok = []int{0}
		}
		if nothingMeasured(step, last) { // the listed react-jsx deviation: no file is in a module
			ok = append(ok, 2)
		}
		if last.Err != "" || !slices.Contains(ok, last.Exit) {
			o.err = fmt.Errorf("`%s` %s", stepString(step), exitDetail(last))
			return o
		}
	}
	o.values, o.err = projectExport(c.Tool, []byte(last.Stdout))
	return o
}

// nothingMeasured is a measure step that exited 2 because no selected
// file belongs to a module (design-cli §2.7): assay then reports CRAP
// N/A, which the deviations list compares; any other exit 2 is an error.
func nothingMeasured(step []string, r fixture.Run) bool {
	return len(step) > 0 && step[0] == "measure" && r.Exit == 2 && strings.Contains(r.Stdout, "\ncannot measure: ")
}

// checkExit accepts the exit codes that still leave valid values: crapper and
// dryer 0; mutator 0 or 3 (survivors). Anything else (a failed baseline,
// a crash, a timeout) is an error, never "no rows".
func checkExit(c matrix.Case, r fixture.Run) error {
	ok := []int{0}
	if c.Tool == "mutate" {
		ok = []int{0, 3}
	}
	if r.Err != "" || !slices.Contains(ok, r.Exit) {
		return fmt.Errorf("%s %s", filepath.Base(r.Argv[0]), exitDetail(r))
	}
	return nil
}

// exitDetail says how a command ended: its exit status or run error, then
// the last three non-blank lines of its stderr.
func exitDetail(r fixture.Run) string {
	s := fmt.Sprintf("exited %d", r.Exit)
	if r.Err != "" {
		s = r.Err
	}
	var lines []string
	for _, l := range strings.Split(r.Stderr, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > 3 {
		lines = lines[len(lines)-3:]
	}
	if len(lines) > 0 {
		s += ": " + strings.Join(lines, " | ")
	}
	return s
}

func doRecord(cfg config, cases []matrix.Case, stdout io.Writer) int {
	up := newSide(cfg, "upstream")
	fmt.Fprintf(stdout, "%-40s %6s %9s %s\n", "RECORD", "ROWS", "TIME", "FILE")
	failed := 0
	for _, c := range cases {
		o := up.run(c)
		path := valuesPath(cfg.values, c.Tool, c.Fixture, c.Variant)
		if o.err == nil {
			o.values.Argv = relArgv(o.argv, cfg.repoRoot)
			o.err = writeValues(path, o.values)
		}
		if o.err != nil {
			fmt.Fprintf(stdout, "%-40s %6s %9s ERROR %v\n", c.Name(), "-", o.duration.Round(time.Millisecond), o.err)
			failed++
			continue
		}
		rel, _ := filepath.Rel(cfg.repoRoot, path)
		fmt.Fprintf(stdout, "%-40s %6d %9s %s\n", c.Name(), o.values.Rows(), o.duration.Round(time.Millisecond), rel)
	}
	fmt.Fprintf(stdout, "SUMMARY recorded=%d errors=%d values=%s\n", len(cases)-failed, failed, cfg.values)
	if failed > 0 {
		return 1
	}
	return 0
}

// relArgv masks the repo root in a recorded argv, so golden files do not
// change with the checkout's location.
func relArgv(argv []string, root string) []string {
	out := make([]string, len(argv))
	for i, a := range argv {
		out[i] = strings.ReplaceAll(a, root, "<REPO_ROOT>")
	}
	return out
}

func doCompare(cfg config, cases []matrix.Case, stdout io.Writer) int {
	mode := "golden"
	if cfg.live {
		mode = "live"
		if cfg.serial {
			mode = "live-serial"
		}
	}
	fmt.Fprintf(stdout, "mode=%s adapter=%s cases=%d tolerance=%s\n", mode, cfg.adapter, len(cases), describeTol(cfg.tol))
	printHeader(stdout)
	up, ours := newSide(cfg, "upstream"), newSide(cfg, "ours")
	var results []Result
	for _, c := range cases {
		var want, got outcome
		switch {
		case cfg.live && cfg.serial:
			want, got = up.run(c), ours.run(c)
		case cfg.live:
			var wg sync.WaitGroup
			wg.Add(2)
			go func() { defer wg.Done(); want = up.run(c) }()
			go func() { defer wg.Done(); got = ours.run(c) }()
			wg.Wait()
		default:
			want.values, want.err = readValues(valuesPath(cfg.values, c.Tool, c.Fixture, c.Variant))
			got = ours.run(c)
		}
		var dev *Deviation
		if d, ok := cfg.deviations[c.Name()]; ok {
			dev = &d
		}
		res := judge(c, want, got, cfg.tol, dev)
		results = append(results, res)
		printRow(stdout, res)
	}
	printDiffs(stdout, results, cfg.maxDiffs)
	return printSummary(stdout, mode, cfg.adapter, results)
}

func describeTol(t Tolerance) string {
	s := "exact at upstream rounding"
	if t.FloatTol > 0 {
		s = "abs " + strconv.FormatFloat(t.FloatTol, 'g', -1, 64)
	}
	if t.TimeoutFlakes {
		s += ", timeout flakes excused"
	}
	return s
}

// claimScratch makes <root>/.local/scratch/oracle this process's own: it
// refuses when another live oracle holds it, otherwise clears what an
// earlier run left. release removes it (unless keep). Both removals use the
// literal scratchDir and refuse a symlink there.
func claimScratch() (func(keep bool), error) {
	pidFile := filepath.Join(scratchDir, "pid")
	if b, err := os.ReadFile(pidFile); err == nil {
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid != os.Getpid() && syscall.Kill(pid, 0) == nil {
			return nil, fmt.Errorf("another oracle (pid %d) is using %s; wait for it or remove the directory", pid, scratchDir)
		}
	}
	if err := clearScratch(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644); err != nil {
		return nil, err
	}
	return func(keep bool) {
		if keep {
			os.Remove(pidFile)
			return
		}
		clearScratch()
	}, nil
}

func clearScratch() error {
	info, err := os.Lstat(scratchDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is not a plain directory; not removing it", scratchDir)
	}
	return os.RemoveAll(scratchDir)
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func orDefault(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
