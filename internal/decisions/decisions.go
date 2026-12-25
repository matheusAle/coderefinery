// Package decisions is the decision state of docs/design-cli.md §4.2: who
// accepted which finding, why, and until when. The events are text first
// (.coderefinery/decisions/decisions.jsonl, appended by internal/store and
// indexed in its decision table); this package folds them into the state
// every gate reads, and appends the events `coderefinery decide` writes.
//
// Semantics:
//
//   - The state of a key is its last event (by time, then file and line).
//   - An accept holds through its expiry date (YYYY-MM-DD, inclusive, UTC);
//     once the date has passed the key is Expired and gates again.
//   - A revoke ends an acceptance; a later accept starts a new one.
//   - Keys are line-number free (internal/findings), so an acceptance
//     survives edits around the finding. A renamed file changes the key:
//     the gate maps base paths to head paths before it asks; the old
//     decision becomes stale and `decide prune` revokes it.
//   - Stale: an accepted or expired key that matches no current finding of
//     a kind the current snapshot judged. Kinds not judged are never stale,
//     so a store that has not run refine never loses refine's decisions.
//
// Gates (assay, refine, measure --gate) call Load then Apply: an accepted
// finding is still reported, with Status findings.Accepted, and never
// gates.
package decisions

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// State is a key's standing after its last event.
type State string

// States.
const (
	None     State = "none"     // no event names the key
	Accepted State = "accepted" // last event an accept that has not expired: never gates
	Expired  State = "expired"  // last event an accept whose expiry date has passed: gates again
	Revoked  State = "revoked"  // last event a revoke: gates
)

// Entry is a key's last event and the state it gives at the Set's time.
type Entry struct {
	store.Decision
	State State
}

// Note is how a report prints an accepted finding: "accepted (who: why)".
func (e Entry) Note() string {
	if e.State != Accepted {
		return ""
	}
	return "accepted (" + e.Who + ": " + e.Why + ")"
}

// Set is the folded decision state at one moment.
type Set struct {
	now  time.Time
	last map[findings.Key]store.Decision
}

// Load folds the store's decision events (Open imported the text) at now.
func Load(ctx context.Context, s *store.Store, now time.Time) (*Set, error) {
	events, err := s.Decisions(ctx)
	if err != nil {
		return nil, err
	}
	return New(events, now), nil
}

// New folds events, in store.Decisions order, at now.
func New(events []store.Decision, now time.Time) *Set {
	return &Set{now: now, last: store.DecisionState(events)}
}

// Lookup is the state of k (State None when no event names it).
func (s *Set) Lookup(k findings.Key) Entry {
	d, ok := s.last[k]
	switch {
	case !ok:
		return Entry{State: None}
	case d.Verdict == store.Revoke:
		return Entry{Decision: d, State: Revoked}
	case d.Active(s.now):
		return Entry{Decision: d, State: Accepted}
	}
	return Entry{Decision: d, State: Expired}
}

// Accepted is the accept event covering k, when k is accepted now.
func (s *Set) Accepted(k findings.Key) (store.Decision, bool) {
	e := s.Lookup(k)
	return e.Decision, e.State == Accepted
}

// Apply sets Status findings.Accepted on every finding an active decision
// covers and returns how many it marked. report.Exit then never gates them.
func (s *Set) Apply(fs []findings.Finding) int {
	n := 0
	for i := range fs {
		if _, ok := s.Accepted(fs[i].Key); ok {
			fs[i].Status = findings.Accepted
			n++
		}
	}
	return n
}

// Entries is every key an event names, by key.
func (s *Set) Entries() []Entry {
	out := make([]Entry, 0, len(s.last))
	for k := range s.last {
		out = append(out, s.Lookup(k))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// Stale is every accepted or expired entry whose key is not in current
// (the keys of the current snapshot's findings over their threshold) and
// whose kind judged reports as judged on that snapshot. By key.
func (s *Set) Stale(current map[findings.Key]bool, judged map[findings.Kind]bool) []Entry {
	var out []Entry
	for _, e := range s.Entries() {
		if (e.State == Accepted || e.State == Expired) && !current[e.Key] && judged[e.Key.Kind()] {
			out = append(out, e)
		}
	}
	return out
}

// Request is one `decide accept` or `decide revoke`: the same who, why,
// expiry and commit on every key.
type Request struct {
	Keys    []findings.Key
	Who     string // required
	Why     string // required (trimmed)
	Expires string // accept only: "" = never, else YYYY-MM-DD, today or later
	Commit  string // HEAD when decided; "" outside git
}

// Errors of Accept and Revoke.
var (
	ErrNoWhy       = errors.New("a reason is required: --why TEXT")
	ErrNoWho       = errors.New("who decides is required: --who NAME (default: git config user.email)")
	ErrNoKeys      = errors.New("no finding to decide")
	ErrNotAccepted = errors.New("not accepted")
)

// Accept appends one accept event per key (text first, then the index).
// It validates the whole request before writing anything.
func Accept(ctx context.Context, st *store.Store, now time.Time, r Request) ([]store.Decision, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	var expires *string
	if r.Expires != "" {
		day, err := time.Parse(time.DateOnly, r.Expires)
		if err != nil {
			return nil, fmt.Errorf("--expires %q: want YYYY-MM-DD", r.Expires)
		}
		if day.Format(time.DateOnly) < now.UTC().Format(time.DateOnly) {
			return nil, fmt.Errorf("--expires %s is in the past", r.Expires)
		}
		expires = &r.Expires
	}
	return appendAll(ctx, st, now, r, store.Accept, expires)
}

// Revoke appends one revoke event per key. Every key must be accepted or
// expired now (revoking nothing would only add noise to the file).
func Revoke(ctx context.Context, st *store.Store, now time.Time, r Request) ([]store.Decision, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	set, err := Load(ctx, st, now)
	if err != nil {
		return nil, err
	}
	for _, k := range r.Keys {
		if e := set.Lookup(k); e.State != Accepted && e.State != Expired {
			return nil, fmt.Errorf("%s: %w (%s)", k, ErrNotAccepted, e.State)
		}
	}
	return appendAll(ctx, st, now, r, store.Revoke, nil)
}

func (r *Request) check() error {
	r.Why, r.Who = strings.TrimSpace(r.Why), strings.TrimSpace(r.Who)
	switch {
	case len(r.Keys) == 0:
		return ErrNoKeys
	case r.Why == "":
		return ErrNoWhy
	case r.Who == "":
		return ErrNoWho
	}
	for _, k := range r.Keys {
		if err := k.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// appendAll writes one event per key, stamped now (RFC 3339 UTC, whole
// seconds, as the store stamps).
func appendAll(ctx context.Context, st *store.Store, now time.Time, r Request, v store.Verdict, expires *string) ([]store.Decision, error) {
	at := now.UTC().Format(time.RFC3339)
	var out []store.Decision
	for _, k := range r.Keys {
		d := store.Decision{Schema: store.TextSchema, Key: k, Verdict: v, Who: r.Who, Why: r.Why, At: at, Expires: expires, Commit: r.Commit}
		if err := st.AppendDecision(ctx, d); err != nil {
			return out, err
		}
		out = append(out, d)
	}
	return out, nil
}
