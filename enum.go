package php

// Enum definitions are shared with the compiled program. Cases and their
// reverse lookup table are created once per VM, never on a shared Program.
type enumInfo struct {
	backing  string
	cases    []*field
	ordered  Value
	lookup   map[Value]Value
	building bool
}

func (r *run) linkEnum(c *class, d *classDef) {
	if c.interfaces[r.vm.classNamed("unitenum")] {
		fail("Error", "an enum cannot explicitly implement UnitEnum or BackedEnum")
	}
	if c.interfaces == nil {
		c.interfaces = map[*class]bool{}
	}
	c.interfaces[r.vm.classNamed("unitenum")] = true
	if d.backing != "" {
		c.interfaces[r.vm.classNamed("backedenum")] = true
	}
	e := &enumInfo{backing: d.backing, cases: make([]*field, 0, len(c.consts))}
	c.enum = e
	for _, m := range c.members {
		switch {
		case m.enumCase:
			e.cases = append(e.cases, c.consts[m.name])
		case m.constant:
		case m.method != nil:
			switch lower(m.name) {
			case "from", "tryfrom":
				if d.backing != "" {
					fail("Error", "cannot redeclare backed enum method %s", m.name)
				}
			case "cases", "__construct", "__destruct", "__clone", "__set", "__get", "__isset", "__unset", "__tostring", "__sleep", "__wakeup", "__serialize", "__unserialize", "__set_state":
				fail("Error", "invalid enum method %s", m.name)
			}
		default:
			fail("Error", "enums cannot contain properties")
		}
	}
}
func (r *run) ensureEnum(c *class) {
	e := c.enum
	if e.lookup != nil {
		return
	}
	if e.building {
		fail("Error", "circular enum initialization %s", c.name)
	}
	e.building = true
	defer func() { e.building = false }()
	r.entries(len(e.cases))
	r.alloc(288 * len(e.cases))
	list := makeArray(len(e.cases))
	byValue := make(map[Value]Value, len(e.cases))
	for _, m := range e.cases {
		r.step(1)
		// Immutable case properties live exactly as long as their own
		// instance. Keep the cells and ordered names in one allocation.
		r.alloc(192)
		inst := new(struct {
			object
			names [2]objectSlot
			cells [2]Value
		})
		o := &inst.object
		o.id, o.class = r.vm.id, c
		obj := Value{kind: KindObject, data: o}
		inst.cells[0] = String(m.name)
		inst.names[0] = objectSlot{"name", &inst.cells[0]}
		o.order = inst.names[:1]
		if e.backing != "" {
			v := r.invoke(m.init, scope{class: c, called: c}, arguments{}, nil, false)
			if e.backing == "string" && v.kind != KindString || e.backing == "int" && v.kind != KindInt {
				fail("TypeError", "invalid backing type for %s::%s", c.name, m.name)
			}
			if _, exists := byValue[v]; exists {
				fail("Error", "duplicate enum backing value for %s::%s", c.name, m.name)
			}
			inst.cells[1] = v
			inst.names[1] = objectSlot{"value", &inst.cells[1]}
			o.order = inst.names[:]
			byValue[v] = obj
		}
		list.arr().append(obj)
	}
	for i, m := range e.cases {
		m.value = list.arr().items[i].Value
		m.ready = true
	}
	e.ordered = list.share()
	e.lookup = byValue
}
func (c *class) enumMethod(name string) bool {
	return c != nil && c.enum != nil && (name == "cases" || c.enum.backing != "" && (name == "from" || name == "tryfrom"))
}
func (r *run) enumCall(c *class, name string, a arguments, f *frame) Value {
	r.ensureEnum(c)
	if name == "cases" {
		arity(name, a, 0, 0)
		return c.enum.ordered
	}
	arity(name, a, 1, 1)
	if n := a.name(0); n != "" && n != "value" {
		fail("Error", "unknown named argument $%s", n)
	}
	v := a.values[0]
	strict := f != nil && f.fn.strict
	if !strict && v.IsNull() {
		v = Int(0)
	}
	if c.enum.backing == "int" {
		v = r.coerce(v, "int", strict, f)
	} else if v.kind != KindString {
		if strict {
			fail("TypeError", "string enum requires string")
		}
		n := r.coerce(v, "int", false, f)
		v = String(n.String())
	}
	if obj, ok := c.enum.lookup[v]; ok {
		return obj
	}
	if name == "from" {
		fail("ValueError", "%s is not a valid backing value for enum %s", v.String(), c.name)
	}
	return Null()
}
