package crap

import (
	"github.com/coderefinery-dev/coderefinery/internal/model"
	"github.com/coderefinery-dev/coderefinery/internal/pyfmt"
)

// Score is crap.crap_score: CC² × (1 − cov)³ + CC, evaluated left to right.
// The explicit float64 conversion forbids FMA fusion (bit parity with
// CPython on arm64).
func Score(complexity int, coveragePct *float64) *float64 {
	if coveragePct == nil {
		return nil
	}
	cc := float64(complexity)
	u := 1.0 - (*coveragePct / 100.0)
	v := float64(cc*cc*u*u*u) + cc
	return &v
}

// RoundMetric is crap.round_metric: round(x, 4).
func RoundMetric(v *float64) *float64 {
	if v == nil {
		return nil
	}
	r := pyfmt.Round(*v, 4)
	return &r
}

// MakeEntry is crap.make_entry: CRAP uses the rounded coverage.
func MakeEntry(fn model.Function, coverage *float64) model.Entry {
	coverage = RoundMetric(coverage)
	return model.Entry{
		Name: fn.Name, Namespace: fn.Namespace, Complexity: fn.Complexity,
		Coverage: coverage, Crap: RoundMetric(Score(fn.Complexity, coverage)),
		Path: fn.Path, Language: fn.Language,
	}
}
