package php

// A leading "if (...) continue" with one or two read-only scalar tests.
// Each short-circuit edge has its own charge. A missing field, conversion
// or possible user code falls back to the original instructions.
type columnTest struct {
	field  key
	value  Value
	kind   testKind
	negate bool
}

type rowFilter struct {
	first, second  columnTest
	val, key, body int
	cost, short    int64
	either         bool
}

func (*rowFilter) label() string { return "foreach.filter" }

func parseColumnTest(code []instruction, val int) (columnTest, int) {
	if len(code) < 2 {
		return columnTest{}, 0
	}
	read := code[1]
	k, ok := column(code[:2], val, read.a)
	if !ok || len(k.s) > 128 {
		return columnTest{}, 0
	}
	q := columnTest{field: k}
	if len(code) >= 3 && code[2].op == opUnary && code[2].aux == "!" && code[2].b == read.a {
		q.negate = true
		return q, 3
	}
	if len(code) >= 4 && code[2].op == opConst {
		lit, cmp := code[2], code[3]
		q.value = lit.aux.(Value)
		q.kind = comparisonKind(cmp)
		if cmp.b != read.a || lit.a == read.a || cmp.c != lit.a || q.kind == always ||
			(q.kind == equal || q.kind == notEqual) && (cmp.aux != "===" && cmp.aux != "!==" || !matchKey(q.value)) ||
			(q.kind != equal && q.kind != notEqual) && q.value.kind != KindInt {
			return columnTest{}, 0
		}
		return q, 4
	}
	return q, 2
}

func planFilter(code []instruction, pc, key, val int) *rowFilter {
	first, i := parseColumnTest(code, val)
	if key == val || i == 0 || len(code) < i+2 {
		return nil
	}
	q := rowFilter{first: first, val: val, key: key}
	result := code[i-1].a
	if code[i].op == opUnary {
		x, j := code[i], code[i+1]
		if x.aux != "bool" || x.b != result || j.op != opFalse && j.op != opTrue || j.b != x.a {
			return nil
		}
		second, n := parseColumnTest(code[i+2:], val)
		i += n + 2
		if n == 0 || len(code) < i+3 || j.a != pc+i+1 || code[i].op != opUnary || code[i].aux != "bool" || code[i].a != x.a || code[i].b != code[i-1].a {
			return nil
		}
		q.second, q.short, q.either = second, int64(n+1), j.op == opTrue
		i, result = i+1, x.a
	}
	q.body = pc + i + 2
	// NEXT, optional key MOVE, value MOVE and the guard through JUMP.
	head := pc - 2 - asInt(key >= 0)
	if code[i].op != opFalse || code[i].b != result || code[i].a != q.body ||
		code[i+1].op != opJump || code[i+1].a != head {
		return nil
	}
	q.cost = int64(q.body - head)
	return &q
}

func (q *columnTest) test(v *Value) (bool, bool) {
	if v == nil {
		return false, false
	}
	switch q.kind {
	case always:
		return v.Bool() != q.negate, v.kind < KindArray
	case equal, notEqual:
		return matchSame(*v, q.value) == (q.kind == equal), matchKey(*v)
	default:
		return q.kind.take(v.n, q.value.n), v.kind == KindInt
	}
}

func (q *rowFilter) skip(row *array, hints *[2]int) (bool, int64, bool) {
	v := q.first.field.hinted(row, &hints[0])
	first, ok := q.first.test(v)
	if !ok || q.short == 0 {
		return first, 0, ok
	}
	if first == q.either {
		return first, q.short, true
	}
	if q.first.field != q.second.field {
		v = q.second.field.hinted(row, &hints[1])
	}
	second, ok := q.second.test(v)
	return second, 0, ok
}

func leadingFilter(loop []instruction, pc int) *rowFilter {
	site := loop[0].aux.(*iterSite)
	if site.byRef || len(loop) < 9 {
		return nil
	}
	i, k := 1, -1
	if site.key >= 0 {
		if loop[1].op != opMove || loop[1].b != site.key {
			return nil
		}
		i, k = 2, loop[1].a
	}
	if loop[i].op != opMove || loop[i].b != site.val {
		return nil
	}
	return planFilter(loop[i+1:], pc+i+1, k, loop[i].a)
}

func (q *rowFilter) run(f *frame, site *iterSite, it *Value) int {
	a, ok := it.data.(*array)
	if !ok || a.mayHaveRefs() {
		return -1
	}
	r, val := f.r, f.slots[q.val].target()
	var key *Value
	if q.key >= 0 {
		key = f.slots[q.key].target()
		if key == val {
			return -1
		}
	}
	hints := [2]int{}
	for it.n < int64(len(a.items)) && r.steps&255 > q.cost {
		pair := &a.items[it.n]
		if pair.Value.kind != KindArray || pair.Value.arr().mayHaveRefs() {
			break
		}
		skip, short, ok := q.skip(pair.Value.arr(), &hints)
		if !ok {
			break
		}
		commitEach(f, site, it, val, key, pair, 1)
		r.steps -= q.cost - short
		if !skip {
			// Neither the continue JUMP nor the next NEXT ran.
			r.steps += 2
			return q.body
		}
	}
	return -1
}
