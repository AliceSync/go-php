package php

import "math"

// Sum lengths of private short text expressions over a by-value foreach.
// The adjacent-call planner has already proved the intervening results
// unobservable. Check the surrounding loads, constants and final use too.
type lengthLoop struct {
	value, dst  int
	cost        int64
	left, right bool
	from, to    string
}

func (*lengthLoop) label() string { return "foreach.text-length" }

func (fn *function) planLengthLoops(uses *[256]uint8) {
	for pc := range fn.code {
		x := &fn.code[pc]
		if x.op != opNext || x.a <= pc || x.a > len(fn.code) || fn.plans[pc] != nil {
			continue
		}
		loop := fn.code[pc:x.a]
		if len(loop) != 7 && len(loop) != 10 && len(loop) != 11 {
			continue
		}
		iter := x.aux.(*iterSite)
		last := len(loop) - 1
		if iter.byRef || iter.key >= 0 || loop[1].op != opMove || loop[1].b != iter.val ||
			loop[last].op != opJump || loop[last].a != pc || loop[last-1].op != opUpdate {
			continue
		}
		update, length := loop[last-1], loop[last-2]
		site := update.aux.(*updateSite)
		if site.op != "+" || len(site.target.path) != 0 || site.target.base != update.a ||
			length.op != opCall || length.a != update.b || uses[length.a] != 2 {
			continue
		}
		q := lengthLoop{value: loop[1].a, dst: update.a, cost: int64(len(loop))}
		body := loop[2 : last-2]
		if q.value == q.dst || q.value == x.b || q.dst == x.b || q.value == iter.val || q.dst == iter.val {
			continue
		}
		if len(body) >= 5 {
			join, split := body[0], body[1]
			explode := body[len(body)-2]
			if join.op != opConst || split.op != opConst || uses[join.a] != 2 || uses[split.a] != 2 || explode.op != opCall || body[len(body)-1].op != opCall {
				continue
			}
			j, s := join.aux.(Value), split.aux.(Value)
			call := explode.aux.(*callSite)
			if j.kind != KindString || s.kind != KindString || s.Len() == 0 || s.Len() >= 1024 || j.Len() >= 1024 ||
				call.pair != pairSplitJoinLength || call.args[0].src != split.a || body[len(body)-1].aux.(*callSite).args[0].src != join.a {
				continue
			}
			q.from, q.to = s.str(), j.str()
			body = body[2 : len(body)-2]
			if body[len(body)-1].a != call.args[1].src {
				continue
			}
		}
		if body[0].op != opLoad || body[0].b != q.value || uses[body[0].a] != 2 {
			continue
		}
		if len(body) == 2 {
			if body[1].op != opCall {
				continue
			}
			c := body[1].aux.(*callSite)
			if (q.from == "" && c.pair != pairTrimLength) || (q.from != "" && c.pair != pairTrimSplit) || c.args[0].src != body[0].a {
				continue
			}
			q.left, q.right = c.name != "rtrim", c.name != "ltrim"
		}
		fn.addPlan(pc, &q)
	}
}

// Commit complete rows only. Resume on the original NEXT before a type
// conversion, checkpoint, overflow or any potentially failing allocation.
func (q *lengthLoop) run(f *frame, site *iterSite, it *Value) bool {
	a, ok := it.data.(*array)
	if !ok || it.kind != kindIterator || it.n < 0 || it.n > int64(len(a.items)) || a.mayHaveRefs() {
		return false
	}
	val, dst, r := f.slots[q.value].target(), f.slots[q.dst].target(), f.r
	if val == dst || dst.kind != KindInt {
		return false
	}
	for it.n < int64(len(a.items)) {
		budget := r.loopBudget()
		count := min(32, int64(len(a.items))-it.n, budget/q.cost)
		if count < 4 {
			return false
		}
		rows := a.items[it.n : it.n+count]
		sum := dst.n
		var used, cost, memory int64
		for i := range rows {
			v := &rows[i].Value
			if v.kind != KindString || v.Len() >= 1024 {
				break
			}
			text := v.str()
			price, steps := int64(32), q.cost
			if q.left || q.right {
				lo, hi := r.trimBounds(text, &trimWhitespace, q.left, q.right)
				price += 32
				if hi-lo != len(text) {
					price += int64(hi - lo)
				}
				text = text[lo:hi]
			}
			size := len(text)
			if q.from != "" {
				_, n, extra, charge, ok := r.splitCost(text, q.from, q.to)
				if !ok {
					break
				}
				size = n
				price += charge
				steps += extra
			}
			if sum > math.MaxInt64-int64(size) || price > r.memory-memory || steps > budget-cost {
				break
			}
			sum += int64(size)
			memory += price
			cost += steps
			used++
		}
		if used != 0 {
			dst.n = sum
			commitEach(f, site, it, val, nil, &rows[used-1], used)
			r.memory -= memory
			r.commitLoop(cost)
		}
		if used < count {
			return false
		}
	}
	return true
}
