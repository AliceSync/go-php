package php

// A row is an ordered PHP array. A short-lived column hint for the current
// batch saves a hash lookup only when the actual key at that index still
// matches. Missing keys, references and conversions take the ordinary path.
type rowReduction struct {
	predicate, left, right key
	filter                 bool
	op                     opcode
	skip                   int64
}

func column(code []instruction, base, out int) (key, bool) {
	if len(code) != 2 || code[0].op != opConst || code[1].op != opReadPlace || code[1].b != 0 || code[1].a != out {
		return key{}, false
	}
	p := code[1].aux.(*place)
	if p.base != base || len(p.path) != 1 || p.path[0].op != "index" || p.path[0].key != code[0].a {
		return key{}, false
	}
	v := code[0].aux.(Value)
	if v.kind != KindString && v.kind != KindInt {
		return key{}, false
	}
	return keyOf(v)
}
func planRows(body []instruction, val, end int) *rowReduction {
	if len(body) < 3 {
		return nil
	}
	last := body[len(body)-1]
	if last.op != opUpdate {
		return nil
	}
	u := last.aux.(*updateSite)
	if u.op != "+" || u.target.base != last.a || len(u.target.path) != 0 {
		return nil
	}
	var q rowReduction
	var ok bool
	if body[2].op == opFalse && body[2].a == end {
		q.predicate, ok = column(body[:2], val, body[2].b)
		if !ok {
			return nil
		}
		q.filter = true
		body = body[3:]
		q.skip = int64(len(body))
	}
	switch len(body) {
	case 3:
		q.left, ok = column(body[:2], val, last.b)
	case 6:
		op := body[4]
		if (op.op != opAdd && op.op != opMul && op.op != opSub) || op.a != last.b {
			return nil
		}
		q.op = op.op
		q.left, ok = column(body[:2], val, op.b)
		if !ok {
			return nil
		}
		q.right, ok = column(body[2:4], val, op.c)
	default:
		// A matched predicate says nothing about the expression after it.
		return nil
	}
	if !ok {
		return nil
	}
	return &q
}
func (k key) at(a *array, index int) *Value {
	if uint(index) >= uint(len(a.items)) {
		return nil
	}
	p := &a.items[index]
	if k.text {
		if p.Key.kind != KindString || p.Key.str() != k.s {
			return nil
		}
	} else if p.Key.kind != KindInt || p.Key.n != k.i {
		return nil
	}
	return &p.Value
}
func (q *rowReduction) run(f *frame, site *iterSite, it, dst, val, key *Value, items []Pair, cost int64) bool {
	r := f.r
	n := min(int64(len(items))-it.n, r.steps/cost)
	if n < 4 || items[it.n].Value.kind != KindArray {
		return false
	}
	sample := items[it.n].Value.arr()
	left, ok := sample.find(q.left)
	if !ok {
		return false
	}
	right, flag := 0, 0
	if q.filter {
		flag, ok = sample.find(q.predicate)
		if !ok {
			return false
		}
	}
	if q.op != 0 {
		right, ok = sample.find(q.right)
		if !ok {
			return false
		}
	}
	for n > 0 {
		batch := min(n, int64(32))
		chunk := items[it.n : it.n+batch]
		sum, charge := dst.n, batch*cost
		for i := range chunk {
			v := chunk[i].Value
			if v.kind != KindArray {
				return false
			}
			row := v.share().arr()
			if row.mayHaveRefs() {
				return false
			}
			if q.filter {
				flagValue := q.predicate.at(row, flag)
				if flagValue == nil || flagValue.kind >= KindArray {
					return false
				}
				if !flagValue.Bool() {
					charge -= q.skip
					continue
				}
			}
			a := q.left.at(row, left)
			if a == nil || a.kind != KindInt {
				return false
			}
			x := a.n
			if q.op != 0 {
				b := q.right.at(row, right)
				if b == nil || b.kind != KindInt {
					return false
				}
				var z int64
				switch q.op {
				case opMul:
					z = x * b.n
					if (x != int64(int32(x)) || b.n != int64(int32(b.n))) && mulInt(x, b.n).kind != KindInt {
						return false
					}
				case opAdd:
					z = x + b.n
					if (x^z)&(b.n^z) < 0 {
						return false
					}
				case opSub:
					z = x - b.n
					if (x^b.n)&(x^z) < 0 {
						return false
					}
				}
				x = z
			}
			z := sum + x
			if (sum^z)&(x^z) < 0 {
				return false
			}
			sum = z
		}
		dst.n = sum
		commitEach(f, site, it, val, key, &chunk[batch-1], batch)
		r.step(charge)
		n -= batch
	}
	return it.n == int64(len(items))
}
