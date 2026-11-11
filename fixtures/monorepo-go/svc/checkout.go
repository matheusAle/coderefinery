package svc

type Line struct {
	Unit, Qty, DiscountPct float64
}

func CheckoutTotal(lines []Line) float64 {
	total := 0.0
	for _, l := range lines {
		total += Price(l.Unit, l.Qty, l.DiscountPct)
	}
	return total
}
