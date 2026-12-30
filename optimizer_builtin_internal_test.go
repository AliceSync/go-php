package php

import (
	"math"
	"strconv"
	"testing"
)

func TestBuiltinDecimalWidth(t *testing.T) {
	check := func(x uint64) {
		t.Helper()
		if got, want := decimalWidth(x), len(strconv.FormatUint(x, 10)); got != want {
			t.Fatalf("width(%d) = %d, want %d", x, got, want)
		}
	}
	for n := uint64(1); ; n *= 10 {
		check(n - 1)
		check(n)
		check(n + 1)
		if n > math.MaxUint64/10 {
			break
		}
	}
	check(math.MaxUint64)
}

func TestBuiltinSumWidths(t *testing.T) {
	for n := 1; n <= 19; n++ {
		rows := make([]Pair, n)
		for i := range rows {
			rows[i].Value = Int(int64(i + 1))
		}
		for i := range rows {
			before := rows[i].Value
			for _, v := range []Value{
				Null(), Bool(true), String("1"), Float(1), Int(math.MinInt64), Int(math.MaxInt64),
				Int(math.MinInt32 - 1), Int(math.MaxInt32 + 1), Int(math.MinInt32), Int(math.MaxInt32), Int(0),
			} {
				rows[i].Value = v
				sum, ok := sumInt32(rows)
				valid := v.kind == KindInt && int64(int32(v.n)) == v.n
				if ok != valid || ok && sum != int64(n*(n+1)/2)-before.n+v.n {
					t.Fatalf("n=%d i=%d v=%v: sum=%d ok=%v", n, i, v, sum, ok)
				}
			}
			rows[i].Value = before
		}
	}
}

// Compare the prefix against independent signed bounds. An overflow in
// the middle must stop the reduction even when the last term cancels it.
func TestBuiltinIntegerPrefix(t *testing.T) {
	check := func(rows []Pair, initial int64) {
		t.Helper()
		want, count := initial, 0
		for _, item := range rows {
			x := item.Value.n
			if item.Value.kind != KindInt || x > 0 && want > math.MaxInt64-x || x < 0 && want < math.MinInt64-x {
				break
			}
			want += x
			count++
		}
		sum, used := integerPrefix(rows, initial)
		if sum != want || used != count {
			t.Fatalf("length=%d start=%d: got %d after %d terms, want %d after %d", len(rows), initial, sum, used, want, count)
		}
	}
	for _, n := range []int{0, 1, 7, 8, 9, 31, 32, 33, 255, 256, 257, 1024} {
		rows := make([]Pair, n)
		for j, initial := range []int64{0, -1 << 62, 1 << 62, 1<<62 + 1, math.MaxInt64, math.MinInt64} {
			for i := range rows {
				rows[i].Value = Int([]int64{math.MinInt32, math.MaxInt32, 17, -17}[(i+j)%4])
			}
			check(rows, initial)
			for i := 0; i < n; i += max(n/8, 1) {
				saved := rows[i].Value
				for _, x := range []Value{Int(math.MinInt64), Int(math.MaxInt64), Float(3), String("1"), Bool(false), Null()} {
					rows[i].Value = x
					check(rows, initial)
				}
				rows[i].Value = saved
			}
		}
	}
	for _, sign := range []int64{-1, 1} {
		rows := make([]Pair, 32)
		for i := range rows {
			rows[i].Value = Int(0)
		}
		rows[15].Value, rows[16].Value = Int(sign*2), Int(-sign*2)
		check(rows, sign*math.MaxInt64)
	}
}

func TestBuiltinProjectionBounds(t *testing.T) {
	r := &run{vm: New(), memory: 1 << 20}
	input := Value{kind: kindIterator, n: 1, data: &array{items: make([]Pair, 128)}}
	// Repeated early exits may waste up to the per-run cap, never a
	// separate full-size reservation per loop or a new limit per frame.
	for i := 0; i < 8; i++ {
		var out array
		out.reserveList(r, &input)
		if (cap(out.items) == 128) != (i < 2) || len(out.items) != 0 || out.next != 0 {
			t.Fatalf("iteration %d: cap=%d next=%d", i, cap(out.items), out.next)
		}
	}
	if r.listHints != maxListHints || r.memory != 1<<20 {
		t.Fatal(r.listHints, r.memory)
	}
	r.listHints = 0
	r.memory = 128*128*8 - 1
	var out array
	out.reserveList(r, &input)
	if cap(out.items) != 0 || r.listHints != 0 {
		t.Fatal("hint crossed remaining budget")
	}
}
