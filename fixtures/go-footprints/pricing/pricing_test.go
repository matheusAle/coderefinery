package pricing

import "testing"

func TestPriceOfNothingIsZero(t *testing.T) {
	if got, err := New().Price(0, false); got != 0 || err != nil {
		t.Errorf("Price(0) = %v, %v", got, err)
	}
}

func TestVIPCustomersGetTheirRate(t *testing.T) {
	if got, _ := (Service{VIPRate: 0.5}).Price(50, true); got != 25 {
		t.Errorf("Price(50, vip) = %v", got)
	}
}

func TestNegativeTotalsAreRejected(t *testing.T) {
	if _, err := New().Price(-1, false); err == nil {
		t.Error("a negative total is accepted")
	}
}

func TestBigOrdersShipFree(t *testing.T) {
	if got := New().Shipping(150); got != 0 {
		t.Errorf("Shipping(150) = %v", got)
	}
}
