package php

// The same iteration rules apply to foreach and both unpack operations.
// A generator already paused at its first yield contributes that yield.
func (r *run) startIteration(g *generator) {
	if g.status == genDone {
		fail("Exception", "cannot traverse an already closed generator")
	}
	r.rewind(g)
}

// Evaluate a generator before subsequent argument expressions can change
// its inputs. Ordinary arrays are already snapshots and need no copying.
func (r *run) prepareUnpack(v Value) Value {
	if v.kind == KindArray {
		return v
	}
	if !implements(v, "traversable") {
		fail("TypeError", "argument unpack requires an array or Traversable")
	}
	r.entries(0)
	packed := makeArray(0)
	r.unpackTraversable(packed.arr(), r.traversable(v), true)
	packed.arr().origin = iteratorArgs
	return packed
}

// Unpacking supplies values immediately. Only a reference parameter or
// explicit writeback requires a writable offset. Keep the original keys
// and re-resolve the owner on demand, never a pointer into its slice.
type unpackedArray struct {
	slot     int // -1 for an expression result
	snapshot Value
}

func (f *frame) unpackedSlot(l *place) *Value {
	u := l.unpack
	k := mustKey(u.snapshot.arr().items[l.base].Key)
	p := &u.snapshot
	if u.slot >= 0 {
		p = f.slots[u.slot].target()
		if p.kind != KindArray {
			fail("Error", "unpacked argument no longer has a writable array")
		}
	}
	arr := f.r.writable(p)
	i, ok := arr.find(k)
	if !ok {
		fail("Error", "unpacked argument no longer exists")
	}
	arr.id = f.r.vm.id
	return &arr.items[i].Value
}

func (r *run) spreadArray(dst *array, v Value) {
	if implements(v, "traversable") {
		r.unpackTraversable(dst, r.traversable(v), false)
		return
	}
	if v.kind != KindArray {
		if v.kind == KindObject || v.kind == KindClosure {
			fail("TypeError", "object does not support array unpacking")
		}
		fail("Error", "array unpack requires an array or Traversable")
	}
	r.step(int64(v.Len()))
	copies := arrayCopy{r: r, src: v.arr()}
	for i, p := range v.arr().items {
		if i&255 == 255 {
			r.poll()
		}
		value := copies.member(p.Value)
		if value.kind == kindRef {
			dst.id = r.vm.id
		}
		if p.Key.kind == KindInt {
			r.grow(dst, key{i: dst.next})
			dst.append(value)
		} else {
			k := mustKey(p.Key)
			r.grow(dst, k)
			dst.putKey(k, p.Key, value)
		}
	}
}

// Array unpack replaces string values without moving their slots. Argument
// unpack must stop at the offending yield instead of overwriting a name or
// advancing past an illegal positional argument.
func (r *run) unpackTraversable(dst *array, o *object, arguments bool) {
	named := false
	r.eachIterator(o, true, true, func(idx, value Value) {
		if idx.kind != KindInt && idx.kind != KindString {
			fail("Error", "unpack keys must be int or string")
		}
		k := mustKey(idx)
		if k.text {
			if arguments {
				if _, exists := dst.find(k); exists {
					fail("Error", "duplicate named argument $%s", k.s)
				}
				named = true
			}
			r.grow(dst, k)
			dst.putKey(k, idx, value.read().share())
		} else {
			if named {
				fail("Error", "positional argument after named argument during unpacking")
			}
			r.grow(dst, key{i: dst.next})
			dst.append(value.read().share())
		}
	})
}
