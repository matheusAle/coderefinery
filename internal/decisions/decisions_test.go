package decisions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

const (
	cart  = findings.Key("crap:src/shop/cart.py#shop.cart.Cart/total")
	parse = findings.Key("crap:src/parse.py#parse/parse")
	dup   = findings.Key("dup:a.py#a/f|b.py#b/g")
	short = findings.Key("zero-kill:tests/test_x.py::test_short")
)

var day1 = time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)

func open(t *testing.T, root string) *store.Store {
	t.Helper()
	s, err := store.Open(context.Background(), root, store.Options{Tool: "vtest", Now: func() time.Time { return day1 }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func eq(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %#v\nwant %#v", what, got, want)
	}
}

func states(set *Set, keys ...findings.Key) []State {
	var out []State
	for _, k := range keys {
		out = append(out, set.Lookup(k).State)
	}
	return out
}

func decisionsFile(root string) string {
	return filepath.Join(store.Dir(root), store.DecisionsDir, store.DecisionsFile)
}

// An accept is written as one JSON line, indexed, and survives deleting
// the database: the text is the truth.
func TestAcceptRoundTripsThroughTextAndDatabase(t *testing.T) {
	ctx, root := context.Background(), t.TempDir()
	s := open(t, root)
	got, err := Accept(ctx, s, day1, Request{Keys: []findings.Key{cart}, Who: "ana@x.io", Why: "  table-driven by nature ", Expires: "2027-01-31", Commit: "abc123"})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "returned event", []any{got[0].Key, got[0].Verdict, got[0].Who, got[0].Why, *got[0].Expires, got[0].At, got[0].Commit},
		[]any{cart, store.Accept, "ana@x.io", "table-driven by nature", "2027-01-31", "2026-11-08T12:00:00Z", "abc123"})
	line, err := os.ReadFile(decisionsFile(root))
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "the text line", string(line), `{"schema":1,"key":"crap:src/shop/cart.py#shop.cart.Cart/total","verdict":"accept","who":"ana@x.io","why":"table-driven by nature","at":"2026-11-08T12:00:00Z","expires":"2027-01-31","commit":"abc123"}`+"\n")
	s.Close()
	if err := os.Remove(store.DBPath(root)); err != nil {
		t.Fatal(err)
	}
	set, err := Load(ctx, open(t, root), day1)
	if err != nil {
		t.Fatal(err)
	}
	d, ok := set.Accepted(cart)
	eq(t, "re-imported from text after the DB was deleted", []any{ok, d.Who, d.Why, *d.Expires, d.Src, d.Line},
		[]any{true, "ana@x.io", "table-driven by nature", "2027-01-31", "decisions/decisions.jsonl", 1})
	eq(t, "note", set.Lookup(cart).Note(), "accepted (ana@x.io: table-driven by nature)")
}

// The last event per key decides; an acceptance holds through its expiry
// date and gates again the day after.
func TestStateIsTheLastEventAndExpiryIsInclusive(t *testing.T) {
	ctx, root := context.Background(), t.TempDir()
	s := open(t, root)
	must(t)(Accept(ctx, s, day1, Request{Keys: []findings.Key{cart, parse}, Who: "ana", Why: "legacy", Expires: "2026-11-30"}))
	must(t)(Accept(ctx, s, day1, Request{Keys: []findings.Key{dup}, Who: "ana", Why: "two dialects"}))
	must(t)(Revoke(ctx, s, day1, Request{Keys: []findings.Key{parse}, Who: "bo", Why: "fixed instead"}))
	keys := []findings.Key{cart, parse, dup, short}
	at := func(d time.Time) []State {
		set, err := Load(ctx, s, d)
		if err != nil {
			t.Fatal(err)
		}
		return states(set, keys...)
	}
	eq(t, "on the expiry day", at(time.Date(2026, 11, 30, 23, 59, 0, 0, time.UTC)), []State{Accepted, Revoked, Accepted, None})
	eq(t, "the day after", at(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)), []State{Expired, Revoked, Accepted, None})
	set, _ := Load(ctx, s, day1)
	fs := []findings.Finding{{Key: cart, Over: true}, {Key: parse, Over: true}, {Key: dup, Over: true}}
	eq(t, "marked", set.Apply(fs), 2)
	eq(t, "statuses", []findings.Status{fs[0].Status, fs[1].Status, fs[2].Status}, []findings.Status{findings.Accepted, "", findings.Accepted})
	// A later accept starts a new acceptance.
	must(t)(Accept(ctx, s, day1, Request{Keys: []findings.Key{parse}, Who: "cy", Why: "back again"}))
	set, _ = Load(ctx, s, day1)
	e := set.Lookup(parse)
	eq(t, "re-accepted", []any{e.State, e.Who, e.Why, e.Expires == nil}, []any{Accepted, "cy", "back again", true})
}

// must fails the test when a write returned an error.
func must(t *testing.T) func([]store.Decision, error) {
	t.Helper()
	return func(_ []store.Decision, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
}

// Nothing is written when a request is invalid.
func TestRequestsAreValidatedBeforeAnyWrite(t *testing.T) {
	ctx, root := context.Background(), t.TempDir()
	s := open(t, root)
	cases := []struct {
		name string
		run  func() error
		want string
	}{
		{"no reason", func() error {
			_, err := Accept(ctx, s, day1, Request{Keys: []findings.Key{cart}, Who: "ana", Why: "   "})
			return err
		}, ErrNoWhy.Error()},
		{"no who", func() error {
			_, err := Accept(ctx, s, day1, Request{Keys: []findings.Key{cart}, Why: "x"})
			return err
		}, ErrNoWho.Error()},
		{"no key", func() error { _, err := Accept(ctx, s, day1, Request{Who: "a", Why: "x"}); return err }, ErrNoKeys.Error()},
		{"unknown kind", func() error {
			_, err := Accept(ctx, s, day1, Request{Keys: []findings.Key{cart, "nope:x"}, Who: "a", Why: "x"})
			return err
		}, `unknown kind "nope"`},
		{"bad date", func() error {
			_, err := Accept(ctx, s, day1, Request{Keys: []findings.Key{cart}, Who: "a", Why: "x", Expires: "31/01/2027"})
			return err
		}, "want YYYY-MM-DD"},
		{"past date", func() error {
			_, err := Accept(ctx, s, day1, Request{Keys: []findings.Key{cart}, Who: "a", Why: "x", Expires: "2026-11-07"})
			return err
		}, "--expires 2026-11-07 is in the past"},
		{"revoke what is not accepted", func() error {
			_, err := Revoke(ctx, s, day1, Request{Keys: []findings.Key{cart}, Who: "a", Why: "x"})
			return err
		}, "crap:src/shop/cart.py#shop.cart.Cart/total: not accepted (none)"},
	}
	for _, c := range cases {
		if err := c.run(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v, want %q", c.name, err, c.want)
		}
	}
	if _, err := os.Stat(decisionsFile(root)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an invalid request wrote the file: %v", err)
	}
	set, _ := Load(ctx, s, day1)
	eq(t, "no events", len(set.Entries()), 0)
}

// Two processes appending at once each write whole lines (one write(2) on
// O_APPEND), so the file and the index hold every event, as after a
// merge=union of two branches.
func TestConcurrentAppendsKeepEveryLine(t *testing.T) {
	ctx, root := context.Background(), t.TempDir()
	a, b := open(t, root), open(t, root)
	var wg sync.WaitGroup
	keys := func(prefix string) []findings.Key {
		var out []findings.Key
		for i := range 20 {
			out = append(out, findings.Key("crap:"+prefix+".py#m/f"+string(rune('a'+i))))
		}
		return out
	}
	for _, w := range []struct {
		s    *store.Store
		keys []findings.Key
	}{{a, keys("one")}, {b, keys("two")}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, k := range w.keys {
				if _, err := Accept(ctx, w.s, day1, Request{Keys: []findings.Key{k}, Who: "w", Why: "load"}); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	raw, _ := os.ReadFile(decisionsFile(root))
	eq(t, "lines in the file", strings.Count(string(raw), "\n"), 40)
	if _, err := a.ImportText(ctx); err != nil {
		t.Fatal(err)
	}
	set, _ := Load(ctx, a, day1)
	n := 0
	for _, e := range set.Entries() {
		if e.State == Accepted {
			n++
		}
	}
	eq(t, "accepted keys in the index", n, 40)
	_, ok := set.Accepted("crap:two.py#m/ft")
	eq(t, "the last key of the second writer", ok, true)
}

// A hand edit of the text (a reviewer drops a line in the pull request)
// is re-imported on the next open: the whole file, since its prefix changed.
func TestReimportAfterAManualTextEdit(t *testing.T) {
	ctx, root := context.Background(), t.TempDir()
	s := open(t, root)
	must(t)(Accept(ctx, s, day1, Request{Keys: []findings.Key{cart}, Who: "ana", Why: "one"}))
	must(t)(Accept(ctx, s, day1, Request{Keys: []findings.Key{parse}, Who: "ana", Why: "two"}))
	s.Close()
	raw, _ := os.ReadFile(decisionsFile(root))
	lines := strings.SplitAfter(string(raw), "\n")
	edited := strings.Replace(lines[1], `"why":"two"`, `"why":"two, reworded"`, 1)
	if err := os.WriteFile(decisionsFile(root), []byte(edited), 0o666); err != nil {
		t.Fatal(err)
	}
	s = open(t, root)
	eq(t, "re-imported whole", s.Opened().Reimported, []string{"decisions/decisions.jsonl"})
	set, _ := Load(ctx, s, day1)
	eq(t, "cart's line was dropped", set.Lookup(cart).State, None)
	e := set.Lookup(parse)
	eq(t, "parse reworded, now line 1", []any{e.State, e.Why, e.Line}, []any{Accepted, "two, reworded", 1})
}

// Stale: accepted or expired keys with no current finding, only for kinds
// the current snapshot judged.
func TestStaleNeedsAJudgedKindAndNoCurrentFinding(t *testing.T) {
	ctx, root := context.Background(), t.TempDir()
	s := open(t, root)
	must(t)(Accept(ctx, s, day1, Request{Keys: []findings.Key{cart, parse, dup, short}, Who: "ana", Why: "x"}))
	must(t)(Revoke(ctx, s, day1, Request{Keys: []findings.Key{dup}, Who: "ana", Why: "y"}))
	set, _ := Load(ctx, s, day1)
	stale := set.Stale(map[findings.Key]bool{cart: true}, map[findings.Kind]bool{findings.Crap: true, findings.Dup: true})
	var got []findings.Key
	for _, e := range stale {
		got = append(got, e.Key)
	}
	// cart is current, dup is revoked, short's kind (zero-kill) was not judged.
	eq(t, "stale", got, []findings.Key{parse})
}
