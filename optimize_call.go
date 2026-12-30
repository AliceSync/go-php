package php

import "math"

// An intLeaf describes a single, side-effect-free PHP return expression.
// Only one positional integer, literal integer operands and direct reads of
// initialized integer properties are eligible. No callbacks, getters or
// default parameters can run on this path.
type intLeaf struct {
	expr     linearExpr
	fields   [3]string
	constant transform
	self     bool
}

func (fn *function) planLeaf() *intLeaf {
	if len(fn.params) != 1 || fn.generator || len(fn.captures) != 0 || (fn.ret != "" && lower(fn.ret) != "int") || len(fn.code) < 2 {
		return nil
	}
	p := fn.params[0]
	if p.ref || p.optional || p.variadic || (p.typ != "" && lower(p.typ) != "int") {
		return nil
	}
	code := fn.code
	if p.typ != "" {
		check := code[0]
		if check.op != opCheck || check.a != p.slot || check.b != 0 || check.aux != p.typ {
			return nil
		}
		code = code[1:]
	}
	ret := code[len(code)-1]
	if ret.op != opReturn || len(code) > 8 || len(code)%2 != 0 {
		return nil
	}
	var tmp [7]instruction
	expr := tmp[:len(code)-1]
	copy(expr, code)
	var q intLeaf
	this, method := fn.vars["this"]
	if method {
		if this == p.slot {
			return nil
		}
		for _, ins := range expr {
			if ins.a == this {
				return nil
			}
		}
	}
	for i := 1; i < len(expr); i += 2 {
		a := &expr[i]
		if a.op == opConst {
			continue
		}
		if a.op != opReadPlace || a.b != 0 || !method {
			return nil
		}
		at := a.aux.(*place)
		if at.base != this || len(at.path) != 1 || at.path[0].op != "->" || at.path[0].key != -1 {
			return nil
		}
		q.self = true
		q.fields[i/2] = at.path[0].name
		// Use a synthetic, read-only operand bank, never a real frame slot.
		a.op, a.b = opLoad, i/2
	}
	if !q.expr.match(expr, p.slot, ret.a) {
		return nil
	}
	if !q.self {
		var ok bool
		q.constant, ok = q.expr.bind(nil)
		if !ok {
			return nil
		}
	}
	return &q
}

func (q *intLeaf) bind(o *object, owner *class) (transform, bool) {
	if !q.self {
		return q.constant, true
	}
	if o == nil || owner == nil {
		return transform{}, false
	}
	scope := frame{scope: scope{class: owner}}
	var bank [3]Value
	for i, name := range q.fields {
		if name == "" {
			continue
		}
		field := propertyField(o, name, &scope)
		if field == nil || field.static || !visible(field, &scope) {
			return transform{}, false
		}
		p := o.slot(field.storage)
		if p == nil || p.kind != KindInt {
			return transform{}, false
		}
		bank[i] = *p
	}
	return q.expr.bind(bank[:])
}

func (r *run) warmFrame(fn *function) bool {
	if r.depth >= r.vm.limits.MaxDepth || r.depth >= len(r.vm.scratch) {
		return false
	}
	f := r.vm.scratch[r.depth]
	return f != nil && int(f.charged) >= fn.size
}

// The first invocation allocates its normal frame. Later successful calls
// preserve the frame high-water mark, depth and the exact instruction bill.
func (r *run) fastLeaf(fn *function, a arguments, o *object, owner *class) (Value, bool) {
	if len(a.values) != len(fn.params) || !r.warmFrame(fn) {
		return Null(), false
	}
	var ordered [3]Value
	for i := range a.meta {
		if a.meta[i].named() {
			if fn.formula == nil || !fn.orderFormulaArgs(a, &ordered) {
				return Null(), false
			}
			a.values = ordered[:len(a.values)]
			break
		}
	}
	// Method resolution and visibility have already succeeded. Re-read
	// each property in the declaring scope, never cache a receiver or value.
	if q := fn.leaf; q != nil && q.self {
		cost := int64(len(fn.code) + 1)
		if o == nil || o.id != r.vm.id || a.values[0].kind != KindInt || cost >= r.steps&255 {
			return Null(), false
		}
		t, ok := q.bind(o, owner)
		x := a.values[0].n
		if !ok || !t.safeAt(x) {
			return Null(), false
		}
		r.peak = max(r.peak, r.depth+1)
		r.steps -= cost
		return Int(t.eval(x)), true
	}
	y, cost, ok := fn.scalarResult(a.values, r.steps)
	// Do not skip an exception-injection checkpoint inside a PHP frame.
	if !ok || cost >= r.steps&255 {
		return Null(), false
	}
	r.peak = max(r.peak, r.depth+1)
	r.steps -= cost
	return Int(y), true
}

// Order a complete argument list for a proven two- or three-input
// formula. Ordinary binding owns all arity, duplicate and name errors.
func (fn *function) orderFormulaArgs(a arguments, out *[3]Value) bool {
	if len(a.values) > len(out) || len(a.meta) != len(a.values) {
		return false
	}
	var used [3]bool
	named := false
	for i, v := range a.values {
		j := i
		if a.meta[i].named() {
			named = true
			j = 0
			for j < len(fn.params) && fn.params[j].name != a.meta[i].name {
				j++
			}
			if j == len(fn.params) {
				return false
			}
		} else if named {
			return false
		}
		if used[j] {
			return false
		}
		used[j] = true
		out[j] = v
	}
	return true
}

// intFormula uses only fixed integer parameters and integer literals.
// The compiler's register numbers must agree with the argument slice.
// Reject any register write that could change a later argument read.
type intFormula struct {
	input int
	expr  linearExpr
	tail  operand
	op    opcode
}

func (fn *function) planFormula() *intFormula {
	arity := len(fn.params)
	if arity < 2 || arity > 3 || !fn.positional || fn.generator || fn.module || len(fn.captures) != 0 ||
		(fn.ret != "" && lower(fn.ret) != "int") {
		return nil
	}
	code := fn.code
	for i, p := range fn.params {
		if p.slot != i {
			return nil
		}
		if p.typ != "" {
			if lower(p.typ) != "int" || len(code) == 0 || code[0].op != opCheck || code[0].a != i || code[0].b != 0 || code[0].aux != p.typ {
				return nil
			}
			code = code[1:]
		}
	}
	if len(code) < 2 || len(code) > 8 || code[len(code)-1].op != opReturn {
		return nil
	}
	expr := code[:len(code)-1]
	for _, x := range expr {
		if x.a < arity || x.op == opLoad && (x.b < 0 || x.b >= arity) {
			return nil
		}
	}
	q := intFormula{input: expr[0].b}
	dst := code[len(code)-1].a
	if q.expr.match(expr, q.input, dst) {
		return &q
	}
	// A second addition or a trailing multiply cannot be folded into
	// the linear expression. Execute it after the checked prefix, in
	// PHP order so that an intermediate overflow promotes at its source.
	if len(expr) < 5 {
		return nil
	}
	left, load, last := expr[:len(expr)-2], expr[len(expr)-2], expr[len(expr)-1]
	if last.a != dst || last.b == last.c || last.c != load.a ||
		(last.op != opAdd && last.op != opSub && last.op != opMul) ||
		!q.tail.parse(load) || !q.expr.match(left, q.input, last.b) {
		return nil
	}
	q.op = last.op
	return &q
}

func (fn *function) scalarResult(args []Value, remaining int64) (int64, int64, bool) {
	if fn.localNumbers {
		return fn.evalLocal(args, remaining)
	}
	if len(args) == 1 && args[0].kind == KindInt {
		return fn.intResult(args[0].n, remaining)
	}
	q := fn.formula
	cost := int64(len(fn.code) + 1)
	if q == nil || len(args) != len(fn.params) || cost > remaining {
		return 0, 0, false
	}
	for i := range args {
		if args[i].kind != KindInt {
			return 0, 0, false
		}
	}
	x := args[q.input].n
	t, ok := q.expr.bind(args)
	if !ok || !t.safeAt(x) {
		return 0, 0, false
	}
	result := t.eval(x)
	if q.op == 0 {
		return result, cost, true
	}
	y, ok := q.tail.get(args, nil)
	if !ok {
		return 0, 0, false
	}
	var v Value
	switch q.op {
	case opSub:
		if y == math.MinInt64 {
			return 0, 0, false
		}
		v = addInt(result, -y)
	case opAdd:
		v = addInt(result, y)
	case opMul:
		v = mulInt(result, y)
	}
	return v.n, cost, v.kind == KindInt
}

type eachCall struct {
	name, fallback string
	receiver       int
	line           int
	dynamic        bool
}

func planEachCall(body []instruction, val int) *eachCall {
	if len(body) != 3 && len(body) != 4 {
		return nil
	}
	call, end := body[len(body)-2], body[len(body)-1]
	if call.op != opCall || end.b != call.a {
		return nil
	}
	if end.op == opUpdate {
		u := end.aux.(*updateSite)
		if u.op != "+" || len(u.target.path) != 0 || u.target.base != end.a {
			return nil
		}
	} else if end.op != opAppend {
		return nil
	}
	site := call.aux.(*callSite)
	if site.firstClass || site.dynamic != -1 || len(site.args) != 1 || site.args[0].spread || site.args[0].name != "" {
		return nil
	}
	arg := body[len(body)-3]
	if arg.op != opLoad || arg.b != val || arg.a != site.args[0].src {
		return nil
	}
	if len(body) == 3 && site.op == "call" {
		return &eachCall{name: site.name, fallback: site.fallback, receiver: -1, line: call.line}
	}
	if len(body) == 4 && (site.op == "->" || site.op == "dynamic") && body[0].op == opLoad && body[0].a == site.target && site.target != arg.a {
		return &eachCall{name: lower(site.name), receiver: body[0].b, line: call.line, dynamic: site.op == "dynamic"}
	}
	return nil
}

func (q *eachCall) resolve(f *frame, dst, val, key *Value) (*function, *object, *class) {
	r := f.r
	var fn *function
	var o *object
	var owner *class
	if q.receiver < 0 {
		fn = r.vm.funcs[q.name]
		if fn == nil && q.fallback != "" && r.vm.native[q.name] == nil {
			fn = r.vm.funcs[q.fallback]
		}
	} else {
		cell := f.slots[q.receiver].target()
		if cell == dst || cell == val || cell == key || cell.kind != KindObject {
			return nil, nil, nil
		}
		o = cell.obj()
		if o.gen != nil || o.class.enum != nil {
			return nil, nil, nil
		}
		m := instanceMethod(o.class, q.name, f)
		if m == nil || m.static || !visible(m, f) {
			return nil, nil, nil
		}
		fn = m.method
		owner = m.owner
	}
	if fn == nil || !r.warmFrame(fn) {
		return nil, nil, nil
	}
	return fn, o, owner
}

// A typed integer binding cannot inspect the VM or mutate its argument.
// It may still have arbitrary Go side effects. Invoke it exactly once, in
// order, through the same native boundary as a normal PHP call. Never
// speculate or replay across a host call, including on cancellation.
func (q *eachLoop) mapHost(f *frame, site *iterSite, it, dst, val, key *Value, a *array, b *nativeBinding) bool {
	r := f.r
	if r.depth >= r.vm.limits.MaxDepth {
		return false
	}
	unit := int64(32)
	if q.append {
		unit += 128
	}
	cost := q.cost + 1
	n := min(int64(len(a.items))-it.n, r.memory/unit, r.steps/cost)
	if n < 4 || r.steps&255 <= cost {
		return false
	}
	var out *array
	if q.append {
		out, n = r.reservePacked(dst, n)
		if n == 0 || out == a {
			return false
		}
	}
	for n > 0 {
		pair := &a.items[it.n]
		if pair.Value.kind != KindInt || r.steps&255 <= cost {
			return false
		}
		commitEach(f, site, it, val, key, pair, 1)
		// Moves, argument load, and CALL. The native entry charges itself.
		r.steps -= q.cost - 3
		r.alloc(32)
		f.line = q.call.line
		v := r.nativeInt(b.intUnary, pair.Value.n)
		if out != nil {
			r.alloc(128)
			out.append(v)
		} else {
			*dst = addInt(dst.n, v.n)
		}
		r.steps -= 3 // update, jump, and the next iterator check
		n--
		if !q.append && dst.kind != KindInt {
			return false
		}
	}
	return it.n == int64(len(a.items))
}

// Only a directly registered name can reach this path. The VM cannot
// replace it while busy, even from reentrant PHP. All variables (including
// the destination) can change at each callback, so reload their targets.
// Return -1 before a call or exit-2 after it. Fallback never replays a call.
func (q *eachLoop) callHost(f *frame, site *iterSite, it *Value, exit int, host *nativeBinding) int {
	r, s := f.r, f.slots
	items, ok := it.data.(*array)
	if !ok {
		return -1
	}
	ins := &f.fn.code[exit-3]
	target := ins.aux.(*callSite)
	src := target.args[0].src
	args := arguments{caller: f, meta: target.args, values: s[src : src+1 : src+1]}
	for it.n < int64(len(items.items)) {
		if r.steps&255 <= q.cost {
			return -1
		}
		pair := &items.items[it.n]
		it.n++
		s[site.val] = pair.Value.read().share()
		if q.key >= 0 {
			s[site.key] = pair.Key
			*s[q.key].target() = pair.Key
		}
		*s[q.val].target() = s[site.val]
		s[src] = s[q.val].read().share()
		r.steps -= q.cost - 3
		f.line = ins.line
		r.alloc(32)
		s[ins.a] = r.native(host, args)
		// User code may have consumed the remaining budget, changed a
		// value's type, or taken a copy of a previously private array.
		if r.steps&255 <= 3 {
			return exit - 2
		}
		dst := s[q.dst].target()
		if q.append {
			if dst.kind != KindArray {
				return exit - 2
			}
			out := dst.arr()
			if out.shared.Load() || !out.packed() || out.next != int64(len(out.items)) ||
				len(out.items) >= r.vm.limits.MaxArray || r.memory < 128 {
				return exit - 2
			}
			r.memory -= 128
			out.append(s[ins.a])
		} else if dst.kind == KindInt && s[ins.a].kind == KindInt {
			*dst = addInt(dst.n, s[ins.a].n)
		} else {
			return exit - 2
		}
		r.steps -= 3 // update, jump, and the next iterator check
	}
	return exit
}
