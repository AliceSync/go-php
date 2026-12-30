package php

import "slices"

// Keep iteration order separate from the optional lookup index. Properties
// have stable addresses across additions and deletions, including while a
// conversion or hook is running. Small objects need no hash table.
type objectSlot struct {
	name string
	cell *Value
}

const smallObject = 8
const inlineProperties = 4

// Only fixed, typed readonly properties without defaults can never be
// detached by unset. Mutable cells stay individually addressable so an
// unset property does not retain the rest of the object or its old value.
func canInlineFields(fields []*field) bool {
	if len(fields) == 0 || len(fields) > inlineProperties {
		return false
	}
	for i, m := range fields {
		if !m.readonly || m.typ == "" || m.init != nil {
			return false
		}
		for _, prev := range fields[:i] {
			if prev.storage == m.storage {
				return false
			}
		}
	}
	return true
}

func newInlineObject(id *owner, c *class) *object {
	n := len(c.fields)
	var o *object
	var cells []Value
	switch n {
	case 1:
		x := new(struct {
			object
			slots  [1]objectSlot
			values [1]Value
		})
		o, cells = &x.object, x.values[:]
		o.order = x.slots[:]
	case 2:
		x := new(struct {
			object
			slots  [2]objectSlot
			values [2]Value
		})
		o, cells = &x.object, x.values[:]
		o.order = x.slots[:]
	default:
		x := new(struct {
			object
			slots  [inlineProperties]objectSlot
			values [inlineProperties]Value
		})
		o, cells = &x.object, x.values[:]
		o.order = x.slots[:n]
	}
	o.id, o.class = id, c
	for i, m := range c.fields {
		cells[i].kind = kindUndefined
		o.order[i] = objectSlot{m.storage, &cells[i]}
	}
	return o
}

func newObject(id *owner, c *class, n int) *object {
	var o *object
	switch n {
	case 0:
		o = new(object)
	case 1:
		x := new(struct {
			object
			slots [1]objectSlot
		})
		o = &x.object
		o.order = x.slots[:0]
	case 2:
		x := new(struct {
			object
			slots [2]objectSlot
		})
		o = &x.object
		o.order = x.slots[:0]
	case 3, 4:
		x := new(struct {
			object
			slots [4]objectSlot
		})
		o = &x.object
		o.order = x.slots[:0]
	case 5, 6, 7, 8:
		x := new(struct {
			object
			slots [smallObject]objectSlot
		})
		o = &x.object
		o.order = x.slots[:0]
	default:
		o = &object{order: make([]objectSlot, 0, n)}
		if n > smallObject {
			o.index = make(map[string]*Value, n)
		}
	}
	o.id, o.class = id, c
	return o
}

func (o *object) slot(name string) *Value {
	if o.index != nil {
		return o.index[name]
	}
	for i := range o.order {
		if o.order[i].name == name {
			return o.order[i].cell
		}
	}
	return nil
}

// Used only for a new name. A resize never moves a PHP reference cell.
func (o *object) addSlot(name string, v Value) *Value {
	if o.index == nil && len(o.order) == smallObject {
		o.index = make(map[string]*Value, smallObject+1)
		for _, p := range o.order {
			o.index[p.name] = p.cell
		}
	}
	if o.index != nil {
		o.index[name] = &v
	}
	old := o.order
	o.order = append(o.order, objectSlot{name, &v})
	if len(old) == cap(old) && cap(old) <= smallObject {
		// An initial backing array can be part of the object itself.
		clear(old)
	}
	return &v
}

// Uninitialized typed properties and explicitly unset declared properties
// are both excluded from enumeration. Only explicit unset enables hooks.
func unsetCell(p *Value) bool { return p != nil && p.kind == kindUndefined && p.n != 0 }

func (o *object) unsetSlot(name string, declared bool) {
	for i, p := range o.order {
		if p.name != name {
			continue
		}
		if declared {
			// Detach aliases but keep the declaration's iteration position.
			v := &Value{kind: kindUndefined, n: 1}
			o.order[i].cell = v
			if o.index != nil {
				o.index[name] = v
			}
		} else {
			delete(o.index, name)
			o.order = slices.Delete(o.order, i, i+1)
		}
		return
	}
}
