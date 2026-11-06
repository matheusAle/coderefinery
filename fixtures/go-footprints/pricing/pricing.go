// Package pricing prices totals for regular and VIP customers, and ships them.
package pricing

import (
	"errors"
	"math"
)

// Service prices totals.
type Service struct{ VIPRate float64 }

// New is a Service with the default VIP rate.
func New() Service { return Service{VIPRate: 0.9} }

// Price is what a customer pays for total.
func (s Service) Price(total float64, vip bool) (float64, error) {
	if total < 0 {
		return 0, errors.New("a total cannot be negative")
	}
	if vip {
		return math.Round(total*s.VIPRate*100) / 100, nil
	}
	return total, nil
}

// Shipping is free from 100.
func (s Service) Shipping(total float64) float64 {
	if total >= 100 {
		return 0
	}
	return 5
}
