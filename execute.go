package php

import (
	"strings"
)

type frame struct {
	privateCopy *array // fresh indexed-write copy eligible for local recycling
	gen         *generator
	caller      *frame // active PHP stack, cleared before suspension
	parent      *frame
	extra       map[string]Value
	r           *run
	fn          *function
	scope
	slots            []Value
	main, strictArgs bool
	charged          uint16 // idle frame's logical capacity for the current session, up to 4096
	activePC         uint32 // current baseline instruction + 1, also saved on suspension
	line             int
	result           Value
}

// Internal hooks, host entry points and other operations expecting a
// single value propagate exceptions through the existing unwind boundary.
func mustResult(v Value, thrown *Error) Value {
	if thrown != nil {
		panic(thrown)
	}
	return v
}

func (r *run) invoke(fn *function, sc scope, a arguments, caller *frame, main bool) Value {
	return mustResult(r.invokePHP(fn, sc, a, caller, main))
}

func (r *run) invokePHP(fn *function, sc scope, a arguments, caller *frame, main bool) (Value, *Error) {
	r.checkDepth()
	r.step(1)
	index := r.depth
	r.enter()
	vm := r.vm
	initialMemory := r.memory
	if index >= len(vm.scratch) {
		// A new VM commonly runs the main script and a nested call.
		// Reserve just the two pointers. Each frame is still charged
		// and allocated only when its depth is reached.
		if vm.scratch == nil && index < 2 {
			vm.scratch = make([]*frame, index+1, 2)
		} else {
			for index >= len(vm.scratch) {
				vm.scratch = append(vm.scratch, nil)
			}
		}
	}
	f := vm.scratch[index]
	if f == nil {
		r.alloc(192)
		r.frameBytes += 192
		if vm.cleared != nil && index < len(vm.cleared.frames) && vm.cleared.frames[index] != nil {
			f, vm.cleared.frames[index] = vm.cleared.frames[index], nil
		} else {
			f = new(frame)
		}
		vm.scratch[index] = f
	}
	// Physical storage may span requests. The logical high-water mark
	// starts at zero and is the only one visible to billing and warm calls.
	charged := int(f.charged)
	if charged < fn.size {
		r.alloc(32 * fn.size)
		r.frameBytes += int64(32 * fn.size)
		charged = fn.size
	}
	// This tail never contains a PHP variable and is not addressable
	// from an opcode. Each invocation has a distinct, zeroed backing.
	space := fn.size + int(fn.argWidth)
	slots := f.slots
	if cap(slots) < space {
		slots = make([]Value, fn.size, space)
	} else {
		slots = slots[:fn.size]
	}
	prev := r.current
	// An idle frame is already cleared on exit. Initialize only live
	// state here. Keep the full clear on normal and exceptional returns.
	f.r, f.fn, f.scope, f.slots, f.caller = r, fn, sc, slots, prev
	f.main, f.line, f.strictArgs = main, fn.line, caller != nil && caller.fn.strict && !a.callback
	f.charged = 0
	r.current = f
	if vm.inspect != nil {
		vm.inspect.enter(initialMemory)
	}
	defer func() {
		r.depth--
		r.current = prev
		var thrown *Error
		if x := recover(); x != nil {
			thrown = caught(x)
			thrown.locate(f)
		}
		if vm.inspect != nil {
			vm.inspect.leave(f)
		}
		if !f.main && f.fn.borrowSlot != 0 {
			f.releaseBindings()
		}
		clear(slots[:space])
		*f = frame{}
		if cap(slots) <= 4096 {
			f.slots = slots[:0]
			f.charged = uint16(charged)
		}
		if thrown != nil {
			panic(thrown)
		}
	}()
	if main {
		f.parent = caller
		if caller == nil && fn.thisSlot == 0 && fn.mainNames != nil {
			for mask := fn.localMask; mask != 0; {
				i := mask.pop()
				slots[i] = vm.global(fn.mainNames[i])
			}
		} else {
			for name, i := range fn.vars {
				if name == "this" {
					slots[i] = sc.self
				} else if caller != nil {
					slots[i] = caller.includeRef(name)
				} else {
					slots[i] = vm.global(name)
				}
			}
		}
	} else {
		if vm.diagnostics != nil || vm.inspect != nil && vm.inspect.debug != nil {
			f.markUndefined()
		}
		f.bindArgs(a)
		if fn.thisSlot != 0 {
			slots[fn.thisSlot-1] = sc.self
		}
		if cl := sc.closure; cl != nil {
			for i, cap := range fn.captures {
				slots[cap.slot] = cl.captured[i].share()
			}
		}
	}
	if fn.generator {
		return r.makeGenerator(f), nil
	}
	end, err := f.exec(0, len(fn.code))
	if err != nil {
		return Null(), err
	}
	if end >= 0 && fn.module {
		return Int(1), nil
	}
	if fn.ret != "" {
		if end >= 0 && lower(fn.ret) != "void" {
			fail("TypeError", "%s() must return %s", r.debugName(f), fn.ret)
		}
		f.result = r.coerce(f.result, fn.ret, fn.strict, f)
	}
	if fn.packedLocal > 0 && f.result.kind < KindArray && !main && !vm.noFast {
		local := slots[fn.packedLocal-1]
		// Only a copy created here, in a function without publication
		// instructions, can lose its session marker. Even a single
		// exported snapshot permanently prevents private reuse.
		if copy := f.privateCopy; copy != nil && local.kind == KindArray && copy == local.arr() && !copy.shared.Load() && copy.id == vm.id {
			copy.id = nil
			copy.byRef = false
		}
		vm.recycle(local)
	}
	return f.result, nil
}

func (f *frame) releaseBindings() {
	if slot := f.fn.borrowSlot; slot > 0 {
		f.slots[slot-1].dropBinding()
		return
	}
	if mask := f.fn.localMask; mask != 0 {
		for mask != 0 {
			f.slots[mask.pop()].dropBinding()
		}
	} else {
		for _, slot := range f.fn.vars {
			f.slots[slot].dropBinding()
		}
	}
	for _, v := range f.extra {
		v.dropBinding()
	}
}

// An iterator lives entirely in its temporary register. The data field
// holds the source and n holds the cursor. Suspended frames retain both.
func (f *frame) iter(s *iterSite, v Value) Value {
	r := f.r
	var a *array
	if s.byRef {
		addr := f.addressOf(s.source, false)
		if addr.setter != nil || addr.isString || addr.p.read().kind != KindArray {
			fail("TypeError", "reference foreach requires array")
		}
		src := addr.p.read().arr()
		if !f.main && !r.vm.noFast && f.fn.packedLocal == s.source.base+1 && len(s.source.path) == 0 &&
			src.id == nil && src.shared.Load() && src.packed() && len(src.items) <= 4096 {
			a = f.copyPacked(addr.p.target(), src)
		} else {
			a = r.writable(addr.p)
		}
		if !f.main && f.fn.packedLocal == s.source.base+1 && len(s.source.path) == 0 {
			// Verified private loops cannot publish or replace their source.
			a.id, a.byRef = r.vm.id, true
			return Value{kind: kindIterator, data: a}
		}
		r.alloc(48)
		p := addr.p
		if len(s.source.path) == 0 {
			p = &f.slots[s.source.base]
		}
		iter := &referenceIteration{cell: reference(p).refTarget(), traversal: a.startTraversal(r)}
		return Value{kind: kindIterator, data: iter}
	} else if v.kind == KindArray {
		a = v.share().arr()
	} else if v.kind == KindObject {
		o := v.obj()
		if o.gen != nil {
			return Value{kind: kindIterator, data: o.gen}
		}
		if o.class.derives(builtinClasses["traversable"]) {
			o = r.traversable(v)
			if o.gen != nil {
				return Value{kind: kindIterator, data: o.gen}
			}
			return Value{kind: kindIterator, data: o}
		}
		r.entries(len(o.order))
		a = makeArray(len(o.order)).arr()
		for _, slot := range o.order {
			if p := slot.cell; p.kind != kindUndefined {
				key := slot.name
				if strings.HasPrefix(key, "\x00") {
					cut := strings.LastIndexByte(key, 0)
					if cut == 0 || f.class == nil || f.class.name != key[1:cut] {
						continue
					}
					key = key[cut+1:]
				}
				field := propertyField(o, key, f)
				if field != nil && !visible(field, f) {
					continue
				}
				a.put(mustKey(String(key)), p.read().share())
			}
		}
	} else {
		fail("TypeError", "foreach expects array or object")
	}
	return Value{kind: kindIterator, data: a}
}
func (f *frame) next(s *iterSite, it *Value) bool {
	if gen, ok := it.data.(*generator); ok {
		if it.n == 0 {
			f.r.startIteration(gen)
		} else {
			f.r.resume(gen, Null(), nil, false)
		}
		if gen.status != genPaused {
			return false
		}
		it.n++
		if s.key >= 0 {
			f.slots[s.key] = gen.key.share()
		}
		// The dispatcher either unpacks immediately or shares before executing user code.
		f.slots[s.val] = gen.value
		return true
	}
	if obj, ok := it.data.(*object); ok {
		key, val, more := f.r.iteratorStep(obj, it.n == 0, s.key >= 0, true)
		if !more {
			return false
		}
		it.n++
		if s.key >= 0 {
			f.slots[s.key] = key
		}
		f.slots[s.val] = val
		return true
	}
	var arr *array
	if ref, ok := it.data.(*referenceIteration); ok {
		arr = ref.current(f.r, &it.n)
		if arr == nil {
			return false
		}
	} else {
		arr = it.data.(*array)
	}
	i := int(it.n)
	if s.byRef {
		i = arr.refOffset(&it.n)
	} else {
		it.n++
	}
	if i >= len(arr.items) {
		return false
	}
	p := &arr.items[i]
	if s.key >= 0 {
		f.slots[s.key] = p.Key
	}
	if s.byRef {
		f.rebind(s.val, borrow(&p.Value))
	} else {
		f.slots[s.val] = p.Value.read().share()
	}
	return true
}
func (f *frame) region(s span) (pc int, err *Error) {
	defer func() {
		if x := recover(); x != nil {
			err = caught(x)
			err.locate(f)
			if err.fatal() {
				panic(err)
			}
		}
		if err != nil {
			f.r.checkHandlerStop(err)
		}
	}()
	pc, err = f.exec(s.lo, s.hi)
	if err == nil {
		f.r.deliverError()
	}
	return pc, err
}
func (f *frame) protect(t *tryBlock) (int, *Error) {
	r := f.r
	r.regions++
	defer func() { r.regions-- }()
	if r.regions > 512 {
		limit("exception handlers too deeply nested")
	}
	pc, err := f.region(t.body)
	if pc == t.body.hi {
		pc = t.end
	}
	if err != nil {
		e := r.exception(err)
	outer:
		for _, h := range t.catches {
			for types, more := h.typ, true; more; {
				var typ string
				typ, types, more = strings.Cut(types, "|")
				if r.instance(e, typ, f) {
					r.onCatch(err)
					if h.dest >= 0 {
						*f.slots[h.dest].target() = e
					}
					pc, err = f.region(h.span)
					if pc == h.hi {
						pc = t.end
					}
					break outer
				}
			}
		}
	}
	if t.finally.hi > 0 {
		result := f.result
		end, thrown := f.region(t.finally)
		r.chainFinally(thrown, err)
		if thrown != nil || end != t.finally.hi {
			return end, thrown
		}
		f.result = result
	}
	return pc, err
}

// execFrom debits an opcode before polling at multiples of 256.
// A fused suffix must leave the opcode at that boundary in dispatch,
// even if it would be the last one in the batch. This differs from
// run.step, which charges native work without PHP instruction dispatch.
func (r *run) beforeCheckpoint(n int64) bool {
	return n <= r.steps && n <= (r.steps-1)&255
}

func (r *run) pending() bool {
	q := r.vm.gate.Load()
	return q != nil && q.cause != nil
}

// With a deadline, a custom context or an execution handle, leave
// the next periodic checkpoint in dispatch. At an exact multiple keep
// the first iteration too: native and opcode work poll differently.
func (r *run) loopBudget() int64 {
	if r.pending() {
		return 0
	}
	if r.mustPoll() {
		return max(0, (r.steps&255)-1)
	}
	return r.steps
}

// Called only after publishing the state of a complete loop batch.
func (r *run) commitLoop(n int64) {
	r.step(n)
	r.deliverError()
}

func (f *frame) exec(pc, end int) (int, *Error) { return f.execFrom(pc, pc, end) }
func (f *frame) execFrom(pc, start, end int) (int, *Error) {
	r := f.r
	s := f.slots
	code := f.fn.code
	inspect := r.vm.inspect
	for pc >= start && pc < end {
		ins := &code[pc]
		pc++
		f.activePC = uint32(pc)
		f.line = ins.line
		r.steps--
		if r.steps < 0 {
			panic(r.budgetError(LimitSteps, 0, 1))
		}
		if r.steps&255 == 0 {
			r.poll()
			r.deliverError()
		}
		if inspect != nil && inspect.debug != nil {
			inspect.checkpoint(f, pc-1, ins.op)
		}
		if r.vm.diagnostics != nil {
			f.diagnoseReads(ins)
		}
		a, b, c := ins.a, ins.b, ins.c
		switch ins.op {
		case opConst:
			if ins.reclaim {
				r.vm.dropTemporary(s[a])
			}
			s[a] = ins.aux.(Value)
			if ins.read != 0 && !r.vm.noFast && pc < end && r.steps > 0 && r.steps&255 != 1 {
				if ins.read == readMatch {
					pc = f.dispatchMatch(pc, end)
				} else if ins.read == readPredicates {
					pc = f.dispatchPredicates(pc, end)
				} else if ins.read == readNested {
					if pc+1 < end && r.steps > 1 && r.steps&255 != 2 && f.nestedRead(ins, &code[pc], &code[pc+1], pc) {
						pc += 2
					}
				} else if f.literalRead(ins, &code[pc], pc) {
					pc++
				}
			}
		case opRequire, opInclude:
			s[a] = r.loadModule(f, r.text(s[b]), c != 0, ins.op == opInclude)
		case opName:
			names := ins.aux.([2]string)
			if _, ok := r.vm.consts[names[0]]; !ok && names[1] != "" {
				names[0] = names[1]
			}
			s[a] = f.constant(names[0])
		case opLoad:
			v := s[b].read()
			if v.kind == KindArray && (ins.read != readLocalArray || f.main || r.vm.noFast) {
				v = v.share()
			}
			s[a] = v
		case opMove:
			target := s[a].target()
			if ins.reclaim && target.kind == KindArray && s[b].kind == KindArray && f.main && r.depth == 1 && !r.vm.noFast {
				r.vm.recycleOverwritten(*target, s[b])
			}
			*target = s[b]
		case opIsset:
			s[a] = Bool(!s[b].IsNull())
		case opReadPlace:
			l := ins.aux.(*place)
			if len(l.path) == 1 && l.path[0].op == "->" && !r.vm.noFast && l.path[0].key < 0 {
				s[a] = f.cachedProperty(s[l.base].read(), l.path[0].name, b != 0, ins, pc).share()
			} else {
				exists := b != 0 && pc < end && code[pc].op == opIsset && code[pc].b == a
				v, _ := f.readPath(l, b != 0, exists)
				s[a] = v.share()
			}
		case opUnary:
			s[a] = r.unary(ins.aux.(string), s[b])
		case opAdd:
			if s[b].kind == KindInt && s[c].kind == KindInt {
				s[a] = addInt(s[b].n, s[c].n)
			} else {
				s[a] = r.binary("+", s[b], s[c])
			}
		case opCount:
			val := s[b].read()
			if val.kind == KindArray {
				s[a] = Int(int64(val.Len()))
			} else {
				s[a] = r.countValue(val, false, f)
			}
		case opBranchLT, opBranchLE:
			r.step(3)
			lhs := s[b].read()
			var rhs Value
			if c < 0 {
				rhs = Int(ins.aux.(int64))
			} else {
				rhs = s[c].read()
			}
			if lhs.kind == KindInt && rhs.kind == KindInt {
				if lhs.n > rhs.n || lhs.n == rhs.n && ins.op == opBranchLT {
					pc = a
				} else if f.fn.plans != nil && !r.vm.noFast {
					if q, ok := f.fn.plans[pc-1].(*countLoop); ok && q.run(f, ins, rhs.n) {
						pc = a
					}
				}
			} else {
				cmp := r.compare(lhs.share(), rhs.share(), false, 0)
				if cmp > 0 || cmp == 0 && ins.op == opBranchLT {
					pc = a
				}
			}
		case opIncSlot:
			p := s[a].target()
			if p.kind == KindInt {
				*p = addInt(p.n, int64(b))
			} else {
				*p = r.increment(p.read(), int64(b))
			}
		case opAddSlot:
			p := s[a].target()
			rhs := s[b].read()
			if p.kind == KindInt && rhs.kind == KindInt {
				*p = addInt(p.n, rhs.n)
			} else {
				*p = r.binary("+", p.read(), rhs)
			}
		case opSub, opMul, opLT, opLE, opBinary:
			if ins.concat != 0 && !r.vm.noFast {
				next := pc - 1 + int(ins.concat)
				if next <= end && f.concat(code[pc-1:next]) {
					pc = next
					continue
				}
			}
			if ins.op == opBinary && !r.vm.noFast && s[b].kind == s[c].kind {
				if op := ins.aux.(string); op == "===" || op == "!==" {
					switch s[b].kind {
					case KindBool, KindNull, KindInt:
						s[a] = Bool((s[b].n == s[c].n) == (op == "==="))
						continue
					case KindObject, KindClosure:
						s[a] = Bool((s[b].data == s[c].data) == (op == "==="))
						continue
					case KindString:
						r.stringWork(s[b])
						r.stringWork(s[c])
						s[a] = Bool((s[b].str() == s[c].str()) == (op == "==="))
						continue
					}
				}
			}
			if s[b].kind == KindInt && s[c].kind == KindInt {
				switch ins.op {
				case opBinary:
					if !r.vm.noFast {
						v, ok := integerBinary(ins.aux.(string), s[b].n, s[c].n)
						if ok {
							s[a] = v
							continue
						}
					}
				case opLE:
					s[a] = Bool(s[b].n <= s[c].n)
					continue
				case opLT:
					s[a] = Bool(s[b].n < s[c].n)
					continue
				case opMul:
					s[a] = mulInt(s[b].n, s[c].n)
					continue
				case opSub:
					if s[c].n != -1<<63 {
						s[a] = addInt(s[b].n, -s[c].n)
						continue
					}
				}
			}
			s[a] = r.binary(ins.aux.(string), s[b], s[c])
		case opJump:
			// Additional charges (calls and bulk operations) can skip
			// the periodic check in the instruction loop on every lap.
			if a < pc {
				r.deliverError()
			}
			pc = a
		case opFalse:
			if !s[b].Bool() {
				pc = a
			}
		case opTrue:
			if s[b].Bool() {
				pc = a
			}
		case opNull:
			if s[b].IsNull() {
				pc = a
			}
		case opNotNull:
			if !s[b].IsNull() {
				pc = a
			}
		case opDefined:
			if s[b].kind != kindUndefined {
				pc = a
			}
		case opEmptyArray:
			r.entries(0)
			p := s[a].target()
			if p.kind == KindArray && p.arr().resetPacked() {
				continue
			}
			*p = r.vm.packed(0)
		case opAppend:
			if obj := s[a].target(); obj.kind == KindObject && implements(*obj, "arrayaccess") {
				r.accessMethod(*obj, "offsetset", Null(), s[b])
				continue
			}
			ar := r.writable(&s[a])
			r.newEntry(ar)
			if ins.growFrom != 0 && cap(ar.items) == 0 && !r.vm.noFast {
				first := &code[pc-1-int(ins.growFrom)]
				ar.reserveList(r, &s[first.b])
			}
			ar.append(s[b])
		case opSort:
			site := ins.aux.(*callSite)
			s[a] = f.sortVariable(site, s[b].read())
		case opArray:
			if ins.tuple != 0 && !r.vm.noFast {
				next := pc - 1 + int(ins.tuple)
				if next <= end && f.yieldTuple(code[pc-1:next], next) {
					return genSuspend, nil
				}
			}
			r.entries(b)
			s[a] = makeArray(b)
			if ins.read != 0 && !r.vm.noFast {
				pc = f.fillLiteral(ins, pc, end)
			}
		case opPush:
			ar := s[a].arr()
			if len(ar.items) >= r.vm.limits.MaxArray || len(ar.items) >= cap(ar.items) {
				r.grow(ar, key{i: ar.next})
			}
			ar.append(s[b])
		case opPut:
			ar := s[a].arr()
			k := mustKey(s[b])
			if len(ar.items) >= r.vm.limits.MaxArray || len(ar.items) >= cap(ar.items) {
				r.grow(ar, k)
			}
			ar.putKey(k, s[b], s[c])
		case opSpread:
			r.spreadArray(s[a].arr(), s[b])
		case opPrepareUnpack:
			s[a] = f.prepareArguments(s[a], f.fn.unpacks[f.activePC])
		case opIndex:
			if s[b].kind == KindObject && ins.aux == true && pc < end && code[pc].op == opIsset && code[pc].b == a {
				s[a] = r.overloadedRead(s[b], s[c], true, true)
			} else {
				s[a] = r.indexValue(s[b], s[c], ins.aux == true).share()
			}
		case opPropTest:
			s[a] = r.propertyTest(s[b], f.memberName(ins.aux.(access)), f, c != 0)
		case opProp:
			field := ins.aux.(access)
			if field.key < 0 {
				s[a] = f.cachedProperty(s[b], field.name, c != 0, ins, pc).share()
			} else {
				s[a] = r.property(s[b], f.memberName(field), f, c != 0).share()
			}
		case opStatic:
			s[a] = r.staticValue(s[b], ins.aux.(string), f, c != 0).share()
		case opClassConst:
			s[a] = r.classConstant(s[b], ins.aux.(string), f)
		case opWrite:
			f.write(ins.aux.(*place), s[a])
		case opUpdate:
			site := ins.aux.(*updateSite)
			l := site.target
			if len(l.path) == 0 {
				p := s[a].target()
				if site.op == "+" && p.kind == KindInt && s[b].kind == KindInt {
					*p = addInt(p.n, s[b].n)
				} else if site.op == "." && p.kind == KindString && s[b].kind < KindArray && !r.vm.noFast {
					part := s[b].String()
					r.alloc(len(p.str()) + len(part))
					appendParts(&r.concatBuf, p, []string{part})
				} else {
					*p = r.binary(site.op, p.read(), s[b])
				}
			} else {
				if s[b].kind == KindInt && !r.vm.noFast && f.updateOffset(l, site.op, s[b].n) {
					continue
				}
				v := r.binary(site.op, f.read(l, false), s[b])
				f.write(l, v)
			}
		case opInc:
			l := ins.aux.(*place)
			var old, next Value
			if len(l.path) == 0 {
				p := s[l.base].target()
				old = p.read()
				if old.kind == KindInt {
					next = addInt(old.n, int64(b))
				} else {
					next = r.increment(old, int64(b))
				}
				*p = next
			} else {
				var indirect bool
				old, indirect = f.readPath(l, false, false)
				next = r.increment(old, int64(b))
				if indirect {
					r.diagnose(DiagnosticIndirectModification)
				} else {
					f.write(l, next)
				}
			}
			if c != 0 {
				s[a] = old
			} else {
				s[a] = next
			}
		case opUnset:
			f.unset(ins.aux.(*place))
		case opAlias:
			loc := ins.aux.([2]*place)
			if variableElementAlias(loc) {
				f.rebind(loc[0].base, borrow(f.elementAddress(loc[1])))
				continue
			}
			ref := f.ref(loc[1])
			dst := loc[0]
			if len(dst.path) == 0 {
				f.rebind(dst.base, ref)
			} else {
				addr := f.addressOf(dst, false)
				if addr.setter != nil || addr.typed != nil || addr.isString {
					fail("Error", "cannot bind reference to typed property or string")
				}
				*addr.p = ref
				if v := ref.read(); (v.kind == KindArray || v.kind == KindObject) && v == s[dst.base].read() {
					r.deferCycle(v)
				}
			}
		case opAddRef:
			ref := f.ref(ins.aux.(*place))
			arr := s[a].arr()
			arr.id = r.vm.id
			if b < 0 {
				if len(arr.items) >= r.vm.limits.MaxArray {
					r.arrayLimit("array size exceeded", int64(len(arr.items)), 1)
				}
				arr.append(ref)
			} else {
				k := mustKey(s[b])
				if i, ok := arr.find(k); ok {
					arr.items[i].Value = ref
				} else {
					if len(arr.items) >= r.vm.limits.MaxArray {
						r.arrayLimit("array size exceeded", int64(len(arr.items)), 1)
					}
					arr.insertKey(k, s[b], ref)
				}
			}
		case opCall:
			site := ins.aux.(*callSite)
			if k := int(site.viewOps); k != 0 && !r.vm.noFast && pc+k <= end && f.sumViews(site, code[pc-1:pc+k]) {
				pc += k
				continue
			}
			if site.pair >= pairFormatLength && !r.vm.noFast {
				if site.pair == pairFormatLength {
					if f.formatLength(site, code[pc-1:end]) {
						pc++
						continue
					}
				} else if n := f.textSequence(site, code[pc-1:end]); n > 0 {
					pc += n
					continue
				}
			}
			if site.genOp != 0 && !r.vm.noFast {
				if target := s[site.target]; target.kind == KindObject && target.obj().gen != nil {
					var args []Value
					if site.genOp == genSend {
						r.alloc(32)
						src := site.args[0].src
						args = s[src : src+1 : src+1]
					}
					s[a] = r.generatorAction(target.obj().gen, site.genOp, args)
					continue
				}
			}
			// Resolve before invoking a fallback: a host call or an
			// autoload may install a function and return a saved generator.
			var producer *function
			if ins.reclaim && !r.vm.noFast && pc < end {
				producer = r.vm.funcs[site.name]
			}
			v, err := f.call(site, ins, pc)
			if err != nil {
				return 0, err
			}
			if producer != nil && producer.generator && producer.borrowSlot == 0 && r.steps > 0 && r.steps&255 != 1 &&
				f.temporaryIterator(producer, ins, &code[pc], v) {
				pc++
				continue
			}
			s[a] = v
		case opClosure:
			s[a] = f.makeClosure(ins.aux.(*closureSite))
		case opInstance:
			name := s[c].String()
			if s[c].kind == KindObject {
				name = s[c].ClassName()
			}
			s[a] = Bool(f.cachedInstance(s[b], name, ins, pc))
		case opEcho:
			r.output(r.text(s[a]))
		case opReturn:
			f.result = Null()
			if a >= 0 {
				f.result = s[a]
			}
			return -1, nil
		case opIter:
			var src Value
			if b >= 0 {
				src = s[b]
			}
			s[a] = f.iter(ins.aux.(*iterSite), src)
		case opNext:
			site := ins.aux.(*iterSite)
			if f.fn.plans != nil && !r.vm.noFast {
				switch q := f.fn.plans[pc-1].(type) {
				case *eachLoop:
					if q.call != nil && q.call.receiver < 0 && r.vm.native != nil {
						if host := r.vm.native[q.call.name]; host != nil && host.intUnary == nil && r.vm.funcs[q.call.name] == nil {
							if next := q.callHost(f, site, &s[b], a, host); next >= 0 {
								pc = next
								continue
							}
							break
						}
					}
					if q.run(f, site, &s[b]) {
						pc = a
						continue
					}
				case *textList:
					if !f.main && end == len(code) {
						if next := q.run(f, site, &s[b], a); next >= 0 {
							pc = next
							continue
						}
					}
				case *lengthLoop:
					if q.run(f, site, &s[b]) {
						pc = a
						continue
					}
				case *rowFilter:
					if next := q.run(f, site, &s[b]); next >= 0 {
						pc = next
						continue
					}
				case *matchRows:
					if q.run(f, site, &s[b]) {
						pc = a
						continue
					}
				case *guardedSum:
					if q.run(f, site, &s[b]) {
						pc = a
						continue
					}
				case *recordLoop:
					if q.run(f, site, &s[b]) {
						pc = a
						continue
					}
				case *intBlock:
					if q.run(f, site, &s[b]) {
						pc = a
						continue
					}
				}
			}
			if !f.next(site, &s[b]) {
				pc = a
			} else if !site.byRef {
				if ins.tuple != 0 && !r.vm.noFast && pc+int(ins.tuple) <= end && f.unpack(code[pc:pc+int(ins.tuple)], site, s[site.val]) {
					pc += int(ins.tuple)
				} else {
					s[site.val].share()
					if n := int(ins.moves); n != 0 && !r.vm.noFast && pc+n <= end && r.beforeCheckpoint(int64(n)) {
						op := &code[pc]
						*s[op.a].target() = s[op.b]
						if n == 2 {
							op = &code[pc+1]
							*s[op.a].target() = s[op.b]
						}
						f.line = op.line
						r.steps -= int64(n)
						pc += n
					}
				}
			}
		case opGlobal:
			f.rebind(a, r.vm.global(ins.aux.(string)).promote())
		case opStaticLocal:
			if f.main {
				p := s[b].target()
				if p.kind == kindUndefined {
					*p = Null()
				} else {
					pc = a
				}
				continue
			}
			var p *Value
			if f.closure != nil {
				if f.closure.statics == nil {
					f.closure.statics = make(map[int]*Value)
				}
				p = f.closure.statics[b]
				if p == nil {
					r.alloc(96)
					p = new(Value)
					f.closure.statics[b] = p
				} else {
					pc = a
				}
			} else {
				k := staticKey{f.fn, b, f.class}
				p = r.vm.statics[k]
				if p == nil {
					r.alloc(96)
					p = new(Value)
					table(&r.vm.statics)[k] = p
				} else {
					pc = a
				}
			}
			s[b].dropBinding()
			s[b] = Value{kind: kindRef, data: p}
		case opDefine:
			r.vm.define(ins.aux.(string), s[a])
		case opDeclare, opDeclareType:
			switch x := ins.aux.(type) {
			case *classDef:
				if r.vm.autoEnabled() {
					r.resolveDeps(nil, []*classDef{x})
				}
				r.declareClasses([]*classDef{x})
			case *function:
				r.alloc(96)
				r.vm.function(x)
			}
		case opCheck:
			typ := ins.aux.(string)
			if b != 0 {
				items := s[a].arr().items
				for i, p := range items {
					items[i].Value = r.coerce(p.Value, typ, f.strictArgs, f)
				}
			} else {
				p := s[a].target()
				if p.kind <= KindClosure && typ == p.kind.String() {
					continue
				}
				*p = r.coerce(p.read(), typ, f.strictArgs, f)
			}
		case opPromote:
			if f.self.kind != KindObject {
				fail("Error", "no instance for promoted property")
			}
			key := ins.aux.(string)
			p, _ := r.propertyAddress(f.self.obj(), key, f)
			if m := propertyField(f.self.obj(), key, f); m != nil && m.readonly && p.kind != kindUndefined {
				fail("Error", "cannot reinitialize readonly property %s", key)
			}
			*p = s[a].read().share()
		case opThrow:
			return 0, f.thrown(s[a])
		case opUnhandled:
			fail("UnhandledMatchError", "unhandled match case")
		case opTry:
			block := ins.aux.(*tryBlock)
			if f.gen != nil {
				f.gen.push(block)
				return genContinue, nil
			}
			next, err := f.protect(block)
			if err != nil {
				return 0, err
			}
			pc = next
		case opYield:
			f.gen.emit(pc, a, b, c, false)
			return genSuspend, nil
		case opYieldFrom:
			f.gen.delegateTo(pc, a, s[b])
			return genContinue, nil
		case opJoin:
			var buf strings.Builder
			for _, i := range ins.aux.([]int) {
				part := r.text(s[i])
				r.alloc(len(part))
				buf.WriteString(part)
			}
			s[a] = String(buf.String())
		default:
			fail("InternalError", "invalid instruction")
		}
	}
	return pc, nil
}
