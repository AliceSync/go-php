package php

// The program owns read-only declarations. Initialization, identity, and
// the results of evaluating case expressions are local to one VM session.
type enumInfo struct {
	backing string
	cases   []enumCase
}

type enumCase struct {
	field *field
	name  Value
}

type enumState struct {
	cases   []enumObject
	ordered Value
	lookup  map[Value]Value
}

type enumObject struct {
	object
	slots [2]objectSlot
	cells [2]Value
	self  Value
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
	e := &enumInfo{backing: d.backing, cases: make([]enumCase, 0, len(c.consts))}
	c.enum = e
	for _, m := range c.members {
		switch {
		case m.enumCase:
			item := c.consts[m.name]
			if item == nil || item.member != m {
				fail("Error", "conflicting enum case %s::%s", c.name, m.name)
			}
			item.caseIndex = uint32(len(e.cases))
			e.cases = append(e.cases, enumCase{item, String(item.name)})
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

// A missing key is uninitialized. A nil entry marks recursive evaluation.
// Never publish a partially initialized case, even to a reentrant callback.
func (r *run) ensureEnum(c *class) *enumState {
	vm := r.vm
	if s, ok := vm.enums[c]; ok {
		if s == nil {
			fail("Error", "circular enum initialization %s", c.name)
		}
		return s
	}
	table(&vm.enums)[c] = nil
	defer func() {
		if vm.enums[c] == nil {
			vm.typeRollback = true
			delete(vm.enums, c)
		}
	}()
	e := c.enum
	n := len(e.cases)
	// Keep logical charges, initializer calls and failure points identical.
	// Defer the packed list only for small enums. Larger lists are built
	// under the original initialization budget and cancellation checkpoints.
	r.entries(n)
	r.alloc(288 * n)
	s := &enumState{cases: make([]enumObject, n)}
	if n > 8 {
		s.ordered = makeList(n)
		if e.backing != "" {
			s.lookup = make(map[Value]Value, n)
		}
	}
	for i, info := range e.cases {
		r.step(1)
		r.alloc(192)
		item := &s.cases[i]
		item.id, item.class = vm.id, c
		item.self = Value{kind: KindObject, data: &item.object}
		if !s.ordered.IsNull() {
			s.ordered.arr().items[i] = Pair{Int(int64(i)), item.self}
		}
		item.cells[0] = info.name
		item.slots[0] = objectSlot{"name", &item.cells[0]}
		item.order = item.slots[:1]
		if e.backing == "" {
			continue
		}
		m := info.field
		v := r.invoke(m.init, scope{class: c, called: c}, arguments{}, nil, false)
		if e.backing == "string" && v.kind != KindString || e.backing == "int" && v.kind != KindInt {
			fail("TypeError", "invalid backing type for %s::%s", c.name, m.name)
		}
		if _, exists := s.find(v, i); exists {
			fail("Error", "duplicate enum backing value for %s::%s", c.name, m.name)
		}
		item.cells[1] = v
		item.slots[1] = objectSlot{"value", &item.cells[1]}
		item.order = item.slots[:]
		if s.lookup != nil {
			s.lookup[v] = item.self
		}
	}
	vm.enums[c] = s
	return s
}

// For small enums the already initialized prefix is cheaper than a map.
// Both sides have already been checked to be integers or strings.
func (s *enumState) find(v Value, n int) (Value, bool) {
	if s.lookup != nil {
		obj, ok := s.lookup[v]
		return obj, ok
	}
	for i := 0; i < n; i++ {
		if s.cases[i].cells[1] == v {
			return s.cases[i].self, true
		}
	}
	return Null(), false
}

func (c *class) enumMethod(name string) bool {
	return c != nil && c.enum != nil && (name == "cases" || c.enum.backing != "" && (name == "from" || name == "tryfrom"))
}
func (r *run) enumCall(c *class, name string, a arguments, f *frame) Value {
	s := r.ensureEnum(c)
	if name == "cases" {
		arity(name, a, 0, 0)
		// Initialization may have run under a wider limit.
		if n := len(s.cases); n > r.vm.limits.MaxArray {
			r.arrayLimit("array size exceeded", 0, int64(n))
		}
		if s.ordered.IsNull() {
			list := makeArray(len(s.cases))
			for i := range s.cases {
				list.arr().append(s.cases[i].self)
			}
			s.ordered = list
		}
		return s.ordered.share()
	}
	arity(name, a, 1, 1)
	if n := a.name(0); a.named(0) && n != "value" {
		fail("Error", "unknown named argument $%s", n)
	}
	v := a.values[0]
	strict := !a.callback && f != nil && f.fn.strict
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
	if obj, ok := s.find(v, len(s.cases)); ok {
		return obj
	}
	if name == "from" {
		fail("ValueError", "%s is not a valid backing value for enum %s", v.String(), c.name)
	}
	return Null()
}
