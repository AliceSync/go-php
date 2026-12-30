package php

// A chain of integer AND, OR and XOR with literal masks can be expressed
// as one AND and one XOR. Leave any following affine operations in source
// order so normal PHP overflow checks still apply.
type bitMap struct{ keep, flip int64 }

func planBits(body []instruction, src int, q *action) *bitMap {
	last := body[len(body)-1]
	if len(body) < 4 || body[0].op != opLoad || body[0].b != src {
		return nil
	}
	m := bitMap{keep: -1}
	tmp := body[0].a
	i := 1
	for ; i+1 < len(body)-1; i += 2 {
		c, op := body[i], body[i+1]
		if c.op != opConst || op.op != opBinary || op.b != tmp || op.c != c.a {
			break
		}
		mask := c.aux.(Value)
		if mask.kind != KindInt {
			return nil
		}
		switch op.aux {
		case "&":
			m.keep &= mask.n
			m.flip &= mask.n
		case "|":
			m.keep &^= mask.n
			m.flip |= mask.n
		case "^":
			m.flip ^= mask.n
		default:
			goto done
		}
		tmp = op.a
	}
done:
	if i == 1 || len(body)-i > 7 {
		return nil
	}
	var rest [8]instruction
	rest[0] = instruction{op: opLoad, a: tmp, b: src}
	n := 1 + copy(rest[1:], body[i:])
	if last.op == opAddSlot || !q.match(rest[:n], src) {
		return nil
	}
	return &m
}

// Only a straightforward multiply/add recurrence is specialized. Explicit
// float64 conversions keep the two PHP multiplications individually rounded
// even on architectures that implement fused multiply-add.
type floatLoop struct {
	left, right                     float64
	scaleLeft, scaleRight, subtract bool
}

func floatTerm(code []instruction, slot, out int) (float64, bool) {
	if len(code) == 0 || code[0].op != opLoad || code[0].b != slot {
		return 0, false
	}
	if len(code) == 1 {
		return 1, code[0].a == out
	}
	if len(code) != 3 || code[1].op != opConst || code[2].op != opMul ||
		code[2].a != out || code[2].b != code[0].a || code[2].c != code[1].a {
		return 0, false
	}
	v := code[1].aux.(Value)
	if v.kind != KindFloat {
		return 0, false
	}
	return v.dbl(), true
}
func planFloat(body []instruction, val int) *floatLoop {
	x := body[len(body)-1]
	var q floatLoop
	switch x.op {
	case opMove:
		if len(body) < 4 {
			return nil
		}
		op := body[len(body)-2]
		if (op.op != opAdd && op.op != opSub) || op.a != x.b {
			return nil
		}
		q.subtract = op.op == opSub
		terms := body[:len(body)-2]
		for _, split := range []int{1, 3} {
			if split >= len(terms) {
				continue
			}
			a, ok := floatTerm(terms[:split], x.a, op.b)
			if !ok {
				continue
			}
			b, ok := floatTerm(terms[split:], val, op.c)
			if !ok {
				continue
			}
			q.left, q.right = a, b
			q.scaleLeft, q.scaleRight = split == 3, len(terms)-split == 3
			return &q
		}
	case opUpdate:
		u := x.aux.(*updateSite)
		if (u.op != "+" && u.op != "-") || u.target.base != x.a || len(u.target.path) != 0 {
			return nil
		}
		b, ok := floatTerm(body[:len(body)-1], val, x.b)
		if ok {
			q.subtract = u.op == "-"
			q.scaleRight = len(body) == 4
			q.right = b
			return &q
		}
	}
	return nil
}
func (q *floatLoop) run(f *frame, site *iterSite, it, dst, val, key *Value, items []Pair, cost int64) bool {
	r := f.r
	n := min(int64(len(items))-it.n, r.loopBudget()/cost)
	if n < 4 || dst.kind != KindFloat {
		return false
	}
	total := dst.dbl()
	for n > 0 {
		batch := min(n, int64(32))
		chunk := items[it.n : it.n+batch]
		for i := range chunk {
			v := &chunk[i].Value
			var x float64
			switch v.kind {
			case KindFloat:
				x = v.dbl()
			case KindInt:
				x = float64(v.n)
			default:
				return false
			}
			if q.scaleLeft {
				total = float64(total * q.left)
			}
			if q.scaleRight {
				x = float64(x * q.right)
			}
			if q.subtract {
				total -= x
			} else {
				total += x
			}
		}
		*dst = Float(total)
		commitEach(f, site, it, val, key, &chunk[batch-1], batch)
		n -= batch
		r.commitLoop(batch * cost)
	}
	return it.n == int64(len(items))
}

func commitEach(f *frame, site *iterSite, it, val, key *Value, last *Pair, n int64) {
	if key != nil {
		*key = last.Key
		f.slots[site.key] = last.Key
	}
	*val = last.Value.share()
	f.slots[site.val] = *val
	it.n += n
}
