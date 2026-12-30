package php

import (
	"context"
	"encoding/binary"
	"math"
	"strconv"
	"strings"
	"testing"
)

// The string itself remains authoritative. All shortcuts must agree
// even when keys differ only in a trailing zero byte or their length.
func TestShortTextIdentity(t *testing.T) {
	input := []string{"", "\x00", "\x00\x00", "\x00a", "a\x00", "a", "b", "a\x00b", "abcdefg", "abcdefgh", "abcdefg\x00", "abcdefgh1", "abcdefgh2", "中文", "中文a", "中文ab", "\xff", "ASCII"}
	for n := 3; n <= 9; n++ {
		input = append(input, strings.Repeat("\x00", n))
	}
	pairs := make([]Pair, 0, len(input))
	for i, s := range input {
		v := String(strings.Clone(s))
		if v.String() != s || v.Len() != len(s) || v != String(s) {
			t.Fatal(i)
		}
		for _, u := range input {
			w := String(u)
			if matchSame(v, w) != (s == u) || stringKey(s).textMatches(&w) != (s == u) {
				t.Fatalf("compared %x with %x", s, u)
			}
		}
		pairs = append(pairs, Pair{v, Int(int64(i))})
	}
	for _, size := range []int{1, 4, 8, len(input)} {
		a, err := Array(pairs[:size]...)
		if err != nil {
			t.Fatal(err)
		}
		for i, s := range input[:size] {
			k := stringKey(s)
			if k != mustKey(String(s)) || k.value() != String(s) {
				t.Fatal(k)
			}
			if pos, ok := a.arr().find(k); !ok || pos != i {
				t.Fatal(size, i, pos, ok)
			}
			for j := range size {
				if (k.at(a.arr(), j) != nil) != (j == i) {
					t.Fatal(size, i, j)
				}
			}
		}
	}
	if mustKey(Null()) != mustKey(String("")) {
		t.Fatal("null key changed")
	}
	for _, s := range []string{"0", "1", "-2", "9223372036854775807"} {
		if mustKey(String(s)).text {
			t.Fatalf("numeric key %q", s)
		}
	}
	for _, s := range []string{"-0", "-01", "+1", "02", "0\x00", "9223372036854775808"} {
		if k := mustKey(String(s)); !k.text || k != stringKey(s) {
			t.Fatalf("text key %q", s)
		}
	}
}

func TestShortTextLiterals(t *testing.T) {
	p, e := Compile(`function f($v){return match($v){"A"=>1, "A\0"=>2, "ABCDE\0Z"=>3, "ABCDEF\0Z"=>4, default=>0};}
		return [f("A"),f("A\0"),f("ABCDE\0Z"),f("ABCDEF\0Z"),f("A\0\0")];`)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := p.MarshalBinary()
	if e != nil {
		t.Fatal(e)
	}
	q, e := LoadProgram(raw)
	if e != nil {
		t.Fatal(e)
	}
	for _, code := range []*Program{p, q} {
		for _, fast := range []bool{false, true} {
			v, e := New(WithOptimizations(fast)).Run(context.Background(), code)
			if e != nil || v.Len() != 5 {
				t.Fatal(v, e)
			}
			for i, n := range []int64{1, 2, 3, 4, 0} {
				if got, ok := v.Lookup(Int(int64(i))); !ok || got != Int(n) {
					t.Fatal(i, got, ok)
				}
			}
		}
	}
}

func TestShortTextEncoding(t *testing.T) {
	for n := 0; n <= 9; n++ {
		b := []byte("ABCDEFGHI")[:n]
		for pos := 0; pos < max(n, 1); pos++ {
			for c := 0; c < 256; c++ {
				if n != 0 {
					b[pos] = byte(c)
				}
				var packed [8]byte
				if n <= 7 {
					copy(packed[:], b)
					packed[7] = byte(n)
				}
				if got, want := shortText(string(b)), int64(binary.LittleEndian.Uint64(packed[:])); got != want {
					t.Fatalf("%x: got %x want %x", b, got, want)
				}
			}
		}
	}
}

func TestAppendDecimal(t *testing.T) {
	check := func(n int64) {
		got := string(appendDecimal([]byte("n:"), n))
		if want := "n:" + strconv.FormatInt(n, 10); got != want {
			t.Fatalf("%d: got %q want %q", n, got, want)
		}
	}
	for n := int64(-10); n <= 10009; n++ {
		check(n)
	}
	for _, n := range []int64{math.MinInt64, math.MinInt32, -123456789, -100000, -1000, 123456789, math.MaxInt32, math.MaxInt64} {
		check(n)
	}
}
