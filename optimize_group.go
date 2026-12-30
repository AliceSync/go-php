package php

// Integer aggregation with a default, as in $a[$k] = ($a[$k] ?? 0) + $n.
// The key can be the loop value, the iterator key or a field assigned to
// a local variable. A contribution can also be a pure row expression.
type groupLoop struct {
	group                     int
	field                     key
	initial, delta            int64
	byKey, fromItem, subtract bool
	expr                      rowExpr
}

func indexedBy(p *place, reg int) bool {
	return len(p.path) == 1 && p.path[0].op == "index" && p.path[0].key == reg
}
func planGroup(body []instruction, pc, val, iterKey int, match *matchRows) (*groupLoop, int) {
	if len(body) < 10 || body[len(body)-1].op != opWrite {
		return nil, -1
	}
	last := body[len(body)-1]
	dest := last.aux.(*place)
	dst := dest.base
	if dst == val || dst == iterKey || val == iterKey {
		return nil, -1
	}
	q := groupLoop{group: -1}
	if body[2].op == opMove {
		move := body[2]
		k, ok := column(body[:2], val, move.b)
		if !ok || move.a == dst || move.a == val || move.a == iterKey {
			return nil, -1
		}
		q.group, q.field = move.a, k
		pc += 3
		body = body[3:]
	}
	if len(body) < 10 {
		return nil, -1
	}
	idx, lookup, read, bind, branch, lit, put := body[0], body[1], body[2], body[3], body[4], body[5], body[6]
	if idx.op != opLoad || lookup.op != opLoad || idx.b != lookup.b || !indexedBy(dest, idx.a) ||
		read.op != opReadPlace || read.b != 1 || bind.op != opMove || bind.b != read.a ||
		branch.op != opNotNull || branch.b != read.a || branch.a != pc+7 ||
		lit.op != opConst || put.op != opMove || put.b != lit.a || put.a != bind.a {
		return nil, -1
	}
	p := read.aux.(*place)
	if p.base != dst || !indexedBy(p, lookup.a) {
		return nil, -1
	}
	switch idx.b {
	case val:
		if q.group >= 0 {
			return nil, -1
		}
	case iterKey:
		if q.group >= 0 || iterKey < 0 {
			return nil, -1
		}
		q.byKey = true
	default:
		if idx.b != q.group {
			return nil, -1
		}
	}
	base := lit.aux.(Value)
	op := body[len(body)-2]
	if base.kind != KindInt || op.op != opAdd && op.op != opSub || op.b != bind.a || op.a != last.a {
		return nil, -1
	}
	q.initial = base.n
	q.subtract = op.op == opSub
	expr := body[7 : len(body)-2]
	if match != nil {
		if !match.planTerm(expr, op.c) {
			return nil, -1
		}
	} else if len(expr) == 1 && expr[0].a == op.c {
		switch x := expr[0]; x.op {
		case opLoad:
			if x.b != val {
				return nil, -1
			}
			q.fromItem = true
		case opConst:
			v := x.aux.(Value)
			if v.kind != KindInt {
				return nil, -1
			}
			q.delta = v.n
		default:
			return nil, -1
		}
	} else {
		q.expr = rowExpression(expr, val, op.c)
		if q.expr == nil {
			return nil, -1
		}
	}
	return &q, dst
}

func (q *groupLoop) run(f *frame, site *iterSite, it, dst, val, iterKey *Value, cost int64, match *selection) bool {
	a, ok := it.data.(*array)
	if !ok || dst.kind != KindArray {
		return false
	}
	r, out := f.r, dst.arr()
	if out.id != nil || out.shared.Load() || len(a.items)-int(it.n) < 4 {
		return false
	}
	if q.group < 0 && !q.byKey && q.expr == nil && len(out.items) == 0 && len(a.items)-int(it.n) >= 8 && a.items[it.n].Value.kind == KindInt {
		return q.dense(f, site, it, out, val, iterKey, a.items, cost)
	}
	var group *Value
	if q.group >= 0 {
		group = f.slots[q.group].target()
		if group == dst || group == val || group == iterKey || match != nil && group == match.level {
			return false
		}
	}
	hint := 0
	var hints rowHints
	if len(out.items) == 0 && r.memory >= 512 && r.vm.limits.MaxArray >= 4 {
		out.reserve(4)
	}
	width := min(int64(16), 256/cost)
	for it.n < int64(len(a.items)) {
		count := min(int64(len(a.items))-it.n, width, r.loopBudget()/cost)
		if count == 0 {
			return false
		}
		var lastGroup Value
		var lastArm int
		used, total := int64(0), int64(0)
	outer:
		for used < count {
			pair := &a.items[it.n+used]
			v := pair.Value
			var label Value
			switch {
			case group != nil:
				if v.kind != KindArray || v.arr().mayHaveRefs() {
					break outer
				}
				row := v.arr()
				field := q.field.at(row, hint)
				if field == nil {
					pos, found := row.find(q.field)
					if !found {
						break outer
					}
					hint = pos
					field = &row.items[pos].Value
				}
				label = *field
			case q.byKey:
				if v.kind >= kindRef {
					break outer
				}
				label = pair.Key
			default:
				label = v
			}
			if label.kind != KindInt && label.kind != KindString {
				break outer
			}
			k, _ := keyOf(label)
			amount, bill := q.delta, cost
			var arm int
			if match != nil {
				amount, bill, arm, ok = match.term(v, &hints)
				if !ok {
					break outer
				}
			} else if q.expr != nil {
				amount, ok = q.expr.eval(v, &hints)
				if !ok {
					break outer
				}
			} else if q.fromItem {
				if v.kind != KindInt {
					break outer
				}
				amount = v.n
			}
			j, exists := out.find(k)
			prior := q.initial
			if exists {
				cur := out.items[j].Value
				if cur.kind == KindInt {
					prior = cur.n
					bill -= 2
				} else if cur.kind != KindNull {
					break outer
				}
			} else if len(out.items) >= r.vm.limits.MaxArray || r.memory < 128 {
				break outer
			}
			z := prior + amount
			if q.subtract {
				z = prior - amount
				if (prior^amount)&(prior^z) < 0 {
					break outer
				}
			} else if (prior^z)&(amount^z) < 0 {
				break outer
			}

			// Commit only a successful iteration. Every check above is free
			// of observable writes or calls. All failure paths retry in PHP.
			if exists {
				out.items[j].Value = Int(z)
			} else {
				r.alloc(128)
				if k.text {
					out.insert(k, label, Int(z))
				} else {
					out.insert(k, Int(k.i), Int(z))
				}
			}

			if v.kind == KindArray {
				v.share()
			}
			lastGroup, lastArm = label, arm
			used++
			total += bill
		}
		if used > 0 {
			out.id = r.vm.id
			if group != nil {
				*group = lastGroup
			}
			if match != nil {
				*match.level = match.choices[lastArm]
			}
			commitEach(f, site, it, val, iterKey, &a.items[it.n+used-1], used)
			r.commitLoop(total)
		}
		if used != count {
			return false
		}
	}
	return true
}

// For a fresh accumulator and small non-negative integer keys, a
// temporary direct index avoids one lookup and one set of variable writes
// per occurrence. Keep the actual PHP array up to date, even on early
// exit, so its key order, append cursor and error state stay observable.
func (q *groupLoop) dense(f *frame, site *iterSite, it *Value, out *array, val, iterKey *Value, items []Pair, cost int64) bool {
	r := f.r
	n := min(int64(len(items))-it.n, r.loopBudget()/cost)
	if n < 8 {
		return false
	}
	capacity := min(32, n, r.memory/128, int64(r.vm.limits.MaxArray))
	out.reserve(int(capacity))
	var pos intIndex
	for n > 0 {
		count := min(n, 16)
		chunk := items[it.n : it.n+count]
		used, bill := int64(0), int64(0)
		for j := range chunk {
			v := &chunk[j].Value
			if v.kind != KindInt || uint64(v.n) >= uint64(len(pos)) {
				break
			}
			amount := q.delta
			if q.fromItem {
				amount = v.n
			}
			idx := int(pos[v.n]) - 1
			prev := q.initial
			if idx >= 0 {
				prev = out.items[idx].Value.n
			}
			z := prev + amount
			if q.subtract {
				z = prev - amount
				if (prev^amount)&(prev^z) < 0 {
					break
				}
			} else if (prev^z)&(amount^z) < 0 {
				break
			}
			if idx >= 0 {
				out.items[idx].Value.n = z
				bill -= 2
			} else {
				if len(out.items) >= r.vm.limits.MaxArray || r.memory < 128 {
					break
				}
				r.alloc(128)
				out.put(key{i: v.n}, Int(z))
				out.id = r.vm.id
				pos[v.n] = uint8(len(out.items))
			}
			bill += cost
			used++
		}
		if used > 0 {
			commitEach(f, site, it, val, iterKey, &chunk[used-1], used)
			r.commitLoop(bill)
		}
		if used != count {
			return false
		}
		n -= used
	}
	return it.n == int64(len(items))
}
