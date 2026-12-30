package php

import "math"

// A bounded chain of integer predicates feeding a single accumulator. Cost
// is precomputed for every edge, including jumps over following else arms.
type decision struct {
	arms          []decisionArm
	miss, maxCost int64
}
type testKind uint8

const (
	always testKind = iota
	equal
	notEqual
	less
	atMost
	greater
	atLeast
)

type decisionArm struct {
	kind               testKind
	modulo, threshold  int64
	amount             int64
	fromItem, subtract bool
	cost               int64
}

// Recognize a condition ending at the first false branch. No coercion,
// reordered arithmetic, or speculative calls. Values other than integers
// cause the executor to resume with ordinary PHP comparison semantics.
func (a *decisionArm) condition(code []instruction, src int) (length, target, extra int) {
	x := code[0]
	if x.op == opBranchLT || x.op == opBranchLE {
		if x.b != src || x.c != -1 {
			return
		}
		a.kind = less
		if x.op == opBranchLE {
			a.kind = atMost
		}
		a.threshold = x.aux.(int64)
		return 1, x.a, 3
	}
	if x.op != opLoad || x.b != src {
		return
	}
	tmp := x.a
	i := 1
	if len(code) >= 4 && code[i].op == opConst && code[i+1].op == opBinary && code[i+1].aux == "%" {
		div := code[i].aux.(Value)
		op := code[i+1]
		if div.kind != KindInt || div.n == 0 || op.b != tmp || op.c != code[i].a {
			return
		}
		a.modulo = div.n
		tmp = op.a
		i += 2
	}
	if i >= len(code) {
		return
	}
	if code[i].op == opFalse {
		a.kind = notEqual
	} else {
		if len(code) < i+3 || code[i].op != opConst {
			return
		}
		v := code[i].aux.(Value)
		b := code[i+1]
		if v.kind != KindInt || b.b != tmp || b.c != code[i].a || (b.op != opBinary && b.op != opLT && b.op != opLE) {
			return
		}
		switch b.aux.(string) {
		case "==", "===":
			a.kind = equal
		case "!=", "!==", "<>":
			a.kind = notEqual
		case "<":
			a.kind = less
		case "<=":
			a.kind = atMost
		case ">":
			a.kind = greater
		case ">=":
			a.kind = atLeast
		default:
			return
		}
		a.threshold = v.n
		tmp = b.a
		i += 2
	}
	if code[i].op != opFalse || code[i].b != tmp {
		return
	}
	return i + 1, code[i].a, 0
}

func (a *decisionArm) effect(code []instruction, src int) int {
	switch len(code) {
	case 1:
		x := code[0]
		switch x.op {
		case opIncSlot:
			a.amount = int64(x.b)
			return x.a
		case opAddSlot:
			if x.b == src {
				a.fromItem = true
				return x.a
			}
		}
	case 2:
		from, x := code[0], code[1]
		if x.op != opUpdate || x.b != from.a {
			return -1
		}
		u := x.aux.(*updateSite)
		if len(u.target.path) != 0 || x.a != u.target.base || (u.op != "+" && u.op != "-") {
			return -1
		}
		a.subtract = u.op == "-"
		switch from.op {
		case opConst:
			v := from.aux.(Value)
			if v.kind != KindInt {
				return -1
			}
			a.amount = v.n
		case opLoad:
			if from.b != src {
				return -1
			}
			a.fromItem = true
		default:
			return -1
		}
		return x.a
	}
	return -1
}
func planDecision(body []instruction, pc, src, baseCost int) (*decision, int) {
	if len(body) < 2 {
		return nil, -1
	}
	var d decision
	dst := -1
	end := pc + len(body)
	prior := int64(baseCost)
	for len(body) > 0 {
		var arm decisionArm
		size, target, extra := arm.condition(body, src)
		if size == 0 {
			if len(d.arms) == 0 {
				return nil, -1
			}
			target = end // an unconditional else
		}
		next := target - pc
		if next <= size || next > len(body) {
			return nil, -1
		}
		effect := body[size:next]
		if target != end {
			j := effect[len(effect)-1]
			if j.op != opJump || j.a != end {
				return nil, -1
			}
			effect = effect[:len(effect)-1]
		}
		reg := arm.effect(effect, src)
		if reg < 0 || dst >= 0 && reg != dst {
			return nil, -1
		}
		dst = reg
		prior += int64(size + extra)
		arm.cost = prior + int64(next-size)
		d.maxCost = max(d.maxCost, arm.cost)
		d.arms = append(d.arms, arm)
		body = body[next:]
		pc = target
	}
	d.miss = prior
	d.maxCost = max(d.maxCost, prior)
	return &d, dst
}
func (a *decisionArm) matches(x int64) bool {
	if a.modulo != 0 {
		x %= a.modulo
	}
	switch a.kind {
	case equal:
		return x == a.threshold
	case notEqual:
		return x != a.threshold
	case less:
		return x < a.threshold
	case atMost:
		return x <= a.threshold
	case greater:
		return x > a.threshold
	case atLeast:
		return x >= a.threshold
	}
	return true
}

func (d *decision) run(f *frame, site *iterSite, it, dst, val, key *Value, items []Pair) bool {
	r := f.r
	n := min(int64(len(items))-it.n, r.loopBudget()/d.maxCost)
	if n < 4 {
		return false
	}
	for n > 0 {
		batch := min(n, int64(32))
		chunk := items[it.n : it.n+batch]
		charge, sum := int64(0), dst.n
		for i := range chunk {
			v := &chunk[i].Value
			if v.kind != KindInt {
				return false
			}
			bill := d.miss
			for j := range d.arms {
				a := &d.arms[j]
				if !a.matches(v.n) {
					continue
				}
				bill = a.cost
				x := a.amount
				if a.fromItem {
					x = v.n
				}
				if a.subtract {
					if x == math.MinInt64 {
						return false
					}
					x = -x
				}
				z := sum + x
				if (sum^z)&(x^z) < 0 {
					return false
				}
				sum = z
				break
			}
			charge += bill
		}
		dst.n = sum
		last := &chunk[batch-1]
		if key != nil {
			*key = last.Key
			f.slots[site.key] = last.Key
		}
		*val = last.Value
		f.slots[site.val] = last.Value
		it.n += batch
		n -= batch
		r.commitLoop(charge)
	}
	return it.n == int64(len(items))
}
