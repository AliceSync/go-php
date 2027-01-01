package php

import (
	"math"
	"math/bits"
	"slices"
)

// WithOptimizations(false) disables the optional loop specializations. The
// original instructions remain in the program and are always the fallback.
func WithOptimizations(enabled bool) Option { return func(vm *VM) { vm.noFast = !enabled } }

// Plans are derived from verified baseline instructions at compile/load time.
// They contain no VM values. Never deserialize or trust an optimizer plan.
type fastPlan interface{ label() string }

// Small scopes can enumerate their variables without starting a map
// iterator, allocating a per-function slice or visiting temporary registers.
type localSet uint64

func (m *localSet) pop() int {
	slot := bits.TrailingZeros64(uint64(*m))
	*m &= *m - 1
	return slot
}

// A named binding can only be borrowed by foreach or an element alias.
// Includes can rebind arbitrary names in the caller, including extra slots.
func (f *function) recordBorrow(slot int) {
	if f.borrowSlot == 0 {
		f.borrowSlot = slot + 1
	} else if f.borrowSlot != slot+1 {
		f.borrowSlot = -1
	}
}

func (f *function) optimize(g *compileGuard) {
	var mask localSet
	for _, slot := range f.vars {
		if uint(slot) >= 64 {
			mask = 0
			break
		}
		mask |= 1 << slot
	}
	f.localMask = mask
	if mask != 0 && f.name == "{main}" {
		f.mainNames = make([]string, bits.Len64(uint64(mask)))
		for name, slot := range f.vars {
			f.mainNames[slot] = name
		}
	}
	f.positional = len(f.params) > 0 && len(f.params) <= 8
	if f.positional {
		for _, p := range f.params {
			if p.variadic {
				f.positional, f.directRefs = false, false
				break
			}
			if p.ref {
				f.positional, f.directRefs = false, true
			}
		}
	}
	if i, ok := f.vars["this"]; ok {
		f.thisSlot = i + 1
	}
	for i, c := range f.captures {
		f.captures[i].slot = uint32(f.vars[c.name])
	}
	f.markQuietLoads(g)
	f.packedLocal = f.privateLocal()
	f.leaf = f.planLeaf()
	f.record = f.planRecord()
	f.collectionTest = f.planCollectionTest()
	f.formula = f.planFormula()
	f.mutation = f.planMutation()
	f.paths = f.planPaths()
	f.localNumbers = f.canEvalLocal()
	f.order = f.planCompare()
	f.recursive = f.pureRecursion()
	concatEnd, matchEnd := 0, 0
	adjacentBuiltins := false
	var small [64]uint32
	defs := small[:]
	if f.size > len(small) {
		defs = make([]uint32, f.size)
	}
	var boundary uint32
	for pc := range f.code {
		if pc&255 == 0 {
			g.poll()
		}
		x := &f.code[pc]
		boundary = f.trackTemporaries(g, defs, boundary, uint32(pc+1), x)
		if x.op == opClosure {
			x.aux.(*closureSite).fn.closureLocation().parent = f.closureLocation()
		}
		if x.op == opMove && pc > 0 && f.code[pc-1].op == opLoad && f.code[pc-1].a == x.b {
			x.reclaim = f.packedLocal == x.a+1 || followedBySort(x.a, f.code[pc+1:])
		}
		if x.op == opCall {
			s := x.aux.(*callSite)
			f.planBuiltin(s)
			if s.builtin != nil && s.name == "sprintf" && s.window == nil && s.fallback == "" {
				f.planSprintf(pc, s)
			}
			if s.builtin != nil && pc > 0 && f.code[pc-1].op == opCall && f.code[pc-1].aux.(*callSite).builtin != nil {
				adjacentBuiltins = true
			}
			s.contiguous = len(s.args) != 0
			plain := !f.generator && len(s.args) > 1 && len(s.args) <= 8 && f.size <= 4096-len(s.args)
			for i, arg := range s.args {
				if arg.spread {
					s.contiguous, plain = false, false
					break
				}
				if arg.src != s.args[0].src+i {
					s.contiguous = false
				}
			}
			if plain && !s.contiguous {
				s.gather = true
				f.argWidth = max(f.argWidth, uint8(len(s.args)))
			}
			if s.dynamic < 0 && !s.firstClass && (s.op == "->" || s.op == "?->" || s.op == "::") && len(s.name) <= 64 {
				s.methodKey = lower(s.name)
				if s.op != "::" {
					s.genOp = s.generatorOp()
				}
			}
		}
		switch x.op {
		case opRequire, opInclude:
			f.borrowSlot = -1
		case opAlias:
			if loc := x.aux.([2]*place); variableElementAlias(loc) {
				f.recordBorrow(loc[0].base)
			}
		case opNext:
			if it := x.aux.(*iterSite); it.byRef {
				f.recordBorrow(it.val)
			}
		}
		if x.op == opConst && pc+1 < len(f.code) {
			x.read = literalRead(x, &f.code[pc+1])
			if x.read == 0 && pc+2 < len(f.code) && nestedRead(x, &f.code[pc+1], &f.code[pc+2]) {
				x.read = readNested
			}
			if x.read == 0 && x.aux.(Value).kind == KindBool {
				if q := f.planPredicates(pc); q != nil {
					x.read = readPredicates
					f.addPlan(pc, q)
				}
			}
			if x.read == 0 && pc >= matchEnd && f.code[pc+1].op == opBinary {
				if q := planMatch(f.code, pc); q != nil {
					x.read = readMatch
					f.addPlan(pc, q)
					f.planMatchRows(pc, q)
					matchEnd = q.arms[q.miss.arm]
				}
			}
		}
		if x.op == opArray {
			x.read = arrayLiteral(f.code[pc:])
			if f.generator && x.read == readList {
				x.tuple = tupleWidth(f.code[pc:])
			}
		}
		if x.op == opNext && x.a > pc && x.a <= len(f.code) {
			x.tuple = unpackWidth(f.code[pc:x.a])
			if x.tuple == 0 {
				x.moves = iterationMoves(f.code[pc:x.a])
			}
			if pc >= 2 && x.a < len(f.code) && !x.aux.(*iterSite).byRef {
				planTemporary(&f.code[pc-2], &f.code[pc-1], x, &f.code[x.a])
			}
		}
		if pc >= concatEnd && x.op == opBinary && x.aux == "." {
			x.concat = concatWidth(f.code[pc:])
			concatEnd = pc + int(x.concat)
		}
		if x.a <= pc || x.a > len(f.code) {
			continue
		}
		switch x.op {
		case opBranchLT, opBranchLE, opNext:
		default:
			continue
		}
		loop := f.code[pc:x.a]
		if len(loop) < 4 || loop[len(loop)-1].op != opJump || loop[len(loop)-1].a != pc {
			continue
		}
		// Remember only a nearby iterator. This hint skips no code, and
		// never reserves storage until the first actual append.
		if x.op == opNext && len(loop) <= 32 && !x.aux.(*iterSite).byRef {
			for i := 1; i < len(loop)-1; i++ {
				if loop[i].op == opNext {
					break
				}
				if loop[i].op == opAppend {
					loop[i].growFrom = uint8(i)
				}
			}
		}
		if len(loop) > 32 {
			if x.op == opNext {
				if q := f.planRecordLoop(loop, pc); q != nil {
					f.addPlan(pc, q)
				}
			}
			continue
		}
		if x.op == opNext {
			if f.generator && loop[len(loop)-2].op == opYield {
				if y := planRowYield(loop, pc); y != nil {
					f.addPlan(x.a-2, y)
				}
			}
			if q := planEach(loop); q != nil {
				f.addPlan(pc, q)
			} else if q := f.planIntBlock(loop); q != nil {
				f.addPlan(pc, q)
			} else if q := planGuardedSum(loop, pc); q != nil {
				f.addPlan(pc, q)
			} else if q := f.planRecordLoop(loop, pc); q != nil {
				f.addPlan(pc, q)
			} else if q := leadingFilter(loop, pc); q != nil {
				f.addPlan(pc, q)
			}
			continue
		}
		inc := loop[len(loop)-2]
		if inc.op != opIncSlot || inc.a != x.b || inc.b != 1 || x.c == x.b {
			continue
		}
		body := loop[1 : len(loop)-2]
		last := body[len(body)-1]
		if last.op == opYield && f.generator {
			if q := planYield(loop, pc); q != nil {
				f.addPlan(x.a-3, q)
			}
			continue
		}
		q := &countLoop{cost: int64(len(loop) + 3), dst: last.a}
		if last.op == opWrite || last.op == opInc || last.op == opUpdate && len(last.aux.(*updateSite).target.path) != 0 {
			q.index, q.dst = planIndexMap(body, x.b)
			if q.index != nil && q.dst != x.c {
				f.addPlan(pc, q)
			}
			continue
		}
		if q.dst == x.b || q.dst == x.c {
			continue
		}
		if !q.action.match(body, x.b) {
			q.join = planString(body, x.b)
			if q.join == nil {
				continue
			}
		}
		f.addPlan(pc, q)
	}
	if adjacentBuiltins {
		f.planBuiltinPairs(g)
	}
	f.planLocalArray()
}
func (f *function) addPlan(pc int, q fastPlan) {
	if f.plans == nil {
		f.plans = make(map[int]fastPlan)
	}
	f.plans[pc] = q
}

type operand struct {
	slot  int
	value int64
}

func immediate(n int64) operand { return operand{-1, n} }
func (op *operand) parse(x instruction) bool {
	switch x.op {
	case opLoad:
		*op = operand{slot: x.b}
		return true
	case opConst:
		v := x.aux.(Value)
		if v.kind == KindInt {
			*op = immediate(v.n)
			return true
		}
	}
	return false
}
func (op operand) get(s []Value, writes []*Value) (int64, bool) {
	if op.slot < 0 {
		return op.value, true
	}
	p := s[op.slot].target()
	if p.kind != KindInt || slices.Contains(writes, p) {
		return 0, false
	}
	return p.n, true
}

// linearExpr represents (x * scale + bias) % modulus, with optional
// operations. Operands can be literals or variables invariant in this loop.
// Preserve operation order until every intermediate result is known to fit.
type linearExpr struct {
	scale, bias, mod operand
	negate, rem      bool
}

func identityExpr() linearExpr {
	return linearExpr{scale: immediate(1), bias: immediate(0), mod: immediate(0)}
}
func (e *linearExpr) match(code []instruction, src, dst int) bool {
	if len(code) == 0 || len(code)%2 != 1 || code[0].op != opLoad || code[0].b != src {
		return false
	}
	*e = identityExpr()
	tmp := code[0].a
	stage := 0
	for i := 1; i < len(code); i += 2 {
		load, x := code[i], code[i+1]
		if x.b != tmp || x.c != load.a || tmp == load.a {
			return false
		}
		switch {
		case x.op == opMul && stage == 0:
			if !e.scale.parse(load) {
				return false
			}
			stage = 1
		case (x.op == opAdd || x.op == opSub) && stage < 2:
			if !e.bias.parse(load) {
				return false
			}
			e.negate = x.op == opSub
			stage = 2
		case x.op == opBinary && x.aux == "%" && stage < 3:
			if !e.mod.parse(load) {
				return false
			}
			e.rem = true
			stage = 3
		default:
			return false
		}
		tmp = x.a
	}
	return tmp == dst
}

type transform struct {
	scale, bias, mod int64
	small            bool
}

func (e linearExpr) bind(s []Value, writes ...*Value) (transform, bool) {
	a, ok := e.scale.get(s, writes)
	if !ok {
		return transform{}, false
	}
	b, ok := e.bias.get(s, writes)
	if !ok {
		return transform{}, false
	}
	if e.negate {
		if b == math.MinInt64 {
			return transform{}, false
		}
		b = -b
	}
	m, ok := e.mod.get(s, writes)
	if !ok || e.rem && m == 0 {
		return transform{}, false
	}
	return transform{a, b, m, int64(int32(a)) == a && int64(int32(b)) == b}, true
}
func (t transform) safeAt(x int64) bool {
	// A product of two signed 32-bit values plus a signed 32-bit bias
	// always fits int64. The two invariant operands were checked at bind.
	return t.small && int64(int32(x)) == x || t.checkedAt(x)
}
func (t transform) checkedAt(x int64) bool {
	p := mulInt(x, t.scale)
	return p.kind == KindInt && addInt(p.n, t.bias).kind == KindInt
}
func (t transform) eval(x int64) int64 {
	v := x*t.scale + t.bias
	if t.mod != 0 {
		return v % t.mod
	}
	return v
}

type action struct {
	expr   linearExpr
	append bool
}

func (q *action) match(code []instruction, src int) bool {
	x := code[len(code)-1]
	switch x.op {
	case opAddSlot:
		if len(code) != 1 || x.b != src {
			return false
		}
		q.expr = identityExpr()
		return true
	case opUpdate:
		u := x.aux.(*updateSite)
		if len(u.target.path) != 0 || u.op != "+" || x.a != u.target.base {
			return false
		}
	case opAppend:
		q.append = true
	default:
		return false
	}
	return q.expr.match(code[:len(code)-1], src, x.b)
}

type countLoop struct {
	index *linearExpr
	join  *stringLoop
	action
	dst  int
	cost int64
}

func (q *countLoop) label() string {
	if q.index != nil {
		return "range.update"
	}
	if q.join != nil {
		return "range.concat"
	}
	if q.append {
		return "range.append"
	}
	return "range.reduce"
}

// How many successful ++ iterations can execute before a false comparison?
// Use unsigned distance even across zero. Leave PHP's promotion at MaxInt64
// to the regular interpreter. A batch has a fixed upper bound on allocation.
func iterations(lo, hi int64, inclusive bool, capacity int64) int64 {
	if lo > hi || capacity <= 0 {
		return 0
	}
	n := uint64(hi) - uint64(lo)
	if inclusive && hi != math.MaxInt64 {
		n++
	}
	return int64(min(n, uint64(capacity), uint64(1<<20)))
}

// Each full iteration includes the *next* condition (already paid for the
// first one). On a short batch the caller continues at the ordinary body.
// The pair of endpoint checks proves every intermediate product and sum
// fits: both are affine over the iteration interval.
func (q *countLoop) run(f *frame, x *instruction, hi int64) bool {
	s, r := f.slots, f.r
	i, dst := s[x.b].target(), s[q.dst].target()
	if i == dst || x.c >= 0 && (s[x.c].target() == dst || s[x.c].target() == i) {
		return false
	}
	budget := r.steps
	if q.index != nil || q.join != nil {
		budget = r.loopBudget()
	} else if !q.append && dst.kind != KindInt || r.pending() {
		return false
	}
	n := iterations(i.n, hi, x.op == opBranchLE, budget/q.cost)
	if n < 4 {
		return false
	}
	if q.index != nil {
		q.mapSlice(f, i, dst, n)
		return i.n > hi || i.n == hi && x.op == opBranchLT
	}
	if q.join != nil {
		q.join.run(r, dst, i, n, q.cost)
		return i.n > hi || i.n == hi && x.op == opBranchLT
	}
	t, ok := q.expr.bind(s, i, dst)
	if !ok || !t.safeAt(i.n) || !t.safeAt(i.n+n-1) {
		return false
	}
	if q.append {
		poll := r.mustPoll()
		if poll {
			n = min(n, 1024)
		}
		a, count := r.reservePacked(dst, n)
		if count == 0 {
			return false
		}
		for count > 0 {
			batch := min(count, 256)
			if poll {
				batch = r.checkedLaps(batch, q.cost, false)
				if batch == 0 {
					return false
				}
			}
			off := len(a.items)
			a.items = a.items[:off+int(batch)]
			t.appendInts(a.items[off:], int64(off), i.n)
			a.next = int64(len(a.items))
			a.hasInt = true
			i.n += batch
			count -= batch
			r.alloc(int(batch) * 128)
			r.steps -= batch * q.cost
			if r.replay != nil {
				return false
			}
			r.deliverError()
		}
	} else {
		if count, ok := r.series(t, i.n, dst, n, q.cost, false); ok {
			i.n += count
			r.deliverError()
			return i.n > hi || i.n == hi && x.op == opBranchLT
		}
		n = min(n, r.loopBudget()/q.cost)
		for n > 0 {
			batch := min(n, int64(32))
			sum := dst.n
			for k := int64(0); k < batch; k++ {
				v := t.eval(i.n + k)
				next := sum + v
				if (sum^next)&(v^next) < 0 {
					return false
				}
				sum = next
			}
			dst.n = sum
			i.n += batch
			n -= batch
			r.commitLoop(batch * q.cost)
		}
	}
	return i.n > hi || i.n == hi && x.op == opBranchLT
}

// Only write directly into a private packed array. Shared arrays, references
// and nonconsecutive keys must go through the normal copy-on-write path.
func (r *run) reservePacked(dst *Value, n int64) (*array, int64) {
	if dst.kind != KindArray {
		return nil, 0
	}
	a := dst.arr()
	if a.id != nil || a.shared.Load() || !a.packed() || a.next != int64(len(a.items)) {
		return nil, 0
	}
	n = min(n, r.memory/128, int64(r.vm.limits.MaxArray-len(a.items)))
	if n < 4 {
		return nil, 0
	}
	a.reserve(int(n))
	return a, n
}

// Select a candidate for scratch storage. Locals are eligible at return,
// main variables only at their next assignment. Reject instructions
// capable of publishing cells (including references, user calls, closures,
// modules, and global/static bindings). The runtime also checks ownership
// and rejects shared snapshots, associative arrays and composite results.
func (f *function) privateLocal() int {
	if f.generator || len(f.captures) > 0 {
		return 0
	}
	for _, p := range f.params {
		if p.ref {
			return 0
		}
	}
	reg := 0
	for _, x := range f.code {
		switch x.op {
		case opEmptyArray:
			reg = x.a + 1
		case opArray, opPush, opPut:
			// By-value literals share their children. A reference insertion,
			// spread or escaping call is still excluded.
			if f.name == "{main}" {
				return 0
			}
		case opCall:
			s := x.aux.(*callSite)
			if f.name == "{main}" || s.op != "call" || s.dynamic >= 0 || s.firstClass || s.fallback != "" ||
				(s.name != "array_merge" && s.name != "array_replace") {
				return 0
			}
			for _, arg := range s.args {
				if arg.spread {
					return 0
				}
			}
		case opSort:
			reg = x.b + 1
		case opWrite:
			p := x.aux.(*place)
			if len(p.path) != 1 || p.path[0].op != "index" || p.path[0].key < 0 {
				return 0
			}
			reg = p.base + 1
		case opNext, opIter:
			if x.aux.(*iterSite).byRef {
				return 0
			}
		case opConst, opCheck, opDefined, opLoad, opMove, opReadPlace, opCount, opIndex,
			opBinary, opAdd, opSub, opMul, opLT, opLE, opBranchLE, opBranchLT, opAppend,
			opIncSlot, opAddSlot, opJump, opFalse, opTrue, opReturn:
		default:
			return 0
		}
	}
	return reg
}
func (vm *VM) packed(n int) Value {
	if a := vm.spare; a != nil && cap(a.items) >= n {
		vm.spare = nil
		return Value{kind: KindArray, data: a}
	}
	return makeArray(n)
}
func (vm *VM) recycle(v Value) {
	if v.kind != KindArray {
		return
	}
	a := v.arr()
	if cap(a.items) > 0 && (vm.spare == nil || cap(a.items) > cap(vm.spare.items)) && a.resetPacked() {
		vm.spare = a
	}
}

// A top-level result must remain intact between calls. Only reclaim
// our own packed output immediately before the variable is overwritten.
// Indexed writes add an owner even for integers. Require that same VM,
// no snapshots, no reference traversal and no remaining reference cells.
func (vm *VM) recycleOverwritten(old, src Value) {
	a := old.arr()
	if a.origin != packedScratch || a == src.arr() || a.shared.Load() ||
		a.id != nil && a.id != vm.id || a.extra != nil || a.small || a.byRef || a.shape.Load() != 0 ||
		len(a.items) < 32 || cap(a.items) > 4096 || cap(a.items) < src.Len() ||
		vm.spare != nil && cap(vm.spare.items) >= cap(a.items) || !plainIntegers(a) {
		return
	}
	a.id = nil
	a.truncatePacked(true)
	vm.spare = a
}
