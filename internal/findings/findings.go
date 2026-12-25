// Package findings is the one finding model of docs/design-cli.md §4: what
// assay and refine report, what the store keeps per snapshot, what decisions
// accept and what the ratchet compares between a base and a head snapshot.
//
// A finding is identified by its Key: a string that names the thing found
// (a function, a pair, a mutation site, a test) and never a line number, so
// the same problem keeps the same key while the code around it is edited.
// Short is the 8-character id printed next to every finding; `decide`
// accepts either. Renames (git diff -M mapping base paths to head paths
// before keys are compared) are the gate's job (internal/gate), not this package's.
//
// The package is stdlib-only and imports nothing internal, so every layer
// (store, assay, refine, gate, decide, export) can share it.
package findings

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Kind is what a finding is about. It is also the prefix of its Key.
type Kind string

// The kinds of docs/design-cli.md §4.3.
const (
	Crap          Kind = "crap"           // a function at or over thresholds.crap
	Dup           Kind = "dup"            // two functions with the same structure
	JSX           Kind = "jsx"            // two JSX subtrees with the same structure
	DupTest       Kind = "dup-test"       // two test functions with the same structure
	React         Kind = "react"          // a React component or hook metric over its limit
	Survivor      Kind = "survivor"       // a mutant no test killed
	Uncovered     Kind = "uncovered"      // a mutant on a line no test executes
	LostGuard     Kind = "lost-guard"     // a mutant the baseline killed on a line no test executes now
	ZeroKill      Kind = "zero-kill"      // a test that kills no mutant
	Shadowed      Kind = "shadowed"       // a test whose every kill the kept tests also make
	Retested      Kind = "retested"       // advice: a test re-tests a dependency
	OnlyGuard     Kind = "only-guard"     // advice: a test is the only guard of a line
	SamePath      Kind = "same-path"      // advice: two tests execute the same path
	SameAssertion Kind = "same-assertion" // advice: two tests make the same assertion
	Arm           Kind = "arm"            // advice: an untested branch arm
	Level         Kind = "level"          // advice: the same function tested at several levels

	// The kinds of design-monorepo §8.4, §12.4 and §13.4.
	E2EOnly        Kind = "e2e-only"        // advice: a function only an e2e suite runs
	DependentsOnly Kind = "dependents-only" // advice: a function only other projects' suites run
	// The kinds of refine's logs section (design-cli §2.4, "Logged
	// errors"): what passing tests logged, one finding per (project,
	// signature). Their gate rule is gates.findings.<kind> beside new.
	LoggedError   Kind = "logged-error"   // an error a passing test logged
	LoggedWarning Kind = "logged-warning" // a warning a passing test logged
	Swallowed     Kind = "swallowed"      // a failure a passing test swallowed (unhandled rejection, caught panic, logged exception, leak)

	// CoverageIgnore is a coverage-ignore pragma ("coverage-ignore:<file>:<line>").
	// Advice until the gates (P5) judge it: gates.findings.coverage-ignore
	// (warn by default, or fail) applies to a new one on a changed line.
	CoverageIgnore Kind = "coverage-ignore"
)

// Layer is the command that produces a kind of finding.
type Layer string

// Layers that produce findings (measure produces none).
const (
	Assay  Layer = "assay"
	Refine Layer = "refine"
)

// Severity says whether a finding can fail a gate.
type Severity string

// Severities (docs/design-cli.md §2.8, "Gates per kind").
const (
	Gate   Severity = "gate"   // counts toward exit 3 when Over and not accepted
	Advice Severity = "advice" // reported, never gated
)

type kindInfo struct {
	layer    Layer
	severity Severity
	valued   bool // Value is a measure where higher is worse (CRAP, similarity, metric)
}

var kinds = map[Kind]kindInfo{
	Crap:          {Assay, Gate, true},
	Dup:           {Assay, Gate, true},
	JSX:           {Assay, Gate, true},
	React:         {Assay, Gate, true},
	DupTest:       {Refine, Gate, true},
	Survivor:      {Refine, Gate, false},
	Uncovered:     {Refine, Advice, false},
	LostGuard:     {Refine, Gate, false},
	ZeroKill:      {Refine, Gate, false},
	Shadowed:      {Refine, Gate, false},
	Retested:      {Refine, Advice, false},
	OnlyGuard:     {Refine, Advice, false},
	SamePath:      {Refine, Advice, false},
	SameAssertion: {Refine, Advice, false},
	Arm:           {Refine, Advice, false},
	Level:         {Refine, Advice, false},

	LoggedError:   {Refine, Gate, false},
	LoggedWarning: {Refine, Gate, false},
	Swallowed:     {Refine, Gate, false},

	E2EOnly:        {Refine, Advice, false},
	DependentsOnly: {Refine, Advice, false},
	CoverageIgnore: {Refine, Advice, false},
}

// Kinds is every known kind, sorted.
func Kinds() []Kind {
	out := make([]Kind, 0, len(kinds))
	for k := range kinds {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Known reports whether k is one of the kinds above.
func (k Kind) Known() bool { _, ok := kinds[k]; return ok }

// Layer is the command that reports k ("" for an unknown kind).
func (k Kind) Layer() Layer { return kinds[k].layer }

// Severity is whether k can gate ("" for an unknown kind).
func (k Kind) Severity() Severity { return kinds[k].severity }

// Valued reports whether k's findings carry a Value where higher is worse,
// so a head finding can be "worsened" against its base (§4.4 step 5).
func (k Kind) Valued() bool { return kinds[k].valued }

// Key is a finding's stable, line-number-free identity (§4.3), always
// "<kind>:<subject>".
type Key string

// Kind is the prefix of k before the first ':' ("" when there is none).
func (k Key) Kind() Kind {
	i := strings.IndexByte(string(k), ':')
	if i < 0 {
		return ""
	}
	return Kind(k[:i])
}

// Subject is k without its "<kind>:" prefix.
func (k Key) Subject() string {
	i := strings.IndexByte(string(k), ':')
	if i < 0 {
		return string(k)
	}
	return string(k[i+1:])
}

// Validate reports an error when k has no known kind prefix or no subject.
func (k Key) Validate() error {
	if !k.Kind().Known() {
		return fmt.Errorf("finding key %q: unknown kind %q", string(k), string(k.Kind()))
	}
	if k.Subject() == "" {
		return fmt.Errorf("finding key %q: empty subject", string(k))
	}
	return nil
}

// Short is the 8-character id of k: the first 8 hex digits of sha256(k).
func (k Key) Short() Short {
	sum := sha256.Sum256([]byte(k))
	return Short(hex.EncodeToString(sum[:4]))
}

// Short is the 8-hex-digit id printed next to every finding.
type Short string

// ShortLen is the length of a Short.
const ShortLen = 8

// ErrAmbiguous and ErrNoMatch are returned by Resolve.
var (
	ErrAmbiguous = errors.New("ambiguous finding id")
	ErrNoMatch   = errors.New("no finding matches")
)

// Resolve maps what a user typed (a full key, or a short id or a prefix of
// at least 4 of its hex digits) onto one of keys. A full key that is not in
// keys still resolves to itself when it validates, so `decide` can accept a
// finding that is not in the current snapshot.
func Resolve(arg string, keys []Key) (Key, error) {
	for _, k := range keys {
		if string(k) == arg {
			return k, nil
		}
	}
	if strings.Contains(arg, ":") {
		k := Key(arg)
		return k, k.Validate()
	}
	if len(arg) < 4 || len(arg) > ShortLen {
		return "", fmt.Errorf("%w: %q", ErrNoMatch, arg)
	}
	var hits []Key
	for _, k := range keys {
		if strings.HasPrefix(string(k.Short()), arg) {
			hits = append(hits, k)
		}
	}
	switch len(hits) {
	case 0:
		return "", fmt.Errorf("%w: %q", ErrNoMatch, arg)
	case 1:
		return hits[0], nil
	}
	return "", fmt.Errorf("%w: %q matches %d findings", ErrAmbiguous, arg, len(hits))
}

// Ref names a function inside a file: "<file>#<ns>/<name>", the building
// block of crap, dup and mutant keys. File is the repo-relative POSIX path.
func Ref(file, ns, name string) string { return file + "#" + ns + "/" + name }

// CrapKey is "crap:<file>#<ns>/<name>". React split entries pass their
// entry name as name (`<unit>#useEffect#1`, `<unit>.onX`).
func CrapKey(file, ns, name string) Key { return Key(string(Crap) + ":" + Ref(file, ns, name)) }

// PairKey is "<kind>:<a>|<b>" with a and b sorted, so the order a detector
// reports a pair in never changes its key. a and b are Refs (jsx:
// "<file>#<unit>>tag path").
func PairKey(kind Kind, a, b string) Key {
	if b < a {
		a, b = b, a
	}
	return Key(string(kind) + ":" + a + "|" + b)
}

// ReactKey is "react:<file>#<unit>#<metric>".
func ReactKey(file, unit, metric string) Key {
	return Key(string(React) + ":" + file + "#" + unit + "#" + metric)
}

// MutantKey is "<kind>:<file>#<ns>/<form>#<op>:<original>→<replacement>#<n>",
// kind Survivor, Uncovered or LostGuard; n is the 0-based ordinal of this
// site among the identical (op, original, replacement) sites of the form,
// in source order.
func MutantKey(kind Kind, file, ns, form, op, original, replacement string, n int) Key {
	return Key(string(kind) + ":" + Ref(file, ns, form) + "#" + op + ":" + original + "→" + replacement + "#" + strconv.Itoa(n))
}

// TestKey is "<kind>:<test id>" (ZeroKill, Shadowed), the test id being the
// canonical id of internal/testresult.
func TestKey(kind Kind, testID string) Key { return Key(string(kind) + ":" + testID) }

// AdviceKey is "<kind>:<subject>" for the advice kinds, whose subject the
// refine sections define (Phase 2).
func AdviceKey(kind Kind, subject string) Key { return Key(string(kind) + ":" + subject) }

// LoggedKey is "<kind>:<project>#<signature>" (kind LoggedError,
// LoggedWarning or Swallowed): what a project's passing tests logged,
// whichever tests and suites logged it, the project being its dir ("."
// the root).
func LoggedKey(kind Kind, project, signature string) Key {
	return Key(string(kind) + ":" + project + "#" + signature)
}

// CoverageIgnoreKey is "coverage-ignore:<file>:<line>" (design-monorepo
// §13.4): the pragma's line, since the gate judges it on changed lines.
func CoverageIgnoreKey(file string, line int) Key {
	return Key(string(CoverageIgnore) + ":" + file + ":" + strconv.Itoa(line))
}

// Finding is one thing assay or refine reports.
type Finding struct {
	Kind      Kind     `json:"kind"`
	Key       Key      `json:"key"`
	Short     Short    `json:"short"`
	Layer     Layer    `json:"layer"`
	Severity  Severity `json:"severity"`
	File      string   `json:"file,omitempty"` // repo-relative POSIX path of the primary location
	Line      int      `json:"line,omitempty"` // for display only; never part of Key
	Value     float64  `json:"value"`          // CRAP, similarity, metric; 0 for unvalued kinds
	Threshold float64  `json:"threshold"`      // the limit Value was judged against; 0 for unvalued kinds
	Over      bool     `json:"over"`           // at/over the threshold (gate kinds), or always true for advice and unvalued kinds
	Status    Status   `json:"status,omitempty"`
	// Detail is kind-specific data (sides of a pair, the shadowing tests,
	// the mutant's text ...), encoded as a JSON object; nil when none.
	Detail json.RawMessage `json:"detail,omitempty"`
}

// Fill sets Kind, Short, Layer and Severity from Key and validates the
// finding: a known kind, Kind matching the key prefix, Detail a JSON object
// when present. Producers build a Finding with Key and the measured fields,
// then call Fill.
func (f *Finding) Fill() error {
	if err := f.Key.Validate(); err != nil {
		return err
	}
	if f.Kind != "" && f.Kind != f.Key.Kind() {
		return fmt.Errorf("finding %q: kind %q does not match its key", string(f.Key), string(f.Kind))
	}
	f.Kind = f.Key.Kind()
	f.Short = f.Key.Short()
	f.Layer = f.Kind.Layer()
	f.Severity = f.Kind.Severity()
	if len(f.Detail) > 0 {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(f.Detail, &obj); err != nil {
			return fmt.Errorf("finding %q: detail is not a JSON object: %v", string(f.Key), err)
		}
	}
	return nil
}

// Gates reports whether f counts toward a failed gate (exit 3): a gate
// kind at or over its threshold. Decisions are checked by the caller.
func (f Finding) Gates() bool { return f.Severity == Gate && f.Over }

// Sort orders findings worst first: gate before advice, then by Value
// (higher first), then by Key, so reports and JSON are deterministic.
func Sort(fs []Finding) {
	sort.SliceStable(fs, func(i, j int) bool {
		a, b := fs[i], fs[j]
		if a.Severity != b.Severity {
			return a.Severity == Gate
		}
		if a.Value != b.Value {
			return a.Value > b.Value
		}
		return a.Key < b.Key
	})
}

// Index maps findings by key. A later duplicate key replaces an earlier one.
func Index(fs []Finding) map[Key]Finding {
	out := make(map[Key]Finding, len(fs))
	for _, f := range fs {
		out[f.Key] = f
	}
	return out
}

// Status is a head finding's classification against the base (§4.4 step 5).
type Status string

// Statuses. Accepted is set by the gate when a decision covers the key.
const (
	New       Status = "new"       // over in head, absent or under in base: a regression
	Worsened  Status = "worsened"  // over in both, head worse: gates.findings.worsened decides
	Improved  Status = "improved"  // over in both, head better: still debt, but less
	Unchanged Status = "unchanged" // over in both, same value: old debt
	Fixed     Status = "fixed"     // over in base, absent or under in head: an improvement
	Accepted  Status = "accepted"  // covered by an active decision; never gates
	// NewlyJudged is set by the gate: over in head, in a function the base
	// never judged for its kind, on a line the change did not touch. Old
	// code seen for the first time: reported, never gates.
	NewlyJudged Status = "newly-judged"
)

// Classify compares one key's base and head findings (either may be nil).
// It returns "" when neither side is over (nothing to report). Worsened
// and Improved apply only to valued kinds: a higher or lower head Value.
// Decisions, sections not judged and mutation-score changes are the
// gate's (internal/gate).
func Classify(base, head *Finding) Status {
	baseOver := base != nil && base.Over
	headOver := head != nil && head.Over
	switch {
	case headOver && !baseOver:
		return New
	case baseOver && !headOver:
		return Fixed
	case !headOver:
		return ""
	case head.Kind.Valued() && head.Value > base.Value:
		return Worsened
	case head.Kind.Valued() && head.Value < base.Value:
		return Improved
	}
	return Unchanged
}
