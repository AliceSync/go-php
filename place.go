package php

import (
	"strconv"
	"strings"
)

func offset(index Value, n int, quiet bool) int {
	k := index.Int()
	if index.kind == KindString {
		var err error
		k, err = strconv.ParseInt(strings.TrimSpace(index.str()), 10, 64)
		if err != nil {
			if quiet {
				return -1
			}
			fail("TypeError", "non-integer string offset")
		}
	} else if index.kind >= KindArray {
		if quiet {
			return -1
		}
		fail("TypeError", "invalid string offset")
	}
	if k < 0 {
		k += int64(n)
	}
	if k < 0 || k >= int64(^uint(0)>>1) {
		return -1
	}
	return int(k)
}
func indexValue(v, index Value, quiet bool) Value {
	switch v.kind {
	case KindArray:
		k, ok := keyOf(index)
		if !ok {
			if quiet {
				return Null()
			}
			fail("TypeError", "invalid array key")
		}
		x, _ := v.arr().lookup(k)
		return x
	case KindString:
		i := offset(index, v.Len(), quiet)
		if i < 0 || i >= v.Len() {
			if quiet {
				return Null()
			}
			return String("")
		}
		return String(v.str()[i : i+1])
	case KindObject, KindClosure:
		fail("Error", "object cannot be indexed")
	}
	return Null()
}
func (f *frame) memberName(a access) string {
	if a.key >= 0 {
		return f.r.text(f.slots[a.key])
	}
	return a.name
}
func (f *frame) read(l *place, quiet bool) Value {
	v := f.slots[l.base].read()
	for _, a := range l.path {
		switch a.op {
		case "index":
			if a.key < 0 {
				fail("Error", "cannot read []")
			}
			v = indexValue(v, f.slots[a.key], quiet)
		case "static":
			v = f.r.staticValue(v, a.name, f, quiet)
		default:
			v = f.r.property(v, f.memberName(a), f, quiet)
		}
	}
	return v
}
func (r *run) writable(p *Value) *array {
	p = p.target()
	if p.kind == KindNull || p.kind == kindUndefined || p.kind == KindBool && p.n == 0 {
		r.alloc(80)
		*p = makeArray(0)
	}
	if p.kind != KindArray {
		fail("TypeError", "cannot use %s as array", p.kind)
	}
	a := p.arr()
	if a.shared.Load() {
		r.entries(len(a.items))
		a = a.clone()
		p.data = a
	}
	return a
}

type address struct {
	setter   *object
	name     string
	p        *Value
	typ      string
	strIndex int
	isString bool
}

// addressOf runs after RHS evaluation. It separates each shared array along
// the write path. No Go pointer into an array is kept across PHP calls.
func (f *frame) addressOf(l *place, unset bool) address {
	r := f.r
	p := f.slots[l.base].target()
	var typ string
	for i, a := range l.path {
		last := i == len(l.path)-1
		switch a.op {
		case "index":
			if unset && (p.kind == KindNull || p.kind == kindUndefined) {
				return address{}
			}
			if p.kind == KindString {
				if a.key < 0 || !last || unset {
					fail("Error", "invalid write to string offset")
				}
				return address{p: p, isString: true, strIndex: offset(f.slots[a.key], p.Len(), false)}
			}
			if (p.kind == KindNull || p.kind == kindUndefined || p.kind == KindBool && p.n == 0) && typ != "" && !matchesArray(typ) {
				fail("TypeError", "cannot use %s as array", typ)
			}
			arr := r.writable(p)
			j := len(arr.items)
			if a.key < 0 {
				if unset {
					fail("Error", "cannot unset []")
				}
				r.grow(arr, key{i: arr.next})
				arr.append(Null())
			} else {
				src := f.slots[a.key]
				k := mustKey(src)
				if unset && last {
					r.step(int64(len(arr.items)))
					if arr.byRef && arr.order == nil {
						if _, ok := arr.find(k); ok {
							arr.startOrder(r)
						}
					}
					arr.remove(k)
					return address{}
				}
				if found, ok := arr.find(k); ok {
					j = found
				} else {
					if unset {
						return address{}
					}
					r.newEntry(arr)
					arr.insertKey(k, src, Null())
				}
			}
			arr.id = r.vm.id
			p = &arr.items[j].Value
			if !last {
				p = p.target()
			}
			typ = ""
		case "static":
			if last && unset {
				fail("Error", "cannot unset a static property")
			}
			p, typ = r.staticAddress(p.read(), a.name, f)
		default:
			obj := p.read()
			name := f.memberName(a)
			if obj.kind != KindObject {
				if unset {
					return address{}
				}
				fail("Error", "cannot assign property %s on %s", name, obj.kind)
			}
			if last && unset {
				r.unsetProperty(obj.obj(), name, f)
				return address{}
			}
			o := obj.obj()
			if last && missing(o, name, f) && r.hasHook(o, "__set", name) {
				return address{setter: o, name: name}
			}
			if m := propertyField(o, name, f); m != nil && m.readonly {
				prev := o.slot(m.storage)
				throughObject := !last && prev != nil && prev.read().kind == KindObject && l.path[i+1].op == "->"
				if !throughObject && (!last || prev == nil || prev.kind != kindUndefined || f.class == nil || !f.class.derives(m.owner)) {
					fail("Error", "cannot modify readonly property %s", name)
				}
			}
			p, typ = r.propertyAddress(o, name, f)
			if !last {
				p = p.target()
			}
		}
	}
	return address{p: p, typ: typ}
}
func matchesArray(typ string) bool {
	for _, t := range strings.Split(lower(typ), "|") {
		if t == "array" || t == "mixed" || t == "iterable" {
			return true
		}
	}
	return false
}
func (f *frame) write(l *place, v Value) {
	if len(l.path) == 0 {
		*f.slots[l.base].target() = v
		return
	}
	a := f.addressOf(l, false)
	if a.setter != nil {
		f.r.hook(a.setter, "__set", a.name, f, v)
		return
	}
	if a.isString {
		if a.strIndex < 0 {
			fail("Error", "invalid string offset")
		}
		x := v.String()
		if x == "" || v.kind >= KindObject {
			fail("Error", "invalid string offset value")
		}
		size := max(a.strIndex+1, a.p.Len())
		f.r.alloc(size)
		buf := make([]byte, size)
		n := copy(buf, a.p.str())
		for i := n; i < size; i++ {
			buf[i] = ' '
		}
		buf[a.strIndex] = x[0]
		*a.p = String(string(buf))
		return
	}
	if a.typ != "" {
		v = f.r.coerce(v, a.typ, f.fn.strict, f)
	}
	*a.p.target() = v
}
func (f *frame) ref(l *place) Value {
	if len(l.path) == 0 {
		if f.slots[l.base].target().kind == kindUndefined {
			*f.slots[l.base].target() = Null()
		}
		return reference(&f.slots[l.base])
	}
	a := f.addressOf(l, false)
	if a.setter != nil || a.isString || a.typ != "" {
		fail("Error", "reference to string offset or typed property unsupported")
	}
	return reference(a.p)
}
func (f *frame) rebind(slot int, v Value) {
	// An include delegates rebinding to the frame that owns the slot.
	if !f.main || f.parent == nil {
		f.slots[slot].dropBinding()
	}
	if f.main {
		v = f.globalBinding(slot, v)
	}
	f.slots[slot] = v
}

// Keep local foreach bindings on the stack. Only globals and included
// modules need a durable slot accessible through the session's symbol table.
func (f *frame) globalBinding(slot int, v Value) Value {
	for name, i := range f.fn.vars {
		if i != slot {
			continue
		}
		if f.parent != nil {
			return f.parent.includeBind(name, v)
		}
		if v.kind != kindRef {
			cell := new(Value)
			*cell = v
			v = Value{kind: kindRef, data: cell}
		}
		f.r.vm.globals.bind(name, v)
		break
	}
	return v
}
func (f *frame) unset(l *place) {
	if len(l.path) == 0 {
		f.rebind(l.base, Value{kind: kindUndefined})
		return
	}
	f.addressOf(l, true)
}
