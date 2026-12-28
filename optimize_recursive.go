package php

import "context"

// Only cache a recursive call within the same outer invocation. Every
// observable dependency must be its one integer argument. In particular,
// do not allow other functions, objects, references, arrays, strings,
// statics, closures, exceptions, constants, global variables or output.
func (f *function) pureRecursion() bool {
	if f.name == "" || f.size > 4096 || f.generator || len(f.captures) != 0 || len(f.params) != 1 ||
		f.ret != "" && f.ret != "int" {
		return false
	}
	p := f.params[0]
	if p.ref || p.variadic || p.optional || p.typ != "" && p.typ != "int" {
		return false
	}
	_, hasThis := f.vars["this"]
	if hasThis {
		return false
	}
	recursive := false
	name := lower(f.name)
	for _, x := range f.code {
		switch x.op {
		case opLoad, opMove, opAdd, opSub, opMul, opLT, opLE, opBranchLT, opBranchLE, opJump, opFalse, opTrue, opReturn:
		case opCheck:
			if x.a != p.slot || x.aux != "int" || x.b != 0 {
				return false
			}
		case opConst:
			if x.aux.(Value).kind != KindInt {
				return false
			}
		case opCall:
			s := x.aux.(*callSite)
			if s.op != "call" || s.firstClass || s.dynamic != -1 || s.name != name || len(s.args) != 1 || s.args[0].spread || s.args[0].name != "" {
				return false
			}
			recursive = true
		default:
			return false
		}
	}
	return recursive
}

type memoEntry struct {
	input, output, steps, alloc int64
	depth                       int
}
type recursionCache [64]memoEntry

// A cache entry may only be reused at an equal or shallower depth. The
// deeper evaluation has already warmed all required frames and recorded a
// peak at least as high. The logical charge excludes the one-time growth
// of VM scratch space. Insufficient budget takes the ordinary error path.
func (r *run) recursive(fn *function, a arguments, f *frame) Value {
	if r.memo == nil {
		if r.vm.memoBuf == nil {
			r.vm.memoBuf = new(recursionCache)
		}
		r.memo = fn
		defer func() { r.memo = nil; clear(r.vm.memoBuf[:]) }()
		return r.invoke(fn, scope{}, a, f, false)
	}
	if r.memo != fn || len(a.values) != 1 || a.values[0].kind != KindInt || a.name(0) != "" {
		return r.invoke(fn, scope{}, a, f, false)
	}
	key := a.values[0].n
	slot := &r.vm.memoBuf[uint64(key)&63]
	if slot.steps > 0 && slot.input == key && slot.depth >= r.depth && slot.steps <= r.steps && slot.alloc <= r.memory {
		r.memory -= slot.alloc
		// A cached subtree is a single operation. Custom/cancellable contexts
		// still receive the same number of periodic cancellation checks.
		remaining := slot.steps
		if r.ctx != context.Background() && r.ctx != context.TODO() {
			for remaining > 256 {
				r.step(256)
				remaining -= 256
			}
		}
		r.step(remaining)
		return Int(slot.output)
	}
	steps, memory, scratch := r.steps, r.memory, r.frameBytes
	v := r.invoke(fn, scope{}, a, f, false)
	if v.kind == KindInt {
		*slot = memoEntry{key, v.n, steps - r.steps, memory - r.memory - (r.frameBytes - scratch), r.depth}
	}
	return v
}
