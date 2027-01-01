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
func (r *run) indexValue(v, index Value, quiet bool) Value {
	switch v.kind {
	case KindArray:
		k, ok := keyOf(index)
		if !ok {
			if quiet {
				return Null()
			}
			fail("TypeError", "invalid array key")
		}
		x, ok := v.arr().lookup(k)
		if !ok && !quiet {
			r.diagnose(DiagnosticUndefinedKey)
		}
		return x
	case KindString:
		i := offset(index, v.Len(), quiet)
		if i < 0 || i >= v.Len() {
			if quiet {
				return Null()
			}
			r.diagnose(DiagnosticInvalidOffset)
			return String("")
		}
		return String(v.str()[i : i+1])
	case KindObject, KindClosure:
		return r.overloadedRead(v, index, quiet, false)
	}
	if !quiet {
		r.diagnose(DiagnosticInvalidOffset)
	}
	return Null()
}
func (f *frame) memberName(a access) string {
	if a.key >= 0 {
		return f.r.text(f.slots[a.key])
	}
	return a.name
}
func (r *run) overloadedRead(v, index Value, quiet, existsOnly bool) Value {
	if !implements(v, "arrayaccess") {
		fail("Error", "object cannot be indexed")
	}
	if quiet {
		exists := r.accessMethod(v, "offsetexists", index).Bool()
		if !exists {
			return Null()
		}
		// The following ISSET instruction only tests for null. An existing
		// offset can legally contain null, and isset must never call offsetGet.
		if existsOnly {
			return Bool(true)
		}
	}
	return r.accessMethod(v, "offsetget", index)
}

func (r *run) accessMethod(obj Value, name string, args ...Value) Value {
	r.alloc(32 * len(args))
	return r.callMethod(obj, name, arguments{values: args}, nil)
}

func (f *frame) read(l *place, quiet bool) Value {
	v, _ := f.readPath(l, quiet, false)
	return v
}
func (f *frame) readPath(l *place, quiet, existsOnly bool) (Value, bool) {
	indirect := false
	if !quiet && f.r.vm.diagnostics != nil && f.slots[l.base].target().kind == kindUndefined {
		f.r.diagnose(DiagnosticUndefinedVariable)
	}
	v := f.slots[l.base].read()
	for i, a := range l.path {
		switch a.op {
		case "index":
			if a.key < 0 {
				fail("Error", "cannot read []")
			}
			if v.kind == KindObject && i == len(l.path)-1 {
				indirect = true
				v = f.r.overloadedRead(v, f.slots[a.key], quiet, existsOnly)
			} else {
				v = f.r.indexValue(v, f.slots[a.key], quiet)
			}
		case "static":
			v = f.r.staticValue(v, a.name, f, quiet)
		default:
			v = f.r.property(v, f.memberName(a), f, quiet)
		}
	}
	return v, indirect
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
		if len(a.items) == 0 {
			*p = r.separateEmpty(a, keepStorage)
			return p.arr()
		}
		b := a.duplicate(&arrayCopy{r: r, src: a, mode: checkOwners})
		a.continueTraversal(r, b)
		a, p.data = b, b
	}
	return a
}

type address struct {
	setter   *object
	name     string
	p        *Value
	typed    *field
	strIndex int
	isString bool
	isOffset bool
}

// addressOf runs after RHS evaluation. It separates each shared array along
// the write path. No Go pointer into an array is kept across PHP calls.
func (f *frame) addressOf(l *place, unset bool) address {
	r := f.r
	p := f.slots[l.base].target()
	var typed *field
	for i, a := range l.path {
		last := i == len(l.path)-1
		switch a.op {
		case "index":
			if unset && (p.kind == KindNull || p.kind == kindUndefined) {
				return address{}
			}
			if p.kind == KindObject && implements(*p, "arrayaccess") {
				obj := *p
				var index Value
				if a.key >= 0 {
					index = f.slots[a.key]
				} else if unset {
					fail("Error", "cannot unset []")
				}
				if last {
					if unset {
						r.accessMethod(obj, "offsetunset", index)
						return address{}
					}
					return address{setter: obj.obj(), isOffset: true, strIndex: a.key}
				}
				// A by-value offsetGet result can only carry a nested change through
				// an object handle. Separate returned arrays before mutating the copy.
				value := r.accessMethod(obj, "offsetget", index).share()
				if value.kind != KindObject {
					r.diagnose(DiagnosticIndirectModification)
				}
				p = &value
				typed = nil
				continue
			}
			if p.kind == KindString {
				if a.key < 0 || !last || unset {
					fail("Error", "invalid write to string offset")
				}
				return address{p: p, isString: true, strIndex: offset(f.slots[a.key], p.Len(), false)}
			}
			if (p.kind == KindNull || p.kind == kindUndefined || p.kind == KindBool && p.n == 0) && typed != nil && !matchesArray(typed.typ) {
				fail("TypeError", "cannot use %s as array", typed.typ)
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
					if arr.byRef && arr.history() == nil {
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
			typed = nil
		case "static":
			if last && unset {
				fail("Error", "cannot unset a static property")
			}
			p, typed = r.staticAddress(p.read(), a.name, f)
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
			p, typed = r.propertyAddress(o, name, f)
			if !last {
				p = p.target()
			}
		}
	}
	return address{p: p, typed: typed}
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
	if l.unpack != nil {
		*f.unpackedSlot(l).target() = v
		return
	}
	if len(l.path) == 0 {
		*f.slots[l.base].target() = v
		return
	}
	if len(l.path) == 1 && l.path[0].op == "index" && l.path[0].key >= 0 && !f.r.vm.noFast {
		p := f.slots[l.base].target()
		if p.kind == KindArray {
			// As in addressOf, separate after evaluating the RHS, then
			// update through an existing reference or insert the final value.
			a := p.arr()
			if a.shared.Load() {
				// A verified local cannot publish the address of this
				// copy. The ordinary return path still rejects snapshots.
				if !f.main && f.fn.packedLocal == l.base+1 && f.slots[l.base].kind == KindArray &&
					a.id == nil && a.packed() && len(a.items) > 0 && len(a.items) <= 4096 {
					a = f.copyPacked(p, a)
				} else if len(a.items) == 0 && f.slots[l.path[0].key] == Int(0) {
					f.r.entries(0)
					*p = f.r.separateEmpty(a, insertFirst)
					a = p.arr()
				} else {
					a = f.r.writable(p)
				}
			}
			src := f.slots[l.path[0].key]
			k := mustKey(src)
			if i, ok := a.find(k); ok {
				*a.items[i].Value.target() = v
			} else {
				f.r.newEntry(a)
				a.insertKey(k, src, v)
			}
			a.id = f.r.vm.id
			return
		}
	}
	a := f.addressOf(l, false)
	if a.isOffset {
		var key Value
		if a.strIndex >= 0 {
			key = f.slots[a.strIndex]
		}
		f.r.accessMethod(Value{kind: KindObject, data: a.setter}, "offsetset", key, v)
		return
	}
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
	if a.typed != nil {
		v = f.r.coerceField(v, a.typed, f.fn.strict)
	}
	*a.p.target() = v
	if v.kind == KindObject && v == f.slots[l.base].read() {
		f.r.deferCycle(v)
	}
}

// A plain variable can borrow a writable element. All other destinations
// (including properties and array literals) can outlive a named slot.
func variableElementAlias(loc [2]*place) bool {
	path := loc[1].path
	return len(loc[0].path) == 0 && len(path) != 0 && path[len(path)-1].op == "index"
}

func (f *frame) ref(l *place) Value {
	if l.unpack != nil {
		return reference(f.unpackedSlot(l))
	}
	if len(l.path) == 0 {
		if f.slots[l.base].target().kind == kindUndefined {
			*f.slots[l.base].target() = Null()
		}
		return reference(&f.slots[l.base])
	}
	return reference(f.elementAddress(l))
}
func (f *frame) elementAddress(l *place) *Value {
	// An existing element of a private, direct array needs neither
	// growth nor separation. Keep all conversions on the general path.
	if len(l.path) == 1 && l.path[0].op == "index" && l.path[0].key >= 0 {
		p := f.slots[l.base].target()
		index := f.slots[l.path[0].key]
		if p.kind == KindArray && index.kind == KindInt {
			if a := p.arr(); !a.shared.Load() {
				if i, ok := a.find(key{i: index.n}); ok {
					a.id = f.r.vm.id
					return &a.items[i].Value
				}
			}
		}
	}
	a := f.addressOf(l, false)
	if a.setter != nil || a.isString || a.typed != nil {
		fail("Error", "reference to string offset or typed property unsupported")
	}
	return a.p
}
func (f *frame) rebind(slot int, v Value) {
	if v.kind == kindRef && v.n != 0 && (f.fn.generator || f.parent != nil) {
		v.data.(*bindingCell).suspendable = true
	}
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
	var name string
	if f.fn.mainNames != nil {
		if f.fn.localMask&(1<<slot) == 0 {
			return v
		}
		name = f.fn.mainNames[slot]
	} else {
		found := false
		for key, i := range f.fn.vars {
			if i == slot {
				name, found = key, true
				break
			}
		}
		if !found {
			return v
		}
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
	return v
}
func (f *frame) unset(l *place) {
	if len(l.path) == 0 {
		f.rebind(l.base, Value{kind: kindUndefined})
		return
	}
	f.addressOf(l, true)
}

// Integer additions and subtractions on an existing offset can use the
// same lookup for both the read and write. Resolve the full path before
// changing anything. Missing keys, references, objects and any shared
// ancestor need the normal read, copy-on-write and address resolution.
func (f *frame) updateOffset(l *place, op string, delta int64) bool {
	if op == "-" && delta != -1<<63 {
		delta = -delta
	} else if op != "+" {
		return false
	}
	if len(l.path) > 2 {
		return false
	}
	slot := f.slots[l.base].target()
	var parent *array
	for i := range l.path {
		step := &l.path[i]
		if step.op != "index" || step.key < 0 || slot.kind != KindArray {
			return false
		}
		a := slot.arr()
		k, ok := keyOf(f.slots[step.key])
		if !ok {
			return false
		}
		idx, ok := a.find(k)
		if !ok {
			return false
		}
		p := &a.items[idx].Value
		if i != len(l.path)-1 {
			if a.shared.Load() {
				return false
			}
			parent, slot = a, p
			continue
		}
		if p.kind != KindInt {
			return false
		}
		next := addInt(p.n, delta)
		// Record the parent write in normal order even if the child's
		// copy exceeds the memory budget. A clone preserves positions.
		if parent != nil {
			parent.id = f.r.vm.id
		}
		if a.shared.Load() {
			f.r.entries(len(a.items))
			b := a.duplicate(&arrayCopy{r: f.r, src: a, mode: checkOwners})
			a.continueTraversal(f.r, b)
			a, slot.data = b, b
		}
		a.id = f.r.vm.id
		a.items[idx].Value = next
		return true
	}
	return false
}
