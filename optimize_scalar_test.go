package php

import (
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
)

func TestDecimalParts(t *testing.T) {
	rng := rand.New(rand.NewPCG(611, 774))
	count := 0
	for digits := 0; digits <= 10; digits++ {
		scale := math.Pow10(digits)
		for j := range 1024 {
			n := rng.Uint64() % (1 << 52)
			switch j % 4 {
			case 0:
				n %= 10000
			case 1:
				n = 1<<51 + n%32 - 16
			case 2:
				n = uint64(j)
			}
			x := float64(n) / scale
			for _, y := range []float64{x, math.Nextafter(x, 0), math.Nextafter(x, math.Inf(1)), (float64(n) + .5) / scale} {
				var buf [64]byte
				integer, fraction := decimalParts(buf[:], y, digits)
				want := strconv.FormatFloat(y, 'f', digits, 64)
				a, b, _ := strings.Cut(want, ".")
				if string(integer) != a || string(fraction) != b {
					t.Fatalf("%.17g digits=%d: %q %q, want %s", y, digits, integer, fraction, want)
				}
				count++
			}
		}
	}
	t.Logf("%d decimal layouts", count)
}

// The length-only number_format plan must allow carries to a new
// decimal digit, including ties and the immediately adjacent floats.
func TestDecimalFloatWidth(t *testing.T) {
	count := 0
	check := func(x float64, digits int) {
		t.Helper()
		a, _, _ := strings.Cut(strconv.FormatFloat(x, 'f', digits, 64), ".")
		if got := decimalFloatWidth(x, digits); got != len(a) {
			t.Fatalf("%.17g digits=%d: width %d, want %d", x, digits, got, len(a))
		}
		count++
	}
	rng := rand.New(rand.NewPCG(4391, 680))
	for digits := 0; digits <= 32; digits++ {
		for exp := 0; exp <= 19; exp++ {
			m := math.Pow10(exp)
			for _, offset := range []float64{0, 0.5, 1, 0.5 / math.Pow10(digits)} {
				x := m - offset
				check(x, digits)
				check(math.Nextafter(x, 0), digits)
				check(math.Nextafter(x, math.Inf(1)), digits)
			}
		}
		for range 1024 {
			bits := rng.Uint64()
			x := math.Float64frombits(bits&(1<<52-1) | ((bits>>52)%1100)<<52)
			check(x, digits)
			check(math.Abs(roundDecimal(x, int64(digits), 1)), digits)
		}
	}
	t.Logf("%d decimal widths", count)
}

func TestSplitCostParts(t *testing.T) {
	r := run{vm: New()}
	count := 0
	for _, sep := range []string{"/", "\x00", "\xff", "ab", "aa", "你"} {
		for _, join := range []string{"", "-", "---", "\x00\xff", strings.Repeat("-", 512)} {
			for n := 0; n <= 65; n++ {
				for _, extra := range []string{"", "z", "tail\x00", "a"} {
					s := strings.Repeat(sep+extra, n)
					rows := strings.Split(s, sep)
					result := strings.Join(rows, join)
					m, size, steps, charge, ok := r.splitCost(s, sep, join)
					fits := len(rows) <= 64 && len(result) < 1024
					if !ok && !fits {
						continue
					}
					cost := int64(192 + 128*len(rows))
					work := int64(len(rows))
					if len(rows) > 1 {
						work *= 2
						cost += int64(len(result))
						for _, part := range rows[:len(rows)-1] {
							cost += int64(len(part))
						}
					}
					if ok != fits || m != len(rows)-1 || size != len(result) || steps != work || charge != cost {
						t.Fatalf("sep=%q n=%d join=%d extra=%q: got %t %d %d %d %d, want %t %d %d %d %d",
							sep, n, len(join), extra, ok, m, size, steps, charge, fits, len(rows)-1, len(result), work, cost)
					}
					count++
				}
			}
		}
	}
	t.Logf("%d split layouts", count)
}
