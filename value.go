// Package php embeds a small, pure-Go PHP 8 interpreter. A compiled Program is
// immutable. Use a separate VM per session, and share Programs between VMs.
package php

import (
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Kind identifies the stored type without applying PHP conversions.
type Kind uint8

const (
	KindNull Kind = iota
	KindBool
	KindInt
	KindFloat
	KindString
	KindArray
	KindObject
	KindClosure
	kindRef
	kindUndefined
	kindIterator
)

func (k Kind) String() string {
	switch k {
	case KindNull:
		return "null"
	case KindBool:
		return "bool"
	case KindInt:
		return "int"
	case KindFloat:
		return "float"
	case KindString:
		return "string"
	case KindArray:
		return "array"
	case KindObject:
		return "object"
	case KindClosure:
		return "Closure"
	}
	return "undefined"
}

// Value holds a PHP value. The zero value is null. Use Kind before conversions
// for strict checks. Objects and closures belong to their originating VM.
type Value struct {
	kind Kind
	n    int64
	data any
}

func Null() Value { return Value{} }
func Bool(b bool) Value {
	if b {
		return Value{kind: KindBool, n: 1}
	}
	return Value{kind: KindBool}
}
func Int(i int64) Value     { return Value{kind: KindInt, n: i} }
func Float(f float64) Value { return Value{kind: KindFloat, n: int64(math.Float64bits(f))} }

// For short labels the unused integer field holds the exact bytes and
// length. No hashes or extra references. Longer strings and the empty
// string use zero and must be compared by their string value.
func shortText(s string) int64 {
	if len(s) > 7 {
		return 0
	}
	var b [8]byte
	copy(b[:], s)
	b[7] = byte(len(s))
	return int64(binary.LittleEndian.Uint64(b[:]))
}

func String(s string) Value  { return Value{kind: KindString, n: shortText(s), data: s} }
func (v Value) Kind() Kind   { return v.kind }
func (v Value) IsNull() bool { return v.kind == KindNull }
func (v Value) str() string  { return v.data.(string) }
func (v Value) dbl() float64 { return math.Float64frombits(uint64(v.n)) }
func (v Value) arr() *array  { return v.data.(*array) }
func (v Value) obj() *object { return v.data.(*object) }
func (v Value) ClassName() string {
	if v.kind == KindObject {
		return v.obj().class.name
	}
	if v.kind == KindClosure {
		return "Closure"
	}
	return ""
}

// Bool implements PHP truthiness, including the special string "0".
func (v Value) Bool() bool {
	switch v.kind {
	case KindBool, KindInt:
		return v.n != 0
	case KindFloat:
		return v.dbl() != 0
	case KindString:
		return v.str() != "" && v.str() != "0"
	case KindArray:
		return len(v.arr().items) != 0
	case KindObject, KindClosure:
		return true
	}
	return false
}
func floatInt(f float64) int64 {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	if f >= 0x1p63 || f < -0x1p63 {
		f = math.Mod(f, 0x1p64)
		if f >= 0x1p63 {
			f -= 0x1p64
		} else if f < -0x1p63 {
			f += 0x1p64
		}
	}
	return int64(f)
}

// Int converts a scalar to a signed 64-bit integer.
func (v Value) Int() int64 {
	switch v.kind {
	case KindInt, KindBool:
		return v.n
	case KindFloat:
		return floatInt(v.dbl())
	case KindString:
		x, _ := numeric(v.str(), true)
		if x.kind == KindFloat {
			f := x.dbl()
			if math.IsInf(f, 0) {
				return 0
			}
			if f >= 0x1p63 {
				return math.MaxInt64
			}
			if f < -0x1p63 {
				return math.MinInt64
			}
			return int64(f)
		}
		return x.n
	}
	if v.Bool() {
		return 1
	}
	return 0
}
func (v Value) Float() float64 {
	if v.kind == KindFloat {
		return v.dbl()
	}
	if v.kind == KindString {
		x, _ := numeric(v.str(), true)
		return x.Float()
	}
	return float64(v.Int())
}
func formatFloat(f float64) string {
	if math.IsNaN(f) {
		return "NAN"
	}
	if math.IsInf(f, -1) {
		return "-INF"
	}
	if math.IsInf(f, 1) {
		return "INF"
	}
	s := strconv.FormatFloat(f, 'G', 14, 64)
	if i := strings.IndexByte(s, 'E'); i >= 0 {
		mant, exp := s[:i], s[i+1:]
		if len(exp) > 2 && exp[1] == '0' {
			exp = exp[:1] + exp[2:]
		}
		if !strings.Contains(mant, ".") {
			mant += ".0"
		}
		return mant + "E" + exp
	}
	return s
}

// String converts scalars to PHP text. For objects this method returns the
// class name and never invokes user code.
func (v Value) String() string {
	switch v.kind {
	case KindBool:
		if v.n != 0 {
			return "1"
		}
	case KindInt:
		return strconv.FormatInt(v.n, 10)
	case KindFloat:
		return formatFloat(v.dbl())
	case KindString:
		return v.str()
	case KindArray:
		return "Array"
	case KindObject, KindClosure:
		return v.ClassName()
	}
	return ""
}

// Len returns the array length or string byte length.
func (v Value) Len() int {
	if v.kind == KindString {
		return len(v.str())
	}
	if v.kind == KindArray {
		return len(v.arr().items)
	}
	return 0
}
func digit(c byte) bool { return c >= '0' && c <= '9' }
func space(c byte) bool { return c == ' ' || c >= '\t' && c <= '\r' }

// numeric recognizes PHP decimal strings. Go's ParseFloat accepts additional
// formats (hex, NaN, underscores) which PHP must treat as nonnumeric.
func numeric(s string, prefix bool) (Value, bool) {
	var trailingSpace bool
	if len(s) > 0 && (space(s[0]) || space(s[len(s)-1])) {
		trailingSpace = space(s[len(s)-1])
		s = strings.Trim(s, " \n\t\r\v\f")
	}
	if len(s) == 0 {
		return Null(), false
	}
	i := 0
	if s[i] == '-' || s[i] == '+' {
		i++
	}
	start := i
	// Eighteen decimal digits fit in an int64, including a leading sign.
	// A decimal point, exponent or trailing data still needs full parsing.
	if len(s)-i <= 18 {
		var n int64
		for i < len(s) && digit(s[i]) {
			n = n*10 + int64(s[i]-'0')
			i++
		}
		if i != start && i == len(s) {
			if s[0] == '-' {
				n = -n
			}
			return Int(n), true
		}
	} else {
		for i < len(s) && digit(s[i]) {
			i++
		}
	}
	digits := i - start
	fl := false
	if i < len(s) && s[i] == '.' {
		fl = true
		i++
		j := i
		for i < len(s) && digit(s[i]) {
			i++
		}
		digits += i - j
	}
	if digits == 0 {
		return Null(), false
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		j := i + 1
		if j < len(s) && (s[j] == '+' || s[j] == '-') {
			j++
		}
		if j < len(s) && digit(s[j]) {
			for j < len(s) && digit(s[j]) {
				j++
			}
			fl = true
			i = j
		}
	}
	if !prefix && i != len(s) {
		return Null(), false
	}
	if !fl {
		if n, ok := decimalInteger(s[start:i], s[0] == '-'); ok {
			// The negative endpoint fits PHP's integer range only when
			// its final digit is followed by NUL or the end of the string.
			if n == math.MinInt64 && (i == len(s) && trailingSpace || i < len(s) && s[i] != 0) {
				return Float(float64(n)), true
			}
			return Int(n), true
		}
	}
	if i > decimalDigits {
		return Float(longDecimal(s[:i])), true
	}
	f, _ := strconv.ParseFloat(s[:i], 64)
	return Float(f), true
}

// FromGo converts scalar values, []byte, slices and ordered pairs. Maps use
// deterministic key order. It rejects integer overflow and unsupported values.
// New arrays and byte copies use the default MaxArray and MaxMemory.
// VM.FromGo allows different limits and checks existing Value handles.
func FromGo(x any) (Value, error) {
	b := converter(DefaultLimits())
	return b.value(x, 0)
}
func (b *conversion) value(x any, depth int) (Value, error) {
	if depth > 64 {
		return Null(), fmt.Errorf("Go value nesting exceeds 64")
	}
	switch v := x.(type) {
	case nil:
		return Null(), nil
	case Value:
		return v.share(), nil
	case bool:
		return Bool(v), nil
	case string:
		// Keep the original boxed string. Reboxing v allocates a second header.
		return Value{kind: KindString, n: shortText(v), data: x}, nil
	case []byte:
		if err := b.bytes(len(v)); err != nil {
			return Null(), err
		}
		return String(string(v)), nil
	case int:
		return Int(int64(v)), nil
	case int8:
		return Int(int64(v)), nil
	case int16:
		return Int(int64(v)), nil
	case int32:
		return Int(int64(v)), nil
	case int64:
		return Int(v), nil
	case uint:
		return b.value(uint64(v), depth)
	case uint8:
		return Int(int64(v)), nil
	case uint16:
		return Int(int64(v)), nil
	case uint32:
		return Int(int64(v)), nil
	case uint64:
		if v > math.MaxInt64 {
			return Null(), fmt.Errorf("unsigned integer exceeds PHP_INT_MAX")
		}
		return Int(int64(v)), nil
	case float32:
		return Float(float64(v)), nil
	case float64:
		return Float(v), nil
	case []Pair:
		if err := b.reserve(len(v)); err != nil {
			return Null(), err
		}
		return b.pairs(v)
	case []int:
		return fromIntegers(b, v, depth)
	case []int64:
		return fromIntegers(b, v, depth)
	case []string:
		return fromSlice(b, v, depth)
	case []map[string]any:
		return fromRecords(b, v, depth)
	case []any:
		return fromSlice(b, v, depth)
	case []Value:
		return fromSlice(b, v, depth)
	case map[string]any:
		return fromStringMap(b, v, depth)
	case map[string]string:
		return fromStringMap(b, v, depth)
	case map[string]int64:
		return fromStringMap(b, v, depth)
	case map[string]Value:
		return fromStringMap(b, v, depth)
	}
	return b.container(x, depth)
}
