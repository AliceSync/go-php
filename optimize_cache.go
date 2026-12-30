package php

import "strings"

// Side tables are local to one run. A site can be evicted at any time.
// Only a successful public, fixed-name resolution can populate a constant
// entry. Neither a suspended frame nor a Program keeps a cache reference.
type constantEntry struct {
	site  *instruction
	value *Value
}

const (
	readField = 1 + iota
	readConstant
	readInstance
	readNested
	readMatch
	readPredicates
	readList
	readKeyed
	readLocalArray
)

func literalRead(x, y *instruction) uint8 {
	v := x.aux.(Value)
	switch y.op {
	case opReadPlace:
		p := y.aux.(*place)
		if len(p.path) != 1 || p.path[0].op != "index" || p.path[0].key != x.a || p.base == x.a {
			return 0
		}
		if v.kind == KindInt {
			return readField
		}
		if v.kind == KindString && len(v.str()) <= 128 {
			if k, _ := keyOf(v); k.text {
				return readField
			}
		}
	case opInstance:
		if y.c == x.a && v.kind == KindString {
			return readInstance
		}
	case opClassConst:
		if v.kind != KindString || y.b != x.a || strings.EqualFold(y.aux.(string), "class") {
			return 0
		}
		switch lower(strings.TrimPrefix(v.str(), "\\")) {
		case "self", "parent", "static":
			return 0
		}
		return readConstant
	}
	return 0
}

// Fuse a pair of literal indexes only when both constants supply the
// exact two path segments. Any non-array intermediate stays on the
// original path (notably string offsets and object diagnostics).
func nestedRead(x, y, z *instruction) bool {
	if y.op != opConst || z.op != opReadPlace || x.a == y.a {
		return false
	}
	p := z.aux.(*place)
	if p.base == x.a || p.base == y.a || len(p.path) != 2 ||
		p.path[0].op != "index" || p.path[0].key != x.a || p.path[1].op != "index" || p.path[1].key != y.a {
		return false
	}
	for _, ins := range []*instruction{x, y} {
		v := ins.aux.(Value)
		if v.kind != KindInt && (v.kind != KindString || len(v.str()) > 128) {
			return false
		}
		k, ok := keyOf(v)
		if !ok || k.text != (v.kind == KindString) {
			return false
		}
	}
	return true
}

func (f *frame) nestedRead(x, y, z *instruction, pc int) bool {
	r := f.r
	s := f.slots
	base := s[z.aux.(*place).base].read()
	if base.kind != KindArray {
		return false
	}
	first := r.cachedIndex(base.arr(), x.aux.(Value), pc)
	if first.kind != KindArray {
		return false
	}
	s[y.a] = y.aux.(Value)
	s[z.a] = r.cachedIndex(first.arr(), s[y.a], pc+1).share()
	r.steps -= 2
	return true
}

func (r *run) cachedIndex(a *array, v Value, pc int) Value {
	hint := &r.columns[pc%len(r.columns)]
	k := key{i: v.n}
	if v.kind == KindString {
		k.text, k.s = true, v.str()
	}
	if p := k.at(a, int(*hint)); p != nil {
		return p.read()
	}
	i, ok := a.find(k)
	if !ok {
		return Null()
	}
	*hint = uint8(i)
	return a.items[i].Value.read()
}

// Always verify a candidate offset, including its key type. A miss or a
// different insertion order cannot select the previous row's value.
func (f *frame) literalRead(x, y *instruction, pc int) bool {
	r := f.r
	v := x.aux.(Value)
	if x.read == readField {
		base := f.slots[y.aux.(*place).base].read()
		if base.kind != KindArray {
			return false
		}
		f.slots[y.a] = r.cachedIndex(base.arr(), v, pc).share()
		r.steps--
		return true
	}
	r.steps--
	f.line = y.line
	if x.read == readInstance {
		f.slots[y.a] = Bool(f.literalInstance(f.slots[y.b], v.str(), y, pc+1))
		return true
	}
	slot := &r.fixed[pc%len(r.fixed)]
	if slot.site != nil && slot.site != x {
		// Instructions in two functions may use the same local PC.
		// A run has just a few slots. Probe collisions without evicting
		// the original until the table fills. Site identity is mandatory.
		for i := range r.fixed {
			other := &r.fixed[i]
			if other.site == x || other.site == nil {
				slot = other
				break
			}
		}
	}
	value := slot.value
	if slot.site != x {
		var public bool
		value, public = r.resolveConstant(r.resolve(v, f), y.aux.(string), f)
		if public {
			*slot = constantEntry{x, value}
		}
	}
	f.slots[y.a] = value.share()
	return true
}
