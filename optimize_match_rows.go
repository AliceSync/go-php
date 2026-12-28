package php

// A row classification followed by an integer accumulation. Only an
// integer literal or an already initialized int-backed enum can select
// the weight. No runtime classes or row positions live in the Program.
type matchRows struct {
	dispatch         *literalMatch
	field            key
	row, choice, sum int
	arms             []matchWeight
	expr             rowExpr
	op               opcode
	reverse          bool
}
type matchWeight struct {
	ref          caseRef
	weight, cost int64
}

func (*matchRows) label() string { return "foreach.match" }

const maxWeights = 12

func (fn *function) planMatchRows(start int, m *literalMatch) {
	head := start - 4
	if head < 0 || fn.code[head].op != opNext || len(m.arms) > maxWeights {
		return
	}
	code := fn.code
	next := code[head]
	site := next.aux.(*iterSite)
	if site.byRef || site.key >= 0 || code[head+1].op != opMove || code[head+1].b != site.val ||
		next.a < m.join+3 || next.a > len(code) || code[next.a-1].op != opJump || code[next.a-1].a != head {
		return
	}
	selectResult, add := code[m.join], code[next.a-2]
	if selectResult.op != opMove || selectResult.b != m.result || add.op != opUpdate && add.op != opAddSlot {
		return
	}
	q := matchRows{dispatch: m, row: code[head+1].a, choice: selectResult.a, sum: add.a}
	if q.row == q.choice || q.sum == q.row || q.sum == q.choice {
		return
	}
	var ok bool
	q.field, ok = column(code[start-2:start], q.row, m.subject)
	if !ok || len(q.field.s) > 128 {
		return
	}
	isEnum := code[m.arms[0]+1].op == opClassConst
	for i, from := range m.arms {
		end := m.join
		if i+1 < len(m.arms) {
			end = code[from-1].a
		}
		price := int64(start - head + next.a - m.join + end - from)
		if i+1 < len(m.arms) {
			end--
		} // jump after a selected arm
		w := matchWeight{cost: price}
		if isEnum {
			if end-from != 3 || !w.ref.match(code[from:end], m.result) {
				return
			}
			if len(w.ref.class) == 0 || len(w.ref.class) > 128 || len(w.ref.name) > 128 {
				return
			}
			w.ref.class = lower(w.ref.class)
		} else {
			if end-from != 2 || code[from].op != opConst || code[from+1].op != opMove ||
				code[from+1].a != m.result || code[from+1].b != code[from].a {
				return
			}
			v := code[from].aux.(Value)
			if v.kind != KindInt {
				return
			}
			w.weight = v.n
		}
		q.arms = append(q.arms, w)
	}
	body := code[m.join+1 : next.a-2]
	if add.op == opAddSlot {
		if isEnum || len(body) != 0 || add.b != q.choice {
			return
		}
	} else {
		u := add.aux.(*updateSite)
		if len(body) == 0 || u.op != "+" || u.target.base != add.a || len(u.target.path) != 0 {
			return
		}
		weight := func(x instruction) bool {
			if !isEnum {
				return x.op == opLoad && x.b == q.choice
			}
			if x.op != opReadPlace || x.b != 0 {
				return false
			}
			p := x.aux.(*place)
			return p.base == q.choice && len(p.path) == 1 && p.path[0] == (access{op: "->", name: "value", key: -1})
		}
		if len(body) == 1 {
			if !weight(body[0]) || body[0].a != add.b {
				return
			}
		} else {
			last := body[len(body)-1]
			if last.a != add.b || last.b == last.c || last.op != opAdd && last.op != opSub && last.op != opMul {
				return
			}
			q.op = last.op
			if weight(body[0]) && body[0].a == last.b {
				for _, x := range body[1 : len(body)-1] {
					if x.a == last.b {
						return
					}
				}
				q.expr = rowExpression(body[1:len(body)-1], q.row, last.c)
			} else if len(body) >= 4 && weight(body[len(body)-2]) && body[len(body)-2].a == last.c {
				q.reverse = true
				q.expr = rowExpression(body[:len(body)-2], q.row, last.b)
			}
			if q.expr == nil {
				return
			}
		}
	}
	fn.addPlan(head, &q)
}

func (q *matchRows) run(f *frame, site *iterSite, it *Value) bool {
	arr, ok := it.data.(*array)
	if !ok || arr.mayHaveRefs() || it.n > 1 || int64(len(arr.items))-it.n < 4 {
		return false
	}
	row, level, sum := f.slots[q.row].target(), f.slots[q.choice].target(), f.slots[q.sum].target()
	if row == level || row == sum || sum == level || sum.kind != KindInt {
		return false
	}
	var choices [maxWeights]Value
	var weights [maxWeights]int64
	r := f.r
	for i, a := range q.arms {
		if a.ref.class == "" {
			choices[i], weights[i] = Int(a.weight), a.weight
		} else {
			choices[i], weights[i], ok = a.ref.ready(r, f)
			if !ok {
				return false
			}
		}
	}
	var hints rowHints
	var col int
	for it.n < int64(len(arr.items)) {
		part := arr.items[it.n:min(it.n+16, int64(len(arr.items)))]
		var bill, done int64
		total, last := sum.n, 0
		for i := range part {
			v := part[i].Value
			if v.kind != KindArray || v.arr().mayHaveRefs() {
				break
			}
			subj := q.field.hinted(v.arr(), &col)
			if subj == nil || !matchKey(*subj) {
				break
			}
			b := q.dispatch.find(*subj)
			cost := q.arms[b.arm].cost + b.cost
			if cost > r.steps-bill || bill+cost > 256 {
				break
			}
			term := weights[b.arm]
			if q.expr != nil {
				x, good := q.expr.eval(v, &hints)
				if !good {
					break
				}
				if q.reverse {
					term, x = x, term
				}
				term, good = rowArithmetic(q.op, term, x)
				if !good {
					break
				}
			}
			z := total + term
			if (total^z)&(term^z) < 0 {
				break
			}
			v.share()
			total, last = z, b.arm
			bill += cost
			done++
		}
		if done == 0 {
			return false
		}
		sum.n = total
		*level = choices[last]
		commitEach(f, site, it, row, nil, &part[done-1], done)
		r.step(bill)
	}
	return true
}
