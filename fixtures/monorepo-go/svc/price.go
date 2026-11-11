package svc

import "example.com/mono/lib"

func Price(unit, qty, discountPct float64) float64 {
	off := lib.Clamp(discountPct, 0, 50)
	return lib.Round2(unit * qty * (1 - off/100))
}

func PriceInCents(unit, qty, discountPct float64) int {
	return lib.ToCents(Price(unit, qty, discountPct))
}
