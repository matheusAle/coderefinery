package footprint

import (
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Thresholds of the analysis (docs/design-footprints.md §4).
type Thresholds struct {
	OwnCoverage float64 // a dependency's own tests cover at least this share of its units (lines when it has none)
	OwnScore    float64 // ... and kill at least this share of its mutants
	SamePath    float64 // Jaccard over covered units from which two tests take the same path
}

// Defaults are refine's thresholds (refine.own-coverage, own-score, same-path) unless config says otherwise.
var Defaults = Thresholds{OwnCoverage: 0.8, OwnScore: 0.8, SamePath: 0.9}

// Case is a test of the results (the test universe), as internal/testresult has it.
type Case struct {
	ID, Base, File string
	Suite          []string
	Name           string
}

// Mutant is one recorded mutant (decoded from its mutation id).
type Mutant struct {
	ID, File, Namespace, Form, Original, Mutant string
	Start                                       int
}

// Input is everything the analysis crosses: footprints, the tests, the
// mutants and which tests kill them.
type Input struct {
	Root       string
	Docs       []*Doc
	Cases      []Case           // nil: every test with a footprint, each its own base
	Mutants    []Mutant         // every recorded mutant, killed or not
	Kills      map[string][]int // test id -> indices into Mutants
	Thresholds Thresholds
}

// Report is the four findings plus what they were computed over.
type Report struct {
	Granularity   map[string]string   // language -> granularity
	Tests         int                 // tests with a footprint
	Runs          map[string][]string // test id -> the functions its body executes (file#namespace/name, sorted)
	Thresholds    Thresholds
	Retested      []Retested
	OnlyGuard     []OnlyGuard
	SamePath      []SamePath
	SameAssertion []SameAssertion
	// Setup is the setup code (file#namespace/name, sorted): functions the
	// suite's fixtures run for at least half of the tests that run them.
	// A test that runs one in its body (flask: `app = Flask(__name__)`)
	// reaches it as the fixtures do, so it is not a re-tested dependency
	// or a level finding, and two tests sharing only setup code (targets
	// and kills) are not a same-path pair.
	Setup []string
}

// Retested: a test re-checks a dependency its own tests already guard.
type Retested struct {
	Test, Function, File string
	Kills                int      // kills(T, f), all also made by own(f)
	Own                  []string // own(f): the tests that target f
	OwnCoverage          float64
	OwnKilled, Mutants   int // own(f) kills OwnKilled of f's Mutants
}

// OnlyGuard: a test kills mutants of a dependency that none of its own tests kill.
type OnlyGuard struct {
	Test, Function, File string
	Mutants              []string // mutation ids, sorted
	Labels               []string // "file:line orig -> mutant", same order
	Own                  []string
}

// SamePath: two tests sharing a target take the same path and kill the same mutants.
type SamePath struct {
	A, B    string
	Targets []string // shared target labels, heaviest first
	Jaccard float64
	Kills   int
}

// SameAssertion: one assertion fingerprint in tests that share a target.
type SameAssertion struct {
	Fingerprint, Text string
	Targets           []string
	Sites             []Site
}

// Site is where a test makes the assertion.
type Site struct {
	Test, File string
	Line       int
}

// Findings is how many findings the report holds.
func (r *Report) Findings() int {
	return len(r.Retested) + len(r.OnlyGuard) + len(r.SamePath) + len(r.SameAssertion)
}

// testPrint is one test's footprint resolved onto functions.
type testPrint struct {
	c       Case
	units   map[string]bool // file + "\x00" + unit id
	lines   map[string]bool // file + "\x00" + line
	covered map[*Func]bool
	setup   map[*Func]bool // functions only its fixtures ran (some of their units or lines)
	targets map[*Func]bool
	kills   map[*Func]map[int]bool
	all     []int
}

type analysis struct {
	in        Input
	ix        *index
	tests     []*testPrint
	byID      map[string]*testPrint
	funcUnits map[*Func][]string // file\x00unit keys of the function
	funcArms  map[*Func]int      // its units that are behaviour (weighty)
	funcLines map[*Func][]string
	mutantsOf map[*Func][]int
	mutantFn  []*Func
	own       map[*Func][]*testPrint
	setupCode map[*Func]bool
}

// Analyze computes the findings.
func Analyze(in Input) *Report {
	a := &analysis{in: in, ix: newIndex(in.Root), byID: map[string]*testPrint{}, funcUnits: map[*Func][]string{}, funcArms: map[*Func]int{},
		funcLines: map[*Func][]string{}, mutantsOf: map[*Func][]int{}, own: map[*Func][]*testPrint{}}
	rep := &Report{Granularity: map[string]string{}, Thresholds: in.Thresholds}
	a.load(rep)
	a.mutants()
	for _, t := range a.tests {
		for fn := range t.targets {
			a.own[fn] = append(a.own[fn], t)
		}
	}
	rep.Tests = len(a.tests)
	rep.Runs = map[string][]string{}
	for _, t := range a.tests {
		fns := []string{}
		for fn := range t.covered {
			fns = append(fns, fn.File+"#"+fn.Label())
		}
		sort.Strings(fns)
		rep.Runs[t.c.ID] = fns
	}
	rep.Setup = a.findSetupCode()
	rep.Retested, rep.OnlyGuard = a.dependencies()
	rep.SamePath = a.samePath()
	rep.SameAssertion = a.sameAssertion()
	return rep
}

func key(file, part string) string { return file + "\x00" + part }

// joinGranularity is a language's granularity over its modules: one module
// measured by line next to one by branch is "branch+line", never "branch".
func joinGranularity(have, add string) string {
	if have == "" {
		return add
	}
	parts := strings.Split(have, "+")
	for _, p := range parts {
		if p == add {
			return have
		}
	}
	parts = append(parts, add)
	sort.Strings(parts)
	return strings.Join(parts, "+")
}

// load resolves every doc's universe and every known test's footprint.
func (a *analysis) load(rep *Report) {
	cases := map[string]Case{}
	for _, c := range a.in.Cases {
		cases[c.ID] = c
	}
	for _, d := range a.in.Docs {
		if d.Granularity != "" {
			rep.Granularity[d.Language] = joinGranularity(rep.Granularity[d.Language], d.Granularity)
		}
		for path, f := range d.Files {
			sf := a.ix.file(path)
			if sf == nil {
				continue
			}
			for _, u := range f.Units {
				if fn := sf.at(u.Line, false); fn != nil {
					a.funcUnits[fn] = append(a.funcUnits[fn], key(path, u.ID))
					if u.Kind != KindBlock && u.Kind != KindProbe && u.Kind != KindRegion || sf.onBranchPoint(u) {
						a.funcArms[fn]++
					}
				}
			}
			for _, l := range f.Lines {
				if fn := sf.at(l, true); fn != nil {
					a.funcLines[fn] = append(a.funcLines[fn], key(path, itoa(l)))
				}
			}
		}
		for id, t := range d.Tests {
			c, ok := cases[id]
			if a.in.Cases != nil && !ok {
				continue // not in the latest results (stale or flaky)
			}
			if !ok {
				c = Case{ID: id, Base: id}
			}
			if find := caseFiles[d.Language]; c.File == "" && find != nil {
				c.File = find(a.in.Root, d.Module, c)
			}
			a.addTest(d, c, t)
		}
	}
	sort.Slice(a.tests, func(i, j int) bool { return a.tests[i].c.ID < a.tests[j].c.ID })
}

func (a *analysis) addTest(d *Doc, c Case, t *Test) {
	tp := a.byID[c.ID]
	if tp == nil {
		tp = &testPrint{c: c, units: map[string]bool{}, lines: map[string]bool{}, covered: map[*Func]bool{}, setup: map[*Func]bool{},
			targets: map[*Func]bool{}, kills: map[*Func]map[int]bool{}}
		a.byID[c.ID] = tp
		a.tests = append(a.tests, tp)
	}
	units := map[string]map[string]Unit{}
	for path, cov := range t.Covered {
		sf := a.ix.file(path)
		if sf == nil || d.Files[path] == nil {
			continue
		}
		if units[path] == nil {
			units[path] = map[string]Unit{}
			for _, u := range d.Files[path].Units {
				units[path][u.ID] = u
			}
		}
		setupUnits, setupLines := setOf(cov.SetupUnits), map[int]bool{}
		for _, l := range cov.SetupLines {
			setupLines[l] = true
		}
		for _, id := range cov.Units {
			u, ok := units[path][id]
			if !ok {
				continue
			}
			if setupUnits[id] { // only fixtures ran it: not the test's footprint
				if fn := sf.at(u.Line, false); fn != nil {
					tp.setup[fn] = true
				}
				continue
			}
			tp.units[key(path, id)] = true
			if fn := sf.at(u.Line, false); fn != nil {
				tp.covered[fn] = true
			}
		}
		for _, l := range cov.Lines {
			if setupLines[l] {
				if fn := sf.at(l, true); fn != nil {
					tp.setup[fn] = true
				}
				continue
			}
			tp.lines[key(path, itoa(l))] = true
			if fn := sf.at(l, true); fn != nil {
				tp.covered[fn] = true
			}
		}
	}
	for _, target := range t.Targets {
		if sf := a.ix.file(target.File); sf != nil {
			for _, fn := range sf.targets(target) {
				tp.targets[fn] = true
			}
		}
	}
	narrowOverloads(tp)
}

// narrowOverloads keeps, of targets sharing one label (Rust's `impl From<A>
// for T` and `impl From<B> for T` are both T/from; Java overloads), the ones
// the test ran. A static reader resolves a call by name and cannot tell
// them apart; the footprint can. When the test ran none of them, all stay.
func narrowOverloads(tp *testPrint) {
	byLabel := map[string][]*Func{}
	for fn := range tp.targets {
		byLabel[fn.File+"#"+fn.Label()] = append(byLabel[fn.File+"#"+fn.Label()], fn)
	}
	for _, fns := range byLabel {
		if len(fns) < 2 || !slices.ContainsFunc(fns, func(fn *Func) bool { return tp.covered[fn] }) {
			continue
		}
		for _, fn := range fns {
			if !tp.covered[fn] {
				delete(tp.targets, fn)
			}
		}
	}
}

// findSetupCode marks the functions fixtures run for at least half of the
// tests that run them (Report.Setup) and returns their names.
func (a *analysis) findSetupCode() []string {
	ran, setup := map[*Func]int{}, map[*Func]int{}
	for _, t := range a.tests {
		for fn := range t.setup {
			setup[fn]++
			ran[fn]++
		}
		for fn := range t.covered {
			if !t.setup[fn] {
				ran[fn]++
			}
		}
	}
	a.setupCode = map[*Func]bool{}
	out := []string{}
	for fn, n := range setup {
		if 2*n >= ran[fn] {
			a.setupCode[fn] = true
			out = append(out, fn.File+"#"+fn.Label())
		}
	}
	sort.Strings(out)
	return out
}

// mutants maps every mutant onto its function and every kill onto its test.
func (a *analysis) mutants() {
	a.mutantFn = make([]*Func, len(a.in.Mutants))
	for i, m := range a.in.Mutants {
		sf := a.ix.file(m.File)
		if sf == nil {
			continue
		}
		name := strings.TrimPrefix(strings.TrimPrefix(m.Form, "defn-/"), "defn/")
		if fn := sf.named(m.Namespace, name); fn != nil {
			a.mutantFn[i] = fn
			a.mutantsOf[fn] = append(a.mutantsOf[fn], i)
		}
	}
	for _, t := range a.tests {
		t.all = append([]int(nil), a.in.Kills[t.c.ID]...)
		sort.Ints(t.all)
		for _, k := range t.all {
			if k < 0 || k >= len(a.mutantFn) || a.mutantFn[k] == nil {
				continue
			}
			fn := a.mutantFn[k]
			if t.kills[fn] == nil {
				t.kills[fn] = map[int]bool{}
			}
			t.kills[fn][k] = true
		}
	}
}

// deps is covered(T) minus targets(T), by label.
func (t *testPrint) deps() []*Func {
	var out []*Func
	for fn := range t.covered {
		if !t.targets[fn] {
			out = append(out, fn)
		}
	}
	sortFuncs(out)
	return out
}

func sortFuncs(fns []*Func) {
	sort.Slice(fns, func(i, j int) bool {
		if fns[i].Label() != fns[j].Label() {
			return fns[i].Label() < fns[j].Label()
		}
		return fns[i].File < fns[j].File
	})
}

// ownCoverage is the share of fn's units (else body lines) its own tests cover.
func (a *analysis) ownCoverage(fn *Func) float64 {
	universe, lines := a.funcUnits[fn], false
	if len(universe) == 0 {
		universe, lines = a.funcLines[fn], true
	}
	if len(universe) == 0 {
		return 0
	}
	hit := 0
	for _, k := range universe {
		for _, o := range a.own[fn] {
			if lines && o.lines[k] || !lines && o.units[k] {
				hit++
				break
			}
		}
	}
	return float64(hit) / float64(len(universe))
}

// ownKills is kills(own(f), f).
func (a *analysis) ownKills(fn *Func) map[int]bool {
	out := map[int]bool{}
	for _, o := range a.own[fn] {
		for k := range o.kills[fn] {
			out[k] = true
		}
	}
	return out
}

func (a *analysis) ownIDs(fn *Func) []string {
	var ids []string
	for _, o := range a.own[fn] {
		ids = append(ids, o.c.ID)
	}
	sort.Strings(ids)
	return ids
}

// dependencies is "re-tested dependency" and "only guard of a dependency".
func (a *analysis) dependencies() ([]Retested, []OnlyGuard) {
	var retested []Retested
	var only []OnlyGuard
	for _, t := range a.tests {
		for _, fn := range t.deps() {
			mine := t.kills[fn]
			if len(mine) == 0 {
				continue
			}
			own := a.ownKills(fn)
			setup := a.setupCode[fn]
			var extra []int
			for k := range mine {
				if !own[k] {
					extra = append(extra, k)
				}
			}
			if len(extra) > 0 {
				sort.Ints(extra)
				g := OnlyGuard{Test: t.c.ID, Function: fn.Label(), File: fn.File, Own: a.ownIDs(fn)}
				for _, k := range extra {
					g.Mutants = append(g.Mutants, a.in.Mutants[k].ID)
					g.Labels = append(g.Labels, a.mutantLabel(k))
				}
				only = append(only, g)
				continue
			}
			coverage, total := a.ownCoverage(fn), len(a.mutantsOf[fn])
			score := 0.0
			if total > 0 {
				score = float64(len(own)) / float64(total)
			}
			if !setup && len(a.own[fn]) > 0 && coverage >= a.in.Thresholds.OwnCoverage && score >= a.in.Thresholds.OwnScore {
				retested = append(retested, Retested{Test: t.c.ID, Function: fn.Label(), File: fn.File, Kills: len(mine),
					Own: a.ownIDs(fn), OwnCoverage: coverage, OwnKilled: len(own), Mutants: total})
			}
		}
	}
	return retested, only
}

func (a *analysis) mutantLabel(k int) string {
	m := a.in.Mutants[k]
	line := 0
	if sf := a.ix.file(m.File); sf != nil {
		line = sf.lineOf(m.Start)
	}
	change := m.Original + " -> " + m.Mutant
	if m.Mutant == "" {
		change = "delete " + m.Original
	}
	return m.File + ":" + itoa(line) + " " + change
}

// weighty: a target with no unit and no mutant (a plain constructor or
// accessor) has no behaviour two tests could share. A Go block, a JaCoCo
// probe or an llvm region outside every branch point arm is straight-line code, which every
// function has: it does not count.
func (a *analysis) weighty(fn *Func) bool {
	return a.funcArms[fn] > 0 || len(a.mutantsOf[fn]) > 0
}

// shared is the weighty targets of every test in ts, heaviest first.
func (a *analysis) shared(ts ...*testPrint) []string {
	var fns []*Func
	for fn := range ts[0].targets {
		ok := a.weighty(fn)
		for _, t := range ts[1:] {
			ok = ok && t.targets[fn]
		}
		if ok {
			fns = append(fns, fn)
		}
	}
	sortFuncs(fns)
	weight := func(fn *Func) int { return len(a.funcUnits[fn]) + len(a.mutantsOf[fn]) }
	sort.SliceStable(fns, func(i, j int) bool { return weight(fns[i]) > weight(fns[j]) })
	out := make([]string, len(fns))
	for i, fn := range fns {
		out[i] = fn.Label()
	}
	return out
}

// samePath: pairs with equal non-empty kill sets, different bases, a
// shared weighty target and a footprint Jaccard at or above the threshold.
func (a *analysis) samePath() []SamePath {
	buckets := map[string][]*testPrint{}
	var keys []string
	for _, t := range a.tests {
		if len(t.all) == 0 {
			continue
		}
		k := intsKey(t.all)
		if buckets[k] == nil {
			keys = append(keys, k)
		}
		buckets[k] = append(buckets[k], t)
	}
	var out []SamePath
	for _, k := range keys {
		ts := buckets[k]
		for i := range ts {
			for j := i + 1; j < len(ts); j++ {
				x, y := ts[i], ts[j]
				if x.c.Base == y.c.Base {
					continue
				}
				targets := a.shared(x, y)
				if len(targets) == 0 || a.onlySetup(x, y) {
					continue
				}
				jac := jaccard(x.units, y.units)
				if len(x.units) == 0 && len(y.units) == 0 {
					jac = jaccard(x.lines, y.lines)
				}
				if jac >= a.in.Thresholds.SamePath {
					out = append(out, SamePath{A: x.c.ID, B: y.c.ID, Targets: targets, Jaccard: jac, Kills: len(x.all)})
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].A != out[j].A {
			return out[i].A < out[j].A
		}
		return out[i].B < out[j].B
	})
	return out
}

// onlySetup: the pair shares nothing but the setup path, every shared
// target and every kill in setup code (flask: test_app_freed_on_zero_refcount
// and test_open_resource[r] build an app and kill the same 7 Flask.__init__
// mutants). A pair whose kills reach past it (Flask(static_url_path=...)
// then a request) is kept.
func (a *analysis) onlySetup(x, y *testPrint) bool {
	for fn := range x.targets {
		if y.targets[fn] && a.weighty(fn) && !a.setupCode[fn] {
			return false
		}
	}
	for _, k := range x.all {
		if k < 0 || k >= len(a.mutantFn) || a.mutantFn[k] == nil || !a.setupCode[a.mutantFn[k]] {
			return false
		}
	}
	return true
}

func jaccard(x, y map[string]bool) float64 {
	shared := 0
	for k := range x {
		if y[k] {
			shared++
		}
	}
	union := len(x) + len(y) - shared
	if union == 0 {
		return 0
	}
	return float64(shared) / float64(union)
}

func intsKey(ks []int) string {
	parts := make([]string, len(ks))
	for i, k := range ks {
		parts[i] = itoa(k)
	}
	return strings.Join(parts, ",")
}

func itoa(n int) string { return strconv.Itoa(n) }

func setOf(list []string) map[string]bool {
	out := make(map[string]bool, len(list))
	for _, s := range list {
		out[s] = true
	}
	return out
}
