// Package quote quotes a cart: its total with pricing and shipping.
package quote

import "example.com/shop/pricing"

// Quote is a cart's item count and total.
type Quote struct {
	Items int
	Total float64
}

// Service quotes carts.
type Service struct{ pricing pricing.Service }

// New is a Service pricing with p.
func New(p pricing.Service) Service { return Service{pricing: p} }

// Quote is the quote of items; ok is false for an empty cart or a bad total.
func (s Service) Quote(items []float64, vip bool) (q Quote, ok bool) {
	if len(items) == 0 {
		return Quote{}, false
	}
	subtotal := 0.0
	for _, item := range items {
		subtotal += item
	}
	price, err := s.pricing.Price(subtotal, vip)
	if err != nil {
		return Quote{}, false
	}
	return Quote{Items: len(items), Total: price + s.pricing.Shipping(subtotal)}, true
}
