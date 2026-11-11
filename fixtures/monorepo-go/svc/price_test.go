package svc

import "testing"

func TestPriceAppliesADiscount(t *testing.T) {
	if got := Price(10, 3, 10); got != 27 {
		t.Fatalf("got %v", got)
	}
}

func TestPriceCapsTheDiscountAt50Percent(t *testing.T) {
	if got := Price(10, 2, 90); got != 10 {
		t.Fatalf("got %v", got)
	}
}

func TestPriceInCentsConvertsThePrice(t *testing.T) {
	if got := PriceInCents(2.5, 1, 0); got != 250 {
		t.Fatalf("got %v", got)
	}
}
