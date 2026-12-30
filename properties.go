package php

import "context"

// GetProperty reads a public property. A PHP __get method runs under the
// same limits as any other VM call.
func (vm *VM) GetProperty(ctx context.Context, obj Value, name string) (Value, error) {
	return vm.execute(ctx, func(r *run) Value { return r.hostProperty(obj, name) })
}

// SetProperty writes a public property with strict type checks. It respects
// visibility and readonly declarations, and may invoke PHP __set.
func (vm *VM) SetProperty(ctx context.Context, obj Value, name string, v Value) error {
	_, err := vm.execute(ctx, func(r *run) Value { return r.setHostProperty(obj, name, v) })
	return err
}
func (c *Call) GetProperty(obj Value, name string) (Value, error) {
	return c.capture(func(r *run) Value { return r.hostProperty(obj, name) })
}
func (c *Call) SetProperty(obj Value, name string, v Value) error {
	_, err := c.capture(func(r *run) Value { return r.setHostProperty(obj, name, v) })
	return err
}
func (r *run) hostProperty(obj Value, name string) Value {
	r.validate(obj)
	if obj.kind != KindObject {
		fail("TypeError", "property access requires object")
	}
	return r.property(obj, name, nil, false)
}
func (r *run) setHostProperty(obj Value, name string, v Value) Value {
	r.validate(obj)
	r.validate(v)
	f := frame{r: r, slots: []Value{obj}, fn: &function{strict: true}}
	f.write(&place{path: []access{{op: "->", key: -1, name: name}}}, v.share())
	return Null()
}

type magicKey struct {
	obj          *object
	method, name string
}

func missing(o *object, name string, f *frame) bool {
	if len(name) > 0 && name[0] == 0 {
		fail("Error", "invalid property name")
	}
	m := propertyField(o, name, f)
	if m != nil {
		p := o.slot(m.storage)
		return !visible(m, f) || p == nil || unsetCell(p)
	}
	return o.slot(name) == nil
}
func (r *run) hasHook(o *object, method, name string) bool {
	return o.class.method(method) != nil && !r.hooks[magicKey{o, method, name}]
}
func (r *run) hook(o *object, method, name string, f *frame, extra ...Value) Value {
	if r.hooks == nil {
		r.hooks = map[magicKey]bool{}
	}
	k := magicKey{o, method, name}
	r.hooks[k] = true
	defer delete(r.hooks, k)
	r.alloc(96)
	args := arguments{values: append([]Value{String(name)}, extra...)}
	return r.callMethod(Value{kind: KindObject, data: o}, method, args, f)
}
func (r *run) propertyTest(v Value, name string, f *frame, empty bool) Value {
	if v.kind != KindObject {
		return Bool(empty)
	}
	o := v.obj()
	if missing(o, name, f) {
		exists := r.hasHook(o, "__isset", name) && r.hook(o, "__isset", name, f).Bool()
		if !empty {
			return Bool(exists)
		}
		if !exists || !r.hasHook(o, "__get", name) {
			return Bool(true)
		}
		return Bool(!r.hook(o, "__get", name, f).Bool())
	}
	x := r.property(v, name, f, true)
	if empty {
		return Bool(!x.Bool())
	}
	return Bool(!x.IsNull())
}
func (r *run) overload(m *field, sc scope, name string, a arguments, f *frame) Value {
	checkAccess(m, f)
	r.entries(len(a.values))
	list := makeArray(len(a.values))
	for i, v := range a.values {
		if k := a.name(i); a.named(i) {
			list.arr().put(stringKey(k), v.share())
		} else {
			list.arr().append(v.share())
		}
	}
	return r.invoke(m.method, sc, arguments{values: []Value{String(name), list}}, f, false)
}
