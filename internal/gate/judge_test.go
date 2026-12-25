package gate

import (
	"reflect"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/report"
)

// design-cli §2.7: 2 (cannot measure) wins over 3 (a gate failed), 3 over
// 4 (not judged); without --gate the measure exit stands.
func TestExitTwoBeatsThreeBeatsFour(t *testing.T) {
	failed := &Verdict{Ratchet: &Outcome{Regressions: 1}, Missing: []string{"mutants"}}
	failed.Exit = failed.exit()
	blocked := &Verdict{Ratchet: &Outcome{}, Missing: []string{"mutants"}}
	blocked.Exit = blocked.exit()
	clean := &Verdict{Ratchet: &Outcome{}, Metrics: []Metric{{Gate: "coverage", Rule: "no-drop", Status: NotJudged, layer: "coverage"}}}
	clean.Exit = clean.exit()
	required := &Verdict{Ratchet: &Outcome{}, Metrics: clean.Metrics}
	required.Rules.Require = []string{"coverage"}
	required.Exit = required.exit()
	cases := []struct {
		what     string
		measured int
		v        *Verdict
		want     int
	}{
		{"a failed gate beside a missing layer", 0, failed, 3},
		{"a missing layer alone", 0, blocked, 4},
		{"a no-drop not judged, its layer not required", 0, clean, 0},
		{"a no-drop not judged, its layer required", 0, required, 4},
		{"a failing suite beats a failed gate", 2, failed, 2},
		{"no --gate", 2, nil, 2},
		{"no --gate, measured", 0, nil, 0},
	}
	for _, c := range cases {
		if got := Exit(c.measured, c.v); got != c.want {
			t.Errorf("%s: exit %d, want %d", c.what, got, c.want)
		}
	}
}

// design-monorepo §7: a test id that collides across suites reads
// "<id> @<suite>"; its finding is in scope for its own suite's call only.
func TestInScopeReadsATestIDWithItsSuite(t *testing.T) {
	const id = "apps/web/test/price.test.js::priceInCents converts the price"
	tests := map[string]bool{id: true, "apps/web/test/other.test.js::plain": true}
	unit := &judgement{o: Options{Suite: "unit"}}
	dom := &judgement{o: Options{Suite: "dom"}}
	for _, kind := range []findings.Kind{findings.ZeroKill, findings.Shadowed} {
		own := findings.Finding{Kind: kind, Key: findings.TestKey(kind, id+" @unit")}
		plain := findings.Finding{Kind: kind, Key: findings.TestKey(kind, "apps/web/test/other.test.js::plain")}
		if !unit.inScope(own, tests) {
			t.Errorf("%s: the colliding test is out of scope for its own suite", kind)
		}
		if dom.inScope(own, tests) {
			t.Errorf("%s: the colliding test is in scope for the other suite", kind)
		}
		if !unit.inScope(plain, tests) || !dom.inScope(plain, tests) {
			t.Errorf("%s: a non-colliding id of the suite's tests is out of scope", kind)
		}
	}
}

// A rule whose layer the call did not measure names the call that would:
// its own project and suite, the flag, and the user's command.
func TestNotMeasuredNamesTheCallsMeasureCommand(t *testing.T) {
	web := report.Call{Project: "apps/web", Suite: "dom"}
	got := []string{notMeasured(web, "mutants"), notMeasured(web, "footprints"), notMeasured(web, "coverage")}
	want := []string{
		"this call measured no mutants (run coderefinery measure --project apps/web --suite dom --mutants -- <command>)",
		"this call measured no footprints (run coderefinery measure --project apps/web --suite dom --per-test -- <command>)",
		"this call measured no coverage (run it without --no-coverage)",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	// smoke: a judged metric without its layer says so with the call
	var r Metric
	r.judge(web, false, false, 0, 0, []string{"results"}, "mutants", "", func() bool { return true })
	if r.Status != NotJudged || r.Reason != want[0] {
		t.Fatalf("metric: %s %q", r.Status, r.Reason)
	}
}
