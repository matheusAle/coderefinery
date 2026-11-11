//go:build integration

package svc

import "testing"

func TestCheckoutAddsTheLines(t *testing.T) {
	got := CheckoutTotal([]Line{{10, 1, 0}, {4, 2, 50}})
	if got != 14 {
		t.Fatalf("got %v", got)
	}
}
