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
	if v.kind != KindObject || v.obj().gen == nil {
		fail("TypeError", "argument unpack requires an array or Generator")
	}
	r.entries(0)
	packed := makeArray(0)
	r.unpackGenerator(packed.arr(), v.obj().gen, true)
	return packed
}

func (r *run) spreadArray(dst *array, v Value) {
	if v.kind == KindObject && v.obj().gen != nil {
		r.unpackGenerator(dst, v.obj().gen, false)
		return
	}
	if v.kind != KindArray {
		if v.kind == KindObject || v.kind == KindClosure {
			fail("TypeError", "object does not support array unpacking")
		}
		fail("Error", "array unpack requires an array or Generator")
	}
	r.step(int64(v.Len()))
	for i, p := range v.arr().items {
		if i&255 == 255 {
			r.poll()
		}
		value := p.Value.copyMember()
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
func (r *run) unpackGenerator(dst *array, g *generator, arguments bool) {
	r.startIteration(g)
	named := false
	for g.status == genPaused {
		r.step(1)
		if g.key.kind != KindInt && g.key.kind != KindString {
			fail("Error", "unpack keys must be int or string")
		}
		k := mustKey(g.key)
		if k.text {
			if arguments {
				if _, exists := dst.find(k); exists {
					fail("Error", "duplicate named argument $%s", k.s)
				}
				named = true
			}
			r.grow(dst, k)
			dst.putKey(k, g.key, g.value.read().share())
		} else {
			if named {
				fail("Error", "positional argument after named argument during unpacking")
			}
			r.grow(dst, key{i: dst.next})
			dst.append(g.value.read().share())
		}
		r.resume(g, Null(), nil, false)
	}
}
