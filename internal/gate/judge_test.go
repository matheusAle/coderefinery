package gate

import "testing"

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
