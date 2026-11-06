package quote_test

import (
	"testing"

	p "example.com/shop/pricing"
	"example.com/shop/quote"
)

func quoteOf(items ...float64) quote.Quote {
	q, _ := quote.New(p.New()).Quote(items, false)
	return q
}

func TestItemsAreCounted(t *testing.T) {
	for _, c := range []struct {
		name  string
		items []float64
		want  int
	}{{"one item", []float64{10}, 1}, {"two items", []float64{10, 20}, 2}} {
		t.Run(c.name, func(t *testing.T) {
			if got := quoteOf(c.items...).Items; got != c.want {
				t.Fatalf("items = %v, want %v", got, c.want)
			}
		})
	}
}

func TestEmptyCartHasNoQuote(t *testing.T) {
	_, ok := quote.New(p.New()).Quote(nil, false)
	if ok {
		t.Error("an empty cart has a quote")
	}
}
