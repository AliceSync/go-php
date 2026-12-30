package php

// A single scalar or array-field comparison used by a collection callback.
// No loads other than the parameter and one literal key, no user code,
// no variable writes. Never cache a row or a value across invocations.
type simplePredicate struct {
	field                 key
	rhs                   Value
	divisor               int64
	kind                  testKind
	column, typed, strict bool
}

func (fn *function) planCollectionTest() *simplePredicate {
	if !fn.positional || len(fn.params) != 1 || fn.generator || fn.module || fn.thisSlot != 0 || len(fn.captures) != 0 ||
		fn.ret != "" && fn.ret != "bool" || len(fn.code) < 4 || len(fn.code) > 8 {
		return nil
	}
	p, code := fn.params[0], fn.code
	if p.optional || p.ref || p.variadic {
		return nil
	}
	var q simplePredicate
	if p.typ != "" {
		if code[0].op != opCheck || code[0].a != p.slot || code[0].b != 0 || code[0].aux != p.typ {
			return nil
		}
		code = code[1:]
		q.typed = true
	}
	if len(code) < 4 || len(fn.code)-len(code) != fn.bodyStart {
		return nil
	}
	src := code[0].a
	if code[0].op == opLoad && code[0].b == p.slot {
		if q.typed && p.typ != "int" {
			return nil
		}
		code = code[1:]
	} else {
		if q.typed && p.typ != "array" {
			return nil
		}
		src = code[1].a
		q.field, q.column = column(code[:2], p.slot, src)
		if !q.column || len(q.field.s) > 128 {
			return nil
		}
		code = code[2:]
	}
	if len(code) == 5 {
		lit, op := code[0], code[1]
		if lit.op != opConst || lit.a == src || op.op != opBinary || op.aux != "%" || op.b != src || op.c != lit.a {
			return nil
		}
		v := lit.aux.(Value)
		if v.kind != KindInt || v.n == 0 {
			return nil
		}
		src, q.divisor = op.a, v.n
		code = code[2:]
	}
	if len(code) != 3 {
		return nil
	}
	lit, cmp, ret := code[0], code[1], code[2]
	if lit.op != opConst || lit.a == src || cmp.b != src || cmp.c != lit.a || ret.op != opReturn || ret.a != cmp.a {
		return nil
	}
	q.kind = comparisonKind(cmp)
	q.strict = cmp.op == opBinary && (cmp.aux == "===" || cmp.aux == "!==")
	q.rhs = lit.aux.(Value)
	if q.kind == always || !matchKey(q.rhs) || !q.strict && q.rhs.kind != KindInt {
		return nil
	}
	return &q
}

// Hints are scoped to this traversal. A miss, a reference or a possible
// conversion returns the call to the ordinary interpreter before charging.
func (q *simplePredicate) eval(v Value, hint *int) (bool, bool) {
	if q.column {
		if v.kind != KindArray {
			return false, false
		}
		cell := q.field.hinted(v.arr(), hint)
		if cell == nil {
			return false, false
		}
		v = *cell
	} else if q.typed && v.kind != KindInt {
		return false, false
	}
	if q.divisor != 0 {
		if v.kind != KindInt {
			return false, false
		}
		v = Int(v.n % q.divisor)
	}
	if q.strict {
		if !matchKey(v) {
			return false, false
		}
		return matchSame(v, q.rhs) == (q.kind == equal), true
	}
	return q.kind.take(v.n, q.rhs.n), v.kind == KindInt
}
