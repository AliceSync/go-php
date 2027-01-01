package php

import (
	"math"
	"strconv"
	"strings"
)

func init() {
	for _, name := range []string{"intdiv", "abs", "min", "max", "round", "ceil", "floor", "number_format"} {
		builtins[name] = mathBuiltin
	}
	for i, key := range []string{"PHP_ROUND_HALF_UP", "PHP_ROUND_HALF_DOWN", "PHP_ROUND_HALF_EVEN", "PHP_ROUND_HALF_ODD"} {
		builtinConstants[key] = Int(int64(i + 1))
	}
}

func roundingModeClass(unit *class) *class {
	c := &class{name: "RoundingMode", kind: "enum", final: true, interfaces: map[*class]bool{unit: true}, enum: &enumInfo{}}
	for i, name := range []string{"HalfAwayFromZero", "HalfTowardsZero", "HalfEven", "HalfOdd", "TowardsZero", "AwayFromZero", "NegativeInfinity", "PositiveInfinity"} {
		item := &field{member: &member{name: name, constant: true, enumCase: true, access: "public"}, owner: c, caseIndex: uint32(i)}
		table(&c.consts)[name] = item
		c.enum.cases = append(c.enum.cases, enumCase{item, String(name)})
	}
	return c
}

func (r *run) numberArg(a arguments, i int) Value {
	v := a.values[i]
	if v.kind == KindInt || v.kind == KindFloat {
		return v
	}
	if !a.strict() && v.IsNull() {
		r.diagnose(DiagnosticDeprecatedNull)
		return Int(0)
	}
	r.stringWork(v)
	return r.coerce(v, "int|float", a.strict(), a.caller)
}

func mathBuiltin(r *run, name string, a arguments) Value {
	switch name {
	case "min", "max":
		return r.extreme(name, a)
	case "intdiv":
		arity(name, a, 2, 2)
		x, y := r.intArg(a, 0, 0), r.intArg(a, 1, 0)
		if y == 0 {
			fail("DivisionByZeroError", "division by zero")
		}
		if x == math.MinInt64 && y == -1 {
			fail("ArithmeticError", "division of PHP_INT_MIN by -1 is not an integer")
		}
		return Int(x / y)
	case "round":
		arity(name, a, 1, 3)
	case "number_format":
		arity(name, a, 1, 4)
	default:
		arity(name, a, 1, 1)
	}
	v := r.numberArg(a, 0)
	switch name {
	case "abs":
		if v.kind == KindInt && v.n != math.MinInt64 {
			if v.n < 0 {
				return Int(-v.n)
			}
			return v
		}
		return Float(math.Abs(v.Float()))
	case "ceil":
		return Float(math.Ceil(v.Float()))
	case "floor":
		return Float(math.Floor(v.Float()))
	case "number_format":
		return r.numberFormat(v, a)
	}
	p := r.intArg(a, 1, 0)
	mode := int64(1)
	if len(a.values) > 2 {
		x := a.values[2]
		if x.kind == KindObject && x.obj().class == builtinClasses["roundingmode"] {
			// Case order differs from the legacy numeric mode IDs.
			i := x.obj().class.consts[x.obj().slot("name").str()].caseIndex
			mode = [...]int64{1, 2, 3, 4, 7, 8, 6, 5}[i]
		} else {
			mode = r.intArg(a, 2, 1)
		}
	}
	if mode < 1 || mode > 8 {
		fail("ValueError", "round(): invalid rounding mode")
	}
	if v.kind == KindInt && p >= 0 {
		return Float(v.Float())
	}
	return Float(roundDecimal(v.Float(), p, mode))
}

func (r *run) extreme(name string, a arguments) Value {
	if len(a.values) == 0 {
		fail("ArgumentCountError", "%s expects at least one argument", name)
	}
	vals := a.values
	var rows []Pair
	n := len(vals)
	if n == 1 {
		rows = arrayArg(a, 0).items
		n = len(rows)
		if n == 0 {
			fail("ValueError", "%s(): array cannot be empty", name)
		}
	}
	var best Value
	for i := 0; i < n; i++ {
		r.step(1)
		var v Value
		if rows != nil {
			v = rows[i].Value.read()
		} else {
			v = vals[i]
		}
		if i == 0 {
			best = v
			continue
		}
		comparison := r.compare(v, best, false, 0)
		if name == "min" && comparison < 0 || name == "max" && comparison > 0 {
			best = v
		}
	}
	return best.share()
}

// Compare in the original scale. Multiplying by 100 first, for instance,
// represents 1.005 just below the midpoint. Do not add an arbitrary epsilon:
// the two adjacent binary floats must still round in different directions.
func roundDecimal(v float64, precision, mode int64) float64 {
	if v == 0 || math.IsInf(v, 0) || math.IsNaN(v) || precision > 308 {
		return v
	}
	if precision < -308 {
		return 0
	}
	x := math.Abs(v)
	p := int(precision)
	magnitude := max(p, -p)
	factor := math.Pow10(magnitude)
	if magnitude > 22 {
		// Only powers through 10^22 are exactly representable. Parse a
		// single decimal exponent to avoid rounding a product of powers.
		var scratch [12]byte
		exponent := strconv.AppendInt(append(scratch[:0], '1', 'e'), int64(magnitude), 10)
		factor, _ = strconv.ParseFloat(string(exponent), 64)
		// The reference PHP build uses libm pow(10, n). For these two
		// exponents it returns the adjacent higher binary64 value. Match
		// its tie comparisons across Go platforms without cgo.
		if magnitude == 23 || magnitude == 210 {
			factor = math.Nextafter(factor, math.Inf(1))
		}
	}
	scaled := x * factor
	if p < 0 {
		scaled = x / factor
	}
	whole := math.Floor(scaled)
	restore := func(n float64) float64 {
		if p < 0 {
			return n * factor
		}
		return n / factor
	}
	if restore(whole+1) == x {
		whole++
	}
	if whole >= 1e16 {
		return v
	}
	mid := restore(whole + 0.5)
	up := false
	switch mode {
	case 1:
		up = x >= mid
	case 2:
		up = x > mid
	case 3, 4:
		up = x > mid || x == mid && (int64(whole)&1 == 1) == (mode == 3)
	case 5, 6, 8:
		up = (mode == 8 || mode == 5 && v > 0 || mode == 6 && v < 0) && x > restore(whole)
	}
	if up {
		whole++
	}
	result := restore(whole)
	if magnitude > 22 {
		if whole == 0 {
			return 0
		}
		var buf [40]byte
		digits := strconv.AppendUint(buf[:0], uint64(whole), 10)
		digits = append(digits, 'e')
		digits = strconv.AppendInt(digits, -precision, 10)
		result, _ = strconv.ParseFloat(string(digits), 64)
		if math.IsInf(result, 0) {
			return v
		}
	}
	return math.Copysign(result, v)
}

func (r *run) numberFormat(v Value, a arguments) Value {
	places := r.intArg(a, 1, 0)
	point, sep := ".", ","
	if len(a.values) > 2 && !a.values[2].IsNull() {
		point = r.stringArg(a, 2)
	}
	if len(a.values) > 3 && !a.values[3].IsNull() {
		sep = r.stringArg(a, 3)
	}
	if math.IsInf(v.Float(), 0) {
		return String("inf")
	}
	if math.IsNaN(v.Float()) {
		return String("nan")
	}
	if places > math.MaxInt32 {
		limit("format precision exceeded")
	}
	digits := int(max(int64(0), places))
	r.alloc(digits)
	r.byteWork(digits)
	var buf [64]byte
	n := formatDecimal(v, places, point, sep, buf[:])
	r.alloc(n.size - digits)
	r.byteWork(n.size - digits)
	var out strings.Builder
	out.Grow(n.size)
	n.write(r, &out)
	return String(out.String())
}

// A single layout serves number_format, its byte length and short %s
// fields. Slices can point into the caller's scratch until write returns.
type decimalLayout struct {
	integer, fraction []byte
	point, sep        string
	digits, size      int
	negative          bool
}

// Both callers check finite input and the precision bound before
// formatting. Keep all rounding and separator rules in one place.
func formatDecimal(v Value, places int64, point, sep string, buf []byte) decimalLayout {
	digits := int(max(int64(0), places))
	var integer, fraction []byte
	var width int
	var negative bool
	// Binary64 has no fractional bits left at 2^52. Format such
	// values as integers while they fit to avoid rounding twice.
	if v.kind == KindFloat {
		if n := v.Float(); math.Abs(n) >= 1<<52 && n >= -1<<63 && n < 1<<63 {
			v = Int(int64(n))
		}
	}
	if v.kind == KindInt {
		negative = v.n < 0
		n := uint64(v.n)
		if negative {
			n = -n
		}
		if places < -19 {
			n = 0
		} else if places < 0 {
			d := uint64(1)
			for i := int64(0); i > places; i-- {
				d *= 10
			}
			n = ((n + d/2) / d) * d
		}
		if n == 0 {
			negative = false
		}
		if buf == nil {
			// The result is used only for its length.
			width = decimalWidth(n)
		} else {
			integer = strconv.AppendUint(buf[:0], n, 10)
			width = len(integer)
		}
	} else {
		x := roundDecimal(v.Float(), places, 1)
		negative = x < 0
		// PHP 8.5 formats up to 318 fractional places internally and
		// pads the rest of a requested field with literal zeroes.
		n := min(digits, 318)
		if buf == nil {
			width = decimalFloatWidth(math.Abs(x), n)
		} else {
			integer, fraction = decimalParts(buf, math.Abs(x), n)
			width = len(integer)
		}
	}
	groups := (width - 1) / 3
	if digits == 0 {
		point = ""
	}
	size := width + asInt(negative)
	if len(point) > math.MaxInt-size-digits || groups > 0 && len(sep) > (math.MaxInt-size-digits-len(point))/groups {
		limit("formatted number too large")
	}
	size += len(point) + groups*len(sep) + digits
	return decimalLayout{integer, fraction, point, sep, digits, size, negative}
}

// Fixed-point conversion of a rounded magnitude can increase the
// integer part by at most one. The width can grow only if the last
// digit is 9 and the remaining fraction is at least a half.
func decimalFloatWidth(x float64, digits int) int {
	if x < 1<<63 {
		n := uint64(x)
		if n%10 != 9 || x-float64(n) < 0.5 {
			return decimalWidth(n)
		}
	}
	var scratch [64]byte
	integer, _ := decimalParts(scratch[:], x, digits)
	return len(integer)
}

// decimalParts only renders the already-rounded magnitude. If an exact
// power of ten gives an integral product below 2^51, the real product
// is within 1/4 of that integer. Fixed-point formatting must select it.
// All other products retain the standard library's exact conversion.
func decimalParts(buf []byte, x float64, digits int) ([]byte, []byte) {
	if digits <= 9 {
		scale := math.Pow10(digits)
		product := x * scale
		if product < 1<<51 && product == math.Trunc(product) {
			n, d := uint64(product), uint64(scale)
			integer := strconv.AppendUint(buf[:0], n/d, 10)
			if digits == 0 {
				return integer, nil
			}
			// The leading 1 supplies exactly the required zero padding.
			parts := strconv.AppendUint(integer, d+n%d, 10)
			return integer, parts[len(integer)+1:]
		}
	}
	parts := strconv.AppendFloat(buf[:0], x, 'f', digits, 64)
	if digits == 0 {
		return parts, nil
	}
	cut := len(parts) - digits
	return parts[:cut-1], parts[cut:]
}

// decimalWidth counts bytes without materializing any digits.
func decimalWidth(n uint64) int {
	width := 1
	for n >= 10000 {
		width += 4
		n /= 10000
	}
	switch {
	case n >= 1000:
		return width + 3
	case n >= 100:
		return width + 2
	case n >= 10:
		return width + 1
	}
	return width
}

func (n *decimalLayout) write(r *run, out *strings.Builder) {
	if n.negative {
		out.WriteByte('-')
	}
	integer := n.integer
	if n.sep != "" {
		for len(integer) > 3 {
			k := (len(integer)-1)%3 + 1
			out.Write(integer[:k])
			r.writeCharged(out, n.sep)
			integer = integer[k:]
		}
	}
	out.Write(integer)
	r.writeCharged(out, n.point)
	out.Write(n.fraction)
	r.padding(out, '0', n.digits-len(n.fraction))
}

// The caller validates and charges the complete output first.
func (r *run) padding(out *strings.Builder, pad byte, n int) {
	if n <= 32 {
		for range n {
			out.WriteByte(pad)
		}
		return
	}
	var block [256]byte
	for i := range block {
		block[i] = pad
	}
	for n > 0 {
		k := min(n, len(block))
		out.Write(block[:k])
		n -= k
		if n%stringWindow < 256 {
			r.poll()
		}
	}
}
