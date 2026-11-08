package store

import (
	"context"
	"math/rand"
	"testing"
	"time"
)

func TestBitsEncoding(t *testing.T) {
	eq(t, "lines 1 and 9", BitsOf(1, 9), Bits{0x02, 0x02})
	eq(t, "members", BitsOf(9, 1, 0, 64).Ints(), []int{0, 1, 9, 64})
	eq(t, "range", BitsRange(3, 10).Ints(), []int{3, 4, 5, 6, 7, 8, 9, 10})
	eq(t, "empty range", BitsRange(5, 4).Count(), 0)
	a, b := BitsOf(1, 2, 3, 40), BitsOf(3, 4)
	eq(t, "and", And(a, b), BitsOf(3))
	eq(t, "and trims trailing zero bytes", And(BitsOf(40), BitsOf(1)), Bits{})
	eq(t, "or", Or(a, b), BitsOf(1, 2, 3, 4, 40))
	eq(t, "andnot", AndNot(a, b), BitsOf(1, 2, 40))
	eq(t, "counts", []int{a.Count(), AndCount(a, b), OrCount(a, b)}, []int{4, 1, 5})
	eq(t, "any", []bool{Any(a, b), Any(a, BitsOf(5))}, []bool{true, false})
	eq(t, "jaccard", Jaccard(a, b), 0.2)
	eq(t, "jaccard of empties", Jaccard(nil, Bits{}), 0.0)
	eq(t, "has", []bool{a.Has(40), a.Has(41), a.Has(-1), a.Has(1000)}, []bool{true, false, false, false})
	defer func() {
		if recover() == nil {
			t.Fatal("negative member accepted")
		}
	}()
	BitsOf(-1)
}

// The SQL functions and the Go functions must agree on every input,
// including NULL and empty blobs and blobs of different lengths.
func TestBitsSQLAgreesWithGo(t *testing.T) {
	s := openTest(t, "")
	rng := rand.New(rand.NewSource(42))
	random := func() Bits {
		var b Bits
		n := rng.Intn(40)
		for range n {
			b.Set(rng.Intn(300))
		}
		return b
	}
	sets := []Bits{nil, {}, BitsOf(0), BitsOf(299), BitsRange(1, 64)}
	for range 60 {
		sets = append(sets, random())
	}
	arg := func(b Bits) any {
		if b == nil {
			return nil // SQL NULL
		}
		return []byte(b)
	}
	for i, a := range sets {
		b := sets[(i*7+3)%len(sets)]
		var count, has, anyHit, andCount, orCount int
		var jac float64
		var and, or []byte
		must(t, s.r.QueryRow(`SELECT bits_count(?1), bits_has(?1, 7), bits_any(?1, ?2), bits_and_count(?1, ?2),
			bits_or_count(?1, ?2), bits_jaccard(?1, ?2), bits_and(?1, ?2), bits_or(?1, ?2)`, arg(a), arg(b)).
			Scan(&count, &has, &anyHit, &andCount, &orCount, &jac, &and, &or))
		boolInt := map[bool]int{false: 0, true: 1}
		eq(t, "scalar results", []any{count, has, anyHit, andCount, orCount, jac},
			[]any{a.Count(), boolInt[a.Has(7)], boolInt[Any(a, b)], AndCount(a, b), OrCount(a, b), Jaccard(a, b)})
		eq(t, "intersection members", Bits(and).Ints(), And(a, b).Ints())
		eq(t, "union members", Bits(or).Ints(), Or(a, b).Ints())
		eq(t, "intersection bytes canonical", len(and), len(And(a, b)))
	}
	// Aggregate union over a column equals folding Or in Go.
	ctx := context.Background()
	must(t, s.Update(ctx, func(tx *Tx) error {
		_, err := tx.exec("CREATE TEMP TABLE bs(b BLOB)")
		for _, b := range sets {
			if err == nil {
				_, err = tx.exec("INSERT INTO bs VALUES (?)", arg(b))
			}
		}
		if err != nil {
			return err
		}
		var union []byte
		var want Bits
		for _, b := range sets {
			want = Or(want, b)
		}
		if err := tx.tx.QueryRow("SELECT bits_union(b) FROM bs").Scan(&union); err != nil {
			return err
		}
		eq(t, "bits_union", Bits(union), want)
		var emptyUnion []byte
		if err := tx.tx.QueryRow("SELECT bits_union(b) FROM bs WHERE 0").Scan(&emptyUnion); err != nil {
			return err
		}
		eq(t, "bits_union of no rows", len(emptyUnion), 0)
		_, err = tx.exec("DROP TABLE bs")
		return err
	}))
	if err := s.r.QueryRow("SELECT bits_count('text')").Scan(new(int)); err == nil {
		t.Fatal("bits_count accepted TEXT")
	}
}

func TestRTreeOverlap(t *testing.T) {
	s := openTest(t, "")
	ctx := context.Background()
	fx := writeFixture(t, s)
	names := func(lo, hi int) []string {
		fs, err := s.FuncsAt(ctx, fx.fvCalc, lo, hi)
		must(t, err)
		var out []string
		for _, f := range fs {
			out = append(out, f.Name)
		}
		return out
	}
	eq(t, "line 15 is in rate", names(15, 15), []string{"rate"})
	eq(t, "line 26 is in outer and inner", names(26, 26), []string{"outer", "inner"})
	eq(t, "line 11 is in no function", names(11, 11), []string(nil))
	eq(t, "hunk 9..13 touches add and rate", names(9, 13), []string{"add", "rate"})
	eq(t, "other file versions do not match", func() int {
		fs, err := s.FuncsAt(ctx, fx.fvUtil, 1, 100)
		must(t, err)
		return len(fs)
	}(), 0)

	units, err := s.UnitsAt(ctx, fx.fvCalc, 15, 15)
	must(t, err)
	eq(t, "line 15 is inside the block unit", []string{units[0].UID}, []string{"14.2,16.9"})
	units, err = s.UnitsAt(ctx, fx.fvCalc, 3, 3)
	must(t, err)
	eq(t, "line 3 has both arcs", len(units), 2)

	touch := func(lo, hi int) []string {
		ks, err := s.TestsTouching(ctx, fx.fp, fx.fvCalc, lo, hi)
		must(t, err)
		return ks
	}
	eq(t, "line 3 is executed by test_add", touch(3, 3), []string{"tests/test_calc.py::test_add"})
	eq(t, "lines 4..12 by both", touch(4, 12), []string{"tests/test_calc.py::Rates::test_rate[gold]", "tests/test_calc.py::test_add"})
	eq(t, "line 13 by none", touch(13, 13), []string(nil))
}

func TestSearch(t *testing.T) {
	s := openTest(t, "")
	ctx := context.Background()
	writeFixture(t, s)
	must(t, s.AppendDecision(ctx, Decision{Key: "crap:src/parse.py#p/parse", Verdict: Accept, Who: "dev@example.com", Why: "parser is a dispatch table"}))
	keys := func(q string, kind SearchKind) []string {
		hits, err := s.Search(ctx, q, kind, 0)
		must(t, err)
		var out []string
		for _, h := range hits {
			out = append(out, string(h.Kind)+" "+h.Key)
		}
		return out
	}
	eq(t, "substring of a test id", keys("rate[go", ""), []string{"test tests/test_calc.py::Rates::test_rate[gold]"})
	eq(t, "tests shared by two runs are indexed once", len(keys("test_calc", SearchTest)), 2)
	eq(t, "decision why", keys("dispatch", ""), []string{"decision crap:src/parse.py#p/parse"})
	eq(t, "kind filter", keys("parse", SearchTest), []string(nil))
	eq(t, "quotes are literal", keys(`"dispatch`, ""), []string(nil))
	if _, err := s.Search(ctx, "ab", "", 0); err == nil {
		t.Fatal("2-character query accepted")
	}
}

// A reader is never blocked by a write in progress and sees the last
// committed state until the write commits (WAL).
func TestReaderDuringWrite(t *testing.T) {
	s := openTest(t, "")
	ctx := context.Background()
	writeFixture(t, s)
	inside, release := make(chan struct{}), make(chan struct{})
	done := make(chan error)
	go func() {
		done <- s.Update(ctx, func(tx *Tx) error {
			if _, err := tx.Snapshot("next", "tree-next", false); err != nil {
				return err
			}
			close(inside)
			<-release
			return nil
		})
	}()
	<-inside
	released := false
	defer func() { // a failed assertion must not leave the writer hanging
		if !released {
			close(release)
			<-done
		}
	}()
	rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	snaps, err := s.Snapshots(rctx)
	must(t, err)
	eq(t, "reader sees the committed snapshot only", len(snaps), 1)
	runs, err := s.Runs(rctx, snaps[0].ID)
	must(t, err)
	eq(t, "and its runs", len(runs), 5)

	// A second process (assay) opens the same store mid-write without waiting.
	began := time.Now()
	other, err := Open(rctx, s.Root(), Options{Tool: "assay"})
	must(t, err)
	snaps, err = other.Snapshots(rctx)
	must(t, err)
	must(t, other.Close())
	if wait := time.Since(began); wait > time.Second {
		t.Fatalf("open during a write waited %v", wait)
	}
	eq(t, "second process sees the committed state", len(snaps), 1)
	close(release)
	released = true
	must(t, <-done)
	snaps, err = s.Snapshots(ctx)
	must(t, err)
	eq(t, "after commit", len(snaps), 2)
}
