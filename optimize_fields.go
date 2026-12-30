package php

import (
	"math"
	"math/bits"
	"strings"
)

// A fieldOrder is the exact short circuit of two symmetric field
// comparisons. Both fields may independently reverse the argument order.
// We keep the comparison sequence of stableSort, even for numeric strings.
type sortField struct {
	key     key
	reverse bool
}

type fieldOrder struct {
	first, next sortField
	tie         bool
}

func compareField(code []instruction, left, right int) (sortField, bool) {
	c := code[4]
	if c.op != opBinary || c.aux != "<=>" || code[1].a == code[2].a || code[1].a == code[3].a {
		return sortField{}, false
	}
	for _, rev := range []bool{false, true} {
		x, ok := column(code[:2], left, c.b)
		y, yes := column(code[2:4], right, c.c)
		if ok && yes && x == y && len(x.s) <= 128 {
			return sortField{x, rev}, true
		}
		left, right = right, left
	}
	return sortField{}, false
}

func (fn *function) planFieldOrder(code []instruction) *comparator {
	base := len(fn.code) - len(code)
	test, pass, jump, tie, ret := code[5], code[6], code[7], code[13], code[14]
	if test.op != opFalse || test.a != base+8 || test.b != code[4].a ||
		pass.op != opMove || pass.b != test.b || jump.op != opJump || jump.a != base+14 ||
		tie.op != opMove || tie.b != code[12].a || tie.a != pass.a || ret.op != opReturn || ret.a != pass.a {
		return nil
	}
	l, h := fn.params[0].slot, fn.params[1].slot
	first, ok := compareField(code[:5], l, h)
	next, yes := compareField(code[8:13], l, h)
	if !ok || !yes {
		return nil
	}
	// Non-ties run nine instructions after the checks, plus function entry.
	return &comparator{fields: &fieldOrder{first, next, true}, cost: int64(base + 10)}
}

// Sorted indices contain no pointers. Even on early exits the bounded VM
// buffer cannot retain input rows, reference cells or host data.
type fieldPair struct {
	value [2]int64
	pos   [2]uint16
}

type sortColumn struct {
	hint                         int
	kind                         Kind
	text, numeric, general, long bool
}

func (c *sortColumn) prepare(row *array, k key, out *fieldPair, col int) bool {
	v := k.hinted(row, &c.hint)
	if v == nil || c.hint > math.MaxUint16 {
		return false
	}
	if c.kind == KindNull {
		c.kind = v.kind
	}
	if c.kind != v.kind {
		return false
	}
	if v.kind == KindInt {
		out.value[col] = v.n
		return true
	}
	if v.kind != KindString || len(v.str()) >= 1024 {
		return false
	}
	out.pos[col] = uint16(c.hint)
	if c.general {
		return true
	}
	n, ok := numeric(v.str(), false)
	if !ok {
		c.text = true
		c.general = c.numeric
		if len(v.str()) > 7 {
			c.long = true
		} else {
			// Big-endian bytes followed by length give exact lexical
			// order, even for zero-padded prefixes. Flip the sign bit
			// for signed comparison. Numeric and mixed columns bypass it.
			out.value[col] = int64(bits.ReverseBytes64(uint64(v.n))) ^ math.MinInt64
		}
		return true
	}
	c.numeric = true
	// Integer and floating spellings can tie, e.g. 02, 2 and 2e0. Only
	// fold an entire column if every number is exactly integral within
	// the common float64/int64 range. Preserve overflow and mixed ordering.
	const exact = 1 << 53
	x := n.n
	if n.kind == KindFloat {
		f := n.dbl()
		if f < -exact || f > exact || f != float64(int64(f)) {
			c.general = true
			return true
		}
		x = int64(f)
	}
	c.general = c.text || x < -exact || x > exact
	out.value[col] = x
	return true
}

func (c *sortColumn) compareText(src []Pair, entries []fieldPair, a, b int64, col int, reverse bool) int {
	if reverse {
		a, b = b, a
	}
	x := src[a].Value.arr().items[entries[a].pos[col]].Value.str()
	y := src[b].Value.arr().items[entries[b].pos[col]].Value.str()
	if c.general {
		return stringCompare(x, y)
	}
	return strings.Compare(x, y)
}

func (q *fieldOrder) positions(r *run, src []Pair, compare func(Pair, Pair) int, cost int64) []int64 {
	n := len(src)
	order := r.vm.sortScratch(n)
	entries := r.vm.orderBuf
	if cap(entries) < n {
		entries = make([]fieldPair, n)
		if n <= 4096 {
			r.vm.orderBuf = entries[:0]
		}
	} else {
		entries = entries[:n]
	}
	var first, second sortColumn
	for i := range src {
		if i&255 == 255 {
			r.poll()
		}
		v := src[i].Value
		if v.kind != KindArray || v.arr().mayHaveRefs() ||
			!first.prepare(v.arr(), q.first.key, &entries[i], 0) ||
			q.tie && !second.prepare(v.arr(), q.next.key, &entries[i], 1) {
			return nil
		}
		order[i] = int64(i)
		if q.first.reverse {
			entries[i].value[0] = ^entries[i].value[0]
		}
		if q.next.reverse {
			entries[i].value[1] = ^entries[i].value[1]
		}
	}
	words := first.long || first.general
	more := second.long || second.general
	warmed := false
	stableSort(order, func(a, b int64) int {
		if !warmed || r.steps < cost+4 {
			warmed = true
			return compare(src[a], src[b])
		}
		var c int
		if words {
			c = first.compareText(src, entries, a, b, 0, q.first.reverse)
		} else {
			c = cmp(entries[a].value[0], entries[b].value[0])
		}
		if c == 0 && q.tie {
			r.comparisonStep(cost + 4)
			if more {
				return second.compareText(src, entries, a, b, 1, q.next.reverse)
			}
			return cmp(entries[a].value[1], entries[b].value[1])
		}
		r.comparisonStep(cost)
		return c
	})
	return order
}
