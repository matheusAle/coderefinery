package store

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"math/bits"

	sqlite "modernc.org/sqlite"
)

// Bits is a set of small non-negative integers (line numbers, unit
// ordinals), stored as a BLOB: little-endian, bit k is byte k/8, bit k%8.
// The canonical form has no trailing zero bytes, so equal sets have equal
// bytes; every Bits this package builds or returns is canonical. A nil or
// empty Bits is the empty set; reads return an empty set as nil.
type Bits []byte

// BitsOf is the set of ks (each k >= 0).
func BitsOf(ks ...int) Bits {
	var b Bits
	for _, k := range ks {
		b.Set(k)
	}
	return b
}

// BitsRange is the set lo..hi inclusive (empty when hi < lo); lo >= 0.
func BitsRange(lo, hi int) Bits {
	var b Bits
	for k := lo; k <= hi; k++ {
		b.Set(k)
	}
	return b
}

// Set adds k (k >= 0; a negative k panics: it is a caller bug).
func (b *Bits) Set(k int) {
	if k < 0 {
		panic(fmt.Sprintf("store.Bits: negative member %d", k))
	}
	for len(*b) <= k/8 {
		*b = append(*b, 0)
	}
	(*b)[k/8] |= 1 << (k % 8)
}

// Has reports whether k is in b.
func (b Bits) Has(k int) bool { return k >= 0 && k/8 < len(b) && b[k/8]&(1<<(k%8)) != 0 }

// Count is the number of members.
func (b Bits) Count() int {
	n := 0
	for _, x := range b {
		n += bits.OnesCount8(x)
	}
	return n
}

// Ints is the members, ascending.
func (b Bits) Ints() []int {
	var out []int
	for i, x := range b {
		for x != 0 {
			j := bits.TrailingZeros8(x)
			out = append(out, i*8+j)
			x &= x - 1
		}
	}
	return out
}

// And is the intersection.
func And(a, b Bits) Bits {
	n := min(len(a), len(b))
	out := make(Bits, n)
	for i := range n {
		out[i] = a[i] & b[i]
	}
	return out.trim()
}

// Or is the union.
func Or(a, b Bits) Bits {
	if len(a) < len(b) {
		a, b = b, a
	}
	out := append(Bits(nil), a...)
	for i := range b {
		out[i] |= b[i]
	}
	return out.trim()
}

// AndNot is a minus b.
func AndNot(a, b Bits) Bits {
	out := append(Bits(nil), a...)
	for i := 0; i < len(out) && i < len(b); i++ {
		out[i] &^= b[i]
	}
	return out.trim()
}

// AndCount is |a ∩ b| without allocating.
func AndCount(a, b Bits) int {
	n := 0
	for i := 0; i < len(a) && i < len(b); i++ {
		n += bits.OnesCount8(a[i] & b[i])
	}
	return n
}

// OrCount is |a ∪ b| without allocating.
func OrCount(a, b Bits) int {
	if len(a) < len(b) {
		a, b = b, a
	}
	n := 0
	for i := range a {
		x := a[i]
		if i < len(b) {
			x |= b[i]
		}
		n += bits.OnesCount8(x)
	}
	return n
}

// Any reports whether a and b share a member.
func Any(a, b Bits) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i]&b[i] != 0 {
			return true
		}
	}
	return false
}

// Jaccard is |a ∩ b| / |a ∪ b|; 0 when both are empty.
func Jaccard(a, b Bits) float64 {
	u := OrCount(a, b)
	if u == 0 {
		return 0
	}
	return float64(AndCount(a, b)) / float64(u)
}

func (b Bits) trim() Bits {
	n := len(b)
	for n > 0 && b[n-1] == 0 {
		n--
	}
	if n == 0 {
		return Bits{}
	}
	return b[:n]
}

// canon is b in canonical form, never nil (a NOT NULL BLOB column gets x”).
func (b Bits) canon() []byte { return []byte(append(Bits{}, b...).trim()) }

// sqlFuncs are the bitset functions every connection has (§3.4). NULL is
// the empty set. Blob results are canonical.
//
//	bits_count(a)          |a|
//	bits_has(a, k)         1 when k in a
//	bits_any(a, b)         1 when a ∩ b is not empty
//	bits_and_count(a, b)   |a ∩ b|
//	bits_or_count(a, b)    |a ∪ b|
//	bits_jaccard(a, b)     |a ∩ b| / |a ∪ b| (0.0 when both empty)
//	bits_and(a, b)         a ∩ b
//	bits_or(a, b)          a ∪ b
//	bits_union(a)          aggregate: the union of every a
func sqlFuncs() map[string]*sqlite.FunctionImpl {
	two := func(f func(a, b Bits) (driver.Value, error)) *sqlite.FunctionImpl {
		return &sqlite.FunctionImpl{NArgs: 2, Deterministic: true, Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			a, err := argBits(args[0])
			if err != nil {
				return nil, err
			}
			b, err := argBits(args[1])
			if err != nil {
				return nil, err
			}
			return f(a, b)
		}}
	}
	boolInt := func(v bool) int64 {
		if v {
			return 1
		}
		return 0
	}
	return map[string]*sqlite.FunctionImpl{
		"bits_count": {NArgs: 1, Deterministic: true, Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			a, err := argBits(args[0])
			return int64(a.Count()), err
		}},
		"bits_has": {NArgs: 2, Deterministic: true, Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			a, err := argBits(args[0])
			k, ok := args[1].(int64)
			if err == nil && !ok {
				err = fmt.Errorf("bits_has: member must be an integer, got %T", args[1])
			}
			return boolInt(a.Has(int(k))), err
		}},
		"bits_any":       two(func(a, b Bits) (driver.Value, error) { return boolInt(Any(a, b)), nil }),
		"bits_and_count": two(func(a, b Bits) (driver.Value, error) { return int64(AndCount(a, b)), nil }),
		"bits_or_count":  two(func(a, b Bits) (driver.Value, error) { return int64(OrCount(a, b)), nil }),
		"bits_jaccard":   two(func(a, b Bits) (driver.Value, error) { return Jaccard(a, b), nil }),
		"bits_and":       two(func(a, b Bits) (driver.Value, error) { return And(a, b).canon(), nil }),
		"bits_or":        two(func(a, b Bits) (driver.Value, error) { return Or(a, b).canon(), nil }),
		"bits_union": {NArgs: 1, Deterministic: true, MakeAggregate: func(sqlite.FunctionContext) (sqlite.AggregateFunction, error) {
			return &unionAgg{}, nil
		}},
	}
}

func argBits(v driver.Value) (Bits, error) {
	switch x := v.(type) {
	case nil:
		return nil, nil
	case []byte:
		return Bits(x), nil
	}
	return nil, fmt.Errorf("bitset argument must be a BLOB, got %T", v)
}

// unionAgg is bits_union: OR of every row into its own buffer.
type unionAgg struct{ acc Bits }

func (u *unionAgg) Step(_ *sqlite.FunctionContext, args []driver.Value) error {
	b, err := argBits(args[0])
	if err != nil {
		return err
	}
	for len(u.acc) < len(b) {
		u.acc = append(u.acc, 0)
	}
	for i := range b {
		u.acc[i] |= b[i]
	}
	return nil
}

func (u *unionAgg) WindowInverse(*sqlite.FunctionContext, []driver.Value) error {
	return errors.New("bits_union cannot be used as a sliding window function")
}

func (u *unionAgg) WindowValue(*sqlite.FunctionContext) (driver.Value, error) {
	return u.acc.canon(), nil
}

func (u *unionAgg) Final(*sqlite.FunctionContext) {}
