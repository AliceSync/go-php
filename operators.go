package php

import (
	"math"
	"strings"
)

func cmp[T int | int64 | float64](a, b T) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}
func asInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
func numberCompare(a, b Value) int {
	if a.kind == KindInt && b.kind == KindInt {
		return cmp(a.n, b.n)
	}
	x, y := a.Float(), b.Float()
	if math.IsNaN(x) || math.IsNaN(y) {
		return 1
	}
	return cmp(x, y)
}
func stringCompare(x, y string) int {
	if x == y {
		return 0
	}
	a, ok := numeric(x, false)
	if ok {
		if b, yes := numeric(y, false); yes {
			c := numberCompare(a, b)
			if c != 0 {
				return c
			}
			// A decimal integer may round to the same double as the next
			// integer outside int64. PHP distinguishes this overflow case
			// specifically when comparing two numeric strings.
			overflowA := a.kind == KindFloat && !strings.ContainsAny(x, ".Ee")
			overflowB := b.kind == KindFloat && !strings.ContainsAny(y, ".Ee")
			if overflowA && b.kind == KindInt {
				return cmp(a.dbl(), 0)
			}
			if overflowB && a.kind == KindInt {
				return -cmp(b.dbl(), 0)
			}
			if !(overflowA && overflowB) && !math.IsInf(a.Float(), 0) {
				return 0
			}
		}
	}
	return strings.Compare(x, y)
}

// Long numeric strings and string comparisons can consume far more CPU
// than a scalar operation. Bill them in blocks in addition to the opcode.
func (r *run) stringWork(v Value) {
	if v.kind == KindString && len(v.str()) >= 1024 {
		r.step(int64(len(v.str()) >> 7))
	}
}
func (r *run) compare(a, b Value, strict bool, depth int) int {
	r.stringWork(a)
	r.stringWork(b)
	if depth > 128 {
		fail("Error", "recursive comparison or nesting limit")
	}
	if strict && a.kind != b.kind {
		return 1
	}
	if a.kind == b.kind {
		switch a.kind {
		case KindNull:
			return 0
		case KindBool, KindInt:
			return cmp(a.n, b.n)
		case KindFloat:
			return numberCompare(a, b)
		case KindString:
			if strict {
				return strings.Compare(a.str(), b.str())
			}
			return stringCompare(a.str(), b.str())
		case KindArray:
			x, y := a.arr(), b.arr()
			if x == y {
				return 0
			}
			if c := cmp(len(x.items), len(y.items)); c != 0 {
				return c
			}
			for i, p := range x.items {
				r.step(1)
				var v Value
				if strict {
					q := y.items[i]
					if p.Key != q.Key {
						return 1
					}
					v = q.Value.read()
				} else {
					var ok bool
					v, ok = y.lookup(mustKey(p.Key))
					if !ok {
						return 1
					}
				}
				if c := r.compare(p.Value.read(), v, strict, depth+1); c != 0 {
					return c
				}
			}
			return 0
		case KindClosure:
			if a.data == b.data {
				return 0
			}
			return 1
		case KindObject:
			x, y := a.obj(), b.obj()
			if x == y {
				return 0
			}
			if strict || x.class.enum != nil || x.class != y.class {
				return 1
			}
			if c := cmp(len(x.order), len(y.order)); c != 0 {
				return c
			}
			for _, slot := range x.order {
				r.step(1)
				u, v := slot.cell, y.slot(slot.name)
				if v == nil || (u.kind == kindUndefined) != (v.kind == kindUndefined) {
					return 1
				}
				if c := r.compare(u.read(), v.read(), false, depth+1); c != 0 {
					return c
				}
			}
			return 0
		}
	}
	if a.kind == KindFloat && b.kind == KindString && math.IsNaN(a.dbl()) || b.kind == KindFloat && a.kind == KindString && math.IsNaN(b.dbl()) {
		return 1
	}
	if a.kind == KindNull && b.kind == KindString {
		return strings.Compare("", b.str())
	}
	if b.kind == KindNull && a.kind == KindString {
		return strings.Compare(a.str(), "")
	}
	if a.kind <= KindBool || b.kind <= KindBool {
		return cmp(asInt(a.Bool()), asInt(b.Bool()))
	}
	if a.kind >= KindObject || b.kind >= KindObject {
		if a.kind >= KindObject && b.kind >= KindObject {
			return 1
		}
		if b.kind >= KindObject {
			return -r.compare(b, a, false, depth+1)
		}
		if b.kind == KindInt || b.kind == KindFloat {
			return numberCompare(Int(1), b)
		}
		if b.kind == KindString && a.kind == KindObject && a.obj().class.method("__tostring") != nil {
			return stringCompare(r.text(a), b.str())
		}
		return 1
	}
	if a.kind == KindArray {
		return 1
	}
	if b.kind == KindArray {
		return -1
	}
	if a.kind == KindString {
		if x, ok := numeric(a.str(), false); ok {
			return numberCompare(x, b)
		}
		return strings.Compare(a.str(), b.String())
	}
	if b.kind == KindString {
		if y, ok := numeric(b.str(), false); ok {
			return numberCompare(a, y)
		}
		return strings.Compare(a.String(), b.str())
	}
	return numberCompare(a, b)
}
func number(v Value) Value {
	switch v.kind {
	case KindInt, KindFloat:
		return v
	case KindNull, KindBool:
		return Int(v.n)
	case KindString:
		if n, ok := numeric(v.str(), true); ok {
			return n
		}
	}
	fail("TypeError", "cannot use %s in arithmetic", v.kind)
	return Null()
}
func addInt(x, y int64) Value {
	z := x + y
	if (x^z)&(y^z) < 0 {
		return Float(float64(x) + float64(y))
	}
	return Int(z)
}
func mulInt(x, y int64) Value {
	z := x * y
	if x != 0 && (z/x != y || (x == -1 && y == math.MinInt64)) {
		return Float(float64(x) * float64(y))
	}
	return Int(z)
}
func powInt(x, y int64) Value {
	if y < 0 {
		return Float(math.Pow(float64(x), float64(y)))
	}
	a, b := Int(1), Int(x)
	for y > 0 {
		if y&1 != 0 {
			a = mulInt(a.n, b.n)
		}
		y >>= 1
		if y > 0 {
			b = mulInt(b.n, b.n)
		}
		if b.kind == KindFloat || a.kind == KindFloat {
			return Float(a.Float() * math.Pow(b.Float(), float64(y)))
		}
	}
	return a
}
func (r *run) binary(op string, a, b Value) Value {
	switch op {
	case ".":
		x, y := r.text(a), r.text(b)
		r.alloc(len(x) + len(y))
		return String(x + y)
	case "xor":
		return Bool(a.Bool() != b.Bool())
	case "===", "!==", "==", "!=", "<>", "<", ">", "<=", ">=", "<=>":
		if op == ">" || op == ">=" {
			a, b = b, a
		}
		c := r.compare(a, b, op == "===" || op == "!==", 0)
		switch op {
		case "===", "==":
			return Bool(c == 0)
		case "!==", "!=", "<>":
			return Bool(c != 0)
		case "<", ">":
			return Bool(c < 0)
		case "<=", ">=":
			return Bool(c <= 0)
		default:
			return Int(int64(c))
		}
	case "+":
		if a.kind == KindArray && b.kind == KindArray {
			r.entries(a.Len() + b.Len())
			result := a.arr().clone()
			result.id = r.vm.id
			for _, p := range b.arr().items {
				k := mustKey(p.Key)
				if _, ok := result.find(k); !ok {
					result.putKey(k, p.Key, p.Value.copyMember())
				}
			}
			return Value{kind: KindArray, data: result}
		}
	case "&", "|", "^":
		if a.kind == KindString && b.kind == KindString {
			x, y := a.str(), b.str()
			if len(x) > len(y) {
				x, y = y, x
			}
			size := len(x)
			if op == "|" {
				size = len(y)
			}
			r.alloc(size)
			buf := make([]byte, size)
			for i := 0; i < len(x); i++ {
				switch op {
				case "&":
					buf[i] = x[i] & y[i]
				case "|":
					buf[i] = x[i] | y[i]
				case "^":
					buf[i] = x[i] ^ y[i]
				}
			}
			copy(buf[len(x):], y[len(x):])
			return String(string(buf))
		}
	}
	r.stringWork(a)
	r.stringWork(b)
	a, b = number(a), number(b)
	x, y := a.Int(), b.Int()
	switch op {
	case "%":
		if y == 0 {
			fail("DivisionByZeroError", "modulo by zero")
		}
		return Int(x % y)
	case "<<", ">>":
		if y < 0 {
			fail("ArithmeticError", "negative shift count")
		}
		if op == "<<" {
			return Int(x << y)
		}
		return Int(x >> y)
	case "&":
		return Int(x & y)
	case "|":
		return Int(x | y)
	case "^":
		return Int(x ^ y)
	}
	if a.kind == KindInt && b.kind == KindInt {
		switch op {
		case "+":
			return addInt(x, y)
		case "-":
			z := x - y
			if (x^y)&(x^z) >= 0 {
				return Int(z)
			}
		case "*":
			return mulInt(x, y)
		case "/":
			if y != 0 && !(x == math.MinInt64 && y == -1) && x%y == 0 {
				return Int(x / y)
			}
		case "**":
			return powInt(x, y)
		}
	}
	f, g := a.Float(), b.Float()
	switch op {
	case "+":
		return Float(f + g)
	case "-":
		return Float(f - g)
	case "*":
		return Float(f * g)
	case "/":
		if g == 0 {
			fail("DivisionByZeroError", "division by zero")
		}
		return Float(f / g)
	case "**":
		return Float(math.Pow(f, g))
	}
	fail("Error", "unsupported operator %s", op)
	return Null()
}
func (r *run) unary(op string, a Value) Value {
	r.stringWork(a)
	switch op {
	case "!":
		return Bool(!a.Bool())
	case "+":
		return number(a)
	case "-":
		n := number(a)
		if n.kind == KindFloat {
			return Float(-n.dbl())
		}
		return r.binary("-", Int(0), n)
	case "~":
		if a.kind == KindString {
			r.alloc(a.Len())
			b := []byte(a.str())
			for i := range b {
				b[i] = ^b[i]
			}
			return String(string(b))
		}
		if a.kind != KindInt && a.kind != KindFloat {
			fail("TypeError", "cannot complement %s", a.kind)
		}
		return Int(^a.Int())
	case "int", "integer":
		return Int(a.Int())
	case "float", "double", "real":
		return Float(a.Float())
	case "string", "binary":
		return String(r.text(a))
	case "bool", "boolean":
		return Bool(a.Bool())
	case "array":
		return r.toArray(a)
	case "object":
		return r.toObject(a)
	case "clone":
		return r.cloneObject(a)
	case "print":
		r.output(r.text(a))
		return Int(1)
	}
	fail("Error", "unsupported unary operation %s", op)
	return Null()
}
func (r *run) increment(v Value, delta int64) Value {
	switch v.kind {
	case KindInt:
		return addInt(v.n, delta)
	case KindBool:
		return v
	case KindNull:
		if delta < 0 {
			return v
		}
		return Int(1)
	case KindString:
		if n, ok := numeric(v.str(), false); ok {
			return r.binary("+", n, Int(delta))
		}
		if v.Len() == 0 {
			if delta < 0 {
				return Int(-1)
			}
			return String("1")
		}
		if delta < 0 {
			return v
		}
		r.alloc(v.Len() + 1)
		s := []byte(v.str())
		for i := len(s) - 1; i >= 0; i-- {
			var start byte
			switch c := s[i]; {
			case c == '9':
				s[i] = '0'
				start = '1'
			case c == 'z':
				s[i] = 'a'
				start = 'a'
			case c == 'Z':
				s[i] = 'A'
				start = 'A'
			default:
				if digit(c) || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
					s[i]++
				}
				return String(string(s))
			}
			if i == 0 {
				return String(string(start) + string(s))
			}
		}
	}
	return r.binary("+", v, Int(delta))
}

// Common integer-only binary operators outside a specialized loop. Coercion,
// divisions by zero and invalid shift counts retain normal PHP diagnostics.
func integerBinary(op string, x, y int64) (Value, bool) {
	switch op {
	case "==", "===":
		return Bool(x == y), true
	case "!=", "!==", "<>":
		return Bool(x != y), true
	case ">":
		return Bool(x > y), true
	case ">=":
		return Bool(x >= y), true
	case "<=>":
		return Int(int64(cmp(x, y))), true
	case "&":
		return Int(x & y), true
	case "|":
		return Int(x | y), true
	case "^":
		return Int(x ^ y), true
	case "%":
		if y != 0 {
			return Int(x % y), true
		}
	case "<<":
		if y >= 0 {
			return Int(x << y), true
		}
	case ">>":
		if y >= 0 {
			return Int(x >> y), true
		}
	}
	return Null(), false
}
