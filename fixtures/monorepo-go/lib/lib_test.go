package lib

import "testing"

func TestClampLiftsAValueBelowTheRange(t *testing.T) {
	if got := Clamp(-5, 0, 10); got != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestClampKeepsAValueInsideTheRange(t *testing.T) {
	if got := Clamp(4, 0, 10); got != 4 {
		t.Fatalf("got %v", got)
	}
}

func TestRound2KeepsTwoDecimals(t *testing.T) {
	if got := Round2(2.345678); got != 2.35 {
		t.Fatalf("got %v", got)
	}
}
