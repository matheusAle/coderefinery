package pyfmt

import (
	"testing"
)

func TestRoundMatchesPythonTiesToEvenOnBinaryValue(t *testing.T) {
	cases := map[float64]float64{
		66.66666666666667: 66.6667,
		4.592592592592593: 4.5926,
		2.675:             2.675,  // round(2.675, 4)
		0.00005:           0.0001, // 5.000000000000000409e-05 rounds up
		1.00005:           1.0001, // CPython: round(1.00005, 4) == 1.0001
	}
	for in, want := range cases {
		if got := Round(in, 4); got != want {
			t.Errorf("Round(%v, 4) = %v, want %v", in, got, want)
		}
	}
}

func TestReprMatchesPython(t *testing.T) {
	cases := map[float64]string{
		1.0: "1.0", 0.1: "0.1", 100.0: "100.0", 1e16: "1e+16", 1e-5: "1e-05", 0.0001: "0.0001",
		123456789012345.6: "123456789012345.6", -2.5: "-2.5", 1.5e300: "1.5e+300",
	}
	for in, want := range cases {
		if got := Repr(in); got != want {
			t.Errorf("Repr(%v) = %q, want %q", in, got, want)
		}
	}
}
