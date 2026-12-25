package gate

// The ratchet (docs/design-cli.md §4.4 step 5, docs/product-direction.md
// §5): every gate finding of the head snapshot is compared, by its
// line-free key, with the base snapshot's. Base keys are first moved onto
// head paths through git's rename map, and a function that moved (same
// kind and subject, another file) is paired with its old key, so a rename
// or a move keeps its findings instead of turning them into new + fixed.
// A head survivor in a function the base never mutation-tested is new
// only on a line the change wrote; elsewhere it is newly judged (warn).
// What each class does is gates.findings (new fails, worsened and newly
// judged warn by default); a new survivor the baseline shows another suite
// covering is deferred (design-monorepo §9.2) and never fails. A lost guard
// (a site the baseline killed that no test runs now) is judged against
// the baseline's kills, not its findings: it is new, or deferred when
// another suite of the baseline covers or kills the site.

import (
	"encoding/json"
	"fmt"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"slices"
	"sort"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/change"
	"github.com/coderefinery-dev/coderefinery/internal/config"
	"github.com/coderefinery-dev/coderefinery/internal/decisions"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/report"
)

// Score is a function's mutants: killed of total (killed + survived +
// uncovered), the same score measure records.
type Score struct {
	Killed int `json:"killed"`
	Total  int `json:"total"`
}

// Pct is the score in percent (100 when there is no mutant).
func (s Score) Pct() float64 {
	if s.Total == 0 {
		return 100
	}
	return 100 * float64(s.Killed) / float64(s.Total)
}

// Side is what one snapshot holds for the ratchet.
type Side struct {
	Findings  []findings.Finding
	NotJudged []report.NotJudged
	Tests     map[string]bool  // canonical test ids of the results layer (nil: no results)
	Scores    map[string]Score // mutants per function Ref "<file>#<ns>/<form>" (nil: no mutants layer)
}

func (s Side) judged(section string) bool {
	for _, nj := range s.NotJudged {
		if nj.Section == section {
			return false
		}
	}
	return true
}

func (s Side) reason(section string) string {
	for _, nj := range s.NotJudged {
		if nj.Section == section {
			return nj.Reason
		}
	}
	return ""
}

// Input is one comparison.
type Input struct {
	Base, Head Side
	Changes    *change.Changes     // nil: nothing changed (no renames, no changed code)
	Decisions  *decisions.Set      // nil: none
	Rules      config.FindingsGate // gates.findings: "fail" or "warn" per class; "" is the default (new fails, the others warn)
	Require    []string            // gates.require
	// Lenient is the per-call gate's rule (design-monorepo §11.4): a
	// section judged on one side only blocks (exit 4) only through Require,
	// and the head's findings in a section the base did not judge are
	// first-judged: new on a line the change added or edited, newly judged
	// elsewhere. Without it such a section blocks and only the head
	// findings in changed code are compared.
	Lenient bool
	// Defer says why a new survivor or lost guard is deferred ("" when it
	// is not): the baseline shows another suite covering its function (a
	// lost guard: covering or killing the site), so this call cannot judge
	// it (design-monorepo §9.2). nil defers nothing.
	Defer  func(Entry) string
	Labels map[findings.Kind]string // totals labels; DefaultLabels when nil
}

// Deferred is the class of a new survivor another suite may kill, or of a
// new lost guard another suite may still guard: listed, never gating,
// judged by store merge (design-monorepo §9.2, §11.3).
const Deferred findings.Status = "deferred"

// rules is r with every unset class at its default.
func rules(r config.FindingsGate) config.FindingsGate {
	for _, f := range []struct {
		v   *string
		def string
	}{{&r.New, config.Fail}, {&r.Worsened, config.Warn}, {&r.NewlyJudged, config.Warn}, {&r.CoverageIgnore, config.Warn},
		{&r.LoggedError, config.Fail}, {&r.LoggedWarning, config.Warn}, {&r.Swallowed, config.Fail}} {
		if *f.v == "" {
			*f.v = f.def
		}
	}
	return r
}

// Acceptance is the decision that accepts an entry.
type Acceptance struct {
	Key     findings.Key `json:"key"`
	Who     string       `json:"who"`
	Why     string       `json:"why"`
	Expires *string      `json:"expires"`
}

// Entry is one classified finding.
type Entry struct {
	Class    findings.Status   `json:"class"` // new, newly-judged, deferred, worsened, improved, unchanged, fixed
	Key      findings.Key      `json:"key"`   // the head key (the base key, renamed, for fixed)
	Short    findings.Short    `json:"short"`
	Kind     findings.Kind     `json:"kind"`
	File     string            `json:"file,omitempty"`
	Line     int               `json:"line,omitempty"`
	Before   *float64          `json:"before"` // base value: CRAP, score, metric, mutation score %; nil when absent or unvalued
	After    *float64          `json:"after"`
	From     findings.Key      `json:"from,omitempty"` // the base key when a rename or a move changed it
	Note     string            `json:"note,omitempty"`
	Accepted *Acceptance       `json:"accepted,omitempty"`
	Gates    bool              `json:"gates"` // counts toward exit 3
	Head     *findings.Finding `json:"head,omitempty"`
	Base     *findings.Finding `json:"base,omitempty"`
}

// Total is one count before → after ("CRAP ≥ 10 functions: 290 → 291").
// A side whose section was not judged has nil.
type Total struct {
	Name   string   `json:"name"`
	Label  string   `json:"label"`
	Before *float64 `json:"before"`
	After  *float64 `json:"after"`
}

// SectionState is a gate section that could not be compared.
type SectionState struct {
	Section string `json:"section"`
	Side    string `json:"side"` // base, head or both
	Reason  string `json:"reason"`
	Blocks  bool   `json:"blocks"` // makes the exit 4 (when nothing regressed)
}

// Outcome is the ratchet's verdict.
type Outcome struct {
	Entries     []Entry             `json:"entries"` // by class, then worst first
	Totals      []Total             `json:"totals"`
	NotJudged   []SectionState      `json:"not_judged"`
	Regressions int                 `json:"regressions"` // entries that gate
	Rules       config.FindingsGate `json:"rules"`
	Exit        int                 `json:"exit"`
}

// Class lists the entries of one class.
func (o *Outcome) Class(c findings.Status) []Entry {
	var out []Entry
	for _, e := range o.Entries {
		if e.Class == c {
			out = append(out, e)
		}
	}
	return out
}

// Count is how many entries of class c no decision accepts; c Accepted
// counts the accepted entries of every class.
func (o *Outcome) Count(c findings.Status) int {
	n := 0
	for _, e := range o.Entries {
		if (c == findings.Accepted && e.Accepted != nil) || (e.Class == c && e.Accepted == nil) {
			n++
		}
	}
	return n
}

// sectionOf is the assay/refine section each gate kind belongs to.
var sectionOf = map[findings.Kind]string{
	findings.Crap: "crap", findings.Dup: "dry", findings.JSX: "jsx", findings.React: "react",
	findings.Survivor: "gaps", findings.LostGuard: "gaps", findings.ZeroKill: "kills", findings.Shadowed: "kills", findings.DupTest: "dups",
	findings.LoggedError: "logs", findings.LoggedWarning: "logs", findings.Swallowed: "logs",
}

// GateSections are the sections that hold gate kinds, in report order.
var GateSections = []string{"crap", "dry", "jsx", "react", "gaps", "kills", "dups", "logs"}

// gateKinds are the ratcheted kinds, in report order.
var gateKinds = []findings.Kind{findings.Crap, findings.Dup, findings.JSX, findings.React, findings.Survivor,
	findings.LostGuard, findings.ZeroKill, findings.Shadowed, findings.DupTest, findings.LoggedError, findings.Swallowed,
	findings.LoggedWarning}

// DefaultLabels are the totals labels at the default thresholds.
func DefaultLabels(crap, dry, jsx float64) map[findings.Kind]string {
	return map[findings.Kind]string{
		findings.Crap:          fmt.Sprintf("CRAP ≥ %g functions", crap),
		findings.Dup:           fmt.Sprintf("duplicate pairs ≥ %.2f", dry),
		findings.JSX:           fmt.Sprintf("JSX duplicate pairs ≥ %.2f", jsx),
		findings.React:         "React metrics over their limit",
		findings.Survivor:      "surviving mutants",
		findings.LostGuard:     "lost guards (killed on the base, no test runs them now)",
		findings.ZeroKill:      "zero-kill tests",
		findings.Shadowed:      "shadowed tests",
		findings.DupTest:       fmt.Sprintf("duplicated test pairs ≥ %.2f", dry),
		findings.LoggedError:   "errors logged in passing tests (signatures)",
		findings.Swallowed:     "failures swallowed in passing tests (signatures)",
		findings.LoggedWarning: "warnings logged in passing tests (signatures)",
	}
}

// Classify applies the ratchet. The exit is 3 when an entry gates (an
// unaccepted entry of a class its rule fails: new by default, worsened or
// newly judged when set to "fail"; never a deferred one), else 4 when a
// gate section was judged on one side only (Lenient: only through
// Require) or a gates.require layer is missing, else 0.
func Classify(in Input) *Outcome {
	out := &Outcome{Rules: rules(in.Rules), Entries: []Entry{}, NotJudged: []SectionState{}}
	changes := in.Changes
	if changes == nil {
		changes = &change.Changes{Files: map[string]*change.File{}, Deleted: map[string]bool{}, Renames: map[string]string{}}
	}
	head := overGates(in.Head.Findings)
	base := map[findings.Key]findings.Finding{}
	from := map[findings.Key]findings.Key{}
	for k, f := range overGates(in.Base.Findings) {
		nk := Rekey(k, changes.Renames)
		base[nk] = f
		if nk != k {
			from[nk] = k
		}
	}
	pairMoves(head, base, from)

	keys := map[findings.Key]bool{}
	for k := range head {
		keys[k] = true
	}
	for k := range base {
		keys[k] = true
	}
	sorted := make([]findings.Key, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	slices.Sort(sorted)
	for _, k := range sorted {
		kind := k.Kind()
		sec := sectionOf[kind]
		if !in.Head.judged(sec) {
			continue
		}
		var b, h *findings.Finding
		if f, ok := base[k]; ok {
			b = &f
		}
		if f, ok := head[k]; ok {
			h = &f
		}
		e := Entry{Key: k, Kind: kind, From: from[k], Head: h, Base: b}
		// a lost guard is judged against the baseline's kills (its mutants
		// runs), whatever the baseline's own findings
		if !in.Base.judged(sec) && kind != findings.LostGuard {
			switch {
			case h == nil:
				continue
			case inChangedCode(*h, changes):
				e.Class, e.Note = findings.New, "base not judged ("+sec+"); in changed code"
			case in.Lenient:
				e.Class, e.Note = findings.NewlyJudged, "base not judged ("+sec+")"
			default:
				continue // compared only where the change wrote the code
			}
		} else {
			e.Class = findings.Classify(b, h)
			if e.Class == "" {
				continue
			}
			if e.Class == findings.New && kind == findings.Survivor {
				firstJudged(&e, in, changes)
			}
			if e.Class == findings.New && kind == findings.Shadowed && in.Base.Tests[testOf(k, changes)] {
				e.Class, e.Note = findings.Worsened, "newly shadowed: the test exists on the base"
			}
		}
		if e.Class == findings.New && kind == findings.LostGuard {
			e.Note = lostNote(*h)
		}
		if e.Class == findings.New && (kind == findings.Survivor || kind == findings.LostGuard) && in.Defer != nil {
			if why := in.Defer(e); why != "" {
				e.Class, e.Note = Deferred, why
			}
		}
		out.Entries = append(out.Entries, e)
	}
	if in.Base.judged("gaps") && in.Head.judged("gaps") {
		out.Entries = append(out.Entries, scoreEntries(in.Base.Scores, in.Head.Scores, changes.Renames)...)
	}
	for i := range out.Entries {
		finish(&out.Entries[i], in.Decisions, out.Rules)
		if out.Entries[i].Gates {
			out.Regressions++
		}
	}
	sortEntries(out.Entries)
	out.Totals = totals(in)
	out.NotJudged = sections(in)
	switch {
	case out.Regressions > 0:
		out.Exit = report.ExitGate
	case blocks(out.NotJudged):
		out.Exit = report.ExitNotJudged
	default:
		out.Exit = report.ExitOK
	}
	return out
}

// lostNote is a new lost guard's note: who killed it on the base.
func lostNote(f findings.Finding) string {
	var d struct {
		KilledBy []string `json:"killed_by"`
	}
	by := ""
	if decodeDetail(f, &d) && len(d.KilledBy) > 0 {
		by = " by " + strings.Join(d.KilledBy[:min(3, len(d.KilledBy))], ", ")
		if len(d.KilledBy) > 3 {
			by += fmt.Sprintf(" +%d more", len(d.KilledBy)-3)
		}
	}
	return "killed on the base" + by + "; no test runs this line now"
}

// overGates is the gate findings over their threshold, by key.
func overGates(fs []findings.Finding) map[findings.Key]findings.Finding {
	out := map[findings.Key]findings.Finding{}
	for _, f := range fs {
		if f.Severity == findings.Gate && f.Over && sectionOf[f.Kind] != "" {
			out[f.Key] = f
		}
	}
	return out
}

// Rekey moves the paths a base key names onto the head's through renames
// (old → new). A path is replaced only where it starts a key part: after
// the kind's ':' or a pair's '|', and followed by '#', ':', '|' or the end.
func Rekey(k findings.Key, renames map[string]string) findings.Key {
	if len(renames) == 0 {
		return k
	}
	kind, subject, ok := strings.Cut(string(k), ":")
	if !ok {
		return k
	}
	parts := strings.Split(subject, "|")
	for i, p := range parts {
		parts[i] = renamePart(p, renames)
	}
	return findings.Key(kind + ":" + strings.Join(parts, "|"))
}

func renamePart(p string, renames map[string]string) string {
	best := ""
	for old := range renames {
		if strings.HasPrefix(p, old) && len(old) > len(best) {
			rest := p[len(old):]
			if rest == "" || rest[0] == '#' || rest[0] == ':' {
				best = old
			}
		}
	}
	if best == "" {
		return p
	}
	return renames[best] + p[len(best):]
}

// moveID is a key without its file: the kind and what follows the first
// '#' of a one-sided key ("crap:a.go#pkg/F" and "crap:b.go#pkg/F" are the
// same function moved). Pair and test keys have none.
func moveID(k findings.Key) string {
	switch k.Kind() {
	case findings.Crap, findings.React, findings.Survivor:
	default:
		return ""
	}
	i := strings.IndexByte(k.Subject(), '#')
	if i < 0 {
		return ""
	}
	return string(k.Kind()) + ":" + k.Subject()[i:]
}

// pairMoves re-keys a base finding onto a head key when both are
// unmatched and are the only two with the same moveID: the function
// moved to another file.
func pairMoves(head, base map[findings.Key]findings.Finding, from map[findings.Key]findings.Key) {
	heads, bases := map[string][]findings.Key{}, map[string][]findings.Key{}
	for k := range head {
		if _, ok := base[k]; !ok {
			if id := moveID(k); id != "" {
				heads[id] = append(heads[id], k)
			}
		}
	}
	for k := range base {
		if _, ok := head[k]; !ok {
			if id := moveID(k); id != "" {
				bases[id] = append(bases[id], k)
			}
		}
	}
	for id, hs := range heads {
		bs := bases[id]
		if len(hs) != 1 || len(bs) != 1 {
			continue
		}
		f := base[bs[0]]
		delete(base, bs[0])
		base[hs[0]] = f
		if orig, ok := from[bs[0]]; ok {
			from[hs[0]] = orig
			delete(from, bs[0])
		} else {
			from[hs[0]] = bs[0]
		}
	}
}

// firstJudged reclassifies a new survivor of a function the base has no
// mutant of (it was never mutation-tested there, so its survivors were
// never classified): new on a line the change added or modified, newly
// judged on any other line. A function the base judged keeps the rule.
func firstJudged(e *Entry, in Input, changes *change.Changes) {
	ref := funcOf(e.Key, in.Head.Scores)
	if ref == "" || baseScored(ref, in.Base.Scores, changes.Renames) {
		return
	}
	if inChangedCode(*e.Head, changes) {
		e.Note = "not mutation-tested on the base; on a changed line"
		return
	}
	e.Class, e.Note = findings.NewlyJudged, "not mutation-tested on the base"
}

// funcOf is the function Ref of a mutant key: the longest of scores'
// refs the key's subject starts with, then '#' ("" when none does).
func funcOf(k findings.Key, scores map[string]Score) string {
	best := ""
	for ref := range scores {
		if len(ref) > len(best) && strings.HasPrefix(k.Subject(), ref+"#") {
			best = ref
		}
	}
	return best
}

// baseScored reports whether the base has a mutant of the head function
// ref (base paths moved onto the head's through renames).
func baseScored(ref string, base map[string]Score, renames map[string]string) bool {
	for b := range base {
		if Rekey(findings.Key(string(findings.Survivor)+":"+b), renames).Subject() == ref {
			return true
		}
	}
	return false
}

// testOf is the base test id of a test-kind head key (renames undone).
func testOf(k findings.Key, c *change.Changes) string {
	id := k.Subject()
	for old, head := range c.Renames {
		if rest, ok := strings.CutPrefix(id, head); ok && (rest == "" || rest[0] == ':' || rest[0] == '#') {
			return old + rest
		}
	}
	return id
}

// span is a file range a finding covers ([lo, hi]; 0, 0 the whole file).
type span struct {
	file   string
	lo, hi int
}

// spans is where a finding is: its detail's sides (pairs) or its own
// start_line..end_line, else its line.
func spans(f findings.Finding) []span {
	var d struct {
		StartLine int `json:"start_line"`
		EndLine   int `json:"end_line"`
		A, B      *struct {
			File      string `json:"file"`
			StartLine int    `json:"start_line"`
			EndLine   int    `json:"end_line"`
		}
	}
	_ = json.Unmarshal(f.Detail, &d)
	if d.A != nil && d.B != nil {
		return []span{{d.A.File, d.A.StartLine, d.A.EndLine}, {d.B.File, d.B.StartLine, d.B.EndLine}}
	}
	if d.StartLine > 0 && d.EndLine >= d.StartLine {
		return []span{{f.File, d.StartLine, d.EndLine}}
	}
	return []span{{f.File, f.Line, f.Line}}
}

// inChangedCode reports whether a head finding lies on code the change
// added or modified (a whole changed file when it has no line).
func inChangedCode(f findings.Finding, c *change.Changes) bool {
	for _, s := range spans(f) {
		file := c.Changed(s.file)
		switch {
		case file == nil:
		case s.lo <= 0:
			return true
		case file.Touches(s.lo, s.hi):
			return true
		}
	}
	return false
}

// scoreEntries compares per-function mutation scores where a function has
// survivors on both sides: lower is worsened, higher improved.
func scoreEntries(base, head map[string]Score, renames map[string]string) []Entry {
	if base == nil || head == nil {
		return nil
	}
	var out []Entry
	for ref, b := range base {
		k := Rekey(findings.Key(string(findings.Survivor)+":"+ref), renames)
		h, ok := head[k.Subject()]
		if !ok || b.Killed == b.Total || h.Killed == h.Total || h.Pct() == b.Pct() {
			continue
		}
		before, after := b.Pct(), h.Pct()
		e := Entry{Class: findings.Improved, Key: k, Kind: findings.Survivor, Before: &before, After: &after,
			Note: fmt.Sprintf("mutation score %.1f%% → %.1f%% (%d/%d → %d/%d killed)", before, after, b.Killed, b.Total, h.Killed, h.Total)}
		if after < before {
			e.Class = findings.Worsened
		}
		if string(k) != string(findings.Survivor)+":"+ref {
			e.From = findings.Key(string(findings.Survivor) + ":" + ref)
		}
		file, _, _ := strings.Cut(k.Subject(), "#")
		e.File = file
		out = append(out, e)
	}
	return out
}

// finish fills the display fields, applies decisions and decides whether
// the entry gates: its class's rule is "fail".
func finish(e *Entry, set *decisions.Set, r config.FindingsGate) {
	e.Short = e.Key.Short()
	shown := e.Head
	if shown == nil {
		shown = e.Base
	}
	if shown != nil {
		e.File, e.Line = shown.File, shown.Line
		if e.Kind.Valued() {
			if e.Base != nil {
				v := e.Base.Value
				e.Before = &v
			}
			if e.Head != nil {
				v := e.Head.Value
				e.After = &v
			}
		}
	}
	if e.Class != findings.Fixed && set != nil {
		for _, k := range []findings.Key{e.Key, e.From} {
			if k == "" {
				continue
			}
			if d, ok := set.Accepted(k); ok {
				e.Accepted = &Acceptance{Key: k, Who: d.Who, Why: d.Why, Expires: d.Expires}
				break
			}
		}
	}
	if e.Accepted != nil {
		return
	}
	rule := map[findings.Status]string{findings.New: r.New, findings.Worsened: r.Worsened, findings.NewlyJudged: r.NewlyJudged}[e.Class]
	e.Gates = rule == config.Fail && r.Kind(string(e.Kind)) != config.Warn
}

// classOrder is the report order of the classes.
var classOrder = map[findings.Status]int{findings.New: 0, findings.NewlyJudged: 1, Deferred: 2, findings.Worsened: 3, findings.Fixed: 4,
	findings.Improved: 5, findings.Unchanged: 6}

// sortEntries orders by class, then gating first, then kind (report
// order), then worst value first, then key.
func sortEntries(es []Entry) {
	kindOrder := map[findings.Kind]int{}
	for i, k := range gateKinds {
		kindOrder[k] = i
	}
	value := func(e Entry) float64 {
		if e.After != nil {
			return *e.After
		}
		if e.Before != nil {
			return *e.Before
		}
		return 0
	}
	sort.SliceStable(es, func(i, j int) bool {
		a, b := es[i], es[j]
		if classOrder[a.Class] != classOrder[b.Class] {
			return classOrder[a.Class] < classOrder[b.Class]
		}
		if a.Gates != b.Gates {
			return a.Gates
		}
		if kindOrder[a.Kind] != kindOrder[b.Kind] {
			return kindOrder[a.Kind] < kindOrder[b.Kind]
		}
		if value(a) != value(b) {
			return value(a) > value(b)
		}
		return a.Key < b.Key
	})
}

// totals counts each gate kind over its threshold on both sides (accepted
// ones included: the floor is what the code holds), and the overall
// mutation score when both sides have mutants.
func totals(in Input) []Total {
	labels := in.Labels
	if labels == nil {
		labels = DefaultLabels(10, 0.8, 0.8)
	}
	count := func(s Side, kind findings.Kind) *float64 {
		if !s.judged(sectionOf[kind]) {
			return nil
		}
		n := 0.0
		for _, f := range s.Findings {
			if f.Kind == kind && f.Over {
				n++
			}
		}
		return &n
	}
	var out []Total
	for _, kind := range gateKinds {
		b, h := count(in.Base, kind), count(in.Head, kind)
		if (b == nil || *b == 0) && (h == nil || *h == 0) && kind != findings.Crap {
			continue // a kind neither side has: no line
		}
		out = append(out, Total{Name: string(kind), Label: labels[kind], Before: b, After: h})
	}
	score := func(s Side) *float64 {
		if s.Scores == nil {
			return nil
		}
		var all Score
		for _, sc := range s.Scores {
			all.Killed += sc.Killed
			all.Total += sc.Total
		}
		if all.Total == 0 {
			return nil
		}
		v := all.Pct()
		return &v
	}
	if b, h := score(in.Base), score(in.Head); b != nil || h != nil {
		out = append(out, Total{Name: store.TotalMutationScore, Label: "mutation score % (killed / all sites)", Before: b, After: h})
	}
	return out
}

// sections is every gate section not judged on a side. One-sided ones
// block (exit 4): the two snapshots cannot be compared there (Lenient: the
// head's are first-judged, and only gates.require blocks). A section
// neither side judged blocks only when gates.require names a missing layer.
func sections(in Input) []SectionState {
	out := []SectionState{}
	for _, sec := range GateSections {
		bj, hj := in.Base.judged(sec), in.Head.judged(sec)
		var njs []report.NotJudged
		for _, nj := range in.Head.NotJudged {
			if nj.Section == sec {
				njs = append(njs, nj)
			}
		}
		required := len(report.Required(njs, in.Require)) > 0
		switch {
		case bj && hj:
		case !hj && bj:
			out = append(out, SectionState{Section: sec, Side: "head", Reason: in.Head.reason(sec), Blocks: !in.Lenient || required})
		case hj && !bj && in.Lenient:
			out = append(out, SectionState{Section: sec, Side: "base", Reason: in.Base.reason(sec) +
				"; head findings first-judged: new on changed lines, newly judged elsewhere"})
		case hj && !bj:
			out = append(out, SectionState{Section: sec, Side: "base", Reason: in.Base.reason(sec) +
				"; only head findings in changed code were compared", Blocks: true})
		default:
			out = append(out, SectionState{Section: sec, Side: "both", Reason: in.Head.reason(sec), Blocks: required})
		}
	}
	return out
}

func blocks(ss []SectionState) bool {
	for _, s := range ss {
		if s.Blocks {
			return true
		}
	}
	return false
}
