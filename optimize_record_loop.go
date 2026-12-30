package php

import "math/bits"

// Inline record bodies reuse the same guarded arithmetic as row functions.
// Only named integer slots can cross an iteration boundary. Calls, writes
// through paths, aliases between participants and backward edges other than
// "continue" all stay in the interpreter.
type recordLoop struct {
	plan         *recordPlan
	filter       *rowFilter
	val, key     int
	named, write uint32
}

func (*recordLoop) label() string { return "foreach.record" }

func (fn *function) planRecordLoop(loop []instruction, head int) *recordLoop {
	it := loop[0].aux.(*iterSite)
	if it.byRef || fn.size > recordSlots || len(loop) < 6 || len(loop) > recordLimit {
		return nil
	}
	q := recordLoop{key: -1}
	start := 1
	if it.key >= 0 {
		if loop[1].op != opMove || loop[1].b != it.key {
			return nil
		}
		q.key = loop[1].a
		start++
	}
	if loop[start].op != opMove || loop[start].b != it.val || loop[start].a == q.key {
		return nil
	}
	q.val = loop[start].a
	start++
	if loop[start].op != opConst && loop[start].op != opLoad {
		return nil
	}
	q.filter = planFilter(loop[start:], head+start, q.key, q.val)
	if q.filter != nil {
		start = q.filter.body - head
	}
	q.plan = compileRecord(loop, start, q.val, -1, head)
	if q.plan == nil {
		return nil
	}
	if q.filter != nil {
		q.plan.base-- // a row reaching the body has skipped the continue
	}
	var names uint32
	for _, slot := range fn.vars {
		names |= 1 << slot
	}
	lock := uint32(1) << loop[0].b
	if q.key >= 0 {
		lock |= 1 << q.key
	}
	for _, op := range q.plan.code {
		if (op.need|op.set|op.clear)&lock != 0 || op.clear&names != 0 {
			return nil
		}
		q.named |= (op.set | op.need) & names
		q.write |= op.set & names
	}
	if q.write == 0 {
		return nil
	}
	return &q
}

func (q *recordLoop) run(f *frame, site *iterSite, it *Value) bool {
	a, ok := it.data.(*array)
	if !ok || it.n != 0 || len(a.items) < 4 || a.mayHaveRefs() {
		return false
	}
	r, val := f.r, f.slots[q.val].target()
	var k *Value
	if q.key >= 0 {
		k = f.slots[q.key].target()
		if k == val {
			return false
		}
	}
	var in recordInputs
	var binding [recordSlots]*Value
	for mask := q.named; mask != 0; mask &= mask - 1 {
		i := bits.TrailingZeros32(mask)
		ptr := f.slots[i].target()
		if ptr == val || ptr == k {
			return false
		}
		for _, p := range binding[:i] {
			if p == ptr {
				return false
			}
		}
		binding[i] = ptr
		if ptr.kind == KindInt {
			in.regs[i] = ptr.n
			in.live |= 1 << i
		}
	}
	var hints [2]int
	cost := q.plan.maxCost
	width := min(16, 256/cost)
	for it.n < int64(len(a.items)) {
		count := min(width, int64(len(a.items))-it.n, r.loopBudget()/cost)
		if count <= 0 {
			return false
		}
		part := a.items[it.n : it.n+count]
		var bill int64
		for i := range part {
			v := part[i].Value
			if q.filter != nil {
				if v.kind != KindArray || v.arr().mayHaveRefs() {
					return false
				}
				skip, short, ok := q.filter.skip(v.arr(), &hints)
				if !ok {
					return false
				}
				bill -= short
				if skip {
					v.share()
					bill += q.filter.cost
					continue
				}
			}
			_, steps, ok := q.plan.eval(v, &in)
			if !ok {
				return false
			}
			in.live &= q.named
			v.share()
			bill += steps
		}
		// A failed guard discards just the uncommitted batch. The NEXT
		// already charged for this pass belongs to the first replayed row.
		for mask := in.live & q.write; mask != 0; mask &= mask - 1 {
			i := bits.TrailingZeros32(mask)
			*binding[i] = Int(in.regs[i])
		}
		commitEach(f, site, it, val, k, &part[count-1], count)
		r.commitLoop(bill)
	}
	return true
}
