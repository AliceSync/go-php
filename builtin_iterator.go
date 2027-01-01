package php

func init() {
	builtins["iterator_count"] = iteratorBuiltin
	builtins["iterator_to_array"] = iteratorBuiltin
}

// Unwrap aggregates lazily, once per new traversal. A suspended traversal
// retains the iterator object, not the Go call stack or an execution context.
func (r *run) traversable(v Value) *object {
	for i := 0; ; i++ {
		if v.kind != KindObject {
			fail("Exception", "getIterator() must return Traversable")
		}
		o := v.obj()
		if o.gen != nil || o.class.derives(builtinClasses["iterator"]) {
			return o
		}
		if !o.class.derives(builtinClasses["iteratoraggregate"]) {
			fail("Exception", "getIterator() must return Traversable")
		}
		if i >= r.vm.limits.MaxDepth-r.depth {
			panic(denied("iterator chain too deep", LimitDepth, int64(r.vm.limits.MaxDepth), int64(i+r.depth), 1, false))
		}
		r.step(1)
		v = r.callMethod(v, "getiterator", arguments{}, nil)
		if v.kind == KindObject && v.obj() == o {
			fail("Exception", "getIterator() returned itself")
		}
	}
}

func (r *run) iteratorStep(o *object, first, needKey, needValue bool) (key, val Value, ok bool) {
	r.step(1)
	v := Value{kind: KindObject, data: o}
	if first && o.gen != nil {
		// Traversal rejects even an empty closed generator. An explicit
		// call to Generator::rewind() does not make that distinction.
		r.startIteration(o.gen)
	} else if first {
		r.callMethod(v, "rewind", arguments{}, nil)
	} else {
		r.callMethod(v, "next", arguments{}, nil)
	}
	if !r.callMethod(v, "valid", arguments{}, nil).Bool() {
		return
	}
	if needValue {
		val = r.callMethod(v, "current", arguments{}, nil).share()
	}
	if needKey {
		key = r.callMethod(v, "key", arguments{}, nil).share()
	}
	return key, val, true
}

func (r *run) eachIterator(o *object, keys, values bool, visit func(Value, Value)) {
	if g := o.gen; g != nil {
		r.startIteration(g)
		for g.status == genPaused {
			r.step(1)
			visit(g.key, g.value)
			r.resume(g, Null(), nil, false)
		}
		return
	}
	for first := true; ; first = false {
		k, v, ok := r.iteratorStep(o, first, keys, values)
		if !ok {
			return
		}
		visit(k, v)
	}
}

func iteratorBuiltin(r *run, name string, a arguments) Value {
	counting := name == "iterator_count"
	arity(name, a, 1, 1+asInt(!counting))
	v := a.values[0]
	if v.kind != KindArray && !implements(v, "traversable") {
		fail("TypeError", "%s expects an array or Traversable", name)
	}
	keep := !counting && (len(a.values) == 1 || r.boolArg(a, 1))
	if v.kind == KindArray {
		if counting {
			return Int(int64(v.Len()))
		}
		if keep {
			return v.share()
		}
		// iterator_to_array($array, false) eagerly copies each member,
		// even when array_values could reuse a contiguous source.
		copies := arrayCopy{r: r, src: v.arr()}
		list := copies.listRange(v.arr().items, false, false)
		if v.Len() == 0 {
			list.arr().origin = emptyPacked
		}
		return list
	}
	o := r.traversable(v)
	if counting {
		var n int64
		r.eachIterator(o, false, false, func(_, _ Value) { n++ })
		return Int(n)
	}
	r.entries(0)
	out := makeArray(0)
	dst := out.arr()
	r.eachIterator(o, keep, true, func(k, v Value) {
		if !keep {
			r.newEntry(dst)
			dst.append(v.read().share())
			return
		}
		r.stringWork(k)
		normalized := mustKey(k)
		r.grow(dst, normalized)
		dst.putKey(normalized, k, v.read().share())
	})
	return out
}
