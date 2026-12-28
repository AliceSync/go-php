package php

import "slices"

// Keep iteration order separate from the optional lookup index. Properties
// have stable addresses across additions and deletions, including while a
// conversion or hook is running. Small objects need no hash table.
type objectSlot struct {
	name string
	cell *Value
}

const smallObject = 4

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
	if len(old) == cap(old) && cap(old) <= 2 {
		// An initial backing array can be part of the object itself.
		clear(old)
	}
	return &v
}

func (o *object) unsetSlot(name string, typed bool) {
	for i, p := range o.order {
		if p.name != name {
			continue
		}
		if typed {
			// Unsetting a typed property detaches aliases but retains its
			// declaration and iteration position for reinitialization.
			v := &Value{kind: kindUndefined}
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
