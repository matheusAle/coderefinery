package lib

import "math"

func Clamp(n, lo, hi float64) float64 {
	if n < lo {
		return lo
	}
	if n > hi {
		return hi
	}
	return n
}

func Round2(n float64) float64 {
	return math.Round(n*100) / 100
}

func ToCents(n float64) int {
	return int(math.Round(n * 100))
}

func PercentOf(part, total float64) float64 {
	if total == 0 {
		return 0
	}
	return part / total * 100
}
