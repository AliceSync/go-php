package php

// A row classification followed by an integer accumulation. Only an
// integer literal or an already initialized int-backed enum can select
// the weight. No runtime classes or row positions live in the Program.
type matchRows struct {
	dispatch         *literalMatch
	group            *groupLoop
	maxCost          int64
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

func (q *matchRows) label() string {
	if q.group != nil {
		return "foreach.match.group"
	}
	return "foreach.match"
}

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
	if selectResult.op != opMove || selectResult.b != m.result || add.op != opUpdate && add.op != opAddSlot && add.op != opWrite {
		return
	}
	q := matchRows{dispatch: m, row: code[head+1].a, choice: selectResult.a, sum: add.a}
	if q.row == q.choice || add.op != opWrite && (q.sum == q.row || q.sum == q.choice) {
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
			// A negative integer literal is CONST followed by unary minus.
			if (end-from != 2 && end-from != 3) || code[from].op != opConst ||
				code[end-1].op != opMove || code[end-1].a != m.result || code[end-1].b != code[end-2].a {
				return
			}
			v := code[from].aux.(Value)
			if v.kind != KindInt {
				return
			}
			w.weight = v.n
			if end-from == 3 {
				minus := code[from+1]
				if minus.op != opUnary || minus.aux != "-" || minus.b != code[from].a || v.n == -1<<63 {
					return
				}
				w.weight = -v.n
			}
		}
		q.arms = append(q.arms, w)
	}
	body := code[m.join+1 : next.a-2]
	switch add.op {
	case opAddSlot:
		if isEnum || len(body) != 0 || add.b != q.choice {
			return
		}
	case opWrite:
		// A grouped update may skip both a match arm and the null
		// default. Bound the batch with the longest possible path.
		q.maxCost = int64(next.a - head)
		if q.maxCost > 256 {
			return
		}
		q.group, q.sum = planGroup(code[m.join+1:next.a-1], m.join+1, q.row, -1, &q)
		if q.group == nil || q.group.group < 0 || q.group.group == q.choice || q.sum == q.choice {
			return
		}
	default:
		u := add.aux.(*updateSite)
		if u.op != "+" || u.target.base != add.a || len(u.target.path) != 0 ||
			!q.planTerm(body, add.b) {
			return
		}
	}
	fn.addPlan(head, &q)
}

func (q *matchRows) planTerm(body []instruction, out int) bool {
	if len(body) == 0 {
		return false
	}
	isEnum := q.arms[0].ref.class != ""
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
		if !weight(body[0]) || body[0].a != out {
			return false
		}
	} else {
		last := body[len(body)-1]
		if last.a != out || last.b == last.c || last.op != opAdd && last.op != opSub && last.op != opMul {
			return false
		}
		q.op = last.op
		if weight(body[0]) && body[0].a == last.b {
			for _, x := range body[1 : len(body)-1] {
				if x.a == last.b {
					return false
				}
			}
			q.expr = rowExpression(body[1:len(body)-1], q.row, last.c)
		} else if len(body) >= 4 && weight(body[len(body)-2]) && body[len(body)-2].a == last.c {
			q.reverse = true
			q.expr = rowExpression(body[:len(body)-2], q.row, last.b)
		}
		if q.expr == nil {
			return false
		}
	}
	return true
}

// A selection is private to one traversal. Instance pointers from an enum
// and hints about column order must never be published in the plan.
type selection struct {
	plan    *matchRows
	level   *Value
	choices [maxWeights]Value
	weights [maxWeights]int64
	col     int
}

func (s *selection) term(v Value, hints *rowHints) (amount, cost int64, arm int, ok bool) {
	q := s.plan
	if v.kind != KindArray || v.arr().mayHaveRefs() {
		return
	}
	subj := q.field.hinted(v.arr(), &s.col)
	if subj == nil || !matchKey(*subj) {
		return
	}
	b := q.dispatch.find(*subj)
	amount = s.weights[b.arm]
	if q.expr != nil {
		x, good := q.expr.eval(v, hints)
		if !good {
			return
		}
		if q.reverse {
			amount, x = x, amount
		}
		amount, good = rowArithmetic(q.op, amount, x)
		if !good {
			return
		}
	}
	return amount, q.arms[b.arm].cost + b.cost, b.arm, true
}

func (q *matchRows) run(f *frame, site *iterSite, it *Value) bool {
	arr, ok := it.data.(*array)
	if !ok || arr.mayHaveRefs() || it.n > 1 || int64(len(arr.items))-it.n < 4 {
		return false
	}
	row, level, sum := f.slots[q.row].target(), f.slots[q.choice].target(), f.slots[q.sum].target()
	if row == level || row == sum || sum == level || q.group == nil && sum.kind != KindInt {
		return false
	}
	selected := selection{plan: q, level: level}
	r := f.r
	for i, a := range q.arms {
		if a.ref.class == "" {
			selected.choices[i], selected.weights[i] = Int(a.weight), a.weight
		} else {
			selected.choices[i], selected.weights[i], ok = a.ref.ready(r, f)
			if !ok {
				return false
			}
		}
	}
	if q.group != nil {
		return q.group.run(f, site, it, sum, row, nil, q.maxCost, &selected)
	}
	var hints rowHints
	for it.n < int64(len(arr.items)) {
		part := arr.items[it.n:min(it.n+16, int64(len(arr.items)))]
		available := r.loopBudget()
		var bill, done int64
		total, last := sum.n, 0
		for i := range part {
			v := part[i].Value
			term, cost, arm, good := selected.term(v, &hints)
			if !good || cost > available-bill || bill+cost > 256 {
				break
			}
			z := total + term
			if (total^z)&(term^z) < 0 {
				break
			}
			v.share()
			total, last = z, arm
			bill += cost
			done++
		}
		if done == 0 {
			return false
		}
		sum.n = total
		*level = selected.choices[last]
		commitEach(f, site, it, row, nil, &part[done-1], done)
		r.commitLoop(bill)
	}
	return true
}
