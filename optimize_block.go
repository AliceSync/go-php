package php

// Unbox small blocks of integer updates, each optionally guarded by a
// comparison. A block has only variables and constants, plus read-only
// lookups on the array being iterated. No PHP calls or hidden writes are
// allowed. Commit complete batches and replay any ineligible batch through
// the original interpreter.
const blockRegisters = 12
const blockWidth = 16

type intBlock struct {
	localRef    bool
	independent bool
	regs        []operand
	program     []intUpdate
	key, item   int
	array       int
	dirty       uint16
	cost        int64
}

type intUpdate struct {
	guard                 *intGuard
	when                  testKind
	op                    opcode
	left, right, dst, src uint8
	indexed               bool
	skip                  int64
}

func (p *intBlock) label() string {
	if p.independent {
		return "foreach.reductions"
	}
	if p.localRef {
		return "foreach.local-ref"
	}
	return "foreach.integers"
}

func (p *intBlock) reg(v operand) int {
	for i, r := range p.regs {
		if r == v {
			return i
		}
	}
	p.regs = append(p.regs, v)
	return len(p.regs) - 1
}
func (p *intBlock) variable(slot int) uint8 { return uint8(p.reg(operand{slot: slot})) }
func (p *intBlock) term(x instruction) (uint8, bool) {
	var a operand
	if !a.parse(x) {
		return 0, false
	}
	return uint8(p.reg(a)), true
}

// A conditional controls exactly one update. Neither nested control flow
// nor jumps into a partially evaluated expression are eligible.
func (p *intBlock) guard(code []instruction, u *intUpdate) (width, end int) {
	x := code[0]
	switch x.op {
	case opBranchLT, opBranchLE:
		u.left = p.variable(x.b)
		if x.c < 0 {
			u.right = uint8(p.reg(immediate(x.aux.(int64))))
		} else {
			u.right = p.variable(x.c)
		}
		u.when = less
		if x.op == opBranchLE {
			u.when = atMost
		}
		p.cost += 3
		return 1, x.a
	case opLoad, opConst:
		if len(code) < 4 || code[3].op != opFalse {
			return 0, 0
		}
		comparison := code[2]
		if (comparison.op != opLT && comparison.op != opLE && comparison.op != opBinary) || comparison.b != x.a || comparison.c != code[1].a || code[3].b != comparison.a || x.a == code[1].a {
			return 0, 0
		}
		u.when = comparisonKind(comparison)
		if u.when == always {
			return -1, 0
		}
		var ok bool
		if u.left, ok = p.term(x); !ok {
			return -1, 0
		}
		if u.right, ok = p.term(code[1]); !ok {
			return -1, 0
		}
		return 4, code[3].a
	}
	return 0, 0
}

func (p *intBlock) update(code []instruction, u *intUpdate) int {
	if len(code) == 0 {
		return 0
	}
	x := code[0]
	switch x.op {
	case opAddSlot:
		u.op, u.dst, u.src = opAdd, p.variable(x.a), p.variable(x.b)
		return 1
	case opIncSlot:
		u.op, u.dst, u.src = opAdd, p.variable(x.a), uint8(p.reg(immediate(int64(x.b))))
		return 1
	case opLoad, opConst:
	default:
		return 0
	}
	if len(code) < 2 {
		return 0
	}
	used := 1
	if len(code) >= 6 && x.op == opLoad && code[4].op == opIndex && p.key >= 0 {
		idx, delta, sub, get := code[1], code[2], code[3], code[4]
		if idx.op != opLoad || idx.b != p.regs[p.key].slot || sub.op != opSub || sub.b != idx.a || sub.c != delta.a ||
			get.b != x.a || get.c != sub.a || x.a == idx.a || x.a == delta.a || x.a == sub.a || delta.a == idx.a ||
			p.array >= 0 && p.array != x.b {
			return 0
		}
		offset, ok := p.term(delta)
		if !ok {
			return 0
		}
		p.array = x.b
		u.indexed, u.src = true, offset
		x, used = get, 5
	} else {
		src, ok := p.term(x)
		if !ok {
			return 0
		}
		u.src = src
	}
	last := code[used]
	if last.b != x.a {
		return 0
	}
	u.dst = p.variable(last.a)
	switch last.op {
	case opMove:
		u.op = opMove
	case opUpdate:
		site := last.aux.(*updateSite)
		if last.a != site.target.base || len(site.target.path) != 0 {
			return 0
		}
		switch site.op {
		case "+":
			u.op = opAdd
		case "-":
			u.op = opSub
		default:
			return 0
		}
	default:
		return 0
	}
	return used + 1
}

func (fn *function) planIntBlock(loop []instruction) *intBlock {
	if fn.size > 128 {
		return nil
	}
	it := loop[0].aux.(*iterSite)
	p := intBlock{localRef: it.byRef, key: -1, array: -1, cost: int64(len(loop))}
	code := loop[1 : len(loop)-1]
	if it.key >= 0 {
		if len(code) < 3 || code[0].op != opMove || code[0].b != it.key {
			return nil
		}
		p.key = int(p.variable(code[0].a))
		code = code[1:]
	}
	if it.byRef {
		p.item = int(p.variable(it.val))
	} else {
		if len(code) < 2 || code[0].op != opMove || code[0].b != it.val {
			return nil
		}
		p.item = int(p.variable(code[0].a))
		code = code[1:]
	}
	if p.item == p.key || len(code) == 0 {
		return nil
	}
	end := loop[len(loop)-1].a + len(loop) - 1
	for len(code) > 0 {
		var u intUpdate
		width, target := p.guard(code, &u)
		if width < 0 {
			return nil
		}
		if width == 0 {
			if g, n, to := parseGuard(code, end-len(code)); n > 0 {
				width, target = n, to
				g.first.slot = int(p.variable(g.first.slot))
				if g.second.kind != always {
					g.second.slot = int(p.variable(g.second.slot))
				}
				u.guard = &g
			}
		}
		code = code[width:]
		size := p.update(code, &u)
		if size == 0 || len(p.regs) > blockRegisters || !it.byRef && int(u.dst) == p.item || int(u.dst) == p.key {
			return nil
		}
		p.dirty |= 1 << u.dst
		code = code[size:]
		if width != 0 {
			if target != end-len(code) {
				return nil
			}
			u.skip = int64(size)
		}
		p.program = append(p.program, u)
	}
	// All values that survive a statement must be real PHP variables.
	// For example, the compiler can also emit LOAD on a temporary for an
	// assignment expression. Never carry such values around a back edge.
	var vars [128]bool
	for _, slot := range fn.vars {
		vars[slot] = true
	}
	for _, op := range p.regs {
		if op.slot >= 0 && !vars[op.slot] {
			return nil
		}
	}
	if p.array >= 0 && !vars[p.array] {
		return nil
	}
	if it.byRef {
		if !p.privateReference(fn, loop) {
			return nil
		}
		fn.packedLocal = it.source.base + 1
	}
	p.independent = p.canTranspose()
	return &p
}

// Interchange the loops over items and instructions only when updates do
// not depend on each other. Each accumulator sees its original input order.
// Runtime alias checks must still precede the first batch.
func (p *intBlock) canTranspose() bool {
	if p.localRef || p.key >= 0 || p.array >= 0 || len(p.program) < 2 {
		return false
	}
	var used uint16
	for _, u := range p.program {
		dest := uint16(1) << u.dst
		if u.guard != nil || used&dest != 0 {
			return false
		}
		used |= dest
		reads := uint16(1) << u.src
		if u.when != always {
			reads |= 1<<u.left | 1<<u.right
		}
		if reads&p.dirty&^dest != 0 {
			return false
		}
	}
	return true
}

func comparisonKind(c instruction) testKind {
	switch c.op {
	case opLT:
		return less
	case opLE:
		return atMost
	case opBinary:
		switch c.aux.(string) {
		case ">":
			return greater
		case ">=":
			return atLeast
		case "==", "===":
			return equal
		case "!=", "!==", "<>":
			return notEqual
		}
	}
	return always
}
func (t testKind) take(a, b int64) bool {
	switch t {
	case less:
		return a < b
	case atMost:
		return a <= b
	case greater:
		return a > b
	case atLeast:
		return a >= b
	case equal:
		return a == b
	case notEqual:
		return a != b
	}
	return true
}

func (p *intBlock) run(f *frame, site *iterSite, it *Value) bool {
	a, ok := it.data.(*array)
	if !ok || p.localRef && (f.privateCopy != a || it.n != 0) || !p.localRef && a.mayHaveRefs() {
		return false
	}
	r := f.r
	n := min(int64(len(a.items))-it.n, r.loopBudget()/p.cost)
	if n < 4 {
		return false
	}
	if p.array >= 0 {
		base := f.slots[p.array].read()
		if !a.packed() || base.kind != KindArray || base.arr() != a {
			return false
		}
	}
	var cells [blockRegisters]*Value
	var reg [blockRegisters]int64
	for i, v := range p.regs {
		if v.slot < 0 {
			reg[i] = v.value
			continue
		}
		cell := f.slots[v.slot].target()
		for j := 0; j < i; j++ {
			if cells[j] == cell {
				return false
			}
		}
		if p.array >= 0 && cell == f.slots[p.array].target() {
			return false
		}
		if i != p.item && i != p.key && cell.kind != KindInt {
			return false
		}
		reg[i], cells[i] = cell.n, cell
	}
	var key *Value
	if p.key >= 0 {
		key = cells[p.key]
	}
	width := min(int64(blockWidth), 256/p.cost)
	for n > 0 {
		count := min(n, width)
		items := a.items[it.n : it.n+count]
		bill := count * p.cost
		if p.independent {
			skipped, ok := p.accumulate(&reg, items)
			if !ok {
				return false
			}
			bill -= skipped
		} else {
			var updated [blockWidth]int64
			for i := range items {
				item := &items[i]
				if item.Value.kind != KindInt {
					return false
				}
				reg[p.item] = item.Value.n
				if p.key >= 0 {
					if item.Key.kind != KindInt {
						return false
					}
					reg[p.key] = item.Key.n
				}
				for j := range p.program {
					u := &p.program[j]
					if g := u.guard; g != nil {
						ok, short := g.take(reg[g.first.slot], reg[g.second.slot])
						bill -= short
						if !ok {
							bill -= u.skip
							continue
						}
					} else if u.when != always && !u.when.take(reg[u.left], reg[u.right]) {
						bill -= u.skip
						continue
					}
					y := reg[u.src]
					if u.indexed {
						k := item.Key.n - y
						if uint64(k) >= uint64(len(a.items)) || a.items[k].Value.kind != KindInt {
							return false
						}
						y = a.items[k].Value.n
					}
					z, ok := u.apply(reg[u.dst], y)
					if !ok {
						return false
					}
					reg[u.dst] = z
				}
				if p.localRef {
					updated[i] = reg[p.item]
				}
			}
			if p.localRef {
				for i := range items {
					items[i].Value.n = updated[i]
				}
			}
		}
		for i := range p.regs {
			if p.dirty&(1<<i) != 0 {
				cells[i].n = reg[i]
			}
		}
		commitEach(f, site, it, cells[p.item], key, &items[count-1], count)
		r.commitLoop(bill)
		n -= count
	}
	return it.n == int64(len(a.items))
}

// Only a parameter local to this call may be updated without materializing
// references. A single, side-effect-free loop must immediately unset its
// value variable. After it the container may only be read by index. No
// call, alias, nested traversal, handler or jump can publish it.
func (p *intBlock) privateReference(fn *function, loop []instruction) bool {
	it := loop[0].aux.(*iterSite)
	if fn.name == "{main}" || fn.generator || len(fn.captures) != 0 || p.array >= 0 ||
		it.source == nil || len(it.source.path) != 0 || len(fn.code) > 128 {
		return false
	}
	src := it.source.base
	arg := false
	for _, v := range fn.params {
		if v.ref || v.variadic || v.optional {
			return false
		}
		if v.slot == src {
			arg = true
		}
	}
	if !arg {
		return false
	}
	for _, reg := range p.regs {
		if reg.slot == src {
			return false
		}
	}
	head := loop[len(loop)-1].a
	exit := loop[0].a
	if head < 1 || exit+2 >= len(fn.code) {
		return false
	}
	iter, clear, drop := fn.code[head-1], fn.code[exit], fn.code[exit+1]
	if iter.op != opIter || clear.op != opConst || clear.a != iter.a || drop.op != opUnset {
		return false
	}
	from := iter.aux.(*iterSite).source
	unbound := drop.aux.(*place)
	if from == nil || from.base != src || len(from.path) != 0 || unbound.base != it.val || len(unbound.path) != 0 {
		return false
	}
	for pc, x := range fn.code {
		if pc >= head-1 && pc <= exit+1 {
			continue
		}
		switch x.op {
		case opCheck, opConst, opAdd, opSub, opMul, opLT, opLE:
		case opMove:
			if x.a == src {
				return false
			}
		case opLoad:
			if x.b == src {
				return false
			}
		case opReadPlace:
			pos := x.aux.(*place)
			if pos.base != src || len(pos.path) != 1 || pos.path[0].op != "index" || pos.path[0].key < 0 {
				return false
			}
		case opReturn:
			if pc != len(fn.code)-1 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// Accumulate in scratch registers. A type change or an overflowing
// intermediate result discards this batch and resumes at its first item.
func (p *intBlock) accumulate(reg *[blockRegisters]int64, items []Pair) (int64, bool) {
	var data [blockWidth]int64
	for i := range items {
		if items[i].Value.kind != KindInt {
			return 0, false
		}
		data[i] = items[i].Value.n
	}
	// Keep independent destinations in registers across the batch. The
	// order of each sum and each conditional assignment remains unchanged.
	var skipped int64
	input := uint8(p.item)
	batch := data[:len(items)]
	for j := range p.program {
		u := &p.program[j]
		x := reg[u.dst]
		switch {
		case u.src == input && u.when == always && u.op == opAdd:
			for _, v := range batch {
				z := x + v
				if (x^z)&(v^z) < 0 {
					return 0, false
				}
				x = z
			}
			reg[u.dst] = x
			continue
		case u.src == input && (u.op == opAdd || u.op == opSub) &&
			(u.when == less || u.when == greater) &&
			u.left != u.dst && u.right != u.dst && (u.left == input) != (u.right == input):
			// Sum either side of an invariant cutoff. Do not negate or
			// reorder the inputs: subtracting MinInt64 can be valid.
			limit := reg[u.right]
			if u.right == input {
				limit = reg[u.left]
			}
			below := (u.left == input) == (u.when == less)
			for _, v := range batch {
				if below && v >= limit || !below && v <= limit {
					skipped += u.skip
					continue
				}
				z, ok := u.apply(x, v)
				if !ok {
					return 0, false
				}
				x = z
			}
			reg[u.dst] = x
			continue
		case u.src == input && u.op == opMove && u.when == less && u.left == input && u.right == u.dst:
			for _, v := range batch {
				if v < x {
					x = v
				} else {
					skipped += u.skip
				}
			}
			reg[u.dst] = x
			continue
		case u.src == input && u.op == opMove && u.when == less && u.right == input && u.left == u.dst:
			for _, v := range batch {
				if x < v {
					x = v
				} else {
					skipped += u.skip
				}
			}
			reg[u.dst] = x
			continue
		case u.op == opAdd && u.src != input && u.src != u.dst && u.when == less &&
			u.left == input && u.right != input && u.right != u.dst && reg[u.src] == 1:
			// Adding positive units cannot overflow and then recover.
			var count int64
			bound := reg[u.right]
			for _, v := range batch {
				if v < bound {
					count++
				}
			}
			if x+count < x {
				return 0, false
			}
			reg[u.dst] = x + count
			skipped += (int64(len(batch)) - count) * u.skip
			continue
		}
		for _, v := range batch {
			reg[p.item] = v
			if u.when != always && !u.when.take(reg[u.left], reg[u.right]) {
				skipped += u.skip
				continue
			}
			z, ok := u.apply(reg[u.dst], reg[u.src])
			if !ok {
				return 0, false
			}
			reg[u.dst] = z
		}
	}
	return skipped, true
}

func (u *intUpdate) apply(x, y int64) (int64, bool) {
	switch u.op {
	case opAdd:
		z := x + y
		return z, (x^z)&(y^z) >= 0
	case opSub:
		z := x - y
		return z, (x^y)&(x^z) >= 0
	}
	return y, true
}
