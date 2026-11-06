package quote

import (
	"testing"

	"example.com/shop/pricing"
)

func TestVIPQuoteTotal(t *testing.T) {
	if q, _ := New(pricing.New()).Quote([]float64{100, 100}, true); q.Total != 180 {
		t.Errorf("total = %v", q.Total)
	}
}

func TestShippingIsFreeFrom100(t *testing.T) {
	if q, _ := New(pricing.New()).Quote([]float64{60, 40}, false); q.Total != 100 {
		t.Errorf("total = %v", q.Total)
	}
}

func TestTwoItemsAreCounted(t *testing.T) {
	q, _ := New(pricing.New()).Quote([]float64{10, 20}, false)
	if q.Items != 2 {
		t.Errorf("items = %v", q.Items)
	}
}

func TestThreeItemsAreCounted(t *testing.T) {
	q, _ := New(pricing.New()).Quote([]float64{10, 20, 30}, false)
	if q.Items != 3 {
		t.Errorf("items = %v", q.Items)
	}
}
