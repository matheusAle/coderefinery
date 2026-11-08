package impact

// Selection (docs/design-cli.md §4.4 step 3): which tests of one module a
// change can affect. A test runs when
//
//	(a) it lives in a new or changed test file (the whole file runs);
//	(b) its base footprint touches a changed function: a hunk's base-side
//	    lines, widened to every function enclosing them (a pure insertion
//	    uses its enclosing base function); hunk lines outside any function
//	    are matched line by line;
//	(c) it has no footprint in the base (nothing says what it runs);
//	(d) it touches a deleted source file.
//
// The whole module runs when a changed file matches impact.full-run-on, is
// not a source file (a data file a test may read), is a test helper no test
// lives in, or when the base has no per-test footprints for the module
// (module level: an unchanged module keeps its runs by input hash). Files
// matching impact.ignore never count. When nothing is selected but a source
// file changed, the cheapest test runs (an anchor): the coverage tool must
// report the changed file's executable lines and arms.

import (
	"context"
	"fmt"
	"os/exec"
	"path"
	"sort"
	"strings"

	"github.com/matheusAle/coderefinery/internal/change"
	"github.com/matheusAle/coderefinery/internal/crap"
	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/source"
	"github.com/matheusAle/coderefinery/internal/store"
)

// Input is one module to select for.
type Input struct {
	Root    string // absolute project root
	Base    *Base
	Runs    ModuleRuns
	Changes *change.Changes
	Module  string // module dir relative to the root, "." at the root
	Lang    string
	// Owns reports whether a repo-relative path belongs to this module (its
	// deepest module dir): a change elsewhere does not concern it.
	Owns      func(path string) bool
	Ignore    []string // impact.ignore globs
	FullRunOn []string // impact.full-run-on globs
}

// Selection is what runs and what carries for one module.
type Selection struct {
	// Whole, when set, is why the whole module runs (no selection).
	Whole string `json:"whole,omitempty"`
	// Unchanged: nothing the module owns changed; every test carries and
	// nothing runs.
	Unchanged bool `json:"unchanged,omitempty"`
	// Picks are the base tests that run, by key, each with why.
	Picks []Pick `json:"picks"`
	// Files are the head test files whose tests all run (new or changed).
	Files []string `json:"files"`
	// Dropped are base tests whose test file is gone: not carried.
	Dropped []string `json:"dropped,omitempty"`
	// Total is the base's test count (parent rows left out).
	Total int `json:"total"`
	// Changed are the module's changed paths (head side; deleted: base side).
	Changed []string `json:"changed"`

	tests      []store.Test            // the base results run
	footprints []store.Footprint       // the base footprints run
	inFiles    map[string]bool         // base tests living in a changed test file: they run with it
	changes    map[string]*change.File // the module's changed files by head path
	deleted    map[string]bool         // the module's deleted base paths
	fvOf       map[string]int64        // base file version by base path (footprinted files)
	picked     map[string]bool
}

// Pick is one selected base test.
type Pick struct {
	Key string `json:"key"`
	Why string `json:"why"`
}

// Keys is the selected base test keys, sorted.
func (s *Selection) Keys() []string {
	out := make([]string, len(s.Picks))
	for i, p := range s.Picks {
		out[i] = p.Key
	}
	return out
}

// Runs reports whether anything must run: a selection, test files, or a
// changed source file whose head coverage only a run can tell.
func (s *Selection) Runs() bool { return s.Whole != "" || len(s.Picks) > 0 || len(s.Files) > 0 }

// carries reports whether a base test is carried onto the head: neither
// selected nor in a changed or deleted test file.
func (s *Selection) carries(t store.Test) bool {
	return !s.picked[t.Key] && !s.inFiles[t.Key] && !contains(s.Dropped, t.Key)
}

func (s *Selection) pick(key, why string) {
	if s.picked[key] || s.inFiles[key] {
		return
	}
	s.picked[key] = true
	s.Picks = append(s.Picks, Pick{Key: key, Why: why})
}

// Select picks the module's tests for the change.
func Select(ctx context.Context, in Input) (*Selection, error) {
	sel := &Selection{Picks: []Pick{}, Files: []string{}, Changed: []string{}, inFiles: map[string]bool{},
		changes: map[string]*change.File{}, deleted: map[string]bool{}, fvOf: map[string]int64{}, picked: map[string]bool{}}
	for p, f := range in.Changes.Files {
		if (in.Owns(p) || f.OldPath != "" && in.Owns(f.OldPath)) && !Matches(in.Ignore, in.Module, p) {
			sel.changes[p] = f
			sel.Changed = append(sel.Changed, p)
		}
	}
	for p := range in.Changes.Deleted {
		if in.Owns(p) && !Matches(in.Ignore, in.Module, p) {
			sel.deleted[p] = true
			sel.Changed = append(sel.Changed, p)
		}
	}
	sort.Strings(sel.Changed)
	if !in.Runs.Has(store.Results) {
		sel.Whole = "the base snapshot did not measure this module"
		return sel, nil
	}
	var err error
	if sel.tests, err = in.Base.Store.Tests(ctx, in.Runs.Results.ID); err != nil {
		return nil, err
	}
	for _, t := range sel.tests {
		if !t.Parent {
			sel.Total++
		}
	}
	if len(sel.Changed) == 0 {
		sel.Unchanged = true
		return sel, nil
	}
	for _, p := range sel.Changed {
		if Matches(in.FullRunOn, in.Module, p) {
			sel.Whole = p + " changed (impact.full-run-on)"
			return sel, nil
		}
		if discover.LanguageOf(p) == "" {
			sel.Whole = p + " changed and is not a source file (a test may read it)"
			return sel, nil
		}
	}
	if !in.Runs.Has(store.Footprints) {
		sel.Whole = "the base has no per-test footprints for this module (module-level selection: measure --per-test the base)"
		return sel, nil
	}
	if sel.footprints, err = in.Base.Store.Footprints(ctx, in.Runs.Footprints.ID); err != nil {
		return nil, err
	}
	for _, fp := range sel.footprints {
		sel.fvOf[fp.Path] = fp.FileVersion
	}
	if why := sel.testFiles(in); why != "" {
		sel.Whole = why
		return sel, nil
	}
	if err := sel.sources(ctx, in); err != nil {
		return nil, err
	}
	sel.unfootprinted()
	if in.Lang == "typescript" {
		if why := sel.loaded(ctx, in); why != "" {
			sel.Whole = why
			return sel, nil
		}
	}
	if len(sel.Picks) == 0 && len(sel.Files) == 0 && sel.sourceChanged() {
		sel.anchor(nil, "anchor: the cheapest test, so the run reports the changed files' coverage")
	}
	sort.Slice(sel.Picks, func(i, j int) bool { return sel.Picks[i].Key < sel.Picks[j].Key })
	sort.Strings(sel.Files)
	sort.Strings(sel.Dropped)
	return sel, nil
}

// testFiles handles changed test files: a new or changed one runs whole;
// a deleted one drops its tests; a changed or deleted test helper no test
// lives in makes the whole module run ("" when none).
func (s *Selection) testFiles(in Input) string {
	living := map[string][]string{} // base test file -> its tests
	for _, t := range s.tests {
		if t.File != "" {
			living[t.File] = append(living[t.File], t.Key)
		}
	}
	for p := range s.deleted {
		if !discover.IsTestFile(p) {
			continue
		}
		if len(living[p]) == 0 {
			return "test helper " + p + " was deleted (which tests use it is not recorded)"
		}
		s.Dropped = append(s.Dropped, living[p]...)
	}
	for p, f := range s.changes {
		if !s.isTestChange(in, p, f) {
			continue
		}
		old := f.OldPath
		if !f.Whole && len(living[old]) == 0 && discover.IsTestFile(p) {
			return "test helper " + p + " changed (which tests use it is not recorded)"
		}
		s.Files = append(s.Files, p)
		for _, k := range living[old] {
			s.inFiles[k] = true
		}
		if in.Lang == "rust" && !discover.IsTestFile(p) && old != "" {
			for _, t := range s.tests { // unit tests have no file: their module path names it
				if t.File == "" && RustUnitTestIn(t.Key, trimModule(in.Module, old)) {
					s.inFiles[t.Key] = true
				}
			}
		}
	}
	return ""
}

// RustModulePath is the module path of a crate source file relative to the
// crate dir: src/lib.rs and src/main.rs "", src/a.rs and src/a/mod.rs "a",
// src/a/b.rs "a::b".
func RustModulePath(rel string) string {
	if i := strings.LastIndex("/"+rel, "/src/"); i >= 0 { // a workspace member's crates/x/src/...
		rel = rel[i+len("src/"):]
	}
	rel = strings.TrimSuffix(strings.TrimSuffix(rel, ".rs"), "/mod")
	if rel == "lib" || rel == "main" {
		return ""
	}
	return strings.ReplaceAll(rel, "/", "::")
}

// RustUnitTestIn reports whether a unit test id (<crate>::<module path>::
// ...::<name>) is defined in the crate source file rel.
func RustUnitTestIn(key, rel string) bool {
	_, testPath, ok := strings.Cut(key, "::")
	if !ok {
		return false
	}
	mod := RustModulePath(rel)
	return mod == "" || strings.HasPrefix(testPath, mod+"::")
}

// isTestChange: a test file, or a Rust source file whose change reaches
// its inline #[cfg(test)] module (by convention at the end of the file).
func (s *Selection) isTestChange(in Input, p string, f *change.File) bool {
	if discover.IsTestFile(p) {
		return true
	}
	if in.Lang != "rust" {
		return false
	}
	head := firstLineWith(readHead(in.Root, p), "#[cfg(test)]")
	if head > 0 && touchesFrom(f, head, false) {
		return true
	}
	if f.OldPath == "" {
		return false
	}
	base := firstLineWith(showBase(in.Root, in.Base.Commit, f.OldPath), "#[cfg(test)]")
	return base > 0 && touchesFrom(f, base, true)
}

// touchesFrom reports whether a hunk changes a line at or after from (base
// side when old, else head side).
func touchesFrom(f *change.File, from int, old bool) bool {
	if f.Whole {
		return true
	}
	for _, h := range f.Hunks {
		start, n := h.NewStart, h.NewLines
		if old {
			start, n = h.OldStart, h.OldLines
		}
		if start+n-1 >= from || n == 0 && start >= from {
			return true
		}
	}
	return false
}

// sources picks the tests touching changed or deleted source code.
func (s *Selection) sources(ctx context.Context, in Input) error {
	paths := make([]string, 0, len(s.deleted))
	for p := range s.deleted {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		if discover.IsTestFile(p) {
			continue
		}
		for _, k := range s.touchingFile(p) {
			s.pick(k, "uses "+p+", deleted")
		}
	}
	paths = paths[:0]
	for p, f := range s.changes {
		if !f.Whole && f.OldPath != "" && len(f.Hunks) > 0 && !discover.IsTestFile(p) {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	for _, p := range paths {
		f := s.changes[p]
		fv, ok := s.fvOf[f.OldPath]
		if !ok {
			continue // no test runs this file
		}
		for _, r := range changedRanges(f, baseFunctions(in, f.OldPath)) {
			keys, err := in.Base.Store.TestsTouching(ctx, in.Runs.Footprints.ID, fv, r.lo, r.hi)
			if err != nil {
				return err
			}
			for _, k := range keys {
				s.pick(k, r.why)
			}
		}
	}
	return nil
}

// touchingFile is the base tests whose footprint touches the base file.
func (s *Selection) touchingFile(p string) []string {
	set := map[string]bool{}
	for _, fp := range s.footprints {
		if fp.Path == p && (len(fp.Lines) > 0 || len(fp.Units) > 0) {
			set[fp.Test] = true
		}
	}
	return sortedKeys(set)
}

// unfootprinted picks the base tests with no footprint (rule c): failing
// or passing tests the collector saw nothing of. Skipped tests carry.
func (s *Selection) unfootprinted() {
	has := map[string]bool{}
	for _, fp := range s.footprints {
		has[fp.Test] = true
	}
	for _, t := range s.tests {
		if t.Parent || has[t.Key] || t.Status == store.TestSkip || !s.carries(t) {
			continue
		}
		s.pick(t.Key, "no footprint in the base")
	}
}

// sourceChanged: a source file of the module was added, edited or renamed
// (its head coverage needs a run: lines and unit ids may differ).
func (s *Selection) sourceChanged() bool {
	for p, f := range s.changes {
		if !discover.IsTestFile(p) && (f.Whole || len(f.Hunks) > 0 || f.OldPath != p) {
			return true
		}
	}
	return false
}

// anchor picks the cheapest carried test (by base duration, then key),
// among those touching base (nil: any).
func (s *Selection) anchor(among map[string]bool, why string) bool {
	best := -1
	for i, t := range s.tests {
		if t.Parent || t.Status == store.TestSkip || !s.carries(t) || among != nil && !among[t.Key] {
			continue
		}
		if best < 0 || t.Duration < s.tests[best].Duration || t.Duration == s.tests[best].Duration && t.Key < s.tests[best].Key {
			best = i
		}
	}
	if best < 0 {
		return false
	}
	s.pick(s.tests[best].Key, why)
	return true
}

// loaded makes sure, for JS/TS (coverage tools report only the files a
// test file loads), that every changed source file the base reported is
// loaded by a selected test: else the cheapest test touching it runs. A
// file the base reports as executed that no test's footprint touches was
// run at load time only, by test files nobody recorded: the whole module
// runs ("" otherwise).
func (s *Selection) loaded(ctx context.Context, in Input) string {
	if !in.Runs.Has(store.Coverage) {
		return ""
	}
	rows, err := in.Base.Store.Coverage(ctx, in.Runs.Coverage.ID)
	if err != nil {
		return err.Error()
	}
	hit := map[string]bool{}
	for _, r := range rows {
		hit[r.Path] = len(r.Hit) > 0
	}
	paths := make([]string, 0, len(s.changes))
	for p, f := range s.changes {
		if !discover.IsTestFile(p) && !f.Whole && (len(f.Hunks) > 0 || f.OldPath != p) {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	for _, p := range paths {
		old := s.changes[p].OldPath
		touching := map[string]bool{}
		for _, k := range s.touchingFile(old) {
			touching[k] = true
		}
		loadedBy := false
		for k := range touching {
			loadedBy = loadedBy || s.picked[k] || s.inFiles[k]
		}
		if loadedBy {
			continue
		}
		if len(touching) > 0 && s.anchor(touching, "loads "+p+" (the run must report its coverage)") {
			continue
		}
		if hit[old] {
			return p + " is run at load time only, by test files impact cannot name: the whole module runs"
		}
	}
	return ""
}

// lineRange is base-side lines lo..hi and why tests touching them run.
type lineRange struct {
	lo, hi int
	why    string
}

// changedRanges is the base-side ranges a file's hunks change: each
// enclosing function whole, else the hunk lines themselves.
func changedRanges(f *change.File, fns []span) []lineRange {
	var out []lineRange
	seen := map[span]bool{}
	for _, h := range f.Hunks {
		lo, hi := h.OldStart, h.OldStart+h.OldLines-1
		insertion := h.OldLines == 0
		enclosing := false
		for _, fn := range fns {
			inside := !insertion && fn.lo <= hi && fn.hi >= lo || insertion && fn.lo <= h.OldStart && h.OldStart+1 <= fn.hi
			if !inside {
				continue
			}
			enclosing = true
			if !seen[fn] {
				seen[fn] = true
				out = append(out, lineRange{fn.lo, fn.hi, fmt.Sprintf("changes %s (%s:%d)", fn.name, f.Path, mapOr(f, fn.lo))})
			}
		}
		if !enclosing && !insertion {
			out = append(out, lineRange{lo, hi, fmt.Sprintf("changes %s:%d", f.Path, h.NewStart)})
		}
	}
	return out
}

// mapOr is the head line of a base line, or the base line when it changed.
func mapOr(f *change.File, old int) int {
	if n, ok := f.MapLine(old); ok {
		return n
	}
	return old
}

// span is one base function.
type span struct {
	lo, hi int
	name   string
}

// baseFunctions is the functions of the base version of a file (crap's
// readers), nil when the language has none or it cannot be read.
func baseFunctions(in Input, p string) []span {
	text := showBase(in.Root, in.Base.Commit, p)
	if text == "" {
		return nil
	}
	fns, err := crap.FunctionsInFile(discover.LanguageOf(p), source.DecodeReplace([]byte(text)), p, in.Root)
	if err != nil {
		return nil
	}
	out := make([]span, 0, len(fns))
	for _, fn := range fns {
		name := fn.Name
		if fn.Namespace != "" {
			name = fn.Namespace + "/" + fn.Name
		}
		out = append(out, span{fn.StartLine, fn.EndLine, name})
	}
	return out
}

// showBase is `git show <commit>:./<p>` run in root ("" when it fails).
func showBase(root, commit, p string) string {
	out, err := exec.Command("git", "-C", root, "show", commit+":./"+p).Output()
	if err != nil {
		return ""
	}
	return string(out)
}

func readHead(root, p string) string {
	text, err := source.Read(path.Join(root, p))
	if err != nil {
		return ""
	}
	return text
}

// firstLineWith is the 1-based line of the first occurrence of s (0: none).
func firstLineWith(text, s string) int {
	i := strings.Index(text, s)
	if i < 0 {
		return 0
	}
	return strings.Count(text[:i], "\n") + 1
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Matches reports whether a repo-relative path matches one of the globs:
// a glob without "/" matches the base name at any depth; one with "/"
// matches the path from the root or from the module dir; "**" spans any
// number of directories.
func Matches(globs []string, module, p string) bool {
	rel := trimModule(module, p)
	for _, g := range globs {
		if !strings.Contains(g, "/") {
			if ok, _ := path.Match(g, path.Base(p)); ok {
				return true
			}
			continue
		}
		if globMatch(g, p) || rel != p && globMatch(g, rel) {
			return true
		}
	}
	return false
}

// globMatch is path.Match per segment with "**" matching zero or more segments.
func globMatch(glob, p string) bool {
	return segMatch(strings.Split(glob, "/"), strings.Split(p, "/"))
}

func segMatch(g, p []string) bool {
	for len(g) > 0 {
		if g[0] == "**" {
			for i := 0; i <= len(p); i++ {
				if segMatch(g[1:], p[i:]) {
					return true
				}
			}
			return false
		}
		if len(p) == 0 {
			return false
		}
		if ok, _ := path.Match(g[0], p[0]); !ok {
			return false
		}
		g, p = g[1:], p[1:]
	}
	return len(p) == 0
}
