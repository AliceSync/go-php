package php

import "strings"

func init() {
	for _, name := range []string{"array_map", "array_filter", "array_reduce"} {
		builtins[name] = collectionBuiltin
	}
}

func collectionBuiltin(r *run, name string, a arguments) Value {
	// A collection callback may itself be a collection builtin. There
	// is no PHP or host frame to enforce the nesting limit in this case.
	if a.callback {
		r.checkDepth()
		r.enter()
		defer func() { r.depth-- }()
	}
	defer r.releaseInputs(r.holdInputs(a.values))
	if name == "array_map" {
		if len(a.values) < 2 {
			fail("ArgumentCountError", "array_map expects a callback and at least one array")
		}
		return r.mapArrays(a)
	}
	if name == "array_filter" {
		arity(name, a, 1, 3)
	} else {
		arity(name, a, 2, 3)
	}
	src := arrayArg(a, 0)
	copies := arrayCopy{r: r, inputs: a.values}
	var cb Value
	if len(a.values) > 1 {
		cb = a.values[1]
	}
	if (!cb.IsNull() || name == "array_reduce") && !r.callable(cb) {
		fail("TypeError", "%s expects a valid callback", name)
	}
	target := r.collectionTarget(cb)
	if name == "array_reduce" {
		var acc Value
		if len(a.values) > 2 {
			acc = a.values[2].share()
		}
		argv := make([]Value, 2)
		sum := target.addition()
		for i := 0; i < len(src.items); {
			if sum && acc.kind == KindInt {
				if count := target.reduceIntegers(r, &acc, src.items[i:]); count != 0 {
					i += count
					continue
				}
			}
			r.step(1)
			argv[0], argv[1] = acc.share(), src.items[i].Value.share()
			acc = target.call(r, argv)
			i++
		}
		return acc.share()
	}
	// A reference-bearing result must keep its original keys. They can
	// decide whether a following array_values() separates it immediately.
	if src.id != nil {
		a.privateResult = false
	}
	mode := r.intArg(a, 2, 0)
	r.entries(len(src.items))
	out := r.builtinArray(len(src.items), a.privateResult)
	dst := out.arr()
	var argv []Value
	if !cb.IsNull() {
		argv = make([]Value, 1+asInt(mode == 1))
	}
	bulk := mode == 0 && target.scalar != nil && (target.affine() || target.scalar.collectionTest != nil)
	// This proof must not depend on whether fast execution is enabled.
	// With scalar inputs these closures have no writes or nested calls.
	stable := false
	if mode == 0 && cb.kind == KindClosure {
		cl := cb.data.(*closure)
		if fn := cl.fn; fn != nil && cl.target.IsNull() {
			stable = fn.localNumbers || fn.formula != nil || fn.leaf != nil && !fn.leaf.self ||
				fn.collectionTest != nil && !fn.collectionTest.column
		}
	}
	for i := 0; i < len(src.items); {
		if bulk {
			if count := target.filterBatch(r, dst, src.items[i:], a.privateResult); count != 0 {
				if !stable {
					copies.invalidate()
				}
				i += count
				continue
			}
		}
		p := src.items[i]
		i++
		r.step(1)
		v := p.Value.read()
		take := v.Bool()
		if !cb.IsNull() {
			switch mode {
			case 1:
				argv[0], argv[1] = p.Value.share(), p.Key
			case 2:
				argv[0] = p.Key
			default:
				argv[0] = p.Value.share()
			}
			r.transient.output = dst.items
			take = target.call(r, argv).Bool()
			// A callback can remove or create references before this row.
			if !stable || v.kind != KindInt {
				copies.invalidate()
			}
		}
		if take {
			copied := copies.putMember(dst, p.Value)
			if a.privateResult {
				dst.append(copied)
			} else {
				dst.insert(mustKey(p.Key), p.Key, copied)
			}
		}
	}
	return out
}

// Resolve a fixed global name once per collection. A closure or a
// method that may execute user code still goes through normal dispatch.
// Callback state is private to this traversal, including on reentry.
type collectionTarget struct {
	value      Value
	name       string
	builtin    builtin
	scalar     *function
	refs       *collectionRefs
	hint       int
	valuesOnly bool
}

func (r *run) collectionTarget(cb Value) collectionTarget {
	t := collectionTarget{value: cb}
	// Plain positional closures cannot write back to argument cells.
	// Establish this before testing noFast so both modes bill the same.
	if cb.kind == KindClosure {
		cl := cb.data.(*closure)
		t.valuesOnly = cl.target.IsNull() && cl.fn != nil && cl.fn.positional
	}
	if r.vm.noFast {
		return t
	}
	switch cb.kind {
	case KindClosure:
		cl := cb.data.(*closure)
		if cl.target.IsNull() {
			t.scalar = cl.fn
		}
	case KindString:
		if len(cb.str()) <= 1024 {
			name := lower(strings.TrimPrefix(cb.str(), "\\"))
			t.name, t.builtin, t.scalar = name, builtins[name], r.vm.funcs[name]
		}
	}
	if fn := t.scalar; fn != nil && !fn.hasScalar() && fn.collectionTest == nil {
		t.scalar = nil
	}
	return t
}

// A PHP reference stored in a source array remains writable. Mirror
// only those addresses in a local frame. No ordinary element receives a
// writeback path and no temporary register escapes a nested callback.
type collectionRefs struct {
	frame
	paths []place
	meta  []callArg
}

// A synthetic caller supplies only addresses. No PHP instructions run
// on it and its weak, empty function descriptor is immutable.
var collectionCaller = &function{}

func newCollectionRefs(n int) *collectionRefs {
	if n == 1 {
		x := new(struct {
			collectionRefs
			cell [1]Value
			path [1]place
			arg  [1]callArg
		})
		x.slots, x.paths, x.meta = x.cell[:], x.path[:], x.arg[:]
		return &x.collectionRefs
	}
	return &collectionRefs{frame: frame{slots: make([]Value, n)}, paths: make([]place, n), meta: make([]callArg, n)}
}

func (t *collectionTarget) bindRefs(r *run, argv []Value) {
	for i, v := range argv {
		if v.kind == kindRef {
			if t.refs == nil {
				n := len(argv)
				r.alloc(256 + 112*n)
				t.refs = newCollectionRefs(n)
				t.refs.r, t.refs.fn = r, collectionCaller
				if r.current != nil {
					t.refs.scope = r.current.scope
				}
			}
			ref := t.refs
			ref.paths[i].base = i
			ref.slots[i] = v
			ref.meta[i].ref = &ref.paths[i]
			argv[i] = v.read().share()
		} else if t.refs != nil {
			t.refs.meta[i].ref = nil
			t.refs.slots[i] = Null()
		}
	}
}

func (t *collectionTarget) call(r *run, argv []Value) Value {
	r.alloc(len(argv) * 32)
	if t.refs != nil || len(argv) > 2 || len(argv) > 0 && argv[0].kind == kindRef || len(argv) > 1 && argv[1].kind == kindRef {
		if t.valuesOnly {
			for i, v := range argv {
				if v.kind == kindRef {
					argv[i] = v.read().share()
				}
			}
		} else {
			t.bindRefs(r, argv)
		}
	}
	if fn := t.scalar; fn != nil && len(argv) == len(fn.params) && r.warmFrame(fn) {
		if q := fn.collectionTest; q != nil {
			if cost := int64(len(fn.code) + 1); cost < r.steps&255 {
				if yes, ok := q.eval(argv[0], &t.hint); ok {
					r.peak = max(r.peak, r.depth+1)
					r.steps -= cost
					return Bool(yes)
				}
			}
		} else if n, cost, ok := fn.scalarResult(argv, r.steps); ok && cost < r.steps&255 {
			r.peak = max(r.peak, r.depth+1)
			r.steps -= cost
			return Int(n)
		}
	}
	a := arguments{values: argv, callback: true}
	if t.refs != nil {
		a.caller = &t.refs.frame
		a.meta = t.refs.meta
	}
	if t.builtin != nil {
		return t.builtin(r, t.name, a)
	}
	return r.callValue(t.value, a, r.current)
}

func (r *run) mapArrays(a arguments) Value {
	cb, inputs := a.values[0], a.values[1:]
	if !cb.IsNull() && !r.callable(cb) {
		fail("TypeError", "array_map expects a valid callback")
	}
	target := r.collectionTarget(cb)
	n := 0
	for i := range inputs {
		n = max(n, len(arrayArg(a, i+1).items))
	}
	if len(inputs) == 1 && cb.IsNull() {
		return inputs[0].share()
	}
	r.entries(n)
	r.alloc(32 * len(inputs))
	if len(inputs) == 1 && n == 0 {
		return inputs[0].share()
	}
	out := r.builtinArray(n, a.privateResult)
	dst := out.arr()
	argv := make([]Value, len(inputs))
	if len(inputs) == 1 {
		src := inputs[0].arr()
		if src.origin == mixedArray && !a.privateResult {
			dst.origin = mixedArray
		}
		if (src.packed() || a.privateResult) && !r.vm.noFast {
			dst.items = dst.items[:n]
			dst.next, dst.hasInt = int64(n), n > 0
			bulk := target.affine()
			for i := 0; i < len(src.items); {
				if bulk {
					if count := target.mapIntegers(r, dst, i, src.items[i:]); count != 0 {
						i += count
						continue
					}
				}
				r.step(1)
				argv[0] = src.items[i].Value.share()
				r.transient.output = dst.items[:i]
				dst.items[i] = Pair{Int(int64(i)), target.call(r, argv).share()}
				i++
			}
			return out
		}
		for _, p := range src.items {
			r.step(1)
			argv[0] = p.Value.share()
			r.transient.output = dst.items
			result := target.call(r, argv).share()
			dst.insert(mustKey(p.Key), p.Key, result)
		}
		return out
	}
	if n == 0 {
		dst.origin = emptyPacked
	}
	for i := 0; i < n; i++ {
		r.step(int64(len(inputs)))
		for j, v := range inputs {
			argv[j] = Null()
			if i < v.Len() {
				argv[j] = v.arr().items[i].Value.share()
			}
		}
		if cb.IsNull() {
			r.entries(len(argv))
			row := makeList(len(argv))
			for j, v := range argv {
				// A null callback with multiple inputs zips the original
				// cells, including references with no surviving variable.
				if v.kind == kindRef {
					row.arr().id = r.vm.id
					v = v.promote()
				}
				row.arr().items[j] = Pair{Int(int64(j)), v.share()}
			}
			dst.append(row)
		} else {
			r.transient.output = dst.items
			dst.append(target.call(r, argv).share())
		}
	}
	return out
}
