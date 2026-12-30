package php

// Integer reductions with a ternary inside +=. The test reads either the
// value or its key. Each arm may transform the value with literal operands.
// Keep the skipped jump and expressions in the per-arm instruction bill.
type selectedSum struct {
	test            decisionArm
	onKey           bool
	yes, no         transform
	yesCost, noCost int64
	yesPhases       uint64
}

func literalTransform(code []instruction, src, dst int) (transform, bool) {
	var e linearExpr
	if !e.match(code, src, dst) || e.bias.slot >= 0 || e.scale.slot >= 0 || e.mod.slot >= 0 {
		return transform{}, false
	}
	return e.bind(nil)
}

func planSelect(body []instruction, pc int, q *eachLoop) *selectedSum {
	tail := len(body) - 1
	if tail < 7 || body[tail].op != opUpdate {
		return nil
	}
	last := body[tail]
	u := last.aux.(*updateSite)
	if u.op != "+" || u.target.base != q.dst || len(u.target.path) > 0 {
		return nil
	}
	var p selectedSum
	size, other, extra := p.test.condition(body, q.val)
	if size == 0 && q.key >= 0 {
		p.test = decisionArm{}
		size, other, extra = p.test.condition(body, q.key)
		p.onKey = true
	}
	cut := other - pc
	if size == 0 || cut < size+3 || cut > tail-2 {
		return nil
	}
	left, jump, right := body[cut-2], body[cut-1], body[tail-1]
	if left.op != opMove || right.op != opMove || left.a != last.b || right.a != last.b || jump.op != opJump || jump.a != pc+tail {
		return nil
	}
	var ok bool
	if p.yes, ok = literalTransform(body[size:cut-2], q.val, left.b); !ok {
		return nil
	}
	if p.no, ok = literalTransform(body[cut:tail-1], q.val, right.b); !ok {
		return nil
	}
	p.yesCost = q.cost + int64(extra-(tail-cut))
	p.noCost = q.cost + int64(extra-(cut-size))
	// In a packed list the predicate on a small positive remainder
	// repeats. Cache its truth values, never the inputs or the sums.
	if m := p.test.modulo; p.onKey && m > 0 && m <= 64 {
		for i := range m {
			if p.test.matches(i) {
				p.yesPhases |= uint64(1) << i
			}
		}
	}
	return &p
}

func (p *selectedSum) term(k Value, v int64) (int64, int64, bool) {
	x := v
	if p.onKey {
		if k.kind != KindInt {
			return 0, 0, false
		}
		x = k.n
	}
	return p.amount(v, p.test.matches(x))
}

func (p *selectedSum) amount(x int64, yes bool) (int64, int64, bool) {
	t, cost := &p.no, p.noCost
	if yes {
		t, cost = &p.yes, p.yesCost
	}
	if !t.safeAt(x) {
		return 0, 0, false
	}
	return t.eval(x), cost, true
}

// A packed list supplies consecutive keys. A short cycle selects
// an affine transform. All products plus their biases fit in int64
// when the operands fit in int32. Check each addition to the running
// sum separately. No intermediate result is visible on a miss.
func (p *selectedSum) periodic(items []Pair, phase, sum int64) (int64, int64, int64, bool) {
	bill := int64(0)
	for i := range items {
		v := &items[i].Value
		if v.kind != KindInt {
			return 0, 0, 0, false
		}
		t, cost := &p.no, p.noCost
		if p.yesPhases>>uint(phase)&1 != 0 {
			t, cost = &p.yes, p.yesCost
		}
		if int64(int32(v.n)) != v.n && !t.checkedAt(v.n) {
			return 0, 0, 0, false
		}
		x := v.n*t.scale + t.bias
		z := sum + x
		if (sum^z)&(x^z) < 0 {
			return 0, 0, 0, false
		}
		sum, bill = z, bill+cost
		phase++
		if phase == p.test.modulo {
			phase = 0
		}
	}
	return phase, sum, bill, true
}

func (p *selectedSum) run(f *frame, site *iterSite, it, dst, val, key *Value, a *array) bool {
	r := f.r
	price := max(p.yesCost, p.noCost)
	n := min(int64(len(a.items))-it.n, r.loopBudget()/price)
	if n < 4 {
		return false
	}
	width := min(int64(16), 256/price)
	// In a packed array each key is exactly the iteration position.
	// Advance that position's remainder once per entry, starting at the
	// real cursor even if the ordinary path consumed an earlier item.
	test := p.test
	var phase, period int64
	if p.onKey && test.modulo > 0 && a.packed() {
		period, test.modulo = test.modulo, 0
		phase = it.n % period
	}
	simple := period > 0 && period <= 64 && p.yes.small && p.no.small && p.yes.mod == 0 && p.no.mod == 0
	for n > 0 {
		count := min(n, width)
		chunk := a.items[it.n : it.n+count]
		sum, bill := dst.n, int64(0)
		if simple {
			var ready bool
			phase, sum, bill, ready = p.periodic(chunk, phase, sum)
			if !ready {
				return false
			}
		} else {
			for i := range chunk {
				item := &chunk[i]
				if item.Value.kind != KindInt {
					return false
				}
				probe := item.Value.n
				if period != 0 {
					probe = phase
					phase++
					if phase == period {
						phase = 0
					}
				} else if p.onKey {
					if item.Key.kind != KindInt {
						return false
					}
					probe = item.Key.n
				}
				x, cost, ok := p.amount(item.Value.n, test.matches(probe))
				z := sum + x
				if !ok || (sum^z)&(x^z) < 0 {
					return false
				}
				sum, bill = z, bill+cost
			}
		}
		dst.n = sum
		commitEach(f, site, it, val, key, &chunk[count-1], count)
		r.commitLoop(bill)
		n -= count
	}
	return it.n == int64(len(a.items))
}
