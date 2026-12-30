package php

// A match on a literal boolean, with a bounded prefix of read-only guards.
// Follow only comparisons and short-circuit edges. The selected expression
// (including class initialization, throws and calls) always runs normally.
type predicateMatch struct {
	target bool
	arms   []predicateArm
}
type predicateArm struct {
	first, second predicate
	either        bool
	price, short  int64
	body, miss    int
}
type predicate struct {
	src, receiver, pc int
	kind              testKind
	right             opcode
	key               key
	name              string
	value             Value
}

func (*predicateMatch) label() string { return "match.guards" }

// Parse !$row['flag'], $local <op> scalar, $local <op> $this->limit
// or a strict comparison to an enum's own case. Keep all implicit numeric
// conversions and uninitialized or overloaded properties on the slow path.
func (fn *function) predicate(code []instruction, subject int, named *[128]bool) (p predicate, n int) {
	if len(code) < 3 {
		return
	}
	p.pc = len(fn.code) - len(code) + 1
	x, y, z := code[0], code[1], code[2]
	if x.op == opConst && y.op == opReadPlace && z.op == opUnary && z.aux == "!" && z.b == y.a {
		p.src = y.aux.(*place).base
		k, ok := column(code[:2], p.src, y.a)
		if !ok || !named[p.src] || len(k.s) > 128 {
			return
		}
		p.key = k
		n = 3
	} else {
		if x.op != opLoad || !named[x.b] || y.a == x.a {
			return
		}
		p.src, p.right = x.b, y.op
		n = 3
		switch y.op {
		case opConst:
			p.value = y.aux.(Value)
			if !matchKey(p.value) {
				return p, 0
			}
			if z.op == opClassConst {
				if len(code) < 4 || p.value.kind != KindString || p.value.str() != "self" || z.b != y.a || z.a == x.a || z.c != 0 {
					return p, 0
				}
				p.right, p.name, n = opClassConst, z.aux.(string), 4
				if len(p.name) > 128 || lower(p.name) == "class" {
					return p, 0
				}
			}
		case opReadPlace:
			this, ok := fn.vars["this"]
			if !ok || y.b != 0 {
				return p, 0
			}
			p.receiver = this
			p.name = thisField(y.aux.(*place), this)
			if p.name == "" || len(p.name) > 128 {
				return p, 0
			}
		default:
			return p, 0
		}
		cmp := code[n-1]
		p.kind = comparisonKind(cmp)
		if p.kind == always || cmp.b != x.a || cmp.c != code[n-2].a ||
			(p.kind == equal || p.kind == notEqual) && cmp.aux != "===" && cmp.aux != "!==" {
			return p, 0
		}
	}
	for i := range code[:n] {
		if code[i].a == subject {
			return p, 0
		}
	}
	return
}

func (fn *function) planPredicates(start int) *predicateMatch {
	code := fn.code
	x := code[start]
	if x.aux.(Value).kind != KindBool || len(code)-start < 12 || fn.size > 128 {
		return nil
	}
	var named [128]bool
	for _, v := range fn.vars {
		named[v] = true
	}
	m := predicateMatch{target: x.aux.(Value).Bool()}
	pc := start + 1
	for len(m.arms) < 8 && pc-start <= 128 {
		p, n := fn.predicate(code[pc:], x.a, &named)
		if n == 0 || len(code)-pc < n+3 {
			break
		}
		arm := predicateArm{first: p}
		i := pc + n
		reg := code[i-1].a
		if code[i].op == opUnary {
			cast, j := code[i], code[i+1]
			if cast.aux != "bool" || cast.a == x.a || cast.b != reg || j.b != cast.a || j.op != opFalse && j.op != opTrue {
				break
			}
			second, k := fn.predicate(code[i+2:], x.a, &named)
			i += 2 + k
			if k == 0 || len(code)-i < 4 || j.a != i+1 || code[i].op != opUnary || code[i].aux != "bool" || code[i].a != cast.a || code[i].b != code[i-1].a {
				break
			}
			arm.second, arm.either, arm.short = second, j.op == opTrue, int64(k+1)
			reg = cast.a
			i++
		}
		cmp, branch, next := code[i], code[i+1], code[i+2]
		if cmp.op != opBinary || cmp.aux != "===" || cmp.b != x.a || cmp.c != reg || cmp.a == x.a ||
			branch.op != opTrue || branch.b != cmp.a || branch.a != i+3 ||
			next.op != opJump || next.a <= branch.a || next.a > len(code) {
			break
		}
		arm.body, arm.miss, arm.price = branch.a, next.a, int64(i+2-pc)
		m.arms = append(m.arms, arm)
		pc = next.a
	}
	if len(m.arms) < 2 {
		return nil
	}
	return &m
}

func (p *predicate) eval(f *frame) (bool, bool) {
	x := f.slots[p.src].read()
	if p.kind == always {
		if x.kind != KindArray {
			return false, false
		}
		saved := &f.r.columns[p.pc%len(f.r.columns)]
		hint := int(*saved)
		cell := p.key.hinted(x.arr(), &hint)
		if cell == nil {
			return false, false
		}
		*saved = uint8(hint)
		v := cell.read()
		return !v.Bool(), v.kind < KindArray
	}
	y := p.value
	switch p.right {
	case opClassConst:
		if f.class == nil || f.class.enum == nil {
			return false, false
		}
		m := f.class.consts[p.name]
		state := f.r.vm.enums[f.class]
		if m == nil || !m.enumCase || state == nil || m.access != "public" {
			return false, false
		}
		y = state.cases[m.caseIndex].self
	case opReadPlace:
		v := f.slots[p.receiver].read()
		if v.kind != KindObject {
			return false, false
		}
		cell := f.fastPropertyCell(v, p.name, &f.fn.code[p.pc], p.pc)
		if cell == nil {
			o := v.obj()
			m := propertyField(o, p.name, f)
			if m == nil || m.static || !visible(m, f) {
				return false, false
			}
			cell = o.slot(m.storage)
		}
		if cell == nil || cell.kind != KindInt {
			return false, false
		}
		y = *cell
	}
	if p.kind == equal || p.kind == notEqual {
		if !matchKey(x) && x.kind != KindObject {
			return false, false
		}
		return (x == y) == (p.kind == equal), true
	}
	if x.kind != KindInt || y.kind != KindInt {
		return false, false
	}
	return p.kind.take(x.n, y.n), true
}

func (f *frame) dispatchPredicates(pc, end int) int {
	m := f.fn.plans[pc-1].(*predicateMatch)
	var cost int64
	next := pc
	for i := range m.arms {
		a := &m.arms[i]
		if a.miss > end {
			return pc
		}
		pass, ok := a.first.eval(f)
		if !ok {
			return pc
		}
		cost += a.price
		if a.short != 0 {
			if pass == a.either {
				cost -= a.short
			} else {
				pass, ok = a.second.eval(f)
				if !ok {
					return pc
				}
			}
		}
		if pass == m.target {
			next = a.body
			break
		}
		next = a.miss
		cost++
	}
	r := f.r
	if !r.beforeCheckpoint(cost) {
		return pc
	}
	r.steps -= cost
	return next
}
