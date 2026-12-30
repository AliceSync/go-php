package php

// Read-only projections in a generator's array foreach. The optional
// condition can use a truth test, integer comparison or strict continue guard.
// Filtering is lazy: only a compatible reduction, never Next or send, may
// ask for a fused step between two ordinary yields.
type rowYield struct {
	guard                          *rowFilter
	head, variable, iterationKey   int
	predicate, field               key
	filter, negate, byKey, byField bool
	test                           testKind
	threshold                      int64
	expr                           rowExpr
	price, miss                    int64
}

func (*rowYield) label() string { return "yield.rows" }

func planRowYield(loop []instruction, pc int) *rowYield {
	it := loop[0].aux.(*iterSite)
	last := loop[len(loop)-2]
	if it.byRef || last.op != opYield || last.c < 0 {
		return nil
	}
	p := rowYield{head: pc, iterationKey: -1, price: int64(len(loop)) + 1}
	body := loop[1 : len(loop)-2]
	if it.key >= 0 {
		if len(body) < 2 || body[0].op != opMove || body[0].b != it.key {
			return nil
		}
		p.iterationKey = body[0].a
		body = body[1:]
	}
	if len(body) < 3 || body[0].op != opMove || body[0].b != it.val || body[0].a == p.iterationKey {
		return nil
	}
	p.variable = body[0].a
	body = body[1:]
	start := pc + len(loop) - len(body) - 2
	if guard := planFilter(body, start, p.iterationKey, p.variable); guard != nil {
		p.guard = guard
		body = body[guard.body-start:]
		p.price-- // a yielded row did not execute the continue
	} else if len(body) > 3 && (body[2].op == opFalse || body[2].op == opUnary) {
		target := body[2].b
		var ok bool
		if p.predicate, ok = column(body[:2], p.variable, target); !ok {
			return nil
		}
		if body[2].op == opUnary {
			if body[2].aux != "!" || body[3].op != opFalse || body[3].b != body[2].a {
				return nil
			}
			p.negate = true
			body = body[1:]
		}
		if body[2].a != pc+len(loop)-1 {
			return nil
		}
		body = body[3:]
		p.filter = true
		p.miss = int64(len(loop) - len(body) - 1)
	}
	if p.guard == nil && !p.filter && len(body) > 5 && body[2].op == opConst && comparisonKind(body[3]) != always &&
		body[2].a != body[1].a && body[3].c == body[2].a && body[4].op == opFalse &&
		body[4].b == body[3].a && body[4].a == pc+len(loop)-1 {
		k, ok := column(body[:2], p.variable, body[3].b)
		limit := body[2].aux.(Value)
		if !ok || limit.kind != KindInt {
			return nil
		}
		p.filter, p.predicate, p.test, p.threshold = true, k, comparisonKind(body[3]), limit.n
		body = body[5:]
		p.miss = int64(len(loop) - len(body) - 1)
	}
	if last.b >= 0 {
		if len(body) < 3 {
			return nil
		}
		if body[0].op == opLoad && body[0].b == p.iterationKey && body[0].a == last.b {
			p.byKey = true
			body = body[1:]
		} else {
			var ok bool
			p.field, ok = column(body[:2], p.variable, last.b)
			if !ok {
				return nil
			}
			p.byField = true
			body = body[2:]
		}
		for _, x := range body {
			if x.a == last.b {
				return nil
			}
		}
	}
	p.expr = rowExpression(body, p.variable, last.c)
	if p.expr == nil {
		return nil
	}
	return &p
}

func (y *rowYield) reduce(f *frame, q *eachLoop, it *Value, g *generator, dst, val, key *Value) {
	r, gf := f.r, &g.frame
	if q.enumValue || g.closing || g.delegating() || len(g.handlers) != 0 || r.depth >= r.vm.limits.MaxDepth {
		return
	}
	head, send := gf.fn.code[y.head], gf.fn.code[g.pc-1]
	source := &gf.slots[head.b]
	items, ok := source.data.(*array)
	if !ok || source.kind != kindIterator || items.mayHaveRefs() || g.recv != send.a {
		return
	}
	producer := head.aux.(*iterSite)
	item := &gf.slots[y.variable]
	if item.kind == kindRef {
		return
	}
	var ik *Value
	if y.iterationKey >= 0 {
		ik = &gf.slots[y.iterationKey]
		if ik.kind == kindRef {
			return
		}
	}
	var counter *Value
	if q.stream != nil && q.stream.counter.slot >= 0 {
		counter = f.slots[q.stream.counter.slot].target()
		if counter == dst || counter == key || counter == val || counter.kind != KindInt {
			return
		}
	}
	var t transform
	if q.choose == nil && q.stream == nil {
		t, ok = q.expr.bind(f.slots, dst, val, key)
		if !ok {
			return
		}
	}
	var hints rowHints
	var guardHints [2]int
	var predicate, field int
	poll := r.mustPoll()
	// Look ahead only inside a small batch. A rejected tail or an unsafe
	// operation stays on the original resume path. Each commit ends on an
	// actual yield so the VM can stop at any subsequent instruction.
	for source.n < int64(len(items.items)) {
		count := min(int64(16), int64(len(items.items))-source.n)
		part := items.items[source.n : source.n+count]
		available := r.loopBudget()
		var committed, emitted, missed, bill int64
		var lastKey, lastValue Value
		sum, last := dst.n, g.last
		var left int64
		if counter != nil {
			left = counter.n
		}
		share := false
		for j := range part {
			if q.stream != nil && q.stream.before.kind != always && q.stream.before.kind.take(sum, q.stream.before.bound) {
				break
			}
			pair := &part[j]
			v := pair.Value
			if v.kind != KindArray || v.arr().mayHaveRefs() {
				break
			}
			row := v.arr()
			share = share || !row.shared.Load()
			var short int64
			if y.guard != nil {
				var skip, good bool
				skip, short, good = y.guard.skip(row, &guardHints)
				if !good {
					break
				}
				if skip {
					missed += y.guard.cost - short
					continue
				}
			} else if y.filter {
				x := y.predicate.hinted(row, &predicate)
				if x == nil || x.kind >= KindArray {
					break
				}
				if y.test != always && x.kind != KindInt {
					break
				}
				if y.test != always && !y.test.take(x.n, y.threshold) || y.test == always && x.Bool() == y.negate {
					missed += y.miss
					continue
				}
			}
			k := Int(last + 1)
			if y.byKey {
				k = pair.Key
			} else if y.byField {
				x := y.field.hinted(row, &field)
				if x == nil || x.kind != KindInt && x.kind != KindString {
					break
				}
				k = *x
			}
			x, ok := y.expr.eval(v, &hints)
			if !ok {
				break
			}
			amount, cost := x, q.cost
			if q.stream != nil {
				if counter != nil {
					if q.stream.spend {
						if q.stream.counter.kind.take(x, left) {
							break
						}
						if _, ok := rowArithmetic(opSub, left, x); !ok {
							break
						}
					} else if left == -1<<63 || q.stream.counter.kind.take(left-1, q.stream.counter.bound) {
						break
					}
				}
				if q.stream.op != 0 {
					if k.kind != KindInt {
						break
					}
					l, h := x, k.n
					if q.stream.keyFirst {
						l, h = h, l
					}
					amount, ok = rowArithmetic(q.stream.op, l, h)
					if !ok {
						break
					}
				}
			} else if q.choose != nil {
				amount, cost, ok = q.choose.term(k, x)
				if !ok {
					break
				}
			} else {
				if !t.safeAt(x) {
					break
				}
				amount = t.eval(x)
			}
			cost += y.price - short + missed
			z := sum + amount
			if cost > available-bill || poll && bill+cost > 256 || (sum^z)&(amount^z) < 0 {
				break
			}
			sum = z
			if counter != nil {
				if q.stream.spend {
					left -= x
				} else {
					left--
				}
			}
			if send.b < 0 || k.kind == KindInt && k.n > last {
				last = k.n
			}
			lastKey, lastValue = k, Int(x)
			committed = int64(j + 1)
			emitted++
			bill += cost
			missed = 0
		}
		if emitted == 0 {
			return
		}
		if share {
			// Mark exactly the rows an ordinary producer would have read,
			// including misses before the last committed yield.
			for i := int64(0); i < committed; i++ {
				part[i].Value.share()
			}
		}
		if counter != nil {
			counter.n = left
		}
		commitEach(gf, producer, source, item, ik, &part[committed-1], committed)
		gf.slots[send.a] = Null()
		if send.b >= 0 {
			gf.slots[send.b] = lastKey
		}
		gf.slots[send.c] = lastValue
		g.key, g.value, g.last = lastKey, lastValue, last
		g.yielded += int(emitted)
		it.n += emitted
		dst.n = sum
		*val = g.value
		if key != nil {
			*key = g.key
		}
		r.peak = max(r.peak, r.depth+1)
		r.commitLoop(bill)
	}
}

// A scalar addition from a keyed generator, optionally for a prefix only.
// A stopping row is never consumed here. The interpreter must execute the
// actual break, leaving the generator suspended on that exact yield.
type streamSum struct {
	op       opcode
	keyFirst bool
	before   intTest
	counter  intTest
	spend    bool
}

func planStreamSum(body []instruction, pc, end int, q *eachLoop) *streamSum {
	plan := streamSum{counter: intTest{slot: -1}}
	if len(body) >= 6 {
		if guard, n, target := parseGuard(body, pc); n > 0 && guard.second.kind == always &&
			n < len(body) && target == pc+n+1 && body[n].op == opJump && body[n].a == end {
			plan.before = guard.first
			body = body[n+1:]
			q.cost--
		}
	}
	// A consumer can stop before a value exceeds its remaining capacity.
	// The stop and debit must refer to the same local, with no extra writes.
	if (len(body) == 8 || len(body) == 11) && plan.before.kind == always {
		a, b, cmp, j, stop := body[0], body[1], body[2], body[3], body[4]
		load, debit := body[len(body)-2], body[len(body)-1]
		if a.op == opLoad && b.op == opLoad && a.b == q.val && a.a != b.a &&
			comparisonKind(cmp) != always && cmp.b == a.a && cmp.c == b.a &&
			j.op == opFalse && j.b == cmp.a && j.a == pc+5 && stop.op == opJump && stop.a == end &&
			load.op == opLoad && load.b == q.val && debit.op == opUpdate && debit.a == b.b && debit.b == load.a {
			u := debit.aux.(*updateSite)
			if len(u.target.path) != 0 || u.target.base != b.b || u.op != "-" {
				return nil
			}
			plan.counter = intTest{slot: b.b, kind: comparisonKind(cmp)}
			plan.spend = true
			body = body[5 : len(body)-2]
			q.cost--
		}
	}
	if len(body) >= 6 {
		tail := body[len(body)-5:]
		if tail[0].op == opInc && tail[0].b == -1 && tail[0].c == 0 && tail[1].op == opConst &&
			tail[0].a != tail[1].a && comparisonKind(tail[2]) != always && tail[2].b == tail[0].a &&
			tail[2].c == tail[1].a && tail[3].op == opFalse && tail[3].b == tail[2].a &&
			tail[3].a == end-1 && tail[4].op == opJump && tail[4].a == end {
			target := tail[0].aux.(*place)
			bound := tail[1].aux.(Value)
			if len(target.path) != 0 || bound.kind != KindInt {
				return nil
			}
			plan.counter = intTest{target.base, comparisonKind(tail[2]), bound.n}
			body = body[:len(body)-5]
			q.cost--
		}
	}
	switch len(body) {
	case 1:
		if body[0].op != opAddSlot || body[0].b != q.val || plan.before.kind == always && plan.counter.slot < 0 {
			return nil
		}
	case 4:
		l, h, op, x := body[0], body[1], body[2], body[3]
		if l.op != opLoad || h.op != opLoad || l.a == h.a || op.b != l.a || op.c != h.a ||
			op.op != opAdd && op.op != opSub && op.op != opMul || x.op != opUpdate || x.b != op.a {
			return nil
		}
		u := x.aux.(*updateSite)
		if u.op != "+" || u.target.base != x.a || len(u.target.path) != 0 || q.key < 0 {
			return nil
		}
		plan.keyFirst = l.b == q.key && h.b == q.val
		if !plan.keyFirst && !(l.b == q.val && h.b == q.key) {
			return nil
		}
		plan.op = op.op
	default:
		return nil
	}
	q.dst = body[len(body)-1].a
	if q.dst == q.val || q.dst == q.key || q.val == q.key ||
		plan.before.kind != always && plan.before.slot != q.dst ||
		plan.counter.slot >= 0 && (plan.counter.slot == q.dst || plan.counter.slot == q.key || plan.counter.slot == q.val) {
		return nil
	}
	return &plan
}
