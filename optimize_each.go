package php

import (
	"math"
	"strings"
)

type eachLoop struct {
	stream   *streamSum
	choose   *selectedSum
	format   *formatLoop
	group    *groupLoop
	lookup   *lookupReduction
	rows     *rowReduction
	bits     *bitMap
	floats   *floatLoop
	decision *decision
	call     *eachCall
	action
	key, val, dst int
	cost          int64
	enumValue     bool
}

func (q *eachLoop) label() string {
	if q.stream != nil {
		return "foreach.stream"
	}
	if q.choose != nil {
		return "foreach.select"
	}
	if q.format != nil {
		return "foreach.format"
	}
	if q.group != nil {
		return "foreach.group"
	}
	if q.lookup != nil {
		return "foreach.lookup"
	}
	if q.rows != nil {
		return "foreach.rows"
	}
	if q.bits != nil {
		return "foreach.bits"
	}
	if q.floats != nil {
		return "foreach.float"
	}
	if q.decision != nil {
		return "foreach.branch"
	}
	if q.call != nil {
		if q.call.dynamic {
			return "foreach.closure"
		}
		return "foreach.int-call"
	}
	if q.enumValue {
		return "foreach.enum.reduce"
	}
	if q.append {
		return "foreach.append"
	}
	return "foreach.reduce"
}

func planEach(loop []instruction) *eachLoop {
	it := loop[0].aux.(*iterSite)
	if it.byRef {
		return nil
	}
	body := loop[1 : len(loop)-1]
	q := eachLoop{key: -1, cost: int64(len(loop))}
	if it.key >= 0 {
		if len(body) < 3 || body[0].op != opMove || body[0].b != it.key {
			return nil
		}
		q.key = body[0].a
		body = body[1:]
	}
	if body[0].op != opMove || body[0].b != it.val {
		return nil
	}
	q.val = body[0].a
	body = body[1:]
	last := body[len(body)-1]
	if last.op == opUpdate && len(body) >= 4 || last.op == opJump || last.op == opAddSlot && len(body) > 1 {
		candidate := q
		end := loop[0].a
		if stream := planStreamSum(body, end-len(body)-1, end, &candidate); stream != nil {
			candidate.stream = stream
			return &candidate
		}
	}
	q.dst = last.a
	if last.op == opWrite {
		pc := loop[len(loop)-1].a + len(loop) - 1 - len(body)
		if g, reg := planGroup(body, pc, q.val, q.key, nil); g != nil {
			q.group = g
			q.dst = reg
			return &q
		}
		return nil
	}
	if len(body) >= 2 && last.op != opAppend {
		offset := len(loop) - 1 - len(body)
		if d, reg := planDecision(body, loop[len(loop)-1].a+offset, q.val, offset+1); d != nil {
			if reg == q.val || reg == q.key || q.key == q.val {
				return nil
			}
			q.dst = reg
			q.decision = d
			return &q
		}
	}
	if q.dst == q.val || q.key == q.val || q.key == q.dst {
		return nil
	}
	if p := planSelect(body, loop[len(loop)-1].a+len(loop)-1-len(body), &q); p != nil {
		q.choose = p
		return &q
	}
	if format := planFormat(body, loop[len(loop)-1].a+len(loop)-1-len(body), &q); format != nil {
		q.format = format
		return &q
	}
	if lookup := planLookup(body, q.val, loop[len(loop)-1].a+len(loop)-1); lookup != nil {
		q.lookup = lookup
		return &q
	}
	if r := planRows(body, q.val, loop[len(loop)-1].a+len(loop)-1); r != nil {
		q.rows = r
		return &q
	}
	if len(body) == 2 && body[0].op == opReadPlace && last.op == opUpdate {
		p := body[0].aux.(*place)
		u := last.aux.(*updateSite)
		if p.base != q.val || len(p.path) != 1 || p.path[0] != (access{op: "->", name: "value", key: -1}) ||
			body[0].b != 0 || last.b != body[0].a || u.op != "+" || u.target.base != q.dst || len(u.target.path) != 0 {
			return nil
		}
		q.enumValue = true
	} else if !q.action.match(body, q.val) {
		if q.bits = planBits(body, q.val, &q.action); q.bits != nil {
			return &q
		}
		if q.floats = planFloat(body, q.val); q.floats != nil {
			return &q
		}
		q.call = planEachCall(body, q.val)
		if q.call == nil {
			return nil
		}
		q.append = last.op == opAppend
	}
	return &q
}

func (q *eachLoop) run(f *frame, site *iterSite, it *Value) bool {
	s, r := f.slots, f.r
	val, dst := s[q.val].target(), s[q.dst].target()
	var key *Value
	if q.key >= 0 {
		key = s[q.key].target()
	}
	if dst == val || dst == key || val == key {
		return false
	}
	if q.stream != nil {
		gen, ok := it.data.(*generator)
		if ok && dst.kind == KindInt && it.n > 0 && gen.status == genPaused && gen.genFrame != nil {
			if y, ok := gen.fn.plans[gen.pc-1].(*rowYield); ok {
				y.reduce(f, q, it, gen, dst, val, key)
			}
		}
		return false
	}
	if q.format != nil {
		return q.format.run(f, site, it, dst, val, key, q.cost)
	}
	if q.group != nil {
		return q.group.run(f, site, it, dst, val, key, q.cost, nil)
	}
	if !q.append && dst.kind != KindInt && dst.kind != KindFloat {
		return false
	}
	if dst.kind == KindFloat {
		if a, ok := it.data.(*array); ok {
			if q.floats != nil {
				return q.floats.run(f, site, it, dst, val, key, a.items, q.cost)
			}
			if q.choose == nil && q.decision == nil && q.bits == nil && q.call == nil && !q.append && !q.enumValue && q.expr == identityExpr() && q.cost == 4+int64(asInt(key != nil)) {
				return (&floatLoop{}).run(f, site, it, dst, val, key, a.items, q.cost)
			}
		}
		return false
	}
	if q.floats != nil {
		return false
	}
	if gen, ok := it.data.(*generator); ok {
		if q.lookup == nil && q.rows == nil && q.bits == nil && q.decision == nil && q.call == nil && !q.append && it.n > 0 && gen.status == genPaused && gen.genFrame != nil && gen.fn.plans != nil {
			switch y := gen.fn.plans[gen.pc-1].(type) {
			case *yieldLoop:
				if q.choose == nil {
					y.reduce(f, q, it, gen, dst, val, key)
				}
			case *rowYield:
				y.reduce(f, q, it, gen, dst, val, key)
			}
		}
		// Finish through ordinary resume, including return/finally/error handling.
		return false
	}
	if q.enumValue {
		return false
	}
	a, isArray := it.data.(*array)
	if !isArray {
		return false
	}
	if q.choose != nil {
		return q.choose.run(f, site, it, dst, val, key, a)
	}
	if q.lookup != nil {
		return q.lookup.run(f, site, it, dst, val, key, a.items, q.cost)
	}
	if q.rows != nil {
		return q.rows.run(f, site, it, dst, val, key, a.items, q.cost)
	}
	if q.decision != nil {
		return q.decision.run(f, site, it, dst, val, key, a.items)
	}
	cost := q.cost
	n := int64(len(a.items)) - it.n
	if n < 4 {
		return false
	}
	var t transform
	var ok bool
	var lambda affineCall
	var lambdaCost int64
	var mutation *intMutation
	var cell *Value
	if q.call != nil {
		if it.n == 0 {
			return false
		}
		if q.call.receiver < 0 && r.vm.native != nil {
			binding := r.vm.native[q.call.name]
			if binding == nil && q.call.fallback != "" && r.vm.funcs[q.call.name] == nil {
				binding = r.vm.native[q.call.fallback]
			}
			if binding != nil && binding.intUnary != nil {
				return q.mapHost(f, site, it, dst, val, key, a, binding)
			}
		}
		if q.call.dynamic {
			if it.n != 1 {
				return false
			}
			cl := s[q.call.receiver].target()
			if cl.kind != KindClosure || cl == dst || cl == val || cl == key || !lambda.bind(r, cl.data.(*closure)) {
				return false
			}
			lambdaCost = max(lambda.hit, lambda.miss)
			cost += lambdaCost
			ok = true
		} else {
			fn, o, owner := q.call.resolve(f, dst, val, key)
			if fn == nil {
				return false
			}
			if fn.record != nil {
				return fn.record.run(f, site, it, dst, val, key, a, o, owner, q)
			}
			if mutation = fn.mutation; mutation != nil {
				cell = mutation.bind(r, o, owner)
				ok = cell != nil && cell != dst && cell != key && cell != val
			} else if fn.leaf != nil {
				t, ok = fn.leaf.bind(o, owner)
			}
			cost += int64(len(fn.code) + 1)

		}
		unit := int64(32)
		if q.append {
			unit += 128
		}
		n = min(n, r.memory/unit)
	} else {
		t, ok = q.expr.bind(s, val, dst, key)
	}
	if !ok {
		return false
	}
	if !q.append && q.call == nil && q.bits == nil && t.scale == 1 && t.bias == 0 && t.mod == 0 && !r.pending() {
		return q.reduceIntegers(f, site, it, dst, val, key, a.items, min(n, r.steps/cost))
	}
	n = min(n, r.loopBudget()/cost)
	if n < 4 {
		return false
	}
	var out *array
	if q.append {
		out, n = r.reservePacked(dst, n)
		if n == 0 || out == a {
			return false
		}
	}
	affine := !q.append && q.bits == nil && mutation == nil && lambdaCost == 0 && t.mod == 0
	// Commit only complete batches. On a non-int or overflow a bounded
	// prefix may be replayed by the interpreter with no state changes.
	for n > 0 {
		batch := min(n, int64(32))
		if lambdaCost != 0 {
			batch = min(batch, 256/cost)
		}
		items := a.items[it.n : it.n+batch]
		var mapped [32]int64
		sum := dst.n
		var state, skipped int64
		if cell != nil {
			state = cell.n
		}
		if affine {
			sum, ok = t.sumBatch(items, sum)
			if !ok {
				return false
			}
		} else {
			for j := range items {
				v := &items[j].Value
				if v.kind != KindInt {
					return false
				}
				x := v.n
				if q.bits != nil {
					x = x&q.bits.keep ^ q.bits.flip
				}
				if lambdaCost != 0 {
					if int64(int32(x)) != x {
						return false
					}
					var paid int64
					x, paid = lambda.apply(x)
					skipped += lambdaCost - paid
				} else if mutation != nil {
					var skip int64
					state, skip, ok = mutation.apply(state, x)
					if !ok {
						return false
					}
					x = state
					skipped += skip
				} else if t.scale != 1 || t.bias != 0 || t.mod != 0 {
					if !t.safeAt(x) {
						return false
					}
					x = t.eval(x)
				}
				if q.append {
					mapped[j] = x
					continue
				}
				z := sum + x
				if (sum^z)&(x^z) < 0 {
					return false
				}
				sum = z
			}
		}
		if q.append {
			off := len(out.items)
			out.items = out.items[:off+int(batch)]
			for j := range items {
				out.items[off+j].setInts(int64(off+j), mapped[j])
			}
			out.next = int64(len(out.items))
			out.hasInt = true
			r.alloc(128 * int(batch))
		} else {
			dst.n = sum
		}
		if cell != nil {
			cell.n = state
		}
		last := &items[batch-1]
		if key != nil {
			*key = last.Key
			s[site.key] = last.Key
		}
		*val = last.Value
		s[site.val] = last.Value
		it.n += batch
		n -= batch
		if q.call != nil {
			r.alloc(int(batch) * 32)
			r.peak = max(r.peak, r.depth+1)
		}
		r.commitLoop(batch*cost - skipped)
	}
	return it.n == int64(len(a.items))
}

// sumBatch handles x*scale+bias without a remainder or observable writes.
// For up to 32 int32 inputs, the magnitude of every prefix is bounded
// by 32*(2^31*2^25 + 2^25) < 2^62 before adding the initial sum. Thus
// regrouping cannot hide an intermediate promotion to float.
func (t transform) sumBatch(items []Pair, sum int64) (int64, bool) {
	const limit = 1 << 25
	if len(items) <= 32 && sum > -(1<<62) && sum < 1<<62 &&
		t.scale >= -limit && t.scale <= limit && t.bias >= -limit && t.bias <= limit {
		if base, ok := sumInt32(items); ok {
			return sum + base*t.scale + int64(len(items))*t.bias, true
		}
	}
	// Larger values still take the checked arithmetic path.
	for i := range items {
		v := &items[i].Value
		if v.kind != KindInt || !t.safeAt(v.n) {
			return 0, false
		}
		x := v.n*t.scale + t.bias
		z := sum + x
		if (sum^z)&(x^z) < 0 {
			return 0, false
		}
		sum = z
	}
	return sum, true
}

func sumInt32(items []Pair) (int64, bool) {
	var sum int64
	for len(items) >= 4 {
		a, b, c, d := &items[0].Value, &items[1].Value, &items[2].Value, &items[3].Value
		if a.kind != KindInt || b.kind != KindInt || c.kind != KindInt || d.kind != KindInt {
			return 0, false
		}
		// A signed 32-bit integer shifted by 2^31 is in [0, 2^32).
		if ((uint64(a.n)+(1<<31))|(uint64(b.n)+(1<<31))|(uint64(c.n)+(1<<31))|(uint64(d.n)+(1<<31)))>>32 != 0 {
			return 0, false
		}
		sum += (a.n + b.n) + (c.n + d.n)
		items = items[4:]
	}
	for i := range items {
		v := &items[i].Value
		if v.kind != KindInt || int64(int32(v.n)) != v.n {
			return 0, false
		}
		sum += v.n
	}
	return sum, true
}

// integerPrefix stops before any conversion or promotion to float. At
// most 256 int32 terms can shift the accumulator by 2^39 in either
// direction, so regrouping cannot hide an overflowing intermediate sum.
func integerPrefix(items []Pair, sum int64) (int64, int) {
	if len(items) >= 8 && len(items) <= 256 && sum >= -(1<<62) && sum <= 1<<62 {
		if part, ok := sumInt32(items); ok {
			return sum + part, len(items)
		}
	}
	for i := range items {
		v := &items[i].Value
		next := sum + v.n
		if v.kind != KindInt || (sum^next)&(v.n^next) < 0 {
			return sum, i
		}
		sum = next
	}
	return sum, len(items)
}

// A pure integer reduction needs neither a mapping buffer nor callback
// state. Only commit complete batches of up to 32 entries.
func (q *eachLoop) reduceIntegers(f *frame, site *iterSite, it, dst, val, key *Value, items []Pair, n int64) bool {
	r := f.r
	poll := r.mustPoll()
	width := int64(32)
	if poll && q.cost > 8 {
		// A longer expression may reduce to the identity after binding.
		width = 256 / q.cost
	}
	for n > 0 {
		batch := min(n, width)
		part := items[it.n : it.n+batch]
		sum, done := integerPrefix(part, dst.n)
		if done != len(part) {
			return false
		}
		// The identity reduction contains only opcodes. A batch of
		// at most 32 entries spans at most one periodic poll. If it
		// stops, commit only complete entries before that instruction.
		charge := batch * q.cost
		if poll && !r.beforeCheckpoint(charge) && !r.probePoll(1) {
			batch = ((r.steps - 1) & 255) / q.cost
			if batch == 0 {
				return false
			}
			part = part[:batch]
			charge = batch * q.cost
			sum = dst.n
			for i := range part {
				sum += part[i].Value.n
			}
			n = batch
		}
		last := &part[len(part)-1]
		dst.n = sum
		if key != nil {
			*key = last.Key
			f.slots[site.key] = last.Key
		}
		*val = last.Value
		f.slots[site.val] = last.Value
		it.n += batch
		n -= batch
		r.steps -= charge
		r.deliverError()
	}
	return it.n == int64(len(items))
}

// A yield specialization is inert on its own. Only a compatible foreach
// can consume intermediate values without reentering the dispatch loop.
type yieldLoop struct {
	head                int
	expr                linearExpr
	cost                int64
	choices             [2]caseRef
	compare             operand
	conditional, negate bool
}
type caseRef struct{ class, name string }

func (q *yieldLoop) label() string {
	if q.conditional {
		return "yield.enum"
	}
	return "yield.int"
}
func (c *caseRef) match(code []instruction, dst int) bool {
	x, y, z := code[0], code[1], code[2]
	if x.op != opConst || y.op != opClassConst || z.op != opMove || y.b != x.a || z.b != y.a || z.a != dst {
		return false
	}
	v := x.aux.(Value)
	if v.kind != KindString {
		return false
	}
	*c = caseRef{v.str(), y.aux.(string)}
	return true
}
func planYield(loop []instruction, pc int) *yieldLoop {
	send := loop[len(loop)-3]
	if send.b != -1 || send.c < 0 {
		return nil
	}
	code := loop[1 : len(loop)-3]
	q := yieldLoop{head: pc, cost: int64(len(loop) + 4)} // branch +3 and resume +1
	if q.expr.match(code, loop[0].b, send.c) {
		return &q
	}
	// ($i * scale + bias) % m == v ? A::X : B::Y
	if len(code) < 11 {
		return nil
	}
	cut := len(code) - 10
	tail := code[cut:]
	b := tail[1]
	if b.op != opBinary || !q.compare.parse(tail[0]) || b.c != tail[0].a ||
		tail[2].op != opFalse || tail[2].b != b.a || tail[2].a != pc+1+cut+7 ||
		tail[6].op != opJump || tail[6].a != pc+len(loop)-3 ||
		!q.choices[1].match(tail[3:6], send.c) || !q.choices[0].match(tail[7:], send.c) ||
		!q.expr.match(code[:cut], loop[0].b, b.b) {
		return nil
	}
	switch b.aux.(string) {
	case "==", "===":
	case "!=", "!==", "<>":
		q.negate = true
	default:
		return nil
	}
	q.conditional = true
	q.cost -= 4 // false skips the three true instructions and a jump
	return &q
}

func (c caseRef) ready(r *run, f *frame) (Value, int64, bool) {
	// No class initialization, calls, user getters or visibility changes.
	// Special class names may fail outside class scope. Never resolve
	// them speculatively on a path which might not be taken.
	name := lower(strings.TrimPrefix(c.class, "\\"))
	if name == "self" || name == "parent" || name == "static" || strings.EqualFold(c.name, "class") {
		return Null(), 0, false
	}
	k := r.vm.classNamed(name)
	if k == nil || k.enum == nil || k.enum.backing != "int" {
		return Null(), 0, false
	}
	m := k.consts[c.name]
	state := r.vm.enums[k]
	if m == nil || !m.enumCase || state == nil || !visible(m, f) {
		return Null(), 0, false
	}
	item := &state.cases[m.caseIndex]
	return item.self, item.cells[1].n, true
}

// One remainder in each period matches. The false arm omits a jump.
// Clamp the period to this batch before computing instruction counts:
// a PHP divisor can be MaxInt64 even for a sequence of only five items.
type enumPeriod struct {
	first, stride int64
	negate        bool
}

func (t transform) enumPeriod(start, n, test int64, negate bool) enumPeriod {
	first := n
	if test >= 0 && test < t.mod {
		first = test - (start+t.bias)%t.mod
		if first < 0 {
			first += t.mod
		}
	}
	return enumPeriod{first, min(n, t.mod), negate}
}

func (p enumPeriod) hits(n int64) int64 {
	var hits int64
	if p.first < n {
		hits = 1 + (n-1-p.first)/p.stride
	}
	if p.negate {
		return n - hits
	}
	return hits
}

// Map periodic polls to generator laps, including the native charges
// described in checkedLaps. After a prefix of ordinary laps each cycle
// starts with one matching remainder. Only complete laps may be committed
// on interruption. The interpreter replays the interrupted lap.
func (p enumPeriod) checkedLaps(r *run, n, cost, hits int64) int64 {
	if hits == 0 || hits == n {
		return r.checkedLaps(n, cost+hits/n, true)
	}
	if r.steps&255 == 0 && !r.probePoll(1) {
		return 0
	}
	ordinary, match := cost, cost+1
	if p.negate {
		ordinary, match = match, ordinary
	}
	prefix := p.first * ordinary
	cycle := match + (p.stride-1)*ordinary
	total := n*cost + hits
	for at := 1 + ((r.steps - 1) & 255); at <= total; at += 256 {
		off, lap, width := at-1, int64(0), ordinary
		if off >= prefix {
			off -= prefix
			lap = p.first + off/cycle*p.stride
			off %= cycle
			if off < match {
				width = match
			} else {
				off -= match
				lap++
			}
		}
		// Native resume is step 1. The branch opcode is followed by
		// a three-step native charge, which can trigger a second poll.
		const branch = 4
		pos := off%width + 1
		if pos == 1 || pos == branch+3 {
			continue
		}
		if !r.probePoll(1) || pos == branch && !r.probePoll(2) {
			return lap + off/width
		}
		if pos == width && at < total && !r.probePoll(1) {
			return lap + off/width + 1
		}
	}
	return n
}

// The first yield and the final resume always execute normally. The saved
// frame stays paused at the very same yield, as if each intermediate value
// had been sent null. No delegation, cleanup, callback, or by-ref iterator
// is eligible. Per-arm pricing preserves the exact step count.
func (y *yieldLoop) reduce(f *frame, q *eachLoop, it *Value, g *generator, dst, val, key *Value) {
	r, gf := f.r, &g.frame
	if q.enumValue != y.conditional || g.closing || g.delegating() || len(g.handlers) > 0 ||
		r.depth >= r.vm.limits.MaxDepth || !q.enumValue && q.expr != identityExpr() {
		return
	}
	slots := gf.slots
	head := gf.fn.code[y.head]
	yield := gf.fn.code[g.pc-1]
	i := &slots[head.b]
	if i.kind != KindInt || i.n == math.MaxInt64 || g.recv != yield.a {
		return
	}
	var hi int64
	if head.c < 0 {
		hi = head.aux.(int64)
	} else {
		b := slots[head.c].target()
		if b.kind != KindInt || b == i || b == dst || b == val || b == key {
			return
		}
		hi = b.n
	}
	cost := y.cost + q.cost
	if r.pending() {
		return
	}
	n := iterations(i.n+1, hi, head.op == opBranchLE, r.steps/cost)
	if n < 4 {
		return
	}
	t, ok := y.expr.bind(slots, i, dst, val, key)
	if !ok || !t.safeAt(i.n+1) || !t.safeAt(i.n+n) {
		return
	}
	if !y.conditional {
		if count, ok := r.series(t, i.n+1, dst, n, cost, true); ok {
			if count > 0 {
				g.value = Int(t.eval(i.n + count))
				g.commitRange(r, yield, i, it, val, key, count)
				r.deliverError()
			}
			return
		}
	}
	n = min(n, r.steps/(cost+1))
	if n < 4 {
		return
	}
	var test int64
	var obj [2]Value
	var weights [2]int64
	if y.conditional {
		test, ok = y.compare.get(slots, []*Value{i, dst, val, key})
		if !ok {
			return
		}
		for k, c := range y.choices {
			obj[k], weights[k], ok = c.ready(r, gf)
			if !ok {
				return
			}
		}
		start := i.n + 1
		if t.scale == 1 && t.mod > 0 && start+t.bias >= 0 &&
			canSum(weights[0], weights[1], dst.n, n) {
			p := t.enumPeriod(start, n, test, y.negate)
			hits := p.hits(n)
			if r.mustPoll() {
				if done := p.checkedLaps(r, n, cost, hits); done < n {
					if done == 0 {
						return
					}
					n, hits = done, p.hits(done)
				}
			}
			dst.n += hits*weights[1] + (n-hits)*weights[0]
			g.value = obj[asInt((t.eval(i.n+n) == test) != y.negate)]
			g.commitRange(r, yield, i, it, val, key, n)
			r.steps -= n*cost + hits
			r.deliverError()
			return
		}
	}
	n = min(n, r.loopBudget()/(cost+1))
	if n < 4 {
		return
	}
	width := min(int64(16), max(int64(1), 256/(cost+1)))
	for n > 0 {
		batch := min(n, width)
		charge := cost * batch
		sum := dst.n
		var last, which int64
		for j := int64(1); j <= batch; j++ {
			x := t.eval(i.n + j)
			if y.conditional {
				which = int64(asInt((x == test) != y.negate))
				charge += which
				x = weights[which]
			}
			next := sum + x
			if (sum^next)&(x^next) < 0 {
				return
			}
			sum = next
			last = x
		}
		dst.n = sum
		if y.conditional {
			g.value = obj[which]
		} else {
			g.value = Int(last)
		}
		g.commitRange(r, yield, i, it, val, key, batch)
		n -= batch
		r.commitLoop(charge)
	}
}

func (g *generator) commitRange(r *run, yield instruction, i, it, val, key *Value, n int64) {
	i.n += n
	it.n += n
	g.last += n
	r.peak = max(r.peak, r.depth+1)
	g.yielded += int(n)
	g.key = Int(g.last)
	if key != nil {
		*key = g.key
	}
	g.slots[yield.a] = Null()
	g.slots[yield.c] = g.value
	*val = g.value
}
