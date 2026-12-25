// Package orders is the logged errors fixture: every test passes, yet the
// code logs.
package orders

import (
	"fmt"
	"log"
	"os"
)

// Ship returns the shipped quantity; an empty stock logs and ships none.
func Ship(stock, wanted int) int {
	if wanted > stock {
		log.Printf("cannot ship %d: only %d in stock", wanted, stock)
		return 0
	}
	return wanted
}

// Discount is deprecated and says so on stderr.
func Discount(total int) int {
	fmt.Fprintln(os.Stderr, "warning: Discount is deprecated, use Promo")
	return total - total/10
}

// Safe runs f and recovers from its panic.
func Safe(f func()) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("recovered: %v", r)
			ok = false
		}
	}()
	f()
	return true
}
