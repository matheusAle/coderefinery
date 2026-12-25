package cli

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/assay"
	"github.com/coderefinery-dev/coderefinery/internal/decisions"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/refine"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

func init() {
	register(&command{name: "decide", usage: decideUsage, run: runDecide, flags: []Flag{
		{Name: "why", Kind: Value}, {Name: "who", Kind: Value}, {Name: "expires", Kind: Value}, {Name: "stale", Kind: Bool}}})
}

const decideUsage = `Usage: coderefinery decide accept KEY... --why TEXT [--who NAME] [--expires YYYY-MM-DD]
       coderefinery decide revoke KEY... --why TEXT [--who NAME]
       coderefinery decide list [--stale]
       coderefinery decide prune [--who NAME]

Record a human decision about a finding in .coderefinery/decisions/decisions.jsonl
(one JSON line per event, committed and reviewed in the pull request like code;
merge=union). An accepted finding is still reported, marked "accepted (who: why)",
and never fails a gate (assay, refine, measure --gate); an expired one gates again.

KEY is a finding key (crap:src/cart.py#cart.Cart/total), the 8-character id printed
next to every finding (or 4+ of its leading digits), or a pattern with * that
matches the keys of the working tree's gate findings (crap:src/legacy/*). A lost
guard's id resolves after a gate run or refine --base REF; after a plain refine,
give its full key (lost-guard:<file>#...).

  accept   accept the findings: --why is required, --who defaults to
           git config user.email, --expires is the last day it holds (UTC)
  revoke   end an acceptance (--why required); the finding gates again
  list     every decided key with its state: accepted, expired or revoked;
           --stale: accepted or expired keys that match no current finding
  prune    revoke the stale decisions. Only kinds assay or refine judged on the
           working tree count: run them first, nothing else is pruned (lost
           guards only after a refine with a baseline)

Accept only what a human agreed to, with their name and reason on the record.
`

func runDecide(ctx context.Context, c *Context) int {
	usage := func(msg string) int { return fail(c.Stderr, &usageError{msg}, registry["decide"]) }
	if len(c.Positionals) == 0 {
		return usage("decide needs an action: accept, revoke, list or prune")
	}
	action, args := c.Positionals[0], c.Positionals[1:]
	allowed := map[string][]string{"accept": {"why", "who", "expires"}, "revoke": {"why", "who"}, "list": {"stale"}, "prune": {"who"}}
	flags, ok := allowed[action]
	if !ok {
		return usage(fmt.Sprintf("unknown action %q: want accept, revoke, list or prune", action))
	}
	for name := range c.Flags {
		if !contains(flags, name) {
			return usage(fmt.Sprintf("--%s does not apply to decide %s", name, action))
		}
	}
	if (action == "accept" || action == "revoke") == (len(args) == 0) {
		if len(args) == 0 {
			return usage("decide " + action + " needs a finding key or id")
		}
		return usage(fmt.Sprintf("decide %s takes no arguments, got %q", action, args))
	}
	d, err := openDecide(ctx, c)
	if err != nil {
		return fail(c.Stderr, err, nil)
	}
	defer d.s.Close()
	switch action {
	case "accept":
		err = d.accept(args)
	case "revoke":
		err = d.revoke(args)
	case "list":
		err = d.list(c.Flags["stale"] == "true")
	default:
		err = d.prune()
	}
	if err != nil {
		return fail(c.Stderr, err, nil)
	}
	return report.ExitOK
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// decide is one `decide` invocation: the store, the working tree, its
// current findings and the decision state.
type decide struct {
	c       *Context
	s       *store.Store
	now     time.Time
	tree    *measure.Tree
	current []findings.Finding     // over their threshold, on the working tree's snapshot
	judged  map[findings.Kind]bool // the kinds the snapshot's stored findings and not-judged rows say were judged
	set     *decisions.Set
}

func openDecide(ctx context.Context, c *Context) (*decide, error) {
	tree, err := measure.ReadTree(c.Root)
	if err != nil {
		return nil, err
	}
	s, err := store.Open(ctx, c.Root, store.Options{Tool: c.Env.Version, Path: c.Store})
	if err != nil {
		return nil, err
	}
	d := &decide{c: c, s: s, now: time.Now(), tree: tree}
	if err := d.load(ctx); err != nil {
		s.Close()
		return nil, err
	}
	return d, nil
}

func (d *decide) load(ctx context.Context) error {
	snap, ok, err := d.s.FindSnapshot(ctx, d.tree.Commit, d.tree.Hash)
	if err != nil {
		return err
	}
	if ok {
		fs, err := d.s.Findings(ctx, snap.ID)
		if err != nil {
			return err
		}
		for _, f := range fs {
			if f.Over {
				d.current = append(d.current, f)
			}
		}
		njs, err := d.s.NotJudged(ctx, snap.ID)
		if err != nil {
			return err
		}
		ran, err := d.s.JudgedLayers(ctx, snap.ID)
		if err != nil {
			return err
		}
		d.judged = judgedKinds(ran, njs)
	}
	d.set, err = decisions.Load(ctx, d.s, d.now)
	return err
}

// request is the who, why and commit the flags give.
func (d *decide) request(keys []findings.Key) decisions.Request {
	who := d.c.Flags["who"]
	if who == "" {
		who = gitEmail(d.c.Root)
	}
	return decisions.Request{Keys: keys, Who: who, Why: d.c.Flags["why"], Expires: d.c.Flags["expires"], Commit: d.tree.Commit}
}

func gitEmail(root string) string {
	out, err := exec.Command("git", "-C", root, "config", "user.email").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (d *decide) accept(args []string) error {
	var gates, all []findings.Key
	for _, f := range d.current {
		all = append(all, f.Key)
		if f.Severity == findings.Gate {
			gates = append(gates, f.Key)
		}
	}
	keys, err := resolveKeys(args, all, gates)
	if err != nil {
		return err
	}
	written, err := decisions.Accept(context.Background(), d.s, d.now, d.request(keys))
	if err != nil {
		return err
	}
	return d.printWritten("accept", written)
}

func (d *decide) revoke(args []string) error {
	var decided []findings.Key
	for _, e := range d.set.Entries() {
		if e.State == decisions.Accepted || e.State == decisions.Expired {
			decided = append(decided, e.Key)
		}
	}
	keys, err := resolveKeys(args, decided, decided)
	if err != nil {
		return err
	}
	written, err := decisions.Revoke(context.Background(), d.s, d.now, d.request(keys))
	if err != nil {
		return err
	}
	return d.printWritten("revoke", written)
}

// resolveKeys maps each argument onto keys: a pattern with * onto every
// key of patternKeys it matches (at least one), anything else through
// findings.Resolve over keys (a full key, a short id or its prefix).
func resolveKeys(args []string, keys, patternKeys []findings.Key) ([]findings.Key, error) {
	var out []findings.Key
	seen := map[findings.Key]bool{}
	add := func(k findings.Key) {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	for _, arg := range args {
		if !strings.Contains(arg, "*") {
			k, err := findings.Resolve(arg, keys)
			if err != nil {
				return nil, err
			}
			add(k)
			continue
		}
		matched := false
		for _, k := range patternKeys {
			if wildcard(arg, string(k)) {
				add(k)
				matched = true
			}
		}
		if !matched {
			return nil, fmt.Errorf("%w: %q", findings.ErrNoMatch, arg)
		}
	}
	return out, nil
}

// wildcard reports whether s matches pattern (which holds at least one
// *), where * stands for any run of characters ('/' included) and
// everything else for itself.
func wildcard(pattern, s string) bool {
	parts := strings.Split(pattern, "*")
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, p := range parts[1 : len(parts)-1] {
		i := strings.Index(s, p)
		if i < 0 {
			return false
		}
		s = s[i+len(p):]
	}
	return strings.HasSuffix(s, last)
}

func (d *decide) printWritten(action string, written []store.Decision) error {
	if d.c.JSON {
		return d.writeJSON(action, written)
	}
	verb := map[string]string{"accept": "accepted", "revoke": "revoked"}[action]
	for _, e := range written {
		until := ""
		if e.Expires != nil {
			until = "; until " + *e.Expires
		}
		fmt.Fprintf(d.c.Stdout, "%s %s %s (%s: %s%s)\n", verb, e.Key.Short(), e.Key, e.Who, e.Why, until)
	}
	return nil
}

func (d *decide) writeJSON(action string, v any) error {
	doc := report.NewDoc("decide", nil)
	doc.Sections["decide"] = map[string]any{"action": action, "decisions": v}
	return doc.Write(d.c.Stdout)
}

func (d *decide) list(staleOnly bool) error {
	entries := d.set.Entries()
	if staleOnly {
		var err error
		if entries, err = d.stale(); err != nil {
			return err
		}
	}
	if entries == nil {
		entries = []decisions.Entry{}
	}
	if d.c.JSON {
		return d.writeJSON("list", entries)
	}
	writeEntries(d.c.Stdout, entries)
	return nil
}

func writeEntries(w io.Writer, entries []decisions.Entry) {
	if len(entries) == 0 {
		fmt.Fprintln(w, "decide: no decisions")
		return
	}
	tb := report.NewTable("ID", "State", "Key", "Who", "Why", "Until", "At")
	tb.Columns[4].Max = 48 // keys are never elided: they are what decide takes
	for _, e := range entries {
		until := "–"
		if e.Expires != nil {
			until = *e.Expires
		}
		tb.Add(string(e.Key.Short()), string(e.State), string(e.Key), e.Who, e.Why, until, e.At)
	}
	tb.Write(w)
}

// stale is the accepted or expired decisions no current finding matches,
// among the kinds assay and refine judged on the working tree.
func (d *decide) stale() ([]decisions.Entry, error) {
	if len(d.judged) == 0 {
		fmt.Fprintln(d.c.Stderr, "decide: nothing judged on the working tree yet: run coderefinery assay and refine, then prune")
	}
	current := map[findings.Key]bool{}
	for _, f := range d.current {
		current[f.Key] = true
	}
	return d.set.Stale(current, d.judged), nil
}

// judgedKinds is the finding kinds a snapshot's store says were judged:
// each kind of a layer that ran counts unless a not-judged section of that
// layer writes it.
func judgedKinds(ran map[findings.Layer]bool, njs []store.NotJudged) map[findings.Kind]bool {
	missing := map[findings.Kind]bool{}
	for _, nj := range njs {
		sections := assay.SectionKinds()
		if nj.Layer == findings.Refine {
			sections = refine.SectionKinds()
		}
		for _, k := range sections[nj.Section] {
			missing[k] = true
		}
	}
	out := map[findings.Kind]bool{}
	for _, layer := range []findings.Layer{findings.Assay, findings.Refine} {
		if !ran[layer] {
			continue
		}
		all := assay.SectionKinds()
		if layer == findings.Refine {
			all = refine.SectionKinds()
		}
		for _, kinds := range all {
			for _, k := range kinds {
				out[k] = !missing[k]
			}
		}
	}
	for k, ok := range out {
		if !ok {
			delete(out, k)
		}
	}
	return out
}

func (d *decide) prune() error {
	stale, err := d.stale()
	if err != nil {
		return err
	}
	if len(stale) == 0 {
		if d.c.JSON {
			return d.writeJSON("prune", []store.Decision{})
		}
		fmt.Fprintln(d.c.Stdout, "decide prune: no stale decisions")
		return nil
	}
	var keys []findings.Key
	for _, e := range stale {
		keys = append(keys, e.Key)
	}
	r := d.request(keys)
	r.Why = "prune: no current finding matches the key"
	written, err := decisions.Revoke(context.Background(), d.s, d.now, r)
	if err != nil {
		return err
	}
	return d.printWritten("revoke", written)
}
