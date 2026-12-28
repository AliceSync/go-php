package php

import "math"

// A piecewise affine function of one integer. Check every intermediate
// arithmetic result at both endpoints of the signed 32-bit domain before
// combining expressions. Multiplication of two variable terms, coercions
// and out-of-domain inputs keep the original bytecode.
type affine struct {
	m, b int64
	set  bool
}

func (p affine) fits(x int64) bool {
	v := mulInt(p.m, x)
	return v.kind == KindInt && addInt(v.n, p.b).kind == KindInt
}

func combineAffine(a, b affine, op opcode) (affine, bool) {
	if !a.set || !b.set {
		return affine{}, false
	}
	var slope, bias Value
	switch op {
	case opAdd, opSub:
		if op == opSub {
			if b.m == math.MinInt64 || b.b == math.MinInt64 {
				return affine{}, false
			}
			b.m, b.b = -b.m, -b.b
		}
		slope, bias = addInt(a.m, b.m), addInt(a.b, b.b)
	case opMul:
		if a.m == 0 {
			a, b = b, a
		}
		if b.m != 0 {
			return affine{}, false
		}
		slope, bias = mulInt(a.m, b.b), mulInt(a.b, b.b)
	default:
		return affine{}, false
	}
	v := affine{slope.n, bias.n, true}
	return v, slope.kind == KindInt && bias.kind == KindInt && v.fits(math.MinInt32) && v.fits(math.MaxInt32)
}

type affineBank [32]affine

func (bank *affineBank) expression(code []instruction, out int) (affine, bool) {
	if len(code) == 0 || out < 0 {
		return affine{}, false
	}
	var regs affineBank
	for i := range code {
		x := &code[i]
		switch x.op {
		case opConst:
			v := x.aux.(Value)
			if v.kind != KindInt {
				return affine{}, false
			}
			regs[x.a] = affine{b: v.n, set: true}
		case opLoad:
			if !bank[x.b].set {
				return affine{}, false
			}
			regs[x.a] = bank[x.b]
		case opAdd, opSub, opMul:
			v, ok := combineAffine(regs[x.b], regs[x.c], x.op)
			if !ok {
				return affine{}, false
			}
			regs[x.a] = v
		default:
			return affine{}, false
		}
	}
	return regs[out], regs[out].set
}

func returnAffine(code []instruction, arg int) (affine, bool) {
	if len(code) < 2 || code[len(code)-1].op != opReturn {
		return affine{}, false
	}
	var bank affineBank
	bank[arg] = affine{m: 1, set: true}
	return bank.expression(code[:len(code)-1], code[len(code)-1].a)
}

type intPath struct {
	test decisionArm
	out  affine
}

func (fn *function) planPaths() []intPath {
	if fn.leaf != nil || fn.generator || len(fn.params) != 1 || fn.size > 32 || len(fn.code) > 96 ||
		len(fn.captures) != 0 || fn.ret != "" && fn.ret != "int" {
		return nil
	}
	p := fn.params[0]
	if p.ref || p.optional || p.variadic || p.typ != "" && p.typ != "int" {
		return nil
	}
	pc, code := 0, fn.code
	if p.typ != "" {
		if len(code) == 0 || code[0].op != opCheck || code[0].a != p.slot || code[0].b != 0 || code[0].aux != p.typ {
			return nil
		}
		pc++
	}
	if pc != fn.bodyStart || pc >= len(code) {
		return nil
	}
	var paths []intPath
	bill := pc + 1 // entry and parameter checks
	for pc < len(code) {
		var test decisionArm
		size, next, extra := test.condition(code[pc:], p.slot)
		if size == 0 {
			next, test = len(code), decisionArm{}
		}
		if next <= pc+size || next > len(code) {
			return nil
		}
		body := code[pc+size : next]
		// An else branch can add one jump after RETURN. It is unreachable.
		if size > 0 && body[len(body)-1].op == opJump {
			body = body[:len(body)-1]
		}
		out, ok := returnAffine(body, p.slot)
		if !ok {
			return nil
		}
		bill += size + extra
		test.cost = int64(bill + len(body))
		paths = append(paths, intPath{test, out})
		if size == 0 {
			return paths
		}
		pc = next
	}
	return nil // No proven return on the last path.
}

func (fn *function) intResult(x, remaining int64) (result, cost int64, ok bool) {
	if q := fn.leaf; q != nil {
		cost = int64(len(fn.code) + 1)
		if !q.self && cost <= remaining && q.constant.safeAt(x) {
			return q.constant.eval(x), cost, true
		}
	} else if int64(int32(x)) == x {
		for i := range fn.paths {
			p := &fn.paths[i]
			if p.test.matches(x) {
				return p.out.m*x + p.out.b, p.test.cost, p.test.cost <= remaining
			}
		}
	}
	return 0, 0, false
}

// affineCall is bound once per traversal, after a real invocation has
// validated the argument and established the scratch-frame high-water mark.
// Captures are read from this closure, never cached in a shared Program.
type affineCall struct {
	left, right affine
	test        testKind
	yes, no     affine
	hit, miss   int64
}

func (p *affineCall) bind(r *run, cl *closure) bool {
	fn := cl.fn
	if cl.id != r.vm.id || !cl.target.IsNull() || fn == nil || fn.generator || len(fn.params) != 1 ||
		fn.size > 32 || len(fn.code) < 2 || len(fn.code) > 48 || fn.ret != "" && fn.ret != "int" ||
		!r.warmFrame(fn) || len(fn.captures) != len(cl.captured) {
		return false
	}
	arg := fn.params[0]
	if arg.ref || arg.optional || arg.variadic || arg.typ != "" && arg.typ != "int" {
		return false
	}
	if arg.typ != "" {
		x := fn.code[0]
		if fn.bodyStart != 1 || x.op != opCheck || x.a != arg.slot || x.b != 0 || x.aux != arg.typ {
			return false
		}
	} else if fn.bodyStart != 0 {
		return false
	}
	var bank affineBank
	bank[arg.slot] = affine{m: 1, set: true}
	for i, c := range fn.captures {
		slot, ok := fn.vars[c.name]
		v := cl.captured[i]
		if c.ref || v.kind != KindInt || !ok || bank[slot].set {
			return false
		}
		bank[slot] = affine{b: v.n, set: true}
	}
	last := len(fn.code) - 1
	ret := fn.code[last]
	if last <= fn.bodyStart || ret.op != opReturn || ret.a < 0 {
		return false
	}
	b := fn.code[fn.bodyStart:last]
	// Either a single expression, or two independently verified arms
	// writing the same temporary before RETURN. Only forward edges.
	if len(b) < 9 || b[3].op != opFalse {
		p.hit = int64(last + 2)
		var ok bool
		p.yes, ok = bank.expression(b, ret.a)
		return ok
	}
	test := b[2]
	p.test = comparisonKind(test)
	if p.test == always || test.b != b[0].a || test.c != b[1].a || test.a != b[3].b || b[0].a == b[1].a {
		return false
	}
	var ok bool
	if p.left, ok = bank.expression(b[:1], test.b); !ok {
		return false
	}
	if p.right, ok = bank.expression(b[1:2], test.c); !ok {
		return false
	}
	split := b[3].a - fn.bodyStart
	if split < 7 || split > len(b)-2 || b[split-1].op != opJump || b[split-1].a != last {
		return false
	}
	yes, no := b[split-2], b[len(b)-1]
	if yes.op != opMove || no.op != opMove || yes.a != ret.a || no.a != ret.a {
		return false
	}
	if p.yes, ok = bank.expression(b[4:split-2], yes.b); !ok {
		return false
	}
	if p.no, ok = bank.expression(b[split:len(b)-1], no.b); !ok {
		return false
	}
	p.hit = int64(2 + fn.bodyStart + split)
	p.miss = int64(2 + fn.bodyStart + 4 + len(b) - split)
	return true
}

func (p *affineCall) apply(x int64) (int64, int64) {
	if p.test == always || p.test.take(p.left.m*x+p.left.b, p.right.m*x+p.right.b) {
		return p.yes.m*x + p.yes.b, p.hit
	}
	return p.no.m*x + p.no.b, p.miss
}
