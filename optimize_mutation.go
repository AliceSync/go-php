package php

// intMutation describes an in-place arithmetic operation on a declared
// integer field, followed by zero, one or two conditional assignments to
// that field. The return value must read exactly the field we just wrote.
// It is stateful and must never be memoized.
type intMutation struct {
	name   string
	op     opcode
	checks []mutationCheck
	cost   int64
}
type mutationCheck struct {
	kind                   testKind
	threshold, replacement int64
}

func thisField(p *place, this int) string {
	if p.base != this || len(p.path) != 1 {
		return ""
	}
	a := p.path[0]
	if a.op != "->" || a.key != -1 || a.name == "" || a.name[0] == 0 {
		return ""
	}
	return a.name
}

func (fn *function) planMutation() *intMutation {
	if len(fn.params) != 1 || fn.generator || len(fn.captures) != 0 || fn.ret != "" && lower(fn.ret) != "int" {
		return nil
	}
	this, ok := fn.vars["this"]
	p := fn.params[0]
	if !ok || p.slot == this || p.ref || p.optional || p.variadic || (p.typ != "" && lower(p.typ) != "int") {
		return nil
	}
	code := fn.code
	if p.typ != "" {
		if len(code) == 0 || code[0].op != opCheck || code[0].a != p.slot || code[0].b != 0 || code[0].aux != p.typ {
			return nil
		}
		code = code[1:]
	}
	n := len(code)
	if (n != 4 && n != 10 && n != 16) || code[0].op != opLoad || code[0].b != p.slot ||
		code[1].op != opUpdate || code[1].b != code[0].a {
		return nil
	}
	site := code[1].aux.(*updateSite)
	q := intMutation{name: thisField(site.target, this), cost: int64(len(fn.code) + 1)}
	switch site.op {
	case "+":
		q.op = opAdd
	case "-":
		q.op = opSub
	case "*":
		q.op = opMul
	default:
		return nil
	}
	read, ret := code[n-2], code[n-1]
	if q.name == "" || read.op != opReadPlace || read.b != 0 || thisField(read.aux.(*place), this) != q.name ||
		ret.op != opReturn || ret.a != read.a {
		return nil
	}
	for i := 2; i < n-2; i += 6 {
		a, b, c, j, value, set := code[i], code[i+1], code[i+2], code[i+3], code[i+4], code[i+5]
		if a.op != opReadPlace || a.b != 0 || thisField(a.aux.(*place), this) != q.name ||
			b.op != opConst || b.aux.(Value).kind != KindInt || a.a == b.a ||
			c.b != a.a || c.c != b.a || j.op != opFalse || j.b != c.a || j.a != len(fn.code)-n+i+6 ||
			value.op != opConst || value.aux.(Value).kind != KindInt || set.op != opWrite ||
			set.a != value.a || thisField(set.aux.(*place), this) != q.name {
			return nil
		}
		kind := comparisonKind(c)
		if kind == always {
			return nil
		}
		q.checks = append(q.checks, mutationCheck{kind, b.aux.(Value).n, value.aux.(Value).n})
	}
	return &q
}

// Re-resolve on every independent call or loop entry, in the method's
// declaring scope. A PHP reference, missing member, readonly or uninitialized
// field must take the full read/write path. No host code runs after binding.
func (q *intMutation) bind(r *run, o *object, owner *class) *Value {
	if o == nil || owner == nil || o.id != r.vm.id || o.gen != nil || o.class.enum != nil || o.class.readonly {
		return nil
	}
	scope := frame{scope: scope{class: owner}}
	m := propertyField(o, q.name, &scope)
	if m == nil || m.static || m.readonly || !visible(m, &scope) || m.typ != "" && lower(m.typ) != "int" {
		return nil
	}
	p := o.props[m.storage]
	if p == nil || p.kind != KindInt {
		return nil
	}
	return p
}

func (q *intMutation) apply(state, arg int64) (next, skipped int64, ok bool) {
	next, ok = rowArithmetic(q.op, state, arg)
	if !ok {
		return
	}
	for _, c := range q.checks {
		if c.kind.take(next, c.threshold) {
			next = c.replacement
		} else {
			skipped += 2
		}
	}
	return
}

func (r *run) mutate(m *field, o *object, a arguments) (Value, bool) {
	q := m.method.mutation
	if len(a.values) != 1 || a.values[0].kind != KindInt || a.name(0) != "" ||
		!r.warmFrame(m.method) || r.steps&255 <= q.cost {
		return Null(), false
	}
	cell := q.bind(r, o, m.owner)
	if cell == nil {
		return Null(), false
	}
	next, skip, ok := q.apply(cell.n, a.values[0].n)
	if !ok {
		return Null(), false
	}
	r.peak = max(r.peak, r.depth+1)
	r.step(q.cost - skip)
	*cell = Int(next)
	return *cell, true
}
