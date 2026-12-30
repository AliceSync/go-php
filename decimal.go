package php

import (
	"math"
	"strconv"
	"strings"
)

// decimalInteger receives checked digits and a separate sign. Skip
// leading zeroes before testing the width. Even a huge overflow in a
// numeric string must not allocate a copy just to report a range error.
func decimalInteger(digits string, negative bool) (int64, bool) {
	if len(digits) > 19 {
		digits = strings.TrimLeft(digits, "0")
		if len(digits) > 19 {
			return 0, false
		}
	}
	var n uint64 // even 19 nines fit
	for i := 0; i < len(digits); i++ {
		n = n*10 + uint64(digits[i]-'0')
	}
	if negative && n == 1<<63 {
		return math.MinInt64, true
	}
	if n > math.MaxInt64 {
		return 0, false
	}
	if negative {
		return -int64(n), true
	}
	return int64(n), true
}

// A rounding boundary between adjacent binary64 values has at most
// 768 significant decimal digits (a 54-bit integer times 2^-1075 in
// the worst case). Keep a margin and a sticky digit for a nonzero tail.
const decimalDigits = 780

// longDecimal accepts a checked decimal token, without separators.
// Normalize before ParseFloat so even a compensated exponent on a
// many-thousand-digit coefficient gets the correct decimal point.
// Keep storage and the conversion passed to strconv bounded.
func longDecimal(s string) float64 {
	sign := 1.0
	if s[0] == '-' || s[0] == '+' {
		if s[0] == '-' {
			sign = -1
		}
		s = s[1:]
	}
	var buf [decimalDigits + 16]byte
	var place int64
	var fraction, tail bool
	var i, n int
	for i < len(s) && s[i] != 'e' && s[i] != 'E' {
		c := s[i]
		i++
		if c == '.' {
			fraction = true
			continue
		}
		if !fraction {
			place++
		}
		if n == 0 && c == '0' {
			place--
		} else if n < decimalDigits {
			buf[n] = c
			n++
		} else if c != '0' {
			tail = true
		}
	}
	if n == 0 {
		return math.Copysign(0, sign)
	}
	if i < len(s) {
		i++ // e or E
		minus := s[i] == '-'
		if minus || s[i] == '+' {
			i++
		}
		// PHP 8.5 bounds the explicit exponent before combining it
		// with the position of the decimal point.
		const maxExponent = 19999
		var exp int64
		for ; i < len(s) && exp < maxExponent; i++ {
			exp = min(maxExponent, exp*10+int64(s[i]-'0'))
		}
		if minus {
			exp = -exp
		}
		place += exp
	}
	switch {
	case place > 309:
		return math.Copysign(math.Inf(1), sign)
	case place < -323:
		return math.Copysign(0, sign)
	}
	if tail {
		buf[n] = '1'
		n++
	}
	buf[n] = 'e'
	normalized := strconv.AppendInt(buf[:n+1], place-int64(n), 10)
	x, _ := strconv.ParseFloat(string(normalized), 64)
	return sign * x
}
