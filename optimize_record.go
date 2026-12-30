package php

// Read-only record expressions in foreach. Lower a bounded, forward-only
// subset to integer operations. Each instruction carries the exact number
// of baseline instructions it replaces. There are no calls or visible
// writes while evaluating a row, so a guard can retry that row normally.
type recordPlan struct {
	code          []recordOp
	columns       []recordColumn
	props         []string
	base, maxCost int64
}

const recordSlots = 32
const recordColumns = 16
const recordLimit = 48

type recordColumn struct {
	key, child key
	literal    Value
}
type recordOp struct {
	n                    int64
	need, clear, set     uint32
	op                   opcode
	cond                 testKind
	a, b, c, width, jump uint8
}

func (fn *function) planRecord() *recordPlan {
	code := fn.code
	if !fn.positional || len(fn.params) != 1 || len(fn.captures) > 8 || fn.generator ||
		fn.ret != "" && fn.ret != "int" || fn.size > recordSlots || len(code) > recordLimit || len(code) < 3 ||
		code[len(code)-1].op != opReturn {
		return nil
	}
	for _, cap := range fn.captures {
		if cap.ref {
			return nil
		}
	}
	param := fn.params[0]
	if param.optional || param.typ != "" && param.typ != "array" {
		return nil
	}
	start := 0
	if param.typ != "" {
		if code[0].op != opCheck || code[0].a != param.slot || code[0].b != 0 || code[0].aux != "array" {
			return nil
		}
		start = 1
	}
	if start != fn.bodyStart {
		return nil
	}
	this, method := fn.vars["this"]
	if !method {
		this = -1
	} else if this == param.slot {
		return nil
	}
	return compileRecord(code, start, param.slot, this, -1)
}

// head is the NEXT instruction for an inline loop, or -1 for a function.
// Only forward jumps within the body or a jump back to NEXT are allowed.
func compileRecord(code []instruction, start, row, this, head int) *recordPlan {
	blocked := uint32(1) << row
	if this >= 0 {
		blocked |= 1 << this
	}
	var ops [recordLimit]recordOp
	var offset [recordLimit]uint8
	q := recordPlan{base: int64(1 + start), maxCost: int64(1 + len(code))}
	if head >= 0 {
		q.base-- // no function entry
		q.maxCost--
	}
	count := 0
	for pc := start; pc < len(code); {
		offset[pc] = uint8(count + 1)
		x := &code[pc]
		if x.a < 0 {
			return nil
		}
		u := recordOp{op: x.op, a: uint8(x.a), b: uint8(x.b), c: uint8(x.c), width: 1, set: 1 << x.a}
		dest := -1
		switch x.op {
		case opConst:
			v := x.aux.(Value)
			if pc+2 < len(code) && nestedRead(x, &code[pc+1], &code[pc+2]) {
				y, z := code[pc+1], code[pc+2]
				if z.aux.(*place).base != row || len(q.columns) >= recordColumns {
					return nil
				}
				u.op, u.a, u.b, u.width = opIndex, uint8(z.a), uint8(len(q.columns)), 3
				u.clear, u.set = 1<<x.a|1<<y.a, 1<<z.a
				if z.b != 0 {
					// Quiet read followed by ?? and an integer fallback.
					if pc+6 >= len(code) {
						return nil
					}
					l, j, k, r := code[pc+3], code[pc+4], code[pc+5], code[pc+6]
					end := pc + 7
					if head >= 0 {
						end += head
					}
					if l.op != opMove || l.b != z.a || j.op != opNotNull || j.b != z.a || j.a != end ||
						k.op != opConst || k.aux.(Value).kind != KindInt || r.op != opMove || r.a != l.a || r.b != k.a {
						return nil
					}
					u.op, u.a, u.width, u.n = opNotNull, uint8(l.a), 7, k.aux.(Value).n
					u.clear |= 1<<z.a | 1<<k.a
					u.set = 1 << l.a
				}
				q.columns = append(q.columns, recordColumn{key: mustKey(v), child: mustKey(y.aux.(Value))})
			} else if pc+1 < len(code) && code[pc+1].op == opReadPlace {
				read := code[pc+1]
				k, ok := column(code[pc:pc+2], row, read.a)
				if !ok || len(k.s) > 128 || len(q.columns) >= recordColumns {
					return nil
				}
				col := recordColumn{key: k}
				u.op, u.a, u.b, u.width = opReadPlace, uint8(read.a), uint8(len(q.columns)), 2
				u.clear, u.set = 1<<x.a, 1<<read.a
				// A strict literal guard also handles short strings, null and
				// booleans. Do not attempt numeric-string conversions.
				if pc+4 < len(code) && code[pc+2].op == opConst && code[pc+3].op == opBinary && code[pc+4].op == opFalse {
					lit, cmp, j := code[pc+2], code[pc+3], code[pc+4]
					if cmp.b == read.a && cmp.c == lit.a && read.a != lit.a && j.b == cmp.a &&
						(cmp.aux == "===" || cmp.aux == "!==") && matchKey(lit.aux.(Value)) {
						u.cond, dest, u.width = comparisonKind(cmp), j.a, 5
						u.clear |= 1<<lit.a | 1<<cmp.a | u.set
						u.set = 0
						col.literal = lit.aux.(Value)
					}
				}
				// For a local assignment keep only the destination. A later
				// read of a discarded temporary fails the valid-register test.
				if u.cond == always && pc+2 < len(code) {
					move := code[pc+2]
					if move.op == opMove && move.b == read.a {
						u.clear |= u.set
						u.a, u.set, u.width = uint8(move.a), 1<<move.a, 3
					}
				}
				q.columns = append(q.columns, col)
			} else if v.kind == KindInt {
				u.n = v.n
			} else {
				return nil
			}
		case opReadPlace:
			p := x.aux.(*place)
			if this < 0 || p.base != this || x.b != 0 || len(p.path) != 1 || p.path[0].op != "->" || p.path[0].key != -1 ||
				len(q.props) >= 4 || len(p.path[0].name) == 0 || p.path[0].name[0] == 0 {
				return nil
			}
			u.op, u.b = opProp, uint8(len(q.props))
			q.props = append(q.props, p.path[0].name)
		case opLoad, opMove:
			u.op, u.need = opMove, 1<<x.b
			if x.op == opLoad && pc+2 < len(code) {
				y, z := code[pc+1], code[pc+2]
				if y.op == opLoad && x.a != y.b && x.a != y.a && z.b == x.a && z.c == y.a &&
					(z.op == opAdd || z.op == opSub || z.op == opMul) {
					u.op, u.width, u.a, u.c = z.op, 3, uint8(z.a), uint8(y.b)
					u.need, u.clear, u.set = 1<<x.b|1<<y.b, 1<<x.a|1<<y.a, 1<<z.a
				}
			}
		case opAdd, opSub, opMul:
			u.need = 1<<x.b | 1<<x.c
		case opUpdate, opAddSlot:
			u.op = opAdd
			if x.op == opUpdate {
				site := x.aux.(*updateSite)
				if len(site.target.path) != 0 || site.target.base != x.a {
					return nil
				}
				switch site.op {
				case "+":
				case "-":
					u.op = opSub
				case "*":
					u.op = opMul
				default:
					return nil
				}
			}
			u.b, u.c, u.need = uint8(x.a), uint8(x.b), 1<<x.a|1<<x.b
		case opBinary, opLT, opLE:
			u.cond = comparisonKind(*x)
			if u.cond == always || pc+1 >= len(code) || code[pc+1].op != opFalse || code[pc+1].b != x.a {
				return nil
			}
			u.op, dest, u.width = opFalse, code[pc+1].a, 2
			u.need, u.clear, u.set = 1<<x.b|1<<x.c, 1<<x.a, 0
		case opBranchLT, opBranchLE:
			u.need, u.set, dest = 1<<x.b, 0, x.a
			if x.c >= 0 {
				u.need |= 1 << x.c
			} else {
				u.n = x.aux.(int64)
			}
			q.maxCost += 3
		case opJump:
			u.set = 0
			if x.a == head {
				u.op = opNext
			} else {
				dest = x.a
			}
		case opReturn:
			if head >= 0 {
				return nil
			}
			u.need, u.set = 1<<x.a, 0
		default:
			return nil
		}
		if dest >= 0 {
			if head >= 0 {
				dest -= head
			}
			if dest <= pc || dest >= len(code) {
				return nil
			}
			u.jump = uint8(dest)
		}
		if (u.set|u.clear|u.need)&blocked != 0 {
			return nil
		}
		ops[count] = u
		count++
		pc += int(u.width)
	}
	if len(q.columns) == 0 {
		return nil
	}
	// Reject jumps into the middle of a fused read/condition.
	for i := range ops[:count] {
		u := &ops[i]
		if u.jump != 0 {
			if int(u.jump) >= len(code) || offset[u.jump] == 0 {
				return nil
			}
			u.jump = offset[u.jump] - 1
		}
	}
	q.code = append([]recordOp(nil), ops[:count]...)
	return &q
}

type recordInputs struct {
	hints      [recordColumns]int
	childHints [recordColumns]int
	properties [4]int64
	regs       [recordSlots]int64
	live       uint32
}

func (q *recordPlan) eval(v Value, in *recordInputs) (int64, int64, bool) {
	if v.kind != KindArray || v.arr().mayHaveRefs() {
		return 0, 0, false
	}
	return q.evalRow(v.arr(), in)
}

// Field lookups return raw cells. Every selected field is checked before
// use, including strict tests and nested reads. A reference at a selected
// position always returns to the regular interpreter.
func (q *recordPlan) evalRow(row *array, in *recordInputs) (int64, int64, bool) {
	regs, valid := &in.regs, in.live
	cost := q.base
	for pc := 0; pc < len(q.code); {
		u := &q.code[pc]
		if valid&u.need != u.need {
			break
		}
		valid = valid&^u.clear | u.set
		cost += int64(u.width)
		pc++
		switch u.op {
		case opReadPlace:
			col := &q.columns[u.b]
			field := col.key.hinted(row, &in.hints[u.b])
			if field == nil {
				return 0, 0, false
			}
			if u.cond != always {
				if !matchKey(*field) {
					return 0, 0, false
				}
				if (*field == col.literal) != (u.cond == equal) {
					pc = int(u.jump)
				}
			} else if field.kind == KindInt {
				regs[u.a] = field.n
			} else {
				return 0, 0, false
			}
		case opIndex, opNotNull:
			col := &q.columns[u.b]
			parent := col.key.hinted(row, &in.hints[u.b])
			if parent == nil || parent.kind != KindArray || parent.arr().mayHaveRefs() {
				return 0, 0, false
			}
			field := col.child.hinted(parent.arr(), &in.childHints[u.b])
			if u.op == opNotNull && (field == nil || field.kind == KindNull) {
				regs[u.a] = u.n
			} else if field != nil && field.kind == KindInt {
				regs[u.a] = field.n
				if u.op == opNotNull {
					cost -= 2
				}
			} else {
				return 0, 0, false
			}
		case opProp:
			regs[u.a] = in.properties[u.b]
		case opConst:
			regs[u.a] = u.n
		case opMove:
			regs[u.a] = regs[u.b]
		case opFalse:
			if !u.cond.take(regs[u.b], regs[u.c]) {
				pc = int(u.jump)
			}
		case opBranchLT, opBranchLE:
			cost += 3
			right := u.n
			if u.c != 255 {
				right = regs[u.c]
			}
			if regs[u.b] > right || regs[u.b] == right && u.op == opBranchLT {
				pc = int(u.jump)
			}
		case opJump:
			pc = int(u.jump)
		case opNext:
			in.live = valid
			return 0, cost, true
		case opReturn:
			return regs[u.a], cost, true
		default:
			n, ok := rowArithmetic(u.op, regs[u.b], regs[u.c])
			if !ok {
				return 0, 0, false
			}
			regs[u.a] = n
		}
	}
	return 0, 0, false
}

// Warm direct calls, including closures invoked by a comparator. A single
// evaluation cannot cross a cancellation checkpoint. Only integer captures
// by value are copied and no register lives beyond this call.
func (r *run) recordCall(fn *function, captures []Value, a arguments, o *object, owner *class) (Value, bool) {
	q := fn.record
	if len(a.values) != 1 || a.named(0) || a.values[0].kind != KindArray ||
		fn.thisSlot != 0 && o == nil || len(captures) != len(fn.captures) ||
		q.maxCost >= r.steps&255 || !r.warmFrame(fn) {
		return Null(), false
	}
	var in recordInputs
	if len(q.props) != 0 && !q.readProperties(&in, r, o, owner, nil, nil, nil) {
		return Null(), false
	}
	for i, v := range captures {
		if v.kind != KindInt {
			return Null(), false
		}
		slot := fn.captures[i].slot
		in.regs[slot] = v.n
		in.live |= 1 << slot
	}
	// This call cannot run user code or mutate the source between reads.
	// A previous indexed write marks an array as possibly containing
	// references, but the selected cells can still be plain integers.
	n, cost, ok := q.evalRow(a.values[0].arr(), &in)
	if !ok {
		return Null(), false
	}
	a.values[0].share()
	r.peak = max(r.peak, r.depth+1)
	r.steps -= cost
	return Int(n), true
}

func (q *recordPlan) readProperties(in *recordInputs, r *run, o *object, owner *class, dst, val, k *Value) bool {
	for i, name := range q.props {
		if o == nil || owner == nil || o.id != r.vm.id {
			return false
		}
		scope := frame{scope: scope{class: owner}}
		m := propertyField(o, name, &scope)
		if m == nil || m.static || !visible(m, &scope) {
			return false
		}
		cell := o.slot(m.storage)
		if cell == nil || cell.kind != KindInt || cell == dst || cell == val || cell == k {
			return false
		}
		in.properties[i] = cell.n
	}
	return true
}

func (q *recordPlan) run(f *frame, site *iterSite, it, dst, val, k *Value, a *array, o *object, owner *class, loop *eachLoop) bool {
	r := f.r
	if a.mayHaveRefs() || it.n != 1 || !loop.append && dst.kind != KindInt {
		return false
	}
	var in recordInputs
	if !q.readProperties(&in, r, o, owner, dst, val, k) {
		return false
	}
	unit := int64(32)
	var out *array
	if loop.append {
		if dst.kind != KindArray {
			return false
		}
		out = dst.arr()
		if out == a || out.id != nil || out.shared.Load() || !out.packed() || out.next != int64(len(out.items)) {
			return false
		}
		unit += 128
	}
	cost := loop.cost + q.maxCost
	width := min(16, 256/cost)
	for it.n < int64(len(a.items)) {
		count := min(int64(len(a.items))-it.n, width, r.loopBudget()/cost, r.memory/unit)
		if out != nil {
			count = min(count, int64(r.vm.limits.MaxArray-len(out.items)))
		}
		if count <= 0 {
			return false
		}
		var batch [16]int64
		items := a.items[it.n : it.n+count]
		sum, bill := dst.n, count*loop.cost
		for i := range items {
			v := items[i].Value
			x, steps, ok := q.eval(v, &in)
			if !ok {
				return false
			}
			if out == nil {
				z := sum + x
				if (sum^z)&(x^z) < 0 {
					return false
				}
				sum = z
			} else {
				batch[i] = x
			}
			v.share()
			bill += steps
		}
		if out == nil {
			dst.n = sum
		} else {
			out.reserve(int(count))
			for _, n := range batch[:count] {
				out.append(Int(n))
			}
		}
		commitEach(f, site, it, val, k, &items[count-1], count)
		r.alloc(int(unit * count))
		r.peak = max(r.peak, r.depth+1)
		r.commitLoop(bill)
	}
	return true
}
