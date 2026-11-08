package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// bench tests: the test-elimination numbers of one run of `bench/run.sh
// tests`, read from what coderefinery printed (refine --json, refine --group
// --json, refine --only dups --json) and the timings in results.jsonl.
//
// Scope. Mutation is sampled (the #tests sample column of repos.txt), so a
// test whose file is about an unsampled module kills nothing by
// construction. Zero-kill and shadowed are therefore counted over the tests
// in scope: every test when the scope is "all", else the tests whose file
// stem (test_x.py, x_test.go, XTest.java, x.rs → x) is listed. refine's own
// counts over the whole suite are kept beside them (whole_suite).

// Workload labels of the tests phase in results.jsonl (impl coderefinery).
const (
	wlMeasure     = "tests-measure"      // measure
	wlPerTest     = "tests-per-test"     // measure --per-test
	wlMutants     = "tests-mutants"      // measure --per-test --mutants=all <sample>
	wlRefine      = "tests-refine"       // refine --json
	wlRefineGroup = "tests-refine-group" // refine --group --json
	wlRefineDups  = "tests-refine-dups"  // refine --only dups --json
)

// testsRepo is one #tests line of repos.txt.
type testsRepo struct {
	Name, Lang string
	Sample     []string
	Scope      []string // nil = all
}

// readTestsRepos reads the "#tests" lines: name url sha lang size sparse
// sample [scope]. sample and scope are comma lists; without a scope column
// the scope is derived from the sample (deriveScope).
func readTestsRepos(path string) (map[string]testsRepo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]testsRepo{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 0 || fields[0] != "#tests" {
			continue
		}
		fields = fields[1:]
		if len(fields) < 7 {
			return nil, fmt.Errorf("%s: #tests line %q: want name url sha lang size sparse sample [scope]", path, sc.Text())
		}
		r := testsRepo{Name: fields[0], Lang: fields[3], Sample: strings.Split(fields[6], ",")}
		r.Scope = deriveScope(r.Sample)
		if len(fields) > 7 {
			r.Scope = parseScope(fields[7])
		}
		out[r.Name] = r
	}
	return out, sc.Err()
}

// deriveScope is the scope of a sample: all when an entry is a directory
// (no extension), else the files' stems.
func deriveScope(sample []string) []string {
	var scope []string
	for _, f := range sample {
		if filepath.Ext(f) == "" {
			return nil
		}
		scope = append(scope, stem(f))
	}
	return scope
}

// parseScope reads a scope column or scope.txt: "all" or a comma list.
func parseScope(s string) []string {
	if s = strings.TrimSpace(s); s == "all" || s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

// withOverrides applies <dir>/sample.txt and <dir>/scope.txt, which run.sh
// writes when TESTS_SAMPLE / TESTS_SCOPE replaced the repos.txt columns. A
// sample override without a scope one derives the scope from the sample.
func withOverrides(dir string, r testsRepo) testsRepo {
	if b, err := os.ReadFile(filepath.Join(dir, "sample.txt")); err == nil {
		r.Sample = strings.Split(strings.TrimSpace(string(b)), ",")
		r.Scope = deriveScope(r.Sample)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "scope.txt")); err == nil {
		r.Scope = parseScope(string(b))
	}
	return r
}

var stemAffix = regexp.MustCompile(`^test_|_test$|Tests?$`)

// stem is a file's base name without extension and without a test affix:
// tests/test_app.py, app_test.go, AppTest.java, app.rs → app.
func stem(file string) string {
	base := filepath.Base(file)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	return stemAffix.ReplaceAllString(base, "")
}

// The parts of refine's --json document read here (internal/refine).
type refineDoc struct {
	Sections struct {
		Kills *struct {
			Rows         string              `json:"rows"`
			Tests        []refineTest        `json:"tests"`
			Killed       int                 `json:"killed"`
			Attributed   int                 `json:"attributed"`
			ZeroKill     int                 `json:"zero_kill"`
			Shadowed     int                 `json:"shadowed"`
			Unattributed map[string]int      `json:"unattributed"`
			LeftOut      map[string][]string `json:"left_out"`
		} `json:"kills"`
		Gaps *struct {
			Survived    int               `json:"survived"`
			Uncovered   int               `json:"uncovered"`
			Arms        int               `json:"arms"`
			Granularity map[string]string `json:"granularity"`
		} `json:"gaps"`
		Footprints *struct {
			Granularity   map[string]string `json:"granularity"`
			Tests         int               `json:"tests"`
			Retested      int               `json:"retested"`
			OnlyGuard     int               `json:"only_guard"`
			SamePath      int               `json:"same_path"`
			SameAssertion int               `json:"same_assertion"`
		} `json:"footprints"`
		Dups   *refineDups `json:"dups"`
		Levels *struct {
			Functions int `json:"functions"`
			Groups    []struct {
				Recommendation string `json:"recommendation"`
			} `json:"groups"`
		} `json:"levels"`
	} `json:"sections"`
	Findings []struct {
		Kind   string          `json:"kind"`
		Detail json.RawMessage `json:"detail"`
	} `json:"findings"`
	NotJudged []struct {
		Section string `json:"section"`
		Reason  string `json:"reason"`
	} `json:"not_judged"`
}

type refineDups struct {
	Pairs int `json:"pairs"`
	Stubs int `json:"stubs"`
}

type refineTest struct {
	ID         string   `json:"id"`
	File       string   `json:"file"`
	Kills      int      `json:"kills"`
	Unique     int      `json:"unique"`
	InCover    bool     `json:"in_cover"`
	Flaky      bool     `json:"flaky"`
	Duration   *float64 `json:"duration"`
	ShadowedBy []string `json:"shadowed_by"`
}

// footprint finding details (internal/footprint, no JSON tags).
type fpDetail struct {
	Test, Function, File string
	Own                  []string
	A, B                 string
	Fingerprint          string
	Sites                []struct{ Test string }
}

// TestsSummary is one repo's numbers (tests-summary.json).
type TestsSummary struct {
	Name      string   `json:"name"`
	Language  string   `json:"language"`
	Sample    []string `json:"sample"`
	Scope     []string `json:"scope"` // ["all"] or test-file stems
	Rows      string   `json:"rows"`  // case (refine) or test (--group)
	Tests     int      `json:"tests"` // rows, flaky ones included
	Flaky     int      `json:"flaky"`
	LeftOut   int      `json:"left_out"` // failing, skipped, worker-unstable: no row
	Mutants   Mutants  `json:"mutants"`
	InScope   int      `json:"tests_in_scope"`
	ZeroKill  int      `json:"zero_kill"`
	Shadowed  int      `json:"shadowed"`
	Offenders float64  `json:"offenders_pct"`
	ZeroPct   float64  `json:"zero_kill_pct"`
	ShadPct   float64  `json:"shadowed_pct"`
	// Unique-kill distribution of the tests in scope: 0, 1, 2-5, 6+.
	Unique     map[string]int `json:"unique_distribution"`
	CoverSize  int            `json:"cover_size"` // tests in scope the covering set keeps
	WholeSuite struct {
		ZeroKill  int `json:"zero_kill"`
		Shadowed  int `json:"shadowed"`
		CoverSize int `json:"cover_size"`
	} `json:"whole_suite"` // refine's own counts, every row
	Grouped         *Grouped    `json:"grouped,omitempty"`
	Footprints      *Footprints `json:"footprints,omitempty"`
	Arms            int         `json:"untested_arms"`
	Levels          int         `json:"same_function_levels"`
	LevelsKeepLower int         `json:"same_function_levels_keep_lower"`
	DupPairs        *int        `json:"dup_test_pairs"`
	DupStubs        int         `json:"dup_stubs_skipped"`
	SuiteSeconds    float64     `json:"suite_seconds"`
	OffenderSeconds float64     `json:"offender_seconds"`
	NotJudged       []string    `json:"not_judged,omitempty"`
	Timing          Timing      `json:"timing"`
}

// Mutants is the kill matrix of the sampled files.
type Mutants struct {
	Run        int `json:"run"` // killed + survived
	Killed     int `json:"killed"`
	Attributed int `json:"attributed"`
	Survived   int `json:"survived"`
	Uncovered  int `json:"uncovered"`
	Timeout    int `json:"timeout"` // killed by <timeout>, no test attributed
	Build      int `json:"build"`   // killed by <build>
}

// Grouped is the --group view (parametrized cases folded) over the scope.
type Grouped struct {
	InScope   int     `json:"tests_in_scope"`
	ZeroKill  int     `json:"zero_kill"`
	Shadowed  int     `json:"shadowed"`
	Offenders float64 `json:"offenders_pct"`
}

// Footprints is refine's footprints section with distinct tests/functions.
type Footprints struct {
	Granularity         map[string]string `json:"granularity"`
	Tests               int               `json:"tests"`
	Retested            int               `json:"retested"`
	RetestedTests       int               `json:"retested_tests"`
	RetestedFunctions   int               `json:"retested_functions"`
	OnlyGuard           int               `json:"only_guard"`
	OnlyGuardTests      int               `json:"only_guard_tests"`
	OnlyGuardFunctions  int               `json:"only_guard_functions"`
	OnlyGuardNoOwnTests int               `json:"only_guard_no_own_tests"` // rows whose function no test targets
	SamePath            int               `json:"same_path"`
	SamePathTests       int               `json:"same_path_tests"`
	SameAssertion       int               `json:"same_assertion"`
	SameAssertionPrints int               `json:"same_assertion_fingerprints"`
	SameAssertionTests  int               `json:"same_assertion_tests"`
}

// Timing is the median wall (s) of each timed step, and the footprint
// overhead: median(measure --per-test) / median(measure) − 1.
type Timing struct {
	Measure     *float64       `json:"measure_s"`
	PerTest     *float64       `json:"per_test_s"`
	OverheadPct *float64       `json:"per_test_overhead_pct"`
	Mutants     *float64       `json:"mutants_s"` // measure --per-test --mutants=all <sample>, the per-test run included
	Refine      *float64       `json:"refine_s"`
	RefineGroup *float64       `json:"refine_group_s"`
	RefineDups  *float64       `json:"refine_dups_s"`
	Exits       map[string]int `json:"exits,omitempty"` // a step's non-zero exit
	Load1       [2]float64     `json:"load1"`           // min, max over every step
}

func testsMain(args []string) error {
	fs := flag.NewFlagSet("tests", flag.ExitOnError)
	var (
		dir     = fs.String("dir", "", "tests output directory: <dir>/<repo>/refine.json, refine-group.json, refine-dups.json")
		repos   = fs.String("repos", "bench/repos.txt", "corpus with the #tests lines (sample and scope)")
		results = fs.String("results", "", "results.jsonl with the tests-* timings (optional)")
		jsonOut = fs.String("json", "", "write every repo's summary here (default: none)")
		md      = fs.String("md", "", "write the markdown table here (default stdout)")
	)
	fs.Parse(args)
	if *dir == "" {
		return errors.New("tests: -dir is required")
	}
	corpus, err := readTestsRepos(*repos)
	if err != nil {
		return err
	}
	var rs []Result
	if *results != "" {
		if rs, err = readJSONL[Result](*results); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	_, batches := latestBatches(rs)
	entries, err := os.ReadDir(*dir)
	if err != nil {
		return err
	}
	var sums []TestsSummary
	for _, e := range entries {
		r, ok := corpus[e.Name()]
		if !e.IsDir() || !ok {
			continue
		}
		d := filepath.Join(*dir, e.Name())
		s, err := summarizeTests(d, withOverrides(d, r), batches)
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "bench tests: %s: no refine.json, skipped\n", e.Name())
			continue
		}
		if err != nil {
			return fmt.Errorf("%s: %w", e.Name(), err)
		}
		sums = append(sums, s)
	}
	if *jsonOut != "" {
		b, err := json.MarshalIndent(sums, "", " ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(*jsonOut, append(b, '\n'), 0o644); err != nil {
			return err
		}
	}
	var w io.Writer = os.Stdout
	if *md != "" {
		f, err := os.Create(*md)
		if err != nil {
			return err
		}
		defer f.Close()
		w = f
	}
	writeTestsMarkdown(w, sums)
	return nil
}

func readRefine(path string) (*refineDoc, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var d refineDoc
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &d, nil
}

func summarizeTests(dir string, repo testsRepo, batches map[ik][]Result) (TestsSummary, error) {
	s := TestsSummary{Name: repo.Name, Language: repo.Lang, Sample: repo.Sample, Scope: repo.Scope}
	if s.Scope == nil {
		s.Scope = []string{"all"}
	}
	d, err := readRefine(filepath.Join(dir, "refine.json"))
	if err != nil {
		return s, err
	}
	for _, nj := range d.NotJudged {
		s.NotJudged = append(s.NotJudged, nj.Section+": "+nj.Reason)
	}
	inScope := func(file string) bool {
		if repo.Scope == nil {
			return true
		}
		for _, st := range repo.Scope {
			if file != "" && stem(file) == st {
				return true
			}
		}
		return false
	}
	if k := d.Sections.Kills; k != nil {
		s.Rows, s.Tests = k.Rows, len(k.Tests)
		for _, ids := range k.LeftOut {
			s.LeftOut += len(ids)
		}
		s.Mutants.Killed, s.Mutants.Attributed = k.Killed, k.Attributed
		s.Mutants.Timeout, s.Mutants.Build = k.Unattributed["timeout"], k.Unattributed["build"]
		s.WholeSuite.ZeroKill, s.WholeSuite.Shadowed = k.ZeroKill, k.Shadowed
		s.Unique = map[string]int{"0": 0, "1": 0, "2-5": 0, "6+": 0}
		var offenders []refineTest
		for _, t := range k.Tests {
			if t.Flaky {
				s.Flaky++
				continue
			}
			if dur := t.Duration; dur != nil {
				s.SuiteSeconds += *dur
			}
			if t.InCover {
				s.WholeSuite.CoverSize++
			}
			if !inScope(t.File) {
				continue
			}
			s.InScope++
			switch {
			case t.Kills == 0:
				s.ZeroKill++
				offenders = append(offenders, t)
			case !t.InCover:
				s.Shadowed++
				offenders = append(offenders, t)
			default:
				s.CoverSize++
			}
			s.Unique[uniqueBucket(t.Unique)]++
		}
		for _, t := range offenders {
			if t.Duration != nil {
				s.OffenderSeconds += *t.Duration
			}
		}
		s.ZeroPct, s.ShadPct, s.Offenders = pct(s.ZeroKill, s.InScope), pct(s.Shadowed, s.InScope), pct(s.ZeroKill+s.Shadowed, s.InScope)
		s.SuiteSeconds, s.OffenderSeconds = round3(s.SuiteSeconds), round3(s.OffenderSeconds)
	}
	if g := d.Sections.Gaps; g != nil {
		s.Mutants.Survived, s.Mutants.Uncovered, s.Arms = g.Survived, g.Uncovered, g.Arms
	}
	s.Mutants.Run = s.Mutants.Killed + s.Mutants.Survived
	if fp := d.Sections.Footprints; fp != nil {
		s.Footprints = footprintCounts(d, fp.Granularity, fp.Tests)
	}
	if lv := d.Sections.Levels; lv != nil {
		s.Levels = lv.Functions
		for _, g := range lv.Groups {
			if g.Recommendation == "keep-lower" {
				s.LevelsKeepLower++
			}
		}
	}
	if dd := dupsOf(dir, d); dd != nil {
		pairs := dd.Pairs
		s.DupPairs, s.DupStubs = &pairs, dd.Stubs
	}
	if gd, err := readRefine(filepath.Join(dir, "refine-group.json")); err == nil && gd.Sections.Kills != nil {
		g := &Grouped{}
		for _, t := range gd.Sections.Kills.Tests {
			if t.Flaky || !inScope(t.File) {
				continue
			}
			g.InScope++
			switch {
			case t.Kills == 0:
				g.ZeroKill++
			case !t.InCover:
				g.Shadowed++
			}
		}
		g.Offenders = pct(g.ZeroKill+g.Shadowed, g.InScope)
		s.Grouped = g
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return s, err
	}
	s.Timing = timingOf(repo.Name, batches)
	return s, nil
}

// dupsOf is refine --only dups' section, else the full refine's.
func dupsOf(dir string, d *refineDoc) *refineDups {
	if dd, err := readRefine(filepath.Join(dir, "refine-dups.json")); err == nil && dd.Sections.Dups != nil {
		return dd.Sections.Dups
	}
	return d.Sections.Dups
}

func footprintCounts(d *refineDoc, gran map[string]string, tests int) *Footprints {
	fp := &Footprints{Granularity: gran, Tests: tests}
	sets := map[string]map[string]bool{}
	add := func(set, v string) {
		if v == "" {
			return
		}
		if sets[set] == nil {
			sets[set] = map[string]bool{}
		}
		sets[set][v] = true
	}
	for _, f := range d.Findings {
		var det fpDetail
		switch f.Kind {
		case "retested", "only-guard", "same-path", "same-assertion":
			if err := json.Unmarshal(f.Detail, &det); err != nil {
				continue
			}
		default:
			continue
		}
		switch f.Kind {
		case "retested":
			fp.Retested++
			add("rt", det.Test)
			add("rf", det.File+"#"+det.Function)
		case "only-guard":
			fp.OnlyGuard++
			add("ot", det.Test)
			add("of", det.File+"#"+det.Function)
			if len(det.Own) == 0 {
				fp.OnlyGuardNoOwnTests++
			}
		case "same-path":
			fp.SamePath++
			add("pt", det.A)
			add("pt", det.B)
		case "same-assertion":
			fp.SameAssertion++
			add("af", det.Fingerprint)
			for _, site := range det.Sites {
				add("at", site.Test)
			}
		}
	}
	fp.RetestedTests, fp.RetestedFunctions = len(sets["rt"]), len(sets["rf"])
	fp.OnlyGuardTests, fp.OnlyGuardFunctions = len(sets["ot"]), len(sets["of"])
	fp.SamePathTests = len(sets["pt"])
	fp.SameAssertionPrints, fp.SameAssertionTests = len(sets["af"]), len(sets["at"])
	return fp
}

func timingOf(repo string, batches map[ik][]Result) Timing {
	t := Timing{Load1: [2]float64{math.Inf(1), math.Inf(-1)}}
	med := func(wl string) *float64 {
		s := agg(batches[ik{key{wl, repo, ""}, "coderefinery"}])
		if s == nil || s.N == 0 {
			return nil
		}
		t.Load1[0], t.Load1[1] = math.Min(t.Load1[0], s.Load1Min), math.Max(t.Load1[1], s.Load1Max)
		if s.Exit != 0 {
			if t.Exits == nil {
				t.Exits = map[string]int{}
			}
			t.Exits[wl] = s.Exit
		}
		m := round3(median(s.Wall))
		return &m
	}
	t.Measure, t.PerTest, t.Mutants = med(wlMeasure), med(wlPerTest), med(wlMutants)
	t.Refine, t.RefineGroup, t.RefineDups = med(wlRefine), med(wlRefineGroup), med(wlRefineDups)
	if t.Measure != nil && t.PerTest != nil && *t.Measure > 0 {
		o := math.Round(1000*(*t.PerTest / *t.Measure - 1)) / 10
		t.OverheadPct = &o
	}
	if math.IsInf(t.Load1[0], 1) {
		t.Load1 = [2]float64{}
	}
	return t
}

func uniqueBucket(u int) string {
	switch {
	case u == 0:
		return "0"
	case u == 1:
		return "1"
	case u <= 5:
		return "2-5"
	}
	return "6+"
}

func pct(n, d int) float64 {
	if d == 0 {
		return 0
	}
	return math.Round(1000*float64(n)/float64(d)) / 10
}

func round3(x float64) float64 { return math.Round(x*1000) / 1000 }

func writeTestsMarkdown(w io.Writer, sums []TestsSummary) {
	sort.Slice(sums, func(i, j int) bool { return sums[i].Name < sums[j].Name })
	fmt.Fprintln(w, "| repo | tests (rows) | mutants run (killed / survived; uncovered) | in scope | zero-kill | shadowed | offenders | `--group` offenders | covering set | unique 0/1/2-5/6+ | re-tested / only-guard / same-path / same-assertion | dup test pairs | measure | --per-test (overhead) | mutants step | refine |")
	fmt.Fprintln(w, "|---|---:|---:|---:|---:|---:|---:|---:|---:|---|---|---:|---:|---:|---:|---:|")
	for _, s := range sums {
		grouped, fp, dups := "–", "–", "–"
		if g := s.Grouped; g != nil {
			grouped = fmt.Sprintf("%.1f%% (%d/%d)", g.Offenders, g.ZeroKill+g.Shadowed, g.InScope)
		}
		if f := s.Footprints; f != nil {
			fp = fmt.Sprintf("%d / %d / %d / %d", f.Retested, f.OnlyGuard, f.SamePath, f.SameAssertion)
		}
		if s.DupPairs != nil {
			dups = fmt.Sprint(*s.DupPairs)
		}
		perTest := secs(s.Timing.PerTest)
		if o := s.Timing.OverheadPct; o != nil {
			perTest += fmt.Sprintf(" (%+.1f%%)", *o)
		}
		u := s.Unique
		fmt.Fprintf(w, "| %s | %d (%s) | %d (%d / %d; %d) | %d | %d (%.1f%%) | %d (%.1f%%) | %.1f%% | %s | %d | %d/%d/%d/%d | %s | %s | %s | %s | %s | %s |\n",
			s.Name, s.Tests, s.Rows, s.Mutants.Run, s.Mutants.Killed, s.Mutants.Survived, s.Mutants.Uncovered,
			s.InScope, s.ZeroKill, s.ZeroPct, s.Shadowed, s.ShadPct, s.Offenders, grouped, s.CoverSize,
			u["0"], u["1"], u["2-5"], u["6+"], fp, dups,
			secs(s.Timing.Measure), perTest, secs(s.Timing.Mutants), secs(s.Timing.Refine))
	}
	for _, s := range sums {
		for _, nj := range s.NotJudged {
			fmt.Fprintf(w, "\n* %s: not judged: %s", s.Name, nj)
		}
		wls := make([]string, 0, len(s.Timing.Exits))
		for wl := range s.Timing.Exits {
			wls = append(wls, wl)
		}
		sort.Strings(wls)
		for _, wl := range wls {
			fmt.Fprintf(w, "\n* %s: %s exited %d", s.Name, wl, s.Timing.Exits[wl])
		}
	}
	fmt.Fprintln(w)
}

func secs(x *float64) string {
	if x == nil {
		return "–"
	}
	return dur(*x)
}
