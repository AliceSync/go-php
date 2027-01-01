package php

import (
	"context"
	"strings"
)

// A suspended generator owns a frame, but never a Go stack, goroutine, or
// execution context. Each resume borrows the current execution's budget.
const (
	genNew = iota
	genRunning
	genPaused
	genDone
)
const (
	genSuspend  = -2
	genContinue = -3
)

// Only identity, rewind state and getReturn survive completion. The cursor
// belongs to the suspended frame and detaches before it can be reused.
type generator struct {
	*genFrame
	returned Value
	yielded  int
	status   uint8
	success  bool
	private  bool // a fresh, unexposed generator used only as an iterator
}
type genFrame struct {
	frame
	pc, recv   int
	last       int64
	key, value Value
	closing    bool
	delegate   delegation
	handlers   []genHandler
}
type delegation struct {
	dst, index int
	array      *array
	child      *generator
	iterator   *object
}
type genHandler struct {
	block        *tryBlock
	region       span
	catch, final bool
	next         int
	err          *Error
	result       Value
}

func (r *run) makeGenerator(f *frame) Value {
	// Parameter validation and default values take effect at call time.
	if _, err := f.exec(0, f.fn.bodyStart); err != nil {
		panic(err)
	}
	r.alloc(448 + 32*len(f.slots))
	// Keep the identity and eventual return value alive independently
	// of the cursor. The observable generator object is never recycled.
	r.alloc(192)
	inst := new(struct {
		obj object
		gen generator
	})
	g := &inst.gen
	inst.obj = object{class: r.vm.classNamed("generator"), id: r.vm.id, gen: g}
	saved := suspendFrame(f)
	saved.caller = nil
	g.genFrame = saved
	saved.gen = g
	saved.pc, saved.recv, saved.last = f.fn.bodyStart, -1, -1
	return Value{kind: KindObject, data: &inst.obj}
}

// For short frames the local slots have exactly the frame's lifetime. Never
// pool a live frame or keep its slots attached to the finished object.
func suspendFrame(f *frame) *genFrame {
	n := len(f.slots)
	vm := f.r.vm
	// Keep a larger buffer available for an inner generator. The two
	// frames may finish in exactly the opposite order to construction.
	best := -1
	for i, idle := range vm.finished {
		if idle != nil && cap(idle.slots) >= n && (best < 0 || cap(idle.slots) < cap(vm.finished[best].slots)) {
			best = i
		}
	}
	if best >= 0 {
		idle := vm.finished[best]
		vm.finished[best] = nil
		slots := idle.slots[:n]
		idle.frame = *f
		copy(slots, f.slots)
		idle.slots, idle.r = slots, nil
		return idle
	}
	var saved *genFrame
	var slots []Value
	switch {
	case n <= 8:
		x := new(struct {
			genFrame
			buf [8]Value
		})
		saved, slots = &x.genFrame, x.buf[:n]
	case n <= 14:
		x := new(struct {
			genFrame
			buf [14]Value
		})
		saved, slots = &x.genFrame, x.buf[:n]
	default:
		saved, slots = new(genFrame), make([]Value, n)
	}
	saved.frame = *f
	copy(slots, f.slots)
	saved.slots, saved.r = slots, nil
	return saved
}

// The generator has detached from this frame and the error path has
// finished. Clear every live slot and all links before retaining storage.
// Live and failed generators are never eligible for recycling.
func (vm *VM) recycleGenerator(saved *genFrame) {
	if vm.noFast || cap(saved.slots) > 32 {
		return
	}
	target := -1
	slots := saved.slots
	for i, idle := range vm.finished {
		if idle == nil {
			target = i
			break
		}
		if cap(idle.slots) < cap(slots) && (target < 0 || cap(idle.slots) < cap(vm.finished[target].slots)) {
			target = i
		}
	}
	if target >= 0 {
		clear(slots)
		*saved = genFrame{frame: frame{slots: slots[:0]}}
		vm.finished[target] = saved
	}
}

func (g *generator) emit(pc, dst, key, val int, private bool) {
	if g.closing {
		fail("Error", "cannot yield while closing a generator")
	}
	g.pc, g.recv = pc, dst
	if key >= 0 {
		g.key = g.slots[key].share()
		if g.key.kind == KindInt && g.key.n > g.last {
			g.last = g.key.n
		}
	} else {
		g.last++
		g.key = Int(g.last)
	}
	g.value = Null()
	if val >= 0 {
		g.value = g.slots[val]
		if !private {
			g.value = g.value.share()
		}
	}
}
func (g *generator) delegateTo(pc, dst int, src Value) {
	if g.closing {
		fail("Error", "cannot yield from while closing a generator")
	}
	g.r.alloc(48)
	d := &g.delegate
	*d = delegation{dst: dst}
	switch {
	case src.kind == KindArray:
		d.array = src.share().arr()
	case src.kind == KindObject && src.obj().gen != nil:
		d.child = src.obj().gen
		if d.child.status == genDone {
			fail("Error", "cannot yield from a closed generator")
		}
	case implements(src, "traversable"):
		// An aggregate's cursor is an iterator even when getIterator
		// returns a generator. Only direct delegation forwards send,
		// throw and the child's return value.
		d.iterator = g.r.traversable(src)
	default:
		fail("Error", "yield from requires an array or Traversable")
	}
	g.pc, g.recv = pc, -1
}

func (g *generator) delegating() bool {
	return g.delegate.child != nil || g.delegate.array != nil || g.delegate.iterator != nil
}

// Only a direct child receives send/throw. Other iterable sources
// preserve keys, discard sends and return null on exhaustion.
func (g *generator) forward(sent Value, injected *Error) bool {
	d := &g.delegate
	r := g.r
	if child := d.child; child != nil {
		if d.index != 0 || child.status == genNew || child.status == genRunning {
			r.resume(child, sent, injected, false)
		}
		if child.status == genPaused {
			d.index++
			g.key, g.value = child.key.share(), child.value.share()
			return true
		}
		if !child.success {
			fail("Error", "delegated generator did not return")
		}
		g.slots[d.dst] = child.returned.share()
	} else {
		if injected != nil {
			panic(injected)
		}
		if d.iterator != nil {
			key, val, ok := r.iteratorStep(d.iterator, d.index == 0, true, true)
			if ok {
				d.index++
				g.key, g.value = key, val
				return true
			}
		} else if d.index < len(d.array.items) {
			item := d.array.items[d.index]
			d.index++
			g.key, g.value = item.Key, item.Value.read().share()
			return true
		}
		g.slots[d.dst] = Null()
	}
	// The same generator may immediately enter another yield from.
	// Release all child references but keep the single empty cursor.
	*d = delegation{}
	return false
}
func (g *generator) push(t *tryBlock) {
	if len(g.handlers) >= 512 {
		limit("generator exception handlers too deeply nested")
	}
	g.r.alloc(128)
	g.handlers = append(g.handlers, genHandler{block: t, region: t.body})
	g.pc = t.body.lo
}

// segment executes up to the next yield or exception-region boundary.
// Resource limits, cancellations and host aborts always unwind directly to the outer VM.
func (g *generator) segment(sent Value, injected *Error) (pc int, err *Error) {
	f := &g.frame
	defer func() {
		if x := recover(); x != nil {
			err = caught(x)
			err.locate(f)
			if err.fatal() {
				panic(err)
			}
			g.delegate = delegation{}
			g.recv = -1
		}
		if err != nil {
			f.r.checkHandlerStop(err)
		}
	}()
	if g.delegating() {
		if g.forward(sent, injected) {
			return genSuspend, nil
		}
	} else {
		if injected != nil {
			panic(injected)
		}
		if g.recv >= 0 {
			f.slots[g.recv] = sent.share()
			g.recv = -1
		}
	}
	bounds := span{f.fn.bodyStart, len(f.fn.code)}
	if n := len(g.handlers); n > 0 {
		bounds = g.handlers[n-1].region
	}
	pc, err = f.execFrom(g.pc, bounds.lo, bounds.hi)
	if err == nil && pc != genSuspend && pc != genContinue {
		f.r.deliverError()
	}
	return pc, err
}

// Route a jump, return, or exception through outstanding catch/finally
// regions without leaving a deferred Go call on the stack across a yield.
func (g *generator) dispatch(pc int, err *Error) bool {
	f := &g.frame
	for len(g.handlers) > 0 {
		i := len(g.handlers) - 1
		h := &g.handlers[i]
		if err == nil && pc >= h.region.lo && pc < h.region.hi {
			g.pc = pc
			return true
		}
		if err != nil && !h.catch && !h.final {
			ex := f.r.exception(err)
			for _, arm := range h.block.catches {
				for _, typ := range strings.Split(arm.typ, "|") {
					if f.r.instance(ex, typ, f) {
						f.r.onCatch(err)
						if arm.dest >= 0 {
							*f.slots[arm.dest].target() = ex
						}
						h.catch = true
						h.region = arm.span
						g.pc = arm.lo
						return true
					}
				}
			}
		}
		if h.final {
			f.r.chainFinally(err, h.err)
			if err == nil && pc == h.region.hi {
				pc, err, f.result = h.next, h.err, h.result
			}
		} else {
			if err == nil && pc == h.region.hi {
				pc = h.block.end
			}
			if h.block.finally.hi > 0 {
				h.next, h.err, h.result = pc, err, f.result
				h.final = true
				h.region = h.block.finally
				g.pc = h.region.lo
				return true
			}
		}
		*h = genHandler{}
		g.handlers = g.handlers[:i]
	}
	if err != nil {
		panic(err)
	}
	if pc >= 0 && pc < len(f.fn.code) {
		g.pc = pc
		return true
	}
	if !g.closing {
		g.success = true
		g.returned = f.result.share()
	}
	return false
}

// A PHP exception from a delegated cleanup must still unwind the
// parent's finally blocks. Limits and host aborts remain uncatchable.
func (r *run) closeDelegate(child *generator) (err *Error) {
	defer func() {
		if x := recover(); x != nil {
			err = caught(x)
			if err.fatal() {
				panic(err)
			}
		}
	}()
	r.resume(child, Null(), nil, true)
	return nil
}

func (r *run) resume(g *generator, sent Value, injected *Error, closing bool) {
	if g.status == genRunning {
		fail("Error", "cannot resume an already running generator")
	}
	if g.status == genDone {
		if injected != nil {
			panic(injected)
		}
		return
	}
	r.checkDepth()
	r.step(1)
	r.enter()
	saved := g.genFrame
	f, prev := &saved.frame, r.current
	g.status = genRunning
	f.r, r.current, f.caller = r, f, prev
	if r.vm.inspect != nil {
		r.vm.inspect.enter(r.memory)
	}
	defer func() {
		var thrown *Error
		if x := recover(); x != nil {
			thrown = caught(x)
			thrown.locate(f)
		}
		if r.vm.inspect != nil {
			r.vm.inspect.leave(f)
		}
		f.r, f.caller = nil, nil
		r.current = prev
		r.depth--
		if g.status != genPaused {
			g.status = genDone
			if f.fn.borrowSlot != 0 {
				f.releaseBindings()
			}
			g.genFrame = nil
		}
		if thrown != nil {
			panic(thrown)
		}
		if g.status == genDone {
			r.vm.recycleGenerator(saved)
		}
	}()
	if closing {
		g.closing = true
		if g.recv >= 0 {
			f.slots[g.recv] = Null()
			g.recv = -1
		}
		// Unwind existing handlers without entering new catch bodies. A
		// try/catch established inside cleanup still has its usual semantics.
		for i := range g.handlers {
			g.handlers[i].catch = true
		}
		d := g.delegate
		g.delegate = delegation{}
		var closeErr *Error
		if d.child != nil || d.array != nil || d.iterator != nil {
			f.slots[d.dst] = Null()
			if d.child != nil {
				closeErr = r.closeDelegate(d.child)
			}
		}
		if n := len(g.handlers); closeErr == nil && n > 0 && g.handlers[n-1].final {
			// A finally may itself have suspended. Finish its tail, then
			// unwind instead of continuing beyond the protected statement.
			g.handlers[n-1].next = -1
		} else if !g.dispatch(-1, closeErr) {
			return
		}
	}
	for {
		pc, err := g.segment(sent, injected)
		sent, injected = Null(), nil
		if err == nil {
			switch pc {
			case genSuspend:
				g.status = genPaused
				g.yielded++
				return
			case genContinue:
				continue
			}
		}
		if !g.dispatch(pc, err) {
			return
		}
	}
}

func (r *run) rewind(g *generator) {
	if g.status == genNew {
		r.resume(g, Null(), nil, false)
		return
	}
	if g.status == genRunning {
		fail("Error", "generator is already running")
	}
	if g.yielded > 1 || g.status == genDone && g.yielded != 0 {
		fail("Exception", "cannot rewind an advanced generator")
	}
}

const (
	genCurrent uint8 = iota + 1
	genKey
	genValid
	genRewind
	genNext
	genSend
	genThrow
	genReturn
)

func generatorOp(name string) uint8 {
	switch name {
	case "current":
		return genCurrent
	case "key":
		return genKey
	case "valid":
		return genValid
	case "rewind":
		return genRewind
	case "next":
		return genNext
	case "send":
		return genSend
	case "throw":
		return genThrow
	case "getreturn":
		return genReturn
	}
	return 0
}
func generatorMethodName(name string) bool { return generatorOp(lower(name)) != 0 }

// Only fixed instance calls with fully known arguments can bypass the
// ordinary argument builder. Keep throw on the general validation path.
func (s *callSite) generatorOp() uint8 {
	op := generatorOp(s.methodKey)
	switch op {
	case genThrow:
		return 0
	case genSend:
		if len(s.args) != 1 || !s.contiguous || s.args[0].name != "" {
			return 0
		}
	default:
		if len(s.args) != 0 {
			return 0
		}
	}
	return op
}

func (g *generator) current() Value {
	if g.status == genDone {
		return Null()
	}
	return g.value.share()
}
func (r *run) generatorMethod(g *generator, name string, a arguments) Value {
	op := generatorOp(name)
	if op == 0 {
		fail("Error", "undefined method Generator::%s", name)
	}
	n := 0
	if op == genSend || op == genThrow {
		n = 1
	}
	arity(name, a, n, n)
	if n == 1 && a.named(0) && !(name == "send" && a.name(0) == "value" || name == "throw" && a.name(0) == "exception") {
		fail("Error", "unknown named argument $%s", a.name(0))
	}
	if name == "throw" && (a.values[0].kind != KindObject || !a.values[0].obj().class.throwable) {
		fail("TypeError", "Generator::throw expects a Throwable")
	}
	return r.generatorAction(g, op, a.values)
}
func (r *run) generatorAction(g *generator, op uint8, args []Value) Value {
	if g.status == genNew {
		r.resume(g, Null(), nil, false)
	}
	switch op {
	case genKey:
		if g.status == genDone {
			return Null()
		}
		return g.key.share()
	case genCurrent:
		return g.current()
	case genValid:
		return Bool(g.status == genPaused)
	case genRewind:
		r.rewind(g)
	case genNext:
		r.resume(g, Null(), nil, false)
	case genSend:
		r.resume(g, args[0], nil, false)
		return g.current()
	case genThrow:
		arg := args[0]
		r.resume(g, Null(), phpThrown(arg), false)
		return g.current()
	case genReturn:
		if !g.success {
			fail("Exception", "cannot get a return value from an incomplete generator")
		}
		return g.returned.share()
	}
	return Null()
}

func (r *run) generator(v Value) *generator {
	r.validate(v)
	if v.kind != KindObject || v.obj().gen == nil {
		fail("TypeError", "expected Generator")
	}
	return v.obj().gen
}

// Next starts a new generator or advances a paused one by one yield.
// Each call has its own budget. Use a shared context deadline across calls
// to limit the wall-clock time of an entire stream.
func (vm *VM) Next(ctx context.Context, gen Value) (key, value Value, ok bool, err error) {
	_, err = vm.execute(ctx, func(r *run) Value {
		key, value, ok = r.next(gen, nil)
		return Null()
	})
	if err != nil {
		return Null(), Null(), false, err
	}
	return
}

// Next advances a generator using the current callback's budget.
func (c *Call) Next(gen Value) (key, value Value, ok bool, err error) {
	return c.advance(gen, nil)
}

func (c *Call) advance(gen Value, cause error) (key, value Value, ok bool, err error) {
	_, err = c.capture(func(r *run) Value {
		key, value, ok = r.next(gen, cause)
		return Null()
	})
	if err != nil {
		return Null(), Null(), false, err
	}
	return
}

func (r *run) next(gen Value, cause error) (Value, Value, bool) {
	g := r.generator(gen)
	var injected *Error
	if cause != nil {
		if g.status != genPaused {
			fail("Error", "ThrowInto requires a paused generator")
		}
		injected = r.hostException(cause)
		if injected.fatal() {
			panic(injected)
		}
	}
	r.resume(g, Null(), injected, false)
	if g.status == genPaused {
		return g.key.share(), g.value.share(), true
	}
	return Null(), Null(), false
}

// CloseGenerator closes a paused generator and its active delegate, running
// pending finally blocks synchronously. It never starts an unstarted body.
// The Go garbage collector will not execute PHP cleanup code.
func (vm *VM) CloseGenerator(ctx context.Context, gen Value) error {
	_, err := vm.execute(ctx, func(r *run) Value {
		r.resume(r.generator(gen), Null(), nil, true)
		return Null()
	})
	return err
}

// CloseGenerator runs pending cleanup under the active callback's limits.
func (c *Call) CloseGenerator(gen Value) error {
	_, err := c.capture(func(r *run) Value {
		r.resume(r.generator(gen), Null(), nil, true)
		return Null()
	})
	return err
}

// Only a direct call feeding the following ITER can establish private
// ownership. Merely seeing a generator object at ITER is not sufficient:
// another branch, the host, or a function could return an existing handle.
func planTemporary(call, iter, next, clear *instruction) {
	if call.op != opCall || iter.op != opIter || iter.b != call.a || iter.a != next.b ||
		iter.aux.(*iterSite).byRef || clear.op != opConst || clear.a != next.b || !clear.aux.(Value).IsNull() {
		return
	}
	s := call.aux.(*callSite)
	if s.op == "call" && s.dynamic < 0 && !s.firstClass {
		call.reclaim, clear.reclaim = true, true
	}
}

func (f *frame) temporaryIterator(producer *function, call, iter *instruction, v Value) bool {
	if v.kind != KindObject || v.obj().gen == nil {
		return false
	}
	g := v.obj().gen
	if g.status != genNew || g.genFrame == nil || g.fn != producer {
		return false
	}
	// Consume the two instructions together. The generator object never
	// enters a PHP register. Only the iterator can observe its frame.
	g.private = true
	f.slots[call.a] = Null()
	f.slots[iter.a] = Value{kind: kindIterator, data: g}
	f.r.steps--
	return true
}

// A break can leave a private producer suspended. Drop only the scratch
// storage that would otherwise become unreachable at the null assignment.
// Completion, finally, delegation, aliases and host handles retain their
// existing paths. Do not run any PHP code while recycling.
func (vm *VM) dropTemporary(it Value) {
	if it.kind != kindIterator {
		return
	}
	g, ok := it.data.(*generator)
	if !ok || !g.private || g.status != genPaused || g.genFrame == nil || len(g.handlers) != 0 || g.delegating() {
		return
	}
	saved := g.genFrame
	g.status, g.genFrame = genDone, nil
	vm.recycleGenerator(saved)
}
