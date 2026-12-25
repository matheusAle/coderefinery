package orders

import "testing"

func TestShipInStock(t *testing.T) {
	if got := Ship(5, 2); got != 2 {
		t.Fatalf("Ship = %d", got)
	}
}

func TestShipPastStock(t *testing.T) {
	if got := Ship(1, 4); got != 0 {
		t.Fatalf("Ship = %d", got)
	}
}

func TestDiscount(t *testing.T) {
	t.Log("note: rounding down")
	if got := Discount(100); got != 90 {
		t.Fatalf("Discount = %d", got)
	}
}

func TestSafe(t *testing.T) {
	if Safe(func() { panic("index 3 out of range") }) {
		t.Fatal("Safe should report the panic")
	}
}
